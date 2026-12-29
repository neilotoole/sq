package sl3shared

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

// SequenceTable returns the rendered name of schema's sqlite_sequence table,
// which exists only if the schema has had an AUTOINCREMENT table. If schema is
// empty, the table is unqualified.
func SequenceTable(schema string) string {
	return tablefq.T{Schema: schema, Table: "sqlite_sequence"}.Render(stringz.DoubleQuote)
}

// TableExists returns true if schema has a table named tbl. If schema is empty,
// it looks in the main schema. A schema that doesn't exist has no tables, and
// isn't an error. Both names are matched as SQLite matches identifiers: ignoring
// ASCII case (gh1311).
func TableExists(ctx context.Context, db sqlz.DB, schema, tbl string) (bool, error) {
	if schema != "" {
		if exists, err := schemaExists(ctx, db, schema); err != nil || !exists {
			return false, err
		}
	}

	var count int64
	q := "SELECT COUNT(*) FROM " + MasterTable(schema) + " WHERE name = ? COLLATE NOCASE AND type='table'"
	if err := db.QueryRowContext(ctx, q, tbl).Scan(&count); err != nil {
		return false, errz.Err(err)
	}
	return count == 1, nil
}

// schemaExists returns true if the connection has a schema of that name. SQLite
// lists the temp schema only once the connection has used it. Until then, it has
// no tables.
func schemaExists(ctx context.Context, db sqlz.DB, schema string) (exists bool, err error) {
	// This is the PRAGMA statement, not the table-valued function
	// pragma_database_list, because a user's table of that name hides the function.
	rows, err := db.QueryContext(ctx, "PRAGMA database_list")
	if err != nil {
		return false, errz.Err(err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil {
			err = errz.Err(closeErr)
		}
	}()

	for rows.Next() {
		var seq int64
		var name string
		var file sql.NullString
		if err = rows.Scan(&seq, &name, &file); err != nil {
			return false, errz.Err(err)
		}
		exists = exists || strings.EqualFold(name, schema)
	}
	return exists, errz.Err(rows.Err())
}

// ErrTempTable is the cause of the error from CheckCreateTable.
var ErrTempTable = errors.New("it would be a temporary table")

// CheckCreateTable returns an error that wraps ErrTempTable if schema, the schema
// override of a source, is SQLite's temp schema. Only the connection that creates
// a table there can see it, and closing that connection deletes the table. So if sq
// created a table for an insert, it would report success, but nothing could read
// the data.
func CheckCreateTable(schema, tbl string) error {
	if strings.EqualFold(schema, "temp") {
		return errz.Wrapf(ErrTempTable, "can't create table {%s} in schema {%s}", tbl, schema)
	}
	return nil
}
