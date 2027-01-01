// Package pragma reads SQLite settings through table-valued PRAGMA functions.
package pragma

import (
	"context"
	"errors"
	"strings"

	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
)

// skip lists pragmas that mutate or scan the database, and the list of
// pragma names itself. Table-valued pragma functions execute their
// pragmas. For example, pragma_optimize can run ANALYZE and take a write
// lock (#699). Keep the defensive exclusions even when a SQLite version
// does not expose a table-valued function for them.
var skip = map[string]bool{
	"foreign_key_check":  true,
	"incremental_vacuum": true,
	"integrity_check":    true,
	"optimize":           true,
	"pragma_list":        true,
	"quick_check":        true,
	"wal_checkpoint":     true,
}

// notOnDemandModule is a condition on the rows of pragma_module_list that
// leaves out the modules for SQLite's pragma and JSON functions. SQLite adds
// each of them to a connection's list when the connection first uses it, so
// they tell which queries the connection has run, and not what the database or
// the SQLite build has.
//
// The name of a pragma's module is as written in the query that first used it,
// such as PRAGMA_Table_Info, and LIKE can be case-sensitive.
const notOnDemandModule = `lower(name) NOT LIKE 'pragma\_%' ESCAPE '\'` +
	` AND lower(name) NOT IN ('json_each', 'json_tree', 'jsonb_each', 'jsonb_tree')`

// Properties reads the available settings. The optional skipQueryError
// function recognizes driver-specific denials of an individual pragma. The
// optional isColumnCountErr function recognizes an error, from a query that
// counts the columns of one view or virtual table, that means that they can't be
// counted. Then the table's ncol in table_list stays as SQLite gave it. The
// function should return false for an error that isn't about the table, such as a
// canceled context, a lost connection or a locked database.
func Properties(ctx context.Context, db sqlz.DB, errw func(error) error,
	skipQueryError, isColumnCountErr func(error) bool,
) (map[string]any, error) {
	names, err := listNames(ctx, db, errw)
	if err != nil {
		return nil, err
	}

	props := make(map[string]any, len(names))
	for _, name := range names {
		if skip[name] {
			continue
		}
		value, found, readErr := read(ctx, db, name, errw, skipQueryError)
		if readErr != nil {
			return nil, errz.Wrapf(readErr, "read pragma: %s", name)
		}
		if name == "table_list" {
			if err = setMissingNCols(ctx, db, value, errw, isColumnCountErr); err != nil {
				return nil, errz.Wrapf(err, "read pragma: %s", name)
			}
		}
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)
		if found {
			props[name] = value
		}
	}
	return props, nil
}

// setMissingNCols sets the ncol field of the rows in tableList, the value of the
// table_list pragma, that have 0 there but do have columns.
//
// SQLite doesn't know a view's or virtual table's columns until it has read its
// definition. The pragma reads those that it needs to, but always starts with
// the first one in SQLite's internal order. If that one is broken, such as a view
// on a missing table, then the pragma never gets to the ones after it, and gives
// 0 for them too. That order depends on the order in which they were created.
//
// The value stays 0 if the columns can't be counted, as for a broken view. That's
// what SQLite gives too: table_list ignores an error from reading a definition.
// See [Properties] for isColumnCountErr.
//
// Not every broken view or virtual table has 0. SQLite knows the columns of a view
// that's broken only because its list of them, as in "CREATE VIEW v (a, b)", has the
// wrong length. It can also know the columns of a virtual table that it can't open, if
// it has already tried to open it.
func setMissingNCols(ctx context.Context, db sqlz.DB, tableList any, errw func(error) error,
	isColumnCountErr func(error) bool,
) error {
	rows, _ := tableList.([]any)
	for _, item := range rows {
		row, _ := item.(map[string]any)
		if ncol, ok := row["ncol"].(int64); !ok || ncol != 0 {
			continue
		}
		// Use one query for each, because a broken one makes its whole query fail.
		schema, _ := row["schema"].(string)
		name, _ := row["name"].(string)
		ncol, err := countColumns(ctx, db, schema, name)
		switch {
		case err == nil:
			row["ncol"] = ncol
		case isColumnCountErr != nil && isColumnCountErr(err):
			lg.FromContext(ctx).Debug("Can't count the columns of table",
				lga.Schema, schema, lga.Table, name, lga.Err, err)
		default:
			return errw(err)
		}
	}
	return nil
}

// countColumns returns the number of columns of a table or view, including
// hidden columns, as table_list does.
func countColumns(ctx context.Context, db sqlz.DB, schema, name string) (n int64, err error) {
	// The names aren't passed as parameters, because rqlite takes a string parameter
	// such as x'41' for a blob. They're not quoted with stringz.SingleQuote, because it
	// replaces any bytes that aren't valid UTF-8, which SQLite allows in a name.
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	query := "SELECT count(*) FROM pragma_table_xinfo(" + quote(name) + ", " + quote(schema) + ")"
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return 0, err
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	for rows.Next() {
		if err = rows.Scan(&n); err != nil {
			return 0, err
		}
	}
	return n, rows.Err()
}

// Read reads one pragma. The bool distinguishes a present NULL value from
// an unavailable pragma or a pragma with no rows.
func Read(ctx context.Context, db sqlz.DB, name string, errw func(error) error) (any, bool, error) {
	return read(ctx, db, name, errw, nil)
}

func read(ctx context.Context, db sqlz.DB, name string, errw func(error) error,
	skipQueryError func(error) bool,
) (any, bool, error) {
	table := "pragma_" + name
	// Call the function explicitly. A bare name can read application rows
	// from a table or view with the same name.
	query := "SELECT * FROM " + stringz.DoubleQuote(table) + "()"
	switch name {
	case "module_list":
		// SQLite does not enumerate modules in a stable order across connections.
		query += " WHERE " + notOnDemandModule + " ORDER BY 1"
	case "table_list":
		// SQLite's order can depend on the order in which the tables were created.
		query += " ORDER BY schema, name"
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		if skipQueryError != nil && skipQueryError(err) {
			return nil, false, nil
		}
		err = errw(err)
		if missing, ok := errors.AsType[*driver.NotExistError](err); ok && missing.Name == table {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	cols, err := rows.Columns()
	if err != nil {
		return nil, false, errw(err)
	}

	list := len(cols) > 1 || name == "compile_options" || name == "module_list"
	var (
		values []any
		first  any
		found  bool
	)
	for rows.Next() {
		vals := make([]any, len(cols))
		dest := make([]any, len(cols))
		for i := range vals {
			dest[i] = &vals[i]
		}
		if err = rows.Scan(dest...); err != nil {
			return nil, false, errw(err)
		}

		switch len(cols) {
		case 0:
			continue
		case 1:
			if list {
				values = append(values, vals[0])
			} else if !found {
				first = vals[0]
			}
		default:
			row := make(map[string]any, len(cols))
			for i, col := range cols {
				row[col] = vals[i]
			}
			values = append(values, row)
		}
		found = true
	}
	if err = rows.Err(); err != nil {
		return nil, false, errw(err)
	}
	if list && found {
		return values, true, nil
	}
	return first, found, nil
}

func listNames(ctx context.Context, db sqlz.DB, errw func(error) error) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM pragma_pragma_list() ORDER BY name")
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, errw(err)
		}
		names = append(names, name)
	}
	return names, errw(rows.Err())
}
