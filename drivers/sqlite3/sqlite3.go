// Package sqlite3 implements the sq driver for SQLite.
// The backing SQL driver is mattn/sqlite3.
package sqlite3

import "C"

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"time"

	msqlite3 "github.com/mattn/go-sqlite3"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/core/uuidz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

const (

	// dbDrvr is the backing sqlite3 SQL driver impl name.
	dbDrvr = "sqlite3"

	// Prefix is the scheme+separator value "sqlite3://".
	Prefix = "sqlite3://"
)

// NewDBDriver returns the database/sql driver with the functions that
// sq uses when rebuilding tables, such as the float formatter used by
// alterProjection.
func NewDBDriver() *msqlite3.SQLiteDriver {
	return &msqlite3.SQLiteDriver{
		ConnectHook: func(conn *msqlite3.SQLiteConn) error {
			return errz.Err(conn.RegisterFunc("sq_format_float", kind.FormatIngestFloat, true))
		},
	}
}

var _ driver.Provider = (*Provider)(nil)

// Provider is the SQLite3 implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.SQLite {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log}, nil
}

var _ driver.SQLDriver = (*driveri)(nil)

// driveri is the SQLite3 implementation of driver.SQLDriver.
type driveri struct {
	log *slog.Logger
}

// ConnParams implements driver.SQLDriver.
// See: https://github.com/mattn/go-sqlite3#connection-string.
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{
		"_auth":                     nil,
		"_auth_crypt":               {"SHA1", "SSHA1", "SHA256", "SSHA256", "SHA384", "SSHA384", "SHA512", "SSHA512"},
		"_auth_pass":                nil,
		"_auth_salt":                nil,
		"_auth_user":                nil,
		"_auto_vacuum":              {"none", "full", "incremental"},
		"_busy_timeout":             nil,
		"_cache_size":               {"-2000"},
		"_case_sensitive_like":      {"true", "false"},
		"_defer_foreign_keys":       {"true", "false"},
		"_foreign_keys":             {"true", "false"},
		"_ignore_check_constraints": {"true", "false"},
		"_journal_mode":             {"DELETE", "TRUNCATE", "PERSIST", "MEMORY", "WAL", "OFF"},
		"_loc":                      nil,
		"_locking_mode":             {"NORMAL", "EXCLUSIVE"},
		"_mutex":                    {"no", "full"},
		"_query_only":               {"true", "false"},
		"_recursive_triggers":       {"true", "false"},
		"_secure_delete":            {"true", "false", "FAST"},
		"_synchronous":              {"OFF", "NORMAL", "FULL", "EXTRA"},
		"_txlock":                   {"immediate", "deferred", "exclusive"},
		"cache":                     {"shared", "private"},
		"immutable":                 {"1", "0"},
		"mode":                      {"ro", "rw", "rwc", "memory"},
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.SQLite,
		Schemes: []string{"sqlite3"},
		Segments: []driver.Segment{
			{Kind: driver.SegPathFile},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// DBProperties implements driver.SQLDriver.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return getDBProperties(ctx, db)
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:          drivertype.SQLite,
		Description:   "SQLite",
		Doc:           "https://github.com/mattn/go-sqlite3",
		IsSQL:         true,
		IsEmbeddedSQL: true,
	}
}

// Open implements driver.Driver. Only driver.ModeReadOnlyExplicit makes the
// connection read-only, but either read-only mode refuses a database file that
// doesn't exist, instead of creating it. See doOpen.
func (d *driveri) Open(ctx context.Context, src *source.Source, mode driver.AccessMode) (driver.Grip, error) {
	// OpeningPing also logs the source on failure. A resolved secret can
	// occur anywhere in the location, including the file path.
	logSrc := src
	if mode.IsReadOnly() {
		logSrc = src.Clone()
		logSrc.Location = stringz.Redacted
	}
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, logSrc)

	db, err := d.doOpen(ctx, src, mode)
	if err != nil {
		return nil, err
	}

	ver, err := driver.OpeningPing(ctx, logSrc, db, d.DBSemver)
	if err != nil {
		return nil, err
	}

	g := &grip{log: d.log, db: db, src: src, drvr: d}
	g.semver.Prime(ver)
	return g, nil
}

// doOpen opens src. SQLite creates a missing database file when it opens
// it, so for a read-only mode, doOpen returns an error for a missing file
// instead: a command that only reads doesn't leave an empty database file
// behind (gh1599). This matches DuckDB, which can't open a missing file
// read-only. A read-write open still creates the file, which is how
// "sq add" and an insert into a new file work, unless the location has
// mode=ro, mode=rw or immutable=1. The location's params apply in every mode, so a
// read-write open of a "?mode=ro" source can't write to it (gh2209).
func (d *driveri) doOpen(ctx context.Context, src *source.Source, mode driver.AccessMode) (*sql.DB, error) {
	dsn, err := dsnFromLocation(src.Location)
	if err != nil {
		return nil, err
	}

	if dsn, err = connDSN(src.Handle, dsn, mode); err != nil {
		return nil, err
	}

	db := sql.OpenDB(&connector{
		driver:    NewDBDriver(),
		dsn:       dsn,
		queryOnly: mode == driver.ModeReadOnlyExplicit,
	})
	driver.ConfigureDB(ctx, db, src.Options)
	if !d.CanReopenReadOnly(src.Location) {
		// SQLite deletes an in-memory or temporary database when its
		// connection closes. So, whatever the pool options, the pool must keep
		// one connection open, or the data is lost between queries.
		db.SetMaxIdleConns(max(1, driver.OptConnMaxIdle.Get(src.Options)))
		db.SetConnMaxIdleTime(0)
		db.SetConnMaxLifetime(0)
	}
	return db, nil
}

// connector scrubs errors before OpeningPing logs them and on
// every subsequent connection opened by the pool.
type connector struct {
	driver *msqlite3.SQLiteDriver
	dsn    string

	// queryOnly makes each connection refuse writes, including to temp tables
	// and attached files. It backs up mode=ro, which protects only the
	// source's own connection to its file: SQL could still attach a file, even
	// the source's, and write to it (gh2037). See setQueryOnly.
	queryOnly bool
}

func (c *connector) Driver() sqldriver.Driver { return c.driver }

func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)
	if err != nil {
		// Only the driver sees the DSN. Scrub its error before errz records
		// the message for stack output, leaving context errors untouched.
		return nil, errz.Err(scrubQueryError(c.dsn, err))
	}
	if !c.queryOnly {
		return conn, nil
	}

	if err = setQueryOnly(ctx, conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// setQueryOnly sets query_only on conn, and then refuses SQL that would turn it
// off, or that would change an attached file in spite of it. SQLite's
// query_only doesn't block a change of journal mode or a WAL checkpoint.
//
// One change is still possible: when an attached WAL database is closed, SQLite
// can move data that's already committed from the "-wal" file to the main file.
func setQueryOnly(ctx context.Context, conn sqldriver.Conn) error {
	sqliteConn, ok := conn.(*msqlite3.SQLiteConn)
	if !ok {
		return errz.Errorf("unexpected SQLite connection type %T", conn)
	}
	if _, err := sqliteConn.ExecContext(ctx, "PRAGMA query_only = ON", nil); err != nil {
		return errw(err)
	}

	sqliteConn.RegisterAuthorizer(func(op int, name, arg, _ string) int {
		if op != msqlite3.SQLITE_PRAGMA {
			return msqlite3.SQLITE_OK
		}
		switch strings.ToLower(name) {
		case "query_only", "wal_checkpoint":
			// For query_only, an empty arg can mean either no argument or an
			// empty string, which turns it off, so refuse to read it too.
			return msqlite3.SQLITE_DENY
		case "journal_mode":
			if arg != "" {
				return msqlite3.SQLITE_DENY
			}
		}
		return msqlite3.SQLITE_OK
	})
	return nil
}

// Truncate implements driver.Driver.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, reset bool) (affected int64,
	err error,
) {
	db, err := d.doOpen(ctx, src, driver.ModeReadWrite)
	if err != nil {
		return 0, errw(err)
	}
	defer lg.WarnIfFuncError(d.log, lgm.CloseDB, db.Close)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, errw(err)
	}

	affected, err = sqlz.ExecAffected(ctx, tx, "DELETE FROM "+stringz.DoubleQuote(tbl))
	if err != nil {
		return affected, errz.Append(err, errw(tx.Rollback()))
	}

	if reset {
		// First check that the sqlite_sequence table event exists. It
		// may not exist if there are no auto-increment columns?
		const q = `SELECT COUNT(name) FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'`
		var count int64
		err = tx.QueryRowContext(ctx, q).Scan(&count)
		if err != nil {
			return 0, errz.Append(err, errw(tx.Rollback()))
		}

		if count > 0 {
			_, err = tx.ExecContext(ctx, "UPDATE sqlite_sequence SET seq = 0 WHERE name = ?", tbl)
			if err != nil {
				return 0, errz.Append(err, errw(tx.Rollback()))
			}
		}
	}

	return affected, errw(tx.Commit())
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type != drivertype.SQLite {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", drivertype.SQLite, src.Type)
	}
	return src, nil
}

// Ping implements driver.Driver. As with Open, a read-only ping of a missing
// database file returns an error instead of creating the file, while a
// read-write ping creates it, so "sq add" of a new .sqlite file still
// creates it. If the location has mode=ro, mode=rw or immutable=1, a
// read-write ping of a missing file returns an error too. See driver.Driver.Ping.
func (d *driveri) Ping(ctx context.Context, src *source.Source, mode driver.AccessMode) error {
	db, err := d.doOpen(ctx, src, mode)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	if err = db.PingContext(ctx); err != nil {
		err = errz.Wrapf(err, "ping %s", src.Handle)
		if mode.IsReadOnly() {
			// The file may have disappeared since checkFileExists.
			return err
		}
		// Preserve the warning-only behavior of a read-write ping by "sq add".
		lg.FromContext(ctx).Warn("ping failed", lga.Handle, src.Handle, lga.Err, err)
	}
	return nil
}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		CanWidenIngest: true,
		ClassifyFunc:   dialect.SQLiteFuncClass,
		Type:           drivertype.SQLite,
		Placeholders:   placeholders,
		Enquote:        stringz.DoubleQuote,
		MaxBatchValues: 500,
		TextKinds:      []kind.Kind{kind.UUID},
		SingleWriter:   true,
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    dialect.DefaultExecModeFor,
		Joins:          jointype.All(),
		Catalog:        false,
	}
}

func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)
	for i := 0; i < numRows; i++ {
		rows[i] = "(" + stringz.RepeatJoin("?", numCols, driver.Comma) + ")"
	}
	return strings.Join(rows, driver.Comma)
}

// Renderer implements driver.SQLDriver.
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	const schemaFrag = `(SELECT name FROM pragma_database_list ORDER BY seq limit 1)`
	r.FunctionOverrides[ast.FuncNameSchema] = render.FuncOverrideString(schemaFrag)

	// SQLite doesn't support catalogs, so we just return the string "default".
	// We could return empty string, but that may be even more confusing, and would
	// make SQLite the odd man out, as the other SQL drivers (even MySQL)
	// have a value for catalog.
	const catalogFrag = `(SELECT 'default')`
	r.FunctionOverrides[ast.FuncNameCatalog] = render.FuncOverrideString(catalogFrag)

	r.FunctionOverrides[ast.FuncNameContains] = renderFuncContainsInstr
	r.FunctionOverrides[ast.FuncNameStartsWith] = renderFuncStartsWithSubstr
	r.FunctionOverrides[ast.FuncNameEndsWith] = renderFuncEndsWithSubstr
	r.FunctionOverrides[ast.FuncNameIContains] = renderFuncIContainsLike
	r.FunctionOverrides[ast.FuncNameIStartsWith] = renderFuncIStartsWithLike
	r.FunctionOverrides[ast.FuncNameIEndsWith] = renderFuncIEndsWithLike
	// SQLite's default LIKE is ASCII case-insensitive, so like and
	// ilike are structurally identical — both register the same
	// renderer to make the equivalence explicit.
	r.FunctionOverrides[ast.FuncNameLike] = renderFuncLike
	r.FunctionOverrides[ast.FuncNameILike] = renderFuncLike

	// sum() is harmonized to decimal across drivers (issue #839). SQLite has no
	// decimal type and reports no usable type for a sum() expression, so a SQL
	// cast can't pin the surfaced type. Instead, pin the result kind here; the
	// driver applies it when building record metadata, scanning the value as a
	// decimal. Note: SQLite computes sum() over a non-integer column in floating
	// point, so a decimal-column sum may still carry that drift (e.g.
	// 67416.51000000001); the kind is unified, but the engine's computed value
	// is not corrected.
	r.FunctionResultKinds[ast.FuncNameSum] = kind.Decimal

	return r
}

// CopyTable implements driver.SQLDriver.
//
// The implementation reads the source table's CREATE statement from
// sqlite_master, extracts the table identifier (with byte offsets) via
// the shared sqlparser package, and substitutes the destination name in
// place. Self-referential foreign keys (REFERENCES <src>(...) inside
// the same CREATE TABLE) are also rewritten to point at the destination
// so the destination's FKs resolve against itself rather than the
// source. Cross-table FKs (REFERENCES other(...) where other != src)
// are left untouched.
//
// The source table's companion objects (indexes and triggers, which
// live as separate sqlite_master rows) are also copied (gh758), with
// each companion renamed to "<orig-name>_<dest-table>" because index
// and trigger names are schema-global in SQLite. Companions are created
// after the data copy so that copied triggers don't fire on (or mutate)
// the rows being copied. See copyTableCompanionDDL for the rewrite
// details and limitations.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB,
	fromTbl, toTbl tablefq.T, copyData bool,
) (int64, error) {
	// Per https://stackoverflow.com/questions/12730390/copy-table-structure-to-new-table-in-sqlite3
	// It is possible to copy the table structure with a simple statement:
	//  CREATE TABLE copied AS SELECT * FROM mytable WHERE 0
	// However, this does not keep the type information as desired. Thus
	// we need to do something more complicated.

	// First we get the original CREATE TABLE statement.
	masterTbl := tablefq.T{Schema: fromTbl.Schema, Table: "sqlite_master"}
	q := fmt.Sprintf("SELECT sql FROM %s WHERE type='table' AND name=%s",
		masterTbl.Render(stringz.DoubleQuote),
		stringz.SingleQuote(fromTbl.Table))
	var ogTblCreateStmt string
	err := db.QueryRowContext(ctx, q).Scan(&ogTblCreateStmt)
	if err != nil {
		return 0, errw(err)
	}

	// Extract the table identifier (with byte offsets) from the
	// CREATE TABLE statement. Offsets let us splice the new identifier
	// without strings.Replace, which is fragile when the identifier
	// recurs elsewhere in the DDL (CHECK exprs, default literals, etc.).
	ogIdent, err := sqlparser.ExtractTableIdentFromCreateTableStmt(ogTblCreateStmt)
	if err != nil {
		return 0, errz.Wrap(err, "sqlite3: copy table")
	}

	identStart := ogIdent.TableOffset
	if ogIdent.SchemaOffset >= 0 {
		identStart = ogIdent.SchemaOffset
	}
	identEnd := ogIdent.TableOffset + len(ogIdent.RawTable)
	destQuoted := toTbl.Render(stringz.DoubleQuote)

	edits := []sqlparser.Edit{{
		Start:       identStart,
		End:         identEnd,
		Replacement: destQuoted,
	}}

	// Rewrite self-FKs so the destination's REFERENCES point at itself
	// rather than the source (gh759). Cross-table FKs are left alone.
	// SQLite's foreign_table grammar rule is a single any_name (no
	// schema qualification permitted), so the replacement here is the
	// destination's bare table token even when destQuoted carries a
	// "schema"."table" prefix for the CREATE TABLE identifier edit.
	destTableQuoted := stringz.DoubleQuote(toTbl.Table)
	fkRefs, err := sqlparser.ExtractForeignTableRefsFromCreateTableStmt(ogTblCreateStmt)
	if err != nil {
		return 0, errz.Wrap(err, "sqlite3: copy table")
	}
	for _, r := range fkRefs {
		if !strings.EqualFold(r.Table, ogIdent.Table) {
			continue
		}
		edits = append(edits, sqlparser.Edit{
			Start:       r.TableOffset,
			End:         r.TableOffset + len(r.RawTable),
			Replacement: destTableQuoted,
		})
	}

	destTblCreateStmt, err := sqlparser.ApplyEdits(ogTblCreateStmt, edits)
	if err != nil {
		return 0, errz.Wrap(err, "sqlite3: copy table: failed to apply DDL rewrites")
	}

	// Read and rewrite the companion (index and trigger) DDL up front,
	// before any writes, so a rewrite failure aborts the copy cleanly.
	companionStmts, err := copyTableCompanionDDL(ctx, db, fromTbl, toTbl)
	if err != nil {
		return 0, err
	}

	_, err = db.ExecContext(ctx, destTblCreateStmt)
	if err != nil {
		return 0, errw(err)
	}

	var affected int64
	if copyData {
		stmt := fmt.Sprintf("INSERT INTO %s SELECT * FROM %s", toTbl, fromTbl)
		if affected, err = sqlz.ExecAffected(ctx, db, stmt); err != nil {
			return 0, errw(err)
		}
	}

	// Companions are created after the data copy: a copied trigger must
	// not fire on the rows being copied.
	for _, stmt := range companionStmts {
		if _, err = db.ExecContext(ctx, stmt); err != nil {
			return 0, errw(err)
		}
	}

	return affected, nil
}

// copyTableCompanionDDL reads the DDL of fromTbl's companion objects
// (indexes and triggers) from sqlite_master and returns each statement
// rewritten to apply to toTbl. Rows with NULL sql are automatic indexes
// (e.g. backing a UNIQUE constraint or PRIMARY KEY) that the rewritten
// CREATE TABLE already recreates, so the query excludes them.
//
// Index and trigger names are schema-global in SQLite, so each
// companion is renamed by appending the destination table name:
// "<orig-name>_<dest-table>". A trigger's ON <table> target, and any
// table references in its body that name the source table, are
// rewritten to the destination; references to other tables are left
// untouched. See sqlparser.RewriteCreateIndexStmt and
// sqlparser.RewriteCreateTriggerStmt.
func copyTableCompanionDDL(ctx context.Context, db sqlz.DB,
	fromTbl, toTbl tablefq.T,
) ([]string, error) {
	masterTbl := tablefq.T{Schema: fromTbl.Schema, Table: "sqlite_master"}
	q := fmt.Sprintf("SELECT name, type, sql FROM %s WHERE tbl_name = ? "+
		"AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY name",
		masterTbl.Render(stringz.DoubleQuote))
	rows, err := db.QueryContext(ctx, q, fromTbl.Table)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	destTblIdent := stringz.DoubleQuote(toTbl.Table)
	var stmts []string
	for rows.Next() {
		var name, typ, ddl string
		if err = rows.Scan(&name, &typ, &ddl); err != nil {
			return nil, errw(err)
		}

		// The companion lives in the destination table's schema.
		newIdent := tablefq.T{Schema: toTbl.Schema, Table: name + "_" + toTbl.Table}.
			Render(stringz.DoubleQuote)

		var rewritten string
		switch typ {
		case "index":
			rewritten, err = sqlparser.RewriteCreateIndexStmt(ddl, newIdent, destTblIdent)
		case "trigger":
			rewritten, err = sqlparser.RewriteCreateTriggerStmt(ddl, newIdent, destTblIdent)
		default:
			// Unreachable given the query predicate.
			continue
		}
		if err != nil {
			return nil, errz.Wrapf(err, "sqlite3: copy table: rewrite %s {%s}", typ, name)
		}
		stmts = append(stmts, rewritten)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return stmts, nil
}

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, hints map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	recMeta, err := recordMetaFromColumnTypes(ctx, colTypes, hints)
	if err != nil {
		return nil, nil, errw(err)
	}

	mungeFn := func(vals []any) (record.Record, error) {
		rec := newRecordFromScanRow(recMeta, vals)
		return rec, nil
	}

	return recMeta, mungeFn, nil
}

// newRecordFromScanRow iterates over the elements of the row slice
// from rows.Scan, and returns a new (record) slice, replacing any
// wrapper types such as sql.NullString with the unboxed value,
// and other similar sanitization. For example, it will
// make a copy of any sql.RawBytes. The row slice
// can be reused by rows.Scan after this function returns.
//
// Note that this function can modify the kind of the record.Meta elements
// if the kind is currently unknown. That is, if meta[0].Kind() returns
// kind.Unknown, but this function detects that row[0] is an *int64, then
// the kind will be set to kind.Int.
//
//nolint:funlen,gocognit,gocyclo,cyclop
func newRecordFromScanRow(meta record.Meta, row []any) (rec record.Record) {
	rec = make([]any, len(row))

	for i := 0; i < len(row); i++ {
		if row[i] == nil {
			rec[i] = nil
			continue
		}

		// Dereference *any before the switch
		col := row[i]
		if ptr, ok := col.(*any); ok {
			col = *ptr
		}

		switch col := col.(type) {
		default:
			// Shouldn't happen
			// TODO: We really should log here
			rec[i] = col
			continue
		case nil:
			rec[i] = nil
		case *int64:
			record.SetKindIfUnknown(meta, i, kind.Int)
			rec[i] = *col
		case int64:
			record.SetKindIfUnknown(meta, i, kind.Int)
			rec[i] = col
		case []byte:
			// A kind.UUID column is scanned as any, so a value arrives as
			// []byte only for an actual BLOB. Only a 16-byte BLOB is
			// converted; anything else passes through unchanged.
			if meta[i].Kind() == kind.UUID && len(col) == 16 {
				if s, err := uuidz.FromBytes(col); err == nil {
					rec[i] = s
					continue
				}
			}
			rec[i] = col
		case *float64:
			record.SetKindIfUnknown(meta, i, kind.Float)
			rec[i] = *col
		case float64:
			record.SetKindIfUnknown(meta, i, kind.Float)
			rec[i] = col
		case decimal.Decimal:
			record.SetKindIfUnknown(meta, i, kind.Decimal)
			rec[i] = col
		case *decimal.Decimal:
			record.SetKindIfUnknown(meta, i, kind.Decimal)
			rec[i] = *col

		case *bool:
			record.SetKindIfUnknown(meta, i, kind.Bool)
			rec[i] = *col
		case bool:
			record.SetKindIfUnknown(meta, i, kind.Bool)
			rec[i] = col
		case *string:
			record.SetKindIfUnknown(meta, i, kind.Text)
			rec[i] = *col
		case string:
			record.SetKindIfUnknown(meta, i, kind.Text)
			rec[i] = col
		case *[]byte:
			if col == nil || *col == nil {
				rec[i] = nil
				continue
			}

			if meta[i].Kind() != kind.Bytes {
				// We only want to use []byte for kind.Bytes. Otherwise
				// switch to a string.
				s := string(*col)
				rec[i] = s
				record.SetKindIfUnknown(meta, i, kind.Text)
				continue
			}

			if len(*col) == 0 {
				rec[i] = []byte{}
			} else {
				dest := make([]byte, len(*col))
				copy(dest, *col)
				rec[i] = dest
			}
			record.SetKindIfUnknown(meta, i, kind.Bytes)
		case *sql.NullInt64:
			if col.Valid {
				rec[i] = col.Int64
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Int)
		case *decimal.NullDecimal:
			if col.Valid {
				rec[i] = col.Decimal
			} else {
				rec[i] = nil
			}
		case *sql.NullString:
			if col.Valid {
				rec[i] = col.String
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Text)
		case *sql.RawBytes:
			if col == nil || *col == nil {
				// Explicitly set rec[i] so that its type becomes nil
				rec[i] = nil
				continue
			}

			knd := meta[i].Kind()

			// If RawBytes is of length zero, there's no
			// need to copy.
			if len(*col) == 0 {
				if knd == kind.Bytes {
					rec[i] = []byte{}
				} else {
					// Else treat it as an empty string
					var s string
					rec[i] = s
					record.SetKindIfUnknown(meta, i, kind.Text)
				}

				continue
			}

			dest := make([]byte, len(*col))
			copy(dest, *col)

			if knd == kind.Bytes {
				rec[i] = dest
			} else {
				s := string(dest)
				rec[i] = s
				record.SetKindIfUnknown(meta, i, kind.Text)
			}

		case *sql.NullFloat64:
			if col.Valid {
				rec[i] = col.Float64
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Float)
		case *sql.NullBool:
			if col.Valid {
				rec[i] = col.Bool
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Bool)
		case *sqlz.NullBool:
			// This custom NullBool type is only used by sqlserver at this time.
			// Possibly this code should skip this item, and allow
			// the sqlserver munge func handle the conversion?
			if col.Valid {
				rec[i] = col.Bool
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Bool)
		case *sql.NullTime:
			if col.Valid {
				rec[i] = col.Time
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Datetime)
		case *nullTime:
			// No SetKindIfUnknown call (unlike the sibling cases): a *nullTime
			// dest is only allocated for columns already classified as
			// kind.Datetime/kind.Date, so the kind is never unknown here. The
			// value is the parsed time, or the raw string when the stored text
			// didn't match a known datetime layout.
			switch {
			case !col.Valid:
				rec[i] = nil
			case col.IsTime:
				rec[i] = col.Time
			default:
				rec[i] = col.String
			}
		case *time.Time:
			rec[i] = *col
			record.SetKindIfUnknown(meta, i, kind.Datetime)
		case time.Time:
			rec[i] = col
			record.SetKindIfUnknown(meta, i, kind.Datetime)

		// REVISIT: We probably don't need any of the below cases
		// for sqlite?
		case *int:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case int:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *int8:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case int8:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *int16:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case int16:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *int32:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case int32:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *uint:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case uint:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *uint8:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case uint8:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *uint16:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case uint16:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *uint32:
			rec[i] = int64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case uint32:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case *float32:
			rec[i] = float64(*col)
			record.SetKindIfUnknown(meta, i, kind.Int)

		case float32:
			rec[i] = int64(col)
			record.SetKindIfUnknown(meta, i, kind.Int)
		}
	}

	return rec
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	var stmt string

	if ifExists {
		stmt = fmt.Sprintf("DROP TABLE IF EXISTS %s", tbl)
	} else {
		stmt = fmt.Sprintf("DROP TABLE %s", tbl)
	}

	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// CreateSchema implements driver.SQLDriver. This is implemented for SQLite
// by attaching a new database to db, using ATTACH DATABASE. This attached
// database is only available on the connection on which the ATTACH DATABASE
// command was issued. Thus, db must be a *sql.Conn or *sql.Tx, as
// per sqlz.RequireSingleConn. The same constraint applies to DropSchema.
//
// See: https://www.sqlite.org/lang_attach.html
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	if err := sqlz.RequireSingleConn(db); err != nil {
		return errz.Wrapf(err, "create schema {%s}: ATTACH DATABASE requires single connection", schemaName)
	}

	// NOTE: Empty string for DATABASE creates a temporary database.
	// We may want to change this to create a more permanent database, perhaps
	// in the same directory as the existing db?
	stmt := `ATTACH DATABASE "" AS ` + stringz.DoubleQuote(schemaName)
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		return errz.Wrapf(err, "create schema {%s}", schemaName)
	}

	return nil
}

// DropSchema implements driver.SQLDriver. As per CreateSchema, db must
// be a *sql.Conn or *sql.Tx.
//
// See https://www.sqlite.org/lang_detach.html
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	if err := sqlz.RequireSingleConn(db); err != nil {
		return errz.Wrapf(err, "drop schema {%s}: DETACH DATABASE requires single connection", schemaName)
	}

	stmt := `DETACH DATABASE ` + stringz.DoubleQuote(schemaName)
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		return errz.Wrapf(err, "drop schema {%s}", schemaName)
	}

	return nil
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	query := buildCreateTableStmt(tblDef)

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return errw(err)
	}

	_, err = stmt.ExecContext(ctx)
	if err != nil {
		lg.WarnIfCloseError(d.log, lgm.CloseDBStmt, stmt)
		return errw(err)
	}

	return errw(stmt.Close())
}

// CurrentSchema implements driver.SQLDriver.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	const q = `SELECT name FROM pragma_database_list ORDER BY seq limit 1`
	var name string
	if err := db.QueryRowContext(ctx, q).Scan(&name); err != nil {
		return "", errw(err)
	}

	return name, nil
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}

	const q = `SELECT COUNT(name) FROM pragma_database_list WHERE name = ?`

	var count int
	return count > 0, errw(db.QueryRowContext(ctx, q, schma).Scan(&count))
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	log := lg.FromContext(ctx)

	const q = `SELECT name FROM pragma_database_list ORDER BY name`
	var schemas []string
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errz.Err(err)
	}
	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		var schma string
		if err = rows.Scan(&schma); err != nil {
			return nil, errz.Err(err)
		}
		schemas = append(schemas, schma)
	}

	if err = rows.Err(); err != nil {
		return nil, errz.Err(err)
	}

	return schemas, nil
}

// ListTableNames implements driver.SQLDriver. The returned names exclude
// any sqlite_ internal tables.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error) {
	var tblClause string
	switch {
	case tables && views:
		tblClause = " WHERE (type = 'table' OR type = 'view')"
	case tables:
		tblClause = " WHERE type = 'table'"
	case views:
		tblClause = " WHERE type = 'view'"
	default:
		return []string{}, nil
	}

	// SQLite reserves names that start with "sqlite_" for its internal
	// tables. In LIKE, "_" matches any character, so it's escaped: otherwise
	// the filter also drops user tables such as "sqlite1data".
	tblClause += ` AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`

	q := "SELECT name FROM "
	if schma == "" {
		q += "sqlite_master"
	} else {
		q += stringz.DoubleQuote(schma) + ".sqlite_master"
	}
	q += tblClause + " ORDER BY name"

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}

	names, err := sqlz.RowsScanColumn[string](ctx, rows)
	if err != nil {
		return nil, errw(err)
	}

	return names, nil
}

// ListSchemaMetadata implements driver.SQLDriver.
// The returned metadata.Schema instances will have a Catalog
// value of "default", and an empty Owner value.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	names, err := d.ListSchemas(ctx, db)
	if err != nil {
		return nil, err
	}

	schemas := make([]*metadata.Schema, len(names))
	for i, name := range names {
		schemas[i] = &metadata.Schema{
			Name:    name,
			Catalog: "default",
		}
	}
	return schemas, nil
}

// CatalogExists implements driver.SQLDriver. SQLite does not support catalogs,
// so this method always returns an error.
func (d *driveri) CatalogExists(_ context.Context, _ sqlz.DB, _ string) (bool, error) {
	return false, errz.New("sqlite3: catalog mechanism not supported")
}

// CurrentCatalog implements driver.SQLDriver. SQLite does not support catalogs,
// so this method returns an error.
func (d *driveri) CurrentCatalog(_ context.Context, _ sqlz.DB) (string, error) {
	return "", errz.New("sqlite3: catalog mechanism not supported")
}

// ListCatalogs implements driver.SQLDriver. SQLite does not support catalogs,
// so this method returns an error.
func (d *driveri) ListCatalogs(_ context.Context, _ sqlz.DB) ([]string, error) {
	return nil, errz.New("sqlite3: catalog mechanism not supported")
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	const query = `SELECT COUNT(*) FROM sqlite_master WHERE name = ? AND type='table'`

	var count int64
	err := db.QueryRowContext(ctx, query, tbl).Scan(&count)
	if err != nil {
		return false, errw(err)
	}

	return count == 1, nil
}

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := driver.PrepareInsertStmt(ctx, d, db, destTbl, destColsMeta.Names(), numRows)
	if err != nil {
		return nil, err
	}

	// A UUID column is stored as text, so it keeps an empty string.
	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, d.Dialect().TextKinds),
		newStmtExecFunc(stmt), destColsMeta)
	return execer, nil
}

// NewBatchInsert implements driver.SQLDriver.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	return driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
}

var _ driver.InsertConnPreparer = (*driveri)(nil)

// PrepareInsertConn implements driver.InsertConnPreparer. If the query reads
// the file that conn inserts into, it stops SQLite from writing changed pages
// to the file before the commit.
//
// SQLite does that when its page cache is full. Outside WAL mode, it needs an
// exclusive lock, which it can't get while the query is being read. Each
// attempt waits for the whole busy timeout, and then SQLite keeps the pages in
// memory anyway (gh2212).
//
// Writing pages early limits how much memory a large insert uses, so other
// inserts still do it. The check is only for the same file, not for whether the
// query locks it: a query that reads no table gets the setting too, and its
// insert uses more memory than it needs to. A query that reads the file only
// through ATTACH isn't detected. The setting lasts as long as conn's underlying
// connection.
func (d *driveri) PrepareInsertConn(ctx context.Context, conn *sql.Conn, destSrc, querySrc *source.Source) error {
	if !isSameFile(destSrc, querySrc) {
		return nil
	}

	var journalMode string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		return errw(err)
	}
	if journalMode == "wal" {
		return nil
	}

	// SQLite ignores this inside a transaction.
	_, err := conn.ExecContext(ctx, "PRAGMA cache_spill = OFF")
	return errw(err)
}

// isSameFile returns true if a and b are SQLite sources for the same file.
func isSameFile(a, b *source.Source) bool {
	if a.Type != drivertype.SQLite || b.Type != drivertype.SQLite {
		return false
	}
	if a.Location == b.Location {
		return true
	}
	aInfo, err := os.Stat(filePathFromLocation(a.Location))
	if err != nil {
		return false
	}
	bInfo, err := os.Stat(filePathFromLocation(b.Location))
	return err == nil && os.SameFile(aInfo, bInfo)
}

// PrepareUpdateStmt implements driver.SQLDriver.
func (d *driveri) PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string,
	destColNames []string, where string,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	query, err := buildUpdateStmt(destTbl, destColNames, where)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}

	// A UUID column is stored as text, so it keeps an empty string.
	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, d.Dialect().TextKinds),
		newStmtExecFunc(stmt), destColsMeta)
	return execer, nil
}

func newStmtExecFunc(stmt *sql.Stmt) driver.StmtExecFunc {
	return func(ctx context.Context, args ...any) (int64, error) {
		res, err := stmt.ExecContext(ctx, args...)
		if err != nil {
			return 0, errw(err)
		}
		affected, err := res.RowsAffected()
		return affected, errw(err)
	}
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string,
	colNames []string,
) ([]*sql.ColumnType, error) {
	// Given the dynamic behavior of sqlite's rows.ColumnTypes,
	// this query selects a single row, as that'll give us more
	// accurate column type info than no rows. For other db
	// impls, LIMIT can be 0.
	const queryTpl = "SELECT %s FROM %s LIMIT 1"

	enquote := d.Dialect().Enquote
	tblNameQuoted := enquote(tblName)

	colsClause := "*"
	if len(colNames) > 0 {
		colNamesQuoted := langz.Apply(colNames, enquote)
		colsClause = strings.Join(colNamesQuoted, driver.Comma)
	}

	query := fmt.Sprintf(queryTpl, colsClause, tblNameQuoted)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	// We invoke rows.ColumnTypes twice.
	// The first time is to cover the scenario where the table
	// is empty (no rows), so that we at least get some
	// column type info.
	colTypes, err := rows.ColumnTypes()
	if err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	// If the table does have rows, we invoke rows.ColumnTypes again,
	// as on this invocation the column type info will be more
	// accurate (col nullability will be reported etc).
	if rows.Next() {
		colTypes, err = rows.ColumnTypes()
		if err != nil {
			sqlz.CloseRows(d.log, rows)
			return nil, errw(err)
		}
	}

	err = rows.Err()
	if err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	err = rows.Close()
	if err != nil {
		return nil, errw(err)
	}

	return colTypes, nil
}

func (d *driveri) getTableRecordMeta(ctx context.Context, db sqlz.DB, tblName string, colNames []string) (
	record.Meta, error,
) {
	colTypes, err := d.TableColumnTypes(ctx, db, tblName, colNames)
	if err != nil {
		return nil, err
	}

	destCols, _, err := d.RecordMeta(ctx, colTypes, nil)
	if err != nil {
		return nil, err
	}

	return destCols, nil
}

var _ driver.ScratchSrcFunc = NewScratchSource

// scratchConnParams is the "?key=val&..." connection-string suffix appended
// to scratch (disposable) SQLite DB locations: the ingest cache DB for
// document sources (CSV, Excel, JSON, etc.), join work DBs, and ephemeral
// DBs. These DBs are never authoritative: each is rebuilt from its source if
// it is missing, stale, or corrupt, so durability buys nothing.
//
// synchronous=OFF + journal_mode=MEMORY drops the per-write fsync that
// otherwise dominates large ingests: with SQLite's defaults (synchronous=FULL,
// rollback journal) every autocommit INSERT performs a full fsync. On a slow
// filesystem that cost is brutal (gh #866: a 5,462-row JSONL ingest took ~408s
// on Windows vs ~12s on Linux/macOS, one fsync per row). MEMORY is chosen over
// WAL because the latter leaves -wal/-shm sidecar files that the scratch
// cleanup would have to track, whereas an in-memory journal needs no on-disk
// state. The only durability downside, a torn DB after a hard crash or power
// loss, is self-healing: the cache is regenerated from source on next use.
//
// An in-memory rollback journal can in principle grow large enough to OOM,
// but not for the ingest workload: ingest always targets a freshly-created
// (empty) cache DB and the document drivers build no secondary indexes, so
// inserts only append to the table's rowid b-tree. SQLite does not journal
// pages allocated beyond the database's size at transaction start (rollback
// just truncates), so the in-memory journal holds only the constant handful
// of pre-existing pages that get modified, regardless of row count. CAVEAT:
// if a future change maintains a secondary index (or otherwise rewrites many
// pre-existing pages) inside a single ingest transaction, the in-memory
// journal would grow with the data and this choice should be revisited (e.g.
// switch to synchronous=NORMAL + journal_mode=WAL, whose journal is on disk).
//
// See gh #868.
const scratchConnParams = "?_synchronous=OFF&_journal_mode=MEMORY"

// NewScratchSource returns a new scratch src. The supplied fpath
// must be the absolute path to the location to create the SQLite DB file,
// typically in the user cache dir.
// The returned clnup func will delete the dB file.
func NewScratchSource(ctx context.Context, fpath string) (src *source.Source, clnup func() error, err error) {
	log := lg.FromContext(ctx)
	src = &source.Source{
		Type:     drivertype.SQLite,
		Handle:   source.ScratchHandle,
		Location: Prefix + fpath + scratchConnParams,
		// The path is an internally constructed literal, not a
		// placeholder template: mark it so resolution is a no-op.
		SecretsResolved: true,
	}

	clnup = func() error {
		// SQLite's rollback journal for "<fpath>" is the sibling file
		// "<fpath>-journal", not a "<fpath>/.db-journal" child path. Under
		// scratchConnParams' journal_mode=MEMORY no on-disk journal is
		// normally created, but remove a stale one defensively (e.g. left by
		// an earlier abnormal exit before this DB's mode was applied).
		if journal := fpath + "-journal"; ioz.FileAccessible(journal) {
			lg.WarnIfError(log, "Delete sqlite3 db journal file", os.Remove(journal))
		}

		log.Debug("Delete sqlite3 scratchdb file", lga.Src, src, lga.Path, fpath)
		if err := os.Remove(fpath); err != nil {
			log.Warn("Delete sqlite3 scratchdb file", lga.Err, err)
			return errz.Err(err)
		}

		return nil
	}

	return src, clnup, nil
}

// PathFromLocation returns the absolute file path from the source location,
// which must have the "sqlite3://" prefix. Any "?key=val&..." connection-string
// suffix is stripped; callers that need the full DSN should use
// dsnFromLocation instead.
func PathFromLocation(src *source.Source) (string, error) {
	if src.Type != drivertype.SQLite {
		return "", errz.Errorf("driver {%s} does not support {%s}", drivertype.SQLite, src.Type)
	}

	if !strings.HasPrefix(src.Location, Prefix) {
		return "", errz.Errorf("sqlite3 source location must begin with {%s} but was: %s", Prefix, src.RedactedLocation())
	}

	loc := filePathFromLocation(src.Location)
	if len(loc) < 2 {
		return "", errz.Errorf("sqlite3 source location is too short: %s", src.RedactedLocation())
	}

	return filepath.Clean(loc), nil
}

// connDSN returns dsn as a "file:" URI, because go-sqlite3 passes query
// parameters such as mode, cache and immutable to SQLite only in that form
// (gh2209). It returns an error if the database file doesn't exist and
// either accessMode is read-only or the params don't allow SQLite to create
// it: mode is "ro" or "rw", or immutable is true.
//
// If accessMode is driver.ModeReadOnly and dsn doesn't set mode, connDSN sets
// mode=rw, so that every connection in the pool can open an existing database
// for writing but can't create a missing file (gh1623). For
// driver.ModeReadOnlyExplicit, it sets mode=ro, overriding any mode in dsn
// except "memory" (gh2037).
func connDSN(handle, dsn string, accessMode driver.AccessMode) (string, error) {
	uri := dsn
	if !strings.HasPrefix(dsn, "file:") {
		path, query, _ := strings.Cut(dsn, "?")
		p := filepath.ToSlash(path)
		if filepath.IsAbs(path) && !strings.HasPrefix(p, "/") {
			p = "/" + p // file:///C:/... on Windows.
		}
		u := url.URL{Scheme: "file", Path: p, RawQuery: query, OmitHost: !strings.HasPrefix(p, "/")}
		uri = u.String()
	}

	// SQLite accepts only an empty authority or localhost. Parse errors
	// may include the entire location, including secrets.
	u, err := url.Parse(uri)
	if err != nil || u.User != nil || (u.Host != "" && u.Host != "localhost") {
		return "", errz.Errorf("%s: invalid SQLite file URI", handle)
	}
	mode, err := normalizeQuery(handle, u, accessMode)
	if err != nil {
		return "", err
	}
	path := u.Path
	if u.Opaque != "" {
		// net/url leaves relative paths such as file:db.sqlite escaped.
		path, err = url.PathUnescape(u.Opaque)
		if err != nil {
			return "", errz.Errorf("%s: invalid SQLite file URI", handle)
		}
	}
	// go-sqlite3 treats a leading '?' as part of the filename. With
	// file:// but no path, SQLite can echo the query as an invalid authority.
	if path == "" && (strings.HasPrefix(dsn, "?") || strings.HasPrefix(dsn, "file://")) {
		return "", errz.Errorf("%s: missing SQLite database path", handle)
	}
	if path == "" || path == ":memory:" {
		if strings.HasPrefix(dsn, "file:") {
			return u.String(), nil
		}
		return dsn, nil
	}
	if mode == "memory" {
		return u.String(), nil
	}
	// Drop the URI's leading slash before a Windows drive letter.
	if p, ok := strings.CutPrefix(path, "/"); ok && filepath.VolumeName(p) != "" {
		path = p
	}
	if accessMode.IsReadOnly() || mode == "ro" || mode == "rw" || isImmutable(u.Query()) {
		if err = checkFileExists(handle, path); err != nil {
			return "", err
		}
	}

	var addMode string
	switch {
	case accessMode == driver.ModeReadOnlyExplicit && mode != "ro":
		addMode = "mode=ro" // SQLite uses the last mode.
	case accessMode == driver.ModeReadOnly && mode == "":
		addMode = "mode=rw"
	default:
	}

	addParam(u, addMode)
	if accessMode == driver.ModeReadWrite && u.Query().Get("_txlock") == "" {
		// A transaction that sq begins on a read-write source is there to
		// write. With SQLite's default, "BEGIN DEFERRED", a transaction that
		// reads before it writes, such as an insert that first reads the
		// table's columns, fails at once with "database is locked" if another
		// connection is writing. SQLite waits for up to the busy timeout only
		// if the transaction takes the write lock first (gh2259).
		addParam(u, "_txlock=immediate")
	}
	return u.String(), nil
}

// addParam appends param, such as "mode=ro", to u's query. It does nothing if
// param is empty.
func addParam(u *url.URL, param string) {
	switch {
	case param == "":
	case u.RawQuery == "":
		u.RawQuery = param
	default:
		u.RawQuery += "&" + param
	}
}

// normalizeQuery checks every occurrence of mode and cache before
// SQLite can echo a bad value. It returns the mode that SQLite uses, if any.
//
// It also replaces cache=shared with cache=private for a mode=ro or immutable
// source, or if accessMode is driver.ModeReadOnlyExplicit. Connections that
// share a cache share its access mode too, so if another source for the same
// file were writable, whichever was opened first would decide whether both
// could write.
func normalizeQuery(handle string, u *url.URL, accessMode driver.AccessMode) (string, error) {
	params, err := url.ParseQuery(u.RawQuery)
	// SQLite truncates names and values at NUL. Check the fragment too.
	// go-sqlite3 parses it as part of the query and passes vfs as a C string.
	if err != nil || strings.Contains(u.RawQuery, "%00") || strings.ContainsRune(u.Fragment, 0) {
		return "", errz.Errorf("%s: invalid SQLite query parameters", handle)
	}
	for _, mode := range params["mode"] {
		switch mode {
		case "ro", "rw", "rwc", "memory":
		default:
			return "", errz.Errorf("%s: invalid SQLite mode", handle)
		}
	}
	// VFS names are registered at runtime. SQLite checks the name and
	// scrubQueryError masks it on failure. SQLite reads psow, nolock and
	// immutable as booleans, silently using defaults for unknown values.
	if slices.Contains(params["vfs"], "") {
		return "", errz.Errorf("%s: invalid SQLite vfs", handle)
	}
	var mode string
	if modes := params["mode"]; len(modes) > 0 {
		mode = modes[len(modes)-1] // SQLite uses the last one.
	}

	// Older versions of sq suggested true, false and FAST for cache.
	// Rewrite just those fields so all other query bytes keep their order
	// and escaping. ParseQuery above already checked the escapes.
	explicitRO := accessMode == driver.ModeReadOnlyExplicit
	shared := "=shared"
	if explicitRO || slices.Contains(params["mode"], "ro") || isImmutable(params) {
		shared = "=private"
	}
	fields := strings.Split(u.RawQuery, "&")
	kept := fields[:0]
	for _, field := range fields {
		key, raw, _ := strings.Cut(field, "=")
		name, _ := url.QueryUnescape(key)
		if explicitRO {
			switch name {
			case "_journal_mode", "_journal", "_auto_vacuum", "_vacuum":
				// Changing either setting is a write, and would fail.
				continue
			}
		}
		if name == "cache" {
			value, _ := url.QueryUnescape(raw)
			switch value {
			case "private":
			case "shared", "true":
				field = key + shared
			case "false":
				field = key + "=private"
			case "FAST":
				// FAST has no cache equivalent. Plain paths used to ignore it.
				continue
			default:
				return "", errz.Errorf("%s: invalid SQLite cache", handle)
			}
		}
		kept = append(kept, field)
	}
	u.RawQuery = strings.Join(kept, "&")
	return mode, nil
}

// isImmutable returns true if SQLite would treat the immutable param as true:
// a nonzero number, or "on", "yes" or "true" in any case.
func isImmutable(params url.Values) bool {
	switch val := strings.ToLower(params.Get("immutable")); val {
	case "on", "yes", "true":
		return true
	default:
		n, err := strconv.Atoi(val)
		return err == nil && n != 0
	}
}

// scrubbedError prints only the redacted message, including with %+v.
// Unwrap keeps the original available to errors.Is and errors.As.
type scrubbedError struct {
	err error
	msg string
}

func (e *scrubbedError) Error() string { return e.msg }

func (e *scrubbedError) Unwrap() error { return e.err }

// scrubQueryError removes query values from a SQLite or go-sqlite3 error.
// A resolved secret may occur in any parameter, including a repeated one.
func scrubQueryError(dsn string, err error) error {
	_, query, _ := strings.Cut(dsn, "?")
	var values []string
	for field := range strings.SplitSeq(query, "&") {
		_, raw, _ := strings.Cut(field, "=")
		if raw == "" {
			continue
		}
		// go-sqlite3 uses form decoding and may quote values in parse
		// errors. SQLite leaves '+' intact and stops at the fragment.
		value, _ := url.QueryUnescape(raw)
		quoted := strconv.Quote(value)
		param, _, _ := strings.Cut(raw, "#")
		native, _ := url.PathUnescape(param)
		values = append(values, raw, value, quoted[1:len(quoted)-1], param, native)
	}

	// Require word boundaries so "on" can't match inside "context".
	// Track overlapping candidates separately from the last complete
	// match. In "no such vfs: badsecret", " bad" overlaps "badsecret",
	// but only the latter has a right boundary.
	msg := err.Error()
	var safe strings.Builder
	var start, overlapEnd, redactedEnd int
	for i := range len(msg) {
		if i > 0 && syntax.IsWordChar(rune(msg[i-1])) {
			continue
		}
		if i >= overlapEnd {
			start = i
		}
		for _, v := range values {
			if v == "" || !strings.HasPrefix(msg[i:], v) {
				continue
			}
			next := i + len(v)
			overlapEnd = max(overlapEnd, next)
			if next < len(msg) && syntax.IsWordChar(rune(msg[next])) {
				continue
			}
			if start >= redactedEnd {
				safe.WriteString(msg[redactedEnd:start])
				safe.WriteString(stringz.Redacted)
			}
			redactedEnd = max(redactedEnd, next)
		}
	}
	if redactedEnd == 0 {
		return err
	}
	safe.WriteString(msg[redactedEnd:])
	return &scrubbedError{err: err, msg: safe.String()}
}

// checkFileExists returns an error if the database file doesn't exist.
//
// The error names the source's handle, not the file's path: the location
// may have been resolved from a secret placeholder, and the path must not
// show up in output that the user didn't ask to expand.
func checkFileExists(handle, p string) error {
	_, err := os.Stat(p)
	if err == nil {
		return nil
	}

	if errors.Is(err, fs.ErrNotExist) {
		return errz.Errorf("%s: database file does not exist", handle)
	}

	// A *fs.PathError's message includes the path, so use only its cause.
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return errz.Wrapf(err, "%s: stat database file", handle)
}

// dsnFromLocation converts an sq location string
// ("sqlite3:///path/to/foo.db?mode=ro") into the DSN form expected by
// mattn/go-sqlite3. Requires the "sqlite3://" prefix; preserves the rest
// verbatim (including any "?key=val&..." query suffix). mattn/go-sqlite3
// parses the query suffix itself; see
// https://github.com/mattn/go-sqlite3#connection-string.
func dsnFromLocation(loc string) (string, error) {
	if !strings.HasPrefix(loc, Prefix) {
		// Don't echo loc: it may carry secret connection params
		// (e.g. _auth_pass) in a "?key=val" suffix.
		return "", errz.Errorf("invalid sqlite3 location: missing %q prefix", Prefix)
	}
	return loc[len(Prefix):], nil
}

// Compile-time check: driveri implements driver.ReadOnlyReopener.
var _ driver.ReadOnlyReopener = (*driveri)(nil)

// CanReopenReadOnly implements driver.ReadOnlyReopener. It returns false for
// an in-memory database, and for an empty path, which is a temporary database
// that SQLite deletes when it's closed.
func (d *driveri) CanReopenReadOnly(loc string) bool {
	dsn, err := dsnFromLocation(loc)
	if err != nil {
		return false
	}
	isURI := strings.HasPrefix(dsn, "file:")
	if isURI {
		dsn, _, _ = strings.Cut(dsn, "#")
	}
	path, query, _ := strings.Cut(dsn, "?")
	// The driver opens a plain path as a URI too. It escapes a "#" in the path,
	// but not in the query, where it starts a fragment.
	query, _, _ = strings.Cut(query, "#")
	params, err := url.ParseQuery(query)
	if err != nil {
		return false
	}
	if isURI {
		uriPath := strings.TrimPrefix(path, "file:")
		if path, err = url.PathUnescape(strings.TrimPrefix(uriPath, "//")); err != nil {
			return false
		}
	}
	if path == "" || path == ":memory:" || slices.Contains(params["vfs"], "memdb") {
		return false
	}
	modes := params["mode"]
	return len(modes) == 0 || modes[len(modes)-1] != "memory" // SQLite uses the last one.
}

// filePathFromLocation returns the on-disk file path for a sqlite3
// location, or "" for a malformed location or one whose path component
// is empty. Any "?key=val&..." DSN query suffix is stripped. The
// returned path is neither normalized nor absolutized; callers that
// need normalization should run it through filepath.Clean, and callers
// that need an absolute path should use filepath.Abs.
func filePathFromLocation(loc string) string {
	if !strings.HasPrefix(loc, Prefix) {
		return ""
	}
	p := loc[len(Prefix):]
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	return p
}

// MungeLocation takes a location argument (as received from the user)
// and builds a sqlite3 location URL. Each of these forms are allowed:
//
//	sqlite3:///path/to/sakila.db	--> sqlite3:///path/to/sakila.db
//	sqlite3:sakila.db 						--> sqlite3:///current/working/dir/sakila.db
//	sqlite3:/sakila.db 						--> sqlite3:///sakila.db
//	sqlite3:./sakila.db 					--> sqlite3:///current/working/dir/sakila.db
//	sqlite3:sakila.db 						--> sqlite3:///current/working/dir/sakila.db
//	sakila.db											--> sqlite3:///current/working/dir/sakila.db
//	/path/to/sakila.db						--> sqlite3:///path/to/sakila.db
//
// An optional "?key=val[&...]" connection-string suffix is preserved
// verbatim. The first '?' is always treated as the path/query separator,
// so paths whose POSIX filename legally contains '?' are not supported.
//
// The final form is particularly nice for shell completion etc.
//
// Note that this function is OS-dependent, due to the use of pkg filepath.
// Thus, on Windows, this is seen:
//
//	C:/Users/sq/sakila.db 				--> sqlite3://C:/Users/sq/sakila.db
//
// But that input location gets mangled on non-Windows OSes. This probably
// isn't a problem in practice, but longer-term it may make sense to rewrite
// MungeLocation to be OS-independent.
//
// MungeLocation is idempotent, and is a thin wrapper around
// location.MungeTemplateForDriver: the user-typed location is a
// placeholder template, so cwd bytes spliced in by absolutization are
// escaped (gh #797). Locations resolved from secret placeholders at
// connect time are literal bytes and take the no-escape path via
// location.MungeForDriver (driver.ResolveSourceSecrets).
func MungeLocation(loc string) (string, error) {
	return location.MungeTemplateForDriver(drivertype.SQLite, loc)
}
