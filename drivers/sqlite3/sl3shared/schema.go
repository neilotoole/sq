package sl3shared

import (
	"context"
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
	var count int64
	if schema != "" {
		// SQLite lists the temp schema only once the connection has used it. Until
		// then, it has no tables.
		const q = `SELECT COUNT(*) FROM pragma_database_list WHERE name = ? COLLATE NOCASE`
		if err := db.QueryRowContext(ctx, q, schema).Scan(&count); err != nil {
			return false, errz.Err(err)
		}
		if count == 0 {
			return false, nil
		}
	}

	q := "SELECT COUNT(*) FROM " + MasterTable(schema) + " WHERE name = ? COLLATE NOCASE AND type='table'"
	if err := db.QueryRowContext(ctx, q, tbl).Scan(&count); err != nil {
		return false, errz.Err(err)
	}
	return count == 1, nil
}

// CheckCreateTable returns an error if schema, the schema override of a source,
// is SQLite's temp schema. Only the connection that creates a table there can see
// it, and closing that connection deletes the table. So if sq created a table for
// an insert, it would report success, but nothing could read the data.
func CheckCreateTable(schema, tbl string) error {
	if strings.EqualFold(schema, "temp") {
		return errz.Errorf("can't create table {%s} in schema {%s}: it would be a temporary table", tbl, schema)
	}
	return nil
}
