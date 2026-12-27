package mysql

import (
	"context"
	"database/sql"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	return driver.ScriptSupport{
		Rules:    sqlsplit.MySQL(),
		Classify: classifyStmt,
		TxState:  txState,
	}
}

// classifyStmt implements driver.ScriptSupport.Classify.
func classifyStmt(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	class, err := driver.DefaultStmtClass(stmt, sqlsplit.MySQL(), execModeFor)
	if stmt.Verb == "LOAD" { // Such as LOAD DATA.
		class.ChangesRows = true
	}
	return class, err
}

// execModeFor implements dialect.Dialect.ExecModeFor. Statements such as "CHECK
// TABLE t" return rows. That's also how they report an error.
func execModeFor(stmt string) (dialect.ExecMode, error) {
	first, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.MySQL()).Next()
	if err == nil {
		switch first.Verb {
		case "ANALYZE", "CACHE", "CHECK", "CHECKSUM", "HELP", "OPTIMIZE", "REPAIR":
			return dialect.ExecModeQuery, nil
		default:
		}
	}
	return dialect.DefaultExecModeFor(stmt)
}

// txState implements driver.ScriptSupport.TxState. MySQL has no function for this
// that every user can call, but it refuses to change the characteristics of a
// transaction that's in progress. This sets what is already the default for the
// next one.
func txState(ctx context.Context, conn *sql.Conn) (driver.TxState, error) {
	_, err := conn.ExecContext(ctx, "SET TRANSACTION READ WRITE")
	if hasErrCode(err, errNumTxInProgress) {
		return driver.TxOpen, nil
	}
	if err != nil {
		return driver.TxNone, errw(err)
	}
	var autocommit bool
	if err = conn.QueryRowContext(ctx, "SELECT @@autocommit").Scan(&autocommit); err != nil {
		return driver.TxNone, errw(err)
	}
	if !autocommit {
		return driver.TxPending, nil
	}
	return driver.TxNone, nil
}
