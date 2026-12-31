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

// isUnreadableCandidateClause is a SQL condition that's true for the
// sqlite_master row of a virtual table or view. Those are the tables that can
// fail to be read while the rest of the database is fine: a virtual table's
// module may be unavailable, or its data damaged, and a view's query may use
// something that's missing. See also [canBeUnreadable].
const isUnreadableCandidateClause = `(type = 'view' OR (` + isVTabClause + `))`

// getUnreadableTable returns metadata for tblName, with [metadata.Table.Error]
// set, if tblName is a virtual table or view and cause, the error from a query
// that reads it, says that it can't be read. Otherwise, it returns nil. The name
// is matched ignoring case, as SQLite does.
func getUnreadableTable(ctx context.Context, db sqlz.DB, tblName string, cause error) (*metadata.Table, error) {
	if !isUnreadableErr(cause) || isNotExistFor(errw(cause), tblName) {
		return nil, nil //nolint:nilnil // Documented: not an unreadable table or view.
	}

	const q = `SELECT name, sql, type, (SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1)
FROM sqlite_master WHERE name = ? COLLATE NOCASE AND ` + isUnreadableCandidateClause

	var name, ddl, dbType, schemaName string
	err := db.QueryRowContext(ctx, q, tblName).Scan(&name, &ddl, &dbType, &schemaName)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil //nolint:nilnil // Documented: not an unreadable table or view.
	case err != nil:
		return nil, errw(err)
	}

	tblMeta := newUnreadableTable(name, schemaName+"."+name, dbType, ddl, cause)
	if tblMeta.Triggers, err = getTableTriggers(ctx, db, name); err != nil {
		return nil, err
	}
	incoming, err := getTableIncomingFKs(ctx, db, name)
	if err != nil {
		return nil, err
	}
	tblMeta.FK = metadata.NewFKGroup(nil, incoming)
	return tblMeta, nil
}

// getUnopenableTables returns metadata for each virtual table or view in db that
// can't be opened, with [metadata.Table.Error] set. A table that opens may still
// fail when its rows are read; see [newUnreadableTable].
func getUnopenableTables(ctx context.Context, db sqlz.DB, schemaName string) ([]*metadata.Table, error) {
	const q = `SELECT name, sql, type FROM sqlite_master WHERE ` + isUnreadableCandidateClause + ` ORDER BY name`

	type candidate struct{ name, ddl, dbType string }
	var candidates []candidate

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.name, &c.ddl, &c.dbType); err != nil {
			return nil, errw(err)
		}
		candidates = append(candidates, c)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	var unreadable []*metadata.Table
	for _, c := range candidates {
		tblMeta, err := probeTable(ctx, db, schemaName, c.name, c.ddl, c.dbType)
		if err != nil {
			if isNotExistFor(err, c.name) {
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

// probeTable tries to open the virtual table or view tblName, whose declaration
// is ddl and whose sqlite_master type is dbType. If it opens, probeTable returns
// nil. If SQLite can't open it, the returned metadata has the reason in
// [metadata.Table.Error]. Any other failure, such as a canceled context or a
// locked database, says nothing about the table, and is returned as an error.
//
// It doesn't read any rows, because that can be slow, and the caller may not
// want a row count.
func probeTable(ctx context.Context, db sqlz.DB, schemaName, tblName, ddl, dbType string) (*metadata.Table, error) {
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
	if isNotExistFor(wrapped, tblName) || !isUnreadableErr(err) {
		return nil, wrapped
	}
	return newUnreadableTable(tblName, schemaName+"."+tblName, dbType, ddl, err), nil
}

// newUnreadableTable returns metadata for a virtual table or view that can't be
// read because of cause. Arg dbType is its sqlite_master type, and ddl its
// declaration. As [metadata.Table.Error] documents, the metadata has no columns,
// even if they're known because it's reading the rows that fails.
func newUnreadableTable(name, fqName, dbType, ddl string, cause error) *metadata.Table {
	tblMeta := &metadata.Table{
		Name:        name,
		FQName:      fqName,
		TableType:   sqlz.TableTypeVirtual,
		DBTableType: dbType,
		Error:       strings.TrimSpace(cause.Error()),
		Definition:  ddl,
		RowCount:    -1, // Unknown.
	}
	if dbType == sqlz.TableTypeView {
		tblMeta.TableType = sqlz.TableTypeView
		tblMeta.ViewDefinition = ddl
	}
	return tblMeta
}

// canBeUnreadable reports whether err, from a query that reads the rows of
// tblMeta, means that tblMeta should be listed as unreadable, rather than
// failing the scan of its source. It's the equivalent of
// [isUnreadableCandidateClause] for a table whose metadata has been read.
func canBeUnreadable(tblMeta *metadata.Table, err error) bool {
	return tblMeta.TableType != sqlz.TableTypeTable && isUnreadableErr(err)
}

// isUnreadableErr reports whether err has a code that SQLite returns if it can't
// read a virtual table or view. That's either the generic SQLITE_ERROR, as for
// "no such module" or "no such table", or SQLITE_CORRUPT_VTAB, if a virtual
// table's own data is damaged. Codes such as SQLITE_BUSY, SQLITE_IOERR and plain
// SQLITE_CORRUPT are about the state of the database, not the table.
func isUnreadableErr(err error) bool {
	var sqliteErr sqlite3.Error
	return errors.As(err, &sqliteErr) &&
		(sqliteErr.Code == sqlite3.ErrError || sqliteErr.ExtendedCode == sqlite3.ErrCorruptVTab)
}
