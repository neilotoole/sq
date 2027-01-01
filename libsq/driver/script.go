package driver

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// Scripter is an optional interface implemented by a SQL driver that can run SQL
// scripts, for "sq sql --script".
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
	// better. If stmt can't run outside a script either, because the client has to
	// send or save its data, the error is from sqlsplit.NewClientDataError. See
	// DefaultStmtClass.
	Classify func(stmt sqlsplit.Stmt) (StmtClass, error)

	// IsPartial, if non-nil, returns true if stmt, which ends with the first semicolon in
	// it, is only the start of a statement. It's for a database in which a script has to
	// say that a statement has semicolons in its body, as with MySQL's DELIMITER command.
	// The argument of "sq sql" may have such a statement without that, and is then one
	// statement.
	IsPartial func(stmt sqlsplit.Stmt) bool

	// TxOpen returns true if conn has a transaction open, whether or not it has
	// changed anything. It's called once, after the script's last statement.
	TxOpen func(ctx context.Context, conn *sql.Conn) (bool, error)

	// Start, if non-nil, prepares conn for the script. It's called before the first
	// statement, and must not send anything to the database. The function that it
	// returns is called when the script has ended, whether or not it failed, and just
	// before conn is closed. libsq.ExecStmt, which runs a statement by itself, calls
	// neither Start nor TxOpen, so the other functions must work without Start.
	Start func(conn *sql.Conn) (end func(ctx context.Context), err error)

	// Check, if non-nil, is called after TxOpen, if that returned false. Its error is
	// for a statement that completed, but whose result is bad all the same. Without a
	// script, libsq.ExecSQL calls Classify and then Check for its one statement. For a
	// script, db is the script's connection.
	Check func(ctx context.Context, db sqlz.DB) error

	// CopyIn is required if Rules has CopyData. It runs stmt, such as "COPY t FROM
	// STDIN", with data as its input, and returns the number of rows that it
	// copied. If data returns an error other than io.EOF, no rows are copied.
	CopyIn func(ctx context.Context, conn *sql.Conn, stmt string, data io.Reader) (affected int64, err error)

	// QueryArgs, if non-nil, returns the arguments that are passed to QueryContext
	// with each query that the script runs on conn. They're not parameters of the
	// query, but options for the driver's database/sql driver.
	QueryArgs func(conn *sql.Conn) ([]any, error)

	// Affected, if non-nil, returns the number of rows that the last query changed.
	// It's for a database in which one query can both change rows and return others.
	// It's called once the query has completed. Without Start, it can return
	// dialect.RowsAffectedUnsupported, if the number isn't known.
	Affected func() int64

	// ErrLine, if non-nil, returns the line of the script where stmt failed with err,
	// from 1, or zero if that's not known. It's for statements that can be long, such
	// as SQL Server's batches. Without it, an error has the line that the statement
	// starts on.
	ErrLine func(stmt sqlsplit.Stmt, err error) int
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
	// rows that it returns that count, unless there's a ScriptSupport.Affected.
	ChangesRows bool

	// Uncounted is true for a Query that isn't ChangesRows, but that can change rows
	// all the same, without a count of them. For example, it runs other code, such as
	// a block. It's not needed for the kinds of statement that libsq.ExecStmt knows.
	Uncounted bool

	// QueryAlone is true for a statement that isn't a Query in a script, because nobody
	// needs its rows there, but is one if it runs by itself. See libsq.ExecStmt.
	QueryAlone bool

	// QueryArgs is true for a Query that needs ScriptSupport.QueryArgs even if it isn't
	// in a script. See libsq.ExecStmt.
	QueryArgs bool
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

// MayWrite returns true if query, which has started to return its results from the
// database of drvr, isn't known to only read. It can have more than one statement. It
// isn't run. MayWrite doesn't know what a function does. It asks drvr, if that's a
// QueryWriteDetector.
func MayWrite(drvr SQLDriver, query string) bool {
	if d, ok := drvr.(QueryWriteDetector); ok {
		return d.QueryMayWrite(query, true)
	}
	scripter, ok := drvr.(Scripter)
	if !ok {
		return true
	}
	rules := scripter.ScriptSupport().Rules
	// An INSERT can have a lot of data, and sq may be about to exit, so don't read it.
	if verb, err := sqlsplit.FirstVerb(query, rules); err == nil && verbWrites(verb) {
		return true
	}
	splitter := sqlsplit.New(strings.NewReader(query), rules)
	for {
		stmt, err := splitter.Next()
		if err != nil {
			return !errors.Is(err, io.EOF)
		}
		if stmtMayWrite(stmt, rules) {
			return true
		}
	}
}

// verbWrites returns true if a statement with verb, which is a [sqlsplit.Stmt.Verb], isn't
// known to only read, whatever follows. It's for the databases whose driver isn't a
// QueryWriteDetector.
func verbWrites(verb string) bool {
	switch verb {
	case "SELECT", "VALUES", "TABLE", "FROM", "SHOW", "DESCRIBE", "DESC", "SUMMARIZE", "PIVOT", "UNPIVOT", "LIST", "SET":
		return false
	case "", "EXPLAIN", "PRAGMA":
		return false // See stmtMayWrite.
	default:
		return true
	}
}

// stmtMayWrite is MayWrite for one statement, if there's no QueryWriteDetector.
func stmtMayWrite(stmt sqlsplit.Stmt, rules *sqlsplit.Rules) bool {
	var word string
	switch stmt.Verb {
	case "":
		// If it's not a query in parentheses, it can be a block with a label.
		return !strings.HasPrefix(stmt.Text, "(")
	case "EXPLAIN":
		word = "ANALYZE" // It runs the statement.
	case "PRAGMA":
		word = "=" // As in "PRAGMA journal_mode = WAL".
	default:
		return verbWrites(stmt.Verb)
	}
	has, err := sqlsplit.HasWord(stmt, rules, word)
	return has || err != nil
}
