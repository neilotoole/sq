package clickhouse

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"slices"

	chv2 "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ sqldriver.Connector = (*connector)(nil)

// connector wraps the connections of clickhouse-go in conn.
type connector struct {
	impl sqldriver.Driver

	// loc is the location that impl connects to.
	loc string
}

// newConnector returns a connector for loc.
func newConnector(loc string) *connector {
	return &connector{impl: chv2.Connector(nil).Driver(), loc: loc}
}

// Connect implements sqldriver.Connector. It has no use for the context, and neither has the
// connector of sql.Open, because clickhouse-go's Open has no parameter for it.
func (c *connector) Connect(context.Context) (sqldriver.Conn, error) {
	opened, err := c.impl.Open(c.loc)
	if err != nil {
		return nil, err
	}
	impl, ok := opened.(implConn)
	if !ok {
		_ = opened.Close()
		return nil, errz.Errorf("unexpected ClickHouse connection type %T", opened)
	}
	return &conn{impl}, nil
}

// Driver implements sqldriver.Connector.
func (c *connector) Driver() sqldriver.Driver { return c.impl }

// implConn has the methods of clickhouse-go's connection that database/sql uses.
type implConn interface {
	sqldriver.Conn
	sqldriver.ConnBeginTx
	sqldriver.ConnPrepareContext
	sqldriver.ExecerContext
	sqldriver.NamedValueChecker
	sqldriver.Pinger
	sqldriver.QueryerContext
	sqldriver.SessionResetter
}

// conn is a connection whose errors say if a statement that was canceled may have saved
// something. See canceledErr.
type conn struct {
	implConn
}

// ExecContext implements sqldriver.ExecerContext.
func (c *conn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Result, error,
) {
	res, err := c.implConn.ExecContext(ctx, query, args)
	return res, canceledErr(ctx, query, err)
}

// QueryContext implements sqldriver.QueryerContext.
func (c *conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Rows, error,
) {
	rows, err := c.implConn.QueryContext(ctx, query, args)
	return rows, canceledErr(ctx, query, err)
}

// canceledErr returns the error to report for query, which ended with err. That's err, unless ctx
// was canceled, and query may have written something. Then it's a driver.CanceledWriteError.
//
// If ctx is canceled, clickhouse-go asks the server to stop the statement, and closes the
// connection. It doesn't wait for the server's answer, which wouldn't help: the server reports
// success, whether it stopped the statement or completed it. A statement that was stopped, or that
// failed, can have saved some of its rows, because the server saves them in blocks. Over HTTP,
// clickhouse-go only closes the connection, and the server can go on with the statement.
func canceledErr(ctx context.Context, query string, err error) error {
	if err == nil || !errors.Is(ctx.Err(), context.Canceled) ||
		errors.Is(err, sqldriver.ErrBadConn) || !mayWrite(query) {
		// ErrBadConn means that the server didn't get the query.
		return err
	}
	if !errors.Is(err, context.Canceled) {
		// For example, the connection was lost.
		err = errz.Wrap(ctx.Err(), err.Error())
	}
	return driver.NewCanceledWriteError(err)
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	// If the query hasn't started to return its result, the error of conn.QueryContext says it.
	return started && mayWrite(query)
}

// harmlessVerbs are the verbs of the statements that save nothing. The verb is empty for a query in
// parentheses. SET and USE aren't here, because an INSERT can follow them in the same statement, as
// in "SET a = 1 PARALLEL WITH INSERT INTO b SELECT 1", and "SET DEFAULT ROLE" saves something.
// ClickHouse doesn't allow that after a statement that returns rows.
var harmlessVerbs = []string{
	"", "SELECT", "WITH", "FROM", "SHOW", "DESCRIBE", "DESC", "EXISTS", "EXPLAIN", "CHECK", "WATCH",
	"BEGIN", "ROLLBACK",
}

// mayWrite returns true if query isn't known to save nothing.
func mayWrite(query string) bool {
	// An INSERT can have a lot of data, and sq is about to exit, so this mustn't read it.
	verb, err := sqlsplit.Verb(query, sqlsplit.ClickHouse())
	if err != nil {
		return !errors.Is(err, io.EOF) // EOF means that there's no statement.
	}
	return !slices.Contains(harmlessVerbs, verb)
}
