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

	"github.com/golang-sql/sqlexp"
	mssql "github.com/microsoft/go-mssqldb"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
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

// connector is a sqldriver.Connector whose connections can run a batch. See
// batchResult.
type connector struct {
	*mssql.Connector
}

// Connect implements sqldriver.Connector.
func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	impl, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if mc, ok := impl.(*mssql.Conn); ok {
		return &conn{Conn: mc}, nil
	}
	return impl, nil
}

// conn is a connection of connector.
type conn struct {
	*mssql.Conn

	// batch is that of the next query, if it has one.
	batch *batchResult
}

// batchResult is an argument for QueryContext that isn't sent to the server. It
// means that the query is a batch, whose statements all run, as far as the server
// goes on after an error. The query returns the results of all of them, and then its
// error.
type batchResult struct {
	// affected is the number of rows that the batch changed. It's set once the query
	// has completed.
	affected int64

	// changesFirst is true if the batch starts with a statement such as INSERT. The
	// server returns a count for each statement, but doesn't say whether it's of rows
	// that were read or changed. So for a statement that returns rows, the count is
	// ignored, unless it's the first one, whose rows are then those of its OUTPUT
	// clause.
	changesFirst bool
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

	batch.affected = 0
	messages := &sqlexp.ReturnMessage{}
	// It's for the next query of c.Conn.
	err := c.Conn.CheckNamedValue(&sqldriver.NamedValue{Value: messages})
	if !errors.Is(err, sqldriver.ErrRemoveArgument) {
		return nil, errz.Errorf("SQL Server driver: unexpected result for argument: %v", err)
	}
	stmt, err := c.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	queryer, ok := stmt.(sqldriver.StmtQueryContext)
	if !ok {
		return nil, errz.Errorf("SQL Server driver: unexpected statement type: %T", stmt)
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

	r := &batchRows{Rowsq: rowsq, ctx: ctx, batch: batch, isFirst: true}
	r.messages.start(ctx, messages)
	if err = r.NextResultSet(); err != nil && !errors.Is(err, io.EOF) {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// batchRows is the results of a batch. Its methods must be called in the order in
// which database/sql does.
type batchRows struct {
	*mssql.Rowsq
	ctx   context.Context //nolint:containedctx // Some methods have no ctx parameter.
	batch *batchResult

	messages batchMessages

	// hasCols is true if there's a current result.
	hasCols bool

	// isFirst is true until the first statement has completed.
	isFirst bool
}

// Columns implements sqldriver.Rows. Without a result, Rowsq.Columns would skip to
// the next, and lose any error before it.
func (r *batchRows) Columns() []string {
	if !r.hasCols {
		return nil
	}
	return r.Rowsq.Columns()
}

// Next implements sqldriver.Rows.
func (r *batchRows) Next(dest []sqldriver.Value) error {
	if !r.hasCols {
		return io.EOF
	}
	err := r.Rowsq.Next(dest)
	if err != nil && !errors.Is(err, io.EOF) {
		return r.fatalErr(err)
	}
	return err
}

// Close implements sqldriver.Rows.
func (r *batchRows) Close() error {
	r.messages.stop()
	return r.Rowsq.Close()
}

// NextResultSet implements sqldriver.RowsNextResultSet. It skips the statements
// that don't have a result. The batch's errors come after its last result.
//
// Rowsq.NextResultSet goes to where the next result starts, or to where the next
// statement without one ends. Only the messages say which of these it is. The rows of
// the previous result have all been read, so its remaining messages come first.
func (r *batchRows) NextResultSet() error {
	if r.hasCols {
		if _, err := r.completeStmt(); err != nil {
			return err
		}
	}
	for {
		if err := r.Rowsq.NextResultSet(); errors.Is(err, io.EOF) {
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
	if errz.Has[mssql.ServerError](err) {
		// The server closes the connection after such an error. Its text only says that
		// there is one, and the messages before this one have the server's own text.
		if _, msgErr := r.completeStmt(); msgErr == nil {
			err = nil
		}
	}
	return r.messages.err(err)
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
			return false, nil
		case sqlexp.MsgRowsAffected:
			if !r.hasCols || (r.isFirst && r.batch.changesFirst) {
				r.batch.affected += msg.Count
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
			// Any other error is also returned by Rowsq.
			if msErr, ok := errors.AsType[mssql.Error](msg.Error); ok {
				m.addErr(msErr)
			}
		default:
			select {
			case m.queue <- msg:
			case <-ctx.Done():
				return
			}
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
