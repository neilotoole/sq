package databricks

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"slices"
	"strings"

	_ "github.com/databricks/databricks-sql-go" // Databricks driver
	dbxlogger "github.com/databricks/databricks-sql-go/logger"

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

func init() { //nolint:gochecknoinits
	// databricks-sql-go logs zerolog JSON to stderr by default. sq doesn't
	// want that on its own stderr, so turn it off.
	_ = dbxlogger.SetLogLevel("disabled")
	dbxlogger.SetLogOutput(io.Discard)
}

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
	_ driver.Provider  = (*Provider)(nil)
	_ driver.SQLDriver = (*driveri)(nil)
)

// driveri is the Databricks implementation of driver.SQLDriver. It's
// read-only: every write method returns an error wrapping
// errors.ErrUnsupported.
type driveri struct {
	log *slog.Logger
}

// ConnParams implements driver.SQLDriver. Completion of connection params
// isn't supported yet, so it returns an empty map.
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    Type,
		Schemes: []string{"databricks"},
		Segments: []driver.Segment{
			{Kind: driver.SegCredentials},
			{Kind: driver.SegAuthority},
			{Kind: driver.SegPathName, Optional: true, Placeholder: "sql/1.0/warehouses/id"},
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
		ExecModeFor:    dialect.DefaultExecModeFor,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		Joins:          jointype.All(),
		Catalog:        true,
	}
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
	r := render.NewDefaultRenderer()
	r.FunctionNames[ast.FuncNameSchema] = "current_schema"
	r.FunctionNames[ast.FuncNameCatalog] = "current_catalog"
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
	return recMeta, getNewRecordFunc(recMeta), nil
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

// Ping implements driver.Driver.
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	return errz.Wrapf(db.PingContext(ctx), "ping %s", src.Handle)
}

// DBProperties implements driver.SQLDriver. It returns an empty map for now.
func (d *driveri) DBProperties(_ context.Context, _ sqlz.DB) (map[string]any, error) {
	return map[string]any{}, nil
}

// DBSemver implements driver.SQLDriver.
func (d *driveri) DBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	return getDBSemver(ctx, db)
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	const query = `SELECT count(*) FROM information_schema.tables
WHERE table_schema = current_schema() AND table_name = ?`
	return queryExists(ctx, db, query, tbl)
}

// CatalogExists implements driver.SQLDriver.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}
	catalogs, err := d.ListCatalogs(ctx, db)
	if err != nil {
		return false, err
	}
	return slices.Contains(catalogs, catalog), nil
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}
	const query = `SELECT count(*) FROM information_schema.schemata WHERE schema_name = ?`
	return queryExists(ctx, db, query, schma)
}

// queryExists runs query, which must return a single count, and reports
// whether the count is greater than zero.
func queryExists(ctx context.Context, db sqlz.DB, query string, args ...any) (bool, error) {
	var count int64
	if err := db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return false, errw(err)
	}
	return count > 0, nil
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
// current catalog.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	return queryStrings(ctx, db, `SELECT schema_name FROM information_schema.schemata ORDER BY schema_name`)
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(_ context.Context, _ sqlz.DB) ([]*metadata.Schema, error) {
	return nil, errUnsupported("list schema metadata")
}

// ListTableNames implements driver.SQLDriver.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool,
) ([]string, error) {
	if !tables && !views {
		return []string{}, nil
	}

	query := `SELECT table_name FROM information_schema.tables WHERE table_schema = `
	var args []any
	if schma == "" {
		query += `current_schema()`
	} else {
		query += `?`
		args = append(args, schma)
	}

	switch {
	case tables && !views:
		query += ` AND table_type NOT LIKE '%VIEW'`
	case views && !tables:
		query += ` AND table_type LIKE '%VIEW'`
	}
	query += ` ORDER BY table_name`

	names, err := queryStrings(ctx, db, query, args...)
	if err != nil {
		return nil, err
	}
	if names == nil {
		names = []string{}
	}
	return names, nil
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(_ context.Context, _ sqlz.DB, _ string, _ []string) ([]*sql.ColumnType, error) {
	return nil, errUnsupported("table column types")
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

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(_ context.Context, _ sqlz.DB, _ string, _ []string, _ int,
) (*driver.StmtExecer, error) {
	return nil, errUnsupported("insert")
}

// PrepareUpdateStmt implements driver.SQLDriver.
func (d *driveri) PrepareUpdateStmt(_ context.Context, _ sqlz.DB, _ string, _ []string, _ string,
) (*driver.StmtExecer, error) {
	return nil, errUnsupported("update")
}

// NewBatchInsert implements driver.SQLDriver.
func (d *driveri) NewBatchInsert(_ context.Context, _ string, _ sqlz.DB, _ *source.Source, _ string, _ []string,
) (*driver.BatchInsert, error) {
	return nil, errUnsupported("batch insert")
}
