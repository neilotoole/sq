package mysql

import (
	"context"
	sqldriver "database/sql/driver"
)

var _ sqldriver.Connector = (*connector)(nil)

// connector is a sqldriver.Connector whose connections stop reading the results
// of a query as soon as its context is canceled.
//
// go-sql-driver has a goroutine for each connection that closes the connection
// when the context of a query is done. If the query is canceled right after it
// starts, that goroutine may not be waiting for the context yet. It then sees the
// cancellation and the closing of the rows at the same time, and picks one at
// random. If it picks the latter, the connection stays open, and closing the rows
// waits for the rest of the results. That can take as long as the rest of a
// procedure.
type connector struct {
	sqldriver.Connector
}

// Connect implements sqldriver.Connector.
func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	impl, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if ic, ok := impl.(implConn); ok {
		return &cancelConn{implConn: ic}, nil
	}
	return impl, nil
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

// cancelConn is a connection of connector.
type cancelConn struct {
	implConn
}

// QueryContext implements sqldriver.QueryerContext. A query that has args doesn't
// get here, because go-sql-driver prepares it.
func (c *cancelConn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue,
) (sqldriver.Rows, error) {
	impl, err := c.implConn.QueryContext(ctx, query, args)
	if err != nil {
		return nil, err
	}
	if ir, ok := impl.(implRows); ok {
		return &cancelRows{implRows: ir, ctx: ctx, conn: c.implConn}, nil
	}
	return impl, nil
}

// implRows has the methods of go-sql-driver's rows that database/sql uses.
type implRows interface {
	sqldriver.RowsNextResultSet
	sqldriver.RowsColumnTypeDatabaseTypeName
	sqldriver.RowsColumnTypeNullable
	sqldriver.RowsColumnTypePrecisionScale
	sqldriver.RowsColumnTypeScanType
}

// cancelRows is the result of cancelConn.QueryContext.
type cancelRows struct {
	implRows
	ctx  context.Context //nolint:containedctx // Close has no ctx parameter.
	conn sqldriver.Conn
}

// Close implements sqldriver.Rows. If the context of the query is done, it first
// closes the connection, which go-sql-driver should do, but doesn't always. See
// connector.
func (r *cancelRows) Close() error {
	if r.ctx.Err() == nil {
		return r.implRows.Close()
	}
	_ = r.conn.Close()
	_ = r.implRows.Close()
	return r.ctx.Err()
}
