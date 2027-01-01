package cassandra

import (
	"context"
	"database/sql"
	"log/slog"
	"net"
	"slices"
	"strings"

	gocql "github.com/apache/cassandra-gocql-driver/v2"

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
	// Type is the Cassandra driver type.
	Type = drivertype.Cassandra

	productName = "Apache Cassandra"
)

// Provider is the Cassandra implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger

	// Shutdown lets the driver wait for the outcome of a write after Ctrl-C. It can be nil.
	Shutdown *shutdown.Grace
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != Type {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}
	return &driveri{log: p.Log, shutdown: p.Shutdown}, nil
}

var (
	_ driver.Provider                  = (*Provider)(nil)
	_ driver.SQLDriver                 = (*driveri)(nil)
	_ driver.ExecErrClassifierProvider = (*driveri)(nil)
	_ driver.QueryWriteDetector        = (*driveri)(nil)
)

// driveri is the Cassandra implementation of driver.SQLDriver.
type driveri struct {
	log      *slog.Logger
	shutdown *shutdown.Grace

	// resolver looks up hosts. If it's nil, that's as net.DefaultResolver does.
	resolver *net.Resolver
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        Type,
		Description: productName,
		Doc:         "https://github.com/apache/cassandra-gocql-driver",
		IsSQL:       true,
		DefaultPort: defaultPort,
	}
}

// ConnParams implements driver.SQLDriver.
func (d *driveri) ConnParams() map[string][]string {
	return connParams()
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    Type,
		Schemes: []string{string(Type)},
		Segments: []driver.Segment{
			{Kind: driver.SegCredentials, Optional: true},
			{Kind: driver.SegAuthority},
			{Kind: driver.SegPathName, Placeholder: "keyspace"},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		Type: Type,
		Placeholders: func(numCols, _ int) string {
			// An INSERT has only one row.
			return "(" + strings.TrimSuffix(strings.Repeat("?"+driver.Comma, numCols), driver.Comma) + ")"
		},
		Enquote:        stringz.DoubleQuote,
		ExecModeFor:    execModeFor,
		ClassifyFunc:   func(name string, _ int) ast.FuncClass { return dialect.DefaultFuncClass(name) },
		Ops:            dialect.DefaultOps(),
		Joins:          jointype.All(),
		MaxBatchValues: 1,
		TxSupport:      dialect.TxNone,

		IsRowsAffectedUnsupported: true,
	}
}

// Renderer implements driver.SQLDriver. It isn't used for SLQ, which
// PlanTableRead plans.
func (d *driveri) Renderer() *render.Renderer {
	return render.NewDefaultRenderer()
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// ExecErrClassifier implements driver.ExecErrClassifierProvider.
func (d *driveri) ExecErrClassifier() driver.ExecErrClassifier {
	return classifyExecErr
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != Type {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", Type, src.Type())
	}
	refs, err := src.Location.Refs()
	if err != nil {
		return nil, errz.Err(err)
	}
	if len(refs) > 0 {
		// The location is checked when it's opened, with its secrets.
		return src, nil
	}
	_, err = clusterConfig(src.Location.Reveal(), src.Schema)
	return src, err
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

// connInput returns the config that doOpen builds its gocql connector from.
func connInput(src *source.Source) (*gocql.ClusterConfig, error) {
	return clusterConfig(src.Location.Reveal(), src.Schema)
}

func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	cfg, err := connInput(src)
	if err != nil {
		return nil, err
	}
	timeout := driver.OptConnOpenTimeout.Get(options.Merge(options.FromContext(ctx), src.Options))
	if err = useOnlyHosts(ctx, d.resolver, cfg, timeout); err != nil {
		return nil, err
	}
	db := sql.OpenDB(newConnector(cfg, d.log, d.shutdown))
	driver.ConfigureDB(ctx, db, src.Options)
	return db, nil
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
		knd := kindFromType(colType.DatabaseTypeName())
		ctd := record.NewColumnTypeData(colType, knd)
		ctd.Nullable, ctd.HasNullable = true, true
		ctd.ScanType = scanType(knd)
		recMeta[i] = record.NewFieldMeta(ctd, munged[i])
	}

	newRecord := func(row []any) (record.Record, error) {
		rec, skipped := driver.NewRecordFromScanRow(recMeta, row, nil)
		if len(skipped) > 0 {
			i := skipped[0]
			return nil, errz.Errorf("cassandra: column {%s}: unexpected value type {%T}", recMeta[i].Name(), rec[i])
		}
		return rec, nil
	}
	return recMeta, newRecord, nil
}

// TableColumnTypes implements driver.SQLDriver. It doesn't read the table.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string, colNames []string,
) ([]*sql.ColumnType, error) {
	cols := "*"
	if len(colNames) > 0 {
		cols = strings.Join(langz.Apply(colNames, stringz.DoubleQuote), driver.Comma)
	}
	rows, err := db.QueryContext(ctx, "SELECT "+cols+" FROM "+stringz.DoubleQuote(tblName), describeOnly{})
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

// CurrentSchema implements driver.SQLDriver. A schema is a keyspace.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	return currentSchema(ctx, db)
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	return listKeyspaces(ctx, db)
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	names, err := listKeyspaces(ctx, db)
	if err != nil {
		return nil, err
	}
	catalog, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	schemas := make([]*metadata.Schema, len(names))
	for i, name := range names {
		schemas[i] = &metadata.Schema{Name: name, Catalog: catalog}
	}
	return schemas, nil
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}
	names, err := listKeyspaces(ctx, db)
	return slices.Contains(names, schma), err
}

// CurrentCatalog implements driver.SQLDriver. Cassandra has no catalogs. As in
// its JDBC drivers, the cluster is the only catalog.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	return clusterName(ctx, db)
}

func clusterName(ctx context.Context, db sqlz.DB) (string, error) {
	var cluster string
	err := db.QueryRowContext(ctx, "SELECT cluster_name FROM system.local").Scan(&cluster)
	return cluster, errw(err)
}

// ListCatalogs implements driver.SQLDriver: see CurrentCatalog.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	cluster, err := d.CurrentCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	return []string{cluster}, nil
}

// CatalogExists implements driver.SQLDriver: see CurrentCatalog.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	cluster, err := d.CurrentCatalog(ctx, db)
	return err == nil && catalog == cluster, err
}

// ListTableNames implements driver.SQLDriver. A view is a materialized view.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool,
) ([]string, error) {
	names := []string{}
	if !tables && !views {
		return names, nil
	}
	keyspace, err := keyspaceOr(ctx, db, schma)
	if err != nil {
		return nil, err
	}
	rows, err := loadTableRows(ctx, db, keyspace, "")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if isView := row.tableType == sqlz.TableTypeMaterializedView; (isView && views) || (!isView && tables) {
			names = append(names, row.name)
		}
	}
	return names, nil
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	if tbl == "" {
		return false, nil
	}
	keyspace, err := keyspaceOr(ctx, db, "")
	if err != nil {
		return false, err
	}
	rows, err := loadTableRows(ctx, db, keyspace, tbl)
	return len(rows) > 0, err
}

// DBProperties implements driver.SQLDriver.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return getDBProperties(ctx, db)
}

// DBSemver implements driver.SQLDriver.
func (d *driveri) DBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	version, err := releaseVersion(ctx, db)
	if err != nil {
		return "", err
	}
	return parseSemver(version)
}

// unsupported returns the error for an operation that the driver doesn't
// implement, or that Cassandra doesn't have.
func unsupported(feature string, reason driver.FeatureUnavailableReason) error {
	return errz.Err(&driver.FeatureUnavailableError{
		Driver:  Type,
		Feature: feature,
		Reason:  reason,
		DBMS:    productName,
	}, errz.Skip(1))
}

// CreateTable implements driver.SQLDriver. Every Cassandra table needs a
// primary key, which decides the queries that the table can serve, and tblDef
// doesn't say what it should be.
func (d *driveri) CreateTable(_ context.Context, _ sqlz.DB, tblDef *schema.Table) error {
	err := unsupported("creating table "+stringz.DoubleQuote(tblDef.Name), driver.ReasonDriver)
	return errz.WithHuman(err, `table "`+tblDef.Name+`" doesn't exist, and sq can't create a Cassandra table, `+
		`since it can't choose a primary key`)
}

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(context.Context, sqlz.DB, string) error {
	return unsupported("creating a keyspace", driver.ReasonDriver)
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(context.Context, sqlz.DB, string) error {
	return unsupported("dropping a keyspace", driver.ReasonDriver)
}

// Truncate implements driver.SQLDriver.
func (d *driveri) Truncate(context.Context, *source.Source, string, bool) (int64, error) {
	return 0, unsupported("truncating a table", driver.ReasonDriver)
}

// CopyTable implements driver.SQLDriver.
func (d *driveri) CopyTable(context.Context, sqlz.DB, tablefq.T, tablefq.T, bool) (int64, error) {
	return 0, unsupported("copying a table", driver.ReasonDriver)
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(context.Context, sqlz.DB, tablefq.T, bool) error {
	return unsupported("dropping a table", driver.ReasonDriver)
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(context.Context, sqlz.DB, string, string) error {
	return unsupported("renaming a table", driver.ReasonDBMS)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(context.Context, sqlz.DB, string, string, kind.Kind) error {
	return unsupported("adding a column", driver.ReasonDriver)
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(context.Context, sqlz.DB, string, string, string) error {
	return unsupported("renaming a column", driver.ReasonDriver)
}

// AlterTableColumnKinds implements driver.SQLDriver.
func (d *driveri) AlterTableColumnKinds(context.Context, sqlz.DB, string, []string, []kind.Kind) error {
	return unsupported("changing the type of a column", driver.ReasonDBMS)
}
