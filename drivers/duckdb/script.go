package duckdb

import (
	"context"
	"database/sql"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	return driver.ScriptSupport{
		Rules:    sqlsplit.DuckDB(),
		Classify: classifyStmt,
		TxState:  txState,
	}
}

// classifyStmt implements driver.ScriptSupport.Classify.
func classifyStmt(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
	rules := sqlsplit.DuckDB()
	if class, err = driver.DefaultStmtClass(stmt, rules, execModeFor); err != nil {
		return class, err
	}
	switch stmt.Verb {
	case "COPY":
		class.ChangesRows, _, err = sqlsplit.CopyTarget(stmt, rules)
	case "CALL", "EXECUTE", "PRAGMA":
		// For example, "PRAGMA threads=2" returns "Success", and an EXECUTE of an
		// INSERT returns "Count".
		class.NoResultColumns = []string{"Success", "Count"}
	default:
	}
	return class, err
}

// txState implements driver.ScriptSupport.TxState. Outside a transaction, each
// statement has one of its own, with another ID. Trying to begin a transaction
// would also show whether there's one already, but would abort it.
func txState(ctx context.Context, conn *sql.Conn) (driver.TxState, error) {
	var ids [2]uint64
	for i := range ids {
		if err := conn.QueryRowContext(ctx, "SELECT current_transaction_id()").Scan(&ids[i]); err != nil {
			return driver.TxNone, errw(err)
		}
	}
	if ids[0] == ids[1] {
		return driver.TxOpen, nil
	}
	return driver.TxNone, nil
}
