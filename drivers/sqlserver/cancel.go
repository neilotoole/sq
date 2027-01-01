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
	"unicode"
	"unicode/utf8"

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
	// was canceled. It must be less than shutdown.HoldLimit. go-mssqldb has a limit of its own:
	// five seconds for the rest of the current response, and five more if it has to read another.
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
	mu     sync.Mutex // For conns, closed and hasTCP.
	closed bool

	// hasTCP is true if there has been a connection to a server. A connection for UDP is only for
	// looking up the port of a named instance.
	hasTCP bool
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
	d.hasTCP = d.hasTCP || strings.HasPrefix(network, "tcp")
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

// hasCut returns true if err only says that close has closed a connection to a server.
func (d *netDialer) hasCut(err error) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	// go-mssqldb doesn't always wrap the error, so this goes by its text.
	return d.closed && d.hasTCP && strings.Contains(err.Error(), net.ErrClosed.Error())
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
		return nil, c.connectErr(ctx, dialer, err)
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

// connectErr returns the error to report for err, which connecting with dialer ended with after ctx
// had ended. If err says what was wrong, such as that the server's name wasn't found, that's kept.
func (c *connector) connectErr(ctx context.Context, dialer *netDialer, err error) error {
	if dialer.hasCut(err) {
		return c.ctxErr(ctx, err)
	}
	if errors.Is(err, ctx.Err()) {
		return err
	}
	return errz.Wrap(ctx.Err(), err.Error())
}

// Close implements sqldriver.Conn.
func (c *conn) Close() error {
	if !c.IsValid() {
		// go-mssqldb may still be reading from the connection. mssql.Conn.Close would let another
		// connection use the buffer that it reads into.
		c.dialer.close()
		return nil
	}
	return c.Conn.Close()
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
		return driver.NewCanceledWriteError(c.connector.ctxErr(ctx, err))
	}
	return c.connector.ctxErr(ctx, err)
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
		count, err := c.tranCount(context.WithoutCancel(ctx))
		if err == nil {
			return count == 0
		}
		c.connector.log.Debug("Failed to get the number of open transactions", lga.Err, err)
		if errz.Has[mssql.Error](err) {
			// go-mssqldb returns this if it has seen that the server ended the transaction.
			return true
		}
		// For example, there was no time left for the answer: see handleCancel.
	}
	return !c.inTx.Load()
}

// closedErr returns err, which a statement with ctx ended with. If the driver closed the connection
// because ctx had ended, the error wraps that of ctx.
func (c *conn) closedErr(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil || !c.dialer.isClosed() {
		return err
	}
	return c.connector.ctxErr(ctx, err)
}

// ctxErr returns an error for err that wraps the error of ctx, which has ended. If that's because a
// deadline has passed, the driver must have closed the connection to the server.
func (c *connector) ctxErr(ctx context.Context, err error) error {
	if errors.Is(err, ctx.Err()) {
		return err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The user sees this error, and err only says that the connection was closed.
		c.log.Debug("SQL Server didn't answer before the deadline", lga.Err, err)
		return errz.Wrap(ctx.Err(), "SQL Server didn't answer in time")
	}
	return errz.Wrap(ctx.Err(), err.Error())
}

// IsValid implements sqldriver.Validator. go-mssqldb doesn't always notice that the connection was
// closed.
func (c *conn) IsValid() bool {
	return !c.dialer.isClosed() && c.Conn.IsValid()
}

// tranCount returns the number of transactions that the connection's session has open.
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
	defer func() { _ = result.Close() }()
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
	// Read the end of the result too. Otherwise, Close asks the server to stop the query, and waits
	// for the answer. An error doesn't matter anymore.
	_ = result.Next(dest)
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
	if err != nil && t.conn.connector.isInterrupted() && !isAnswer(err) {
		// For example, the connection was lost while sq waited for the outcome.
		return driver.NewCanceledWriteError(errz.Wrap(context.Canceled, err.Error()))
	}
	return t.conn.canceledErr(t.ctx, w, err)
}

// isInterrupted returns true if the user has interrupted sq.
func (c *connector) isInterrupted() bool {
	select {
	case <-c.grace.Interrupted():
		return true
	default:
		return false
	}
}

// isAnswer returns true if err, which a COMMIT ended with, means that nothing was committed.
func isAnswer(err error) bool {
	if errors.Is(err, sqldriver.ErrBadConn) {
		return true // The server didn't get the COMMIT.
	}
	// The server closes the connection after a ServerError, which also holds an Error.
	return errz.Has[mssql.Error](err) && !errz.Has[mssql.ServerError](err)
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
		return c.connector.ctxErr(ctx, err)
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

// cancelTokens is like batchTokens, but the name of a variable or a temporary table is one token, such
// as @update. If sq can't read query, cancelTokens returns unknownToken, for which mayWrite is true.
func cancelTokens(query string) []string {
	// The server takes a zero-width space for a space.
	toks, err := tokens(strings.ReplaceAll(query, "\u200b", " "))
	if err != nil {
		return []string{unknownToken}
	}
	joined := make([]string, 0, len(toks))
	for _, tok := range toks {
		if last := len(joined) - 1; last >= 0 && strings.Trim(joined[last], "@#") == "" {
			joined[last] += tok
			continue
		}
		joined = append(joined, tok)
	}
	return joined
}

// writeWords are the tokens that a statement has if it writes. A batch can have several statements,
// with nothing in between, so mayWrite looks for them anywhere. They're all reserved, so none can be
// the name of a column, unless that's quoted. For the others, see writePhrases and isReceive.
var writeWords = []string{
	"INSERT", "UPDATE", "DELETE", "MERGE", "INTO", "TRUNCATE", "CREATE", "ALTER", "DROP", "EXEC", "EXECUTE",
	"GRANT", "REVOKE", "DENY", "COMMIT", "DBCC", "BACKUP", "RESTORE", "WRITETEXT", "UPDATETEXT", "RECONFIGURE",
	"ADD",     // As in ADD SIGNATURE and ADD SENSITIVITY CLASSIFICATION.
	"TRIGGER", // As in ENABLE TRIGGER.
}

// writePhrases are like writeWords, for statements that have no reserved word of their own.
var writePhrases = [][]string{
	{"NEXT", "VALUE", "FOR"}, // Changes a sequence.

	// Those of Service Broker.
	{"SEND", "ON", "CONVERSATION"},
	{"BEGIN", "DIALOG"},
	{"BEGIN", "CONVERSATION"},
	{"MOVE", "CONVERSATION"},
	{"GET", "CONVERSATION", "GROUP"},
}

// writeVerbs are the first tokens of statements that write, and don't start with one of writeWords.
var writeVerbs = []string{"ENABLE", "DISABLE", "SEND", "RECEIVE"}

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
	if !hasWord(toks[:1], readVerbs) {
		return true
	}
	for i := range toks {
		switch rest := toks[i:]; {
		case isPhrase(rest, "MERGE", "JOIN"), isPhrase(rest, "MERGE", "UNION"):
			// It's a hint for a query.
		case hasWord(rest[:1], writeWords), isReceive(toks, i), isEndConversation(rest):
			return true
		default:
			if slices.ContainsFunc(writePhrases, func(p []string) bool { return isPhrase(rest, p...) }) {
				return true
			}
		}
	}
	return false
}

var (
	// notBeforeReceive are tokens that can come before the name of a column, but not before a
	// statement. ON isn't one: a statement can come after SET NOCOUNT ON.
	notBeforeReceive = []string{
		"SELECT", "DISTINCT", "BY", "WHERE", "HAVING", "AND", "OR", "NOT", "CASE", "WHEN", "AS",
		".", ",", "=", "<", ">", "+", "-", "*", "/", "%",
	}

	// notAfterReceive are tokens that can come after the name of a column, but not after the RECEIVE
	// of a statement. A minus sign isn't one: a statement can have "RECEIVE -priority AS p".
	notAfterReceive = []string{
		"FROM", "AS", "IS", "IN", "LIKE", "BETWEEN", "NOT", "AND", "OR", "WHERE", "GROUP", "ORDER", "THEN", "ELSE",
		"END", "ASC", "DESC", "COLLATE", ".", ",", ")", "=", "<", ">", "/", "%", ";",
	}

	// afterColName are tokens that can come after the name that a query gives to a column.
	afterColName = []string{
		"FROM", "WHERE", "GROUP", "HAVING", "ORDER", "UNION", "EXCEPT", "INTERSECT", "OPTION", "FOR", ",", ")", ";",
	}
)

// isEndConversation returns true if toks may start with an END CONVERSATION statement, which has the
// conversation's handle next. A query can have the same two words, as in "CASE ... END conversation",
// which gives a name to a column.
func isEndConversation(toks []string) bool {
	return isPhrase(toks, "END", "CONVERSATION") && len(toks) > 2 && !hasWord(toks[2:3], afterColName)
}

// isReceive returns true if a RECEIVE statement may start at toks[i], which reads messages from a
// queue and removes them. RECEIVE can also be the name of a column.
func isReceive(toks []string, i int) bool {
	if !isPhrase(toks[i:], "RECEIVE") || len(toks) == i+1 {
		return false
	}
	// Not with hasWord: a number can come next, as in "RECEIVE $1AS p".
	if slices.Contains(notAfterReceive, strings.ToUpper(toks[i+1])) {
		return false
	}
	afterNumber := len(toks[i]) > len("RECEIVE") // See isWord.
	return i == 0 || afterNumber || !hasWord(toks[i-1:i], notBeforeReceive)
}

// txWords are the tokens of the statements that can begin or end a transaction, or run a statement
// that does.
var txWords = []string{
	"BEGIN", "COMMIT", "ROLLBACK", "EXEC", "EXECUTE", "IMPLICIT_TRANSACTIONS", "ANSI_DEFAULTS",
}

// keepsTx returns true if the batch with toks runs in one and the same transaction, if one is open
// before it, or after it. That's not so if a trigger ends the transaction.
func keepsTx(toks []string) bool {
	return len(toks) > 0 && !hasWord(toks, txWords) &&
		(hasWord(toks[:1], readVerbs) || hasWord(toks[:1], writeWords) || hasWord(toks[:1], writeVerbs))
}

// hasWord returns true if toks have one of words, which are in upper case.
func hasWord(toks, words []string) bool {
	return slices.ContainsFunc(toks, func(tok string) bool {
		tok = strings.ToUpper(tok)
		return slices.ContainsFunc(words, func(word string) bool { return isWord(tok, word) })
	})
}

// isPhrase returns true if toks start with words, which are in upper case.
func isPhrase(toks []string, words ...string) bool {
	if len(toks) < len(words) {
		return false
	}
	for i, word := range words {
		if !isWord(strings.ToUpper(toks[i]), word) {
			return false
		}
	}
	return true
}

// isWord returns true if tok is word. Both are in upper case. In T-SQL, a word can come right after a
// number, as in "SELECT 1INSERT INTO t ...", and the two are one token. The number can start with a
// currency sign.
func isWord(tok, word string) bool {
	if tok == word {
		return true
	}
	first, _ := utf8.DecodeRuneInString(tok)
	return (unicode.IsDigit(first) || unicode.Is(unicode.Sc, first)) && strings.HasSuffix(tok, word)
}
