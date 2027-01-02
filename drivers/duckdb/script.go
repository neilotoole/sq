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
		Classify: (&stmtClassifier{prepared: map[string]driver.StmtClass{}}).classify,
		TxOpen:   txOpen,
	}
}

// stmtClassifier classifies the statements of one script.
type stmtClassifier struct {
	// prepared has the class of each prepared statement, by its name in lower case.
	prepared map[string]driver.StmtClass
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

// prepare records the class of the statement that stmt, a PREPARE, prepares.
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
	c.prepared[stmtName(toks[1])] = class
	return err
}

// classifyExecute returns the class of stmt, which is an EXECUTE.
func (c *stmtClassifier) classifyExecute(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
	class = driver.StmtClass{Query: true, NoResultColumns: noResultColumns}
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.DuckDB())
	if err != nil || len(toks) < 2 {
		return class, err
	}
	prepared := c.prepared[stmtName(toks[1])]
	switch {
	case prepared.ChangesRows:
		return prepared, nil
	case prepared.Query && len(prepared.NoResultColumns) == 0:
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
		// RETURN_FILES can also be set to false. Then there's only a "Count".
		class.NoResultColumns = noResultColumns
		class.Query, err = copyReturnsFiles(stmt)
		return class, err
	case "CREATE":
		// "CREATE TABLE t AS SELECT 1" has a number of affected rows. For others, it's zero.
		class.ChangesRows = true
	case "CALL":
		// A "Count" is from a macro, and not from DuckDB.
		class.NoResultColumns = noResultColumns[:1]
	case "PRAGMA":
		class.NoResultColumns = noResultColumns
	default:
	}
	return class, nil
}

// copyReturnsFiles returns true if stmt, a COPY ... TO, has the option
// RETURN_FILES, and not RETURN_STATS. DuckDB doesn't allow both. The rows of
// RETURN_STATS aren't printed, because sq can't read one of the columns, which is a
// VARIANT.
func copyReturnsFiles(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.DuckDB())
	if err != nil {
		return false, err
	}
	// The options come after TO. What's before it can be a query.
	var depth int
	var files, stats bool
	for _, tok := range toks {
		switch strings.ToUpper(strings.Trim(tok, `"`)) {
		case "(":
			depth++
		case ")":
			depth--
		case "TO":
			if depth == 0 {
				files, stats = false, false
			}
		case "RETURN_FILES":
			files = true
		case "RETURN_STATS":
			stats = true
		default:
		}
	}
	return files && !stats, nil
}

// txOpen implements driver.ScriptSupport.TxOpen. Outside a transaction, each
// statement has one of its own, with another ID. Trying to begin a transaction
// would also show whether there's one already, but would abort it. The script can
// define a macro that hides the function, so its name is qualified.
func txOpen(ctx context.Context, conn *sql.Conn) (bool, error) {
	var ids [2]uint64
	for i := range ids {
		row := conn.QueryRowContext(ctx, "SELECT system.main.current_transaction_id()")
		if err := row.Scan(&ids[i]); err != nil {
			return false, errw(err)
		}
	}
	return ids[0] == ids[1], nil
}
