// Package oracle implements the sq driver for Oracle Database.
package oracle

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	goora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/configurations"

	"github.com/neilotoole/sq/drivers/internal/dbprops"
	"github.com/neilotoole/sq/drivers/oracle/orshared"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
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

// Provider is the Oracle implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger

	// Scrubber gets the passwords that go-ora reads from a source's location, or from the wallet
	// that it names. It can be nil.
	Scrubber *secret.Scrubber
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.Oracle {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log, scrubber: p.Scrubber}, nil
}

var _ driver.SQLDriver = (*driveri)(nil)

// driveri is the Oracle implementation of driver.Driver.
type driveri struct {
	log      *slog.Logger
	scrubber *secret.Scrubber
}

// ConnParams implements driver.SQLDriver.
// go-ora accepts additional settings as URL query parameters; see:
// https://github.com/sijms/go-ora
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{
		"SSL":                {"false", "true"},
		"ssl":                {"false", "true"},
		"wallet":             nil,
		"TRACE FILE":         nil,
		"CONNECTION TIMEOUT": {"30"},
		"SERVER LOCATION":    {"UTC"},
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.Oracle,
		Schemes: []string{"oracle"},
		Segments: []driver.Segment{
			{Kind: driver.SegCredentials, Optional: true},
			{Kind: driver.SegAuthority},
			{Kind: driver.SegPathName, Optional: true, Placeholder: "service"},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.Oracle,
		Description: "Oracle",
		Doc:         "https://github.com/sijms/go-ora",
		IsSQL:       true,
		DefaultPort: 1521,
	}
}

func classifyFunc(name string, _ int) ast.FuncClass {
	switch name {
	case "ratio_to_report":
		return ast.FuncWindow
	case "listagg", "xmlagg", "json_arrayagg", "json_objectagg", "median", "stddev",
		"stddev_pop", "stddev_samp", "variance", "var_pop", "var_samp":
		return ast.FuncAggregate
	default:
		return dialect.DefaultFuncClass(name)
	}
}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		// go-ora binds float64 as NUMBER, whose exponent can wrap before
		// Oracle gets a chance to convert the value to BINARY_DOUBLE.
		// Bind without a decimal point so NLS_NUMERIC_CHARACTERS cannot
		// change how the session parses either numeric type.
		IngestDecimal: kind.DecimalRange{
			IntegerDigits: 126, FractionalDigits: 130, SignificantDigits: 38, BindAsExponent: true,
		},
		ClassifyFunc:   classifyFunc,
		Type:           drivertype.Oracle,
		Placeholders:   placeholders,
		Enquote:        enquoteOracle,
		ExecModeFor:    dialect.DefaultExecModeFor,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		Joins:          jointype.All(),
		Catalog:        false, // SQL names can't be catalog-qualified; see CurrentCatalog
		// BOOLEAN is emulated as NUMBER(1,0); drivers typically scan as integer.
		IntBool: true,
	}
}

// enquoteOracle wraps an identifier in double quotes and uppercases it.
// Oracle stores quoted identifiers case-sensitively, so we uppercase them
// to match Oracle's convention of uppercase unquoted identifiers.
func enquoteOracle(s string) string {
	return stringz.DoubleQuote(strings.ToUpper(s))
}

// oracleSubstWherePlaceholders maps each "?" in where to Oracle bind names
// :start, :start+1, … for use after SET clause placeholders :1 … :n.
func oracleSubstWherePlaceholders(where string, start int) string {
	var b strings.Builder
	for _, r := range where {
		if r == '?' {
			b.WriteString(":")
			b.WriteString(strconv.Itoa(start))
			start++
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// placeholders generates Oracle-style placeholders: (:1, :2, :3), (:4, :5, :6), ...
func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)

	n := 1
	var sb strings.Builder
	for i := range numRows {
		sb.Reset()
		sb.WriteRune('(')
		for j := 1; j <= numCols; j++ {
			sb.WriteRune(':')
			sb.WriteString(strconv.Itoa(n))
			n++
			if j < numCols {
				sb.WriteString(driver.Comma)
			}
		}
		sb.WriteRune(')')
		rows[i] = sb.String()
	}

	return strings.Join(rows, driver.Comma)
}

// Renderer implements driver.SQLDriver.
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	r.Range = renderRowRange
	r.QueryError = queryError
	r.OmitTableAliasAS = true
	r.PreRender = append(r.PreRender, preRenderOracle)

	const oracleSchemaFrag = `SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')`
	// Oracle's catalog-equivalent is the database name (DB_NAME). In a 12c+
	// multitenant deployment, that's the PDB the session is attached to;
	// in a non-CDB deployment, it's the single database. SYS_CONTEXT returns
	// a typed VARCHAR2, so no CAST is needed (unlike a literal NULL).
	const oracleCatalogFrag = `SYS_CONTEXT('USERENV', 'DB_NAME')`
	r.FunctionOverrides[ast.FuncNameSchema] = render.FuncOverrideString(oracleSchemaFrag)
	r.FunctionOverrides[ast.FuncNameCatalog] = render.FuncOverrideString(oracleCatalogFrag)
	// Oracle returns AVG/SUM as NUMBER(38, 255) (floating-scale,
	// indistinguishable from COUNT at the metadata layer), which classifies as
	// kind.Int, so scanning a fractional value into int64 fails.
	//
	// avg() always yields a fraction and is harmonized to float64 across drivers
	// (issue #594), so it casts to BINARY_DOUBLE. Tradeoff: avg loses precision
	// beyond ~15-17 significant digits.
	r.FunctionOverrides[ast.FuncNameAvg] = render.FuncOverrideCastResult("BINARY_DOUBLE")
	// sum() is harmonized to decimal across drivers (issue #839), so casting it
	// to a float would be a precision regression. The cast to NUMBER with an
	// explicit non-zero scale gives the result column a fixed scale, which
	// refineBareNumberKind classifies as kind.Decimal (not kind.Int), avoiding
	// the int64 scan crash. The value is exact up to AggDecimalScale fractional
	// digits; a sum of values with more decimal places is rounded to that scale.
	r.FunctionOverrides[ast.FuncNameSum] = render.FuncOverrideCastResult(
		fmt.Sprintf("NUMBER(%d, %d)", render.AggDecimalPrecision, render.AggDecimalScale),
	)
	// count(), count_unique(), and rownum() are integer-valued, but Oracle reports
	// their result column as the same floating-scale NUMBER as division and other
	// arithmetic, which refineBareNumberKind now classifies as kind.Decimal to
	// avoid the fractional-value scan crash (issue #844). Without intervention
	// these would surface as a decimal string ("200") instead of an integer. Pin
	// them to kind.Int so they scan as int64 and stay numbers, matching every
	// other driver. RecordMeta applies these hints via its kindHints parameter.
	r.FunctionResultKinds[ast.FuncNameCount] = kind.Int
	r.FunctionResultKinds[ast.FuncNameCountUnique] = kind.Int
	r.FunctionResultKinds[ast.FuncNameRowNum] = kind.Int
	r.BitwiseNot = renderBitwiseNot
	// Oracle before 23ai has no boolean type, so NOT applies only to a predicate.
	r.LogicalNot = render.LogicalNotValueEqualsZero
	return r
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
		return nil, err
	}

	g := &grip{log: d.log, db: db, src: src, drvr: d}
	g.semver.Prime(ver)
	return g, nil
}

// knownParseErrors has the text of go-ora's errors for a location, or for its wallet, that never
// quote the location, and that say more than the name of the param.
var knownParseErrors = []string{
	"LOB FETCH value should be either INLINE/PRE (default) or STREAM/POST",
	"RC2 Wallet decryption is not supported",
	"TCPS: Invalid SSL Wallet (Magic)",
	"TIMEOUT value must be an integer",
	"empty SID and service name",
	"empty connection servers",
	"invalid Wallet header",
	"invalid Wallet header version",
	"no address passed in connection string",
	"starting from v2.7.0 this feature (FAILOVER) is not supported and the driver use database/sql package fail over",
	"starting from v2.7.0 this feature (RETRY TIME) is not supported and the driver use database/sql package fail over",
	"wallet data too small",
	"you should specify server/service if you will use wallet",
}

// connInput returns the DSN that doOpen passes to go-ora, and the config that go-ora reads from it.
func connInput(src *source.Source) (string, *configurations.ConnectionConfig, error) {
	dsn, cfg, err := parseLocation(src.Location.Reveal())
	if err != nil {
		accepts := func(text string) bool {
			_, _, parseErr := parseLocation(text)
			return parseErr == nil
		}
		return "", nil, driver.LocationError(src, err, accepts, knownParseErrors...)
	}
	return dsn, cfg, nil
}

// parseLocation implements connInput for loc, the text of a location. The error can quote loc.
func parseLocation(loc string) (string, *configurations.ConnectionConfig, error) {
	dsn, err := dsnFromLocation(loc)
	if err != nil {
		return "", nil, err
	}
	cfg, err := goora.ParseConfig(dsn)
	if err != nil {
		return "", nil, errz.Err(err)
	}
	return dsn, cfg, nil
}

// registerPasswords adds the passwords in cfg, which can be from a wallet, to d's scrubber.
func (d *driveri) registerPasswords(cfg *configurations.ConnectionConfig) {
	names := []string{string(drivertype.Oracle), cfg.UserID, cfg.ServiceName, cfg.SID}
	for _, server := range cfg.Servers {
		names = append(names, server.Addr)
	}
	d.scrubber.AddExcept(names, cfg.Password, cfg.OSPassword)
}

// doOpen opens a connection to the Oracle database. If src has a schema
// override, it's the current schema of every connection, as on Postgres and
// MySQL: see schemaConnector.
func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	ctx = options.NewContext(ctx, src.Options)

	dsn, cfg, err := connInput(src)
	if err != nil {
		return nil, err
	}
	d.registerPasswords(cfg)

	var connector sqldriver.Connector = &goConnector{dsn: dsn}
	if src.Schema != "" {
		connector = &schemaConnector{goConnector: goConnector{dsn: dsn}, schema: src.Schema}
	}
	db := sql.OpenDB(connector)
	driver.ConfigureDB(ctx, db, src.Options)

	return db, nil
}

// dsnFromLocation returns the go-ora DSN for a source location. Each is a URL
// such as:
//
//	oracle://user:password@host:1521/service_name
//
// The DSN sets go-ora's SERVER LOCATION option to UTC, unless loc already sets
// that option. DATE and TIMESTAMP values have no time zone, and go-ora returns
// them in the SERVER LOCATION zone, keeping the clock time. Without the option,
// go-ora uses the server's current UTC offset, so converting a value to UTC
// would shift its clock time. TIMESTAMP WITH TIME ZONE and TIMESTAMP WITH LOCAL
// TIME ZONE values aren't affected by the option.
//
// It returns an error if loc sets the option to something that isn't a time zone
// name. go-ora ignores such a value, and uses the server's offset. The error can quote loc.
func dsnFromLocation(loc string) (string, error) {
	const param = "SERVER LOCATION"

	u, err := url.Parse(loc)
	if err != nil {
		// go-ora gives the error for this, when it parses the DSN.
		return loc, nil //nolint:nilerr
	}

	q, isSet := u.Query(), false
	for key, vals := range q {
		// As go-ora does, compare the key in upper case, use only the first
		// value, and treat an empty value as unset. This isn't
		// strings.EqualFold, which differs from go-ora for some non-ASCII keys.
		if strings.ToUpper(key) != param {
			continue
		}
		if vals[0] == "" {
			delete(q, key)
			continue
		}
		if _, err = time.LoadLocation(vals[0]); err != nil {
			return "", errz.Wrapf(err, "oracle: invalid location param {%s}", param)
		}
		isSet = true
	}
	if isSet {
		return loc, nil
	}

	q.Set(param, "UTC")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != drivertype.Oracle {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", drivertype.Oracle, src.Type())
	}
	return src, nil
}

// Ping implements driver.Driver.
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer db.Close()

	return errw(db.PingContext(ctx))
}

// CurrentSchema implements driver.SQLDriver.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	var name string
	err := db.QueryRowContext(ctx,
		"SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL").Scan(&name)
	return name, errw(err)
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	const query = `SELECT username
FROM all_users
WHERE username NOT IN ('SYS', 'SYSTEM', 'OUTLN', 'DBSNMP', 'APPQOSSYS',
                       'WMSYS', 'EXFSYS', 'CTXSYS', 'XDB', 'ANONYMOUS',
                       'ORACLE_OCM', 'MDSYS', 'OLAPSYS', 'ORDDATA', 'ORDSYS')
ORDER BY username`

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer rows.Close()

	var schemas []string
	for rows.Next() {
		var schema string
		if err = rows.Scan(&schema); err != nil {
			return nil, errw(err)
		}
		schemas = append(schemas, schema)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return schemas, nil
}

// selectCatalog returns the catalog: the database name, which is the PDB name
// in a multitenant deployment. The session can't address any other catalog,
// so it's the only one sq reports. See also the catalog() override in
// [driveri.Renderer], and getSourceMetadata.
const selectCatalog = `SELECT SYS_CONTEXT('USERENV', 'DB_NAME') FROM DUAL`

// CurrentCatalog implements driver.SQLDriver. It returns the database name
// (DB_NAME).
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	var catalog string
	if err := db.QueryRowContext(ctx, selectCatalog).Scan(&catalog); err != nil {
		return "", errw(err)
	}
	return catalog, nil
}

// ListCatalogs implements driver.SQLDriver. The only catalog is the current
// one; see CurrentCatalog.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	catalog, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	return []string{catalog}, nil
}

// CreateSchema implements driver.SQLDriver.
// In Oracle, schemas are tied to users. Use CREATE USER instead.
func (d *driveri) CreateSchema(_ context.Context, _ sqlz.DB, _ string) error {
	return errz.New("Oracle does not support CREATE SCHEMA; use CREATE USER instead")
}

// DropSchema implements driver.SQLDriver.
// In Oracle, schemas are tied to users. Use DROP USER instead.
func (d *driveri) DropSchema(_ context.Context, _ sqlz.DB, _ string) error {
	return errz.New("Oracle does not support DROP SCHEMA; use DROP USER instead")
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	const query = `SELECT COUNT(*) FROM all_users WHERE username = :1`

	var count int
	err := db.QueryRowContext(ctx, query, strings.ToUpper(schma)).Scan(&count)
	if err != nil {
		return false, errw(err)
	}

	return count > 0, nil
}

// CatalogExists implements driver.SQLDriver. The only catalog is the current
// one; see CurrentCatalog. The comparison is case-insensitive, matching
// SchemaExists.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}
	current, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(catalog, current), nil
}

// TableExists implements driver.SQLDriver. It looks in the current schema,
// which isn't the login's own if the source has a schema override.
//
// A synonym in that schema counts, because rows can be inserted through it, and
// a table can't be created with its name. ALL_OBJECTS doesn't list a synonym in
// another user's schema, but ALL_SYNONYMS does if the login can use the object
// it refers to. A public synonym doesn't count: it isn't in the schema, which
// can have a table of the same name.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	const query = `SELECT
  (SELECT COUNT(*) FROM all_objects
    WHERE owner = SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')
      AND object_name = :1
      AND object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW'))
  + (SELECT COUNT(*) FROM all_synonyms
    WHERE owner = SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')
      AND synonym_name = :2)
FROM dual`

	var count int
	name := strings.ToUpper(tbl)
	err := db.QueryRowContext(ctx, query, name, name).Scan(&count)
	if err != nil {
		return false, errw(err)
	}

	return count > 0, nil
}

// A materialized view's container also appears in ALL_TABLES. Exclude
// the container so both listings and source metadata report the view once.
const (
	queryTables = `SELECT t.table_name FROM all_tables t
WHERE t.owner = :1 AND t.temporary = 'N'
  AND NOT EXISTS (
    SELECT 1 FROM all_mviews m
    WHERE m.owner = t.owner AND m.mview_name = t.table_name
  )
ORDER BY t.table_name`
	queryMViews = `SELECT mview_name FROM all_mviews WHERE owner = :1 ORDER BY mview_name`
	queryViews  = `SELECT view_name FROM all_views WHERE owner = :1 ORDER BY view_name`
)

// ListTableNames implements driver.SQLDriver.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error) {
	names := []string{}
	if !tables && !views {
		return names, nil
	}

	owner := strings.ToUpper(schma)
	if owner == "" {
		var err error
		owner, err = d.CurrentSchema(ctx, db)
		if err != nil {
			return nil, err
		}
	}

	var queries []string
	if tables {
		queries = append(queries, queryTables, queryMViews)
	}
	if views {
		queries = append(queries, queryViews)
	}
	for _, query := range queries {
		objects, err := queryOracleObjectNames(ctx, db, owner, query)
		if err != nil {
			return nil, err
		}
		names = append(names, objects...)
	}

	sort.Strings(names)
	return names, nil
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	tblName := stringz.DoubleQuote(strings.ToUpper(tbl.Table))

	stmt := fmt.Sprintf("DROP TABLE %s CASCADE CONSTRAINTS", tblName)
	_, err := db.ExecContext(ctx, stmt)
	if err != nil {
		if ifExists && isErrTableNotExist(err) {
			return nil
		}
		return errw(err)
	}
	return nil
}

// Truncate implements driver.SQLDriver.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, reset bool) (int64, error) {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, errw(err)
	}
	defer db.Close()

	// Get row count before truncate
	var affected int64
	tblName := stringz.DoubleQuote(strings.ToUpper(tbl))
	err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tblName).Scan(&affected)
	if err != nil {
		return 0, errw(err)
	}

	// reset maps to DROP STORAGE vs REUSE STORAGE. Oracle does not reset
	// sequences via TRUNCATE; callers should not assume identity reseed.
	truncateQuery := "TRUNCATE TABLE " + tblName //nolint:gosec // G202: tblName is double-quoted
	if reset {
		truncateQuery += " DROP STORAGE"
	} else {
		truncateQuery += " REUSE STORAGE"
	}

	_, err = db.ExecContext(ctx, truncateQuery)
	if err != nil {
		return 0, errw(err)
	}

	return affected, nil
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := fmt.Sprintf(`ALTER TABLE "%s" ADD "%s" %s`,
		strings.ToUpper(tbl), strings.ToUpper(col), dbTypeNameFromKind(knd))
	_, err := db.ExecContext(ctx, q)
	return errw(err)
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	q := fmt.Sprintf(`ALTER TABLE "%s" RENAME TO "%s"`, strings.ToUpper(tbl), strings.ToUpper(newName))
	_, err := db.ExecContext(ctx, q)
	return errw(err)
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string,
) error {
	q := fmt.Sprintf(`ALTER TABLE "%s" RENAME COLUMN "%s" TO "%s"`,
		strings.ToUpper(tbl), strings.ToUpper(col), strings.ToUpper(newName))
	_, err := db.ExecContext(ctx, q)
	return errw(err)
}

// AlterTableColumnKinds implements driver.SQLDriver.
func (d *driveri) AlterTableColumnKinds(_ context.Context, _ sqlz.DB, _ string, _ []string, _ []kind.Kind) error {
	return errz.New("AlterTableColumnKinds: not implemented")
}

// CopyTable implements driver.SQLDriver.
func (d *driveri) CopyTable(
	ctx context.Context, db sqlz.DB, fromTable, toTable tablefq.T, copyData bool,
) (int64, error) {
	fromTblName := stringz.DoubleQuote(strings.ToUpper(fromTable.Table))
	toTblName := stringz.DoubleQuote(strings.ToUpper(toTable.Table))

	var stmt string
	if copyData {
		stmt = fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM %s", toTblName, fromTblName)
	} else {
		stmt = fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM %s WHERE 1=0", toTblName, fromTblName)
	}

	result, err := db.ExecContext(ctx, stmt)
	if err != nil {
		return 0, errw(err)
	}

	if !copyData {
		return 0, nil
	}

	affected, err := result.RowsAffected()
	return affected, errw(err)
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(
	ctx context.Context, db sqlz.DB, tblName string, colNames []string,
) ([]*sql.ColumnType, error) {
	// If colNames is empty, get all columns
	if len(colNames) == 0 {
		var err error
		colNames, err = d.getTableColumnNames(ctx, db, tblName)
		if err != nil {
			return nil, err
		}
	}

	enquote := d.Dialect().Enquote

	// Build column list for SELECT
	colsClause := make([]string, len(colNames))
	for i, colName := range colNames {
		colsClause[i] = enquote(colName)
	}

	// Use a subquery to get column types from an empty result set
	query := fmt.Sprintf("SELECT %s FROM %s WHERE 1=0",
		strings.Join(colsClause, ", "),
		enquote(tblName))

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer rows.Close()

	colTypes, err := rows.ColumnTypes()
	return colTypes, errw(err)
}

// getTableColumnNames returns the column names for a table in the current
// schema.
func (d *driveri) getTableColumnNames(ctx context.Context, db sqlz.DB, tblName string) ([]string, error) {
	const query = `SELECT column_name
FROM all_tab_columns
WHERE owner = SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') AND table_name = :1
ORDER BY column_id`

	rows, err := db.QueryContext(ctx, query, strings.ToUpper(tblName))
	if err != nil {
		return nil, errw(err)
	}
	defer rows.Close()

	var colNames []string
	for rows.Next() {
		var colName string
		if err = rows.Scan(&colName); err != nil {
			return nil, errw(err)
		}
		colNames = append(colNames, colName)
	}

	return colNames, errw(rows.Err())
}

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(
	ctx context.Context, colTypes []*sql.ColumnType, kindHints map[int]kind.Kind,
) (record.Meta, driver.NewRecordFunc, error) {
	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))

	// kindHints carries forced result-column kinds recorded during rendering,
	// e.g. count() and rownum() pinned to kind.Int. Oracle reports their result
	// column as a floating-scale NUMBER that refineBareNumberKind classifies as
	// kind.Decimal (to avoid the fractional-value scan crash, issue #844), so
	// without a hint these integer-valued functions would surface as decimal.
	for i, colType := range colTypes {
		knd := kindFromDBTypeName(d.log, colType.Name(), colType.DatabaseTypeName())
		// Refine bare NUMBER using precision/scale from the column type metadata.
		// The wire driver may return "NUMBER" (without precision) from
		// DatabaseTypeName(), so DecimalSize() distinguishes integer-range columns.
		if colType.DatabaseTypeName() == "NUMBER" && knd == kind.Decimal {
			knd = refineBareNumberKind(colType.DecimalSize())
		}
		if hint, ok := kindHints[i]; ok {
			// Force the renderer-pinned kind; setScanType derives the scan
			// target from it, so kind.Int yields an int64 scan.
			knd = hint
		}
		colTypeData := record.NewColumnTypeData(colType, knd)
		d.setScanType(colTypeData, knd)
		sColTypeData[i] = colTypeData
		ogColNames[i] = colTypeData.Name
	}

	mungedColNames, err := driver.MungeResultColNames(ctx, ogColNames)
	if err != nil {
		return nil, nil, err
	}

	recMeta := make(record.Meta, len(colTypes))
	for i := range sColTypeData {
		recMeta[i] = record.NewFieldMeta(sColTypeData[i], mungedColNames[i])
	}

	mungeFn := func(row []any) (record.Record, error) {
		// Oracle doesn't need special munging, so we use default munging.
		rec, skipped := driver.NewRecordFromScanRow(recMeta, row, nil)
		if len(skipped) > 0 {
			var skippedDetails []string
			for _, skip := range skipped {
				meta := recMeta[skip]
				skippedDetails = append(skippedDetails,
					fmt.Sprintf("[%d] %s: db(%s) --> kind(%s) --> scan(%s)",
						skip, meta.Name(), meta.DatabaseTypeName(), meta.Kind(), meta.ScanType()))
			}
			return nil, errz.Errorf("expected zero skipped cols but have %d:\n  %s",
				len(skipped), strings.Join(skippedDetails, "\n  "))
		}
		return rec, nil
	}

	return recMeta, mungeFn, nil
}

// setScanType sets the appropriate scan type for Oracle column types.
func (d *driveri) setScanType(colTypeData *record.ColumnTypeData, knd kind.Kind) {
	// For nullable columns, use nullable scan types
	switch knd {
	case kind.Null, kind.Text, kind.Unknown, kind.UUID:
		colTypeData.ScanType = sqlz.RTypeNullString
	case kind.Int:
		colTypeData.ScanType = sqlz.RTypeNullInt64
	case kind.Float:
		colTypeData.ScanType = sqlz.RTypeNullFloat64
	case kind.Decimal:
		colTypeData.ScanType = sqlz.RTypeNullDecimal
	case kind.Bool:
		// Oracle BOOLEAN is NUMBER(1,0)
		colTypeData.ScanType = sqlz.RTypeNullInt64
	case kind.Datetime, kind.Date, kind.Time:
		colTypeData.ScanType = sqlz.RTypeNullTime
	case kind.Bytes:
		colTypeData.ScanType = sqlz.RTypeBytes
	}
}

// getTableRecordMeta returns the record metadata for the specified columns of a table.
func (d *driveri) getTableRecordMeta(ctx context.Context, db sqlz.DB, tblName string, colNames []string) (
	record.Meta, error,
) {
	colTypes, err := d.TableColumnTypes(ctx, db, tblName, colNames)
	if err != nil {
		return nil, err
	}

	recMeta, _, err := d.RecordMeta(ctx, colTypes, nil)
	return recMeta, err
}

// newStmtExecFunc returns a StmtExecFunc that wraps stmt.ExecContext.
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

// PrepareInsertStmt implements driver.SQLDriver.
//
// The prepared statement always inserts a single row, because Oracle before
// 23ai rejects a multi-row VALUES list. The returned execer inserts rows with
// array binding (see arrayBinder), and its Exec takes the rows' values back to
// back, as for any other driver. numRows, the number of rows per Exec, must
// be positive but is otherwise not needed.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	if numRows <= 0 {
		return nil, errz.Errorf("numRows must be a positive integer but got %d", numRows)
	}

	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	query, err := driver.InsertSQL(d, tablefq.New(destTbl), destColsMeta.Names(), 1)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	binder := &arrayBinder{db: db, stmt: stmt, query: query, numCols: len(destColsMeta)}
	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, nil),
		binder.exec, destColsMeta)
	return execer, nil
}

// NewBatchInsert implements driver.SQLDriver.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	return driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
}

// PrepareUpdateStmt implements driver.SQLDriver.
func (d *driveri) PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	where string,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	// Build UPDATE statement
	enquote := d.Dialect().Enquote
	destTblQuoted := enquote(destTbl)

	setClause := make([]string, len(destColNames))
	for i, colName := range destColNames {
		setClause[i] = fmt.Sprintf("%s = :%d", enquote(colName), i+1)
	}

	query := fmt.Sprintf("UPDATE %s SET %s", destTblQuoted, strings.Join(setClause, ", "))
	if where != "" {
		whereSQL := oracleSubstWherePlaceholders(where, len(destColNames)+1)
		query += " WHERE " + whereSQL
	}

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, nil),
		newStmtExecFunc(stmt), destColsMeta)
	return execer, nil
}

// DBProperties implements driver.SQLDriver. A login without access to
// V$PARAMETER gets basic database, schema, and version properties.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return dbPropertiesWith(ctx, db, getParamProperties, getFallbackDBProperties)
}

func dbPropertiesWith(ctx context.Context, db sqlz.DB,
	read, fallback func(context.Context, sqlz.DB) (map[string]any, error),
) (map[string]any, error) {
	props, err := read(ctx, db)
	if isErrTableNotExist(err) || hasErrCode(err, orshared.ErrCodeInsufficientPrivileges) {
		lg.FromContext(ctx).Debug("Cannot read V$PARAMETER, using session properties", lga.Err, err)
		return fallback(ctx, db)
	}
	return props, err
}

func getParamProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	rows, err := db.QueryContext(ctx, "SELECT name, value, type FROM V$PARAMETER ORDER BY name")
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	props := make(map[string]any)
	for rows.Next() {
		var (
			name  string
			typ   int64
			value sql.NullString
		)
		if err = rows.Scan(&name, &value, &typ); err != nil {
			return nil, errw(err)
		}
		props[name] = convertParam(typ, value)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return props, nil
}

func convertParam(typ int64, value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	switch typ {
	case 1: // Boolean.
		if b, err := strconv.ParseBool(value.String); err == nil {
			return b
		}
	case 3, 6: // Integer and big integer.
		return dbprops.Integer(value.String)
	}
	return value.String
}

func getFallbackDBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	props := make(map[string]any)

	const baseQuery = `SELECT
    (SELECT SYS_CONTEXT('USERENV', 'DB_NAME') FROM DUAL) AS db_name,
    (SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL) AS current_schema
FROM DUAL`

	var dbName, currentSchema string
	if err := db.QueryRowContext(ctx, baseQuery).Scan(&dbName, &currentSchema); err != nil {
		return nil, errw(err)
	}

	props["db_name"] = dbName
	props["current_schema"] = currentSchema

	var version string
	if err := db.QueryRowContext(ctx,
		`SELECT version FROM v$instance WHERE ROWNUM = 1`).Scan(&version); err == nil {
		props["version"] = version
	} else if err := db.QueryRowContext(ctx,
		`SELECT BANNER FROM v$version WHERE ROWNUM = 1`).Scan(&version); err == nil {
		props["version"] = version
	}

	return props, nil
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	// For Oracle, schemas are users, so this is similar to ListSchemas
	// but returns metadata.Schema objects. Every schema belongs to the
	// current catalog (DB_NAME).
	schemaNames, err := d.ListSchemas(ctx, db)
	if err != nil {
		return nil, err
	}

	catalog, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}

	schemas := make([]*metadata.Schema, len(schemaNames))
	for i, name := range schemaNames {
		schemas[i] = &metadata.Schema{
			Name:    name,
			Catalog: catalog,
		}
	}

	return schemas, nil
}
