package rqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/rqlite/gorqlite"

	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// This file handles virtual tables and views that SQLite can't read, such as a
// view of a table that was dropped. The error is confined to that table's
// metadata, so that it doesn't fail inspection of the whole source. It matches
// the sqlite3 driver, except that it makes fewer requests. It tests many tables in
// one request, and only if the query that reads the columns of all tables fails, or
// if the rows aren't counted, because then nothing else would read the views.
// See: https://github.com/neilotoole/sq/issues/2482

// getUnreadableTable returns metadata for tblName, with [metadata.Table.Error]
// set, if tblName is a virtual table or view and cause, the error from a query
// that reads it, says that it can't be read. Otherwise, it returns nil. The name
// is matched ignoring case, as SQLite does.
//
// If cause says that there's no such table, it could mean that tblName was
// dropped, or that a table it reads is missing. If tblName is still in
// sqlite_master, it's the latter.
func getUnreadableTable(ctx context.Context, db sqlz.DB, tblName string, opts driver.MetadataOpts, cause error,
) (*metadata.Table, error) {
	if !isUnreadableErr(cause) {
		return nil, nil //nolint:nilnil // Documented: not an unreadable table or view.
	}

	const q = `SELECT name, COALESCE(sql, ''), type FROM sqlite_master WHERE name = ? COLLATE NOCASE AND ` +
		sl3shared.IsUnreadableCandidateClause
	var name, ddl, dbType string
	err := db.QueryRowContext(ctx, q, tblName).Scan(&name, &ddl, &dbType)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil //nolint:nilnil // Documented: not an unreadable table or view.
	case err != nil:
		return nil, errw(err)
	}

	tblMeta := newUnreadableTable(name, defaultSchema+"."+name, dbType, ddl, cause)
	if tblMeta.Triggers, err = getTableTriggers(ctx, db, name); err != nil {
		return nil, err
	}
	if !opts.SkipForeignKeys {
		incoming, fkErr := getTableIncomingFKs(ctx, db, name)
		if fkErr != nil {
			return nil, errz.Wrapf(fkErr, "rqlite: failed to read incoming foreign keys for {%s}", name)
		}
		tblMeta.FK = metadata.NewFKGroup(nil, incoming)
	}
	return tblMeta, nil
}

// getUnopenableTables returns metadata for each virtual table or view in db that
// can't be opened, with [metadata.Table.Error] set. A table that opens may still
// fail when its rows are read. The result can include a table that was dropped
// after it was listed; see [sl3shared.OmitDroppedUnreadable].
func getUnopenableTables(ctx context.Context, db sqlz.DB, schemaName string) ([]*metadata.Table, error) {
	const q = `SELECT name, COALESCE(sql, ''), type FROM sqlite_master WHERE ` +
		sl3shared.IsUnreadableCandidateClause + ` ORDER BY name`
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var names, ddls, dbTypes []string
	for rows.Next() {
		var name, ddl, dbType string
		if err = rows.Scan(&name, &ddl, &dbType); err != nil {
			return nil, errw(err)
		}
		names, ddls, dbTypes = append(names, name), append(ddls, ddl), append(dbTypes, dbType)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	results, err := openTables(ctx, db, names)
	if err != nil {
		return nil, err
	}
	var unopenable []*metadata.Table
	for i, result := range results {
		if result.err != nil {
			unopenable = append(unopenable,
				newUnreadableTable(names[i], schemaName+"."+names[i], dbTypes[i], ddls[i], result.err))
		}
	}
	return unopenable, nil
}

// openTables tests whether each of the named virtual tables and views can be
// opened. The result for one that can has the value -1, for its row count, which
// isn't known.
//
// It doesn't read any rows, because that can be slow. SQLite opens each table
// when it prepares the query, but never runs the subquery.
func openTables(ctx context.Context, db sqlz.DB, names []string) ([]tblResult, error) {
	return selectPerTable(ctx, db, names, "CASE WHEN 0 THEN (SELECT 1 FROM %s) ELSE -1 END")
}

// tblResult is the result for one table of a query of several.
type tblResult struct {
	// err is the reason that the table couldn't be read. It's nil if val is valid.
	err error
	val int64
}

// selectPerTable returns the value of an integer expression for each of the named
// tables, in the same order. Arg exprTpl is the expression, with a %s verb for the
// quoted name of the table. If a table can't be read, or was dropped, the error is
// in the result of that table. Any other error is returned.
//
// It sends a query for each table, but many in one request, so that the number of
// requests doesn't grow with each table. The server returns a result or an error for
// each query, so one that fails doesn't affect the others.
func selectPerTable(ctx context.Context, db sqlz.DB, names []string, exprTpl string) ([]tblResult, error) {
	// This limits how much work is done in one request, which can time out.
	const maxBatch = 500

	results := make([]tblResult, 0, len(names))
	for batch := range slices.Chunk(names, maxBatch) {
		stmts := make([]gorqlite.ParameterizedStatement, len(batch))
		for i, name := range batch {
			stmts[i].Query = "SELECT " + fmt.Sprintf(exprTpl, stringz.DoubleQuote(name))
		}
		qrs, err := queryBatch(ctx, db, stmts)
		if err != nil {
			return nil, err
		}
		for i := range qrs {
			result, resultErr := newTblResult(&qrs[i])
			if resultErr != nil {
				return nil, resultErr
			}
			results = append(results, result)
		}
	}
	return results, nil
}

// newTblResult returns the result in qr, which is that of a query that returns an
// integer. If qr has an error that isn't about one table, that's returned instead.
func newTblResult(qr *gorqlite.QueryResult) (result tblResult, err error) {
	if qr.Err != nil {
		if err = errwStatement(qr.Err); !isUnreadableErr(err) {
			return result, err
		}
		result.err = err
		return result, nil
	}
	if !qr.Next() {
		return result, errz.New("rqlite: query for a table returned no rows")
	}
	return result, errz.Err(qr.Scan(&result.val))
}

// queryBatch runs stmts, which must be queries, in a single request, and returns
// the result of each. If a query fails, its result has the error. The returned error
// is for the request as a whole. Arg db must be a *sql.DB or *sql.Conn.
func queryBatch(ctx context.Context, db sqlz.DB, stmts []gorqlite.ParameterizedStatement,
) (results []gorqlite.QueryResult, err error) {
	var conn *sql.Conn
	switch db := db.(type) {
	case *sql.DB:
		if conn, err = db.Conn(ctx); err != nil {
			return nil, errw(err)
		}
		defer lg.WarnIfFuncError(lg.FromContext(ctx), lgm.CloseConn, conn.Close)
	case *sql.Conn:
		conn = db
	default:
		return nil, errz.Errorf("rqlite: query batch: unsupported db type %T", db)
	}

	err = conn.Raw(func(raw any) error {
		gc, ok := raw.(gorqliteQueryer)
		if !ok {
			return errz.Errorf("rqlite: driver conn is %T, expected gorqlite-backed", raw)
		}
		var queryErr error
		results, queryErr = gc.QueryParameterizedContext(ctx, stmts)
		return queryErr
	})
	if _, ok := errors.AsType[gorqlite.StatementErrors](err); err != nil && !ok {
		return nil, errw(err)
	}
	if len(results) != len(stmts) {
		return nil, errz.Errorf("rqlite: query batch: expected %d results but got %d", len(stmts), len(results))
	}
	return results, nil
}

// gorqliteQueryer is the method of gorqlite's connection that runs many queries in
// one request. See gorqliteWriter for why it's an interface.
type gorqliteQueryer interface {
	QueryParameterizedContext(context.Context, []gorqlite.ParameterizedStatement) ([]gorqlite.QueryResult, error)
}

var _ gorqliteQueryer = (*gorqlite.Connection)(nil)

// newUnreadableTable returns metadata for a virtual table or view that can't be
// read because of cause. See [sl3shared.NewUnreadableTable].
func newUnreadableTable(name, fqName, dbType, ddl string, cause error) *metadata.Table {
	reason := cause.Error()
	if stmtErr, ok := errors.AsType[*gorqlite.StatementError](cause); ok {
		// Leave out gorqlite's preamble, "there were 1 statement errors".
		reason = stmtErr.Message
	}
	return sl3shared.NewUnreadableTable(name, fqName, dbType, ddl, strings.TrimSpace(reason))
}

// canBeUnreadable reports whether err, from a query that reads only tblMeta, means
// that tblMeta should be listed as unreadable, rather than failing the scan of its
// source. It's the equivalent of [sl3shared.IsUnreadableCandidateClause] for a table
// whose metadata has been read.
func canBeUnreadable(tblMeta *metadata.Table, err error) bool {
	return tblMeta.TableType != sqlz.TableTypeTable && isUnreadableErr(err)
}

// isVanished reports whether err, from a query that reads only tblMeta, means
// that tblMeta was dropped. It's always false for a virtual table or view, because
// the missing table could be one that it reads. Such a table is listed as
// unreadable, unless [sl3shared.OmitDroppedUnreadable] finds that it no longer exists.
func isVanished(tblMeta *metadata.Table, err error) bool {
	return tblMeta.TableType == sqlz.TableTypeTable && errz.Has[*driver.NotExistError](err)
}

// isUnreadableErr reports whether err is a statement error that SQLite returns if
// it can't read a virtual table or view, or if a table doesn't exist, as opposed to
// one about the state of the database, such as SQLITE_BUSY or SQLITE_IOERR.
//
// A server older than rqlite v10.6.0 doesn't return SQLite's codes. Nor does any
// server if the error isn't from SQLite, such as a timeout. Then, only an error for
// something that's missing is recognized, by its message.
func isUnreadableErr(err error) bool {
	stmtErr, ok := errors.AsType[*gorqlite.StatementError](err)
	if !ok {
		return false
	}
	if stmtErr.SQLite == nil {
		// For example, "no such table: main.actor" or "no such module: fts4".
		return strings.HasPrefix(stmtErr.Message, "no such ")
	}

	const (
		sqliteError       = 1  // The generic code, as for "no such table".
		sqliteSchema      = 17 // The schema changed.
		sqliteTooBig      = 18 // A string or blob is too long.
		sqliteMismatch    = 20 // For example, a LIMIT that isn't an integer.
		sqliteAuth        = 23 // For example, a view reads a pragma that the server refuses.
		sqliteRange       = 25 // For example, an FTS5 column number that's out of range.
		sqliteCorruptVTab = 267
	)
	switch stmtErr.SQLite.Code {
	case sqliteError, sqliteTooBig, sqliteMismatch, sqliteAuth, sqliteRange:
		return true
	case sqliteSchema:
		// If the schema changed after the server prepared the query, SQLite prepares
		// it again. If that fails, the message is for the real error, such as "no such
		// table: main.actor", but the code is still this one.
		return stmtErr.Message != "database schema has changed"
	default:
		// A virtual table's own data is damaged.
		return stmtErr.SQLite.ExtendedCode == sqliteCorruptVTab
	}
}

// mayBeUnopenable reports whether err, from a query that reads the columns of all
// tables, could be caused by one that can't be opened. That's so for the errors of
// [isUnreadableErr], and for SQLITE_CORRUPT. If a virtual table's data is damaged, a
// pragma function returns that code without the extended code for a virtual table, as
// if the whole database were damaged.
func mayBeUnopenable(err error) bool {
	if err == nil {
		return false
	}
	if stmtErr, ok := errors.AsType[*gorqlite.StatementError](err); ok && stmtErr.SQLite != nil {
		const sqliteCorrupt = 11
		return stmtErr.SQLite.Code == sqliteCorrupt || isUnreadableErr(err)
	}
	// The error also ends the transaction that the query is in. The server then
	// returns it for the request instead of the statement, without the codes.
	return isUnreadableErr(err) || err.Error() == "database disk image is malformed"
}
