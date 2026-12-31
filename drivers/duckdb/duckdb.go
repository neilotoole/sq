package duckdb

import (
	"cmp"
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	duckdbdriver "github.com/duckdb/duckdb-go/v2" // also registers the "duckdb" sql driver
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/drivers/internal/dbprops"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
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
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

const (
	// dbDrvr is the backing duckdb SQL driver impl name.
	dbDrvr = "duckdb"

	// Prefix is the scheme+separator value "duckdb://".
	Prefix = "duckdb://"
)

var _ driver.Provider = (*Provider)(nil)

// Provider is the DuckDB implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.DuckDB {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}
	return &driveri{log: p.Log}, nil
}

var _ driver.SQLDriver = (*driveri)(nil)

// driveri is the DuckDB implementation of driver.SQLDriver.
type driveri struct {
	log *slog.Logger

	// database is the name of the source's database, which DuckDB derives from
	// the name of the file. The fields catalog and schema are the names that
	// statements give an unqualified table: see qualify. All three are set, or
	// none, if the driver was opened for a source with a catalog or schema
	// override. The session's current schema is the override too, but if the
	// schema doesn't exist, or doesn't have the table, DuckDB also looks for an
	// unqualified name in main. They're set only on the driver that a grip
	// returns, not on the one that Provider returns.
	database string
	catalog  string
	schema   string

	// isScratch is true if the driver is for a scratch database that executes a
	// query: see ScratchEngine.QueryDriver.
	isScratch bool
}

// defaultSchema is the schema of a source without a schema override.
const defaultSchema = "main"

// forSource returns a driver like d, but with src's catalog and schema
// overrides, if any. The arg db is a connection to src.
func (d *driveri) forSource(ctx context.Context, db sqlz.DB, src *source.Source) (*driveri, error) {
	if src.Catalog == "" && src.Schema == "" {
		return &driveri{log: d.log, isScratch: d.isScratch}, nil
	}

	database, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	return &driveri{
		log:       d.log,
		database:  database,
		catalog:   cmp.Or(src.Catalog, database),
		schema:    cmp.Or(src.Schema, defaultSchema),
		isScratch: d.isScratch,
	}, nil
}

// qualify returns tbl with d's catalog and schema, if tbl has no schema and d
// has an override. Otherwise it returns tbl unchanged, and DuckDB looks for an
// unqualified name in the current schema, and then in main. It's for statements
// that change a table: for a query, see grip.QualifyTable.
//
// It's an error if the catalog override isn't the source's database. A statement
// that names that catalog usually fails, but not if it's a database that was
// attached on the same connection. Then the statement would change that one.
func (d *driveri) qualify(tbl tablefq.T) (tablefq.T, error) {
	if tbl.Schema != "" || d.schema == "" {
		return tbl, nil
	}
	if !identEqualFold(d.catalog, d.database) {
		return tbl, errz.Errorf("duckdb: catalog {%s} isn't the source's database {%s}", d.catalog, d.database)
	}
	tbl.Catalog, tbl.Schema = d.catalog, d.schema
	return tbl, nil
}

// isDatabase reports whether name is that of the source's database, or of one
// that every DuckDB connection has.
func (d *driveri) isDatabase(name string) bool {
	return identEqualFold(name, d.database) || identEqualFold(name, "temp") || identEqualFold(name, "system")
}

// ConnParams implements driver.SQLDriver.
// Whitelist of DuckDB settings that drive shell completion.
// See https://duckdb.org/docs/configuration/overview.
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{
		"access_mode":            {"READ_ONLY", "READ_WRITE"},
		"memory_limit":           nil,
		"threads":                nil,
		"default_order":          {"ASC", "DESC"},
		"default_null_order":     {"NULLS_FIRST", "NULLS_LAST"},
		"enable_external_access": {"true", "false"},
		"enable_object_cache":    {"true", "false"},
		"temp_directory":         nil,
		"wal_autocheckpoint":     nil,
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.DuckDB,
		Schemes: []string{"duckdb"},
		Segments: []driver.Segment{
			{Kind: driver.SegPathFile, Optional: true},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:          drivertype.DuckDB,
		Description:   "DuckDB",
		Doc:           "https://duckdb.org",
		IsSQL:         true,
		IsEmbeddedSQL: true,
	}
}

// Open implements driver.Driver.
func (d *driveri) Open(ctx context.Context, src *source.Source, mode driver.AccessMode) (driver.Grip, error) {
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, src)
	db, err := d.doOpen(ctx, src, mode)
	if err != nil {
		return nil, errz.Err(err)
	}
	ver, err := driver.OpeningPing(ctx, src, db, d.DBSemver)
	if err != nil {
		return nil, err
	}
	drvr, err := d.forSource(ctx, db, src)
	if err != nil {
		lg.WarnIfCloseError(d.log, lgm.CloseDB, db)
		return nil, err
	}
	g := &grip{log: d.log, db: db, src: src, drvr: drvr, readOnly: opensReadOnly(src, mode)}
	g.semver.Prime(ver)
	return g, nil
}

// connInput checks that src can be opened with mode, and returns the DSN that
// doOpen passes to duckdb-go.
func (d *driveri) connInput(ctx context.Context, src *source.Source, mode driver.AccessMode) (string, error) {
	loc := src.Location.Reveal()
	if err := checkAccessMode(src); err != nil {
		return "", err
	}
	if err := checkReadOnlyPath(src, mode); err != nil {
		return "", err
	}
	if mode.IsReadOnly() {
		// Defense-in-depth: an explicit read-only request against a
		// location that explicitly demands write access (access_mode=
		// READ_WRITE) is a hard conflict. ApplyReadOnlyToLocation would
		// silently let READ_WRITE win, so refuse here rather than open
		// read-write under a read-only request. The CLI (cmd_sql) also
		// surfaces this preemptively before any open; this guard covers
		// every ModeReadOnlyExplicit caller (Open and Ping) regardless
		// of entry point. Only explicit RO conflicts: implicit RO lets
		// the location win (see ApplyReadOnlyToLocation).
		if mode == driver.ModeReadOnlyExplicit {
			if conflict, ok := d.DetectReadOnlyConflict(src.Location); ok {
				return "", errz.Errorf(
					"duckdb: cannot open %s read-only: its location sets %s", src.Handle, conflict,
				)
			}
		}
		var changed bool
		loc, changed = ApplyReadOnlyToLocation(loc, mode == driver.ModeReadOnlyExplicit)
		if changed {
			lg.FromContext(ctx).Debug("DuckDB source opened READ_ONLY",
				lga.Src, src)
		}
	}
	return dsnFromLocation(loc)
}

func (d *driveri) doOpen(ctx context.Context, src *source.Source, mode driver.AccessMode) (*sql.DB, error) {
	dsn, err := d.connInput(ctx, src, mode)
	if err != nil {
		return nil, err
	}
	// No per-connection init function. In particular, extensions are not
	// installed or loaded here. Only json, parquet, icu, autocomplete,
	// core_functions, tpch and tpcds are statically linked into the
	// duckdb-go-bindings engine; every other extension is a separate shared
	// library that DuckDB installs into its extension directory (~/.duckdb by
	// default) and loads on first use via autoinstall_known_extensions and
	// autoload_known_extensions, both of which default to true.
	//
	// The driver used to run INSTALL for a fixed set once per process and
	// LOAD for each of them on every new connection. Each LOAD of a
	// non-static extension reads and hashes the file to verify its
	// signature (tens of MB per database open), which cost seconds per open
	// on Windows, and on a cold cache the INSTALL made every open depend on
	// the extension repository being reachable. See #1151. The limitations
	// of relying on autoload instead, and the plan to remove them by
	// statically linking the extensions sq needs, are in #1155.
	//
	// The one exception is a schema override: each new connection gets it as
	// its current schema, as Postgres and MySQL apply theirs, so that SLQ
	// schema(), native SQL in sq sql and sq inspect follow it, not only the
	// table names SLQ renders (#1744). SET schema is a cheap statement, not
	// an extension load.
	//
	// A scratch database that executes a query has no override, but it needs a
	// setting: see scratchInitStmt.
	initFn := schemaInitFn(ctx, src.Schema)
	if d.isScratch {
		initFn = func(execer sqldriver.ExecerContext) error {
			_, execErr := execer.ExecContext(context.Background(), scratchInitStmt, nil)
			return errw(execErr)
		}
	}
	connector, err := duckdbdriver.NewConnector(dsn, initFn)
	if err != nil {
		return nil, errz.Err(err)
	}
	db := sql.OpenDB(connector)
	driver.ConfigureDB(ctx, db, src.Options)
	if err = checkOpenedReadOnly(ctx, src, db, mode); err != nil {
		lg.WarnIfCloseError(d.log, lgm.CloseDB, db)
		return nil, err
	}
	return db, nil
}

// schemaInitFn returns a connection init function that makes schemaName
// the connection's current schema, or nil when schemaName is empty.
//
// A schema that doesn't exist (DuckDB: `SET schema: No catalog + schema
// named "x" found`) leaves the connection on its default schema, as before,
// rather than failing it: sq doesn't check a config schema when it opens a
// source, and SLQ can be rendered for such a source without reading it. A
// query or write to it still fails, since sq qualifies the table names with the
// override. The failure is logged at debug level.
func schemaInitFn(ctx context.Context, schemaName string) func(sqldriver.ExecerContext) error {
	if schemaName == "" {
		return nil
	}
	log := lg.FromContext(ctx)
	// DuckDB parses the string as a possibly qualified name, so the name is
	// quoted as an identifier too: 'a.b' means schema b of catalog a.
	stmt := "SET schema = " + stringz.SingleQuote(stringz.DoubleQuote(schemaName))
	return func(execer sqldriver.ExecerContext) error {
		if _, err := execer.ExecContext(context.Background(), stmt, nil); err != nil {
			log.Debug("DuckDB: schema override not applied to connection", lga.Schema, schemaName, lga.Err, err)
		}
		return nil
	}
}

// dsnFromLocation converts an sq location string ("duckdb:///path/to.duckdb?param=val")
// into the DSN form expected by go-duckdb. Requires the "duckdb://" prefix;
// preserves the rest verbatim (including ":memory:" and "?key=val&..."
// query suffix). go-duckdb accepts either "" (in-memory), ":memory:", or
// a file path, with an optional query suffix.
func dsnFromLocation(loc string) (string, error) {
	if !strings.HasPrefix(loc, Prefix) {
		return "", errz.Errorf("invalid duckdb location: missing %q prefix", Prefix)
	}
	return loc[len(Prefix):], nil
}

// filePathFromLocation returns the on-disk file path for a file-backed
// DuckDB location, or "" for an in-memory or malformed location. Any
// "?key=val&..." DSN query suffix is stripped.
func filePathFromLocation(loc string) string {
	if !strings.HasPrefix(loc, Prefix) {
		return ""
	}
	p := loc[len(Prefix):]
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	if p == "" || p == ":memory:" {
		return ""
	}
	return p
}

// PathFromLocation returns the absolute file path for a file-backed DuckDB
// source. Returns an error for non-DuckDB sources and for in-memory
// (":memory:") locations.
func PathFromLocation(src *source.Source) (string, error) {
	if src.Type() != drivertype.DuckDB {
		return "", errz.Errorf("driver {%s} does not support {%s}", drivertype.DuckDB, src.Type())
	}
	p := filePathFromLocation(src.Location.Reveal())
	if p == "" {
		return "", errz.Errorf("duckdb source has no file path: %s", src.Location.Display())
	}
	return p, nil
}

// MungeLocation takes a location argument (as received from the user)
// and builds a duckdb location URL. Each of these forms are allowed:
//
//	duckdb:///path/to/foo.duckdb               --> duckdb:///path/to/foo.duckdb
//	duckdb:foo.duckdb                          --> duckdb:///current/working/dir/foo.duckdb
//	duckdb:/foo.duckdb                         --> duckdb:///foo.duckdb
//	duckdb:./foo.duckdb                        --> duckdb:///current/working/dir/foo.duckdb
//	foo.duckdb                                 --> duckdb:///current/working/dir/foo.duckdb
//	/path/to/foo.duckdb                        --> duckdb:///path/to/foo.duckdb
//	:memory:                                   --> duckdb://:memory:
//	duckdb://:memory:                          --> duckdb://:memory:
//	duckdb:///path/to/foo.duckdb?access_mode=READ_ONLY
//	                                           --> duckdb:///path/to/foo.duckdb?access_mode=READ_ONLY
//	:memory:?threads=1                         --> duckdb://:memory:?threads=1
//
// The final file-path form is particularly nice for shell completion etc.
//
// Note that this function is OS-dependent, due to the use of pkg filepath.
// Thus, on Windows, this is seen:
//
//	C:/Users/sq/foo.duckdb        --> duckdb://C:/Users/sq/foo.duckdb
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
	return location.MungeTemplateForDriver(drivertype.DuckDB, loc)
}

// Ping implements driver.Driver. DuckDB honors mode: the ping opens the
// connection via doOpen in the requested mode, so ModeReadOnly takes no
// write lock and fails on a missing file (DuckDB READ_ONLY requires an
// existing file), while ModeReadWrite creates a missing file. This is why
// "sq add" of a new .duckdb file (which pings ModeReadWrite) creates it,
// while "sq ping" (ModeReadOnly) does not. See driver.Driver.Ping.
func (d *driveri) Ping(ctx context.Context, src *source.Source, mode driver.AccessMode) error {
	db, err := d.doOpen(ctx, src, mode)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	return errz.Wrapf(db.PingContext(ctx), "ping %s", src.Handle)
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != drivertype.DuckDB {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", drivertype.DuckDB, src.Type())
	}
	return src, nil
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// CurrentSchema implements driver.SQLDriver.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	var name string
	if err := db.QueryRowContext(ctx, stmtCurrentSchema).Scan(&name); err != nil {
		return "", errz.Err(err)
	}
	return name, nil
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	return listSchemas(ctx, db)
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	return listSchemaMetadata(ctx, db)
}

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	var name string
	if err := db.QueryRowContext(ctx, stmtCurrentCatalog).Scan(&name); err != nil {
		return "", errz.Err(err)
	}
	return name, nil
}

// ListCatalogs implements driver.SQLDriver.
// DuckDB treats each database file as a single catalog; we return only the
// current one.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	name, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	return []string{name}, nil
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string,
	colNames []string,
) ([]*sql.ColumnType, error) {
	// Use WHERE 0=1 to avoid fetching any rows while still getting type info.
	// DuckDB (unlike SQLite) returns accurate column type metadata even with
	// no rows, so LIMIT 0 or WHERE 0=1 is sufficient.
	enquote := d.Dialect().Enquote
	tbl, err := d.qualify(tablefq.New(tblName))
	if err != nil {
		return nil, err
	}
	tblNameQuoted := tbl.Render(enquote)

	colsClause := "*"
	if len(colNames) > 0 {
		quoted := make([]string, len(colNames))
		for i, c := range colNames {
			quoted[i] = enquote(c)
		}
		colsClause = strings.Join(quoted, driver.Comma)
	}

	query := fmt.Sprintf("SELECT %s FROM %s WHERE 0=1", colsClause, tblNameQuoted)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	if err = rows.Err(); err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	return colTypes, errw(rows.Close())
}

// RecordMeta implements driver.SQLDriver.
//
// go-duckdb returns native Go values (not sql.Null* wrappers). NULL columns
// are represented as nil in the driver.Value slice. The munge function
// converts duckdb-specific types (Decimal, Interval, *big.Int, composites)
// to sq's canonical record types.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, kindHints map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	ctData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, ct := range colTypes {
		dbTypeName := ct.DatabaseTypeName()
		knd := kindFromDBTypeName(dbTypeName)
		if hint, ok := kindHints[i]; ok {
			// A renderer-pinned kind (e.g. sum() forced to decimal; see #853)
			// overrides the kind derived from the DB type name. The munge
			// coerces the scanned value to match the pinned kind. Setting the
			// kind here also takes it out of the Unknown state, so the later
			// SetKindIfUnknown calls in the munge leave it alone.
			knd = hint
		}
		colTypeData := record.NewColumnTypeData(ct, knd)
		// Always use *any as the scan target. go-duckdb delivers native Go
		// values (int32, float32, string, time.Time, duckdb.Decimal, etc.)
		// directly via the database/sql driver protocol. When the scan target
		// is *any, database/sql stores the raw driver value inside the any,
		// which our munge function then normalises into sq canonical types.
		// Using typed scan targets (e.g. *int32) would require us to handle
		// every pointer-to-concrete-type variant, which is fragile.
		colTypeData.ScanType = sqlz.RTypeAny
		ctData[i] = colTypeData
		ogColNames[i] = colTypeData.Name
	}

	mungedNames, err := driver.MungeResultColNames(ctx, ogColNames)
	if err != nil {
		return nil, nil, errz.Err(err)
	}

	recMeta := make(record.Meta, len(colTypes))
	for i := range ctData {
		recMeta[i] = record.NewFieldMeta(ctData[i], mungedNames[i])
	}

	mungeFn := newRecordFuncForDuckDB(d.log, recMeta)
	return recMeta, mungeFn, nil
}

// newRecordFuncForDuckDB returns a driver.NewRecordFunc that converts a row of
// raw scan values returned by go-duckdb into a sq record.Record containing only
// canonical types: nil, bool, int64, float64, decimal.Decimal, string, []byte,
// time.Time.
//
// go-duckdb delivers native Go values directly (no sql.Null* wrappers); NULL
// columns arrive as untyped nil. Exotic DuckDB-specific types are converted to
// their closest sq canonical representation.
func newRecordFuncForDuckDB(log *slog.Logger, recMeta record.Meta) driver.NewRecordFunc {
	return func(rowVals []any) (record.Record, error) {
		rec := make(record.Record, len(rowVals))
		for i, val := range rowVals {
			if val == nil {
				rec[i] = nil
				continue
			}

			// Unwrap *any (used when ScanType is RTypeAny / unknown columns).
			if ptr, ok := val.(*any); ok {
				if ptr == nil || *ptr == nil {
					rec[i] = nil
					continue
				}
				val = *ptr
			}

			switch v := val.(type) {
			// ---- boolean ----
			case bool:
				record.SetKindIfUnknown(recMeta, i, kind.Bool)
				rec[i] = v

			// ---- fixed-width ints (≤ 32-bit) → int64 ----
			case int8:
				record.SetKindIfUnknown(recMeta, i, kind.Int)
				rec[i] = int64(v)
			case int16:
				record.SetKindIfUnknown(recMeta, i, kind.Int)
				rec[i] = int64(v)
			case int32:
				record.SetKindIfUnknown(recMeta, i, kind.Int)
				rec[i] = int64(v)
			case int64:
				record.SetKindIfUnknown(recMeta, i, kind.Int)
				rec[i] = v
			case uint8:
				record.SetKindIfUnknown(recMeta, i, kind.Int)
				rec[i] = int64(v)
			case uint16:
				record.SetKindIfUnknown(recMeta, i, kind.Int)
				rec[i] = int64(v)
			case uint32:
				record.SetKindIfUnknown(recMeta, i, kind.Int)
				rec[i] = int64(v)

			// ---- UBIGINT (uint64) → decimal ----
			case uint64:
				// UBIGINT can exceed int64 range (max = 2^64 - 1).
				// Promote to decimal.Decimal for lossless representation.
				record.SetKindIfUnknown(recMeta, i, kind.Decimal)
				rec[i] = decimal.NewFromBigInt(new(big.Int).SetUint64(v), 0)

			// ---- HUGEINT / UHUGEINT (*big.Int) → decimal ----
			case *big.Int:
				// HUGEINT (signed 128-bit, max ~1.7e38) and UHUGEINT
				// (unsigned 128-bit, max ~3.4e38) both exceed int64 and
				// uint64. Promote to decimal.Decimal for lossless
				// representation.
				record.SetKindIfUnknown(recMeta, i, kind.Decimal)
				rec[i] = decimal.NewFromBigInt(v, 0)

			// ---- floats ----
			case float32:
				var err error
				rec[i], err = coerceDuckDBFloat(recMeta, i, float64(v))
				if err != nil {
					return nil, err
				}
			case float64:
				var err error
				rec[i], err = coerceDuckDBFloat(recMeta, i, v)
				if err != nil {
					return nil, err
				}

			// ---- DECIMAL (duckdb.Decimal → shopspring decimal.Decimal) ----
			case duckdbdriver.Decimal:
				record.SetKindIfUnknown(recMeta, i, kind.Decimal)
				// Convert via the string representation to avoid float precision loss.
				d, err := decimal.NewFromString(v.String())
				if err != nil {
					// String parse failed (would indicate a duckdb-go bug); fall
					// back to the float64 approximation and warn, since silently
					// losing decimal precision is worse than a noisy log entry.
					log.Warn("duckdb: failed to parse Decimal string; falling back to float64",
						"decimal_string", v.String(), "col", recMeta[i].Name(), "err", err)
					rec[i] = decimal.NewFromFloat(v.Float64())
				} else {
					rec[i] = d
				}

			// ---- string / text ----
			case string:
				record.SetKindIfUnknown(recMeta, i, kind.Text)
				rec[i] = v

			// ---- bytes / blob ----
			case []byte:
				switch recMeta[i].Kind() { //nolint:exhaustive // Other kinds are text.
				case kind.Bytes:
					b := make([]byte, len(v))
					copy(b, v)
					rec[i] = b
				case kind.UUID:
					// UUID scans as 16 bytes in RFC order.
					u, err := uuidz.FromBytes(v)
					if err != nil {
						return nil, err
					}
					rec[i] = u
				default:
					// Other types scan as []byte but are treated as text.
					record.SetKindIfUnknown(recMeta, i, kind.Text)
					rec[i] = string(v)
				}

			// ---- time.Time (TIMESTAMP, DATE, TIME) ----
			case time.Time:
				record.SetKindIfUnknown(recMeta, i, kind.Datetime)
				rec[i] = v

			// ---- INTERVAL (duckdb.Interval → string) ----
			case duckdbdriver.Interval:
				record.SetKindIfUnknown(recMeta, i, kind.Text)
				rec[i] = FormatInterval(v)

			// ---- composite types: LIST ([]any), ARRAY ----
			case []any:
				record.SetKindIfUnknown(recMeta, i, kind.Text)
				rec[i] = fmt.Sprintf("%v", v)

			// ---- STRUCT (map[string]any) ----
			case map[string]any:
				record.SetKindIfUnknown(recMeta, i, kind.Text)
				rec[i] = fmt.Sprintf("%v", v)

			// ---- MAP (duckdb.OrderedMap) ----
			case duckdbdriver.OrderedMap:
				record.SetKindIfUnknown(recMeta, i, kind.Text)
				rec[i] = v.String()

			// ---- UNION (duckdb.Union) ----
			case duckdbdriver.Union:
				record.SetKindIfUnknown(recMeta, i, kind.Text)
				rec[i] = fmt.Sprintf("%v", v.Value)

			default:
				// Unknown type: stringify as best-effort and warn so the
				// fallback is observable rather than a silent string coercion.
				log.Warn("duckdb: unknown scan value type; stringifying",
					"go_type", fmt.Sprintf("%T", v), "col", recMeta[i].Name())
				record.SetKindIfUnknown(recMeta, i, kind.Text)
				rec[i] = fmt.Sprintf("%v", v)
			}
		}
		return rec, nil
	}
}

// coerceDuckDBFloat normalizes a float value scanned from DuckDB for column i.
// If that column's kind has been pinned to decimal (e.g. sum() over a DOUBLE
// column; see #853), the float is promoted to a decimal.Decimal so the surfaced
// value matches the surfaced kind, mirroring sum()'s decimal harmonization on
// the other drivers. DuckDB still computed the value in float, so it can carry
// float drift; this is the same tradeoff accepted for sqlite3/rqlite. Otherwise
// the column defaults to float and the value is returned unchanged.
func coerceDuckDBFloat(recMeta record.Meta, i int, v float64) (any, error) {
	if recMeta[i].Kind() == kind.Decimal {
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return nil, errz.Errorf("duckdb: cannot convert %v to decimal for column {%s}", v, recMeta[i].Name())
		}
		return decimal.NewFromFloat(v), nil
	}
	record.SetKindIfUnknown(recMeta, i, kind.Float)
	return v, nil
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	tbl, err := d.qualify(tablefq.New(tblDef.Name))
	if err != nil {
		return err
	}
	stmt := buildCreateTableStmt(tbl, tblDef)
	_, err = db.ExecContext(ctx, stmt)
	return errw(err)
}

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := "CREATE SCHEMA " + stringz.DoubleQuote(schemaName)
	_, err := db.ExecContext(ctx, stmt)
	return errz.Wrapf(errw(err), "duckdb: create schema {%s}", schemaName)
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := "DROP SCHEMA " + stringz.DoubleQuote(schemaName) + " CASCADE"
	_, err := db.ExecContext(ctx, stmt)
	return errz.Wrapf(errw(err), "duckdb: drop schema {%s}", schemaName)
}

// CatalogExists implements driver.SQLDriver. DuckDB exposes a single catalog
// per database file; we compare catalog against current_database().
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}
	var current string
	if err := db.QueryRowContext(ctx, stmtCurrentCatalog).Scan(&current); err != nil {
		return false, errw(err)
	}
	return identEqualFold(catalog, current), nil
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	return schemaExists(ctx, db, schma)
}

// Truncate implements driver.SQLDriver. Implemented as DELETE FROM (rather
// than DuckDB's TRUNCATE) so we can return an accurate affected-rows count.
// The reset parameter is ignored because DuckDB SEQUENCE objects reset
// independently of the data and there is no direct analogue to SQLite's
// sqlite_sequence.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, _ bool) (int64, error) {
	db, err := d.doOpen(ctx, src, driver.ModeReadWrite)
	if err != nil {
		return 0, errw(err)
	}
	defer lg.WarnIfFuncError(d.log, lgm.CloseDB, db.Close)

	// Use src's override rather than d's: d may be Provider's driver, or that of
	// another source.
	drvr, err := d.forSource(ctx, db, src)
	if err != nil {
		return 0, err
	}

	fq, err := drvr.qualify(tablefq.New(tbl))
	if err != nil {
		return 0, err
	}

	affected, err := sqlz.ExecAffected(ctx, db, "DELETE FROM "+tblfmt(fq))
	if err != nil {
		return 0, errw(err)
	}
	return affected, nil
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	if d.schema == "" {
		return tableExists(ctx, db, "", tbl)
	}
	schma, err := d.lookupSchema(ctx, db, d.schema)
	if err != nil {
		return false, err
	}
	return tableExists(ctx, db, schma, tbl)
}

// ListTableNames implements driver.SQLDriver.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error) {
	schma = cmp.Or(schma, d.schema)
	if schma != "" && (tables || views) {
		var err error
		schma, err = d.lookupSchema(ctx, db, schma)
		if err != nil {
			return nil, err
		}
	}
	return listTableNames(ctx, db, schma, tables, views)
}

// CopyTable implements driver.SQLDriver. It creates toTbl with the schema of
// fromTbl, then optionally inserts the data. CREATE TABLE AS SELECT in DuckDB
// reports 0 rows affected (it's a DDL statement), so when copying data we
// split into a schema-only CREATE followed by INSERT … SELECT to get an
// accurate row count.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB,
	fromTbl, toTbl tablefq.T, copyData bool,
) (int64, error) {
	toTbl, err := d.qualify(toTbl)
	if err != nil {
		return 0, err
	}
	if fromTbl, err = d.qualify(fromTbl); err != nil {
		return 0, err
	}
	toQ, fromQ := tblfmt(toTbl), tblfmt(fromTbl)

	createStmt := fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM %s WHERE 0=1", toQ, fromQ)
	if _, err = db.ExecContext(ctx, createStmt); err != nil {
		return 0, errw(err)
	}
	if !copyData {
		return 0, nil
	}

	insertStmt := fmt.Sprintf("INSERT INTO %s SELECT * FROM %s", toQ, fromQ)
	affected, err := sqlz.ExecAffected(ctx, db, insertStmt)
	if err != nil {
		return 0, errw(err)
	}
	return affected, nil
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	tbl, err := d.qualify(tbl)
	if err != nil {
		return err
	}
	stmt := "DROP TABLE " + tblfmt(tbl)
	if ifExists {
		stmt = "DROP TABLE IF EXISTS " + tblfmt(tbl)
	}
	_, err = db.ExecContext(ctx, stmt)
	return errw(err)
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, oldName, newName string) error {
	tbl, err := d.qualify(tablefq.New(oldName))
	if err != nil {
		return err
	}
	return alterTableRename(ctx, db, tbl, newName)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tblName, colName string, k kind.Kind) error {
	tbl, err := d.qualify(tablefq.New(tblName))
	if err != nil {
		return err
	}
	return alterTableAddColumn(ctx, db, tbl, colName, k)
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tblName, oldCol, newCol string) error {
	tbl, err := d.qualify(tablefq.New(tblName))
	if err != nil {
		return err
	}
	return alterTableRenameColumn(ctx, db, tbl, oldCol, newCol)
}

// AlterTableColumnKinds implements driver.SQLDriver.
func (d *driveri) AlterTableColumnKinds(
	ctx context.Context, db sqlz.DB, tblName string, colNames []string, kinds []kind.Kind,
) error {
	tbl, err := d.qualify(tablefq.New(tblName))
	if err != nil {
		return err
	}
	return alterTableColumnKinds(ctx, db, tbl, colNames, kinds)
}

// DBProperties implements driver.SQLDriver. It returns DuckDB's current
// configuration settings as a map, queried from the duckdb_settings()
// table-valued function.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	// duckdb_settings() returns (name VARCHAR, value VARCHAR, description VARCHAR,
	// input_type VARCHAR, scope VARCHAR). The value column can be NULL for some
	// settings.
	const q = `SELECT name, value, input_type FROM duckdb_settings() ORDER BY name`

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	m := make(map[string]any)
	for rows.Next() {
		var (
			name, inputType string
			val             sql.NullString
		)
		if err = rows.Scan(&name, &val, &inputType); err != nil {
			return nil, errw(err)
		}
		m[name] = settingValue(name, inputType, val)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return m, nil
}

func settingValue(name, inputType string, val sql.NullString) any {
	if !val.Valid {
		return nil
	}
	if val.String != "" && location.IsSecretQueryParam(name) {
		return stringz.Redacted
	}
	// A setting such as custom_extension_repository can contain a URL
	// with credentials even when the setting name itself is innocuous.
	if dbprops.IsSecretURL(val.String) {
		return stringz.Redacted
	}
	switch inputType {
	case "BOOLEAN":
		if b, err := strconv.ParseBool(val.String); err == nil {
			return b
		}
	case "TINYINT", "SMALLINT", "INTEGER", "BIGINT", "HUGEINT", "UTINYINT", "USMALLINT", "UINTEGER", "UBIGINT", "UHUGEINT":
		return dbprops.Integer(val.String)
	case "FLOAT", "DOUBLE":
		return dbprops.Float(val.String)
	}
	return val.String
}

// grip is the DuckDB implementation of driver.Grip.
type grip struct {
	closeErr error
	log      *slog.Logger
	db       *sql.DB
	src      *source.Source
	drvr     *driveri
	semver   driver.SemverCache

	// closeOnce guards Close so that subsequent calls are no-op and return
	// the same error. DuckDB takes a process-exclusive lock on the database
	// file; calling Close multiple times can produce file-handle errors on
	// Windows.
	closeOnce sync.Once

	// readOnly is true if DuckDB has the database open read-only.
	readOnly bool
}

var _ driver.Grip = (*grip)(nil)

// DB implements driver.Grip.
func (g *grip) DB(_ context.Context) (*sql.DB, error) {
	return g.db, nil
}

// SQLDriver implements driver.Grip.
func (g *grip) SQLDriver() driver.SQLDriver {
	return g.drvr
}

// Source implements driver.Grip.
func (g *grip) Source() *source.Source {
	return g.src
}

// BackingSource implements driver.Grip.
func (g *grip) BackingSource() (src *source.Source, readOnly bool) {
	return g.src, g.readOnly
}

// QualifyTable implements driver.Grip. In X.TABLE, DuckDB takes X to be a
// database or a schema, whichever exists. If both do, as with schema "sales" in
// sales.duckdb, that's an error. So QualifyTable says which one X is:
//
//   - If X is the catalog override, it adds the default schema.
//   - If X is the schema override, it adds the name of the source's database, but
//     only if a database can have the name X. It can't always do so: DuckDB
//     finds information_schema.tables, but not sales.information_schema.tables.
func (g *grip) QualifyTable(tblName string) tablefq.T {
	tbl := tablefq.T{Catalog: g.src.Catalog, Schema: g.src.Schema, Table: tblName}
	switch {
	case tbl.Catalog == "" && tbl.Schema == "":
	case tbl.Schema == "":
		tbl.Schema = defaultSchema
	case tbl.Catalog == "" && g.drvr.isDatabase(tbl.Schema):
		tbl.Catalog = g.drvr.database
	}
	return tbl
}

// SourceMetadata implements driver.Grip.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool, counts driver.RowCounts,
) (*metadata.Source, error) {
	return getSourceMetadata(ctx, g.src, g.db, noSchema, counts)
}

// DBSemver implements driver.Grip.
func (g *grip) DBSemver(ctx context.Context) (string, error) {
	return g.semver.Get(func() (string, error) { return g.drvr.DBSemver(ctx, g.db) })
}

// TableMetadata implements driver.Grip.
func (g *grip) TableMetadata(ctx context.Context, tblName string, counts driver.RowCounts,
) (*metadata.Table, error) {
	catalog, err := g.drvr.CurrentCatalog(ctx, g.db)
	if err != nil {
		return nil, err
	}
	if g.src.Catalog != "" && !identEqualFold(g.src.Catalog, catalog) {
		// The lookup and its schema mapping assume the source's own
		// database. A query against the source names the catalog override,
		// which can be another database, such as DuckDB's own "system". So
		// report only what the query finds.
		notFound := driver.NewNotExistError(errz.Errorf(
			"table {%s} not found: catalog {%s} isn't the database of %s",
			tblName, g.src.Catalog, g.src.Handle,
		), "")
		return nil, driver.ConfirmNotExist(ctx, g.drvr, g.db, g.QualifyTable(tblName), notFound)
	}

	schemaName, err := g.drvr.lookupSchema(ctx, g.db, g.src.Schema)
	if err != nil {
		return nil, err
	}
	fqName := g.QualifyTable(tblName)
	md, err := getTableMetadata(ctx, g.db, schemaName, tblName, fqName.Render(g.drvr.Dialect().Enquote), counts)
	// The lookup searches only non-internal tables and views, so it misses
	// an internal view such as duckdb_tables, which a query finds.
	return md, driver.ConfirmNotExist(ctx, g.drvr, g.db, fqName, err)
}

// lookupSchema resolves a schema override for both table listings and
// individual table lookups in the source's database.
func (d *driveri) lookupSchema(ctx context.Context, db sqlz.DB, override string) (string, error) {
	if override == "" {
		return d.CurrentSchema(ctx, db)
	}

	// The metadata queries match the schema name exactly, but DuckDB ignores
	// case in an identifier, so find the name as the catalog spells it.
	rows, err := db.QueryContext(ctx,
		`SELECT schema_name FROM duckdb_schemas() WHERE database_name = current_database()`)
	if err != nil {
		return "", errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var match string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return "", errw(err)
		}
		if name == override {
			return name, nil
		}
		if match == "" && identEqualFold(name, override) {
			match = name
		}
	}
	if err = rows.Err(); err != nil {
		return "", errw(err)
	}
	if match == "" {
		// No such schema: the lookup doesn't find the table, and neither
		// does a query.
		return override, nil
	}
	return match, nil
}

// identEqualFold reports whether a and b name the same identifier. DuckDB
// ignores case in an identifier, even a quoted one, but only in ASCII
// letters: unlike strings.EqualFold, "ä" and "Ä" differ.
func identEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// Close implements driver.Grip. Subsequent calls are no-op and return the
// same error.
func (g *grip) Close() error {
	g.closeOnce.Do(func() {
		g.closeErr = errw(g.db.Close())
		if g.closeErr != nil {
			g.log.Error(lgm.CloseDB, lga.Handle, g.src.Handle, lga.Err, g.closeErr)
		} else {
			g.log.Debug(lgm.CloseDB, lga.Handle, g.src.Handle)
		}
	})
	return g.closeErr
}
