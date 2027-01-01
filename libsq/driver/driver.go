package driver

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Provider is a factory that returns Driver instances.
type Provider interface {
	// DriverFor returns a driver instance for the given type.
	DriverFor(typ drivertype.Type) (Driver, error)
}

// Driver is the core interface that must be implemented for each type
// of data source.
type Driver interface {
	// Open returns a Grip instance for src, opened in the given access
	// mode. Drivers that cannot honor a read-only mode must ignore it and
	// still return a working connection. A file-backed driver must not
	// create a missing file for a read-only mode: DuckDB opens the file
	// READ_ONLY, and SQLite returns an error for a missing file.
	Open(ctx context.Context, src *source.Source, mode AccessMode) (Grip, error)

	// Ping verifies that the source is reachable, or returns an error if not.
	// The exact behavior of Ping is driver-dependent. Even if Ping does not
	// return an error, the source may still be bad for other reasons.
	//
	// Arg mode controls how the underlying connection is opened (see Open),
	// and is not merely advisory even though a ping performs no writes: for
	// a file-backed source it determines what the ping validates and what
	// side effects it has. Callers therefore ping in the mode the source
	// will be used in. The two callers differ deliberately:
	//
	//   - "sq ping" pings ModeReadOnly: a non-disturbing connectivity check
	//     that takes no write lock and creates nothing.
	//   - "sq add" pings ModeReadWrite: it validates write access and, for a
	//     not-yet-existing file source (DuckDB, SQLite), creates the file as
	//     a side effect, which is the established add-a-new-file behavior.
	//
	// The distinction is material for DuckDB: opening a non-existent file
	// ModeReadOnly fails (DuckDB READ_ONLY requires an existing file), while
	// ModeReadWrite creates it. SQLite behaves the same way for a missing
	// file. Drivers that don't honor read-only ignore mode (see Open).
	Ping(ctx context.Context, src *source.Source, mode AccessMode) error

	// DriverMetadata returns driver metadata.
	DriverMetadata() Metadata

	// ValidateSource verifies that the source is valid for this driver. It
	// may transform the source into a canonical form, which is returned in
	// the return value (the original source is not changed). An error
	// is returned if the source is invalid.
	ValidateSource(src *source.Source) (*source.Source, error)
}

// SQLDriver is implemented by Driver instances for SQL databases.
type SQLDriver interface {
	Driver

	// Dialect returns the SQL dialect.
	Dialect() dialect.Dialect

	// ConnParams returns the db parameters available for use in a connection
	// string. The key is the parameter name (e.g. "sslmode"), and the value
	// can be either the set of allowed values, sample values, or nil.
	// These values are used for shell completion and the like. The returned
	// map does not have to be exhaustive, and can be nil.
	ConnParams() map[string][]string

	// LocationShape returns the declarative URL syntax for this driver.
	// Used by shell completion. Returns the zero value if this driver
	// has no completable URL form.
	LocationShape() LocationShape

	// ErrWrapFunc returns a func that wraps the driver's errors.
	ErrWrapFunc() func(error) error

	// Renderer returns the SQL renderer for this driver.
	Renderer() *render.Renderer

	// CurrentSchema returns the current schema name.
	CurrentSchema(ctx context.Context, db sqlz.DB) (string, error)

	// ListSchemas lists the names of the schemas on db.
	ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error)

	// ListSchemaMetadata returns the metadata for the schemas on db.
	ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error)

	// CurrentCatalog returns the current catalog name. If the database
	// has no catalogs, it returns the placeholder name that the driver
	// also reports in its source metadata, such as "default".
	CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error)

	// ListCatalogs lists the available catalog names on db. The first
	// returned element is the current catalog, and the remaining
	// catalogs are sorted alphabetically. If the database has no
	// catalogs, the only element is the CurrentCatalog placeholder.
	ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error)

	// TableColumnTypes returns the column type info from
	// the SQL driver. If len(colNames) is 0, info is returned
	// for all columns in the table.
	TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string, colNames []string) ([]*sql.ColumnType, error)

	// RecordMeta returns the result metadata (the metadata for
	// each col) from colTypes. RecordMeta is preferred over
	// sql.Rows.ColumnTypes because of the inconsistent behavior
	// of various SQL driver implementations wrt reporting
	// "nullable" information and other quirks. The returned
	// metadata may differ from the original metadata returned
	// by rows.ColumnTypes.
	//
	// The caller should typically should invoke rows.Next before
	// this method is invoked, as some implementations do not return
	// complete column type info until after the first call to rows.Next.
	//
	// RecordMeta also returns a NewRecordFunc which can be
	// applied to the scan row from sql.Rows.
	//
	// The hints arg carries forced result-column kinds, keyed by zero-based
	// output position, recorded during SLQ rendering (e.g. SQLite/rqlite pinning
	// sum() to kind.Decimal, or Oracle pinning count()/rownum() to kind.Int). A
	// hint overrides the kind derived from colTypes, which in turn selects the
	// scan target, so it must be applied before any row is scanned. Callers
	// outside the SLQ query path (table metadata, ingest/copy) pass nil; drivers
	// that surface no such hints ignore the arg.
	RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, hints map[int]kind.Kind) (
		record.Meta, NewRecordFunc, error)

	// PrepareInsertStmt prepares a statement for inserting
	// values to destColNames in destTbl. numRows specifies
	// how many rows of values are inserted by each execution of
	// the insert statement (1 row being the prototypical usage).
	// It is the caller's responsibility to close the execer.
	//
	// Note that db must guarantee a single connection: that is, db
	// must be a sql.Conn or sql.Tx.
	PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
		numRows int) (*StmtExecer, error)

	// NewBatchInsert returns a BatchInsert for inserting records
	// into destTbl. The db arg must guarantee a single connection
	// (i.e., it must be a sql.Conn or sql.Tx). The conn arg is that
	// connection: either db itself, or the sql.Conn that the sql.Tx was
	// begun on. It's for a driver that needs the raw connection of its
	// client, as DuckDB's does, because a sql.Tx doesn't expose it. Any
	// SQL should be executed via db.
	//
	// Most implementations delegate to DefaultNewBatchInsert, which uses
	// the standard multi-row INSERT approach. Drivers requiring custom
	// insertion logic (e.g. ClickHouse's native Batch API, or DuckDB's
	// Appender) implement their own method using the lower-level
	// NewBatchInsert constructor. If the inserter's goroutine panics, it
	// must report that on ErrCh before it closes ErrCh, because the caller
	// takes a closed ErrCh to mean that every record was inserted, and
	// commits. It should send any error only once its counts are final: see
	// RunBatchInsert.
	//
	// The src arg provides access to the source DSN, which some drivers
	// need to open native connections. Batch size is computed internally
	// by each driver.
	NewBatchInsert(ctx context.Context, msg string, conn *sql.Conn, db sqlz.DB,
		src *source.Source, destTbl string, destColNames []string,
	) (*BatchInsert, error)

	// PrepareUpdateStmt prepares a statement for updating destColNames in
	// destTbl, using the supplied where clause (which may be empty).
	// The where arg should use question mark "?" as the placeholder: it will
	// be translated to the appropriate driver-specific placeholder. For example,
	// the where arg could be:
	//
	//   "actor_id = ? AND first_name = ?".
	//
	// Use the returned StmtExecer per its documentation. It is the caller's
	// responsibility to close the execer.
	//
	// The returned StmtExecer's Exec method may yield
	// [dialect.RowsAffectedUnsupported] (-1) for affected rows if the driver
	// cannot report the count (e.g. ClickHouse mutations).
	//
	// Note that db must guarantee a single connection: that is, db
	// must be a sql.Conn or sql.Tx.
	PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
		where string) (*StmtExecer, error)

	// CreateTable creates the table defined by tblDef. Some implementations
	// may not honor every field of tblDef, e.g. an impl might not
	// build the foreign key constraints. At a minimum the implementation
	// must honor the table name and column names and kinds from tblDef.
	CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error

	// CreateSchema creates a new schema in db. Note that db's current
	// connection schema is not changed.
	CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error

	// DropSchema drops the named schema in db.
	DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error

	// CatalogExists returns true if db can reference the named catalog. If
	// catalog is empty string, false is returned.
	CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error)

	// SchemaExists returns true if db can reference the named schema. If
	// schma is empty string, false is returned.
	SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error)

	// Truncate truncates tbl in src. If arg reset is true, the
	// identity counter for tbl should be reset, if supported
	// by the driver. Some DB impls may reset the identity
	// counter regardless of the val of reset. The returned affected
	// count may be [dialect.RowsAffectedUnsupported] (-1) if the driver
	// cannot determine the row count.
	Truncate(ctx context.Context, src *source.Source, tbl string, reset bool) (affected int64, err error)

	// TableExists returns true if there's an existing table tbl in db.
	TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error)

	// ListTableNames lists the tables of schma in db. The "tables" and "views"
	// args filter TABLE and VIEW types, respectively. If both are false, an empty
	// slice is returned. If schma is empty, the current schema is used.
	ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error)

	// CopyTable copies fromTable into a new table toTable.
	// If copyData is true, fromTable's data is also copied.
	// Constraints (keys, defaults etc.) may not be copied. The
	// number of copied rows is returned in copied. If the driver cannot
	// determine the number of copied rows (e.g., ClickHouse doesn't report
	// row counts for INSERT ... SELECT), [dialect.RowsAffectedUnsupported] (-1)
	// is returned.
	CopyTable(ctx context.Context, db sqlz.DB, fromTable, toTable tablefq.T, copyData bool) (copied int64, err error)

	// DropTable drops tbl from db. If ifExists is true, an "IF EXISTS"
	// or equivalent clause is added, if supported.
	DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error

	// AlterTableRename renames a table.
	AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error

	// AlterTableAddColumn adds column col to tbl. The column is appended
	// to the list of columns (that is, the column position cannot be
	// specified).
	AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error

	// AlterTableRenameColumn renames a column.
	AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error

	// AlterTableColumnKinds changes the kinds of colNames in tbl. The length of
	// args colNames and kinds must be equal. The method may create a transaction
	// internally if db is not already a transaction.
	AlterTableColumnKinds(ctx context.Context, db sqlz.DB, tbl string, colNames []string, kinds []kind.Kind) error

	// DBProperties returns a map of key-value database properties. The value
	// is often a scalar such as an int, string, or bool, but can be a nested
	// map or array.
	DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error)

	// DBSemver returns the version sq generates SQL for as a canonical semver
	// string (e.g. "v8.0.36"), comparable via golang.org/x/mod/semver. It
	// matches the source's dialect semver when metadata.Source.DBDialect is
	// present, or its database semver otherwise. An error is returned if the
	// version cannot be determined or parsed.
	DBSemver(ctx context.Context, db sqlz.DB) (string, error)
}

// ExecErrClass classifies the error of a batch insert's statement
// execution, by what it says about the batch's rows. See
// ExecErrClassifier.
type ExecErrClass int

const (
	// ExecErrLocal is a failure before the statement was submitted, such as
	// sq's own value conversion. None of the batch's rows were written.
	ExecErrLocal ExecErrClass = iota

	// ExecErrRejected is a statement that the server reported as failed.
	// None of the batch's rows were written.
	ExecErrRejected

	// ExecErrUnconfirmed is any other failure after the statement was
	// submitted, such as a transport error, a lost status, or a
	// cancellation mid-statement. The batch's rows may or may not have been
	// written.
	ExecErrUnconfirmed
)

// CanceledWriteError is the error of a statement that was canceled, if the driver
// can't tell whether its changes were saved. A driver returns it instead of a bare
// [context.Canceled], which the user sees as "canceled", and may take to mean that
// nothing was saved. Use [NewCanceledWriteError] to create one.
type CanceledWriteError struct {
	cause error
}

// NewCanceledWriteError returns a CanceledWriteError for cause, which should be, or
// wrap, [context.Canceled].
func NewCanceledWriteError(cause error) error {
	return errz.Err(&CanceledWriteError{cause: cause}, errz.Skip(1))
}

// Error implements error. The text is that of the cause.
func (e *CanceledWriteError) Error() string { return e.cause.Error() }

// Unwrap returns the cause.
func (e *CanceledWriteError) Unwrap() error { return e.cause }

// ExecErrClassifier classifies err, the error of a batch insert's
// statement. Arg submitted reports whether the statement was handed to the
// database driver for execution, so that the server may have received it.
// A classifier should be conservative: when in doubt about a submitted
// statement, the answer is ExecErrUnconfirmed.
//
// The batch inserter calls the classifier only for a destination without
// real transactions (see dialect.Dialect.TxSupport). With a transaction,
// the rollback discards every batch, whatever the class.
type ExecErrClassifier func(err error, submitted bool) ExecErrClass

// ExecErrClassifierProvider is an optional interface that a SQLDriver
// implements to classify its batch insert errors, since what an error says
// about the server's state is driver-specific. Without it, or if it returns
// nil, DefaultExecErrClassifier is used.
type ExecErrClassifierProvider interface {
	// ExecErrClassifier returns the driver's classifier.
	ExecErrClassifier() ExecErrClassifier
}

// DefaultExecErrClassifier is the ExecErrClassifier for a driver that
// supplies none: a failure after submission is ExecErrUnconfirmed, and one
// before it is ExecErrLocal.
func DefaultExecErrClassifier(_ error, submitted bool) ExecErrClass {
	if submitted {
		return ExecErrUnconfirmed
	}
	return ExecErrLocal
}

// ExecErrClassifierFor returns the ExecErrClassifier of drvr if it implements
// ExecErrClassifierProvider and supplies one, or else
// DefaultExecErrClassifier.
func ExecErrClassifierFor(drvr SQLDriver) ExecErrClassifier {
	if p, ok := drvr.(ExecErrClassifierProvider); ok {
		if c := p.ExecErrClassifier(); c != nil {
			return c
		}
	}
	return DefaultExecErrClassifier
}

// InsertConnPreparer is an optional interface implemented by a SQLDriver that
// needs to configure a connection before the results of a query are inserted
// through it.
type InsertConnPreparer interface {
	// PrepareInsertConn is called before the insert's transaction begins on
	// conn, a connection to destSrc. The query, against querySrc, is still
	// being read, and may be using the same database as destSrc. If querySrc
	// is a document source, PrepareInsertConn gets the source of the database
	// that it was ingested into (see Grip.BackingSource).
	//
	// Until the insert finishes, the caller must not open another connection
	// to destSrc: for a SQLite source with cache=shared, that can undo the
	// configuration.
	PrepareInsertConn(ctx context.Context, conn *sql.Conn, destSrc, querySrc *source.Source) error
}

// IngestBoolConverter is an optional interface implemented by a SQLDriver whose
// boolean columns store a string such as "true" as text, instead of converting
// it to a boolean. A document source's booleans are ingested as strings, and a
// filter such as "where(.active == true)" doesn't match text.
type IngestBoolConverter interface {
	// ConvertIngestBools converts the text in the named boolean columns of tbl
	// to booleans. Each text value is one that strconv.ParseBool accepts.
	// Other values, including null and the empty string, stay as they are.
	ConvertIngestBools(ctx context.Context, db sqlz.DB, tbl string, colNames []string) error
}

// ReadOnlyConflictDetector is an optional interface implemented by
// drivers whose location syntax can explicitly demand write access,
// contradicting a read-only request. The canonical example is DuckDB's
// access_mode=READ_WRITE query parameter. It is consulted in two places
// when the user explicitly requests read-only access (sq sql --readonly):
// the CLI surfaces the conflict preemptively, before any connection is
// opened, and the driver itself rejects such an open as defense-in-depth
// so the conflict can't slip through for a non-CLI caller. Either way the
// location does not silently win over the read-only request.
//
// Drivers without a location-level access mode (most drivers) simply
// don't implement the interface, and no conflict is possible. Mirrors
// the optional-capability pattern of [ConnParamDetector].
type ReadOnlyConflictDetector interface {
	// DetectReadOnlyConflict examines loc and reports whether it
	// explicitly demands write access, conflicting with a read-only
	// request. On conflict, the returned descriptor identifies the
	// offending location component for use in the error message,
	// echoing what the user typed (e.g. "access_mode=READ_WRITE"). A
	// location that expresses no access preference, or one that is
	// already compatible with read-only access, returns ok=false.
	// Implementations must not perform I/O: this is a pure inspection
	// of the location's text.
	DetectReadOnlyConflict(loc location.Loc) (conflict string, ok bool)
}

// ReadOnlyEscapeDetector is an optional interface implemented by a driver whose
// read-only connections still allow some SQL to write. For example, DuckDB can
// attach another file for writing. "sq sql" consults it before it runs SQL
// against a source that was opened with ModeReadOnlyExplicit.
//
// A driver whose read-only mode refuses all writes, such as SQLite, doesn't need
// it. Neither does a driver that ignores the mode.
type ReadOnlyEscapeDetector interface {
	// DetectReadOnlyEscape returns a description of what stmt does if it could
	// write to a database, although it runs on a read-only connection to loc. The
	// description is for use in an error message, such as "attaches a database for
	// writing". Otherwise, it's empty. Arg stmt can have more than one statement.
	// It isn't run.
	//
	// This protects against mistakes. It's no guarantee for SQL that's meant to
	// get around it.
	DetectReadOnlyEscape(loc location.Loc, stmt string) (escape string, err error)
}

// QueryWriteDetector is an optional interface implemented by a driver that runs some
// SQL as a query, although it can write, and that can't tell whether the write was
// saved if the query is canceled. For example, that's so for BigQuery's CALL, and for
// Postgres's INSERT ... RETURNING. If such a query is canceled, its error is a
// CanceledWriteError. Without a QueryWriteDetector, that's so only if the query had
// started to return its result: see MayWrite.
type QueryWriteDetector interface {
	// QueryMayWrite is called for a query that was canceled, or by MayWrite. It returns
	// true if query, which can have more than one statement, isn't known to only read. It
	// isn't run.
	//
	// Arg started is true if the query had started to return its result. If it's
	// false, the driver returned an error for the query. If that error always says
	// whether the write was saved, QueryMayWrite can return false.
	QueryMayWrite(query string, started bool) bool
}

// ReadOnlyReopener is an optional interface implemented by a driver whose
// databases can hold the data ingested from a document source. After the
// ingest, [Grips.OpenIngest] can then close the database and reopen it with
// ModeReadOnlyExplicit, so that a query of the document source can't change
// the ingested data. If the driver doesn't implement ReadOnlyReopener, the
// database stays open for writing.
type ReadOnlyReopener interface {
	// CanReopenReadOnly returns true if the database at loc can be closed
	// and then opened with ModeReadOnlyExplicit, with its data intact. It
	// returns false for an in-memory database, whose data is discarded when
	// it's closed, for a location that demands write access, and for an
	// invalid location. Implementations must not perform I/O: this is a pure
	// inspection of the location's text.
	CanReopenReadOnly(loc location.Loc) bool
}

// Metadata holds driver metadata.
//
// TODO: Can driver.Metadata and dialect.Dialect be merged?
type Metadata struct {
	// Type identifies the driver, for example "mysql" or "csv".
	Type drivertype.Type `json:"type" yaml:"type"`

	// Description gives the display name, such as "MySQL" or "Microsoft Excel XLSX".
	Description string `json:"description" yaml:"description"`

	// Doc points to driver documentation, usually a URL.
	Doc string `json:"doc,omitempty" yaml:"doc,omitempty"`

	// UserDefined indicates whether a user supplied the driver definition.
	UserDefined bool `json:"user_defined" yaml:"user_defined"`

	// IsSQL indicates whether the driver connects directly to a SQL database.
	IsSQL bool `json:"is_sql" yaml:"is_sql"`

	// Monotable indicates whether a document is treated as a single table, as with CSV.
	Monotable bool `json:"monotable" yaml:"monotable"`

	// IsEmbeddedSQL identifies in-process SQL engines such as SQLite and DuckDB.
	//
	// It is false for external SQL engines that connect over the network, including
	// rqlite (which is SQLite-backed but reached over HTTP), and for all non-SQL
	// drivers.
	//
	// An embedded SQL driver is exactly an [IsSQL] driver with no
	// network endpoint.
	IsEmbeddedSQL bool `json:"is_embedded_sql" yaml:"is_embedded_sql"`

	// ReadOnly is true if sq's own write operations on the driver's sources
	// return a [FeatureUnavailableError] matching [errors.ErrUnsupported].
	// See [Metadata.CheckWritable]. The document drivers (CSV, TSV, the JSON
	// drivers, XLSX and user-defined drivers) are read-only: a write would
	// change only the source's ingest cache, not the document. The field
	// isn't shown in "sq driver ls" output.
	ReadOnly bool `json:"-" yaml:"-"`

	// DefaultPort is the network port used when none is specified.
	// Zero or a negative value means the driver has no default port.
	DefaultPort int `json:"default_port" yaml:"default_port"`
}

// OpeningPing verifies db connectivity at grip-open, under
// [OptConnOpenTimeout]. Each SQL driver impl should invoke it from its Open
// method. If the ping fails, db is closed and an error is returned.
//
// Rather than a bare ping, fetchSemver (typically the driver's
// [SQLDriver.DBSemver]) is executed as the ping: a successful version select
// proves the connection alive just as well, and the returned semver lets the
// caller prime its grip's [SemverCache], so the pipeline's render-time DBSemver
// read costs no further round-trip (issue #1013).
//
// The whole check runs on a single connection checked out of the pool. If that
// checkout fails (unreachable host, wrong password), the error is returned
// directly: there is nothing further to try, and a retry would only redial
// with the same credentials, doubling the failed-login count against server
// lockout thresholds. If the checkout succeeds but fetchSemver fails, that is
// not treated as a connectivity failure: the same connection is pinged
// instead, so a live server that rejects the version query (e.g. a restricted
// proxy, or an under-privileged account) still opens, and the returned semver
// is empty, meaning undeterminable.
func OpeningPing(ctx context.Context, src *source.Source, db *sql.DB,
	fetchSemver func(ctx context.Context, db sqlz.DB) (string, error),
) (ver string, err error) {
	bar := progress.FromContext(ctx).NewWaiter("Ping " + src.Handle)
	defer bar.Stop()

	o := options.Merge(options.FromContext(ctx), src.Options)
	timeout := OptConnOpenTimeout.Get(o)
	ctx, cancelFn := context.WithTimeout(ctx, timeout)
	defer cancelFn()
	log := lg.FromContext(ctx)

	fail := func(err error) (string, error) {
		err = errz.Wrapf(err, "open ping %s", src.Handle)
		log.Error("Failed opening ping", lga.Src, src, lga.Err, err)
		lg.WarnIfCloseError(log, lgm.CloseDB, db)
		return "", err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return fail(err)
	}
	// Closing a sql.Conn returns it to the pool.
	defer lg.WarnIfCloseError(log, "Release opening ping conn", conn)

	if ver, err = fetchSemver(ctx, conn); err == nil {
		return ver, nil
	}

	log.Debug("Opening ping: version fetch failed on a live connection, falling back to plain ping",
		lga.Src, src, lga.Err, err)
	if err = conn.PingContext(ctx); err != nil {
		return fail(err)
	}

	return "", nil
}

// EmptyDataError indicates that there's no data, e.g. an empty document.
// This is subtly different to NotExistError, which would indicate that
// the document doesn't exist.
type EmptyDataError string

// Error satisfies the stdlib error interface.
func (e EmptyDataError) Error() string { return string(e) }

// NewEmptyDataError returns a EmptyDataError.
func NewEmptyDataError(format string, args ...any) error {
	return errz.Err(EmptyDataError(fmt.Sprintf(format, args...)), errz.Skip(1))
}

// NotExistError indicates that a DB object, such
// as a table, does not exist.
type NotExistError struct {
	error

	// Name is the name of the table or view that wasn't found. It's empty if
	// the driver doesn't know the name, or the missing object isn't known to
	// be a table or view. Callers compare it with the name of the table they
	// queried, so a driver must set it only when not-found is authoritative
	// for that name.
	Name string
}

// Unwrap satisfies the stdlib errors.Unwrap function.
func (e *NotExistError) Unwrap() error { return e.error }

// NewNotExistError returns a NotExistError wrapping err, or nil if err is
// nil. The name arg is the name of the missing table or view, or empty if it
// isn't known: see [NotExistError.Name].
func NewNotExistError(err error, name string) error {
	if err == nil {
		return nil
	}
	return errz.Err(&NotExistError{error: err, Name: name}, errz.Skip(1))
}

// ConfirmNotExist is for a driver whose table metadata lookup can miss a table
// that a query finds: the lookup may search only the catalog's tables and
// views, missing a synonym, or ignore the source's schema and catalog
// overrides, which a query applies. The tbl arg is the table's name in a query,
// from [Grip.QualifyTable]. If lookupErr, the error of the lookup of the table,
// is a NotExistError, ConfirmNotExist queries tbl, and reads no rows:
//
//   - If the query fails as not found, the table doesn't exist, and lookupErr
//     is returned.
//   - If the query works, the table exists, though the lookup didn't find it,
//     and a plain error is returned.
//   - If the query fails otherwise, its error is returned.
//
// Otherwise lookupErr is returned unchanged. The query fails as not found if
// its error, wrapped by drvr's ErrWrapFunc, is a NotExistError.
//
// The query can't tell a missing table from a view whose table is missing,
// which also fails as not found. So the driver's lookup should search where
// a query does, and find such a view.
func ConfirmNotExist(ctx context.Context, drvr SQLDriver, db sqlz.DB, tbl tablefq.T, lookupErr error) error {
	if !errz.Has[*NotExistError](lookupErr) {
		return lookupErr
	}
	query := "SELECT * FROM " + tbl.Render(drvr.Dialect().Enquote) + " WHERE 1=0"
	rows, err := db.QueryContext(ctx, query)
	if err == nil {
		err = rows.Err()
		if closeErr := rows.Close(); err == nil {
			err = closeErr
		}
	}

	switch err = drvr.ErrWrapFunc()(err); {
	case err == nil:
		return errz.Errorf("metadata of {%s} not found, but it can be queried", tbl.Table)
	case errz.Has[*NotExistError](err):
		return lookupErr
	default:
		return err
	}
}
