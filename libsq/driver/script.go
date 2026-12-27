package driver

import (
	"context"
	"database/sql"
	"io"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// Scripter is an optional interface implemented by a SQL driver that can run SQL
// scripts, for "sq sql --file".
type Scripter interface {
	// ScriptSupport returns what's specific to the driver's database.
	ScriptSupport() ScriptSupport
}

// ScriptSupport is what libsq.ExecScript needs to know about a database. The
// first three fields are required.
type ScriptSupport struct {
	// Rules say how to split a script into statements.
	Rules *sqlsplit.Rules

	// Classify says how to run stmt. An error is for a statement that can't run in
	// a script. It isn't for invalid SQL: the database's own error for that is
	// better. See DefaultStmtClass.
	Classify func(stmt sqlsplit.Stmt) (StmtClass, error)

	// TxState returns the state of conn. It must not change that, or anything
	// else that the script can notice.
	TxState func(ctx context.Context, conn *sql.Conn) (TxState, error)

	// CopyIn is required if Rules has CopyData. It runs stmt, such as "COPY t FROM
	// STDIN", with data as its input, and returns the number of rows that it
	// copied. If data returns an error other than io.EOF, no rows are copied.
	CopyIn func(ctx context.Context, conn *sql.Conn, stmt string, data io.Reader) (affected int64, err error)

	// QueryArgs, if non-nil, returns the arguments that are passed to QueryContext
	// with each query that the script runs on conn. They're not parameters of the
	// query, but options for the driver's database/sql driver.
	QueryArgs func(conn *sql.Conn) ([]any, error)

	// BeginTx and CommitTx are the statements that begin and commit a transaction.
	// If empty, they're BEGIN and COMMIT. They're only used if TxState returned
	// TxNone.
	BeginTx, CommitTx string
}

// StmtClass says what a statement of a script does, as far as that matters for
// running it.
type StmtClass struct {
	// NoResultColumns are for a Query that may turn out to have no result, in a
	// database that then still returns a column. If the only column has one of
	// these names, there's no result. For example, "PRAGMA threads=2" returns
	// "Success" in DuckDB.
	NoResultColumns []string

	// Query is true if the statement can return rows. It's not certain that it
	// does: "CALL p()" is a Query too.
	Query bool

	// ChangesRows is true if the statement inserts, updates or deletes rows, which
	// then count as affected. Databases can also report a count for other
	// statements, but it means something else, or nothing. For a Query, it's the
	// rows that it returns that count.
	ChangesRows bool

	// MayChangeRows is true for a Query that may change rows, although ChangesRows
	// is false, as in "WITH x AS (DELETE FROM t RETURNING a) SELECT a FROM x". Those
	// rows don't count as affected. If there's no transaction open, the statement
	// gets one of its own, so that the changes aren't kept if its result can't be
	// written. See QueryMayChangeRows.
	MayChangeRows bool
}

// DefaultStmtClass returns the StmtClass of stmt, for a database without any
// special cases. A driver can use it for the statements that aren't special. Arg
// execModeFor is dialect.Dialect.ExecModeFor.
func DefaultStmtClass(stmt sqlsplit.Stmt, execModeFor func(string) (dialect.ExecMode, error)) StmtClass {
	switch stmt.Verb {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE", "TRUNCATE":
		return StmtClass{ChangesRows: true, Query: stmt.Returning}
	case "", "WITH", "PRAGMA", "CALL", "EXECUTE":
		// Without a verb, it's a query such as "(SELECT 1)", or not a statement.
		return StmtClass{Query: true}
	default:
		// The error is for text that isn't a statement.
		mode, err := execModeFor(stmt.Verb)
		return StmtClass{Query: err == nil && mode == dialect.ExecModeQuery}
	}
}

// QueryMayChangeRows returns the value of StmtClass.MayChangeRows for stmt, which
// is a Query without ChangesRows. It's for a database in which a statement that
// changes rows can be part of a query, or in which EXPLAIN can run it. It can
// return true for a query that changes nothing. It returns false for a CALL,
// because a procedure may need to commit, and for a SELECT that calls a function
// that changes rows, because that can't be known.
func QueryMayChangeRows(stmt sqlsplit.Stmt, rules *sqlsplit.Rules) (bool, error) {
	if stmt.Verb == "CALL" {
		return false, nil
	}
	return sqlsplit.HasWord(stmt, rules, "INSERT", "UPDATE", "DELETE", "MERGE", "EXECUTE")
}

// TxState says whether a connection has a transaction open.
type TxState int

const (
	// TxNone means that there's no transaction: the next statement commits by
	// itself, unless it begins one.
	TxNone TxState = iota

	// TxOpen means that there's an open transaction, whether or not it has changed
	// anything.
	TxOpen

	// TxPending means that there's no open transaction, but that the next
	// statement begins one, as after "SET autocommit = 0" in MySQL.
	TxPending
)
