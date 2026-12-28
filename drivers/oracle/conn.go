package oracle

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	goora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/network"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

var _ sqldriver.Connector = (*goConnector)(nil)

// goConnector is a [sqldriver.Connector] for go-ora, whose connections are of type
// *conn.
type goConnector struct {
	dsn string
}

// Connect implements [sqldriver.Connector].
func (c *goConnector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	cn, err := c.connect(ctx)
	if err != nil {
		return nil, err // Not cn, which would be a nil *conn in a non-nil interface.
	}
	return cn, nil
}

func (c *goConnector) connect(ctx context.Context) (*conn, error) {
	cfg, err := goora.ParseConfig(c.dsn)
	if err != nil {
		// The error can quote the DSN. The driver parsed it before, so a wallet has changed since.
		return nil, errz.New("invalid Oracle location")
	}
	connector, ok := goora.NewConnector(c.dsn).(*goora.OracleConnector)
	if !ok {
		return nil, errz.New("oracle: unexpected type of connector")
	}
	// The dialer is the same as go-ora's own.
	d := &dialer{Dialer: net.Dialer{Timeout: cfg.ConnectTimeout}}
	connector.Dialer(d)
	inner, err := connector.Connect(ctx)
	if err != nil {
		return nil, connectErr(ctx, err)
	}
	oraConn, ok := inner.(*goora.Connection)
	if !ok {
		_ = inner.Close()
		return nil, errz.Errorf("oracle: unexpected type of connection: %T", inner)
	}
	return &conn{Connection: oraConn, netConn: d.last}, nil
}

// connectErr returns the error for the user if go-ora can't connect with ctx, and
// returns err. When ctx is done, go-ora closes the network connection, and err is
// then often only about that.
func connectErr(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	// The second is an error of go-ora, which has no type.
	isClosed := errors.Is(err, net.ErrClosed) || strings.Contains(err.Error(), "closed connection")
	if ctx.Err() != nil && isClosed {
		return errz.New("timeout waiting for the server to respond")
	}
	return err // As from sql.Open: the caller wraps it.
}

// Driver implements [sqldriver.Connector].
func (c *goConnector) Driver() sqldriver.Driver { return goora.GetDefaultDriver() }

// dialer is a net.Dialer that remembers the last connection that it returned.
type dialer struct {
	last net.Conn
	net.Dialer
}

// DialContext is what go-ora calls to connect. It can do that more than once, if
// there are several servers, or if one redirects it.
func (d *dialer) DialContext(ctx context.Context, netw, addr string) (net.Conn, error) {
	netConn, err := d.Dialer.DialContext(ctx, netw, addr)
	if err != nil {
		return nil, err //nolint:wrapcheck // go-ora looks at it.
	}
	d.last = netConn
	return netConn, nil
}

// closeTimeout is how long conn waits for the server when a script is canceled or
// ends, and when conn closes. The server can take longer to undo many changes. If
// the network connection is then dropped, it still does that. It's a variable for
// tests.
var closeTimeout = 10 * time.Second

// conn is a go-ora connection. There are three things that it does differently.
//
// The server commits the open transaction when go-ora closes a connection, because
// go-ora logs off first. For that, it's enough that go-ora or database/sql takes an
// error to mean that the connection is bad. So, while a script runs, conn rolls
// back before it closes. If it can't, it drops the network connection, and then the
// server rolls back.
//
// go-ora can return only ErrBadConn for a query, although the server ran it.
// database/sql then runs it again, up to two times. That's wrong for a CALL, for
// example. So conn returns the reason instead. See callErr. The exception is a
// SELECT that got no answer from the server. See isRepeatable.
//
// If go-ora panics, as it does for a value that it can't read, conn returns an
// error. It also drops the network connection, because it's not known what the next
// bytes on it mean.
type conn struct {
	*goora.Connection

	// netConn is what the Connection reads from and writes to.
	netConn net.Conn

	// scriptTx is non-nil while a script runs. It has nothing to do with the
	// transactions of the script. See startScript.
	scriptTx sqldriver.Tx

	// schema is the current schema that the connection started with, or empty if
	// it's the server that chose it.
	schema string

	// dropped is true if drop has been called.
	dropped atomic.Bool
}

// startScript has go-ora stop committing after each statement. It sends nothing.
func (c *conn) startScript() (err error) {
	// The context of the script isn't used, so that a canceled one doesn't matter.
	c.scriptTx, err = c.BeginTx(context.Background(), sqldriver.TxOptions{})
	return errw(err)
}

// endScript rolls back what a script didn't commit. If no script is running, or the
// network connection has been dropped, it does nothing.
func (c *conn) endScript() error {
	tx := c.scriptTx
	c.scriptTx = nil
	if tx == nil || c.dropped.Load() {
		return nil
	}
	stop := c.dropLater()
	defer stop()
	if err := c.guard(tx.Rollback); err != nil {
		c.drop()
		return errz.Wrap(err, "roll back script")
	}
	return nil
}

// Close implements [sqldriver.Conn].
func (c *conn) Close() error {
	err := c.endScript()
	stop := c.dropLater()
	defer stop()
	return errors.Join(err, c.guard(c.Connection.Close))
}

// drop closes the network connection. Because go-ora hasn't logged off, the server
// rolls back.
func (c *conn) drop() {
	c.dropped.Store(true)
	_ = c.netConn.Close()
}

// dropLater calls drop after closeTimeout, unless stop is called first.
func (c *conn) dropLater() (stop func()) {
	t := time.AfterFunc(closeTimeout, c.drop)
	return func() { t.Stop() }
}

// dropIfStuck is for a statement that runs with ctx. If a script is running, and ctx
// is canceled, the server gets closeTimeout to end the statement, and then
// dropIfStuck calls drop, unless stop is called first. Otherwise, go-ora would wait
// for as long as that takes. While it gets the next rows of a query, it doesn't
// even ask the server to stop.
func (c *conn) dropIfStuck(ctx context.Context) (stop func()) {
	if c.scriptTx == nil {
		return func() {}
	}
	stopped := make(chan struct{})
	unregister := context.AfterFunc(ctx, func() {
		select {
		case <-stopped:
		case <-time.After(closeTimeout):
			c.drop()
		}
	})
	return sync.OnceFunc(func() {
		unregister()
		close(stopped)
	})
}

// guard calls fn, which calls go-ora. If that panics, guard returns an error.
func (c *conn) guard(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			c.drop()
			err = errz.Errorf("go-ora can't read the server's response: %v", r)
		}
	}()
	return fn()
}

// IsValid implements [sqldriver.Validator].
func (c *conn) IsValid() bool { return !c.dropped.Load() && c.Connection.IsValid() }

// ExecContext implements [sqldriver.ExecerContext].
func (c *conn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	res sqldriver.Result, err error,
) {
	stop := c.dropIfStuck(ctx)
	defer stop()
	err = c.guard(func() (err error) {
		res, err = c.Connection.ExecContext(ctx, query, args)
		return err
	})
	return res, c.callErr(ctx, err)
}

// QueryContext implements [sqldriver.QueryerContext]. It does what go-ora's does,
// other than its queries with a special meaning, which sq doesn't use.
func (c *conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	stop := c.dropIfStuck(ctx)
	r := &rows{ctx: ctx, conn: c, stop: stop, stmt: goora.NewStmt(query, c.Connection)}
	err := c.guard(func() error {
		res, err := r.stmt.QueryContext(ctx, args)
		if err != nil {
			return err
		}
		var ok bool
		if r.DataSet, ok = res.(*goora.DataSet); !ok {
			return errz.Errorf("oracle: unexpected type of rows: %T", res)
		}
		return nil
	})
	if err != nil {
		defer stop()
		// Closing the statement loses the server's error.
		repeatable := c.isRepeatable(query, err)
		err = c.callErr(ctx, err)
		_ = c.guard(r.stmt.Close)
		if repeatable {
			return nil, repeatableError{err}
		}
		return nil, err
	}
	return r, nil
}

// isRepeatable returns true if database/sql can run query again on another
// connection, after go-ora returned err for it. That's for a connection that the
// server closed while it was idle. If the server sent an error, it can have run the
// query, and so a function that commits.
//
// go-ora can't tell that from a connection that's closed while the query runs. So
// only a SELECT is repeatable, and a script never is.
func (c *conn) isRepeatable(query string, err error) bool {
	return c.scriptTx == nil && isClosedErr(err) && c.lastOracleError() == nil && isSelect(query)
}

// repeatableError is for a query that database/sql can run again on another
// connection, because errors.Is says that it's ErrBadConn. If it fails each time,
// the user sees the cause.
type repeatableError struct{ error }

// Is implements the interface used by errors.Is.
func (e repeatableError) Is(target error) bool { return target == sqldriver.ErrBadConn }

// Unwrap implements the interface used by errors.Is and errors.As.
func (e repeatableError) Unwrap() error { return e.error }

// isSelect returns true if query starts with SELECT, other than comments and
// opening parentheses. It's false for a WITH clause, which can have a PL/SQL
// function.
func isSelect(query string) bool {
	toks, _ := sqlsplit.Tokens(query, sqlsplit.Oracle()) // An error is for what comes later.
	for len(toks) > 0 && toks[0] == "(" {
		toks = toks[1:]
	}
	return len(toks) > 0 && strings.EqualFold(toks[0], "SELECT")
}

// isClosedErr returns true if err, which is from go-ora, says that the connection is
// bad, and nothing more. The server can still have sent an error. See
// conn.lastOracleError.
func isClosedErr(err error) bool {
	return errors.Is(err, sqldriver.ErrBadConn) || errors.Is(err, io.EOF)
}

// callErr returns err, which is from go-ora, unless it says only that the
// connection is bad. It then returns the reason. If the connection is lost, callErr
// also calls drop, because go-ora can take it for a good one. Arg ctx is what the
// statement runs with.
func (c *conn) callErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if c.dropped.Load() && ctx.Err() != nil {
		return ctx.Err() // It's dropIfStuck that dropped it.
	}
	const lost = "connection to the server was lost"
	if isClosedErr(err) {
		if oraErr := c.lastOracleError(); oraErr != nil {
			return oraErr
		}
		c.drop()
		return errz.New(lost)
	}
	// A deadline is one that go-ora has set. The server can still answer after that.
	// If TCP gives up, it's another error, although its Timeout method returns true.
	_, isNet := errors.AsType[*net.OpError](err)
	if isNet && !errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) {
		c.drop()
		return errz.Wrap(err, lost)
	}
	return err
}

// lastOracleError returns the server's error for the last call, or nil if there's
// none. When go-ora returns ErrBadConn, it drops that error, and has no function to
// get it. So this reads the field "session.Summary" of the Connection.
func (c *conn) lastOracleError() error {
	field := func(v reflect.Value, name string) reflect.Value {
		if v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return reflect.Value{}
		}
		return v.FieldByName(name)
	}
	summary := field(field(reflect.ValueOf(c.Connection), "session"), "Summary")
	code, msg := field(summary, "RetCode"), field(summary, "ErrorMessage")
	if !code.IsValid() || code.Int() == 0 || !msg.IsValid() {
		return nil
	}
	oraErr := network.NewOracleError(int(code.Int()))
	// The message is in the character set of the database. Without one, go-ora has a
	// message of its own.
	if text := msg.Bytes(); utf8.Valid(text) {
		oraErr.ErrMsg = strings.TrimSpace(string(text))
	}
	return oraErr
}

// rows is what conn.QueryContext returns.
type rows struct {
	*goora.DataSet
	ctx  context.Context // That of QueryContext.
	conn *conn
	stmt *goora.Stmt
	stop func() // From conn.dropIfStuck.
}

// Next implements [sqldriver.Rows].
func (r *rows) Next(dest []sqldriver.Value) error {
	var end error
	err := r.conn.guard(func() error {
		err := r.DataSet.Next(dest)
		if errors.Is(err, io.EOF) {
			end = io.EOF // There are no more rows. If the connection is lost, it's ErrBadConn.
			return nil
		}
		return err
	})
	if err != nil {
		return r.conn.callErr(r.ctx, err)
	}
	return end
}

// Close implements [sqldriver.Rows].
func (r *rows) Close() error {
	defer r.stop()
	return r.conn.callErr(r.ctx, r.conn.guard(func() error {
		return errors.Join(r.DataSet.Close(), r.stmt.Close())
	}))
}
