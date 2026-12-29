package sqlite3

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	sqlite3 "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// This file handles virtual tables that SQLite can't open, because the
// table's module or tokenizer isn't available in this build of sq, or because
// the module rejects the table's declaration or data. The error is confined to
// that table's metadata, so that it doesn't fail inspection of the whole source.
// See: https://github.com/neilotoole/sq/issues/1693

// isVTabClause is a SQL condition that's true for a sqlite_master row that
// describes a virtual table. SQLite normalizes the start of the stored
// statement, so the match is exact.
const isVTabClause = `type = 'table' AND substr("sql", 0, 21) == 'CREATE VIRTUAL TABLE'`

// getUnreadableVTab returns metadata for tblName, with [metadata.Table.Error]
// set, if tblName is a virtual table that can't be opened. Otherwise, it
// returns nil. The name is matched ignoring case, as SQLite does.
func getUnreadableVTab(ctx context.Context, db sqlz.DB, tblName string) (*metadata.Table, error) {
	const q = `SELECT name, sql, (SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1)
FROM sqlite_master WHERE name = ? COLLATE NOCASE AND ` + isVTabClause

	var name, ddl, schemaName string
	err := db.QueryRowContext(ctx, q, tblName).Scan(&name, &ddl, &schemaName)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil //nolint:nilnil // Documented: not an unreadable virtual table.
	case err != nil:
		return nil, errw(err)
	}

	return probeVTab(ctx, db, schemaName, name, ddl)
}

// getAllUnreadableVTabs returns metadata for each virtual table in db that
// can't be opened, with [metadata.Table.Error] set.
func getAllUnreadableVTabs(ctx context.Context, db sqlz.DB, schemaName string) ([]*metadata.Table, error) {
	const q = `SELECT name, sql FROM sqlite_master WHERE ` + isVTabClause + ` ORDER BY name`

	type vtab struct{ name, ddl string }
	var vtabs []vtab

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)
	for rows.Next() {
		var v vtab
		if err = rows.Scan(&v.name, &v.ddl); err != nil {
			return nil, errw(err)
		}
		vtabs = append(vtabs, v)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	var unreadable []*metadata.Table
	for _, v := range vtabs {
		tblMeta, err := probeVTab(ctx, db, schemaName, v.name, v.ddl)
		if err != nil {
			if isNotExistFor(err, v.name) {
				// Dropped by concurrent DDL since it was listed.
				continue
			}
			return nil, err
		}
		if tblMeta != nil {
			unreadable = append(unreadable, tblMeta)
		}
	}
	return unreadable, nil
}

// tableNamesJSON returns the names of tbls as a JSON array, for use as the
// argument of SQLite's json_each function.
func tableNamesJSON(tbls []*metadata.Table) (string, error) {
	names := make([]string, len(tbls))
	for i := range tbls {
		names[i] = tbls[i].Name
	}
	b, err := json.Marshal(names)
	if err != nil {
		return "", errz.Err(err)
	}
	return string(b), nil
}

// probeVTab tries to open the virtual table tblName, whose declaration is ddl.
// If it opens, probeVTab returns nil. If SQLite can't open it, the returned
// metadata has the reason in [metadata.Table.Error]. Any other failure, such as
// a canceled context or a locked database, says nothing about the table, and is
// returned as an error.
func probeVTab(ctx context.Context, db sqlz.DB, schemaName, tblName, ddl string) (*metadata.Table, error) {
	// Preparing the statement is enough to make SQLite open the table.
	rows, err := db.QueryContext(ctx, "SELECT 1 FROM "+stringz.DoubleQuote(tblName)+" LIMIT 0")
	if err == nil {
		err = rows.Err()
		sqlz.CloseRows(lg.FromContext(ctx), rows)
	}
	if err == nil {
		return nil, nil //nolint:nilnil // Documented: the table can be opened.
	}
	if ctx.Err() != nil {
		return nil, errz.Err(ctx.Err())
	}

	wrapped := errw(err)
	if isNotExistFor(wrapped, tblName) || !isVTabOpenError(err) {
		return nil, wrapped
	}

	return &metadata.Table{
		Name:        tblName,
		FQName:      schemaName + "." + tblName,
		TableType:   sqlz.TableTypeVirtual,
		DBTableType: sqlz.TableTypeTable,
		Error:       strings.TrimSpace(err.Error()),
		Definition:  ddl,
		RowCount:    -1, // Unknown.
	}, nil
}

// isVTabOpenError reports whether err has a code that SQLite returns if it can't
// open a virtual table. That's either the generic SQLITE_ERROR, as for "no such
// module", or SQLITE_CORRUPT_VTAB, if the table's own data is damaged. Codes
// such as SQLITE_BUSY, SQLITE_IOERR and plain SQLITE_CORRUPT are about the
// state of the database, not the table.
func isVTabOpenError(err error) bool {
	var sqliteErr sqlite3.Error
	return errors.As(err, &sqliteErr) &&
		(sqliteErr.Code == sqlite3.ErrError || sqliteErr.ExtendedCode == sqlite3.ErrCorruptVTab)
}
