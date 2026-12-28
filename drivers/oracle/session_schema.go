package oracle

import (
	"context"
	sqldriver "database/sql/driver"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// schemaConnector is a [sqldriver.Connector] that makes schema the current
// schema of each connection. Unqualified names in SQL then refer to that
// schema's objects, but the user's privileges don't change.
type schemaConnector struct {
	schema string
	goConnector
}

// Connect implements [sqldriver.Connector]. It returns an error if the schema
// doesn't exist, so that no statement runs in the login's schema instead.
func (c *schemaConnector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	conn, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}

	if _, err = conn.ExecContext(ctx, "ALTER SESSION SET CURRENT_SCHEMA = "+enquoteOracle(c.schema), nil); err != nil {
		_ = conn.Close()
		return nil, errz.Wrapf(errw(err), "oracle: set current schema to {%s}", c.schema)
	}
	conn.schema = strings.ToUpper(c.schema) // As enquoteOracle does.
	return conn, nil
}
