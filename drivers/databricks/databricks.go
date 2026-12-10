package databricks

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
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
func (d *driveri) RecordMeta(_ context.Context, _ []*sql.ColumnType, _ map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	return nil, nil, errUnsupported("record meta")
}

// Open implements driver.Driver.
func (d *driveri) Open(_ context.Context, _ *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	return nil, errUnsupported("open")
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type != Type {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", Type, src.Type)
	}
	return src, nil
}

// Ping implements driver.Driver.
func (d *driveri) Ping(_ context.Context, _ *source.Source, _ driver.AccessMode) error {
	return errUnsupported("ping")
}

// DBProperties implements driver.SQLDriver.
func (d *driveri) DBProperties(_ context.Context, _ sqlz.DB) (map[string]any, error) {
	return nil, errUnsupported("db properties")
}

// DBSemver implements driver.SQLDriver.
func (d *driveri) DBSemver(_ context.Context, _ sqlz.DB) (string, error) {
	return "", errUnsupported("db semver")
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(_ context.Context, _ sqlz.DB, _ string) (bool, error) {
	return false, errUnsupported("table exists")
}

// CatalogExists implements driver.SQLDriver.
func (d *driveri) CatalogExists(_ context.Context, _ sqlz.DB, _ string) (bool, error) {
	return false, errUnsupported("catalog exists")
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(_ context.Context, _ sqlz.DB, _ string) (bool, error) {
	return false, errUnsupported("schema exists")
}

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(_ context.Context, _ sqlz.DB) (string, error) {
	return "", errUnsupported("current catalog")
}

// CurrentSchema implements driver.SQLDriver.
func (d *driveri) CurrentSchema(_ context.Context, _ sqlz.DB) (string, error) {
	return "", errUnsupported("current schema")
}

// ListCatalogs implements driver.SQLDriver.
func (d *driveri) ListCatalogs(_ context.Context, _ sqlz.DB) ([]string, error) {
	return nil, errUnsupported("list catalogs")
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(_ context.Context, _ sqlz.DB) ([]string, error) {
	return nil, errUnsupported("list schemas")
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(_ context.Context, _ sqlz.DB) ([]*metadata.Schema, error) {
	return nil, errUnsupported("list schema metadata")
}

// ListTableNames implements driver.SQLDriver.
func (d *driveri) ListTableNames(_ context.Context, _ sqlz.DB, _ string, _, _ bool) ([]string, error) {
	return nil, errUnsupported("list table names")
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
