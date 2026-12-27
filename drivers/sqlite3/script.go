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
	return driver.ScriptSupport{
		Rules: sqlsplit.SQLite(),
		Classify: func(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
			return driver.DefaultStmtClass(stmt, dialect.DefaultExecModeFor), nil
		},
		TxOpen: txOpen,
	}
}

// txOpen implements driver.ScriptSupport.TxOpen. A SAVEPOINT outside a
// transaction also begins one.
func txOpen(_ context.Context, conn *sql.Conn) (open bool, err error) {
	err = conn.Raw(func(driverConn any) error {
		sqliteConn, ok := driverConn.(*sqlite3.SQLiteConn)
		if !ok {
			return errz.Errorf("unexpected SQLite connection type %T", driverConn)
		}
		open = !sqliteConn.AutoCommit()
		return nil
	})
	return open, errz.Err(err)
}
