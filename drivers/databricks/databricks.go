package databricks

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"strings"

	_ "github.com/databricks/databricks-sql-go" // Databricks driver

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
	// Type is the Databricks driver type.
	Type = drivertype.Databricks

	// defaultPort is the default port of a Databricks SQL warehouse (HTTPS).
	defaultPort = 443
)

// Provider is the Databricks implementation of driver.Provider.
type Provider struct {
	// Log is the logger used by driver instances created by this provider.
	Log *slog.Logger
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != Type {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log}, nil
}

var (
	_ driver.Provider                  = (*Provider)(nil)
	_ driver.SQLDriver                 = (*driveri)(nil)
	_ driver.ExecErrClassifierProvider = (*driveri)(nil)
)

// driveri is the Databricks implementation of driver.SQLDriver. Its DDL
// methods and Truncate return an error wrapping errors.ErrUnsupported.
type driveri struct {
	log *slog.Logger
}

// ConnParams implements driver.SQLDriver. It returns the allowlisted
// location params, with the values completion offers for the boolean ones.
func (d *driveri) ConnParams() map[string][]string {
	params := make(map[string][]string, len(allowedParams))
	for k := range allowedParams {
		params[k] = paramValues[k]
	}
	return params
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    Type,
		Schemes: []string{"databricks"},
		Segments: []driver.Segment{
			// Credentials are optional: sq add -p fills them in.
			{Kind: driver.SegCredentials, Optional: true},
			{Kind: driver.SegAuthority},
			// The HTTP path is required.
			{Kind: driver.SegPathName, Placeholder: "sql/1.0/warehouses/id"},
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
		Type:        Type,
		Description: "Databricks SQL",
		Doc:         "https://github.com/databricks/databricks-sql-go",
		IsSQL:       true,
		DefaultPort: defaultPort,
		ReadOnly:    true,
	}
}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		Type:           Type,
		Placeholders:   placeholders,
		Enquote:        stringz.BacktickQuote,
		ExecModeFor:    execModeFor,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		Joins:          jointype.All(),
		Catalog:        true,
		TxSupport:      dialect.TxNone,
	}
}

// ExecErrClassifier implements driver.ExecErrClassifierProvider.
func (d *driveri) ExecErrClassifier() driver.ExecErrClassifier {
	return classifyExecErr
}

// placeholders generates positional "?" placeholders. For example,
// placeholders(2, 3) returns "(?, ?), (?, ?), (?, ?)".
func placeholders(numCols, numRows int) string {
	row := "(" + strings.TrimSuffix(strings.Repeat("?"+driver.Comma, numCols), driver.Comma) + ")"
	rows := make([]string, numRows)
	for i := range rows {
		rows[i] = row
	}
	return strings.Join(rows, driver.Comma)
}

// Renderer implements driver.SQLDriver.
func (d *driveri) Renderer() *render.Renderer {
	return newRenderer()
}

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, _ map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	recMeta, err := recordMetaFromColumnTypes(ctx, colTypes)
	if err != nil {
		return nil, nil, err
	}
	return recMeta, getNewRecordFunc(recMeta), nil
}

// Open implements driver.Driver. If the opening ping fails while the SQL
// warehouse is starting or stopped, the error says so (see
// diagnoseColdStart).
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, src)

	db, err := d.doOpen(ctx, src)
	if err != nil {
		return nil, err
	}

	ver, err := driver.OpeningPing(ctx, src, db, d.DBSemver)
	if err != nil {
		return nil, diagnoseColdStart(ctx, dsnPartsOf(src.Location), err)
	}

	g := &grip{log: d.log, db: db, src: src, drvr: d}
	g.semver.Prime(ver)
	return g, nil
}

// doOpen returns a sql.DB for src, whose driver errors are scrubbed of the
// location's access token and of URL queries and userinfo. The returned error
// never includes the location's credentials.
func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	ctx = options.NewContext(ctx, src.Options)

	dsn, err := buildDSN(src.Location, src.Catalog, src.Schema)
	if err != nil {
		return nil, err
	}

	connector, err := newConnector(dsn, locationSecrets(src.Location))
	if err != nil {
		return nil, errz.Wrapf(err, "databricks: open %s", src.Handle)
	}
	db := sql.OpenDB(connector)

	driver.ConfigureDB(ctx, db, src.Options)
	return db, nil
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type != Type {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", Type, src.Type)
	}
	if err := validateTemplate(src.Location); err != nil {
		return nil, err
	}
	return src, nil
}

// Ping implements driver.Driver. If the ping fails while the SQL warehouse
// is starting or stopped, the error says so (see diagnoseColdStart).
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	if err = db.PingContext(ctx); err != nil {
		return diagnoseColdStart(ctx, dsnPartsOf(src.Location), errz.Wrapf(err, "ping %s", src.Handle))
	}
	return nil
}

// DBProperties implements driver.SQLDriver. It returns the documented
// session settings, and the version (see getDBProperties).
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return getDBProperties(ctx, db)
}

// DBSemver implements driver.SQLDriver.
func (d *driveri) DBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	return getDBSemver(ctx, db)
}

// TableExists implements driver.SQLDriver. It checks the current schema for
// tbl in lower case, the case in which Databricks stores table names.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	if tbl == "" {
		return false, nil
	}
	names, err := d.ListTableNames(ctx, db, "", true, true)
	if err != nil {
		return false, err
	}
	return slices.Contains(names, strings.ToLower(tbl)), nil
}

// CatalogExists implements driver.SQLDriver. It checks for catalog in lower
// case, the case in which Unity Catalog stores names.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}
	catalogs, err := d.ListCatalogs(ctx, db)
	if err != nil {
		return false, err
	}
	return slices.Contains(catalogs, strings.ToLower(catalog)), nil
}

// SchemaExists implements driver.SQLDriver. It checks the current catalog for
// schma in lower case, the case in which Unity Catalog stores names.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}
	schemas, err := d.ListSchemas(ctx, db)
	if err != nil {
		return false, err
	}
	return slices.Contains(schemas, strings.ToLower(schma)), nil
}

// queryString runs query, which must return a single string value.
func queryString(ctx context.Context, db sqlz.DB, query string) (string, error) {
	var val sql.NullString
	if err := db.QueryRowContext(ctx, query).Scan(&val); err != nil {
		return "", errw(err)
	}
	return val.String, nil
}

// queryStrings runs query and returns the first column of each row.
func queryStrings(ctx context.Context, db sqlz.DB, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var vals []string
	for rows.Next() {
		var val string
		if err = rows.Scan(&val); err != nil {
			return nil, errw(err)
		}
		vals = append(vals, val)
	}
	return vals, errw(rows.Err())
}

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	return queryString(ctx, db, `SELECT current_catalog()`)
}

// CurrentSchema implements driver.SQLDriver.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	return queryString(ctx, db, `SELECT current_schema()`)
}

// ListCatalogs implements driver.SQLDriver. The current catalog is first,
// followed by the others, sorted.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	current, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}

	all, err := queryStrings(ctx, db, `SHOW CATALOGS`)
	if err != nil {
		return nil, err
	}

	catalogs := []string{current}
	for _, c := range all {
		if c != current {
			catalogs = append(catalogs, c)
		}
	}
	slices.Sort(catalogs[1:])
	return catalogs, nil
}

// ListSchemas implements driver.SQLDriver. It lists the schemas of the
// current catalog, sorted. It uses SHOW SCHEMAS, which, unlike
// information_schema, works in every catalog, hive_metastore included.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	return queryShowNames(ctx, db, `SHOW SCHEMAS`, "databaseName")
}

// ListSchemaMetadata implements driver.SQLDriver. It lists the schemas of the
// current catalog, as ListSchemas does. Schema owners aren't reported.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	catalog, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	names, err := d.ListSchemas(ctx, db)
	if err != nil {
		return nil, err
	}

	schemas := make([]*metadata.Schema, len(names))
	for i, name := range names {
		schemas[i] = &metadata.Schema{Name: name, Catalog: catalog}
	}
	return schemas, nil
}

// ListTableNames implements driver.SQLDriver. It uses SHOW TABLES and SHOW
// VIEWS, which, unlike information_schema, work in every catalog,
// hive_metastore included. Views include materialized views and metric
// views.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool,
) ([]string, error) {
	if !tables && !views {
		return []string{}, nil
	}

	var in string
	if schma != "" {
		in = " IN " + stringz.BacktickQuote(schma)
	}

	viewNames, err := queryShowNames(ctx, db, "SHOW VIEWS"+in, "viewName")
	if err != nil {
		return nil, err
	}
	if !tables {
		return mergeTableNames(nil, viewNames, false, true), nil
	}

	all, err := queryShowNames(ctx, db, "SHOW TABLES"+in, "tableName")
	if err != nil {
		return nil, err
	}
	return mergeTableNames(all, viewNames, tables, views), nil
}

// mergeTableNames returns the names of SHOW TABLES, all, which lists views
// too, and of SHOW VIEWS, viewNames, as ListTableNames does: the tables if
// tables is true, and the views if views is true. The result is sorted and
// has no duplicates. SHOW TABLES may not list every view that SHOW VIEWS
// does, so with both true, the result is the union.
func mergeTableNames(all, viewNames []string, tables, views bool) []string {
	isView := make(map[string]bool, len(viewNames))
	for _, name := range viewNames {
		isView[name] = true
	}

	set := map[string]struct{}{}
	if tables {
		for _, name := range all {
			if views || !isView[name] {
				set[name] = struct{}{}
			}
		}
	}
	if views {
		for _, name := range viewNames {
			set[name] = struct{}{}
		}
	}

	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string, colNames []string,
) ([]*sql.ColumnType, error) {
	cols := "*"
	if len(colNames) > 0 {
		cols = strings.Join(langz.Apply(colNames, stringz.BacktickQuote), driver.Comma)
	}

	query := "SELECT " + cols + " FROM " + stringz.BacktickQuote(tblName) + " WHERE 1=0"
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		sqlz.CloseRows(lg.FromContext(ctx), rows)
		return nil, errw(err)
	}
	if err = rows.Err(); err != nil {
		sqlz.CloseRows(lg.FromContext(ctx), rows)
		return nil, errw(err)
	}
	if err = rows.Close(); err != nil {
		return nil, errw(err)
	}
	return colTypes, nil
}

// Truncate implements driver.SQLDriver.
func (d *driveri) Truncate(_ context.Context, _ *source.Source, _ string, _ bool) (int64, error) {
	return 0, errUnsupported("truncate")
}

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(_ context.Context, _ sqlz.DB, _ string) error {
	return errUnsupported("create schema")
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(_ context.Context, _ sqlz.DB, _ string) error {
	return errUnsupported("drop schema")
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(_ context.Context, _ sqlz.DB, _ *schema.Table) error {
	return errUnsupported("create table")
}

// CopyTable implements driver.SQLDriver.
func (d *driveri) CopyTable(_ context.Context, _ sqlz.DB, _, _ tablefq.T, _ bool) (int64, error) {
	return 0, errUnsupported("copy table")
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(_ context.Context, _ sqlz.DB, _ tablefq.T, _ bool) error {
	return errUnsupported("drop table")
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(_ context.Context, _ sqlz.DB, _, _ string) error {
	return errUnsupported("rename table")
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(_ context.Context, _ sqlz.DB, _, _ string, _ kind.Kind) error {
	return errUnsupported("add column")
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(_ context.Context, _ sqlz.DB, _, _, _ string) error {
	return errUnsupported("rename column")
}

// AlterTableColumnKinds implements driver.SQLDriver.
func (d *driveri) AlterTableColumnKinds(_ context.Context, _ sqlz.DB, _ string, _ []string, _ []kind.Kind) error {
	return errUnsupported("alter column kinds")
}

// PrepareInsertStmt implements driver.SQLDriver. Each value is bound per
// the destination column's native type (see planFor), and converted by the
// returned StmtExecer's Exec before the statement executes.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	if numRows <= 0 {
		return nil, errz.Errorf("databricks: numRows must be a positive integer but got %d", numRows)
	}
	cols, plan, err := prepareCols(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, insertSQL(destTbl, cols, plan, numRows))
	if err != nil {
		return nil, errw(err)
	}

	meta := destMeta(cols)
	return driver.NewStmtExecer(stmt, mungeFunc(destTbl, meta), newStmtExecFunc(stmt, plan.convert), meta), nil
}

// PrepareUpdateStmt implements driver.SQLDriver. The SET values are bound
// as PrepareInsertStmt binds values; the where clause's args are bound as
// is.
func (d *driveri) PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	where string,
) (*driver.StmtExecer, error) {
	cols, plan, err := prepareCols(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, updateSQL(destTbl, cols, plan, where))
	if err != nil {
		return nil, errw(err)
	}

	meta := destMeta(cols)
	return driver.NewStmtExecer(stmt, mungeFunc(destTbl, meta), newStmtExecFunc(stmt, plan.convertSet), meta), nil
}

// NewBatchInsert implements driver.SQLDriver.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, db sqlz.DB, _ *source.Source, destTbl string,
	destColNames []string,
) (*driver.BatchInsert, error) {
	return driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
}
