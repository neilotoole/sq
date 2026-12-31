// Package sqlserver implements the sq driver for SQL Server.
package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/shutdown"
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

var _ driver.Provider = (*Provider)(nil)

// Provider is the SQL Server implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger

	// Scrubber gets the password that the library reads from a source's location. It can be nil.
	Scrubber *secret.Scrubber

	// Shutdown gives the driver time to wait for the outcome of a write that was canceled. It can
	// be nil.
	Shutdown *shutdown.Grace
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.MSSQL {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log, scrubber: p.Scrubber, shutdown: p.Shutdown}, nil
}

var _ driver.SQLDriver = (*driveri)(nil)

// driveri is the SQL Server implementation of driver.Driver.
type driveri struct {
	log      *slog.Logger
	scrubber *secret.Scrubber
	shutdown *shutdown.Grace

	// schema is the schema override of the source that the driver was opened
	// for, or empty. SQL Server can't change a session's default schema, so
	// statements must name the schema: see qualify. It's set only on the driver
	// that a grip returns, not on the one that Provider returns.
	schema string

	// cancelLimit overrides defaultCancelLimit, if it's not zero. Only tests set it.
	cancelLimit time.Duration
}

// withSchema returns a driver like d, but with schma, which may be empty, as its
// schema override.
func (d *driveri) withSchema(schma string) *driveri {
	if schma == d.schema {
		return d
	}
	d2 := *d
	d2.schema = schma
	return &d2
}

// qualify returns tbl with d's schema override, if tbl has no schema and d has
// an override. Otherwise it returns tbl unchanged, and SQL Server looks for an
// unqualified name in the user's default schema, and then in dbo.
func (d *driveri) qualify(tbl tablefq.T) tablefq.T {
	if tbl.Schema == "" {
		tbl.Schema = d.schema
	}
	return tbl
}

// ConnParams implements driver.SQLDriver.
func (d *driveri) ConnParams() map[string][]string {
	// https://github.com/microsoft/go-mssqldb#connection-parameters-and-dsn.
	return map[string][]string{
		"ApplicationIntent":      {"ReadOnly"},
		"ServerSPN":              nil,
		"TrustServerCertificate": {"false", "true"},
		"Workstation ID":         nil,
		"app name":               {"sq"},
		"certificate":            nil,
		"connection timeout":     {"0"},
		"database":               nil,
		"dial timeout":           {"0"},
		"encrypt":                {"disable", "false", "true"},
		"failoverpartner":        nil,
		"failoverport":           {"1433"},
		"hostNameInCertificate":  nil,
		"keepAlive":              {"0", "30"},
		"log":                    {"0", "1", "2", "4", "8", "16", "32", "64", "128", "255"},
		"packet size":            {"512", "4096", "16383", "32767"},
		"protocol":               nil,
		"tlsmin":                 {"1.0", "1.1", "1.2", "1.3"},
		"user id":                nil,
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.MSSQL,
		Schemes: []string{"sqlserver"},
		Segments: []driver.Segment{
			{Kind: driver.SegCredentials, Optional: true},
			{Kind: driver.SegAuthority},
			{Kind: driver.SegPathName, Optional: true, Placeholder: "instance"},
			{Kind: driver.SegConnParams, Optional: true, LeadingKey: "database"},
		},
	}
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// DriverMetadata implements driver.SQLDriver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.MSSQL,
		Description: "Microsoft SQL Server",
		Doc:         "https://github.com/microsoft/go-mssqldb",
		IsSQL:       true,
		DefaultPort: 1433,
	}
}

func classifyFunc(name string, _ int) ast.FuncClass {
	switch name {
	case "count_big", "string_agg", "checksum_agg", "stdev", "stdevp", "var", "varp",
		"grouping", "grouping_id":
		return ast.FuncAggregate
	default:
		return dialect.DefaultFuncClass(name)
	}
}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		IngestDecimal:  kind.DecimalRange{IntegerDigits: 18},
		ClassifyFunc:   classifyFunc,
		Type:           drivertype.MSSQL,
		Placeholders:   placeholders,
		Enquote:        stringz.DoubleQuote,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    dialect.DefaultExecModeFor,
		// T-SQL doesn't require a semicolon between statements, so a SELECT or
		// EXEC can be the start of another statement in the batch.
		RowKeywords: []string{"OUTPUT", "SELECT", "EXEC", "EXECUTE"},
		Joins:       jointype.All(),
		Catalog:     true,
	}
}

func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)

	n := 1
	var sb strings.Builder
	for i := range numRows {
		sb.Reset()
		sb.WriteRune('(')
		for j := 1; j <= numCols; j++ {
			sb.WriteString("@p")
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

	// Custom functions for SQLServer-specific stuff.
	r.Range = renderRange
	r.PredicateValue = renderPredicateValue
	r.ValueCondition = renderValueCondition
	r.PreRender = append(r.PreRender, preRender)

	r.FunctionNames[ast.FuncNameSchema] = "SCHEMA_NAME"
	r.FunctionOverrides[ast.FuncNameSchema] = renderFuncSchema
	r.FunctionNames[ast.FuncNameCatalog] = "DB_NAME"
	// SQL Server computes AVG over an integer column using integer division,
	// truncating the fractional part (e.g. the average of 1..200 returns 100,
	// not 100.5). Cast the operand, not the result: CAST(AVG(col) AS FLOAT)
	// still truncates because AVG has already returned an int. See issue #594.
	r.FunctionOverrides[ast.FuncNameAvg] = render.FuncOverrideCastOperand("FLOAT")
	// sum() is harmonized to decimal across drivers (issue #839). SQL Server's
	// SUM(int) returns int and overflows at the int range, so cast the operand
	// (not the result): summing CAST(col AS DECIMAL) widens the accumulator
	// before it can overflow, whereas CAST(SUM(col) AS DECIMAL) overflows first.
	// The non-zero scale also pins the result to decimal; trailing zeros from the
	// fixed scale are trimmed by stringz.FormatDecimal at render time. Because the
	// operand (not the result) is cast, a column with more than AggDecimalScale
	// fractional digits is rounded per row before summing, unlike the result-cast
	// dialects which round the final sum.
	r.FunctionOverrides[ast.FuncNameSum] = render.FuncOverrideCastOperand(
		fmt.Sprintf("DECIMAL(%d, %d)", render.AggDecimalPrecision, render.AggDecimalScale),
	)
	r.FunctionOverrides[ast.FuncNameRowNum] = renderFuncRowNum
	r.FunctionOverrides[ast.FuncNameContains] = renderFuncContainsCollate
	r.FunctionOverrides[ast.FuncNameStartsWith] = renderFuncStartsWithCollate
	r.FunctionOverrides[ast.FuncNameEndsWith] = renderFuncEndsWithCollate
	r.FunctionOverrides[ast.FuncNameIContains] = renderFuncIContainsCollate
	r.FunctionOverrides[ast.FuncNameIStartsWith] = renderFuncIStartsWithCollate
	r.FunctionOverrides[ast.FuncNameIEndsWith] = renderFuncIEndsWithCollate
	r.FunctionOverrides[ast.FuncNameLike] = renderFuncLikeCollate
	r.FunctionOverrides[ast.FuncNameILike] = renderFuncILikeCollate

	defaultLiteralFn := r.Literal
	r.Literal = func(rc *render.Context, lit *ast.LiteralNode) (string, error) {
		// SQLServer doesn't like "true" or "false" for boolean literals.
		// We need to use 0 and 1.
		if lit.LiteralType() == ast.LiteralBool {
			if lit.Text() == "true" {
				return "1", nil
			}
			return "0", nil
		}
		return defaultLiteralFn(rc, lit)
	}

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

	g := &grip{log: d.log, db: db, src: src, drvr: d.withSchema(src.Schema)}
	g.semver.Prime(ver)
	return g, nil
}

// connInput returns the connection string that doOpen passes to go-mssqldb, and the config that
// go-mssqldb reads from src's location.
func connInput(ctx context.Context, src *source.Source) (string, msdsn.Config, error) {
	connStr, cfg, err := connString(src, src.Location.Reveal())
	if err != nil {
		return "", cfg, locationError(src, err)
	}
	if src.Catalog != "" {
		lg.FromContext(ctx).Debug(
			"Using catalog as database in connection string",
			lga.Src, src,
			lga.Catalog, src.Catalog,
			lga.Conn, location.ParseLiteral(drivertype.MSSQL, connStr).Display(),
		)
	}
	return connStr, cfg, nil
}

// connString returns the connection string for loc, which is the text of src's location or like it,
// and the config that go-mssqldb reads from loc. The error can quote loc.
func connString(src *source.Source, loc string) (connStr string, cfg msdsn.Config, err error) {
	defer func() {
		// Config.URL panics for "server=np:db;protocol=tcp".
		if r := recover(); r != nil {
			err = errz.Errorf("go-mssqldb: %v", r)
		}
	}()

	if cfg, err = msdsn.Parse(loc); err != nil {
		return "", cfg, errz.Err(err)
	}
	connCfg := cfg
	if src.Catalog != "" {
		connCfg.Database = src.Catalog
	}
	connCfg.DialTimeout = driver.OptConnOpenTimeout.Get(src.Options)
	return connCfg.URL().String(), cfg, nil
}

// locationError returns the error for src if go-mssqldb can't parse its location, or the
// connection string for it. Arg err is go-mssqldb's error.
func locationError(src *source.Source, err error) error {
	// msdsn.Parse also reads this envar, and rejects every location if its value is bad.
	const epaEnvar = "MSSQL_USE_EPA"
	if os.Getenv(epaEnvar) != "" {
		if _, epaErr := msdsn.Parse("sqlserver://localhost"); epaErr != nil {
			return errz.Errorf("invalid value of envar %s", epaEnvar)
		}
	}

	accepts := func(text string) bool {
		connStr, _, parseErr := connString(src, text)
		if parseErr == nil {
			_, parseErr = msdsn.Parse(connStr) // As mssql.NewConnector does.
		}
		return parseErr == nil
	}
	return driver.LocationError(src, err, accepts,
		"cannot specify both 'certificate' and 'serverCertificate' parameters",
		"cannot specify both 'serverCertificate' and 'hostnameincertificate' parameters",
		"database must be specified when ApplicationIntent is ReadOnly",
		"failed to setup TLS: failed to decode PEM certificate",
	)
}

func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	connStr, cfg, err := connInput(ctx, src)
	if err != nil {
		return nil, err
	}
	d.scrubber.AddExcept(
		[]string{string(drivertype.MSSQL), cfg.User, cfg.Host, cfg.Instance, cfg.Database, src.Catalog},
		cfg.Password, cfg.ChangePassword,
	)

	impl, err := mssql.NewConnector(connStr)
	if err != nil {
		return nil, locationError(src, err)
	}

	db := sql.OpenDB(&connector{
		Connector:   impl,
		log:         d.log,
		grace:       d.shutdown,
		keepAlive:   cfg.KeepAlive,
		cancelLimit: d.cancelLimit,
	})
	driver.ConfigureDB(ctx, db, src.Options)
	return db, nil
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != drivertype.MSSQL {
		return nil, errz.Errorf("expected driver type %q but got %q", drivertype.MSSQL, src.Type())
	}
	return src, nil
}

// Ping implements driver.Driver.
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	err = db.PingContext(ctx)
	return errz.Wrapf(errw(err), "ping %s", src.Handle)
}

// DBProperties implements driver.SQLDriver.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return getDBProperties(ctx, db)
}

// Truncate implements driver.Driver. Due to a quirk of SQL Server, the
// operation is implemented in two statements. First "DELETE FROM tbl" to
// delete all rows. Then, if reset is true, the table sequence counter
// is reset via RESEED.
//
// It's an error if tbl is a view, or a synonym for one. SQL Server would delete
// the rows of the table that the view reads, but can't RESEED through a view.
//
//nolint:lll
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, reset bool,
) (affected int64, err error) {
	// https://docs.microsoft.com/en-us/sql/t-sql/statements/truncate-table-transact-sql?view=sql-server-ver15

	// When there are foreign key constraints on mssql tables,
	// it's not possible to TRUNCATE the table. An alternative is
	// to delete all rows and reseed the identity column.
	//
	//  DELETE FROM "table1"; DBCC CHECKIDENT ('table1', RESEED, 1);
	//
	// See: https://stackoverflow.com/questions/253849/cannot-truncate-table-because-it-is-being-referenced-by-a-foreign-key-constraint

	db, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, errw(err)
	}
	defer lg.WarnIfFuncError(d.log, lgm.CloseDB, db.Close)

	// Use src's override rather than d's: d may be Provider's driver, or that of
	// another source.
	tblName := d.withSchema(src.Schema).qualify(tablefq.New(tbl))

	// Look up the table before deleting, so that nothing is deleted if the lookup
	// fails, or if it's a view.
	baseName, err := baseTableName(ctx, db, tblName)
	if err != nil {
		return 0, errz.Wrapf(err, "truncate: deleted no rows from %q", tbl)
	}
	if isView(ctx, db, baseName) {
		if baseName != tblName.Render(bracketQuote) {
			return 0, errz.Errorf("truncate: %q is a synonym for a view, not a table", tbl)
		}
		return 0, errz.Errorf("truncate: %q is a view, not a table", tbl)
	}

	affected, err = sqlz.ExecAffected(ctx, db, `DELETE FROM `+tblfmt(tblName))
	if err != nil {
		return affected, errz.Wrapf(errw(err), "truncate: failed to delete from %q", tbl)
	}

	if reset {
		// DBCC CHECKIDENT parses the table name out of a string literal (as a
		// possibly-multipart name), so it gets the same bracket-then-single
		// quoting as sp_spaceused: bracket-quote so a name with a '.' resolves
		// as one identifier (matching the DELETE above), then single-quote the
		// literal. Raw single-quoting diverged from the DELETE for such names.
		//
		// The rows are gone, so finish the job, even if ctx is canceled meanwhile.
		resetCtx, stop := d.shutdown.Extend(ctx, resetCancelLimit, "Waiting for SQL Server to reset the identity column")
		_, err = db.ExecContext(resetCtx, `DBCC CHECKIDENT (`+nstring(baseName)+`, RESEED, 1)`)
		stop()
		if err != nil {
			if hasErrCode(err, errNoIdentityColumn) {
				// The table has no identity column, so we can't reseed.
				lg.FromContext(ctx).Warn("truncate: table has no identity column, so cannot reseed",
					lga.Src, src, lga.Table, tbl, lga.Err, errw(err))
				return affected, nil
			}
			err = errz.Wrapf(errw(err), "truncate: deleted %d rows from %q but RESEED failed", affected, tbl)
			if errors.Is(err, context.Canceled) && !errz.Has[*driver.CanceledWriteError](err) {
				err = driver.NewCanceledWriteError(err) // Whatever became of the RESEED, the rows are gone.
			}
			return affected, err
		}
	}

	return affected, nil
}

// resetCancelLimit is how long Truncate has to reset the table's identity column after it was
// canceled. It comes on top of defaultCancelLimit, and the two together must be less than
// shutdown.HoldLimit.
const resetCancelLimit = time.Second

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string,
	colNames []string,
) ([]*sql.ColumnType, error) {
	// SQLServer has this unusual incantation for its LIMIT equivalent:
	//
	// SELECT username, email, address_id FROM person
	// ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY;
	const queryTpl = "SELECT %s FROM %s ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY"

	enquote := d.Dialect().Enquote
	tblNameQuoted := d.qualify(tablefq.New(tblName)).Render(enquote)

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

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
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

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, _ map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		knd := kindFromDBTypeName(d.log, colType.Name(), colType.DatabaseTypeName())
		colTypeData := record.NewColumnTypeData(colType, knd)
		setScanType(colTypeData, knd)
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

	mungeFn := func(vals []any) (record.Record, error) {
		rec, skipped := driver.NewRecordFromScanRow(recMeta, vals, nil)
		if len(skipped) > 0 {
			return nil, errz.Errorf("expected zero skipped cols but have %d", skipped)
		}

		// UNIQUEIDENTIFIER values were scanned as 16 raw bytes, which
		// NewRecordFromScanRow turned into a string. Convert them to
		// canonical UUID text.
		for i, fm := range recMeta {
			if fm.Kind() != kind.UUID || rec[i] == nil {
				continue
			}
			s, ok := rec[i].(string)
			if !ok {
				return nil, errz.Errorf("unexpected type %T for UNIQUEIDENTIFIER column %q", rec[i], fm.Name())
			}
			u, err := uuidz.FromMSSQLBytes([]byte(s))
			if err != nil {
				return nil, err
			}
			rec[i] = u
		}
		return rec, nil
	}

	return recMeta, mungeFn, nil
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	tableSchema := `schema_name()`
	synonymSchema := `schema_id()`
	args := []any{tbl}
	if d.schema != "" {
		tableSchema = `@p2`
		synonymSchema = `schema_id(@p2)`
		args = append(args, d.schema)
	}

	// Synonyms aren't listed in information_schema.tables, but they can be
	// the destination of an insert or other table operation (gh2360).
	query := `SELECT COUNT(*) FROM (
SELECT 1 AS found FROM information_schema.tables
WHERE table_name = @p1 AND table_schema = ` + tableSchema + `
UNION ALL
SELECT 1 FROM sys.synonyms
WHERE name = @p1 AND schema_id = ` + synonymSchema + `
) AS matches`

	var count int64
	if err := sqlz.ScanRow(ctx, db, query, args, &count); err != nil {
		return false, errw(err)
	}

	return count > 0, nil
}

// CurrentSchema implements driver.SQLDriver. It returns d's schema override, if
// it has one, or else the user's default schema.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	if d.schema != "" {
		return canonicalSchemaName(ctx, db, d.schema)
	}

	var name string
	if err := db.QueryRowContext(ctx, `SELECT SCHEMA_NAME()`).Scan(&name); err != nil {
		return "", errw(err)
	}

	return name, nil
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	log := lg.FromContext(ctx)

	const q = `SELECT name FROM sys.schemas ORDER BY name`
	// The catalog query can lose a lock race against concurrent DDL and be
	// chosen as a deadlock victim (error 1205), while querying or while
	// reading rows; retry the whole read.
	return loadWithRetry(ctx, func() ([]string, error) {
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
	})
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}

	const q = `SELECT COUNT(SCHEMA_NAME) FROM INFORMATION_SCHEMA.SCHEMATA
WHERE SCHEMA_NAME = @p1 AND CATALOG_NAME = DB_NAME()`

	var count int
	if err := db.QueryRowContext(ctx, q, schma).Scan(&count); err != nil {
		return false, errw(err)
	}
	return count > 0, nil
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	log := lg.FromContext(ctx)

	const q = `SELECT schema_name, catalog_name, schema_owner FROM information_schema.schemata
WHERE catalog_name = DB_NAME()
ORDER BY schema_name`
	// Retry a deadlock victim (error 1205), as ListSchemas does.
	return loadWithRetry(ctx, func() ([]*metadata.Schema, error) {
		var schemas []*metadata.Schema
		rows, err := db.QueryContext(ctx, q)
		if err != nil {
			return nil, errw(err)
		}

		defer sqlz.CloseRows(log, rows)

		var name string
		var catalog, owner sql.NullString

		for rows.Next() {
			if err = rows.Scan(&name, &catalog, &owner); err != nil {
				return nil, errw(err)
			}
			s := &metadata.Schema{
				Name:    name,
				Catalog: catalog.String,
				Owner:   owner.String,
			}

			schemas = append(schemas, s)
		}

		if err = rows.Err(); err != nil {
			return nil, errw(err)
		}

		return schemas, nil
	})
}

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	var name string
	if err := db.QueryRowContext(ctx, `SELECT DB_NAME()`).Scan(&name); err != nil {
		return "", errw(err)
	}

	return name, nil
}

// CatalogExists implements driver.SQLDriver.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}

	const q = `SELECT COUNT(name) FROM sys.databases WHERE name = @p1`

	var count int
	if err := db.QueryRowContext(ctx, q, catalog).Scan(&count); err != nil {
		return false, errw(err)
	}
	return count > 0, nil
}

// ListCatalogs implements driver.SQLDriver.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	const q = `SELECT name FROM sys.databases WHERE name != DB_NAME() ORDER BY name`

	// Retry a deadlock victim (error 1205), as ListSchemas does.
	return loadWithRetry(ctx, func() ([]string, error) {
		catalogs := make([]string, 1, 3)
		if err := db.QueryRowContext(ctx, `SELECT DB_NAME()`).Scan(&catalogs[0]); err != nil {
			return nil, errw(err)
		}

		rows, err := db.QueryContext(ctx, q)
		if err != nil {
			return nil, errw(err)
		}

		defer sqlz.CloseRows(lg.FromContext(ctx), rows)

		for rows.Next() {
			var catalog string
			if err = rows.Scan(&catalog); err != nil {
				return nil, errw(err)
			}
			catalogs = append(catalogs, catalog)
		}

		if err = rows.Err(); err != nil {
			return nil, errw(err)
		}

		return catalogs, nil
	})
}

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := `CREATE SCHEMA ` + stringz.DoubleQuote(schemaName)
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		return errz.Wrapf(err, "failed to create schema {%s}", schemaName)
	}

	lg.FromContext(ctx).Debug("Created schema", lga.Schema, schemaName)
	return nil
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	dropObjectsStmt := genDropSchemaObjectsStmt(schemaName)

	if _, err := db.ExecContext(ctx, dropObjectsStmt); err != nil {
		return errz.Wrapf(err, "failed to drop objects in schema {%s}", schemaName)
	}

	dropSchemaStmt := `DROP SCHEMA ` + stringz.DoubleQuote(schemaName)
	if _, err := db.ExecContext(ctx, dropSchemaStmt); err != nil {
		return errz.Wrapf(err, "failed to drop schema {%s}", schemaName)
	}

	lg.FromContext(ctx).Debug("Dropped schema", lga.Schema, schemaName)
	return nil
}

// ListTableNames implements driver.SQLDriver.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error) {
	var tblClause string

	switch {
	case tables && views:
		tblClause = " AND (TABLE_TYPE = 'BASE TABLE' OR TABLE_TYPE = 'VIEW')"
	case tables:
		tblClause = " AND TABLE_TYPE = 'BASE TABLE'"
	case views:
		tblClause = " AND TABLE_TYPE = 'VIEW'"
	default:
		return []string{}, nil
	}

	var args []any
	q := "SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE table_schema = "
	schma = cmp.Or(schma, d.schema)
	if schma == "" {
		q += "SCHEMA_NAME()"
	} else {
		q += "@p1"
		args = append(args, schma)
	}
	q += tblClause + " ORDER BY TABLE_NAME"

	// Retry a deadlock victim (error 1205), as ListSchemas does. It's seen
	// here while reading rows, under parallel test DDL.
	return loadWithRetry(ctx, func() ([]string, error) {
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, errw(err)
		}

		names, err := sqlz.RowsScanColumn[string](ctx, rows)
		if err != nil {
			return nil, errw(err)
		}

		return names, nil
	})
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	stmt := buildCreateTableStmt(d.qualify(tablefq.New(tblDef.Name)), tblDef)

	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := `ALTER TABLE ` + tblfmt(d.qualify(tablefq.New(tbl))) + ` ADD ` +
		stringz.DoubleQuote(col) + ` ` + dbTypeNameFromKind(knd)

	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to add column %q to table %q", col, tbl)
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	schma, err := d.CurrentSchema(ctx, db)
	if err != nil {
		return err
	}

	// sp_rename receives the current object name inside a string literal and
	// parses it with bracket quoting; the new name is a bare literal it uses
	// verbatim. Bracket-quote each identifier part, then single-quote the
	// whole literal so embedded ] or ' can't break out.
	oldName := bracketQuote(schma) + "." + bracketQuote(tbl)
	q := `exec sp_rename ` + nstring(oldName) + `, ` + nstring(newName)
	_, err = db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename table %q to %q", tbl, newName)
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	schma, err := d.CurrentSchema(ctx, db)
	if err != nil {
		return err
	}

	oldName := bracketQuote(schma) + "." + bracketQuote(tbl) + "." + bracketQuote(col)
	q := `exec sp_rename ` + nstring(oldName) + `, ` + nstring(newName)
	_, err = db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename column {%s.%s.%s} to {%s}", schma, tbl, col, newName)
}

// AlterTableColumnKinds is not yet implemented for sqlserver.
func (d *driveri) AlterTableColumnKinds(_ context.Context, _ sqlz.DB, _ string, _ []string, _ []kind.Kind) error {
	return errz.New("not implemented")
}

// CopyTable implements driver.SQLDriver.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB,
	fromTable, toTable tablefq.T, copyData bool,
) (int64, error) {
	fromTable, toTable = d.qualify(fromTable), d.qualify(toTable)

	var stmt string
	if copyData {
		stmt = fmt.Sprintf("SELECT * INTO %s FROM %s", tblfmt(toTable), tblfmt(fromTable))
	} else {
		stmt = fmt.Sprintf("SELECT TOP(0) * INTO %s FROM %s", tblfmt(toTable), tblfmt(fromTable))
	}

	affected, err := sqlz.ExecAffected(ctx, db, stmt)
	if err != nil {
		return 0, errw(err)
	}

	return affected, nil
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	var stmt string

	// We don't want the catalog for this part.
	tbl.Catalog = ""
	tblID := tblfmt(d.qualify(tbl))

	if ifExists {
		// OBJECT_ID takes the object name as a string literal; single-quote the
		// (already identifier-quoted) tblID so an embedded ' can't break it.
		stmt = `IF OBJECT_ID(` + nstring(tblID) + `, 'U') IS NOT NULL DROP TABLE ` + tblID
	} else {
		stmt = "DROP TABLE " + tblID
	}

	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableColsMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	tbl := d.qualify(tablefq.New(destTbl))
	stmt, err := driver.PrepareInsertStmt(ctx, d, db, tbl, destColsMeta.Names(), numRows)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, nil),
		newStmtExecFunc(stmt, db, tbl), destColsMeta)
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
	destColsMeta, err := d.getTableColsMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	tbl := d.qualify(tablefq.New(destTbl))
	query, err := buildUpdateStmt(tbl, destColNames, where)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, nil),
		newStmtExecFunc(stmt, db, tbl), destColsMeta)
	return execer, nil
}

func (d *driveri) getTableColsMeta(ctx context.Context, db sqlz.DB, tblName string, colNames []string) (
	record.Meta, error,
) {
	// SQLServer has this unusual incantation for its LIMIT equivalent:
	//
	// SELECT username, email, address_id FROM person
	// ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY;
	const queryTpl = "SELECT %s FROM %s ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY"

	enquote := d.Dialect().Enquote
	tblNameQuoted := d.qualify(tablefq.New(tblName)).Render(enquote)
	colNamesQuoted := langz.Apply(colNames, enquote)
	colsJoined := strings.Join(colNamesQuoted, driver.Comma)

	query := fmt.Sprintf(queryTpl, colsJoined, tblNameQuoted)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	if rows.Err() != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(rows.Err())
	}

	destCols, _, err := d.RecordMeta(ctx, colTypes, nil)
	if err != nil {
		sqlz.CloseRows(d.log, rows)
		return nil, errw(err)
	}

	err = rows.Close()
	if err != nil {
		return nil, errw(err)
	}

	return destCols, nil
}

// newStmtExecFunc returns a StmtExecFunc that has logic to deal with
// the "identity insert" error. If the error is encountered, setIdentityInsert
// is called and stmt is executed again.
func newStmtExecFunc(stmt *sql.Stmt, db sqlz.DB, tbl tablefq.T) driver.StmtExecFunc {
	return func(ctx context.Context, args ...any) (int64, error) {
		res, err := stmt.ExecContext(ctx, args...)
		if err == nil {
			var affected int64
			affected, err = res.RowsAffected()
			return affected, errw(err)
		}

		if !hasErrCode(err, errCodeIdentityInsert) {
			return 0, errw(err)
		}

		idErr := setIdentityInsert(ctx, db, tbl, true)
		if idErr != nil {
			return 0, errz.Append(errw(err), idErr)
		}

		res, err = stmt.ExecContext(ctx, args...)
		if err != nil {
			return 0, errw(err)
		}

		affected, err := res.RowsAffected()
		return affected, errw(err)
	}
}

// baseTableName returns the quoted name of the table that tbl refers to: if tbl
// is a synonym, that's the synonym's base object, with its database and schema,
// and otherwise it's tbl. Some statements, such as SET IDENTITY_INSERT and DBCC
// CHECKIDENT, don't accept a synonym. It's an error if the base object is on
// another server, or if SQL Server can't describe a query of the synonym, because
// the base object doesn't exist, say.
//
// It asks SQL Server which table a query of the synonym reads, because
// sys.synonyms has only the text of the synonym's definition. If that doesn't
// name a schema, SQL Server doesn't look for the object as it would for that
// name in a statement: the schema depends on the synonym's schema, among other
// things, and the user may not be allowed to see the object. So the text could
// mean another table.
func baseTableName(ctx context.Context, db sqlz.DB, tbl tablefq.T) (string, error) {
	// The last arg of the function, 2, means that if the base object is a view,
	// the result has the view, rather than the tables that it reads. There's a row
	// for each column, or for each error, of which 11529 only says that there are
	// others.
	const query = `SELECT d.source_server, d.source_database, d.source_schema, d.source_table, d.error_message
FROM sys.synonyms AS s OUTER APPLY (
SELECT TOP 1 * FROM sys.dm_exec_describe_first_result_set(@p2, NULL, 2)
ORDER BY IIF(source_table IS NULL, 1, 0), IIF(error_number = 11529, 1, 0), column_ordinal
) AS d
WHERE s.object_id = OBJECT_ID(@p1)`

	name := tbl.Render(bracketQuote)
	var server, catalog, schma, table, errMsg sql.NullString
	err := db.QueryRowContext(ctx, query, name, "SELECT * FROM "+name).
		Scan(&server, &catalog, &schma, &table, &errMsg)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return name, nil // Not a synonym.
	case err != nil:
		return "", errw(err)
	case server.String != "":
		return "", errz.Errorf("synonym %s refers to an object on another server", name)
	case catalog.String == "" || schma.String == "" || table.String == "":
		if errMsg.String == "" {
			return "", errz.Errorf("can't find what synonym %s refers to", name)
		}
		return "", errz.Errorf("can't find what synonym %s refers to: %s", name, errMsg.String)
	default:
		return tablefq.T{Catalog: catalog.String, Schema: schma.String, Table: table.String}.Render(bracketQuote), nil
	}
}

// isView returns true if name, which must be quoted and can include a database
// and schema, is a view. It works even if the user isn't allowed to see the
// view's definition, in which case OBJECT_ID and sys.views don't have the view.
//
// With NORESEED, DBCC CHECKIDENT changes nothing. Other errors are ignored: the
// table may have no identity column, or the user may not have the permission
// that DBCC CHECKIDENT needs, which SQL Server checks after the object's type.
func isView(ctx context.Context, db sqlz.DB, name string) bool {
	_, err := db.ExecContext(ctx, `DBCC CHECKIDENT (`+nstring(name)+`, NORESEED)`)
	return hasErrCode(err, errCodeDBCCObjectType)
}

// setIdentityInsert enables (or disables) "identity insert" for tbl on db. If
// tbl is a synonym, that's for the table it refers to.
// SQLServer is fussy about inserting values to the identity col. This
// error can be returned from the driver:
//
//	mssql: Cannot insert explicit value for identity column in table 'payment' when IDENTITY_INSERT is set to OFF
//
// The solution is "SET IDENTITY_INSERT tbl ON".
//
// See: https://docs.microsoft.com/en-us/sql/t-sql/statements/set-identity-insert-transact-sql?view=sql-server-ver15
func setIdentityInsert(ctx context.Context, db sqlz.DB, tbl tablefq.T, on bool) error {
	mode := "ON"
	if !on {
		mode = "OFF"
	}

	name, err := baseTableName(ctx, db, tbl)
	if err != nil {
		return errz.Wrapf(err, "failed to SET IDENTITY INSERT %s %s", tblfmt(tbl), mode)
	}

	query := fmt.Sprintf("SET IDENTITY_INSERT %s %s", name, mode)
	_, err = db.ExecContext(ctx, query)
	return errz.Wrapf(errw(err), "failed to SET IDENTITY INSERT %s %s", tblfmt(tbl), mode)
}

// tblfmt formats a table name for use in a query.
func tblfmt(tbl tablefq.T) string {
	return tbl.Render(stringz.DoubleQuote)
}

// nstring returns s as an NVARCHAR string literal. In a literal without the N
// prefix, SQL Server replaces each character that isn't in the code page of the
// database's collation with "?" or a similar character.
func nstring(s string) string {
	return "N" + stringz.SingleQuote(s)
}

// bracketQuote quotes a SQL Server identifier using [ ] delimiters, doubling
// any embedded ] (the SQL Server escape char). It is for contexts such as
// sp_rename that receive a name inside a string literal and parse it with
// bracket quoting; the literal itself is single-quoted separately.
func bracketQuote(s string) string {
	return "[" + strings.ReplaceAll(s, "]", "]]") + "]"
}

// genDropSchemaObjectsStmt generates a SQL statement that drops all
// objects in the named schema. It is used by driveri.DropSchema.
// This statement is necessary because SQLServer
// doesn't support "DROP SCHEMA [NAME] CASCADE".
// Note that script may not be comprehensive; there could be other
// objects that we haven't considered. But it works on all that
// that's been tested so far.
//
// See: https://stackoverflow.com/a/8150428
//
//nolint:lll
func genDropSchemaObjectsStmt(schemaName string) string {
	const tpl = `
declare @SchemaName sysname = N%s
declare @SchemaID int = schema_id(@SchemaName)

declare @n char(1)
set @n = char(10)
declare @stmt nvarchar(max)

-- procedures
select @stmt = isnull( @stmt + @n, '' ) +
               'drop procedure ' + quotename(@SchemaName) + '.' + quotename(name)
from sys.procedures where schema_id = @SchemaID


-- check constraints
select @stmt = isnull( @stmt + @n, '' ) +
               'alter table ' + quotename(@SchemaName) + '.' + quotename(object_name(parent_object_id)) + ' drop constraint ' + quotename(name)
from sys.check_constraints where schema_id = @SchemaID

-- functions
select @stmt = isnull( @stmt + @n, '' ) +
               'drop function ' + quotename(@SchemaName) + '.' + quotename(name)
from sys.objects
where schema_id = @SchemaID and type in ( 'FN', 'IF', 'TF' )
--
-- views
select @stmt = isnull( @stmt + @n, '' ) +
               'drop view ' + quotename(@SchemaName) + '.' + quotename(name)
from sys.views  where schema_id = @SchemaID
--
-- foreign keys
select @stmt = isnull( @stmt + @n, '' ) +
               'alter table ' + quotename(@SchemaName) + '.' + quotename(object_name(parent_object_id)) + ' drop constraint ' + quotename(name)
from sys.foreign_keys where schema_id = @SchemaID

-- tables
select @stmt = isnull( @stmt + @n, '' ) +
               'drop table ' + quotename(@SchemaName) + '.' + quotename(name)
from sys.tables where schema_id = @SchemaID

-- user defined types
select @stmt = isnull( @stmt + @n, '' ) +
               'drop type ' + quotename(@SchemaName) + '.' + quotename(name)
from sys.types
where schema_id = @SchemaID and is_user_defined = 1

exec sp_executesql @stmt
`

	// @SchemaName is assigned from a string literal; single-quote it so an
	// embedded ' can't break out. In the inner dynamic SQL, quotename does the
	// same for names that contain ].
	return fmt.Sprintf(tpl, stringz.SingleQuote(schemaName))
}
