package mysql

import (
	"cmp"
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

// defaultCancelLimit is how long the driver waits for the server's answer to a
// statement that was canceled. It must be less than shutdown.HoldLimit.
const defaultCancelLimit = 8 * time.Second

var _ sqldriver.Connector = (*connector)(nil)

// connector is a sqldriver.Connector whose connections ask the server to stop a
// statement if its context is canceled, and then wait for the server's answer, which
// says whether that happened.
//
// By itself, go-sql-driver closes the connection, and sends nothing to the server. The
// server usually notices that only when the statement has ended, and its changes are
// kept.
type connector struct {
	sqldriver.Connector
	log   *slog.Logger
	grace *shutdown.Grace

	// limit is how long to wait for the server's answer. See cancelLimit.
	limit time.Duration

	// multi is true if a query can have several statements.
	multi bool
}

func (c *connector) cancelLimit() time.Duration {
	return cmp.Or(c.limit, defaultCancelLimit)
}

// Connect implements sqldriver.Connector.
func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	impl, sess, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	return &cancelConn{implConn: impl, connector: c, sess: sess}, nil
}

// connect returns a connection of go-sql-driver. The session is empty if the server
// doesn't say what it is.
func (c *connector) connect(ctx context.Context) (implConn, session, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, session{}, err
	}
	impl, ok := conn.(implConn)
	if !ok {
		_ = conn.Close()
		return nil, session{}, errz.Errorf("unexpected MySQL connection type %T", conn)
	}

	sess, err := readSession(ctx, impl)
	if err != nil {
		if _, ok = errors.AsType[*mysql.MySQLError](err); !ok {
			_ = impl.Close()
			return nil, session{}, err
		}
		// The connection is still good. It's only that its statements can't be stopped.
		c.log.Warn("Failed to get the ID of the MySQL connection", lga.Err, err)
	}
	return impl, sess, nil
}

// session identifies a connection to the server.
type session struct {
	// server is the server's hostname and port, by its own account. The connection ID
	// means something only to that server, and with a load balancer, another connection
	// can be to another server.
	server  string
	id      uint64
	mariaDB bool
}

// readSession returns the session of conn.
func readSession(ctx context.Context, conn implConn) (sess session, err error) {
	rows, err := conn.QueryContext(ctx,
		"SELECT CONNECTION_ID(), CONCAT_WS(':', @@hostname, @@port), @@version", nil)
	if err != nil {
		return sess, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil {
			err = closeErr
		}
	}()

	vals := make([]sqldriver.Value, 3)
	if err = rows.Next(vals); err != nil {
		return sess, err
	}
	strs := make([]string, len(vals))
	for i, val := range vals {
		if b, ok := val.([]byte); ok {
			val = string(b)
		}
		strs[i] = fmt.Sprint(val)
	}
	id, err := strconv.ParseUint(strs[0], 10, 64)
	if err != nil {
		return sess, errz.Wrap(err, "MySQL connection ID")
	}
	return session{id: id, server: strs[1], mariaDB: IsMariaDB(strs[2])}, nil
}

// implConn has the methods of go-sql-driver's connection that database/sql uses.
type implConn interface {
	sqldriver.Conn
	sqldriver.ConnBeginTx
	sqldriver.ConnPrepareContext
	sqldriver.ExecerContext
	sqldriver.NamedValueChecker
	sqldriver.Pinger
	sqldriver.QueryerContext
	sqldriver.SessionResetter
	sqldriver.Validator
}

// cancelConn is a connection of connector. If a call that isn't overridden is canceled,
// such as BeginTx, go-sql-driver closes the connection. That's enough, because none of
// them saves anything.
type cancelConn struct {
	implConn
	connector *connector
	sess      session
}

// ExecContext implements sqldriver.ExecerContext.
func (c *cancelConn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Result, error,
) {
	return c.exec(ctx, query, func(ctx context.Context) (sqldriver.Result, error) {
		return c.implConn.ExecContext(ctx, query, args)
	})
}

// QueryContext implements sqldriver.QueryerContext.
func (c *cancelConn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Rows, error,
) {
	return c.query(ctx, query, func(ctx context.Context) (sqldriver.Rows, error) {
		return c.implConn.QueryContext(ctx, query, args)
	})
}

// PrepareContext implements sqldriver.ConnPrepareContext.
func (c *cancelConn) PrepareContext(ctx context.Context, query string) (sqldriver.Stmt, error) {
	stmt, err := c.implConn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	impl, ok := stmt.(implStmt)
	if !ok {
		_ = stmt.Close()
		return nil, errz.Errorf("unexpected MySQL statement type %T", stmt)
	}
	return &cancelStmt{implStmt: impl, conn: c, query: query}, nil
}

// exec has fn execute query. Arg fn must use the context that it gets.
func (c *cancelConn) exec(ctx context.Context, query string,
	fn func(context.Context) (sqldriver.Result, error),
) (sqldriver.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w := c.watch(ctx)
	res, err := fn(w.implCtx)
	w.finish(err)
	return res, c.canceledErr(ctx, query, err)
}

// query is like exec, but for a query that returns rows.
func (c *cancelConn) query(ctx context.Context, query string,
	fn func(context.Context) (sqldriver.Rows, error),
) (sqldriver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w := c.watch(ctx)
	rows, err := fn(w.implCtx)
	if err != nil {
		w.finish(err)
		return nil, c.canceledErr(ctx, query, err)
	}
	impl, ok := rows.(implRows)
	if !ok {
		w.finish(rows.Close())
		return nil, errz.Errorf("unexpected MySQL rows type %T", rows)
	}
	close(w.streaming)
	return &cancelRows{implRows: impl, ctx: ctx, watch: w}, nil
}

// watch is what looks out for the cancellation of a statement.
type watch struct {
	// implCtx is the context for go-sql-driver. It has the deadline of the statement's
	// own context, but if that's canceled, this one isn't, so that go-sql-driver waits for
	// the server's answer.
	implCtx context.Context //nolint:containedctx // It's only for the statement.

	conn *cancelConn

	// closeImpl cancels implCtx. If the statement is still running, go-sql-driver then
	// closes the connection, without the COM_QUIT that its Close method sends. After a
	// COM_QUIT, the server wouldn't notice that the client is gone.
	closeImpl context.CancelFunc

	// unwatch returns false if the statement's context has ended. Then handleCancel has
	// been called, or is about to be.
	unwatch func() bool

	// streaming is closed when the statement starts to return rows.
	streaming chan struct{}

	// finished is closed when the statement has ended.
	finished chan struct{}

	// handled is closed when handleCancel is done.
	handled chan struct{}

	// killed is true if the server confirmed the request to stop the statement, and
	// pending is true if it got the request, but didn't confirm it. They can be read when
	// handled is closed.
	killed, pending bool
}

// watch starts to look out for the end of ctx, which is that of a statement. The caller
// must call finish when the statement has ended, and close streaming if it returns rows.
func (c *cancelConn) watch(ctx context.Context) *watch {
	w := &watch{
		conn:      c,
		streaming: make(chan struct{}),
		finished:  make(chan struct{}),
		handled:   make(chan struct{}),
	}
	implCtx := context.WithoutCancel(ctx)
	if deadline, ok := ctx.Deadline(); ok {
		w.implCtx, w.closeImpl = context.WithDeadline(implCtx, deadline)
	} else {
		w.implCtx, w.closeImpl = context.WithCancel(implCtx)
	}
	w.unwatch = context.AfterFunc(ctx, func() {
		defer close(w.handled)
		w.handleCancel(ctx)
	})
	return w
}

// finish is called when the statement has ended with err. If it was canceled, finish makes
// sure that the request to stop it can't stop the connection's next statement instead.
func (w *watch) finish(err error) {
	defer w.closeImpl()
	close(w.finished)
	if w.unwatch() {
		return
	}
	<-w.handled
	switch {
	case w.pending:
		_ = w.conn.Close()
	case w.killed && !hasErrCode(err, errNumQueryInterrupted):
		// The statement may have ended before the server got the request. MySQL 5.6 then
		// stops the next one, so give it one.
		ctx, cancel := context.WithTimeout(context.Background(), w.conn.connector.cancelLimit())
		defer cancel()
		_, _ = w.conn.implConn.ExecContext(ctx, "DO 0", nil)
	default:
	}
}

// handleCancel is called when ctx, the context of the statement, has ended. If it was
// canceled, handleCancel asks the server to stop the statement, and waits for it to end.
// If that takes too long, or the server can't be asked, it has go-sql-driver close the
// connection.
func (w *watch) handleCancel(ctx context.Context) {
	if !errors.Is(ctx.Err(), context.Canceled) {
		return // The deadline passed, and implCtx has the same one.
	}

	product := "MySQL"
	if w.conn.sess.mariaDB {
		product = "MariaDB"
	}
	release := w.conn.connector.grace.Hold("Waiting for " + product + " to cancel the statement")
	defer release()
	limitCtx, cancel := context.WithTimeout(context.Background(), w.conn.connector.cancelLimit())
	defer cancel()

	if err := w.kill(limitCtx); err != nil {
		w.conn.connector.log.Warn("Failed to ask "+product+" to cancel the statement", lga.Err, err)
		w.closeImpl()
		return
	}
	select {
	case <-w.finished:
	case <-w.streaming:
		// The rest of the rows isn't needed.
		w.closeImpl()
	case <-limitCtx.Done():
		w.closeImpl()
	}
}

// kill asks the server to stop the statement, unless it ends first. That takes another
// connection, because the server doesn't read from this one while the statement runs.
func (w *watch) kill(ctx context.Context) error {
	want := w.conn.sess
	if want.id == 0 {
		return errz.New("the ID of the connection isn't known")
	}

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	connected := make(chan struct{})
	go func() {
		select {
		case <-w.finished:
			cancel()
		case <-connected:
		}
	}()
	conn, sess, err := w.conn.connector.connect(connCtx)
	close(connected)
	if err == nil {
		defer func() { _ = conn.Close() }()
	}
	select {
	case <-w.finished:
		return nil
	default:
	}
	if err != nil {
		return err
	}
	if sess.server != want.server {
		return errz.Errorf("the connection is to server %q, but the statement is running on %q",
			sess.server, want.server)
	}

	_, err = conn.ExecContext(ctx, "KILL QUERY "+strconv.FormatUint(want.id, 10), nil)
	_, refused := errors.AsType[*mysql.MySQLError](err)
	w.killed = err == nil
	w.pending = err != nil && !refused
	return err
}

// implStmt has the methods of go-sql-driver's prepared statement that database/sql uses.
type implStmt interface {
	sqldriver.Stmt
	sqldriver.StmtExecContext
	sqldriver.StmtQueryContext
	sqldriver.NamedValueChecker
}

// cancelStmt is a prepared statement of a cancelConn.
type cancelStmt struct {
	implStmt
	conn  *cancelConn
	query string
}

// ExecContext implements sqldriver.StmtExecContext.
func (s *cancelStmt) ExecContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	return s.conn.exec(ctx, s.query, func(ctx context.Context) (sqldriver.Result, error) {
		return s.implStmt.ExecContext(ctx, args)
	})
}

// QueryContext implements sqldriver.StmtQueryContext.
func (s *cancelStmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return s.conn.query(ctx, s.query, func(ctx context.Context) (sqldriver.Rows, error) {
		return s.implStmt.QueryContext(ctx, args)
	})
}

// implRows has the methods of go-sql-driver's rows that database/sql uses. If one
// is missing here, database/sql can't use it.
type implRows interface {
	sqldriver.RowsNextResultSet
	sqldriver.RowsColumnScanner
	sqldriver.RowsColumnTypeDatabaseTypeName
	sqldriver.RowsColumnTypeNullable
	sqldriver.RowsColumnTypePrecisionScale
	sqldriver.RowsColumnTypeScanType
}

// cancelRows is the result of a query of a cancelConn.
type cancelRows struct {
	implRows
	ctx   context.Context //nolint:containedctx // Close has no ctx parameter.
	watch *watch
}

// NextRow implements sqldriver.RowsColumnScanner. Because go-sql-driver implements that,
// database/sql doesn't call Next.
func (r *cancelRows) NextRow() error {
	// If the query can write, see driveri.QueryMayWrite.
	return r.watch.conn.canceledErr(r.ctx, "", r.implRows.NextRow())
}

// NextResultSet implements sqldriver.RowsNextResultSet.
func (r *cancelRows) NextResultSet() error {
	return r.watch.conn.canceledErr(r.ctx, "", r.implRows.NextResultSet())
}

// Close implements sqldriver.Rows. If the context of the query is done, it closes the
// connection, so that it doesn't wait for the rest of the results.
//
// handleCancel has go-sql-driver do that, but go-sql-driver doesn't always. It has a
// goroutine for each connection that closes the connection when the context is done. If
// the query is canceled right after it starts, that goroutine may not be waiting for the
// context yet. It then sees the cancellation and the closing of the rows at the same
// time, and picks one at random. Any other call with a context closes the connection if
// the context of the previous query is done.
func (r *cancelRows) Close() error {
	if r.ctx.Err() == nil {
		err := r.implRows.Close()
		r.watch.finish(err)
		return r.watch.conn.canceledErr(r.ctx, "", err)
	}

	<-r.watch.handled
	impl := r.watch.conn.implConn
	_, _ = impl.PrepareContext(r.watch.implCtx, "")
	_ = impl.Close() // Does nothing if the connection is closed.
	r.watch.finish(r.implRows.Close())
	return r.ctx.Err()
}

// canceledErr returns the error to report for query, which ended with err. That's err,
// unless ctx was canceled. Then it's a driver.CanceledWriteError if query may have
// changed something all the same, and otherwise it wraps context.Canceled. The query is
// empty if it only reads.
func (c *cancelConn) canceledErr(ctx context.Context, query string, err error) error {
	if err == nil || !errors.Is(ctx.Err(), context.Canceled) ||
		errors.Is(err, sqldriver.ErrBadConn) || errors.Is(err, sqldriver.ErrSkip) || errors.Is(err, io.EOF) {
		// ErrBadConn means that the server didn't get the query, and ErrSkip that
		// database/sql has to prepare it.
		return err
	}

	myErr, answered := errors.AsType[*mysql.MySQLError](err)
	answered = answered && !endsSession(myErr)
	if answered && myErr.Number == errNumQueryInterrupted {
		err = errz.Wrap(ctx.Err(), myErr.Message)
	}

	var saved bool
	switch toks, tokErr := sqlsplit.Tokens(query, sqlsplit.MySQL()); {
	case tokErr != nil || (c.connector.multi && hasSeveral(toks)):
		saved = true
	case answered:
		saved = commitsPartway(toks)
	default:
		saved = mayWrite(toks)
	}
	if !saved {
		return err
	}
	if !errors.Is(err, context.Canceled) {
		// For example, the connection was lost.
		err = errz.Wrap(ctx.Err(), err.Error())
	}
	return driver.NewCanceledWriteError(err)
}

// endsSession returns true if err says that the server closes the connection. That's not
// an answer to a statement: it can come after the statement was committed.
func endsSession(err *mysql.MySQLError) bool {
	switch err.Number {
	case errNumConnKilled, errNumSessionKilled, errNumClientTimeout:
		return true
	default:
		// Class 08 is a connection exception, such as ER_SERVER_SHUTDOWN.
		return string(err.SQLState[:2]) == "08"
	}
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	if !started {
		// The error of cancelConn.QueryContext says it.
		return false
	}
	toks, err := sqlsplit.Tokens(query, sqlsplit.MySQL())
	return err != nil || hasSeveral(toks) || mayWrite(toks)
}

// readVerbs are the first tokens of the statements that only read, unless they have an
// INTO, an UPDATE or a DELETE.
var readVerbs = []string{
	"SELECT", "WITH", "TABLE", "VALUES", "(", "DO", "USE", "SHOW", "EXPLAIN", "DESCRIBE", "DESC", "HELP",
	"CHECKSUM", "CHECK",
}

// mayWrite returns true if the statement with toks isn't known to only read. It doesn't
// know what a function does.
func mayWrite(toks []string) bool {
	toks = innerStmt(toks)
	if len(toks) == 0 {
		return false
	}
	if !slices.Contains(readVerbs, strings.ToUpper(toks[0])) {
		return true
	}
	for i, tok := range toks {
		switch strings.ToUpper(tok) {
		case "INTO", "DELETE":
			return true
		case "UPDATE":
			// The one of "SELECT ... FOR UPDATE" only locks.
			if !strings.EqualFold(toks[max(i-1, 0)], "FOR") {
				return true
			}
		default:
		}
	}
	return false
}

// commitsPartway returns true if the statement with toks can keep some of its changes
// although the server stopped it. A procedure and a block of MariaDB can have several
// statements, and so can what EXECUTE runs. OPTIMIZE and the like commit after each
// table. DROP does too, except in MySQL 8 and later.
func commitsPartway(toks []string) bool {
	toks = innerStmt(toks)
	if len(toks) == 0 {
		return false
	}
	verb := strings.ToUpper(toks[0])
	switch verb {
	case "CALL", "EXECUTE", "CASE", "FOR", "IF", "LOOP", "REPEAT", "WHILE", "OPTIMIZE", "REPAIR", "GRANT", "REVOKE":
		return true
	case "BEGIN":
		return len(toks) > 1 // It's a block, as in "BEGIN NOT ATOMIC".
	case "DROP", "RENAME", "ALTER", "CREATE":
		if len(toks) < 2 {
			return false
		}
		switch strings.ToUpper(toks[1]) {
		case "DATABASE", "SCHEMA":
			return verb != "CREATE"
		case "USER", "ROLE":
			return slices.Contains(toks, ",")
		default:
			return (verb == "DROP" || verb == "RENAME") && slices.Contains(toks, ",")
		}
	default:
		return false
	}
}

// innerStmt returns the tokens of the statement that a "SET STATEMENT ... FOR" of MariaDB
// runs. If toks aren't those of a SET STATEMENT, it returns toks.
func innerStmt(toks []string) []string {
	if len(toks) == 0 || !strings.EqualFold(toks[0], "SET") {
		return toks
	}
	return toks[setStatementForIndex(toks)+1:]
}

// hasSeveral returns true if toks are those of more than one statement.
func hasSeveral(toks []string) bool {
	i := slices.Index(toks, ";")
	return i >= 0 && i < len(toks)-1
}
