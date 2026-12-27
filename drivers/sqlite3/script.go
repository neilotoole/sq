package sqlite3

import (
	"context"
	"database/sql"

	sqlite3 "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	rules := sqlsplit.SQLite()
	return driver.ScriptSupport{
		Rules: rules,
		Classify: func(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
			return driver.DefaultStmtClass(stmt, rules, dialect.DefaultExecModeFor)
		},
		TxState: txState,
	}
}

// txState implements driver.ScriptSupport.TxState. A SAVEPOINT outside a
// transaction also begins one.
func txState(_ context.Context, conn *sql.Conn) (state driver.TxState, err error) {
	err = conn.Raw(func(driverConn any) error {
		sqliteConn, ok := driverConn.(*sqlite3.SQLiteConn)
		if !ok {
			return errz.Errorf("unexpected SQLite connection type %T", driverConn)
		}
		if !sqliteConn.AutoCommit() {
			state = driver.TxOpen
		}
		return nil
	})
	return state, errz.Err(err)
}
