package bigquery

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/option"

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
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

const (
	// Type is the BigQuery driver type.
	Type = drivertype.BigQuery

	productName = "BigQuery"
)

// Provider is the BigQuery implementation of driver.Provider.
type Provider struct {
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

// driveri is the BigQuery implementation of driver.SQLDriver.
type driveri struct {
	log *slog.Logger

	// clientOpts are extra options for Google's client, for tests.
	clientOpts []option.ClientOption
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        Type,
		Description: productName,
		Doc:         "https://github.com/googleapis/google-cloud-go",
		IsSQL:       true,
	}
}

// ConnParams implements driver.SQLDriver.
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{paramBillingProject: nil, paramCredentialsFile: nil}
}

// LocationShape implements driver.SQLDriver. The project takes the place of the
// host, and the dataset that of the database name.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    Type,
		Schemes: []string{string(Type)},
		Segments: []driver.Segment{
			{Kind: driver.SegAuthority},
			{Kind: driver.SegPathName, Placeholder: "dataset"},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		Type:         Type,
		Placeholders: placeholders,
		Enquote:      enquote,
		ExecModeFor:  execModeFor,
		ClassifyFunc: classifyFunc,
		Ops:          dialect.DefaultOps(),
		Joins:        jointype.All(),

		// BigQuery allows 10,000 parameters in a query.
		MaxBatchValues: 10000,

		// A BIGNUMERIC has at least 38 digits on either side of the point.
		IngestDecimal: kind.DecimalRange{IntegerDigits: 38, FractionalDigits: 38},

		Catalog:        true,
		CatalogConnect: true,
		TxSupport:      dialect.TxNone,
		StableRead: dialect.StableRead{
			OrderByColumns: true,
			Unsortable:     unsortableType,
			SortType:       sortType,
		},
	}
}

// placeholders returns positional "?" placeholders. For example,
// placeholders(2, 3) returns "(?, ?), (?, ?), (?, ?)".
func placeholders(numCols, numRows int) string {
	list := func(s string, n int) string {
		return strings.TrimSuffix(strings.Repeat(s+driver.Comma, n), driver.Comma)
	}
	return list("("+list("?", numCols)+")", numRows)
}

// classifyFunc implements dialect.Dialect.ClassifyFunc.
func classifyFunc(name string, _ int) ast.FuncClass {
	switch name {
	case "any_value", "approx_count_distinct", "approx_quantiles", "approx_top_count", "approx_top_sum",
		"array_agg", "array_concat_agg", "bit_and", "bit_or", "bit_xor", "corr", "countif", "covar_pop", "covar_samp",
		"grouping", "logical_and", "logical_or", "max_by", "min_by", "st_centroid_agg", "st_extent", "st_union_agg",
		"stddev", "stddev_pop", "stddev_samp", "string_agg", "var_pop", "var_samp", "variance":
		return ast.FuncAggregate
	case "percentile_cont", "percentile_disc", "st_clusterdbscan":
		// These need an OVER clause. In other databases, the percentiles don't.
		return ast.FuncWindow
	default:
		return dialect.DefaultFuncClass(name)
	}
}

// unsortableType implements dialect.StableRead.Unsortable, for a type name as
// returned by typeName.
func unsortableType(colType string) bool {
	return colType == "JSON" || colType == "GEOGRAPHY" ||
		strings.HasPrefix(colType, "ARRAY<") || strings.HasPrefix(colType, "STRUCT<")
}

// sortType implements dialect.StableRead.SortType. It drops the parameters of
// the type, so that STRING(10) sorts like STRING. In a type that can be sorted,
// nothing follows them.
func sortType(colType string) string {
	base, _, _ := strings.Cut(colType, "(")
	return base
}

// Renderer implements driver.SQLDriver.
func (d *driveri) Renderer() *render.Renderer {
	return newRenderer()
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// ExecErrClassifier implements driver.ExecErrClassifierProvider.
func (d *driveri) ExecErrClassifier() driver.ExecErrClassifier {
	return classifyExecErr
}

// ValidateSource implements driver.Driver. The canonical form of a location has
// an absolute credentials_file path: see canonicalLocation. A location that's
// wholly a placeholder is checked when the source is opened.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type != Type {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", Type, src.Type)
	}

	if spans, err := secret.RefSpans(src.Location); err == nil && len(spans) == 1 &&
		spans[0] == [2]int{0, len(src.Location)} {
		return src, nil
	}

	loc, err := canonicalLocation(src.Location, os.UserHomeDir, os.Getwd)
	if err != nil {
		return nil, err
	}

	src = src.Clone()
	src.Location = loc
	return src, nil
}

// configFor returns the connector's config for src. The options in ctx (the
// global config) are merged under src.Options (the source config and command
// flags).
//
// A catalog or schema in src overrides the location's project or dataset, but
// not the billing project. The location's dataset belongs to its own project,
// so with a catalog alone there's no default dataset.
func (d *driveri) configFor(ctx context.Context, src *source.Source) (config, error) {
	info, err := parseLocation(src.Location)
	if err != nil {
		return config{}, errz.Wrapf(err, "open %s", src.Handle)
	}
	if src.Catalog != "" {
		info.Project, info.Dataset = src.Catalog, ""
	}
	if src.Schema != "" {
		info.Dataset = src.Schema
	}

	o := options.Merge(options.FromContext(ctx), src.Options)
	return config{locInfo: info, Handle: src.Handle, MaxBytesBilled: int64(OptMaxBytesBilled.Get(o))}, nil
}

// doOpen returns a DB for src. It makes no request.
func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	cfg, err := d.configFor(ctx, src)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(newConnector(cfg, d.clientOpts...))
	driver.ConfigureDB(ctx, db, src.Options)
	return db, nil
}

// Open implements driver.Driver. A dataset that doesn't exist isn't an error,
// because sq opens a source before it checks that the schema exists.
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, src)
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return nil, err
	}
	// DBSemver always fails, so this pings the connection.
	if _, err = driver.OpeningPing(ctx, src, db, d.DBSemver); err != nil {
		return nil, err
	}
	return &grip{log: d.log, db: db, src: src, drvr: d}, nil
}

// Ping implements driver.Driver. Unlike Open, it returns a driver.NotExistError
// if the dataset or project doesn't exist. It bills nothing.
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	err = withConnector(ctx, db, func(c *connector) error {
		if c.cfg.Dataset == "" {
			// Connecting doesn't fail if the project doesn't exist.
			return checkProject(ctx, c.client, c.cfg.Project)
		}
		_, mdErr := c.dataset().Metadata(ctx)
		return errw(mdErr)
	})
	return errz.Wrapf(err, "ping %s", src.Handle)
}

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, _ map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	names := make([]string, len(colTypes))
	for i, colType := range colTypes {
		names[i] = colType.Name()
	}
	munged, err := driver.MungeResultColNames(ctx, names)
	if err != nil {
		return nil, nil, err
	}

	recMeta := make(record.Meta, len(colTypes))
	for i, colType := range colTypes {
		knd := kindOfColumn(ctx, colType.Name(), colType.DatabaseTypeName())
		recMeta[i] = record.NewFieldMeta(record.NewColumnTypeData(colType, knd), munged[i])
	}

	newRecord := func(row []any) (record.Record, error) {
		rec, skipped := driver.NewRecordFromScanRow(recMeta, row, nil)
		if len(skipped) > 0 {
			i := skipped[0]
			return nil, errz.Errorf("bigquery: column {%s}: unhandled value type {%T}", recMeta[i].Name(), rec[i])
		}
		return rec, nil
	}
	return recMeta, newRecord, nil
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string, colNames []string,
) ([]*sql.ColumnType, error) {
	cols := "*"
	if len(colNames) > 0 {
		cols = strings.Join(langz.Apply(colNames, enquote), driver.Comma)
	}
	// The alias is for a column with the table's name: see newRenderer.
	rows, err := db.QueryContext(ctx,
		"SELECT "+cols+" FROM "+enquote(tblName)+" AS "+enquote(fromAliasPrefix+tblName)+" WHERE FALSE")
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)
	colTypes, err := rows.ColumnTypes()
	if err != nil {
		return nil, errw(err)
	}
	return colTypes, errw(rows.Err())
}

// noColRe matches BigQuery's error for a query whose first result column, right
// after "SELECT ", is a name that nothing has.
var noColRe = regexp.MustCompile(`(?s)^Unrecognized name: .* at \[1:8\]$`)

// inputHasCol implements render.Renderer.InputHasCol. BigQuery bills nothing for
// the query.
func inputHasCol(ctx context.Context, db sqlz.DB, from, name string) (bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+enquote(name)+" "+from+" WHERE FALSE")
	if err == nil {
		defer sqlz.CloseRows(lg.FromContext(ctx), rows)
		return true, errw(rows.Err())
	}
	if reason, msg := queryErrInfo(err); reason == reasonInvalidQuery && noColRe.MatchString(msg) {
		return false, nil
	}
	return false, errw(err)
}

// DBSemver implements driver.SQLDriver. It always returns an error, without any
// request, because BigQuery has no version.
func (d *driveri) DBSemver(context.Context, sqlz.DB) (string, error) {
	return "", unavailable("server version", driver.ReasonDBMS)
}

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (project string, err error) {
	err = withConnector(ctx, db, func(c *connector) error {
		project = c.cfg.Project
		return nil
	})
	return project, err
}

// CurrentSchema implements driver.SQLDriver. It returns an empty string if the
// source has no default dataset.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (dataset string, err error) {
	err = withConnector(ctx, db, func(c *connector) error {
		dataset = c.cfg.Dataset
		return nil
	})
	return dataset, err
}

// CatalogExists implements driver.SQLDriver. A project whose datasets the user
// may not list counts as existing, since the user may have access to one of
// them.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}
	exists := false
	err := withConnector(ctx, db, func(c *connector) error {
		err := checkProject(ctx, c.client, catalog)
		switch {
		case httpCode(err) == http.StatusNotFound:
			return nil
		case httpCode(err) == http.StatusBadRequest && httpReason(err) == reasonInvalid:
			// The catalog isn't a valid project ID, so there's no such project.
			return nil
		case httpCode(err) == http.StatusForbidden && httpReason(err) == reasonAccessDenied:
			err = nil
		}
		exists = err == nil
		return errw(err)
	})
	return exists, err
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}
	exists := false
	err := withConnector(ctx, db, func(c *connector) error {
		_, err := c.client.DatasetInProject(c.cfg.Project, schma).Metadata(ctx)
		if httpCode(err) == http.StatusNotFound {
			return nil
		}
		exists = err == nil
		return errw(err)
	})
	return exists, err
}

// unavailable returns the error for a feature that the driver, or BigQuery,
// doesn't have.
func unavailable(feature string, reason driver.FeatureUnavailableReason) error {
	return errz.Err(&driver.FeatureUnavailableError{
		Driver:  Type,
		Feature: feature,
		Reason:  reason,
		DBMS:    productName,
	}, errz.Skip(1))
}

// ListCatalogs implements driver.SQLDriver. It returns only the current project.
// The API's list of projects has only those that the user belongs to, and so
// leaves out others that the user can read, such as public ones.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	project, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	return []string{project}, nil
}

// ListSchemas implements driver.SQLDriver. It lists the datasets of the current
// project, sorted.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) (names []string, err error) {
	err = withConnector(ctx, db, func(c *connector) error {
		names, err = listDatasets(ctx, c)
		return err
	})
	return names, err
}

// ListSchemaMetadata implements driver.SQLDriver. It lists the same datasets as
// ListSchemas. Their owners aren't reported.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	project, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	names, err := d.ListSchemas(ctx, db)
	if err != nil {
		return nil, err
	}
	schemas := make([]*metadata.Schema, len(names))
	for i, name := range names {
		schemas[i] = &metadata.Schema{Name: name, Catalog: project}
	}
	return schemas, nil
}

// ListTableNames implements driver.SQLDriver. The names are sorted. Views
// include materialized views, and tables include external tables and snapshots.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool,
) ([]string, error) {
	names := []string{}
	if !tables && !views {
		return names, nil
	}
	err := withConnector(ctx, db, func(c *connector) error {
		if schma == "" {
			if err := requireDataset(c); err != nil {
				return err
			}
			schma = c.cfg.Dataset
		}
		tbls, err := listTables(ctx, c, schma)
		if err != nil {
			return err
		}
		for _, tbl := range tbls {
			isTable := canonicalTableType(tbl.typ) == sqlz.TableTypeTable
			if isTable && tables || !isTable && views {
				names = append(names, tbl.name)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return names, nil
}

// TableExists implements driver.SQLDriver. It returns true for a view too. The
// case of tbl matters.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	if tbl == "" {
		return false, nil
	}
	exists := false
	err := withConnector(ctx, db, func(c *connector) error {
		if err := requireDataset(c); err != nil {
			return err
		}
		_, err := c.dataset().Table(tbl).Metadata(ctx, bigquery.WithMetadataView(bigquery.BasicMetadataView))
		if httpCode(err) == http.StatusNotFound {
			return nil
		}
		exists = err == nil
		return errw(err)
	})
	return exists, err
}

// DBProperties implements driver.SQLDriver. It always returns an empty map,
// without any request, because BigQuery has no server properties. That isn't an
// error, since "sq diff --all" compares the properties of any two sources.
func (d *driveri) DBProperties(context.Context, sqlz.DB) (map[string]any, error) {
	return map[string]any{}, nil
}

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(context.Context, sqlz.DB, string, []string, int) (*driver.StmtExecer, error) {
	return nil, unavailable("inserting rows", driver.ReasonDriver)
}

// NewBatchInsert implements driver.SQLDriver.
func (d *driveri) NewBatchInsert(context.Context, string, sqlz.DB, *source.Source, string, []string,
) (*driver.BatchInsert, error) {
	return nil, unavailable("inserting rows", driver.ReasonDriver)
}

// PrepareUpdateStmt implements driver.SQLDriver.
func (d *driveri) PrepareUpdateStmt(context.Context, sqlz.DB, string, []string, string) (*driver.StmtExecer, error) {
	return nil, unavailable("updating rows", driver.ReasonDriver)
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(context.Context, sqlz.DB, *schema.Table) error {
	return unavailable("creating a table", driver.ReasonDriver)
}

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(context.Context, sqlz.DB, string) error {
	return unavailable("creating a schema", driver.ReasonDriver)
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(context.Context, sqlz.DB, string) error {
	return unavailable("dropping a schema", driver.ReasonDriver)
}

// Truncate implements driver.SQLDriver.
func (d *driveri) Truncate(context.Context, *source.Source, string, bool) (int64, error) {
	return 0, unavailable("truncating a table", driver.ReasonDriver)
}

// CopyTable implements driver.SQLDriver.
func (d *driveri) CopyTable(context.Context, sqlz.DB, tablefq.T, tablefq.T, bool) (int64, error) {
	return 0, unavailable("copying a table", driver.ReasonDriver)
}

// DropTable implements driver.SQLDriver. BigQuery bills nothing for it.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	stmt := "DROP TABLE "
	if ifExists {
		stmt += "IF EXISTS "
	}
	_, err := db.ExecContext(ctx, stmt+tbl.Render(enquote))
	return errw(err)
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(context.Context, sqlz.DB, string, string) error {
	return unavailable("renaming a table", driver.ReasonDriver)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(context.Context, sqlz.DB, string, string, kind.Kind) error {
	return unavailable("adding a column", driver.ReasonDriver)
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(context.Context, sqlz.DB, string, string, string) error {
	return unavailable("renaming a column", driver.ReasonDriver)
}

// AlterTableColumnKinds implements driver.SQLDriver.
func (d *driveri) AlterTableColumnKinds(context.Context, sqlz.DB, string, []string, []kind.Kind) error {
	return unavailable("changing the type of a column", driver.ReasonDriver)
}
