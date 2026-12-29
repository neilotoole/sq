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
// sources. These tables have to be copied:
//
//   - One in a file that's open for writing, such as the destination of an
//     insert. DuckDB doesn't attach a file that the process has open for writing.
//   - A view, because it can depend on the connection. For example,
//     current_database() would be the name of the scratch database.
//   - One of a source whose location has params other than access_mode, because
//     ATTACH doesn't take DuckDB's settings.
//   - One in another database than the source's own, such as system.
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
	if ok, err = isBaseTable(ctx, db, from); err != nil || !ok {
		return false, err
	}
	_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE VIEW %s AS SELECT * FROM %s",
		tbl.To.Render(stringz.DoubleQuote), from.Render(stringz.DoubleQuote)))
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

// isBaseTable returns true if tbl, which has a catalog and schema, is a table, and
// not a view.
func isBaseTable(ctx context.Context, db sqlz.DB, tbl tablefq.T) (ok bool, err error) {
	// DuckDB ignores the case of a name.
	const q = `SELECT count(*) > 0 FROM duckdb_tables()
WHERE database_name = ? AND lower(schema_name) = lower(?) AND lower(table_name) = lower(?)`
	err = db.QueryRowContext(ctx, q, tbl.Catalog, tbl.Schema, tbl.Table).Scan(&ok)
	return ok, errw(err)
}
