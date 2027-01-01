package sqlite3

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	sqlite3 "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// This file handles virtual tables and views that SQLite can't read. It can't
// open a virtual table if the table's module or tokenizer isn't available in
// this build of sq, or if the module rejects the table's declaration or data. It
// can't open a view that uses something that's missing, such as a dropped table.
// Others can be opened, but fail when their rows are read. The error is confined
// to that table's metadata, so that it doesn't fail inspection of the whole
// source.
// See: https://github.com/neilotoole/sq/issues/1693
// See: https://github.com/neilotoole/sq/issues/2482

// getUnreadableTable returns metadata for tblName, with [metadata.Table.Error]
// set, if tblName is a virtual table or view and cause, the error from a query
// that reads it, says that it can't be read. Otherwise, it returns nil. The name
// is matched ignoring case, as SQLite does.
//
// If cause says that there's no such table, it could mean that tblName was
// dropped, or that a table it reads is missing, even if it names tblName: see
// [sl3shared.OmitDroppedUnreadable]. If tblName is still in sqlite_master, it's the latter.
func getUnreadableTable(ctx context.Context, db sqlz.DB, tblName string, opts driver.MetadataOpts, cause error,
) (*metadata.Table, error) {
	if !isUnreadableErr(cause) {
		return nil, nil //nolint:nilnil // Documented: not an unreadable table or view.
	}

	const q = `SELECT name, sql, type, (SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1)
FROM sqlite_master WHERE name = ? COLLATE NOCASE AND ` + sl3shared.IsUnreadableCandidateClause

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
	if !opts.SkipForeignKeys {
		incoming, fkErr := getTableIncomingFKs(ctx, db, name)
		if fkErr != nil {
			return nil, fkErr
		}
		tblMeta.FK = metadata.NewFKGroup(nil, incoming)
	}
	return tblMeta, nil
}

// getUnopenableTables returns metadata for each virtual table or view in db that
// can't be opened, with [metadata.Table.Error] set. A table that opens may still
// fail when its rows are read; see [newUnreadableTable]. The result can include a
// table that was dropped after it was listed; see [sl3shared.OmitDroppedUnreadable].
func getUnopenableTables(ctx context.Context, db sqlz.DB, schemaName string) ([]*metadata.Table, error) {
	const q = `SELECT name, sql, type FROM sqlite_master WHERE ` + sl3shared.IsUnreadableCandidateClause + ` ORDER BY name`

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
			return nil, err
		}
		if tblMeta != nil {
			unreadable = append(unreadable, tblMeta)
		}
	}
	return unreadable, nil
}

// probeTable tries to open the virtual table or view tblName, whose declaration
// is ddl and whose sqlite_master type is dbType. If it opens, probeTable returns
// nil. If SQLite can't open it, the returned metadata has the reason in
// [metadata.Table.Error]. Any other failure, such as a canceled context or a
// locked database, says nothing about the table, and is returned as an error.
//
// It doesn't read any rows, because that can be slow, and the caller may not
// want a row count. That's why it uses EXPLAIN: SQLite prepares the statement,
// which opens the table, but doesn't run it. A LIMIT 0 isn't enough, because
// SQLite can evaluate part of a view's query, such as a WITH query that's used
// twice, before it applies the limit.
func probeTable(ctx context.Context, db sqlz.DB, schemaName, tblName, ddl, dbType string) (*metadata.Table, error) {
	rows, err := db.QueryContext(ctx, "EXPLAIN SELECT 1 FROM "+stringz.DoubleQuote(tblName))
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

	if !isUnreadableErr(err) {
		return nil, errw(err)
	}
	return newUnreadableTable(tblName, schemaName+"."+tblName, dbType, ddl, err), nil
}

// newUnreadableTable returns metadata for a virtual table or view that can't be
// read because of cause. See [sl3shared.NewUnreadableTable].
func newUnreadableTable(name, fqName, dbType, ddl string, cause error) *metadata.Table {
	return sl3shared.NewUnreadableTable(name, fqName, dbType, ddl, strings.TrimSpace(cause.Error()))
}

// canBeUnreadable reports whether err, from a query that reads the rows of
// tblMeta, means that tblMeta should be listed as unreadable, rather than
// failing the scan of its source. It's the equivalent of
// [sl3shared.IsUnreadableCandidateClause] for a table whose metadata has been read.
func canBeUnreadable(tblMeta *metadata.Table, err error) bool {
	return tblMeta.TableType != sqlz.TableTypeTable && isUnreadableErr(err)
}

// isUnreadableErr reports whether err has a code that SQLite returns if it can't
// read a virtual table or view, as opposed to one about the state of the
// database, such as SQLITE_BUSY, SQLITE_IOERR or plain SQLITE_CORRUPT.
func isUnreadableErr(err error) bool {
	var sqliteErr sqlite3.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	switch sqliteErr.Code {
	case sqlite3.ErrError:
		// The generic code, as for "no such module" or "no such table".
		return true
	case sqlite3.ErrMismatch, sqlite3.ErrTooBig, sqlite3.ErrRange:
		// A view's query failed on a value: a LIMIT that isn't an integer, a string
		// or blob that's too long, or an FTS5 column number that's out of range.
		return true
	default:
		// A virtual table's own data is damaged.
		return sqliteErr.ExtendedCode == sqlite3.ErrCorruptVTab
	}
}
