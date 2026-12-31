package sqlserver

import (
	"cmp"
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver"
)

// This file is for statements that are canceled. go-mssqldb then sends the server an
// "attention" over the same connection, and waits for the server to confirm it. There are two
// problems with that:
//
//   - The confirmation doesn't say whether the statement was stopped, or had already finished.
//     The server does say so in the message before it: its CurCmd field is that of the statement
//     if that had finished. But go-mssqldb drops the message. Nothing in the session tells the
//     two apart either: for example, @@ROWCOUNT can be zero for both. So the outcome of a write
//     isn't known, unless it's in a transaction that's still open.
//   - The wait can take longer than sq has to exit.

const (
	// defaultCancelLimit is how long the driver waits for the server's answer to a write that
	// was canceled. It must be less than shutdown.HoldLimit. go-mssqldb usually gives up
	// earlier, after five seconds.
	defaultCancelLimit = 8 * time.Second

	// readCancelLimit is like defaultCancelLimit, but for a statement that saves nothing if
	// it's canceled, and for a rollback after the user has interrupted sq. It must be less than
	// shutdown.BaseLimit.
	readCancelLimit = time.Second
)

// netDialer is an mssql.Dialer that's only for one connection to the server, and can close it.
// mssql.Conn.Close can't be used for that while a statement runs, because it also gives back the
// buffer that the statement uses.
type netDialer struct {
	impl net.Dialer

	// conns has all the network connections. There can be more than one if the server's name has
	// several addresses, or if the server redirects the client to another one.
	conns  []net.Conn
	mu     sync.Mutex // For conns and closed.
	closed bool
}

func newNetDialer(keepAlive time.Duration) *netDialer {
	const defaultKeepAlive = 30 * time.Second // That of go-mssqldb.
	return &netDialer{impl: net.Dialer{KeepAlive: cmp.Or(keepAlive, defaultKeepAlive)}}
}

// DialContext implements mssql.Dialer.
func (d *netDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := d.impl.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	d.conns = append(d.conns, conn)
	return conn, nil
}

// close closes the network connections, which ends whatever go-mssqldb is doing with them.
func (d *netDialer) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	for _, conn := range d.conns {
		_ = conn.Close()
	}
}

// isClosed returns true if close was called.
func (d *netDialer) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// Connect implements sqldriver.Connector.
func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	dialer := newNetDialer(c.keepAlive)
	implConnector := *c.Connector
	implConnector.Dialer = dialer

	// go-mssqldb looks at ctx only during some of the login: not during the TLS handshake, for example.
	stop := context.AfterFunc(ctx, dialer.close)
	impl, err := implConnector.Connect(ctx)
	if !stop() {
		if err == nil {
			_ = impl.Close()
			return nil, ctx.Err()
		}
		return nil, errz.Wrap(ctx.Err(), err.Error())
	}
	if err != nil {
		return nil, err
	}
	implConn, ok := impl.(*mssql.Conn)
	if !ok {
		_ = impl.Close()
		return nil, errz.Errorf("SQL Server driver: unexpected connection type: %T", impl)
	}
	return &conn{Conn: implConn, connector: c, dialer: dialer}, nil
}

// watch is what looks out for the cancellation of a statement.
type watch struct {
	// toks returns the tokens of the statement: see cancelTokens. It can take a while for a large
	// statement, so it's done only if the statement is canceled.
	toks func() []string

	// unwatch returns false if the statement's context has ended. Then handleCancel has been
	// called, or is about to be.
	unwatch func() bool

	// finished is closed when the statement has ended.
	finished chan struct{}

	// handled is closed when handleCancel is done.
	handled chan struct{}

	once sync.Once // For finish.
}

// watch starts to look out for the end of ctx, which is that of the statement in query. The caller
// must call finish when the statement has ended.
func (c *conn) watch(ctx context.Context, query string) *watch {
	w := &watch{
		toks:     sync.OnceValue(func() []string { return cancelTokens(query) }),
		finished: make(chan struct{}),
		handled:  make(chan struct{}),
	}
	w.unwatch = context.AfterFunc(ctx, func() {
		defer close(w.handled)
		c.handleCancel(ctx, w)
	})
	return w
}

// finish is called when the statement has ended. It can be called more than once.
func (w *watch) finish() {
	w.once.Do(func() {
		close(w.finished)
		if !w.unwatch() {
			<-w.handled
		}
	})
}

// handleCancel is called when ctx, the context of w's statement, has ended. By then, go-mssqldb is
// asking the server to stop the statement. If that takes too long, handleCancel closes the
// connection.
func (c *conn) handleCancel(ctx context.Context, w *watch) {
	start, limit := time.Now(), readCancelLimit
	if errors.Is(ctx.Err(), context.Canceled) {
		// This comes first, because it can take a while to get the tokens.
		release := c.connector.grace.Hold("Waiting for SQL Server to cancel the statement")
		defer release()
		if c.maySave(w.toks()) {
			limit = c.connector.writeLimit()
		}
	}
	timer := time.NewTimer(time.Until(start.Add(limit)))
	defer timer.Stop()
	select {
	case <-w.finished:
	case <-timer.C:
		c.connector.log.Debug("SQL Server didn't answer in time to a canceled statement", lga.Timeout, limit)
		c.dialer.close()
	}
}

// writeLimit returns how long to wait for the outcome of a write.
func (c *connector) writeLimit() time.Duration {
	return cmp.Or(c.cancelLimit, defaultCancelLimit)
}

// maySave returns true if a batch with toks may have saved something once it's canceled, even if
// the server doesn't answer.
func (c *conn) maySave(toks []string) bool {
	return mayWrite(toks) && (!c.inTx.Load() || !keepsTx(toks))
}

// canceledErr returns the error to report for w's statement, which ended with err. That's err,
// unless ctx was canceled. Then it's a driver.CanceledWriteError if the statement may have saved
// something all the same, and otherwise it wraps context.Canceled.
//
// It can ask the server for the state of the transaction, so call it before w.finish.
func (c *conn) canceledErr(ctx context.Context, w *watch, err error) error {
	if err == nil || !errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, sqldriver.ErrBadConn) {
		// ErrBadConn means that the server didn't get all of the query, and so doesn't run it.
		return c.closedErr(ctx, err)
	}
	if c.saved(ctx, w.toks(), err) {
		return driver.NewCanceledWriteError(ctxErr(ctx, err))
	}
	return ctxErr(ctx, err)
}

// saved returns true if the statement with toks may have saved something. It was canceled, and
// ended with err.
func (c *conn) saved(ctx context.Context, toks []string, err error) bool {
	switch {
	case !mayWrite(toks):
		return false
	case !keepsTx(toks):
		return true
	case errors.Is(err, context.Canceled) && c.IsValid():
		// The server has confirmed that it got the request, and go-mssqldb has read all of its
		// answer. After any other error, there can be more to read, and go-mssqldb would wait for
		// that before it reads the answer to another query.
		//
		// This is also done for a transaction of BeginTx, because a trigger can end that, and then
		// write something.
		return !c.hasOpenTx(ctx)
	default:
		return !c.inTx.Load()
	}
}

// closedErr returns err, which a statement with ctx ended with. If the driver closed the connection
// because ctx had ended, the error wraps that of ctx.
func (c *conn) closedErr(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil || !c.dialer.isClosed() {
		return err
	}
	return ctxErr(ctx, err)
}

// ctxErr returns an error for err that wraps the error of ctx, which has ended.
func ctxErr(ctx context.Context, err error) error {
	if errors.Is(err, ctx.Err()) {
		return err
	}
	// For example, the connection was closed.
	return errz.Wrap(ctx.Err(), err.Error())
}

// IsValid implements sqldriver.Validator. go-mssqldb doesn't always notice that the connection was
// closed.
func (c *conn) IsValid() bool {
	return !c.dialer.isClosed() && c.Conn.IsValid()
}

// hasOpenTx returns true if the server says that the connection's session has an open transaction.
// The statement before it was canceled, and so was ctx.
func (c *conn) hasOpenTx(ctx context.Context) bool {
	count, err := c.tranCount(context.WithoutCancel(ctx))
	if err != nil {
		c.connector.log.Debug("Failed to get the number of open transactions", lga.Err, err)
		return false
	}
	return count > 0
}

// tranCount returns the number of open transactions.
func (c *conn) tranCount(ctx context.Context) (count int64, err error) {
	prepared, err := c.Conn.PrepareContext(ctx, "SELECT @@TRANCOUNT")
	if err != nil {
		return 0, err
	}
	queryer, ok := prepared.(sqldriver.StmtQueryContext)
	if !ok {
		return 0, errz.Errorf("SQL Server driver: unexpected statement type: %T", prepared)
	}
	result, err := queryer.QueryContext(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, result.Close()) }()
	dest := make([]sqldriver.Value, 1)
	if len(result.Columns()) != len(dest) {
		return 0, errz.New("server didn't return the number of open transactions") // See noExecSettings.
	}
	if err = result.Next(dest); err != nil {
		return 0, err
	}
	if count, ok = dest[0].(int64); !ok {
		return 0, errz.Errorf("unexpected type of @@TRANCOUNT: %T", dest[0])
	}
	return count, nil
}

// Ping implements sqldriver.Pinger.
func (c *conn) Ping(ctx context.Context) error {
	w := c.watch(ctx, "")
	defer w.finish()
	return c.canceledErr(ctx, w, c.Conn.Ping(ctx))
}

// BeginTx implements sqldriver.ConnBeginTx.
func (c *conn) BeginTx(ctx context.Context, opts sqldriver.TxOptions) (sqldriver.Tx, error) {
	w := c.watch(ctx, "")
	defer w.finish()
	var impl sqldriver.Tx
	_, err := c.untilInterrupted("Waiting for SQL Server to begin a transaction", readCancelLimit, func() (err error) {
		impl, err = c.Conn.BeginTx(ctx, opts)
		return err
	})
	if err != nil {
		return nil, c.canceledErr(ctx, w, err)
	}
	c.inTx.Store(true)
	return &tx{Tx: impl, conn: c, ctx: ctx}, nil
}

// PrepareContext implements sqldriver.ConnPrepareContext.
func (c *conn) PrepareContext(ctx context.Context, query string) (sqldriver.Stmt, error) {
	prepared, err := c.Conn.PrepareContext(ctx, query) // Sends nothing to the server.
	if err != nil {
		return nil, err
	}
	impl, ok := prepared.(*mssql.Stmt)
	if !ok {
		return prepared, nil // It's for a bulk copy, which sq doesn't use.
	}
	return &stmt{Stmt: impl, conn: c, query: query}, nil
}

// tx is a transaction of a conn.
type tx struct {
	sqldriver.Tx
	conn *conn
	ctx  context.Context //nolint:containedctx // go-mssqldb uses it for the commit too.
}

// Commit implements sqldriver.Tx. If the user interrupts sq, and the server doesn't say in time that
// the transaction was committed, the error is a driver.CanceledWriteError.
func (t *tx) Commit() error {
	defer t.conn.inTx.Store(false)
	w := t.conn.watch(t.ctx, "COMMIT")
	defer w.finish()
	cut, err := t.conn.untilInterrupted("Waiting for SQL Server to commit the transaction",
		t.conn.connector.writeLimit(), t.Tx.Commit)
	if cut {
		return driver.NewCanceledWriteError(err)
	}
	return t.conn.canceledErr(t.ctx, w, err)
}

// Rollback implements sqldriver.Tx. It can take as long as the changes did. If the user interrupts
// sq, Rollback doesn't wait for that, and closes the connection. Then the server rolls back the
// transaction by itself.
func (t *tx) Rollback() error {
	defer t.conn.inTx.Store(false)
	cut, err := t.conn.untilInterrupted("Waiting for SQL Server to roll back the changes",
		readCancelLimit, t.Tx.Rollback)
	if t.ctx.Err() != nil {
		// go-mssqldb hasn't waited for the server's answer, so the connection can't be used again.
		t.conn.dialer.close()
	}
	if cut {
		t.conn.connector.log.Debug("Cut the rollback short", lga.Err, err)
		return nil
	}
	return err
}

// untilInterrupted calls fn, which uses the connection. It's for work whose context isn't canceled if
// the user interrupts sq. After that, fn has up to limit to finish, and sq says msg if it waits. If
// that isn't enough, untilInterrupted closes the connection. Then, if fn fails, cut is true, and err
// wraps context.Canceled.
func (c *conn) untilInterrupted(msg string, limit time.Duration, fn func() error) (cut bool, err error) {
	done := make(chan error, 1)
	go func() { done <- errz.Guard(c.connector.log, msg, fn) }()
	select {
	case err = <-done:
		return false, err
	case <-c.connector.grace.Interrupted():
	}

	release := c.connector.grace.Hold(msg)
	defer release()
	select {
	case err = <-done:
		return false, err
	case <-time.After(limit):
	}
	c.dialer.close()
	if err = <-done; err == nil {
		return false, nil
	}
	return true, errz.Wrap(context.Canceled, err.Error())
}

// stmt is a statement of a conn.
type stmt struct {
	*mssql.Stmt
	conn  *conn
	query string
}

// ExecContext implements sqldriver.StmtExecContext.
func (s *stmt) ExecContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w := s.conn.watch(ctx, s.query)
	defer w.finish()
	res, err := s.Stmt.ExecContext(ctx, args)
	if err != nil {
		return nil, s.conn.canceledErr(ctx, w, err)
	}
	return res, nil
}

// QueryContext implements sqldriver.StmtQueryContext.
func (s *stmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w := s.conn.watch(ctx, s.query)
	result, err := s.Stmt.QueryContext(ctx, args)
	if err != nil {
		defer w.finish()
		return nil, s.conn.canceledErr(ctx, w, err)
	}
	impl, ok := result.(*mssql.Rows)
	if !ok {
		defer w.finish()
		_ = result.Close()
		return nil, errz.Errorf("SQL Server driver: unexpected rows type: %T", result)
	}
	return &rows{Rows: impl, conn: s.conn, ctx: ctx, watch: w}, nil
}

// rows is the result of a query of a conn.
type rows struct {
	*mssql.Rows
	conn  *conn
	ctx   context.Context //nolint:containedctx // The methods have no ctx parameter.
	watch *watch
}

// Next implements sqldriver.Rows.
func (r *rows) Next(dest []sqldriver.Value) error {
	// If the query can write, see driveri.QueryMayWrite.
	return r.conn.rowsErr(r.ctx, r.Rows.Next(dest))
}

// Close implements sqldriver.Rows. It asks the server to stop the query, if that's still running.
func (r *rows) Close() error {
	defer r.watch.finish()
	return r.conn.rowsErr(r.ctx, r.Rows.Close())
}

// rowsErr returns the error to report for err, which is from the rows of a query with ctx.
func (c *conn) rowsErr(ctx context.Context, err error) error {
	if err == nil || isEnd(err) {
		return err
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctxErr(ctx, err)
	}
	return c.closedErr(ctx, err)
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	// If the query hasn't started to return its result, its error says it: see canceledErr.
	return started && mayWrite(cancelTokens(query))
}

// unknownToken is the token of a batch that sq can't read.
const unknownToken = "?"

// cancelTokens is like batchTokens, but if sq can't read query, it returns unknownToken, for which
// mayWrite is true.
func cancelTokens(query string) []string {
	toks, err := tokens(query)
	if err != nil {
		return []string{unknownToken}
	}
	return toks
}

// writeWords are the tokens that a statement has if it writes. A batch can have several statements,
// with nothing in between, so mayWrite looks for them anywhere.
var writeWords = []string{
	"INSERT", "UPDATE", "DELETE", "MERGE", "INTO", "TRUNCATE", "CREATE", "ALTER", "DROP", "EXEC", "EXECUTE",
	"GRANT", "REVOKE", "DENY", "ENABLE", "DISABLE", "COMMIT", "DBCC", "BACKUP", "RESTORE", "WRITETEXT",
	"UPDATETEXT", "RECONFIGURE", "SIGNATURE", "SENSITIVITY",
	"SEND", "RECEIVE", "DIALOG", "CONVERSATION", // Those of Service Broker.
}

// readVerbs are the first tokens of a batch that only reads, unless it has one of writeWords. Any
// other word can be the name of a procedure.
var readVerbs = []string{
	"SELECT", "WITH", "(", "DECLARE", "SET", "PRINT", "USE", "IF", "WHILE", "BEGIN", "WAITFOR", "ROLLBACK",
	"RAISERROR", "THROW", "RETURN", "OPEN", "FETCH", "CLOSE", "DEALLOCATE",
}

// mayWrite returns true if the batch with toks isn't known to only read. It doesn't know what a
// function does, or a query that another server runs, as with OPENQUERY.
func mayWrite(toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	return !hasWord(toks[:1], readVerbs) || hasWord(toks, writeWords) || hasNextValue(toks)
}

// hasNextValue returns true if toks have a NEXT VALUE FOR, which changes a sequence.
func hasNextValue(toks []string) bool {
	for i := 1; i < len(toks); i++ {
		if strings.EqualFold(toks[i], "VALUE") && hasWord(toks[i-1:i], []string{"NEXT"}) {
			return true
		}
	}
	return false
}

// txWords are the tokens of the statements that can begin or end a transaction, or run a statement
// that does.
var txWords = []string{
	"BEGIN", "COMMIT", "ROLLBACK", "EXEC", "EXECUTE", "IMPLICIT_TRANSACTIONS", "ANSI_DEFAULTS",
}

// keepsTx returns true if the batch with toks runs in one and the same transaction, if one is open
// before it, or after it. That's not so if a trigger ends the transaction.
func keepsTx(toks []string) bool {
	return len(toks) > 0 && (hasWord(toks[:1], readVerbs) || hasWord(toks[:1], writeWords)) &&
		!hasWord(toks, txWords)
}

// hasWord returns true if toks have one of words, which are in upper case. In T-SQL, a word can come
// right after a number, as in "SELECT 1INSERT INTO t ...", and the two are one token.
func hasWord(toks, words []string) bool {
	return slices.ContainsFunc(toks, func(tok string) bool {
		tok = strings.ToUpper(tok)
		if tok[0] >= '0' && tok[0] <= '9' {
			return slices.ContainsFunc(words, func(word string) bool { return strings.HasSuffix(tok, word) })
		}
		return slices.Contains(words, tok)
	})
}
