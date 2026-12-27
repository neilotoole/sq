package oracle

import (
	"context"
	sqldriver "database/sql/driver"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// schemaConnector is a [sqldriver.Connector] that makes schema the current
// schema of each connection. Unqualified names in SQL then refer to that
// schema's objects, but the user's privileges don't change.
type schemaConnector struct {
	sqldriver.Connector
	schema string
}

// Connect implements [sqldriver.Connector]. It returns an error if the schema
// doesn't exist, so that no statement runs in the login's schema instead.
func (c *schemaConnector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // As from sql.Open: the caller wraps it.
	}

	execer, ok := conn.(sqldriver.ExecerContext)
	if !ok {
		_ = conn.Close()
		return nil, errz.Errorf("oracle: connection type %T can't set the current schema", conn)
	}

	if _, err = execer.ExecContext(ctx, "ALTER SESSION SET CURRENT_SCHEMA = "+enquoteOracle(c.schema), nil); err != nil {
		_ = conn.Close()
		return nil, errz.Wrapf(errw(err), "oracle: set current schema to {%s}", c.schema)
	}
	return conn, nil
}
