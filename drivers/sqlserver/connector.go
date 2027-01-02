package sqlserver

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/golang-sql/sqlexp"
	mssql "github.com/microsoft/go-mssqldb"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// This file runs a batch of a script, for which go-mssqldb's own queries have two
// problems. They don't say how many rows were changed. And they end at the first
// error, although the server usually goes on with the next statement of the batch, so
// that it's then down to luck which of them run.
//
// go-mssqldb can also send a query's results as messages, which have all of that. Its
// Rowsq type is for reading them, but the caller has to follow the messages. batchRows
// does so, and is otherwise like any other rows.

var (
	_ sqldriver.Connector         = (*connector)(nil)
	_ sqldriver.QueryerContext    = (*conn)(nil)
	_ sqldriver.NamedValueChecker = (*conn)(nil)
	_ sqldriver.RowsNextResultSet = (*batchRows)(nil)
)

// connector is a sqldriver.Connector whose connections can run a batch, and wait no longer than sq
// can for the server's answer to a statement that was canceled. See batchResult, and connector.Connect.
type connector struct {
	*mssql.Connector
	log       *slog.Logger
	grace     *shutdown.Grace
	keepAlive time.Duration // That of the source's location, or zero.

	// cancelLimit overrides defaultCancelLimit, if it's not zero.
	cancelLimit time.Duration
}

// conn is a connection of connector.
type conn struct {
	*mssql.Conn
	connector *connector
	dialer    *netDialer

	// batch is that of the next query, if it has one.
	batch *batchResult

	// inTx is true from BeginTx until the end of that transaction. It's not for one that a
	// statement begins.
	inTx atomic.Bool
}

// batchResult is an argument for QueryContext that isn't sent to the server. It
// means that the query is a batch, whose statements all run, as far as the server
// goes on after an error. The query returns the results of all of them, and then its
// error.
type batchResult struct {
	// affected is the number of rows that the batch changed. It's set once the query
	// has completed.
	affected int64

	// counted is true if the server reported a number of changed rows, even zero.
	counted bool

	// changesRows is true if the batch starts with a statement that can change rows.
	changesRows bool
}

// CheckNamedValue implements sqldriver.NamedValueChecker.
func (c *conn) CheckNamedValue(nv *sqldriver.NamedValue) error {
	if b, ok := nv.Value.(*batchResult); ok {
		c.batch = b
		return sqldriver.ErrRemoveArgument
	}
	return c.Conn.CheckNamedValue(nv)
}

// QueryContext implements sqldriver.QueryerContext. It's only for a query with a
// batchResult argument.
func (c *conn) QueryContext(ctx context.Context, query string, _ []sqldriver.NamedValue) (sqldriver.Rows, error) {
	batch := c.batch
	c.batch = nil
	if batch == nil {
		return nil, sqldriver.ErrSkip
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	w := c.watch(ctx, query)
	r, err := c.queryBatch(ctx, query, batch)
	if err != nil {
		defer w.finish()
		return nil, c.canceledErr(ctx, w, err)
	}
	r.conn, r.watch = c, w
	return r, nil
}

// queryBatch runs query, which is a batch.
func (c *conn) queryBatch(ctx context.Context, query string, batch *batchResult) (*batchRows, error) {
	batch.affected, batch.counted = 0, false
	messages := &sqlexp.ReturnMessage{}
	// It's for the next query of c.Conn.
	err := c.Conn.CheckNamedValue(&sqldriver.NamedValue{Value: messages})
	if !errors.Is(err, sqldriver.ErrRemoveArgument) {
		return nil, errz.Errorf("SQL Server driver: unexpected result for argument: %v", err)
	}
	prepared, err := c.Conn.PrepareContext(ctx, asBatch(query))
	if err != nil {
		return nil, err
	}
	queryer, ok := prepared.(sqldriver.StmtQueryContext)
	if !ok {
		return nil, errz.Errorf("SQL Server driver: unexpected statement type: %T", prepared)
	}
	impl, err := queryer.QueryContext(ctx, nil)
	if err != nil {
		return nil, err
	}
	rowsq, ok := impl.(*mssql.Rowsq)
	if !ok {
		_ = impl.Close()
		return nil, errz.Errorf("SQL Server driver: unexpected rows type: %T", impl)
	}

	r := &batchRows{Rowsq: rowsq, ctx: ctx, query: query, batch: batch, isFirst: true}
	r.messages.start(ctx, messages)
	if err = r.nextResultSet(); err != nil && !isEnd(err) {
		if closeErr := r.Close(); closeErr != nil && ctx.Err() != nil {
			// The server hasn't confirmed the cancellation: see conn.saved.
			return nil, closeErr
		}
		return nil, err
	}
	return r, nil
}

// asBatch returns query, such that go-mssqldb sends it as a batch. If it has only one
// word, such as "RETURN", go-mssqldb would take that for the name of a procedure,
// unless there's a newline after it.
func asBatch(query string) string {
	if strings.ContainsFunc(query, unicode.IsSpace) {
		return query
	}
	return query + "\n"
}

// isEnd returns true if err, which is from Rowsq, means that there are no more rows or
// results. If the connection is lost, the error can be one that wraps io.EOF, and the
// statement may not have completed. So errors.Is can't be used for this.
func isEnd(err error) bool {
	return err == io.EOF //nolint:errorlint
}

// batchRows is the results of a batch. Its methods must be called in the order in
// which database/sql does.
type batchRows struct {
	*mssql.Rowsq
	ctx   context.Context //nolint:containedctx // Some methods have no ctx parameter.
	batch *batchResult
	query string

	// conn and watch are set once the batch has started to return its results.
	conn  *conn
	watch *watch

	messages batchMessages

	// hasCols is true if there's a current result.
	hasCols bool

	// hidesLastCol is true if the last column of the current result is only for the
	// client. See isRowStat.
	hidesLastCol bool

	// isFirst is true until the first statement has completed.
	isFirst bool
}

// Columns implements sqldriver.Rows. Without a result, Rowsq.Columns would skip to
// the next, and lose any error before it.
func (r *batchRows) Columns() []string {
	if !r.hasCols {
		return nil
	}
	cols := r.Rowsq.Columns()
	if r.hidesLastCol {
		cols = cols[:len(cols)-1]
	}
	return cols
}

// isRowStat returns true if the last column of the current result is the one that
// the server adds to the rows of a FETCH, if that has no INTO. sqlcmd doesn't show
// it. go-mssqldb doesn't say that the column is special, so this goes by its name and
// type. It isn't found if the FETCH is in a procedure, or in a string that EXEC runs.
func (r *batchRows) isRowStat() bool {
	cols := r.Rowsq.Columns()
	last := len(cols) - 1
	if last < 1 || cols[last] != "ROWSTAT" || r.ColumnTypeDatabaseTypeName(last) != "INT" {
		return false
	}
	if nullable, ok := r.ColumnTypeNullable(last); !ok || nullable {
		return false
	}
	return hasFetch(batchTokens(r.query))
}

// Next implements sqldriver.Rows. Arg dest has the length of what Columns returns, and
// Rowsq.Next ignores any columns after those.
func (r *batchRows) Next(dest []sqldriver.Value) error {
	if !r.hasCols {
		return io.EOF
	}
	err := r.Rowsq.Next(dest)
	if err != nil && !isEnd(err) {
		// If the batch can write, see driveri.QueryMayWrite.
		return r.conn.rowsErr(r.ctx, r.fatalErr(err))
	}
	return err
}

// Close implements sqldriver.Rows.
func (r *batchRows) Close() error {
	r.messages.stop()
	err := r.Rowsq.Close()
	if r.watch == nil {
		return err
	}
	defer r.watch.finish()
	return r.conn.rowsErr(r.ctx, err)
}

// NextResultSet implements sqldriver.RowsNextResultSet.
func (r *batchRows) NextResultSet() error {
	return r.conn.rowsErr(r.ctx, r.nextResultSet())
}

// nextResultSet goes to the next result, or returns io.EOF. It skips the statements
// that don't have a result. The batch's errors come after its last result.
//
// Rowsq.NextResultSet goes to where the next result starts, or to where the next
// statement without one ends. Only the messages say which of these it is. The rows of
// the previous result have all been read, so its remaining messages come first.
func (r *batchRows) nextResultSet() error {
	if r.hasCols {
		if _, err := r.completeStmt(); err != nil {
			return err
		}
	}
	for {
		if err := r.Rowsq.NextResultSet(); isEnd(err) {
			if batchErr := r.messages.err(nil); batchErr != nil {
				return batchErr
			}
			return err
		} else if err != nil {
			return r.fatalErr(err)
		}
		if done, err := r.completeStmt(); err != nil || !done {
			return err
		}
	}
}

// fatalErr returns the error for err, which ended the batch early.
func (r *batchRows) fatalErr(err error) error {
	if r.ctx.Err() != nil {
		return err
	}
	switch {
	case errz.Has[mssql.ServerError](err):
		// The server closes the connection after such an error. Its text only says that
		// there is one, and the messages before this one have the server's own text.
		if _, msgErr := r.completeStmt(); msgErr == nil {
			err = nil
		}
	case errz.Has[mssql.StreamError](err):
		// There's a message for this error too, and it's after those for the server's
		// own errors.
		if msgErr := r.messages.waitFatal(r.ctx); msgErr != nil {
			return msgErr
		}
	}
	if isConnLost(err) {
		lg.FromContext(r.ctx).Debug("Connection lost", lga.Err, err)
		err = errz.New("connection lost")
	}
	return r.messages.err(err)
}

// isConnLost returns true if err, which is from Rowsq, says only that the server's
// reply ended too early.
func isConnLost(err error) bool {
	if streamErr, ok := errors.AsType[mssql.StreamError](err); ok {
		err = streamErr.InnerError // It has no Unwrap method.
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// completeStmt reads messages up to the end of the current statement. If a result
// starts first, done is false.
func (r *batchRows) completeStmt() (done bool, err error) {
	for {
		msg, err := r.messages.next(r.ctx)
		if err != nil {
			return false, err
		}
		switch msg := msg.(type) {
		case sqlexp.MsgNext:
			r.hasCols = true
			r.hidesLastCol = r.isRowStat()
			return false, nil
		case sqlexp.MsgRowsAffected:
			// The server doesn't say whether the count is of rows that were read or changed.
			// So if the statement returns rows, it's ignored, unless they're known to be
			// those of an OUTPUT clause.
			if !r.hasCols || (r.isFirst && startsWithOutput(batchTokens(r.query))) {
				r.batch.affected += msg.Count
				r.batch.counted = true
			}
		case sqlexp.MsgNextResultSet:
			r.hasCols, r.isFirst = false, false
			return true, nil
		}
	}
}

// maxBatchErrs is how many errors of a batch are kept. There can be one for each of
// its statements.
const maxBatchErrs = 10

// batchMessages reads the messages of a batch as they come. go-mssqldb stops reading
// results when its queue of messages is full, so if batchRows were to read them only
// when it needs one, both could wait for each other. That happens if a procedure
// prints many lines.
type batchMessages struct {
	// queue has the messages that batchRows follows. There are at most a few for each
	// token that Rowsq hasn't read yet, and those are limited too.
	queue  chan sqlexp.RawMessage
	cancel context.CancelFunc

	errs    []mssql.Error // The first ones.
	numErrs int
	mu      sync.Mutex // For errs and numErrs.
}

func (m *batchMessages) start(ctx context.Context, from *sqlexp.ReturnMessage) {
	ctx, m.cancel = context.WithCancel(ctx)
	m.queue = make(chan sqlexp.RawMessage, 64)
	go m.read(ctx, lg.FromContext(ctx), from)
}

func (m *batchMessages) stop() { m.cancel() }

func (m *batchMessages) read(ctx context.Context, log *slog.Logger, from *sqlexp.ReturnMessage) {
	for {
		msg := from.Message(ctx)
		if ctx.Err() != nil {
			return
		}
		switch msg := msg.(type) {
		case sqlexp.MsgNotice:
			// Such as the output of PRINT.
			log.Debug("Message from server", lga.Val, msg.Message.String())
		case sqlexp.MsgError:
			if msErr, ok := errors.AsType[mssql.Error](msg.Error); ok {
				m.addErr(msErr)
			} else if !m.enqueue(ctx, msg) { // Rowsq returns the error too. See waitFatal.
				return
			}
		default:
			if !m.enqueue(ctx, msg) {
				return
			}
		}
	}
}

// enqueue adds msg to m.queue. It returns false if ctx is done.
func (m *batchMessages) enqueue(ctx context.Context, msg sqlexp.RawMessage) bool {
	select {
	case m.queue <- msg:
		return true
	case <-ctx.Done():
		return false
	}
}

// waitFatal waits for the message for an error that isn't one of the server's. By
// then, all of the server's errors have been read.
func (m *batchMessages) waitFatal(ctx context.Context) error {
	for {
		msg, err := m.next(ctx)
		if err != nil {
			return err
		}
		if _, ok := msg.(sqlexp.MsgError); ok {
			return nil
		}
	}
}

// next returns the next message for batchRows.
func (m *batchMessages) next(ctx context.Context) (sqlexp.RawMessage, error) {
	select {
	case msg := <-m.queue:
		return msg, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *batchMessages) addErr(err mssql.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.numErrs++
	if len(m.errs) < maxBatchErrs {
		m.errs = append(m.errs, err)
	}
}

// err returns the batch's error, or nil. Arg fatal is the error that ended the batch
// early, if it's not one of the server's.
func (m *batchMessages) err(fatal error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.errs) == 0 {
		return fatal
	}
	return &batchError{errs: m.errs, more: m.numErrs - len(m.errs), fatal: fatal}
}

// batchError is the error of a batch in which one or more statements failed.
type batchError struct {
	fatal error         // What ended the batch early after errs, or nil.
	errs  []mssql.Error // At least one.
	more  int           // The number of errors that aren't in errs.
}

// Error implements error. It has a line for each error, as mssql.Error does.
func (e *batchError) Error() string {
	var sb strings.Builder
	for i, err := range e.errs {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "mssql: %s (%d)", err.Message, err.Number)
		if err.ProcName != "" {
			fmt.Fprintf(&sb, " in %s, line %d", err.ProcName, err.LineNo)
		}
	}
	if e.more > 0 {
		fmt.Fprintf(&sb, "\nand %s", stringz.Plu(fmt.Sprintf("%d more error(s)", e.more), e.more))
	}
	if e.fatal != nil {
		fmt.Fprintf(&sb, "\n%v", e.fatal)
	}
	return sb.String()
}

// Unwrap returns the first error, and the one that ended the batch, if any.
func (e *batchError) Unwrap() []error {
	if e.fatal != nil {
		return []error{e.errs[0], e.fatal}
	}
	return []error{e.errs[0]}
}
