package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/samber/lo"
	"github.com/xo/dburl"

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
	"github.com/neilotoole/sq/libsq/core/retry"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

var _ driver.Provider = (*Provider)(nil)

// Provider is the MySQL implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger

	// Scrubber gets the password that the library reads from a source's location. It can be nil.
	Scrubber *secret.Scrubber

	// Shutdown gets sq to wait, if it's interrupted, until the server has canceled the
	// statement that's running. It can be nil.
	Shutdown *shutdown.Grace
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.MySQL {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log, scrubber: p.Scrubber, shutdown: p.Shutdown}, nil
}

var (
	_ driver.SQLDriver          = (*driveri)(nil)
	_ driver.QueryWriteDetector = (*driveri)(nil)
)

// driveri is the MySQL implementation of driver.Driver.
type driveri struct {
	log           *slog.Logger
	scrubber      *secret.Scrubber
	retryInterval *time.Duration
	shutdown      *shutdown.Grace

	// cancelLimit is connector.limit. It's set only by tests.
	cancelLimit time.Duration
}

// ConnParams implements driver.SQLDriver.
// See: https://github.com/go-sql-driver/mysql#dsn-data-source-name.
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{
		"allowAllFiles":            {"false", "true"},
		"allowCleartextPasswords":  {"false", "true"},
		"allowFallbackToPlaintext": {"false", "true"},
		"allowNativePasswords":     {"false", "true"},
		"allowOldPasswords":        {"false", "true"},
		"charset":                  nil,
		"checkConnLiveness":        {"true", "false"},
		"clientFoundRows":          {"false", "true"},
		"collation":                collations,
		"columnsWithAlias":         {"false", "true"},
		"connectionAttributes":     nil,
		"interpolateParams":        {"false", "true"},
		"loc":                      {"UTC"},
		"maxAllowedPacket":         {"0", "67108864"},
		"multiStatements":          {"false", "true"},
		"parseTime":                {"false", "true"},
		"readTimeout":              {"0"},
		"rejectReadOnly":           {"false", "true"},
		"timeout":                  nil,
		"tls":                      {"false", "true", "skip-verify", "preferred"},
		"writeTimeout":             {"0"},
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.MySQL,
		Schemes: []string{"mysql"},
		Segments: []driver.Segment{
			{Kind: driver.SegCredentials, Optional: true},
			{Kind: driver.SegAuthority},
			{Kind: driver.SegPathName, Optional: true, Placeholder: "db"},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// DBProperties implements driver.SQLDriver.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (props map[string]any, err error) {
	interval := tuning.OptMaxRetryInterval.Get(options.FromContext(ctx))
	if d.retryInterval != nil {
		interval = *d.retryInterval
	}
	err = doRetryWithInterval(ctx, interval, func() error {
		var readErr error
		props, readErr = getDBProperties(ctx, db)
		return readErr
	})
	return props, err
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.MySQL,
		Description: "MySQL",
		Doc:         "https://github.com/go-sql-driver/mysql",
		IsSQL:       true,
		DefaultPort: 3306,
	}
}

func classifyFunc(name string, _ int) ast.FuncClass {
	switch name {
	case "group_concat", "json_arrayagg", "json_objectagg", "bit_and", "bit_or", "bit_xor",
		"std", "stddev", "stddev_pop", "stddev_samp", "variance", "var_pop", "var_samp":
		return ast.FuncAggregate
	default:
		return dialect.DefaultFuncClass(name)
	}
}

// Dialect implements driver.Driver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		IngestDecimal:  kind.DecimalRange{IntegerDigits: 10},
		ClassifyFunc:   classifyFunc,
		Type:           drivertype.MySQL,
		Placeholders:   placeholders,
		Enquote:        stringz.BacktickQuote,
		IntBool:        true,
		MaxBatchValues: 250,
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    execModeFor,
		Joins:          lo.Without(jointype.All(), jointype.FullOuter),
		Catalog:        false,
	}
}

func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)
	for i := range numRows {
		rows[i] = "(" + stringz.RepeatJoin("?", numCols, driver.Comma) + ")"
	}
	return strings.Join(rows, driver.Comma)
}

// Renderer implements driver.SQLDriver.
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	r.QuoteString = quoteString
	r.FunctionNames[ast.FuncNameSchema] = "DATABASE"
	// avg() returns a portable float64 instead of MySQL's native DECIMAL
	// (which sq surfaces as a decimal.Decimal). See issue #594. The cast is
	// version-aware: see renderFuncAvg (issue #973).
	r.FunctionOverrides[ast.FuncNameAvg] = renderFuncAvg
	// sum() is harmonized to decimal across drivers (issue #839). MySQL already
	// returns sum() over an integer or decimal column as DECIMAL, but sum() over
	// a FLOAT/DOUBLE column as DOUBLE (kind.Float); casting the result to DECIMAL
	// unifies all cases as decimal. Both bounds are MySQL's maximums: precision
	// 65 preserves the accumulator range, and scale 30 is the largest scale any
	// MySQL DECIMAL column can have, so unlike the precision-38 dialects (which
	// round to render.AggDecimalScale) this cast never reduces a native decimal
	// sum's scale. Trailing zeros are trimmed by stringz.FormatDecimal.
	r.FunctionOverrides[ast.FuncNameSum] = render.FuncOverrideCastResult("DECIMAL(65, 30)")
	r.FunctionOverrides[ast.FuncNameCatalog] = doRenderFuncCatalog
	r.FunctionOverrides[ast.FuncNameRowNum] = renderFuncRowNum
	r.BitwiseNot = renderBitwiseNot
	r.RowNumGroupKey = true
	r.InputHasCol = d.inputHasCol
	r.FunctionOverrides[ast.FuncNameContains] = renderFuncContainsBinary
	r.FunctionOverrides[ast.FuncNameStartsWith] = renderFuncStartsWithBinary
	r.FunctionOverrides[ast.FuncNameEndsWith] = renderFuncEndsWithBinary
	// MySQL CI matchers (icontains, istartswith, iendswith, ilike)
	// deliberately fall through to the default renderer, which emits
	// LOWER(col) LIKE LOWER(pat) ESCAPE '|'. The default is portable
	// across MySQL collation configurations — do not mirror the
	// LIKE BINARY pattern below for the i* family or ilike, or
	// case-insensitivity will break on case-sensitive collations.
	r.FunctionOverrides[ast.FuncNameLike] = renderFuncLikeBinary
	// JSON_VALUE requires a literal path. A constant path that contains a
	// backslash is rewritten so JSON_EXTRACT can take the CONCAT_WS form.
	r.FunctionOverrides["json_value"] = renderFuncJSONValue
	r.NoMergeHint = renderNoMergeHint
	r.HavingAlias = true
	return r
}

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, _ map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	recMeta, err := recordMetaFromColumnTypes(ctx, colTypes)
	if err != nil {
		return nil, nil, err
	}
	mungeFn := getNewRecordFunc(recMeta)
	return recMeta, mungeFn, nil
}

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := `CREATE SCHEMA ` + stringz.BacktickQuote(schemaName)
	_, err := db.ExecContext(ctx, stmt)
	return errz.Wrapf(err, "failed to create schema {%s}", schemaName)
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := `DROP SCHEMA ` + stringz.BacktickQuote(schemaName)
	_, err := db.ExecContext(ctx, stmt)
	return errz.Wrapf(err, "failed to drop schema {%s}", schemaName)
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	createStmt := buildCreateTableStmt(tblDef)

	_, err := db.ExecContext(ctx, createStmt)
	return errw(err)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := "ALTER TABLE " + stringz.BacktickQuote(tbl) + " ADD COLUMN " +
		stringz.BacktickQuote(col) + " " + dbTypeNameFromKind(knd)

	_, err := db.ExecContext(ctx, q)
	if err != nil {
		return errz.Wrapf(errw(err), "alter table: failed to add column {%s} to table {%s}", col, tbl)
	}

	return nil
}

// CurrentSchema implements driver.SQLDriver. It returns the empty string when
// no database is selected, as for a location that names none, such as
// mysql://user@localhost:3306/: DATABASE() is then NULL.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	var name sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT DATABASE()`).Scan(&name); err != nil {
		return "", errw(err)
	}

	return name.String, nil
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	log := lg.FromContext(ctx)

	const q = `SHOW DATABASES`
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

	slices.Sort(schemas)

	return schemas, nil
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}

	const q = "SELECT COUNT(SCHEMA_NAME) FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = ?"
	var count int
	return count > 0, errw(db.QueryRowContext(ctx, q, schma).Scan(&count))
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	log := lg.FromContext(ctx)

	const q = `SELECT SCHEMA_NAME, CATALOG_NAME, '' FROM INFORMATION_SCHEMA.SCHEMATA
ORDER BY SCHEMA_NAME`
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
}

// CurrentCatalog implements driver.SQLDriver. Although MySQL doesn't really
// support catalogs, we return the value found in INFORMATION_SCHEMA.SCHEMATA,
// i.e. "def". When no database is selected, as for a location that names
// none, the lookup by the current database finds no row, and "def", the only
// catalog name MySQL and MariaDB use, is returned.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	var catalog string
	err := db.QueryRowContext(ctx, selectCatalog).Scan(&catalog)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return catalogDef, nil
	case err != nil:
		return "", errw(err)
	}
	return catalog, nil
}

// ListTableNames implements driver.SQLDriver. MariaDB system-versioned tables
// are listed as tables. Its sequences aren't listed.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error) {
	var types []string
	if tables {
		types = append(types, "'"+tableTypeBase+"'", "'"+tableTypeSystemVersioned+"'")
	}
	if views {
		types = append(types, "'"+tableTypeView+"'")
	}
	if len(types) == 0 {
		return []string{}, nil
	}

	var args []any
	q := "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = "
	if schma == "" {
		q += "DATABASE()"
	} else {
		q += "?"
		args = append(args, schma)
	}
	q += " AND TABLE_TYPE IN (" + strings.Join(types, ", ") + ") ORDER BY TABLE_NAME"

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errw(err)
	}

	names, err := sqlz.RowsScanColumn[string](ctx, rows)
	if err != nil {
		return nil, errw(err)
	}

	return names, nil
}

// ListCatalogs implements driver.SQLDriver. MySQL does not really support catalogs,
// but this method simply delegates to CurrentCatalog, which returns the value
// found in INFORMATION_SCHEMA.SCHEMATA, i.e. "def".
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	catalog, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}

	return []string{catalog}, nil
}

// CatalogExists implements driver.SQLDriver. It returns true if catalog is "def",
// and false otherwise, nothing that MySQL doesn't really support catalogs.
func (d *driveri) CatalogExists(_ context.Context, _ sqlz.DB, catalog string) (bool, error) {
	return catalog == catalogDef, nil
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	q := "RENAME TABLE " + stringz.BacktickQuote(tbl) + " TO " + stringz.BacktickQuote(newName)
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename table {%s} to {%s}", tbl, newName)
}

// AlterTableRenameColumn implements driver.SQLDriver. ALTER TABLE ... RENAME
// COLUMN was added in MySQL 8.0.0 (MariaDB 10.5.2); on older servers (or when
// the version can't be determined) the rename goes through CHANGE COLUMN, which
// requires restating the column's full definition (else nullability/default/
// charset/AUTO_INCREMENT/comment are dropped). The definition is taken verbatim
// from SHOW CREATE TABLE. See issue #973. (Note: the RENAME COLUMN threshold is
// distinct from the avg-cast threshold; see supportsRenameColumn.)
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	srv, err := d.serverVersion(ctx, db)
	if err != nil || !supportsRenameColumn(srv) {
		return d.renameColumnViaChange(ctx, db, tbl, col, newName)
	}
	q := "ALTER TABLE " + stringz.BacktickQuote(tbl) + " RENAME COLUMN " +
		stringz.BacktickQuote(col) + " TO " + stringz.BacktickQuote(newName)
	_, err = db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename column {%s.%s} to {%s}", tbl, col, newName)
}

// renameColumnViaChange renames col to newName on pre-8.0 MySQL using
// CHANGE COLUMN with the column's definition from SHOW CREATE TABLE.
func (d *driveri) renameColumnViaChange(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	var tblName, showCreate string
	if err := db.QueryRowContext(ctx, "SHOW CREATE TABLE "+stringz.BacktickQuote(tbl)).
		Scan(&tblName, &showCreate); err != nil {
		return errz.Wrapf(errw(err), "alter table: failed to read definition of {%s}", tbl)
	}
	def, err := extractColumnDef(showCreate, col)
	if err != nil {
		return errz.Wrapf(err, "alter table: rename column {%s.%s}", tbl, col)
	}
	q := "ALTER TABLE " + stringz.BacktickQuote(tbl) + " CHANGE COLUMN " +
		stringz.BacktickQuote(col) + " " + stringz.BacktickQuote(newName) + " " + def
	_, err = db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename column {%s.%s} to {%s}", tbl, col, newName)
}

// AlterTableColumnKinds is not yet implemented for mysql.
func (d *driveri) AlterTableColumnKinds(_ context.Context, _ sqlz.DB, _ string, _ []string, _ []kind.Kind) error {
	return errz.New("not implemented")
}

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := driver.PrepareInsertStmt(ctx, d, db, tablefq.New(destTbl), destColsMeta.Names(), numRows)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, newInsertMungeFunc(destTbl, destColsMeta), newStmtExecFunc(stmt), destColsMeta)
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

	query, err := buildUpdateStmt(destTbl, destColNames, where)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, newInsertMungeFunc(destTbl, destColsMeta), newStmtExecFunc(stmt), destColsMeta)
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

// CopyTable implements driver.SQLDriver.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB,
	fromTable, toTable tablefq.T, copyData bool,
) (int64, error) {
	stmt := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s SELECT * FROM %s",
		tblfmt(toTable), tblfmt(fromTable))

	if !copyData {
		stmt += " WHERE 0"
	}

	affected, err := sqlz.ExecAffected(ctx, db, stmt)
	if err != nil {
		return 0, errw(err)
	}

	return affected, nil
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	// Scope to the current database via DATABASE() so a same-named table in
	// another schema isn't counted (see issue #484). With the TABLE_SCHEMA
	// predicate, the count is 0 or 1, so > 0 means the table exists in the
	// current schema; don't drop the predicate or the count can exceed 1.
	const query = `SELECT COUNT(*) FROM INFORMATION_SCHEMA.TABLES
WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?`

	var count int64
	err := sqlz.ScanRow(ctx, db, query, []any{tbl}, &count)
	if err != nil {
		return false, errw(err)
	}

	return count > 0, nil
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	var stmt string

	if ifExists {
		stmt = fmt.Sprintf("DROP TABLE IF EXISTS %s RESTRICT", tblfmt(tbl))
	} else {
		stmt = fmt.Sprintf("DROP TABLE %s RESTRICT", tblfmt(tbl))
	}

	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// inputHasCol implements render.Renderer.InputHasCol. Preparing the SELECT
// lets the server resolve the name without executing the query, including when
// from is a subquery. Only a missing column lets GROUP BY fall back to the
// rownum() alias.
func (d *driveri) inputHasCol(ctx context.Context, db sqlz.DB, from, name string) (bool, error) {
	query := "SELECT " + d.Dialect().Enquote(name) + " " + from
	stmt, err := db.PrepareContext(ctx, query)
	if hasErrCode(err, errNumUnknownColumn) {
		return false, nil
	}
	if err != nil {
		return false, errw(err)
	}
	return true, errw(stmt.Close())
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string,
	colNames []string,
) ([]*sql.ColumnType, error) {
	const queryTpl = "SELECT %s FROM %s LIMIT 0"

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

// Open implements driver.Driver.
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, src)

	db, tinyInt1Bool, err := d.doOpen(ctx, src)
	if err != nil {
		return nil, err
	}

	// The version select that serves as the opening ping also tells MariaDB
	// from MySQL, so the grip keeps the whole server version, not just the
	// semver.
	var srv serverVersion
	_, err = driver.OpeningPing(ctx, src, db, func(ctx context.Context, db sqlz.DB) (string, error) {
		var verErr error
		srv, verErr = d.serverVersion(ctx, db)
		return srv.semver, verErr
	})
	if err != nil {
		return nil, err
	}

	g := &grip{log: d.log, db: db, src: src, drvr: d, tinyInt1Bool: tinyInt1Bool}
	g.primeServerVersion(srv)
	return g, nil
}

// doOpen returns a sql.DB for src. It also reports whether the DB reads a
// signed TINYINT(1) column as bool, as OptTinyint1As, set in the options in
// ctx (the global config) or in src.Options (the source config and command
// flags), or the location's tinyInt1IsBool parameter decides. See
// tinyInt1Bool.
func (d *driveri) doOpen(ctx context.Context, src *source.Source) (db *sql.DB, tinyInt1IsBool bool, err error) {
	dsn, err := dsnFromLocation(src, true)
	if err != nil {
		return nil, false, err
	}

	cfg, err := parseDSN(dsn)
	if err != nil {
		return nil, false, locationError(src, err)
	}
	host, _, _ := net.SplitHostPort(cfg.Addr)
	d.scrubber.AddExcept([]string{string(drivertype.MySQL), cfg.User, cfg.Addr, host, cfg.DBName}, cfg.Passwd)

	tinyInt1IsBool, err = tinyInt1Bool(src, options.Merge(options.FromContext(ctx), src.Options))
	if err != nil {
		return nil, false, err
	}
	if err = cfg.Apply(mysql.TinyInt1IsBool(tinyInt1IsBool)); err != nil {
		return nil, false, errw(err)
	}

	cfg.Timeout = driver.OptConnOpenTimeout.Get(src.Options)
	// REVISIT: Perhaps allow setting cfg.ReadTimeout and cfg.WriteTimeout?
	// - https://github.com/go-sql-driver/mysql#writetimeout
	// - https://github.com/go-sql-driver/mysql#readtimeout

	if src.Schema != "" {
		lg.FromContext(ctx).Debug(
			"Setting default schema for MySQL connection",
			lga.Src, src,
			lga.Schema, src.Schema,
		)
		cfg.DBName = src.Schema
	}

	impl, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, false, locationError(src, err) // It checks cfg again, as ParseDSN did.
	}

	db = sql.OpenDB(&connector{
		Connector: impl,
		cfg:       cfg,
		log:       d.log,
		grace:     d.shutdown,
		limit:     d.cancelLimit,
	})
	driver.ConfigureDB(ctx, db, src.Options)
	return db, tinyInt1IsBool, nil
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != drivertype.MySQL {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", drivertype.MySQL, src.Type())
	}
	return src, nil
}

// Ping implements driver.Driver.
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, _, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	return errz.Wrapf(errw(db.PingContext(ctx)), "ping %s", src.Handle)
}

// Truncate implements driver.SQLDriver. Arg reset is
// always ignored: the identity value is always reset by
// the TRUNCATE statement.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, _ bool) (affected int64,
	err error,
) {
	// https://dev.mysql.com/doc/refman/8.0/en/truncate-table.html
	db, _, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, errw(err)
	}
	defer lg.WarnIfFuncError(d.log, lgm.CloseDB, db.Close)

	// Not sure about the Tx requirements?
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return 0, errw(err)
	}

	// For whatever reason, the "affected" count from TRUNCATE
	// always returns zero. So, we're going to synthesize it.
	var beforeCount int64
	err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+stringz.BacktickQuote(tbl)).Scan(&beforeCount)
	if err != nil {
		return 0, errz.Append(errw(err), rollbackErr(tx))
	}

	affected, err = sqlz.ExecAffected(ctx, tx, "TRUNCATE TABLE "+stringz.BacktickQuote(tbl))
	if err != nil {
		return affected, errz.Append(errw(err), rollbackErr(tx))
	}

	// TRUNCATE has committed already, so this only ends the tx. It fails if ctx was canceled
	// meanwhile, but the rows are gone all the same.
	lg.WarnIfError(d.log, lgm.TxCommit, errw(tx.Commit()))

	if affected != 0 {
		// Note: At the time of writing, this doesn't happen:
		// zero is always returned (which we don't like).
		// If this changes (driver changes?) then we'll revisit.
		d.log.Warn("Unexpectedly got non-zero rows affected from TRUNCATE", lga.Count, affected)
		return affected, nil
	}

	// TRUNCATE succeeded, therefore tbl is empty, therefore
	// the count of truncated rows must be beforeCount?
	return beforeCount, nil
}

// rollbackErr rolls back tx, and returns any error. If the context of tx was canceled,
// database/sql has rolled it back already, and that's not an error.
func rollbackErr(tx *sql.Tx) error {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return errw(err)
	}
	return nil
}

// dsnFromLocation builds the mysql driver DSN from src.Location.
// If parseTime is true, the param "parseTime=true" is added. This
// is because of: https://stackoverflow.com/questions/29341590/how-to-parse-time-from-database/29343013#29343013
func dsnFromLocation(src *source.Source, parseTime bool) (string, error) {
	dsn, err := dsnFromText(src.Location.Reveal(), parseTime)
	if err != nil {
		return "", locationError(src, err)
	}
	return dsn, nil
}

// dsnFromText returns the DSN for loc, the text of a location: see dsnFromLocation. The error can
// quote loc.
func dsnFromText(loc string, parseTime bool) (string, error) {
	if !strings.HasPrefix(loc, "mysql://") || len(loc) < 10 {
		return "", errz.New("not a MySQL URL")
	}

	u, err := dburl.Parse(loc)
	if err != nil {
		return "", errz.Err(err)
	}

	// Convert the location to the desired driver DSN.
	// Location: 	mysql://sakila:p_ssW0rd@localhost:3306/sqtest?allowOldPasswords=1
	// Driver DSN:	sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?allowOldPasswords=1
	cfg, err := parseDSN(u.DSN)
	if err != nil {
		return "", err
	}
	cfg.ParseTime = parseTime
	return cfg.FormatDSN(), nil
}

// parseDSN is mysql.ParseDSN, but it returns an error if the DSN has the param "strict", whatever
// its value. The library removed that param, and panics if it's there.
func parseDSN(dsn string) (cfg *mysql.Config, err error) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case string:
			cfg, err = nil, errz.New(r)
		default:
			panic(r) // It's a bug, such as a runtime.Error.
		}
	}()

	cfg, err = mysql.ParseDSN(dsn)
	return cfg, errz.Err(err)
}

// locationError returns the error for src if its location can't be parsed. Arg err is the error
// from go-sql-driver, dburl or net/url.
func locationError(src *source.Source, err error) error {
	accepts := func(text string) bool {
		dsn, parseErr := dsnFromText(text, true)
		if parseErr == nil {
			_, parseErr = parseDSN(dsn)
		}
		return parseErr == nil
	}
	return driver.LocationError(src, err, accepts,
		"interpolateParams cannot be used with unsafe charsets",
		"invalid DSN: did you forget to escape a param value?",
	)
}

// doRetry executes fn, and retries it while it returns a retryable error
// (see isRetryable), for up to tuning.OptMaxRetryInterval from ctx's
// options. If fn still returns a retryable error when the budget runs out,
// doRetry returns it as a *retriedError, which a doRetry around this one
// doesn't retry, so that nested retries don't compound. If fn fails and ctx
// is done, fn's error is returned if it wraps ctx's cause, and otherwise the
// cause (see causeErr).
func doRetry(ctx context.Context, fn func() error) error {
	return doRetryWithInterval(ctx, tuning.OptMaxRetryInterval.Get(options.FromContext(ctx)), fn)
}

func doRetryWithInterval(ctx context.Context, maxRetryInterval time.Duration, fn func() error) error {
	err := retry.Do(ctx, maxRetryInterval, fn, isRetryable)
	if err == nil {
		return nil
	}
	// ctx may be done during an attempt, whose error, such as a generic
	// context.Canceled, or a retryable error once the budget is spent,
	// retry.Do returns.
	if cause := context.Cause(ctx); cause != nil {
		return causeErr(err, cause)
	}
	if isRetryable(err) {
		return &retriedError{error: err}
	}
	return err
}

// tblfmt formats a table name for use in a query.
func tblfmt(tbl tablefq.T) string {
	return tbl.Render(stringz.BacktickQuote)
}

// catalogDef is the only catalog name that MySQL and MariaDB use: the value
// of INFORMATION_SCHEMA.SCHEMATA.CATALOG_NAME for every schema.
const catalogDef = "def"

const selectCatalog = `SELECT CATALOG_NAME FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = DATABASE() LIMIT 1`

// doRenderFuncCatalog renders catalog(). As with CurrentCatalog, the result is
// catalogDef when no database is selected, and so the lookup finds no row.
func doRenderFuncCatalog(_ *render.Context, fn *ast.FuncNode) (string, error) {
	if fn.FuncName() != ast.FuncNameCatalog {
		// Shouldn't happen
		return "", errz.Errorf("expected %s function, got %q", ast.FuncNameCatalog, fn.FuncName())
	}

	const frag = `COALESCE((` + selectCatalog + `), '` + catalogDef + `')`
	return frag, nil
}
