package postgres

import (
	"cmp"
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

const (
	// defaultCancelLimit is how long the driver waits for the server's answer to a
	// statement that was canceled. It must be less than shutdown.HoldLimit.
	defaultCancelLimit = 8 * time.Second

	// cancelSettle is how long the driver waits after it asks the server to cancel a
	// statement. The server acknowledges the request before it acts on it. So without
	// the wait, it could cancel the connection's next statement instead. The value is
	// the one that pgx uses.
	cancelSettle = 100 * time.Millisecond

	cancelMsg = "Waiting for Postgres to cancel the statement"

	// committingKey is in the custom data of a connection while tx.Commit runs. A commit
	// is usually quick, and to close the connection doesn't stop it. So the driver waits
	// for the server's answer, even if the server can't be asked to cancel the commit.
	committingKey = "sq_committing"
)

var _ ctxwatch.Handler = (*cancelHandler)(nil)

// cancelHandler is what pgx calls when the context of a statement ends. If it was
// canceled, cancelHandler asks the server to cancel the statement, and lets pgx wait
// for the server's answer, which says whether that happened. By default, pgx closes the
// connection instead, and then the outcome isn't known.
//
// There's one for each connection, and pgx calls HandleUnwatchAfterCancel after each
// HandleCancel.
//
// It differs from [pgconn.CancelRequestContextWatcherHandler] in that it doesn't wait if
// the context's deadline passed, or if the server can't be asked. But it does wait for a
// commit that the server can't be asked to cancel: see committingKey.
type cancelHandler struct {
	conn  *pgconn.PgConn
	log   *slog.Logger
	grace *shutdown.Grace

	// done ends what HandleCancel started. It's nil if that's nothing.
	done func()

	limit time.Duration
}

// newCancelHandler returns the func for [pgconn.Config.BuildContextWatcherHandler].
func (d *driveri) newCancelHandler(conn *pgconn.PgConn) ctxwatch.Handler {
	return &cancelHandler{
		conn:  conn,
		log:   d.log,
		grace: d.shutdown,
		limit: cmp.Or(d.cancelLimit, defaultCancelLimit),
	}
}

// HandleCancel implements ctxwatch.Handler.
func (h *cancelHandler) HandleCancel(ctx context.Context) {
	if !errors.Is(ctx.Err(), context.Canceled) {
		h.stopWaiting()
		return
	}

	release := h.grace.Hold(cancelMsg)
	deadline := time.Now().Add(h.limit)
	_ = h.conn.Conn().SetDeadline(deadline)
	reqCtx, cancelReq := context.WithDeadline(context.Background(), deadline)
	reqDone := make(chan struct{})
	_, committing := h.conn.CustomData()[committingKey]
	go func() {
		defer close(reqDone)
		if err := h.conn.CancelRequest(reqCtx); err != nil && reqCtx.Err() == nil {
			// For example, a proxy may not support it.
			h.log.Debug("Failed to ask Postgres to cancel the statement", lga.Err, err)
			if !committing {
				h.stopWaiting()
			}
			return
		}
		time.Sleep(cancelSettle)
	}()

	h.done = func() {
		cancelReq()
		<-reqDone
		release()
	}
}

// HandleUnwatchAfterCancel implements ctxwatch.Handler.
func (h *cancelHandler) HandleUnwatchAfterCancel() {
	if h.done != nil {
		h.done()
		h.done = nil
	}
	_ = h.conn.Conn().SetDeadline(time.Time{})
}

// stopWaiting has pgx stop waiting for the server, and close the connection.
func (h *cancelHandler) stopWaiting() {
	_ = h.conn.Conn().SetDeadline(time.Unix(1, 0))
}

// connector wraps the connections of a pgx connector in conn.
type connector struct {
	sqldriver.Connector
	grace *shutdown.Grace
}

// Connect implements [sqldriver.Connector].
func (c connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	dc, err := c.Connector.Connect(ctx)
	if err != nil {
		// Opening a connection can run statements: see driveri.doOpen.
		return nil, canceledErr(ctx, "", false, err)
	}
	pgxConn, ok := dc.(*stdlibConn)
	if !ok {
		_ = dc.Close()
		return nil, errz.Errorf("unexpected Postgres connection type %T", dc)
	}
	return &conn{stdlibConn: pgxConn, grace: c.grace}, nil
}

// conn is a pgx connection whose errors say what became of a statement that was
// canceled. See canceledErr. It embeds [stdlib.Conn] for the optional interfaces
// that it implements.
type conn struct {
	*stdlibConn
	grace *shutdown.Grace
}

// stdlibConn is an alias so that the field of conn doesn't hide the Conn method, which
// returns the [pgx.Conn].
type stdlibConn = stdlib.Conn

// Ping implements [sqldriver.Pinger].
func (c *conn) Ping(ctx context.Context) error {
	return canceledErr(ctx, "", false, c.stdlibConn.Ping(ctx))
}

// ExecContext implements [sqldriver.ExecerContext].
func (c *conn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Result, error,
) {
	inTx := c.inTx()
	res, err := c.stdlibConn.ExecContext(ctx, query, args)
	return res, canceledErr(ctx, query, inTx, err)
}

// QueryContext implements [sqldriver.QueryerContext].
func (c *conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Rows, error,
) {
	inTx := c.inTx()
	r, err := c.stdlibConn.QueryContext(ctx, query, args)
	return newRows(ctx, query, inTx, r, err)
}

// PrepareContext implements [sqldriver.ConnPrepareContext].
func (c *conn) PrepareContext(ctx context.Context, query string) (sqldriver.Stmt, error) {
	prepared, err := c.stdlibConn.PrepareContext(ctx, query)
	if err != nil {
		return nil, canceledErr(ctx, "", false, err)
	}
	stdlibStmt, ok := prepared.(*stdlib.Stmt)
	if !ok {
		_ = prepared.Close()
		return nil, errz.Errorf("unexpected Postgres statement type %T", prepared)
	}
	return &stmt{Stmt: stdlibStmt, conn: c, query: query}, nil
}

// BeginTx implements [sqldriver.ConnBeginTx].
func (c *conn) BeginTx(ctx context.Context, opts sqldriver.TxOptions) (sqldriver.Tx, error) {
	// pgx keeps the context for the commit and the rollback.
	txCtx, cancel := context.WithCancel(ctx)
	pgxTx, err := c.stdlibConn.BeginTx(txCtx, opts)
	if err != nil {
		cancel()
		return nil, canceledErr(ctx, "", false, err)
	}
	return &tx{Tx: pgxTx, conn: c, ctx: txCtx, cancel: cancel, readOnly: opts.ReadOnly}, nil
}

// tx is a transaction of a conn.
type tx struct {
	sqldriver.Tx
	conn *conn
	ctx  context.Context //nolint:containedctx // Commit has no ctx parameter.

	// cancel cancels ctx.
	cancel context.CancelFunc

	readOnly bool
}

// Commit implements [sqldriver.Tx]. It can take long, for example if the server waits for
// a replica, or runs deferred triggers. If the user interrupts sq, Commit is canceled like
// any other statement, although the context of the transaction usually isn't: see
// libsq.DBWriter.
func (t *tx) Commit() error {
	defer t.cancel()
	custom := t.conn.Conn().PgConn().CustomData()
	custom[committingKey] = true
	defer delete(custom, committingKey)
	stop := t.conn.grace.OnInterrupt(t.cancel)
	defer stop()

	query := "COMMIT"
	if t.readOnly {
		query = "" // There's nothing to save.
	}
	err := t.Tx.Commit()
	stop() // For canceledErr, t.ctx must be canceled if sq has been interrupted.
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return err // The server's answer is that it rolled back.
	}
	return canceledErr(t.ctx, query, true, err)
}

// Rollback implements [sqldriver.Tx].
func (t *tx) Rollback() error {
	defer t.cancel()
	return t.Tx.Rollback()
}

// inTx returns true if a transaction is open.
func (c *conn) inTx() bool {
	const idle = 'I'
	return c.Conn().PgConn().TxStatus() != idle
}

// newRows returns the result of a query: r and err are those of pgx.
func newRows(ctx context.Context, query string, inTx bool, r sqldriver.Rows, err error) (
	sqldriver.Rows, error,
) {
	if err != nil {
		return nil, canceledErr(ctx, query, inTx, err)
	}
	stdlibRows, ok := r.(*stdlib.Rows)
	if !ok {
		_ = r.Close()
		return nil, errz.Errorf("unexpected Postgres rows type %T", r)
	}
	return &rows{Rows: stdlibRows, ctx: ctx}, nil
}

// canceledErr returns the error to report for query, which ended with err. That's err,
// unless ctx was canceled. Then it's a driver.CanceledWriteError if query may have
// changed something all the same, and otherwise it wraps [context.Canceled]. The query
// is empty if it only reads. Arg inTx is true if a transaction was open when query
// started.
func canceledErr(ctx context.Context, query string, inTx bool, err error) error {
	if err == nil || !errors.Is(ctx.Err(), context.Canceled) ||
		errors.Is(err, sqldriver.ErrBadConn) || pgconn.SafeToRetry(err) {
		// The last two mean that the server didn't get the query.
		return err
	}

	// An error that ends the session isn't an answer: it can come after the query was
	// committed.
	pgErr, answered := errors.AsType[*pgconn.PgError](err)
	answered = answered && pgErr.Severity != "FATAL" && pgErr.Severity != "PANIC"
	if answered && pgErr.Code == errCodeQueryCanceled {
		err = errz.Wrap(ctx.Err(), pgErr.Message)
	}

	var saved bool
	switch toks, tokErr := sqlsplit.Tokens(query, sqlsplit.Postgres()); {
	case tokErr != nil || hasSeveral(toks):
		saved = true
	case inTx:
		// Without an answer, the connection is closed, and that ends the transaction.
		saved = !answered && endsTx(toks)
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

// stmt is a prepared statement of a conn.
type stmt struct {
	*stdlib.Stmt
	conn  *conn
	query string
}

// ExecContext implements [sqldriver.StmtExecContext].
func (s *stmt) ExecContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	inTx := s.conn.inTx()
	res, err := s.Stmt.ExecContext(ctx, args)
	return res, canceledErr(ctx, s.query, inTx, err)
}

// QueryContext implements [sqldriver.StmtQueryContext].
func (s *stmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	inTx := s.conn.inTx()
	r, err := s.Stmt.QueryContext(ctx, args)
	return newRows(ctx, s.query, inTx, r, err)
}

var _ sqldriver.RowsColumnScanner = (*rows)(nil)

// rows is the result of a query of a conn.
type rows struct {
	*stdlib.Rows
	ctx context.Context
}

// NextRow implements [sqldriver.RowsColumnScanner]. Because pgx implements that,
// database/sql doesn't call Next.
func (r *rows) NextRow() error {
	err := r.Rows.NextRow()
	if err == nil {
		return nil
	}
	// If the query can write, see driveri.QueryMayWrite.
	return canceledErr(r.ctx, "", false, err)
}

// Close implements [sqldriver.Rows].
func (r *rows) Close() error {
	return canceledErr(r.ctx, "", false, r.Rows.Close())
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	if !started {
		// The error of conn.QueryContext says it.
		return false
	}
	toks, err := sqlsplit.Tokens(query, sqlsplit.Postgres())
	return err != nil || hasSeveral(toks) || mayWrite(toks)
}

// readVerbs are the first tokens of the statements that only read, unless they have one
// of writeWords.
var readVerbs = []string{"SELECT", "WITH", "TABLE", "VALUES", "(", "SHOW", "EXPLAIN"}

// writeWords are the tokens that a statement such as WITH, "SELECT INTO" or EXPLAIN
// ANALYZE has if it writes. INSERT and MERGE always have an INTO.
var writeWords = []string{"UPDATE", "DELETE", "INTO", "CREATE", "REFRESH", "EXECUTE"}

// mayWrite returns true if the statement with toks isn't known to only read. It doesn't
// know what a function does.
func mayWrite(toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	verb := strings.ToUpper(toks[0])
	if !slices.Contains(readVerbs, verb) {
		return true
	}
	if verb == "EXPLAIN" && !explainRuns(toks) {
		return false
	}
	for i, tok := range toks {
		if !slices.Contains(writeWords, strings.ToUpper(tok)) {
			continue
		}
		var prev, next string
		if i > 0 {
			prev = strings.ToUpper(toks[i-1])
		}
		if i < len(toks)-1 {
			next = strings.ToUpper(toks[i+1])
		}
		if slices.Contains([]string{"AS", ",", "DISTINCT"}, prev) || isField(toks, i) ||
			(prev == "SELECT" && !strings.EqualFold(tok, "INTO")) {
			continue // It's the name of a column, as in "SELECT 1 AS delete".
		}
		switch strings.ToUpper(tok) {
		case "DELETE":
			if next != "FROM" {
				continue
			}
		case "UPDATE":
			// The one of "SELECT ... FOR UPDATE" and "FOR NO KEY UPDATE" only locks.
			if prev == "FOR" || prev == "KEY" || !canStartName(next) {
				continue
			}
		default:
		}
		return true
	}
	return false
}

// explainRuns returns true if the EXPLAIN statement with toks runs its statement: it has
// the option ANALYZE, as in "EXPLAIN ANALYZE a" or "EXPLAIN (COSTS off, ANALYZE) a".
func explainRuns(toks []string) bool {
	opts := toks[1:min(2, len(toks))]
	if len(opts) != 0 && opts[0] == "(" {
		opts = toks[1:]
		if end := slices.Index(opts, ")"); end >= 0 {
			opts = opts[:end]
		}
	}
	return slices.ContainsFunc(opts, func(tok string) bool {
		tok = strings.Trim(tok, `"`) // As in `EXPLAIN ("analyze") a`.
		return strings.EqualFold(tok, "ANALYZE") || strings.EqualFold(tok, "ANALYSE")
	})
}

// canStartName returns true if tok, in uppercase, can be the start of the name of a
// table, or the ONLY before it. It's for what follows UPDATE, which can also be the name
// of a column, as in "WHERE (update IS NULL)".
func canStartName(tok string) bool {
	return tok != "" && (tok[0] == '"' || tok[0] == '_' || tok[0] >= 0x80 || (tok[0] >= 'A' && tok[0] <= 'Z')) &&
		!slices.Contains([]string{"AND", "AS", "ASC", "DESC", "FROM", "IN", "IS", "LIKE", "NOT", "OR", "THEN"}, tok)
}

// isField returns true if the token at i is the name of a column after a dot, as in
// "a.delete". The dot of "SELECT 1. INTO a" is that of a number.
func isField(toks []string, i int) bool {
	return i > 1 && toks[i-1] == "." && (toks[i-2][0] < '0' || toks[i-2][0] > '9')
}

// commitsPartway returns true if the statement with toks can keep some of its changes
// although it fails, when no transaction is open. A procedure and a DO block can have a
// COMMIT. The likes of VACUUM and REINDEX commit after each table, and CREATE INDEX
// CONCURRENTLY and DROP DATABASE can leave an invalid index or database.
func commitsPartway(toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	switch strings.ToUpper(toks[0]) {
	case "CALL", "DO", "VACUUM", "ANALYZE", "ANALYSE", "CLUSTER", "REINDEX", "REPACK":
		return true
	case "DROP", "ALTER":
		if len(toks) > 1 && strings.EqualFold(toks[1], "DATABASE") {
			return true
		}
	default:
	}
	return slices.ContainsFunc(toks, func(tok string) bool { return strings.EqualFold(tok, "CONCURRENTLY") })
}

// hasSeveral returns true if toks are those of more than one statement. With the simple
// protocol, the server can get them as one query, and an earlier one can have a COMMIT.
func hasSeveral(toks []string) bool {
	i := slices.Index(toks, ";")
	return i >= 0 && i < len(toks)-1
}

// endsTx returns true if the statement with toks can end a transaction and keep its
// changes.
func endsTx(toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	return slices.Contains([]string{"COMMIT", "END", "PREPARE"}, strings.ToUpper(toks[0]))
}
