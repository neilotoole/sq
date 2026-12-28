package rqlite

import (
	"context"
	"database/sql"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	return driver.ScriptSupport{
		Rules:    sqlsplit.SQLite(),
		Classify: classifyScriptStmt,
		TxOpen: func(context.Context, *sql.Conn) (bool, error) {
			// See classifyScriptStmt.
			return false, nil
		},
		QueryArgs: func(*sql.Conn) ([]any, error) {
			return []any{unifiedQuery{}}, nil
		},
	}
}

// classifyScriptStmt implements driver.ScriptSupport.Classify. Each statement is
// a request of its own, and rqlite can't keep a transaction open between requests.
// It would accept some of these statements, such as SAVEPOINT, and the script would
// go on without a transaction.
func classifyScriptStmt(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	switch stmt.Verb {
	case "BEGIN", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE":
		return driver.StmtClass{}, errz.Errorf(
			"%s is not supported: rqlite runs each statement in its own transaction", stmt.Verb,
		)
	default:
		return driver.DefaultStmtClass(stmt, dialect.DefaultExecModeFor), nil
	}
}
