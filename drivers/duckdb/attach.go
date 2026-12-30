package duckdb

import (
	"context"
	"fmt"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.TableAttacher = ScratchEngine{}

// AttachTables implements driver.TableAttacher. It attaches the files of DuckDB
// sources. A query on an attached table has the same result as on a copy of it:
// see viewColumn. These tables have to be copied:
//
//   - One in a file that's open for writing, such as the destination of an
//     insert. DuckDB doesn't attach a file that the process has open for writing.
//   - A view, or a table with a generated column, because it can depend on the
//     connection. For example, current_database() would be the name of the scratch
//     database.
//   - One with a column that viewColumn can't convert, such as a list.
//   - One of a source whose location has params other than access_mode, because
//     ATTACH doesn't take DuckDB's settings.
//   - One in another database than the source's own, such as system.
//
// It attaches what's at the file's path, and not what tbl.Grip has open. That's
// another file if the path's file was replaced since tbl.Grip opened it. It also
// doesn't see a temporary table of tbl.Grip that hides the table: sq creates
// none in a source.
func (ScratchEngine) AttachTables(ctx context.Context, db sqlz.DB, tbls []driver.AttachTable) (
	attached []bool, err error,
) {
	log := lg.FromContext(ctx)
	attached = make([]bool, len(tbls))
	dbNames := map[string]string{}
	for i, tbl := range tbls {
		if attached[i], err = attachTable(ctx, db, dbNames, tbl); err != nil {
			if ctx.Err() != nil {
				return nil, errz.Err(ctx.Err())
			}
			log.Warn("Can't attach DuckDB table: will copy it",
				lga.Src, tbl.Grip.Source(), lga.Table, tbl.From, lga.Err, err)
			continue
		}
		if attached[i] {
			log.Debug("Attached table", lga.Src, tbl.Grip.Source(), lga.From, tbl.From, lga.To, tbl.To)
		}
	}
	return attached, nil
}

// attachTable creates the view tbl.To in db, which reads tbl.From in its source's
// file. It returns false if tbl has to be copied. The arg dbNames holds the name
// of the database that each file is attached as, by the file's path. If the file
// isn't in it, attachTable attaches it.
func attachTable(ctx context.Context, db sqlz.DB, dbNames map[string]string, tbl driver.AttachTable) (
	ok bool, err error,
) {
	fpath, ok := attachablePath(tbl.Grip)
	if !ok {
		return false, nil
	}
	from := tbl.From
	if from.Catalog != "" {
		if ok, err = isOwnDatabase(ctx, tbl.Grip, from.Catalog); err != nil || !ok {
			return false, err
		}
	}
	if from.Schema == "" {
		from.Schema = defaultSchema
	}

	if from.Catalog, ok = dbNames[fpath]; !ok {
		from.Catalog = fmt.Sprintf("src_%d", len(dbNames)+1)
		if err = attachFile(ctx, db, fpath, from.Catalog); err != nil {
			return false, err
		}
		dbNames[fpath] = from.Catalog
	}
	cols, err := viewColumns(ctx, db, from)
	if err != nil || len(cols) == 0 {
		return false, err
	}
	_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE VIEW %s AS SELECT %s FROM %s",
		tbl.To.Render(stringz.DoubleQuote), strings.Join(cols, ", "), from.Render(stringz.DoubleQuote)))
	return err == nil, errw(err)
}

// attachablePath returns the path of the file that has grip's data, or false if
// its tables have to be copied.
func attachablePath(grip driver.Grip) (fpath string, ok bool) {
	src, readOnly := grip.BackingSource()
	loc := src.Location.Reveal()
	parts, ok := parseLocation(loc)
	if !ok || !readOnly {
		return "", false // It's not a DuckDB source, or it's open for writing.
	}
	for key := range parts.params {
		if !strings.EqualFold(key, accessModeKey) {
			return "", false
		}
	}
	fpath = filePathFromLocation(loc)
	return fpath, fpath != ""
}

// attachFile attaches the DuckDB file at fpath to db, read-only, as dbName.
func attachFile(ctx context.Context, db sqlz.DB, fpath, dbName string) error {
	// Without TYPE, DuckDB infers the type of the database from the file.
	_, err := db.ExecContext(ctx, fmt.Sprintf("ATTACH %s AS %s (READ_ONLY, TYPE duckdb)",
		stringz.SingleQuote(fpath), stringz.DoubleQuote(dbName)))
	return errw(err)
}

// isOwnDatabase returns true if name is that of the database that grip is on, and
// not of another one that its connections have, such as system.
func isOwnDatabase(ctx context.Context, grip driver.Grip, name string) (bool, error) {
	db, err := grip.DB(ctx)
	if err != nil {
		return false, err
	}
	own, err := grip.SQLDriver().CurrentCatalog(ctx, db)
	return err == nil && identEqualFold(name, own), err
}

// viewColumns returns the columns to select from tbl, which has a catalog and
// schema, for a view that's the same as a copy of tbl. It returns none if tbl
// isn't a table, or has to be copied.
func viewColumns(ctx context.Context, db sqlz.DB, tbl tablefq.T) (cols []string, err error) {
	// Unlike DuckDB's names, lower also ignores the case of non-ASCII letters, so
	// this can return the columns of several tables.
	const q = `SELECT schema_name, table_name, c.column_name, c.data_type, c.is_generated
FROM duckdb_tables() JOIN duckdb_columns() c USING (database_name, schema_name, table_name)
WHERE database_name = ? AND lower(schema_name) = lower(?) AND lower(table_name) = lower(?)
ORDER BY c.column_index`
	rows, err := db.QueryContext(ctx, q, tbl.Catalog, tbl.Schema, tbl.Table)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	for rows.Next() {
		var schma, name, col, typ string
		var generated bool
		if err = rows.Scan(&schma, &name, &col, &typ, &generated); err != nil {
			return nil, errw(err)
		}
		if !identEqualFold(schma, tbl.Schema) || !identEqualFold(name, tbl.Table) {
			continue
		}
		expr, ok := viewColumn(col, typ)
		if generated || !ok {
			return nil, nil
		}
		cols = append(cols, expr)
	}
	return cols, errw(rows.Err())
}

// viewColumn returns an expression that converts the column name, whose type in
// DuckDB's catalog is typ, to the type that the column has in a copy: see
// CreateCopyTable. If the column kept its type, a join could have another result
// than with a copy. For example, DuckDB rounds the text "1.501" to compare it
// with a DECIMAL(5,2), and reads a TIMESTAMP in the session's time zone to compare
// it with a TIMESTAMP WITH TIME ZONE.
//
// It returns false if there may be no such expression. That's so for a type that
// it doesn't know, a type whose text in sq differs from DuckDB's, such as LIST or
// INTERVAL, and a type with values that a copy can't hold, and that DuckDB would
// change without an error, such as TIMESTAMP_NS.
func viewColumn(name, typ string) (expr string, ok bool) {
	if strings.HasSuffix(typ, "]") {
		return "", false // It's a list or an array, such as "DECIMAL(5,2)[]".
	}
	col := stringz.DoubleQuote(name)
	base, params, _ := strings.Cut(typ, "(")
	switch base {
	case "VARCHAR":
		// The column can have a collation. The catalog's type doesn't show it, and
		// a cast to VARCHAR keeps it.
		expr = col + ` COLLATE "binary"`
	case "TIMESTAMP WITH TIME ZONE":
		expr = col + " AT TIME ZONE 'UTC'"
	case "DECIMAL":
		var precision, scale int
		if _, err := fmt.Sscanf(params, "%d,%d)", &precision, &scale); err != nil ||
			scale > ingestDecimal.FractionalDigits || precision-scale > ingestDecimal.IntegerDigits {
			return "", false
		}
		fallthrough
	case "BIGINT", "BLOB", "BOOLEAN", "DATE", "DOUBLE", "ENUM", "FLOAT", "HUGEINT", "INTEGER", "SMALLINT",
		"TIME", "TIMESTAMP", "TIMESTAMP_MS", "TIMESTAMP_S", "TINYINT", "UBIGINT", "UHUGEINT", "UINTEGER",
		"USMALLINT", "UTINYINT", "UUID":
		// The cast is an error for a HUGEINT that a copy can't hold.
		expr = fmt.Sprintf("CAST(%s AS %s)", col, dbTypeNameFromKind(kindFromDBTypeName(typ)))
	default:
		return "", false
	}
	return expr + " AS " + col, true
}
