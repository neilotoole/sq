package duckdb

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	return driver.ScriptSupport{
		Rules:    sqlsplit.DuckDB(),
		Classify: (&stmtClassifier{returnsRows: map[string]bool{}}).classify,
		TxState:  txState,
	}
}

// stmtClassifier classifies the statements of one script.
type stmtClassifier struct {
	// returnsRows says of each prepared statement whether it returns rows, by its
	// name in lower case.
	returnsRows map[string]bool
}

// classify implements driver.ScriptSupport.Classify.
func (c *stmtClassifier) classify(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
	switch stmt.Verb {
	case "PREPARE":
		return driver.StmtClass{}, c.prepare(stmt)
	case "EXECUTE":
		return c.classifyExecute(stmt)
	default:
		return classifyStmt(stmt)
	}
}

// prepare records whether the statement that stmt, a PREPARE, prepares returns
// rows.
func (c *stmtClassifier) prepare(stmt sqlsplit.Stmt) error {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.DuckDB())
	if err != nil {
		return err
	}
	// It's like "PREPARE p AS SELECT 1".
	i := slices.IndexFunc(toks, func(tok string) bool { return strings.EqualFold(tok, "AS") })
	if i < 2 {
		return nil // Not valid.
	}
	inner, err := sqlsplit.New(strings.NewReader(strings.Join(toks[i+1:], " ")), sqlsplit.DuckDB()).Next()
	if err != nil {
		return nil //nolint:nilerr // DuckDB's error is better.
	}
	class, err := classifyStmt(inner)
	c.returnsRows[stmtName(toks[1])] = class.Query && len(class.NoResultColumns) == 0
	return err
}

// classifyExecute returns the class of stmt, which is an EXECUTE.
func (c *stmtClassifier) classifyExecute(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
	class = driver.StmtClass{Query: true, MayChangeRows: true, NoResultColumns: noResultColumns}
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.DuckDB())
	if err != nil || len(toks) < 2 {
		return class, err
	}
	if c.returnsRows[stmtName(toks[1])] {
		class.NoResultColumns = nil
	}
	return class, nil
}

// stmtName returns the name of a prepared statement, as written in tok.
func stmtName(tok string) string {
	return strings.ToLower(strings.Trim(tok, `"`))
}

// noResultColumns is for driver.StmtClass.NoResultColumns. For example, "PRAGMA
// threads=2" returns "Success", and an EXECUTE of an INSERT returns "Count".
var noResultColumns = []string{"Success", "Count"}

// classifyStmt returns the class of stmt, which isn't an EXECUTE.
func classifyStmt(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
	rules := sqlsplit.DuckDB()
	class = driver.DefaultStmtClass(stmt, execModeFor)
	switch stmt.Verb {
	case "COPY":
		if class.ChangesRows, _, err = sqlsplit.CopyTarget(stmt, rules); err != nil || class.ChangesRows {
			return class, err
		}
		// It can also be the name of a column, or be set to false. Then there's only
		// a "Count". The rows of RETURN_STATS aren't printed, because sq can't read
		// one of the columns, which is a VARIANT.
		class.NoResultColumns = noResultColumns
		class.Query, err = sqlsplit.HasWord(stmt, rules, "RETURN_FILES")
		return class, err
	case "CALL", "PRAGMA":
		class.NoResultColumns = noResultColumns
	default:
	}
	if class.Query && !class.ChangesRows {
		class.MayChangeRows, err = driver.QueryMayChangeRows(stmt, rules)
	}
	return class, err
}

// txState implements driver.ScriptSupport.TxState. Outside a transaction, each
// statement has one of its own, with another ID. Trying to begin a transaction
// would also show whether there's one already, but would abort it. The script can
// define a macro that hides the function, so its name is qualified.
func txState(ctx context.Context, conn *sql.Conn) (driver.TxState, error) {
	var ids [2]uint64
	for i := range ids {
		row := conn.QueryRowContext(ctx, "SELECT system.main.current_transaction_id()")
		if err := row.Scan(&ids[i]); err != nil {
			return driver.TxNone, errw(err)
		}
	}
	if ids[0] == ids[1] {
		return driver.TxOpen, nil
	}
	return driver.TxNone, nil
}
