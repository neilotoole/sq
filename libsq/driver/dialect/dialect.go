// Package dialect contains functionality for SQL dialects.
package dialect

import (
	"log/slog"
	"maps"
	"strconv"
	"strings"

	udrivers "github.com/xo/usql/drivers"
	ustmt "github.com/xo/usql/stmt"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// RowsAffectedUnsupported is a sentinel value (-1) returned by operations like
// [driver.SQLDriver.CopyTable] when the database does not support reporting
// the number of affected rows. Some databases (e.g., ClickHouse) do not report
// row counts for certain operations like INSERT ... SELECT.
//
// Callers should check for this value before using the row count:
//
//	copied, err := drvr.CopyTable(ctx, db, from, to, true)
//	if err != nil {
//	    return err
//	}
//	if copied == dialect.RowsAffectedUnsupported {
//	    // Row count unsupported by this database; verify success via other means
//	} else {
//	    fmt.Printf("Copied %d rows\n", copied)
//	}
//
// This follows a common pattern where -1 indicates "unknown" or "unsupported"
// (similar to HTTP Content-Length: -1 for chunked encoding).
const RowsAffectedUnsupported int64 = -1

// Dialect holds driver-specific SQL dialect values and functions.
// The zero value is not usable; each driver implementation must initialize
// all fields appropriately. See the driver packages (e.g., postgres, mysql)
// for examples.
type Dialect struct {
	// Placeholders returns a string a SQL placeholders string.
	// For example "(?, ?, ?)" or "($1, $2, $3), ($4, $5, $6)".
	Placeholders func(numCols, numRows int) string

	// Enquote is a function that quotes and escapes an
	// identifier (such as a table or column name). Typically, the func
	// uses the double-quote rune (although MySQL uses backtick).
	Enquote func(string) string

	// ExecModeFor returns the ExecMode for a SQL string. The default
	// implementation is DefaultExecModeFor, which handles standard SQL.
	// This is a function pointer to allow drivers to override exec mode
	// detection if a dialect has non-standard rules (e.g., vendor-specific
	// keywords that return rows).
	ExecModeFor func(sql string) (ExecMode, error)

	// RowKeywords are the upper-case keywords that mean that input which
	// starts with a statement such as DELETE or CREATE may return rows. If
	// empty, RETURNING is used. See [Dialect.NeverReturnsRows].
	RowKeywords []string

	// Script holds the rules for splitting a SQL script into statements, for
	// "sq sql --file". Nil means that the dialect doesn't support scripts.
	Script *sqlsplit.Rules `json:"-"`

	// NoResultColumns are for a database that returns columns even for a
	// statement that has no result, such as "PRAGMA threads=2" in DuckDB. If a
	// statement of a script may or may not have a result, and its only column has
	// one of these names, then it has none. If the database returns no columns for
	// such a statement, leave this empty.
	NoResultColumns []string

	// ImplicitCommit has the upper-case verbs of the statements that commit the
	// open transaction, if there is one, such as "CREATE" in MySQL. It's for a
	// driver with Script. If it isn't empty, a SAVEPOINT outside a transaction
	// has no effect, and "SET autocommit = 0" means that there's always a
	// transaction.
	ImplicitCommit []string

	// ClassifyFunc identifies proprietary calls before query planning.
	// The name is lower-case without the leading underscore. The argument
	// count distinguishes overloads such as SQLite's max(x) and max(x,y).
	ClassifyFunc func(name string, argc int) ast.FuncClass

	// Ops is a map of SLQ operator (e.g. "==" or "!=") to its SQL rendering.
	// The default implementation is DefaultOps, which handles standard SQL
	// operators. Drivers can override specific operators if a dialect has
	// non-standard mappings.
	Ops map[string]string

	// Type is the dialect's driver type.
	Type drivertype.Type `json:"type"`

	// Joins is the set of JOIN types (e.g. "RIGHT JOIN") that
	// the dialect supports. Not all drivers support each join type. For
	// example, MySQL doesn't support jointype.FullOuter.
	Joins []jointype.Type

	// TextKinds lists kinds in addition to kind.Text that store empty
	// strings as text during inserts and ingest column changes.
	TextKinds []kind.Kind

	// StableRead describes how to read all of a table's rows in an order that
	// repeats from one read to the next. The zero value means that the table
	// is read as is, with a plain read. See [StableRead].
	StableRead StableRead

	// IngestDecimal is the exact range of the Decimal type created for
	// document ingest. Leave it zero to require a float64 round trip.
	IngestDecimal kind.DecimalRange `json:"-"`

	// MaxBatchValues is the maximum number of values in a batch insert.
	MaxBatchValues int

	// CanWidenIngest is true when the driver can change column kinds
	// without rounding or reformatting earlier values. Other drivers
	// need the final kinds before creating the scratch table.
	CanWidenIngest bool `json:"-"`

	// SingleWriter indicates that a database of this dialect permits only one
	// write transaction at a time, so writers must be serialized. It governs
	// bulk ingest such as the table copies that populate a cross-source join
	// DB. The zero value (false) is the common case for client/server
	// databases (e.g. PostgreSQL) that permit many concurrent writers. SQLite
	// sets it true: its rollback journal serializes writers, so concurrent
	// copies otherwise contend on the file lock and fail with "database is
	// locked" (gh975).
	SingleWriter bool

	// IntBool is true if BOOLEAN is handled as an INT by the DB driver.
	IntBool bool `json:"int_bool"`

	// Catalog indicates that the database supports the catalog concept,
	// in addition to schema. For example, PostgreSQL supports catalog
	// and schema (sakila.public.actor), whereas MySQL only supports schema
	// (sakila.actor).
	Catalog bool

	// CatalogConnect indicates that the driver connects to the source's
	// catalog override, when one is set: the connection's current catalog
	// is then the override, and an unqualified table name resolves in the
	// override's default schema. For example, the Postgres and SQL Server
	// drivers open the connection to that database, whereas DuckDB stays in
	// the source's own database. It applies only when Catalog is true.
	CatalogConnect bool

	// IsRowsAffectedUnsupported indicates that this dialect does not reliably
	// report rows affected for DML operations via sql.Result.RowsAffected().
	// When true, callers should treat a 0 return from ExecSQL as "unknown"
	// rather than "zero rows". For example, ClickHouse always returns 0 for
	// INSERT, UPDATE, and DELETE operations due to protocol-level limitations.
	// The field name uses "Unsupported" (rather than "CanReportRowsAffected")
	// so that the zero value (false) represents the common case where rows
	// ARE reported, following Go idioms for sensible zero values.
	IsRowsAffectedUnsupported bool

	// CountSubmittedRows indicates that the driver reports a missing affected
	// count for an INSERT as 0, so driver.DefaultNewBatchInsert counts the
	// rows of each batch whose Exec succeeded as written, rather than the
	// affected count that the driver reports. Databricks sets it. The zero
	// value (false) counts the reported affected rows.
	CountSubmittedRows bool

	// TxSupport indicates whether the database driver supports transactions.
	// The zero value, TxFull, is real database/sql transactions, as for
	// Postgres, MySQL, SQL Server, Oracle, SQLite and DuckDB. TxNoOp means
	// that the client fakes them, so writes aren't atomic (ClickHouse,
	// rqlite). TxNone means that BeginTx fails (Databricks, Cassandra,
	// BigQuery). For TxNoOp and TxNone, sq writes records without a
	// transaction, so a failed write can leave rows already written.
	TxSupport TxSupport
}

// StableRead describes how a database reads all of a table's rows in an order
// that repeats from one read to the next. A caller that pairs the rows of two
// tables by position, because the tables have no usable key, needs this: SQL
// doesn't guarantee row order without ORDER BY, and some databases return a
// plain table read in a different order each time. For example, PostgreSQL
// can start a sequential scan of a large table partway through it, where an
// earlier scan stopped (synchronize_seqscans), or scan it in parallel, and
// ClickHouse reads a table's parts in parallel. See [sq#1598].
//
// The zero value means that the table is read as is, with a plain read. On
// most databases that read repeats, but the zero value doesn't promise it:
// DuckDB, for example, can return a table's rows in a different order from
// read to read when its preserve_insertion_order setting is off.
//
// [sq#1598]: https://github.com/neilotoole/sq/issues/1598
type StableRead struct {
	// Unsortable reports whether a column of the given database type, as
	// reported in metadata.Column.ColumnType, can't appear in ORDER BY. It
	// applies only when OrderByColumns is true. Nil means that every type
	// can be ordered.
	Unsortable func(colType string) bool

	// SortType returns the type that a column of the given database type, as
	// reported in metadata.Column.ColumnType, sorts like: two columns whose
	// types give the same SortType sort the same values in the same order.
	// For example, ClickHouse sorts a Nullable(String) column's values as it
	// does a String column's. A caller that reads two tables in the same
	// order uses it to tell whether a column whose type differs between the
	// two still sorts the same way in both. It applies only when
	// OrderByColumns is true. Nil means that each type sorts only like
	// itself.
	SortType func(colType string) string

	// StoredOrder returns the columns that give the position at which a
	// table stores each of its rows, for a table of the given database table
	// type, as reported in metadata.Table.DBTableType: ordered by them,
	// ascending, the rows come back in the order the table stores them. It
	// returns nil if such a table has no such columns. They needn't be
	// columns that SELECT * returns: on ClickHouse, they are virtual columns
	// of a MergeTree table. A caller puts them last in an order that leaves
	// out a column, so that rows that tie in that order still come back in
	// an order that repeats. It applies only when OrderByColumns is true.
	// Nil means that no table has such columns.
	StoredOrder func(dbTableType string) []string

	// TxStmts are statements to execute in a transaction before the query,
	// which then runs in the same transaction. A statement that changes a
	// setting must scope it to the transaction (for example, SET LOCAL on
	// PostgreSQL, or set_config with is_local true), so that the setting ends
	// with the transaction: it must not stay on a pooled connection, or reach
	// another client behind a connection pooler such as PgBouncer. A
	// statement that has no setting to scope, such as PostgreSQL's DISCARD
	// PLANS, may change only how the server plans later statements on the
	// connection.
	TxStmts []string

	// OrderByColumns indicates that the read must be ordered by the table's
	// columns that SELECT * returns. A caller leaves out a column that
	// Unsortable reports, and, when it reads two tables in the same order, a
	// column that SortType says sorts differently in the two. If that leaves
	// out a column, the columns that StoredOrder returns come last. The
	// columns of the table's sort order (metadata.Layout.SortOrder) come
	// first, so that a database that keeps the rows in that order needn't
	// sort the whole table. ClickHouse, for example, stores each part of a
	// table sorted by its sorting key, and merges the sorted parts.
	OrderByColumns bool
}

// String returns a log/debug-friendly representation.
func (d Dialect) String() string {
	return d.Type.String()
}

// TxSupport is the level of transaction support of a database driver. See
// Dialect.TxSupport.
type TxSupport int

const (
	// TxFull is real database/sql transactions. It is the zero value.
	TxFull TxSupport = iota

	// TxNoOp is transactions that the client fakes: begin, commit and
	// rollback do nothing, so writes aren't atomic.
	TxNoOp

	// TxNone is no transactions: BeginTx fails.
	TxNone
)

// String implements fmt.Stringer.
func (t TxSupport) String() string {
	switch t {
	case TxFull:
		return "full"
	case TxNoOp:
		return "noop"
	case TxNone:
		return "none"
	default:
		return "TxSupport(" + strconv.Itoa(int(t)) + ")"
	}
}

// defaultOps is a map of SLQ operator (e.g. "==" or "!=") to
// its default SQL rendering.
var defaultOps = map[string]string{
	`==`: `=`,
	`&&`: `AND`,
	`||`: `OR`,
	`!=`: `!=`,
}

// DefaultOps returns a default map of SLQ operator (e.g. "==" or "!=") to
// its SQL rendering. The returned map is a copy and can be safely
// modified by the caller. This function is intended for use by driver
// initialization code; callers should use Dialect.Ops instead.
func DefaultOps() map[string]string {
	ops := make(map[string]string, len(defaultOps))
	maps.Copy(ops, defaultOps)
	return ops
}

// ExecMode indicates whether a SQL statement should be executed via DB.Query
// (returns rows) or DB.Exec (returns affected count).
//
// The naming follows Go's database/sql package conventions, where DB.Query
// returns rows and DB.Exec returns an affected count. Alternative names like
// "Statement" were considered but rejected: all SQL is technically a statement,
// and Go's *sql.Stmt specifically means a prepared statement. The usql project
// (github.com/xo/usql) uses similar "query" vs "exec" terminology.
//
// See also: https://pkg.go.dev/database/sql
type ExecMode string

const (
	// ExecModeQuery indicates a SQL query that returns rows, such as SELECT.
	// Use DB.QueryContext for this mode.
	ExecModeQuery ExecMode = "query"

	// ExecModeExec indicates a SQL statement that does not return rows, such as
	// INSERT, UPDATE, DELETE, CREATE, DROP, etc. Use DB.ExecContext for this
	// mode.
	ExecModeExec ExecMode = "exec"
)

// LogValue implements slog.LogValuer.
func (m ExecMode) LogValue() slog.Value {
	return slog.StringValue(string(m))
}

// DefaultExecModeFor returns the ExecMode for a SQL string. It uses the usql
// library (github.com/xo/usql) to determine whether the SQL should be executed
// via DB.Query (returns rows) or DB.Exec (returns affected count). An error is
// returned if the SQL string is empty, contains only whitespace/comments, or is
// invalid/unparseable such that usql's FindPrefix cannot determine a statement
// prefix. This function is intended for use by driver initialization code;
// callers should use Dialect.ExecModeFor instead.
//
// See also: https://pkg.go.dev/github.com/xo/usql/drivers#QueryExecType
func DefaultExecModeFor(sqlStr string) (ExecMode, error) {
	sqlStr = strings.TrimSpace(sqlStr)
	if sqlStr == "" {
		return "", errz.New("empty SQL string")
	}

	// FindPrefix returns "" for input that starts with a semicolon.
	sqlStr = trimEmptyStmts(sqlStr)

	// Use usql's FindPrefix to extract the statement prefix (first 6 words).
	// Parameters: (sql, allowCComments, allowHashComments, allowMultilineComments)
	// Standard SQL uses -- and /* */ comments, not C-style //; however, hash (#)
	// comments are also enabled to support MySQL.
	prefix := ustmt.FindPrefix(sqlStr, false, true, true)
	if prefix == "" {
		return "", errz.New("SQL string contains only comments or is invalid")
	}

	// Use usql's QueryExecType to determine if this is a query or statement.
	// Returns (stmtType, isQuery) where isQuery=true means use Query().
	_, isQuery := udrivers.QueryExecType(prefix, sqlStr)

	// QueryExecType treats every statement that starts with WITH as a query,
	// including "WITH ... INSERT". See withStmtIsExec.
	if isQuery && withStmtIsExec(sqlStr) {
		return ExecModeExec, nil
	}

	if isQuery {
		return ExecModeQuery, nil
	}
	return ExecModeExec, nil
}
