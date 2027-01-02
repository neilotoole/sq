// Package postgres implements the sq driver for postgres.
package postgres

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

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
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Provider is the postgres implementation of driver.Provider.
type Provider struct {
	Log *slog.Logger

	// Scrubber gets the password that pgx connects with, which can be from
	// outside the location, such as from PGPASSWORD or ~/.pgpass. It can be nil.
	Scrubber *secret.Scrubber

	// Shutdown gives the driver time to cancel a statement when the user
	// interrupts sq. It can be nil.
	Shutdown *shutdown.Grace
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.Pg {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log, scrubber: p.Scrubber, shutdown: p.Shutdown}, nil
}

var (
	_ driver.SQLDriver          = (*driveri)(nil)
	_ driver.QueryWriteDetector = (*driveri)(nil)
)

// driveri is the postgres implementation of driver.Driver.
type driveri struct {
	log      *slog.Logger
	scrubber *secret.Scrubber
	shutdown *shutdown.Grace

	// schema is the schema override of the source that the driver was opened
	// for, or empty. The session's search_path has it first, but then has the
	// user's own path. So an unqualified name can find a table in public
	// instead, if the schema doesn't exist or doesn't have that table. Thus
	// statements name the schema: see qualify. It's set only on the driver that a
	// grip returns, not on the one that Provider returns.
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
// an override. Otherwise it returns tbl unchanged, and Postgres finds an
// unqualified name via the search_path.
func (d *driveri) qualify(tbl tablefq.T) tablefq.T {
	if tbl.Schema == "" {
		tbl.Schema = d.schema
	}
	return tbl
}

// ConnParams implements driver.SQLDriver.
func (d *driveri) ConnParams() map[string][]string {
	// https://www.postgresql.org/docs/current/libpq-connect.html#LIBPQ-PARAMKEYWORDS
	return map[string][]string{
		"channel_binding":           {"prefer", "require", "disable"},
		"connect_timeout":           {"2"},
		"application_name":          nil,
		"fallback_application_name": nil,
		"gssencmode":                {"disable", "prefer", "require"},
		"sslmode":                   {"disable", "allow", "prefer", "require", "verify-ca", "verify-full"},
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.Pg,
		Schemes: []string{"postgres"},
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

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.Pg,
		Description: "PostgreSQL",
		Doc:         "https://github.com/jackc/pgx",
		IsSQL:       true,
		DefaultPort: 5432,
	}
}

func classifyFunc(name string, _ int) ast.FuncClass {
	switch name {
	case "array_agg", "string_agg", "json_agg", "jsonb_agg", "json_object_agg",
		"jsonb_object_agg", "xmlagg", "bool_and", "bool_or", "every", "bit_and", "bit_or",
		"bit_xor", "stddev", "stddev_pop", "stddev_samp", "variance", "var_pop", "var_samp",
		"corr", "covar_pop", "covar_samp":
		return ast.FuncAggregate
	default:
		return dialect.DefaultFuncClass(name)
	}
}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		// Unconstrained DECIMAL limits from https://www.postgresql.org/docs/current/datatype-numeric.html.
		IngestDecimal:  kind.DecimalRange{IntegerDigits: 131072, FractionalDigits: 16383},
		ClassifyFunc:   classifyFunc,
		Type:           drivertype.Pg,
		Placeholders:   placeholders,
		Enquote:        stringz.DoubleQuote,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    dialect.DefaultExecModeFor,
		Joins:          jointype.All(),
		Catalog:        true,
		StoresUTC:      true,
		StableRead:     dialect.StableRead{TxStmts: stableReadTxStmts},
	}
}

// stableReadTxStmts make a sequential scan of a table start at the table's
// first block, and run without parallel workers, so that two reads of the
// table return its rows in the same order:
//
//   - With synchronize_seqscans on (the default), a scan of a table larger
//     than a quarter of shared_buffers can start where an earlier scan of the
//     same table stopped, or join a concurrent scan. A session with the setting
//     off neither uses nor records the shared scan position.
//   - The planner can choose a parallel sequential scan, whose workers return
//     rows in whatever order they read them. It rarely does for a plain read of
//     a whole table, but a server tuned for parallel queries can.
//
// Each setting lasts until the end of the transaction, and is set only if
// the server has it (see stableReadSetting). See dialect.StableRead and
// sq#1598.
//
// DISCARD PLANS then makes the server plan the query under the settings. In
// its default query mode, pgx keeps each query as a prepared statement on its
// connection, and the server keeps the plan of a prepared statement that has no parameters, even
// when a setting changes. Without DISCARD PLANS, a connection that read the
// table before, outside the transaction, would read it again with that plan,
// parallel workers included. The plan made under the settings stays cached
// after the transaction ends: a later read of the table on the server
// connection can run without parallel workers, until the server plans it
// again, and a pooler such as PgBouncer can give that connection to another
// client.
//
// The settings cover a sequential scan of a table, not every query:
//
//   - They don't choose the plan. If the planner reads the table another way,
//     the rows come back in that plan's order: with enable_seqscan off, a
//     table that has an index on all its columns is read by an index-only
//     scan, in the index's order.
//   - A view can still return its rows in a different order each time: a
//     UNION ALL over postgres_fdw foreign tables on different foreign servers,
//     with async_capable set, returns each table's rows as they arrive.
var stableReadTxStmts = []string{
	stableReadSetting("synchronize_seqscans", "off"),
	stableReadSetting("max_parallel_workers_per_gather", "0"),
	"DISCARD PLANS",
}

// stableReadSetting returns a statement that sets the server setting name to
// value until the end of the transaction, as SET LOCAL does, so that the
// setting can't stay on a pooled connection or affect other sessions.
//
// Unlike SET LOCAL, which fails with "unrecognized configuration parameter"
// if the server doesn't have the setting, the statement then does nothing:
// it sets the setting from its row in pg_settings, and there is none. Not
// every server has every setting: PostgreSQL 9.5 has no
// max_parallel_workers_per_gather.
func stableReadSetting(name, value string) string {
	return "SELECT pg_catalog.set_config(name, " + stringz.SingleQuote(value) +
		", true) FROM pg_catalog.pg_settings WHERE name = " + stringz.SingleQuote(name)
}

func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)

	n := 1
	var sb strings.Builder
	for i := range numRows {
		sb.Reset()
		sb.WriteRune('(')
		for j := 1; j <= numCols; j++ {
			sb.WriteRune('$')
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
	r.FunctionNames[ast.FuncNameSchema] = "current_schema"
	r.FunctionNames[ast.FuncNameCatalog] = "current_database"
	// avg() returns a portable float64 instead of Postgres's native numeric
	// (which sq surfaces as a decimal.Decimal). See issue #594.
	r.FunctionOverrides[ast.FuncNameAvg] = render.FuncOverrideCastResult("DOUBLE PRECISION")
	// sum() returns a decimal across all drivers (issue #839). Postgres already
	// computes sum(int) as bigint and sum(numeric) as numeric losslessly; the
	// cast to unconstrained NUMERIC unifies the surfaced type as decimal without
	// constraining precision or scale.
	r.FunctionOverrides[ast.FuncNameSum] = render.FuncOverrideCastResult("NUMERIC")
	render.RegisterILikeFamily(r)
	r.QuoteString = quoteString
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

func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	log := lg.FromContext(ctx)
	ctx = options.NewContext(ctx, src.Options)
	poolCfg, err := getPoolConfig(src, false)
	if err != nil {
		return nil, err
	}
	registerPassword(d.scrubber, &poolCfg.ConnConfig.Config)

	var opts []stdlib.OptionOpenDB
	if src.Schema != "" {
		opts = append(opts, stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
			// Connections can open at the same time, so this must not assign to
			// doOpen's variables.
			var oldSearchPath string
			if err := conn.QueryRow(ctx, "SHOW search_path").Scan(&oldSearchPath); err != nil {
				return errw(err)
			}

			newSearchPath := stringz.DoubleQuote(src.Schema)
			if oldSearchPath != "" {
				newSearchPath += ", " + oldSearchPath
			}

			logSearchPathChange(log, src, poolCfg.ConnString(), oldSearchPath, newSearchPath)

			_, err := conn.Exec(ctx, "SET search_path TO "+newSearchPath)
			return errw(err)
		}))
	}

	poolCfg.ConnConfig.ConnectTimeout = driver.OptConnOpenTimeout.Get(src.Options)

	poolCfg.ConnConfig.BuildContextWatcherHandler = d.newCancelHandler

	pgxConnector := stdlib.GetConnector(*poolCfg.ConnConfig, opts...)
	if n, _ := countHostsWithAt(poolCfg.ConnConfig); n > 0 || src.Location.Ambiguous() {
		pgxConnector = redactingConnector{pgxConnector}
	}
	db := sql.OpenDB(connector{Connector: pgxConnector, grace: d.shutdown})
	driver.ConfigureDB(ctx, db, src.Options)

	return db, nil
}

// registerPassword adds the password in cfg to s, unless it's the same as the
// user, the database, a host or "postgres", because an error has to be able to
// name those. pgx can get the password from outside the location, such as from
// PGPASSWORD or ~/.pgpass.
func registerPassword(s *secret.Scrubber, cfg *pgconn.Config) {
	names := []string{cfg.User, cfg.Database, cfg.Host, string(drivertype.Pg)}
	for _, fallback := range cfg.Fallbacks {
		names = append(names, fallback.Host)
	}
	s.AddExcept(names, cfg.Password)
}

func logSearchPathChange(log *slog.Logger, src *source.Source, connString, oldSearchPath, newSearchPath string) {
	log.Debug("Setting default schema (search_path) on Postgres DB connection",
		lga.Src, src,
		lga.Conn, location.ParseLiteral(drivertype.Pg, connString).Display(),
		lga.Catalog, src.Catalog,
		lga.Schema, src.Schema,
		lga.Old, oldSearchPath,
		lga.New, newSearchPath)
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != drivertype.Pg {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", drivertype.Pg, src.Type())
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

// DBProperties implements driver.SQLDriver.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return getPgSettings(ctx, db)
}

// Truncate implements driver.Driver.
// Note that Truncate makes a separate query to determine the
// row count of tbl before executing TRUNCATE. This row count
// query is not part of a transaction with TRUNCATE, although
// possibly it should be, as the number of rows may have changed.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, reset bool) (affected int64,
	err error,
) {
	// https://www.postgresql.org/docs/9.1/sql-truncate.html

	// RESTART IDENTITY and CASCADE/RESTRICT are from pg 8.2 onwards
	// FIXME: should first check the pg version for < pg8.2 support
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return affected, errw(err)
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	// Use src's override rather than d's: d may be Provider's driver, or that of
	// another source.
	tblName := tblfmt(d.withSchema(src.Schema).qualify(tablefq.New(tbl)))

	affectedQuery := "SELECT COUNT(*) FROM " + tblName
	err = db.QueryRowContext(ctx, affectedQuery).Scan(&affected)
	if err != nil {
		return 0, errw(err)
	}

	truncateQuery := "TRUNCATE TABLE " + tblName //nolint:gosec // G202: tblName is sanitized
	if reset {
		// if reset & src.DBVersion >= 8.2
		truncateQuery += " RESTART IDENTITY" // default is CONTINUE IDENTITY
	}
	// We could add RESTRICT here; alternative is CASCADE
	_, err = db.ExecContext(ctx, truncateQuery)
	if err != nil {
		return 0, errw(err)
	}

	return affected, nil
}

// idSanitize sanitizes an identifier (such as table name). It will
// add surrounding quotes. For example:
//
//	table_name    -->    "table_name"
func idSanitize(s string) string {
	return pgx.Identifier([]string{s}).Sanitize()
}

// CreateSchema implements driver.SQLDriver.
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := `CREATE SCHEMA ` + idSanitize(schemaName)
	_, err := db.ExecContext(ctx, stmt)
	return errz.Wrapf(err, "failed to create schema {%s}", schemaName)
}

// DropSchema implements driver.SQLDriver.
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := `DROP SCHEMA ` + idSanitize(schemaName) + ` CASCADE`
	_, err := db.ExecContext(ctx, stmt)
	return errz.Wrapf(err, "failed to drop schema {%s}", schemaName)
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	stmt := buildCreateTableStmt(d.qualify(tablefq.New(tblDef.Name)), tblDef)

	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// CurrentSchema implements driver.SQLDriver.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	var name string
	if err := db.QueryRowContext(ctx, `SELECT CURRENT_SCHEMA()`).Scan(&name); err != nil {
		return "", errw(err)
	}

	return name, nil
}

// ListSchemas implements driver.SQLDriver. Some system schemas are
// excluded, e.g. pg_toast and pg_temp schemas.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	log := lg.FromContext(ctx)

	const q = `SELECT schema_name FROM information_schema.schemata
 WHERE schema_name NOT LIKE 'pg_toast%' AND schema_name NOT LIKE 'pg_temp%'
 ORDER BY schema_name`
	var schemas []string
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}

	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		var schma string
		if err = rows.Scan(&schma); err != nil {
			return nil, errw(err)
		}
		schemas = append(schemas, schma)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return schemas, nil
}

// ListSchemaMetadata implements driver.SQLDriver. Some system schemas are
// excluded, e.g. pg_toast and pg_temp schemas.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	log := lg.FromContext(ctx)

	const q = `SELECT schema_name, catalog_name, schema_owner FROM information_schema.schemata
WHERE catalog_name = current_database()
AND schema_name NOT LIKE 'pg_toast%' AND schema_name NOT LIKE 'pg_temp%'
ORDER BY schema_name`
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

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	var name string
	if err := db.QueryRowContext(ctx, `SELECT CURRENT_DATABASE()`).Scan(&name); err != nil {
		return "", errw(err)
	}

	return name, nil
}

// ListCatalogs implements driver.SQLDriver.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	catalogs := make([]string, 1, 3)
	if err := db.QueryRowContext(ctx, `SELECT CURRENT_DATABASE()`).Scan(&catalogs[0]); err != nil {
		return nil, errw(err)
	}

	const q = `SELECT datname FROM pg_catalog.pg_database
WHERE datistemplate = FALSE AND datallowconn = TRUE AND datname != CURRENT_DATABASE()
ORDER BY datname`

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
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}

	const q = `SELECT COUNT(schema_name) FROM information_schema.schemata
 WHERE schema_name = $1 AND catalog_name = current_database()`

	var count int
	if err := db.QueryRowContext(ctx, q, schma).Scan(&count); err != nil {
		return false, errw(err)
	}
	return count > 0, nil
}

// CatalogExists implements driver.SQLDriver.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}

	const q = `SELECT COUNT(datname) FROM pg_catalog.pg_database
WHERE datistemplate = FALSE AND datallowconn = TRUE AND datname = $1`

	var count int
	if err := db.QueryRowContext(ctx, q, catalog).Scan(&count); err != nil {
		return false, errw(err)
	}
	return count > 0, nil
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	q := fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, tblfmt(d.qualify(tablefq.New(tbl))), idSanitize(newName))
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename table {%s} to {%s}", tbl, newName)
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	q := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s",
		tblfmt(d.qualify(tablefq.New(tbl))), idSanitize(col), idSanitize(newName))
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename column {%s.%s} to {%s}", tbl, col, newName)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s ",
		tblfmt(d.qualify(tablefq.New(tbl))), idSanitize(col)) + dbTypeNameFromKind(knd)

	_, err := db.ExecContext(ctx, q)
	if err != nil {
		return errz.Wrapf(errw(err), "alter table: failed to add column {%s} to table {%s}", col, tbl)
	}

	return nil
}

// AlterTableColumnKinds is not yet implemented for postgres.
func (d *driveri) AlterTableColumnKinds(_ context.Context, _ sqlz.DB, _ string, _ []string, _ []kind.Kind) error {
	return errz.New("not implemented")
}

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	// Note that the pgx driver doesn't support res.LastInsertId.
	// https://github.com/jackc/pgx/issues/411

	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := driver.PrepareInsertStmt(ctx, d, db, d.qualify(tablefq.New(destTbl)), destColsMeta.Names(), numRows)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, newInsertMungeFunc(destTbl, destColsMeta), newStmtExecFunc(stmt),
		destColsMeta)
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

	query, err := buildUpdateStmt(d.qualify(tablefq.New(destTbl)), destColNames, where)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, newInsertMungeFunc(destTbl, destColsMeta), newStmtExecFunc(stmt),
		destColsMeta)
	return execer, nil
}

// newInsertMungeFunc returns a driver.InsertMungeFunc that applies
// driver.DefaultInsertMungeFunc, and then converts each time.Time for a datetime
// column to UTC.
//
// Otherwise pgx drops the time's offset for a TIMESTAMP column, and stores its
// clock time. When sq reads that back as UTC, it's a different time.
func newInsertMungeFunc(destTbl string, destMeta record.Meta) driver.InsertMungeFunc {
	defaultMunge := driver.DefaultInsertMungeFunc(destTbl, destMeta, nil)

	return func(rec record.Record) error {
		if err := defaultMunge(rec); err != nil {
			return err
		}

		for i := range rec {
			if t, ok := rec[i].(time.Time); ok && destMeta[i].Kind() == kind.Datetime {
				rec[i] = t.UTC()
			}
		}
		return nil
	}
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
	stmt := fmt.Sprintf(
		"CREATE TABLE %s AS TABLE %s",
		tblfmt(d.qualify(toTable)),
		tblfmt(d.qualify(fromTable)),
	)

	if !copyData {
		stmt += " WITH NO DATA"
	}

	affected, err := sqlz.ExecAffected(ctx, db, stmt)
	if err != nil {
		return 0, errw(err)
	}

	return affected, nil
}

// TableExists implements driver.SQLDriver.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	// Scope to one schema so a same-named table in another schema isn't counted
	// (see issue #484). With the table_schema predicate, the count is 0 or 1, so
	// > 0 means the table exists in that schema; don't drop the predicate or the
	// count can exceed 1. If the schema override doesn't exist, CURRENT_SCHEMA()
	// is another schema, so use the override itself. The cast to name truncates
	// it to 63 bytes, as Postgres does with an identifier in a statement.
	const query = `SELECT COUNT(*) FROM information_schema.tables
WHERE table_schema = COALESCE(NULLIF($2, '')::name, CURRENT_SCHEMA()) AND table_name = $1`

	var count int64
	err := sqlz.ScanRow(ctx, db, query, []any{tbl, d.schema}, &count)
	if err != nil {
		return false, errw(err)
	}

	return count > 0, nil
}

// ListTableNames implements driver.SQLDriver. Foreign tables are listed as
// tables, and materialized views as views.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error) {
	var types []string
	if tables {
		types = append(types, "'"+tableTypeBase+"'", "'"+tableTypeForeign+"'", "'"+tableTypeForeignLegacy+"'")
	}
	if views {
		types = append(types, "'"+tableTypeView+"'")
	}
	if len(types) == 0 {
		return []string{}, nil
	}

	var args []any
	schemaExpr := "current_schema()"
	if schma = cmp.Or(schma, d.schema); schma != "" {
		schemaExpr = "$1::name"
		args = append(args, schma)
	}

	q := "SELECT table_name FROM information_schema.tables WHERE table_schema = " + schemaExpr +
		" AND table_type IN (" + strings.Join(types, ", ") + ")"
	if views {
		q += " UNION ALL " + matviewNamesSQL + schemaExpr
	}
	q += " ORDER BY table_name"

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

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	var stmt string

	if ifExists {
		stmt = fmt.Sprintf("DROP TABLE IF EXISTS %s RESTRICT", tblfmt(d.qualify(tbl)))
	} else {
		stmt = fmt.Sprintf("DROP TABLE %s RESTRICT", tblfmt(d.qualify(tbl)))
	}

	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string,
	colNames []string,
) ([]*sql.ColumnType, error) {
	// We have to do some funky stuff to get the column types
	// from when the table has no rows.
	// https://stackoverflow.com/questions/8098795/return-a-value-if-no-record-is-found

	// If tblName is "person" and we want cols "username"
	// and "email", the query will look like:
	//
	// SELECT
	// 	(SELECT username FROM person LIMIT 1) AS username,
	// 	(SELECT email FROM person LIMIT 1) AS email
	// LIMIT 1;

	enquote := d.Dialect().Enquote
	tblNameQuoted := d.qualify(tablefq.New(tblName)).Render(enquote)

	// Always fetch the table's actual column names. The SELECT below
	// references columns via quoted (case-sensitive) identifiers, but
	// source drivers can emit names in their own stored case — Oracle
	// for example emits UPPERCASE — so a cross-source `--insert=@dest.tbl`
	// would otherwise generate "ACTOR_ID" against a column stored as
	// "actor_id" and fail with SQLSTATE 42703. resolveTableColumnsFold
	// maps each input back to its canonical case.
	actualColNames, err := getTableColumnNames(ctx, db, d.schema, tblName)
	if err != nil {
		return nil, err
	}

	if len(colNames) == 0 {
		colNames = actualColNames
	} else {
		colNames, err = driver.ResolveTableColumnsFold(actualColNames, colNames)
		if err != nil {
			return nil, errz.Wrapf(err, "table %q", tblName)
		}
	}

	var query string

	var sb strings.Builder
	sb.WriteString("SELECT\n")
	for i, colName := range colNames {
		colNameQuoted := enquote(colName)
		fmt.Fprintf(&sb, "  (SELECT %s FROM %s LIMIT 1) AS %s", colNameQuoted, tblNameQuoted, colNameQuoted)
		if i < len(colNames)-1 {
			sb.WriteRune(',')
		}
		sb.WriteString("\n")
	}
	sb.WriteString("LIMIT 1")
	query = sb.String()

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

// getTableColumnNames consults postgres's information_schema.columns table,
// returning the names of the table's columns in ordinal order. If schma is empty,
// it uses the current schema.
func getTableColumnNames(ctx context.Context, db sqlz.DB, schma, tblName string) ([]string, error) {
	const query = `SELECT column_name FROM information_schema.columns
	WHERE table_schema = COALESCE(NULLIF($2, '')::name, CURRENT_SCHEMA())
	AND table_name = $1
	ORDER BY ordinal_position`

	rows, err := db.QueryContext(ctx, query, tblName, schma)
	if err != nil {
		return nil, errw(err)
	}
	colNames, err := sqlz.RowsScanColumn[string](ctx, rows)
	return colNames, errw(err)
}

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, _ map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	// The jackc/pgx driver doesn't report nullability (sql.ColumnType)
	// Apparently this is due to what postgres sends over the wire.
	// See https://github.com/jackc/pgx/issues/276#issuecomment-526831493
	// So, we'll set the scan type for each column to the nullable
	// version below.

	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		knd := kindFromDBTypeName(d.log, colType.Name(), colType.DatabaseTypeName())
		colTypeData := record.NewColumnTypeData(colType, knd)
		setScanType(d.log, colTypeData, knd)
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
		// postgres doesn't need to do any special munging, so we
		// just use the default munging.
		rec, skipped := driver.NewRecordFromScanRow(recMeta, vals, nil)
		if len(skipped) > 0 {
			var skippedDetails []string

			for _, skip := range skipped {
				meta := recMeta[skip]
				skippedDetails = append(skippedDetails,
					fmt.Sprintf("[%d] %s: db(%s) --> kind(%s) --> scan(%s)",
						skip, meta.Name(), meta.DatabaseTypeName(), meta.Kind(), meta.ScanType()))
			}

			return nil, errz.Errorf("expected zero skipped cols but have %d:\n  %s",
				skipped, strings.Join(skippedDetails, "\n  "))
		}
		return rec, nil
	}

	return recMeta, mungeFn, nil
}

// getPoolConfig returns the native postgres [*pgxpool.Config] for src, applying
// src's fields, such as [source.Source.Catalog] as appropriate. If
// includeConnTimeout is true, then 'connect_timeout' is included in the
// returned config; this is provided as an option, because the connection
// timeout is sometimes better handled via [context.WithTimeout].
func getPoolConfig(src *source.Source, includeConnTimeout bool) (*pgxpool.Config, error) {
	poolCfg, err := parsePoolConfig(src, includeConnTimeout)
	if err != nil {
		return nil, err
	}
	// Check only the config that will be used. If parsePoolConfig changes the
	// database or timeout, clarifyURL encodes each '@' in the password first.
	if err = checkHosts(poolCfg.ConnConfig); err != nil {
		return nil, err
	}
	return poolCfg, nil
}

// parsePoolConfig implements getPoolConfig, without checking the hosts.
func parsePoolConfig(src *source.Source, includeConnTimeout bool) (*pgxpool.Config, error) {
	// pgx reads the text as it is, even if src's location isn't resolved.
	text := src.Location.Reveal()
	poolCfg, err := pgxpool.ParseConfig(text)
	if err != nil {
		return nil, configParseError(err)
	}

	setCatalog := src.Catalog != "" && src.Catalog != poolCfg.ConnConfig.Database
	// CATALOG. requests the database's default search path even when
	// the location already names that database. With an explicit schema,
	// doOpen prepends it to the existing search path instead.
	catalogOnly := src.Catalog != "" && src.Schema == ""
	timeout := driver.OptConnOpenTimeout.Get(src.Options)
	setTimeout := includeConnTimeout && (timeout > 0 || poolCfg.ConnConfig.ConnectTimeout != timeout)
	if !setCatalog && !setTimeout && !catalogOnly {
		return poolCfg, nil
	}
	if setCatalog || setTimeout {
		var clarified string
		if clarified, err = clarifyURL(text); err != nil {
			return nil, err
		}
		if clarified != text {
			// pgx can read another database or timeout from it, so set both.
			text, setCatalog, setTimeout = clarified, src.Catalog != "", includeConnTimeout
		}
	}

	edit := func(key, value string) (string, bool) {
		switch {
		// pgx gives both spellings of the database param precedence over the path.
		case setCatalog && (key == "dbname" || key == "database"),
			setTimeout && key == "connect_timeout",
			catalogOnly && strings.EqualFold(key, "search_path"):
			return "", false
		case catalogOnly && key == "options":
			return withoutSearchPath(value), true
		default:
			return value, true
		}
	}
	var catalog string
	if setCatalog {
		catalog = src.Catalog
	}
	var add []string
	if setTimeout {
		add = append(add, "connect_timeout="+strconv.Itoa(int(timeout.Seconds())))
	}

	text, err = rewriteLocation(text, catalog, edit, add)
	if err != nil {
		return nil, err
	}

	poolCfg, err = pgxpool.ParseConfig(text)
	if err != nil {
		return nil, configParseError(err)
	}
	return poolCfg, nil
}

// rewriteLocation returns text, a location, with its database changed to catalog, unless
// that's empty. Its params are changed by edit, and then add is appended: see
// location.Loc.EditParams. The user, password and hosts stay as pgx reads them.
//
// If catalog and add are both empty, a keyword string is returned as it is. Otherwise, it's
// an error.
func rewriteLocation(text, catalog string,
	edit func(key, value string) (string, bool), add []string,
) (string, error) {
	if !location.IsPostgresURL(text) {
		if catalog != "" || len(add) > 0 {
			return "", errz.New("invalid PostgreSQL connection string")
		}
		return text, nil
	}

	loc := location.ParseLiteral(drivertype.Pg, text)
	var err error
	if catalog != "" {
		if loc, err = loc.WithDatabase(catalog); err != nil {
			return "", err
		}
	}
	if loc, err = loc.EditParams(edit, add...); err != nil {
		return "", err
	}
	return loc.Reveal(), nil
}

// clarifyURL returns text, a location, changed so that pgx reads it as the user probably
// meant it, if it's a URL with an "@" that isn't encoded in one of these places. pgx takes
// the first "@" for the end of the login, unless there's a "/" before it.
//
//   - In a param of a URL that has no login or "/", as in
//     "postgres://localhost?user=alice&password=p@ss". This adds the "/".
//   - In the password, as in "postgres://alice:p@ss@h/d". This encodes it.
//
// It's used only if sq has to change the URL's database or timeout. Otherwise pgx reads the
// login and hosts from the URL as it is, and either can't connect, or uses another login
// and host: for "alice:pw@h1,x@h2", the password is "pw@h1,x" here, but pgx reads "pw", and
// "x@h2" as the second host.
//
// Any other location is returned as it is. That includes a URL whose password has a "?" in
// it, as in "postgres://alice:12?x=y@h/d". It can be a host with params only if the text
// before the "?" is a valid list of hosts, and there's a param that sq knows.
//
// It's an error if the URL can be read both ways, and sq can't rely on the "/": the "@" isn't
// in the value of a param, a param isn't valid, net/url rejects the hosts, or there's a control
// character. Reading it as pgx does could look up the end of a password as a host, as in
// "postgres://localhost?user=alice&password=abc=@ss". Reading it as a host with params could
// send part of a password there, as in "postgres://alice:12,x?password=s3cret@h/d".
func clarifyURL(text string) (string, error) {
	if !location.IsPostgresURL(text) {
		return text, nil
	}
	start := strings.Index(text, "://") + len("://")
	rest := text[start:]
	at := strings.IndexAny(rest, "@/")
	if at < 0 || rest[at] == '/' {
		return text, nil
	}

	// Check the hosts on their own, because a "port" param replaces a port that isn't
	// valid, such as the "pw" in "alice:pw?port=5&x=y@h/d".
	host, query, ok := strings.Cut(rest[:at], "?")
	if ok && location.ParseLiteral(drivertype.Pg, text[:start]+host).Err() == nil {
		// pgx rejects an empty param, as in "a=b&&c=d", so drop it.
		params := slices.DeleteFunc(strings.Split(rest[len(host)+1:], "&"), func(s string) bool { return s == "" })
		withSlash := text[:start] + host + "/?" + strings.Join(params, "&")
		// In "alice:12?x@h/d?a=b&user=u", the "@" isn't in a value: the param would
		// be "x@h/d?a".
		before := strings.Split(query, "&")
		valid := strings.Contains(before[len(before)-1], "=") &&
			location.ParseLiteral(drivertype.Pg, withSlash).Err() == nil

		// If the params aren't valid, those after the "@" can be the params of a URL with a
		// login, as in "alice:12?x=y@h/d?sslmode=disable&user=u".
		if valid && slices.ContainsFunc(params, isKnownParam) || slices.ContainsFunc(before, isKnownParam) {
			// net/url is stricter about hosts, and takes "#" for the end of them. What it
			// rejects is more likely to be a login, as in "alice:12,x" or "alice#1:12". The
			// same goes for a control character, as in "alice:12?password=a\tb@h/d".
			_, err := url.Parse(text[:start] + host)
			isControl := func(r rune) bool { return r < ' ' || r == 0x7f }
			if !valid || err != nil || strings.Contains(host, "#") || strings.ContainsFunc(text, isControl) {
				return "", errz.New("invalid PostgreSQL connection string: can't tell login from host before '?'")
			}
			return withSlash, nil
		}
	}

	end := len(rest)
	if i := strings.IndexAny(rest[at:], "/?"); i >= 0 {
		end = at + i
	}
	last := strings.LastIndexByte(rest[:end], '@')
	return text[:start] + strings.ReplaceAll(rest[:last], "@", "%40") + rest[last:], nil
}

// isKnownParam returns true if param, such as "user=alice", has a name that sq knows as a
// param of a Postgres URL. Its value isn't checked. To pgx, "USER" isn't "user".
func isKnownParam(param string) bool {
	name, _, ok := strings.Cut(param, "=")
	if !ok {
		return false
	}
	var known bool
	// An error means that the name isn't valid.
	_, err := location.ParseLiteral(drivertype.Pg, "postgres:///?"+name+"=").EditParams(
		func(key, value string) (string, bool) {
			known = key == "options" ||
				key == strings.ToLower(key) && location.ClassifyParam(drivertype.Pg, key) != location.ParamUnlisted
			return value, true
		},
	)
	return err == nil && known
}

// startupEscape matches a backslash escape in startup options. Decode only
// for matching so other arguments keep their original escapes.
var startupEscape = regexp.MustCompile(`(?s)\\(.)`)

// withoutSearchPath removes search_path assignments from a URL's options.
func withoutSearchPath(opts string) string {
	args := location.SplitPostgresOptions(opts)
	keep := args[:0]
	for i := 0; i < len(args); i++ {
		start := i
		arg := startupEscape.ReplaceAllString(args[i], "$1")
		var setting string
		switch {
		case arg == "-c" && i+1 < len(args):
			i++
			setting = startupEscape.ReplaceAllString(args[i], "$1")
		case strings.HasPrefix(arg, "-c"), strings.HasPrefix(arg, "--"):
			setting = arg[2:]
		}
		name, _, ok := strings.Cut(setting, "=")
		if ok && (strings.EqualFold(name, "search_path") || strings.EqualFold(name, "search-path")) {
			continue
		}
		keep = append(keep, args[start:i+1]...)
	}
	if len(keep) == len(args) {
		return opts
	}
	return strings.Join(keep, " ")
}

// doRetryVanished retries connection-limit errors and errors caused by a
// relation vanishing mid-scan. The error is returned if retries are exhausted.
func doRetryVanished(ctx context.Context, fn func() error) error {
	maxRetryInterval := tuning.OptMaxRetryInterval.Get(options.FromContext(ctx))
	return retry.Do(ctx, maxRetryInterval, fn, isErrScanRetryable)
}
