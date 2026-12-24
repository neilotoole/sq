// Package rqlite implements the sq driver for rqlite, the distributed
// SQLite-based database (see https://rqlite.io). The backing SQL driver
// is github.com/rqlite/gorqlite's stdlib (database/sql) adapter.
//
// Unlike sq's sqlite3 driver, rqlite is networked: there is no file
// mode. The source location is an HTTP URL using a single scheme,
//
//	rqlite://user:pass@host:4001              (HTTP)
//	rqlite://user:pass@host:4001?tls=true     (HTTPS)
//
// which is translated to gorqlite's expected http(s):// URL at Open
// time. The optional ?insecure=true companion param (valid only with
// ?tls=true) opts out of TLS certificate verification.
//
// rqlite's HTTP API does not support interactive transactions, only
// atomic batches via /db/execute. gorqlite's database/sql driver
// surfaces Begin/Commit/Rollback as no-ops, so any sq code path that
// needs cross-statement atomicity (CopyTable's CREATE+INSERT-SELECT,
// AlterTableColumnKinds' table-rebuild dance) goes through the
// writeAtomic helper, which tunnels via sql.Conn.Raw() to gorqlite's
// native WriteParameterizedContext. Truncate emits its DELETE (and
// optional sqlite_sequence reset) as plain database/sql calls and is
// deliberately non-atomic across the two statements; see its godoc.
// NewBatchInsert delegates to driver.DefaultNewBatchInsert: each
// batch is one multi-row INSERT, one HTTP call, atomic at rqlite
// per batch.
package rqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rqlite/gorqlite"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

const (
	// dbDrvr is the name registered by gorqlite/stdlib via
	// sql.Register("rqlite", ...). It is intentionally identical to
	// drivertype.Rqlite's string value.
	dbDrvr = "rqlite"

	// Prefix is the scheme+separator for rqlite sources.
	Prefix = "rqlite://"

	defaultPort = 4001
)

var _ driver.Provider = (*Provider)(nil)

// Provider is the rqlite implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.Rqlite {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log}, nil
}

var _ driver.SQLDriver = (*driveri)(nil)

// driveri is the rqlite implementation of driver.SQLDriver.
type driveri struct {
	log *slog.Logger
}

// ConnParams implements driver.SQLDriver. The values come from rqlite's
// connection URL grammar (see gorqlite/conn.go) and the small set of
// rqlite features sq actively cares about.
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{
		"level":                   {"none", "weak", "linearizable", "strong"},
		"disableClusterDiscovery": {"true", "false"},
		"timeout":                 nil,
		"tls":                     {"true", "false"},
		"insecure":                {"true", "false"},
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.Rqlite,
		Schemes: []string{"rqlite"},
		Segments: []driver.Segment{
			{Kind: driver.SegCredentials, Optional: true},
			{Kind: driver.SegAuthority},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// DBProperties implements driver.SQLDriver. rqlite v10 surfaces a
// SQLite version and a small cluster-level status payload over its
// HTTP API rather than via pragmas, so this implementation returns
// just the SQLite version. Richer cluster status (leader address,
// node count) lands in a follow-up.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	const q = `SELECT sqlite_version()`
	var v string
	if err := db.QueryRowContext(ctx, q).Scan(&v); err != nil {
		return nil, errw(err)
	}
	return map[string]any{"sqlite_version": v}, nil
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.Rqlite,
		Description: "rqlite",
		Doc:         "https://rqlite.io",
		IsSQL:       true,
		DefaultPort: defaultPort,
	}
}

// Open implements driver.Driver.
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, src)

	db, err := d.doOpen(ctx, src)
	if err != nil {
		return nil, err
	}

	ver, err := driver.OpeningPing(ctx, src, db, d.DBSemver)
	if err != nil {
		return nil, enrichConnError(err, src)
	}

	g := &grip{
		log: d.log, db: db, src: src, drvr: d,
		drvrw: &enrichingSQLDriver{driveri: d, src: src},
	}
	g.semver.Prime(ver)
	return g, nil
}

func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	loc, portAdded, err := locationWithDefaultPort(src.Location)
	if err != nil {
		return nil, err
	}
	if portAdded {
		lg.FromContext(ctx).Debug(
			"rqlite: applied default port",
			lga.Src, src.Handle,
			lga.Default, defaultPort,
		)
	}

	dsn, opts, err := dsnFromLocation(loc)
	if err != nil {
		return nil, err
	}

	db := sql.OpenDB(&connector{
		dsn:         dsn,
		transport:   newTransport(opts.insecure),
		openTimeout: driver.OptConnOpenTimeout.Get(src.Options),
		reqTimeout:  requestTimeout(dsn),
	})
	driver.ConfigureDB(ctx, db, src.Options)
	return db, nil
}

// defaultRequestTimeout is the timeout for each HTTP request if the location
// has no timeout param. It's the same as gorqlite's default.
const defaultRequestTimeout = 10 * time.Second

// requestTimeout returns the timeout for each HTTP request to the node,
// including one that runs a query: the DSN's timeout param, in seconds, or
// else defaultRequestTimeout. Option conn.open-timeout doesn't affect it,
// because that option limits only the time taken to connect.
func requestTimeout(dsn string) time.Duration {
	if timeout, ok := timeoutParam(dsn); ok {
		return timeout
	}
	return defaultRequestTimeout
}

// probeTimeout returns the timeout for each request that detectConnParams
// makes: loc's timeout param, or else conn.open-timeout.
func probeTimeout(loc string, o options.Options) time.Duration {
	if timeout, ok := timeoutParam(loc); ok {
		return timeout
	}
	return driver.OptConnOpenTimeout.Get(o)
}

// timeoutParam returns the value of rawURL's timeout param, a whole number of
// seconds. It returns false if the param is missing or isn't a positive
// integer.
func timeoutParam(rawURL string) (time.Duration, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, false
	}
	secs, err := strconv.Atoi(u.Query().Get("timeout"))
	if err != nil || secs <= 0 {
		return 0, false
	}
	return time.Duration(secs) * time.Second, true
}

// Truncate implements driver.Driver.
//
// rqlite has no interactive transactions. We emit DELETE FROM tbl
// through the standard database/sql path; one HTTP call, atomic
// at the rqlite layer for that single statement. When reset is true
// and the sqlite_sequence table exists, we follow with a separate
// UPDATE to clear the AUTOINCREMENT counter. The DELETE and the
// counter UPDATE are NOT atomic relative to each other; this is
// intentional. The simpler non-batch path reports the deleted-row
// count accurately, and atomic DELETE+UPDATE for Truncate is reserved
// for the cases where it materially matters (CopyTable,
// AlterTableColumnKinds).
//
// Cross-driver note: on reset-stage failure (the sqlite_sequence probe
// or UPDATE), this function returns (affectedFromDELETE, err). The
// DELETE genuinely committed. This diverges from drivers that wrap
// Truncate in a real Tx (sqlite3, postgres), where reset failure
// rolls the DELETE back and they return (0, err). Callers checking
// the affected count across drivers should be aware.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, reset bool) (int64, error) {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, errw(err)
	}
	defer lg.WarnIfFuncError(d.log, lgm.CloseDB, db.Close)

	// Truncate has src in hand (unlike most SQLDriver methods, which
	// take a bare db), so its errors get the connection-error
	// enrichments too, consistent with the query and metadata paths.
	affected, err := sqlz.ExecAffected(ctx, db, "DELETE FROM "+stringz.DoubleQuote(tbl))
	if err != nil {
		return affected, enrichConnError(errw(err), src)
	}

	if reset {
		const seqProbe = `SELECT COUNT(name) FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'`
		var seqCount int64
		if err = db.QueryRowContext(ctx, seqProbe).Scan(&seqCount); err != nil {
			return affected, enrichConnError(errw(err), src)
		}
		if seqCount > 0 {
			if _, err = db.ExecContext(ctx,
				"UPDATE sqlite_sequence SET seq = 0 WHERE name = ?", tbl); err != nil {
				return affected, enrichConnError(errw(err), src)
			}
		}
	}

	return affected, nil
}

// ValidateSource implements driver.Driver. Guards both the driver
// type and the rqlite-specific URL contradiction (?insecure=true
// requires ?tls=true). The latter is also checked in
// dsnFromLocation at every Open, but doing it here catches the
// error at sq add time even when --skip-verify suppresses Ping.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type != drivertype.Rqlite {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", drivertype.Rqlite, src.Type)
	}

	// If the location contains a ${scheme:path} secret placeholder
	// (e.g. "${keyring:abc}" or "${env:DSN}"), it is opaque at
	// validation time: the URL grammar check runs at Open time on the
	// resolved location instead.
	//
	// Use secret.ExtractRefs rather than a "${"-substring scan: a
	// literal "${" or escaped "$${...}" in src.Location is not
	// actually a placeholder and shouldn't suppress the grammar
	// check. A malformed-placeholder error here surfaces as
	// ValidateSource's error rather than producing a confusing
	// parse failure later.
	refs, err := secret.ExtractRefs(src.Location)
	if err != nil {
		return nil, errw(err)
	}
	if len(refs) > 0 {
		return src, nil
	}

	// Reuse the dsnFromLocation parser, which performs the full
	// grammar + contradiction validation. We discard the dsn and
	// opts because we only want the error side-effect.
	if _, _, err := dsnFromLocation(src.Location); err != nil {
		return nil, err
	}
	return src, nil
}

// Ping implements driver.Driver. gorqlite's database/sql conn doesn't
// implement driver.Pinger, and gorqlite tolerates some failures (e.g.
// a 401 response) at connect time, so db.PingContext alone only
// verifies that a client can be constructed. Ping instead executes a
// real round-trip query, so that it verifies the source is actually
// usable: this surfaces auth, cluster discovery, and transport
// problems at add time rather than at first query.
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	var n int
	if err = db.QueryRowContext(ctx, "SELECT 1").Scan(&n); err != nil {
		return errz.Wrapf(enrichConnError(errw(err), src),
			"ping %s: %s", src.Handle, src.RedactedLocation())
	}

	return nil
}

// Dialect implements driver.SQLDriver. rqlite speaks SQLite SQL, so the
// dialect mirrors the sqlite3 driver's.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		ClassifyFunc:   dialect.SQLiteFuncClass,
		Type:           drivertype.Rqlite,
		Placeholders:   placeholders,
		Enquote:        stringz.DoubleQuote,
		MaxBatchValues: 500,
		TextKinds:      []kind.Kind{kind.UUID},
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    dialect.DefaultExecModeFor,
		Joins:          jointype.All(),
		Catalog:        false,
		// gorqlite's Begin, Commit and Rollback are no-ops.
		TxSupport: dialect.TxNoOp,
	}
}

func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)
	for i := range numRows {
		rows[i] = "(" + stringz.RepeatJoin("?", numCols, driver.Comma) + ")"
	}
	return strings.Join(rows, driver.Comma)
}

// Renderer implements driver.SQLDriver. The SLQ function overrides
// mirror the sqlite3 driver's since rqlite executes SQLite SQL.
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()

	// rqlite/SQLite has no real concept of schemas or catalogs; surface
	// the same conventional values the sqlite3 driver uses so the
	// rendered SQL doesn't fail on `schema()` / `catalog()`.
	const schemaFrag = `(SELECT name FROM pragma_database_list ORDER BY seq limit 1)`
	r.FunctionOverrides[ast.FuncNameSchema] = render.FuncOverrideString(schemaFrag)
	const catalogFrag = `(SELECT 'default')`
	r.FunctionOverrides[ast.FuncNameCatalog] = render.FuncOverrideString(catalogFrag)

	r.FunctionOverrides[ast.FuncNameContains] = renderFuncContainsInstr
	r.FunctionOverrides[ast.FuncNameStartsWith] = renderFuncStartsWithSubstr
	r.FunctionOverrides[ast.FuncNameEndsWith] = renderFuncEndsWithSubstr
	r.FunctionOverrides[ast.FuncNameIContains] = renderFuncIContainsLike
	r.FunctionOverrides[ast.FuncNameIStartsWith] = renderFuncIStartsWithLike
	r.FunctionOverrides[ast.FuncNameIEndsWith] = renderFuncIEndsWithLike
	// SQLite's default LIKE is ASCII case-insensitive, so like and ilike
	// register the same renderer.
	r.FunctionOverrides[ast.FuncNameLike] = renderFuncLike
	r.FunctionOverrides[ast.FuncNameILike] = renderFuncLike

	// sum() is harmonized to decimal across drivers (issue #839). As with the
	// sqlite3 driver, SQLite reports no usable type for a sum() expression, so
	// the result kind is pinned here and applied when building record metadata.
	// The SQLite float-computation caveat for non-integer columns applies.
	r.FunctionResultKinds[ast.FuncNameSum] = kind.Decimal

	return r
}

// locationWithDefaultPort returns the location string with the default
// port (4001) added if no port is specified. The second return value
// is true if the port was added. gorqlite's stdlib driver does not
// fall back to a default port on its own; without this injection,
// `sq add 'rqlite://host'` would attempt port 80 (Go's HTTP default)
// rather than rqlite's conventional 4001.
//
// rqlite uses the same port (4001) for HTTP and HTTPS by default.
func locationWithDefaultPort(loc string) (string, bool, error) {
	u, err := url.Parse(loc)
	if err != nil {
		// The *url.Error from url.Parse embeds the raw loc (including any
		// inline credentials) in its message; stripURLError drops that
		// wrapper so only the underlying cause is reported.
		return "", false, errz.Wrap(stripURLError(err), "rqlite: parse location")
	}

	if u.Hostname() == "" {
		// Reject an empty/host-less location outright: injecting a
		// default port into ":4001" would mask the real problem and
		// produce a confusing downstream error.
		return "", false, errz.New("rqlite: location is missing host")
	}

	if u.Port() != "" {
		return loc, false, nil
	}

	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(defaultPort))
	return u.String(), true, nil
}

// dsnOpts captures the sq-synthetic query params that dsnFromLocation
// strips before handing the URL to gorqlite. These params do not appear
// in gorqlite's connection-string grammar; they are sq's TLS knobs.
type dsnOpts struct {
	// tls is true when the user opted into HTTPS via ?tls=true.
	tls bool

	// insecure is true when the user opted out of TLS certificate
	// verification via ?insecure=true. Requires tls=true; the
	// contradiction check lives in dsnFromLocation.
	insecure bool
}

// dsnFromLocation translates an rqlite:// source location into the
// http(s):// URL that gorqlite.Open expects, and reports the
// sq-synthetic query-param opts (?tls, ?insecure) parsed out of the
// location. Synthetic params are stripped from the returned DSN so
// gorqlite never sees them.
//
// Returns an error if the location's scheme is unrecognized, ?tls or
// ?insecure has a value other than "true"/"false", or ?insecure is
// set without ?tls=true.
func dsnFromLocation(loc string) (string, dsnOpts, error) {
	var opts dsnOpts
	if !strings.HasPrefix(loc, Prefix) {
		// Don't include loc: it may carry credentials.
		return "", opts, errz.Errorf("rqlite: location must start with %q", Prefix)
	}
	scheme := "http"

	u, err := url.Parse(loc)
	if err != nil {
		// url.Error embeds the raw input URL in its message, which would
		// echo inline credentials. stripURLError drops that wrapper so the
		// underlying cause (e.g. "missing ']' in host") is preserved
		// without the URL.
		return "", opts, errz.Wrap(stripURLError(err), "rqlite: invalid location")
	}

	q := u.Query()
	// Use q.Has, not a q.Get-non-empty check: a bare "?tls" or empty
	// "?tls=" must be rejected, not silently forwarded to gorqlite.
	if q.Has("tls") {
		switch v := q.Get("tls"); v {
		case "true":
			scheme = "https"
			opts.tls = true
		case "false":
			scheme = "http"
			opts.tls = false
		default:
			return "", opts, errz.Errorf(
				`rqlite: tls must be "true" or "false", got %q`, v,
			)
		}
		q.Del("tls")
	}

	if q.Has("insecure") {
		switch v := q.Get("insecure"); v {
		case "true":
			opts.insecure = true
		case "false":
			opts.insecure = false
		default:
			return "", opts, errz.Errorf(
				`rqlite: insecure must be "true" or "false", got %q`, v,
			)
		}
		q.Del("insecure")
	}

	if opts.insecure && !opts.tls {
		return "", opts, errz.New(
			"rqlite: insecure has no effect without tls=true; " +
				"either add tls=true or remove insecure",
		)
	}

	u.Scheme = scheme
	u.RawQuery = q.Encode()
	return u.String(), opts, nil
}

// CopyTable implements driver.SQLDriver.
//
// rqlite has no interactive transactions, so the implementation uses
// the faithful-DDL-rewrite shape via writeAtomic: read the source
// table's CREATE statement from sqlite_master, extract the table
// identifier with the shared sqlparser package, substitute the
// destination name, and re-execute. When copyData is true the
// rewritten CREATE and the INSERT-FROM-SELECT are sent as one atomic
// batch.
//
// The rewrite preserves the original CREATE TABLE text modulo the
// table identifier substitution and any self-referential FK rewrites.
// Constraints carried across: UNIQUE, FOREIGN KEY, AUTOINCREMENT,
// CHECK, composite PRIMARY KEY, exact DEFAULT expressions, WITHOUT
// ROWID, and column comments. Self-referential foreign keys
// (REFERENCES <src>(...) inside the same CREATE TABLE) are rewritten
// to point at the destination so the destination's FKs resolve
// against itself rather than the source (gh759). Cross-table FKs are
// left untouched.
//
// The source table's companion objects (indexes and triggers, which
// live as separate sqlite_master rows) are also copied (gh758), with
// each companion renamed to "<orig-name>_<dest-table>" because index
// and trigger names are schema-global in SQLite. The companion DDL
// rides the same writeAtomic batch as the CREATE and INSERT, after the
// data copy so that copied triggers don't fire on the rows being
// copied. Matches the sqlite3 driver's behavior; see
// copyTableCompanionDDL for the rewrite details.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB,
	fromTbl, toTbl tablefq.T, copyData bool,
) (int64, error) {
	masterTbl := tablefq.T{Schema: fromTbl.Schema, Table: "sqlite_master"}
	q := fmt.Sprintf("SELECT sql FROM %s WHERE type='table' AND name=?",
		masterTbl.Render(stringz.DoubleQuote))
	var ogDDL string
	if err := db.QueryRowContext(ctx, q, fromTbl.Table).Scan(&ogDDL); err != nil {
		return 0, errz.Wrapf(errw(err),
			"rqlite: copy table: failed to read DDL for {%s}", fromTbl.Table)
	}

	// Extract the table identifier with byte offsets so we can splice the
	// new identifier in place without unanchored strings.Replace, which
	// can misfire when the identifier recurs in CHECK exprs, default
	// literals, or column names. Mirrors the sqlite3 driver's approach.
	ogIdent, err := sqlparser.ExtractTableIdentFromCreateTableStmt(ogDDL)
	if err != nil {
		return 0, errz.Wrap(err, "rqlite: copy table")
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
	fkRefs, err := sqlparser.ExtractForeignTableRefsFromCreateTableStmt(ogDDL)
	if err != nil {
		return 0, errz.Wrap(err, "rqlite: copy table")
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

	destDDL, err := sqlparser.ApplyEdits(ogDDL, edits)
	if err != nil {
		return 0, errz.Wrap(err, "rqlite: copy table: failed to apply DDL rewrites")
	}

	// Read and rewrite the companion (index and trigger) DDL up front,
	// before any writes, so a rewrite failure aborts the copy cleanly.
	companionStmts, err := copyTableCompanionDDL(ctx, db, fromTbl, toTbl)
	if err != nil {
		return 0, err
	}

	if !copyData && len(companionStmts) == 0 {
		// Single-statement fast path: no batch needed.
		if _, err = db.ExecContext(ctx, destDDL); err != nil {
			return 0, errw(err)
		}
		return 0, nil
	}

	stmts := []gorqlite.ParameterizedStatement{{Query: destDDL}}
	insertIdx := -1
	if copyData {
		insertIdx = len(stmts)
		stmts = append(stmts, gorqlite.ParameterizedStatement{
			Query: fmt.Sprintf(`INSERT INTO %s SELECT * FROM %s`,
				toTbl.Render(stringz.DoubleQuote), fromTbl.Render(stringz.DoubleQuote)),
		})
	}
	// Companions come after the data copy: a copied trigger must not
	// fire on the rows being copied.
	for _, companion := range companionStmts {
		stmts = append(stmts, gorqlite.ParameterizedStatement{Query: companion})
	}

	results, err := writeAtomic(ctx, db, stmts...)
	if err != nil {
		return 0, err
	}
	if insertIdx == -1 {
		return 0, nil
	}
	return results[insertIdx].RowsAffected, nil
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
// sqlparser.RewriteCreateTriggerStmt. Mirrors the sqlite3 driver's
// same-named helper.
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
			return nil, errz.Wrapf(err, "rqlite: copy table: rewrite %s {%s}", typ, name)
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
		return newRecordFromScanRow(recMeta, vals), nil
	}

	return recMeta, mungeFn, nil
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

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(_ context.Context, _ sqlz.DB, _ string) error {
	return errz.New("rqlite: CREATE SCHEMA is not supported (SQLite has no schemas)")
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(_ context.Context, _ sqlz.DB, _ string) error {
	return errz.New("rqlite: DROP SCHEMA is not supported (SQLite has no schemas)")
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
	const q = `SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1`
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
	const q = `SELECT name FROM pragma_database_list ORDER BY name`
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(d.log, rows)

	var schemas []string
	for rows.Next() {
		var schma string
		if err = rows.Scan(&schma); err != nil {
			return nil, errw(err)
		}
		schemas = append(schemas, schma)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return schemas, nil
}

// ListTableNames implements driver.SQLDriver. System tables
// (sqlite_master, sqlite_sequence, etc.) are filtered out.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string,
	tables, views bool,
) ([]string, error) {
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
	return names, errw(err)
}

// ListSchemaMetadata implements driver.SQLDriver. The returned schemas
// carry the conventional catalog value "default".
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	names, err := d.ListSchemas(ctx, db)
	if err != nil {
		return nil, err
	}
	schemas := make([]*metadata.Schema, len(names))
	for i, name := range names {
		schemas[i] = &metadata.Schema{Name: name, Catalog: "default"}
	}
	return schemas, nil
}

// CatalogExists implements driver.SQLDriver. Like CurrentCatalog and
// ListCatalogs, it reports the unsupported-catalog condition as an error
// rather than a silent false, so a source configured with a catalog gets
// an accurate diagnostic instead of a misleading "catalog doesn't exist".
// Matches the sqlite3 driver.
func (d *driveri) CatalogExists(_ context.Context, _ sqlz.DB, _ string) (bool, error) {
	return false, errz.New("rqlite: catalogs are not supported (SQLite has no catalogs)")
}

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(_ context.Context, _ sqlz.DB) (string, error) {
	return "", errz.New("rqlite: catalogs are not supported (SQLite has no catalogs)")
}

// ListCatalogs implements driver.SQLDriver.
func (d *driveri) ListCatalogs(_ context.Context, _ sqlz.DB) ([]string, error) {
	return nil, errz.New("rqlite: catalogs are not supported (SQLite has no catalogs)")
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	const query = `SELECT COUNT(*) FROM sqlite_master WHERE name = ? AND type='table'`
	var count int64
	if err := db.QueryRowContext(ctx, query, tbl).Scan(&count); err != nil {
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

// newStmtExecFunc adapts a *sql.Stmt to driver.StmtExecFunc.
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

// NewBatchInsert implements driver.SQLDriver. Each batch is one
// multi-row INSERT statement, which gorqlite stdlib sends as one
// HTTP POST to /db/execute, atomic per batch at the rqlite layer.
// No rqlite-specific batching machinery is needed; we delegate to
// the standard framework.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	return driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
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
		return nil, errw(err)
	}

	// A UUID column is stored as text, so it keeps an empty string.
	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, d.Dialect().TextKinds),
		newStmtExecFunc(stmt), destColsMeta)
	return execer, nil
}

// TableColumnTypes implements driver.SQLDriver. The implementation
// mirrors the sqlite3 driver: SELECT a single row from the table so
// rows.ColumnTypes returns richer info than it would for an empty
// result set. When the table is empty we fall back to the
// no-rows ColumnTypes call.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string,
	colNames []string,
) ([]*sql.ColumnType, error) {
	const queryTpl = "SELECT %s FROM %s LIMIT 1"

	enquote := d.Dialect().Enquote
	tblNameQuoted := enquote(tblName)

	colsClause := "*"
	if len(colNames) > 0 {
		colsClause = strings.Join(langz.Apply(colNames, enquote), driver.Comma)
	}

	query := fmt.Sprintf(queryTpl, colsClause, tblNameQuoted)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	if rows.Next() {
		colTypes, err = rows.ColumnTypes()
		if err != nil {
			sqlz.CloseRows(d.log, rows)
			return nil, errw(err)
		}
	}

	if err = rows.Err(); err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	if err = rows.Close(); err != nil {
		return nil, errw(err)
	}

	return colTypes, nil
}

// getTableRecordMeta returns the record.Meta for the named columns of
// tblName. If colNames is empty, all columns are returned.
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

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	q := fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, stringz.DoubleQuote(tbl), stringz.DoubleQuote(newName))
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "rqlite: alter table: failed to rename table {%s} to {%s}", tbl, newName)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s",
		stringz.DoubleQuote(tbl), stringz.DoubleQuote(col), DBTypeForKind(knd))
	if knd == kind.UUID {
		q += " COLLATE NOCASE"
	}
	_, err := db.ExecContext(ctx, q)
	if err != nil {
		return errz.Wrapf(errw(err), "rqlite: alter table: failed to add column {%s} to table {%s}", col, tbl)
	}
	return nil
}

// alterColTypeEdits returns the edits that change the type of colDef to
// knd, in the DDL rewrite done by AlterTableColumnKinds. The type token is
// replaced, and the rest of the column definition is kept, with one
// exception for each direction of a change to or from UUID.
//
// A column changed to UUID is declared "UUID TEXT COLLATE NOCASE", as it
// would be from CREATE TABLE, and any COLLATE constraint the column already
// has is removed. SQLite uses the last COLLATE constraint of a column, so a
// kept "COLLATE BINARY" would make the UUID column case-sensitive.
//
// A UUID column changed to another kind loses its "COLLATE NOCASE", so that
// it is declared as it would be from CREATE TABLE, and compares
// case-sensitively like any other text column. Any other COLLATE constraint
// the column has is kept.
//
// Mirrors the sqlite3 driver.
func alterColTypeEdits(ctx context.Context, ddl string, colDef *sqlparser.ColDef, knd kind.Kind) []sqlparser.Edit {
	if knd == kind.UUID {
		return sqlparser.ColTypeEdits(ddl, colDef, DBTypeForKind(knd), "NOCASE")
	}

	edits := sqlparser.ColTypeEdits(ddl, colDef, DBTypeForKind(knd), "")
	if kindFromDBTypeName(ctx, colDef.Name, colDef.RawType, nil) == kind.UUID {
		edits = append(edits, sqlparser.CollateRemovalEdits(ddl, colDef, "NOCASE")...)
	}
	return edits
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	q := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s",
		stringz.DoubleQuote(tbl), stringz.DoubleQuote(col), stringz.DoubleQuote(newName))
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "rqlite: alter table: failed to rename column {%s.%s} to {%s}", tbl, col, newName)
}

// AlterTableColumnKinds implements driver.SQLDriver.
//
// SQLite has no ALTER COLUMN TYPE, so the implementation rebuilds the
// table via an atomic batch through writeAtomic:
//
//	CREATE TABLE <tmp> (... new kinds, original constraints ...)
//	INSERT INTO <tmp> SELECT * FROM <original>
//	DROP TABLE <original>
//	ALTER TABLE <tmp> RENAME TO <original>
//	(restore sqlite_sequence row, if the original table had one)
//
// All batch statements ride one /db/execute HTTP call and are atomic
// at rqlite. Foreign-key enforcement is disabled around the batch via
// separate NON-transactional requests (writeNonTx): the pragma cannot
// ride inside the batch, because gorqlite unconditionally appends
// &transaction to /db/execute, rqlite then wraps the batch in
// BEGIN/COMMIT, and SQLite specifies PRAGMA foreign_keys as a no-op
// while a transaction is pending. The in-batch pragma therefore never
// disabled enforcement, and on a node running -fk the DROP TABLE step
// failed with "FOREIGN KEY constraint failed" for tables referenced
// by another table's FK (gh776). This mirrors the semantics of the
// sqlite3 driver's pragmaDisableForeignKeys/deferred-restore pattern
// (drivers/sqlite3/alter.go), where the pragma likewise executes
// outside any transaction.
//
// Atomicity tradeoff: the pragma-off request, the rebuild batch, and
// the pragma-restore request are three requests, not one atom. The
// rebuild batch itself remains atomic, but the pragma applies to the
// node's shared write connection, so between off and restore, FK
// enforcement is suspended for ALL writes on the node (the pragma
// statements replicate through the Raft log, so the same holds on
// every node of a cluster). The restore is deferred, and runs on a
// non-cancelable context, so it executes even when the batch fails;
// but if the process dies first, enforcement stays off until an
// operator resets it or the node restarts.
//
// Two further consequences of the pragma riding node-global state:
// concurrent rebuilds (from any client) interleave their windows, so
// one caller's restore can re-enable enforcement inside another
// caller's window and fail its DROP; nothing client-side can
// serialize that. And because pragma state is connection state, not
// database state, it is not captured in Raft snapshots: a snapshot
// boundary falling between the pragma-off entry and the batch entry
// means a node restoring (or joining) from that snapshot replays the
// batch on a fresh connection at the -fk boot default, where the
// DROP can fail, leaving that node without the alter.
//
// The restore target is the foreign_keys value read via /db/query,
// which is served by the node's read-only connection pool and thus
// reports the node's boot-time -fk default rather than the write
// connection's live pragma state (which the HTTP API cannot read).
// Restoring the configured default is the sanest available choice,
// and also repairs a write connection left foreign_keys=off by an
// earlier crash. For the same reason the pragma-off is issued
// unconditionally rather than skipped when the read reports
// enforcement already off.
//
// The new CREATE TABLE is built by reading the original DDL from
// sqlite_master, patching the column type tokens for the requested
// columns, and renaming the table identifier to a unique temporary
// so the original can be dropped at the end. This preserves UNIQUE,
// FOREIGN KEY, AUTOINCREMENT, CHECK, composite PRIMARY KEY, the
// exact DEFAULT expressions, WITHOUT ROWID, and column comments.
// Self-referential FKs resolve correctly because the DROP-and-
// RENAME-back restores the original table name (the inner REFERENCES
// clause is untouched because the rewrite is anchored to the table
// identifier's byte offset).
//
// AUTOINCREMENT sequence continuity is preserved (gh757): the DROP
// removes the original table's sqlite_sequence row, so the row is
// captured outside the batch and restored as part of the batch after
// the rename, matching the sqlite3 driver. The restore takes
// max(seq, captured), so it never lowers the value the rebuilt table
// already holds; like the rebuild as a whole, it makes no guarantee
// against writes that race the batch.
func (d *driveri) AlterTableColumnKinds(ctx context.Context, db sqlz.DB,
	tbl string, colNames []string, kinds []kind.Kind,
) (retErr error) {
	if len(colNames) != len(kinds) {
		return errz.New("rqlite: alter table: mismatched count of columns and kinds")
	}

	const q = `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`
	var ogDDL string
	if err := db.QueryRowContext(ctx, q, tbl).Scan(&ogDDL); err != nil {
		return errz.Wrapf(errw(err),
			"rqlite: alter table: failed to read DDL for {%s}", tbl)
	}

	allColDefs, err := sqlparser.ExtractCreateTableStmtColDefs(ogDDL)
	if err != nil {
		return errz.Wrap(err, "rqlite: alter table: failed to extract column definitions")
	}

	// colDefs is built in lockstep with colNames: exactly one entry is
	// appended per name (erroring if a name is absent), so on success
	// len(colDefs) == len(colNames), which the len(colNames) == len(kinds)
	// guard above makes equal to len(kinds). The kinds[i] index in the edit
	// loop below is therefore always in range.
	colDefs := make([]*sqlparser.ColDef, 0, len(colNames))
	for _, colName := range colNames {
		var found *sqlparser.ColDef
		for _, cd := range allColDefs {
			if cd.Name == colName {
				found = cd
				break
			}
		}
		if found == nil {
			return errz.Errorf("rqlite: alter table: column {%s} not found in table DDL", colName)
		}
		colDefs = append(colDefs, found)
	}

	// Locate the table identifier in the original DDL so its byte offset
	// is known. Avoids unanchored strings.Replace, which can misfire when
	// the table name appears earlier as a column-name prefix or inside a
	// comment / default literal. Mirrors the sqlite3 driver.
	tblIdent, err := sqlparser.ExtractTableIdentFromCreateTableStmt(ogDDL)
	if err != nil {
		return errz.Wrap(err, "rqlite: alter table: failed to extract table identifier from DDL")
	}

	tmpName := "tmp_tbl_alter_" + stringz.Uniq8()
	edits := make([]sqlparser.Edit, 0, len(colDefs)+1)
	for i, colDef := range colDefs {
		// len(colDefs) == len(kinds); see the colDefs construction above.
		knd := kinds[i] //nolint:gosec // G602 false positive: i < len(colDefs) == len(kinds)
		edits = append(edits, alterColTypeEdits(ctx, ogDDL, colDef, knd)...)
	}
	edits = append(edits, sqlparser.Edit{
		Start:       tblIdent.TableOffset,
		End:         tblIdent.TableOffset + len(tblIdent.RawTable),
		Replacement: stringz.DoubleQuote(tmpName),
	})

	nuDDL, err := sqlparser.ApplyEdits(ogDDL, edits)
	if err != nil {
		return errz.Wrap(err, "rqlite: alter table: failed to apply DDL rewrites")
	}

	// Read the foreign_keys value to restore after the rebuild. This
	// query is served by the node's read-only connection pool, so it
	// reports the boot-time -fk default, not the write connection's
	// live pragma state; see the function doc comment.
	var fkPrev int64
	if err = db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fkPrev); err != nil {
		return errz.Wrapf(errw(err), "rqlite: alter table: failed to read foreign_keys pragma")
	}

	// Capture the table's sqlite_sequence row (if any) outside the batch.
	// The DROP TABLE in the batch removes the row, so without a restore
	// the next AUTOINCREMENT insert would pick MAX(rowid)+1 rather than
	// seq+1, silently reusing rowids of previously deleted rows (gh757).
	srcSeq, err := readSqliteSequence(ctx, db, tbl)
	if err != nil {
		return err
	}

	stmts := []gorqlite.ParameterizedStatement{
		{Query: nuDDL},
		{Query: fmt.Sprintf(`INSERT INTO %s SELECT * FROM %s`,
			stringz.DoubleQuote(tmpName), stringz.DoubleQuote(tbl))},
		{Query: "DROP TABLE " + stringz.DoubleQuote(tbl)},
		{Query: fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`,
			stringz.DoubleQuote(tmpName), stringz.DoubleQuote(tbl))},
	}

	if srcSeq.Valid {
		// Restore AUTOINCREMENT continuity (gh757). After the rename, the
		// rebuilt table's sqlite_sequence row, created by the copy and
		// renamed along with the table, holds MAX(rowid) of the copied
		// rows (0 if the copy moved no rows) rather than the original
		// seq. The UPDATE takes max(seq, captured) so the restore never
		// lowers the value already in place, even if the capture read
		// (outside the batch) returned a stale low value; the conditional
		// INSERT covers the case of no row existing. sqlite_sequence has
		// no unique constraint on name, which rules out INSERT OR
		// REPLACE.
		stmts = append(
			stmts,
			gorqlite.ParameterizedStatement{
				Query:     "UPDATE sqlite_sequence SET seq = max(seq, ?) WHERE name = ?",
				Arguments: []any{srcSeq.Int64, tbl},
			},
			gorqlite.ParameterizedStatement{
				Query: "INSERT INTO sqlite_sequence (name, seq) SELECT ?, ? " +
					"WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = ?)",
				Arguments: []any{tbl, srcSeq.Int64, tbl},
			},
		)
	}

	// Disable FK enforcement around the rebuild via separate
	// non-transactional requests; an in-batch pragma is a no-op inside
	// rqlite's transaction wrapper (gh776). See the function doc
	// comment for the atomicity tradeoff.
	// The restore is registered BEFORE the pragma-off is issued: the off
	// request can fail client-side after the server has already applied
	// it (e.g. the response is lost), and the restore must run in that
	// case too. It runs on a non-cancelable context: leaving the node's
	// write connection with FK enforcement off is worse than the cost of
	// one more request after cancellation. A restore failure joins the
	// returned error: reporting success while the node is left with
	// enforcement off would be worse than reporting a failed alter.
	defer func() {
		if fkPrev == 0 {
			// The pragma-off below already set the value the restore
			// would write: skip the redundant Raft-replicated request.
			return
		}
		if _, restoreErr := writeNonTx(context.WithoutCancel(ctx),
			db, gorqlite.ParameterizedStatement{
				Query: fmt.Sprintf("PRAGMA foreign_keys=%d", fkPrev),
			}); restoreErr != nil {
			restoreErr = errz.Wrap(restoreErr,
				"rqlite: alter table: failed to restore foreign_keys pragma")
			lg.FromContext(ctx).Error(
				"rqlite: alter table: failed to restore foreign_keys pragma",
				lga.Err, restoreErr,
			)
			retErr = errz.Append(retErr, restoreErr)
		}
	}()

	if _, err = writeNonTx(ctx, db, gorqlite.ParameterizedStatement{
		Query: "PRAGMA foreign_keys=off",
	}); err != nil {
		return errz.Wrap(err, "rqlite: alter table: failed to disable foreign_keys pragma")
	}

	_, err = writeAtomic(ctx, db, stmts...)
	return err
}

// readSqliteSequence returns the sqlite_sequence row for tbl. The result is
// invalid (and err nil) if the sqlite_sequence table doesn't exist, or has
// no row for tbl. Mirrors the sqlite3 driver's helper of the same name.
func readSqliteSequence(ctx context.Context, db sqlz.DB, tbl string) (sql.NullInt64, error) {
	var seq sql.NullInt64

	// sqlite_sequence only exists once an AUTOINCREMENT table has been
	// created in the DB; querying it blindly would error.
	var n int
	if err := db.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'",
	).Scan(&n); err != nil {
		return seq, errz.Wrap(errw(err),
			"rqlite: alter table: failed to check for sqlite_sequence table")
	}
	if n == 0 {
		return seq, nil
	}

	if err := db.QueryRowContext(
		ctx,
		"SELECT seq FROM sqlite_sequence WHERE name=?", tbl,
	).Scan(&seq); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return seq, errz.Wrapf(errw(err),
			"rqlite: alter table: failed to read sqlite_sequence for {%s}", tbl)
	}

	return seq, nil
}
