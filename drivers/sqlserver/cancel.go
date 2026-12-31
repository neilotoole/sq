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
	// conns has all the network connections. There can be more than one if the server's name has
	// several addresses, or if the server redirects the client to another one.
	conns  []net.Conn
	impl   net.Dialer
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

// Connect implements sqldriver.Connector.
func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	dialer := newNetDialer(c.keepAlive)
	implConnector := *c.Connector
	implConnector.Dialer = dialer

	// go-mssqldb doesn't look at ctx while it logs in.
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
	w := &watch{finished: make(chan struct{}), handled: make(chan struct{})}
	w.unwatch = context.AfterFunc(ctx, func() {
		defer close(w.handled)
		c.handleCancel(ctx, query, w.finished)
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

// handleCancel is called when ctx, the context of the statement in query, has ended. By then,
// go-mssqldb is asking the server to stop the statement. If that takes too long, handleCancel
// closes the connection.
func (c *conn) handleCancel(ctx context.Context, query string, finished <-chan struct{}) {
	start, limit := time.Now(), readCancelLimit
	if errors.Is(ctx.Err(), context.Canceled) && c.maySave(batchTokens(query)) {
		limit = cmp.Or(c.connector.cancelLimit, defaultCancelLimit)
		release := c.connector.grace.Hold("Waiting for SQL Server to cancel the statement")
		defer release()
	}
	timer := time.NewTimer(time.Until(start.Add(limit))) // It can take a while to read a large query.
	defer timer.Stop()
	select {
	case <-finished:
	case <-timer.C:
		c.connector.log.Debug("SQL Server didn't answer in time to a canceled statement", lga.Timeout, limit)
		c.dialer.close()
	}
}

// maySave returns true if a batch with toks may have saved something once it's canceled, even if
// the server doesn't answer.
func (c *conn) maySave(toks []string) bool {
	return mayWrite(toks) && (!c.inTx.Load() || !keepsTx(toks))
}

// canceledErr returns the error to report for query, which ended with err. That's err, unless ctx
// was canceled. Then it's a driver.CanceledWriteError if query may have saved something all the
// same, and otherwise it wraps context.Canceled. The query is empty if it only reads.
//
// It can ask the server for the state of the transaction, so call it before watch.finish.
func (c *conn) canceledErr(ctx context.Context, query string, err error) error {
	if err == nil || !errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, sqldriver.ErrBadConn) {
		// ErrBadConn means that the server didn't get all of the query, and so doesn't run it.
		return err
	}

	toks := batchTokens(query)
	saved := c.maySave(toks) && (!keepsTx(toks) || !c.hasOpenTx(ctx))
	if !errors.Is(err, context.Canceled) {
		// For example, the connection was closed. If it's the server's own error for a batch, an
		// earlier statement of that may have been saved.
		err = errz.Wrap(ctx.Err(), err.Error())
	}
	if saved {
		return driver.NewCanceledWriteError(err)
	}
	return err
}

// hasOpenTx returns true if the server says that the connection's session has an open transaction.
// The statement before it was canceled, and so was ctx.
func (c *conn) hasOpenTx(ctx context.Context) bool {
	if !c.IsValid() {
		return false
	}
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
	return c.canceledErr(ctx, "", c.Conn.Ping(ctx))
}

// BeginTx implements sqldriver.ConnBeginTx.
func (c *conn) BeginTx(ctx context.Context, opts sqldriver.TxOptions) (sqldriver.Tx, error) {
	w := c.watch(ctx, "")
	defer w.finish()
	impl, err := c.Conn.BeginTx(ctx, opts)
	if err != nil {
		return nil, c.canceledErr(ctx, "", err)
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

// Commit implements sqldriver.Tx.
func (t *tx) Commit() error {
	const query = "COMMIT"
	w := t.conn.watch(t.ctx, query)
	defer w.finish()
	err := t.conn.canceledErr(t.ctx, query, t.Tx.Commit())
	t.conn.inTx.Store(false)
	return err
}

// Rollback implements sqldriver.Tx. It can take as long as the changes did. If the user interrupts
// sq, Rollback doesn't wait for that, and closes the connection. Then the server rolls back the
// transaction by itself.
func (t *tx) Rollback() error {
	t.conn.inTx.Store(false)
	done := make(chan error, 1)
	go func() { done <- t.Tx.Rollback() }()
	select {
	case err := <-done:
		return err
	case <-t.conn.connector.grace.Interrupted():
	}
	select {
	case err := <-done:
		return err
	case <-time.After(readCancelLimit):
	}
	t.conn.dialer.close()
	t.conn.connector.log.Debug("Cut the rollback short", lga.Err, <-done)
	return nil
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
		return nil, s.conn.canceledErr(ctx, s.query, err)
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
		return nil, s.conn.canceledErr(ctx, s.query, err)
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
	if isEnd(err) {
		return err
	}
	return c.canceledErr(ctx, "", err)
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	// If the query hasn't started to return its result, its error says it: see canceledErr.
	return started && mayWrite(batchTokens(query))
}

// writeWords are the tokens that a statement has if it writes. A batch can have several statements,
// with nothing in between, so mayWrite looks for them anywhere.
var writeWords = []string{
	"INSERT", "UPDATE", "DELETE", "MERGE", "INTO", "TRUNCATE", "CREATE", "ALTER", "DROP", "EXEC", "EXECUTE",
	"GRANT", "REVOKE", "DENY", "ENABLE", "DISABLE", "COMMIT", "DBCC", "BACKUP", "RESTORE", "WRITETEXT",
	"UPDATETEXT", "SEND", "RECEIVE",
}

// readVerbs are the first tokens of a batch that only reads, unless it has one of writeWords. Any
// other word can be the name of a procedure.
var readVerbs = []string{
	"SELECT", "WITH", "(", "DECLARE", "SET", "PRINT", "USE", "IF", "WHILE", "BEGIN", "WAITFOR", "ROLLBACK",
	"RAISERROR", "THROW", "RETURN", "OPEN", "FETCH", "CLOSE", "DEALLOCATE",
}

// mayWrite returns true if the batch with toks isn't known to only read. It doesn't know what a
// function does.
func mayWrite(toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	return !hasToken(readVerbs, toks[0]) ||
		slices.ContainsFunc(toks, func(tok string) bool { return hasToken(writeWords, tok) })
}

// txWords are the tokens of the statements that can begin or end a transaction, or run a statement
// that does.
var txWords = []string{
	"BEGIN", "COMMIT", "ROLLBACK", "EXEC", "EXECUTE", "IMPLICIT_TRANSACTIONS", "ANSI_DEFAULTS",
}

// keepsTx returns true if the batch with toks runs in one and the same transaction, if one is open
// before it, or after it.
func keepsTx(toks []string) bool {
	return len(toks) > 0 && (hasToken(readVerbs, toks[0]) || hasToken(writeWords, toks[0])) &&
		!slices.ContainsFunc(toks, func(tok string) bool { return hasToken(txWords, tok) })
}

// hasToken returns true if words, which are in upper case, has tok.
func hasToken(words []string, tok string) bool {
	return slices.Contains(words, strings.ToUpper(tok))
}
