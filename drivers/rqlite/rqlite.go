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
	"cmp"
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

	"github.com/neilotoole/sq/drivers/sqlite3/pragma"
	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/shutdown"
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

	// Shutdown lets the driver wait for the outcome of a write after Ctrl-C. It can be nil.
	Shutdown *shutdown.Grace
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.Rqlite {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log, shutdown: p.Shutdown}, nil
}

var (
	_ driver.SQLDriver          = (*driveri)(nil)
	_ driver.QueryWriteDetector = (*driveri)(nil)
)

// driveri is the rqlite implementation of driver.SQLDriver.
type driveri struct {
	log      *slog.Logger
	shutdown *shutdown.Grace

	// schema is the schema override of the source that the driver was opened
	// for, or empty. SQLite looks for an unqualified name in main, whatever the
	// override, so statements name the schema: see qualify. It's set only on the
	// driver that a grip returns, not on the one that Provider returns.
	schema string
}

// withSchema returns a driver like d, but with schma, which may be empty, as its
// schema override.
func (d *driveri) withSchema(schma string) *driveri {
	if schma == d.schema {
		return d
	}
	return &driveri{log: d.log, shutdown: d.shutdown, schema: schma}
}

// qualify returns tbl with d's schema override, if tbl has no schema and d has
// an override. Otherwise it returns tbl unchanged.
func (d *driveri) qualify(tbl tablefq.T) tablefq.T {
	if tbl.Schema == "" {
		tbl.Schema = d.schema
	}
	return tbl
}

// tblfmt returns the name of table tbl for use in a statement, quoted, and with
// d's schema override, if any.
func (d *driveri) tblfmt(tbl string) string {
	return d.qualify(tablefq.New(tbl)).Render(stringz.DoubleQuote)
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

// DBProperties implements driver.SQLDriver. It reads SQLite pragmas through
// the rqlite query API. A pragma that the server refuses to read is omitted:
// rqlite v10.11.2 and later let a query read only some of them.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return pragma.Properties(ctx, db, errw, isNotAuthorized)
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

	d = d.withSchema(src.Schema)
	g := &grip{
		log: d.log, db: db, src: src, drvr: d,
		drvrw: &enrichingSQLDriver{driveri: d, src: src},
	}
	g.semver.Prime(ver)
	return g, nil
}

// connInput returns the URL that doOpen passes to gorqlite, and the options that
// it parses out of src's location.
func connInput(ctx context.Context, src *source.Source) (string, dsnOpts, error) {
	loc, portAdded, err := locationWithDefaultPort(src.Location.Reveal())
	if err != nil {
		return "", dsnOpts{}, err
	}
	if portAdded {
		lg.FromContext(ctx).Debug(
			"rqlite: applied default port",
			lga.Src, src.Handle,
			lga.Default, defaultPort,
		)
	}

	return dsnFromLocation(loc)
}

func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	dsn, opts, err := connInput(ctx, src)
	if err != nil {
		return nil, err
	}

	db := sql.OpenDB(&connector{
		dsn:         dsn,
		transport:   newTransport(opts.insecure),
		openTimeout: driver.OptConnOpenTimeout.Get(src.Options),
		reqTimeout:  requestTimeout(dsn),
		grace:       d.shutdown,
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
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, reset bool) (
	affected int64, err error,
) {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, errw(err)
	}
	defer lg.WarnIfFuncError(d.log, lgm.CloseDB, db.Close)

	// Truncate has src in hand (unlike most SQLDriver methods, which
	// take a bare db), so its errors get the connection-error
	// enrichments too, consistent with the query and metadata paths.
	//
	// Use src's override rather than d's: d may be Provider's driver, or that of
	// another source.
	d = d.withSchema(src.Schema)
	affected, err = sqlz.ExecAffected(ctx, db, "DELETE FROM "+d.tblfmt(tbl))
	if err != nil {
		return affected, enrichConnError(errw(err), src)
	}

	if !reset {
		return affected, nil
	}
	err = d.resetSequence(ctx, db, tbl)
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		// The rows are gone, so finish the job, even if ctx was canceled meanwhile. It does no harm
		// to reset the counter twice.
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resetCancelLimit)
		defer cancel()
		if err = d.resetSequence(resetCtx, db, tbl); err != nil {
			// "Canceled" alone would say that nothing was changed.
			return affected, driver.NewCanceledWriteError(errz.Wrap(ctx.Err(), err.Error()))
		}
	}
	if err != nil {
		return affected, enrichConnError(errw(err), src)
	}
	return affected, nil
}

// resetCancelLimit is how long Truncate has to reset the table's counter if it was canceled. It
// comes on top of defaultCancelLimit, and the two together must be less than shutdown.HoldLimit.
const resetCancelLimit = time.Second

// resetSequence resets the AUTOINCREMENT counter of tbl, if it has one.
func (d *driveri) resetSequence(ctx context.Context, db sqlz.DB, tbl string) error {
	seqProbe := "SELECT COUNT(name) FROM " + sl3shared.MasterTable(d.schema) +
		" WHERE type='table' AND name='sqlite_sequence'"
	var seqCount int64
	if err := db.QueryRowContext(ctx, seqProbe).Scan(&seqCount); err != nil || seqCount == 0 {
		return err
	}
	// sqlite_sequence holds the table's stored name, which may differ
	// in case from tbl (gh1311).
	//nolint:gosec // G202: SequenceTable quotes the schema
	seqReset := "UPDATE " + sl3shared.SequenceTable(d.schema) +
		" SET seq = 0 WHERE name = ? COLLATE NOCASE"
	_, err := db.ExecContext(ctx, seqReset, tbl)
	return err
}

// ValidateSource implements driver.Driver. Guards both the driver
// type and the rqlite-specific URL contradiction (?insecure=true
// requires ?tls=true). The latter is also checked in
// dsnFromLocation at every Open, but doing it here catches the
// error at sq add time even when --skip-verify suppresses Ping.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != drivertype.Rqlite {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", drivertype.Rqlite, src.Type())
	}

	// If the location contains a ${scheme:path} secret placeholder
	// (e.g. "${keyring:abc}" or "${env:DSN}"), it is opaque at
	// validation time: the URL grammar check runs at Open time on the
	// resolved location instead.
	//
	// Use Location.Refs rather than a "${"-substring scan: a
	// literal "${" or escaped "$${...}" in src.Location is not
	// actually a placeholder and shouldn't suppress the grammar
	// check. A malformed-placeholder error here surfaces as
	// ValidateSource's error rather than producing a confusing
	// parse failure later.
	refs, err := src.Location.Refs()
	if err != nil {
		return nil, errw(err)
	}
	if len(refs) > 0 {
		return src, nil
	}

	// Reuse the dsnFromLocation parser, which performs the full
	// grammar + contradiction validation. We discard the dsn and
	// opts because we only want the error side-effect.
	if _, _, err := dsnFromLocation(src.Location.Reveal()); err != nil {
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
		return errz.Wrapf(enrichConnError(errw(err), src), "ping %s", src.Handle)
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
	const schemaFrag = `(SELECT '` + defaultSchema + `')`
	r.FunctionOverrides[ast.FuncNameSchema] = render.FuncOverrideString(schemaFrag)
	const catalogFrag = `(SELECT '` + defaultCatalog + `')`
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
		// The error can quote any part of loc, including the password.
		return "", false, errz.Wrap(httpz.URLErrorReason(err), "rqlite: parse location")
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
		// The error can quote any part of loc, including the password.
		// URLErrorReason keeps the reason, such as "missing ']' in host".
		return "", opts, errz.Wrap(httpz.URLErrorReason(err), "rqlite: invalid location")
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
// The destination is created from the source table's own CREATE TABLE
// statement, with the source's indexes and triggers (gh758) renamed to
// "<orig-name>_<dest-table>", as the sqlite3 driver does. All the DDL is
// built before the first write; see sl3shared.BuildCopyTableDDL.
//
// rqlite has no interactive transactions, so the CREATE TABLE, the
// INSERT ... SELECT (when copyData is true) and the companion DDL are sent
// as one atomic batch via writeAtomic. The companions come after the data
// copy so that copied triggers don't fire on the rows being copied.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB,
	fromTbl, toTbl tablefq.T, copyData bool,
) (int64, error) {
	fromTbl, toTbl = d.qualify(fromTbl), d.qualify(toTbl)
	ddl, err := sl3shared.BuildCopyTableDDL(ctx, db, fromTbl, toTbl)
	if err != nil {
		return 0, errz.Wrap(errw(err), "rqlite: copy table")
	}

	if !copyData && len(ddl.Companions) == 0 {
		// Single-statement fast path: no batch needed.
		if _, err = db.ExecContext(ctx, ddl.CreateTable); err != nil {
			return 0, errw(err)
		}
		return 0, nil
	}

	stmts := []gorqlite.ParameterizedStatement{{Query: ddl.CreateTable}}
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
	for _, companion := range ddl.Companions {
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
	tbl = d.qualify(tbl)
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
	if err := sl3shared.CheckCreateTable(d.schema, tblDef.Name); err != nil {
		return errz.Wrap(err, "rqlite")
	}
	query := buildCreateTableStmt(d.qualify(tablefq.New(tblDef.Name)), tblDef)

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

// defaultSchema is SQLite's name for the database that a connection opens. It's
// the only schema of an rqlite source, because rqlite doesn't let a client attach
// another database. So sq doesn't ask the server, which may refuse PRAGMA
// database_list.
const defaultSchema = "main"

// CurrentSchema implements driver.SQLDriver. It returns [defaultSchema].
func (d *driveri) CurrentSchema(_ context.Context, _ sqlz.DB) (string, error) {
	return defaultSchema, nil
}

// SchemaExists implements driver.SQLDriver. It returns true only for
// [defaultSchema].
func (d *driveri) SchemaExists(_ context.Context, _ sqlz.DB, schma string) (bool, error) {
	return schma == defaultSchema, nil
}

// ListSchemas implements driver.SQLDriver. It returns [defaultSchema] as the
// only schema.
func (d *driveri) ListSchemas(_ context.Context, _ sqlz.DB) ([]string, error) {
	return []string{defaultSchema}, nil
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

	q := "SELECT name FROM " + sl3shared.MasterTable(cmp.Or(schma, d.schema)) + tblClause + " ORDER BY name"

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
		schemas[i] = &metadata.Schema{Name: name, Catalog: defaultCatalog}
	}
	return schemas, nil
}

// defaultCatalog is the catalog reported for every rqlite database. SQLite has
// no catalogs, so, like the sqlite3 driver, sq reports one placeholder catalog
// everywhere: --catalogs, --schemata, source metadata and SLQ catalog().
const defaultCatalog = "default"

// CatalogExists implements driver.SQLDriver. It returns true only for
// [defaultCatalog]: SQLite has no catalogs.
func (d *driveri) CatalogExists(_ context.Context, _ sqlz.DB, catalog string) (bool, error) {
	return catalog == defaultCatalog, nil
}

// CurrentCatalog implements driver.SQLDriver. It returns [defaultCatalog]:
// SQLite has no catalogs.
func (d *driveri) CurrentCatalog(_ context.Context, _ sqlz.DB) (string, error) {
	return defaultCatalog, nil
}

// ListCatalogs implements driver.SQLDriver. It returns [defaultCatalog] as the
// only catalog: SQLite has no catalogs.
func (d *driveri) ListCatalogs(_ context.Context, _ sqlz.DB) ([]string, error) {
	return []string{defaultCatalog}, nil
}

// TableExists implements driver.SQLDriver. The name is matched
// case-insensitively, as SQLite resolves identifiers (gh1311). If d has a schema
// override, it's compared with [defaultSchema] here, because sl3shared.TableExists
// would run PRAGMA database_list, which the server may refuse.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	if d.schema != "" && !strings.EqualFold(d.schema, defaultSchema) {
		return false, nil
	}
	exists, err := sl3shared.TableExists(ctx, db, "", tbl)
	return exists, errw(err)
}

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := driver.PrepareInsertStmt(ctx, d, db, d.qualify(tablefq.New(destTbl)), destColsMeta.Names(), numRows)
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

	query, err := buildUpdateStmt(d.qualify(tablefq.New(destTbl)), destColNames, where)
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
	tblNameQuoted := d.tblfmt(tblName)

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
	q := fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, d.tblfmt(tbl), stringz.DoubleQuote(newName))
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "rqlite: alter table: failed to rename table {%s} to {%s}", tbl, newName)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s",
		d.tblfmt(tbl), stringz.DoubleQuote(col), DBTypeForKind(knd))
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
		d.tblfmt(tbl), stringz.DoubleQuote(col), stringz.DoubleQuote(newName))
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

	// Use the table's stored name from here on, so that the rebuilt table
	// keeps it, and its sqlite_sequence row is found (gh1311).
	q := "SELECT name, sql FROM " + sl3shared.MasterTable(d.schema) +
		" WHERE type='table' AND name = ? COLLATE NOCASE"
	var ogDDL string
	if err := db.QueryRowContext(ctx, q, tbl).Scan(&tbl, &ogDDL); err != nil {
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
	// The stored DDL doesn't name the schema, so give the temporary table the
	// schema of the original.
	edits = append(edits, sqlparser.Edit{
		Start:       tblIdent.TableOffset,
		End:         tblIdent.TableOffset + len(tblIdent.RawTable),
		Replacement: d.tblfmt(tmpName),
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
	srcSeq, err := readSqliteSequence(ctx, db, d.schema, tbl)
	if err != nil {
		return err
	}

	stmts := []gorqlite.ParameterizedStatement{
		{Query: nuDDL},
		{Query: fmt.Sprintf(`INSERT INTO %s SELECT * FROM %s`,
			d.tblfmt(tmpName), d.tblfmt(tbl))},
		{Query: "DROP TABLE " + d.tblfmt(tbl)},
		{Query: fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`,
			d.tblfmt(tmpName), stringz.DoubleQuote(tbl))},
	}

	if srcSeq.Valid {
		seqTbl := sl3shared.SequenceTable(d.schema)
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
				Query:     "UPDATE " + seqTbl + " SET seq = max(seq, ?) WHERE name = ?",
				Arguments: []any{srcSeq.Int64, tbl},
			},
			gorqlite.ParameterizedStatement{
				Query: "INSERT INTO " + seqTbl + " (name, seq) SELECT ?, ? " +
					"WHERE NOT EXISTS (SELECT 1 FROM " + seqTbl + " WHERE name = ?)",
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

// readSqliteSequence returns the sqlite_sequence row for tbl in schma, which may
// be empty. The result is invalid (and err nil) if the sqlite_sequence table
// doesn't exist, or has no row for tbl. Mirrors the sqlite3 driver's helper of the same name.
func readSqliteSequence(ctx context.Context, db sqlz.DB, schma, tbl string) (sql.NullInt64, error) {
	var seq sql.NullInt64

	// sqlite_sequence only exists once an AUTOINCREMENT table has been
	// created in the DB; querying it blindly would error.
	var n int
	if err := db.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM "+sl3shared.MasterTable(schma)+" WHERE type='table' AND name='sqlite_sequence'",
	).Scan(&n); err != nil {
		return seq, errz.Wrap(errw(err),
			"rqlite: alter table: failed to check for sqlite_sequence table")
	}
	if n == 0 {
		return seq, nil
	}

	if err := db.QueryRowContext(
		ctx,
		"SELECT seq FROM "+sl3shared.SequenceTable(schma)+" WHERE name=?", tbl,
	).Scan(&seq); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return seq, errz.Wrapf(errw(err),
			"rqlite: alter table: failed to read sqlite_sequence for {%s}", tbl)
	}

	return seq, nil
}
