package rqlite

import (
	"context"
	"database/sql"
	"slices"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	s := &script{}
	return driver.ScriptSupport{
		Rules:    sqlsplit.SQLite(),
		Classify: s.classify,
		TxOpen: func(context.Context, *sql.Conn) (bool, error) {
			// See classify.
			return false, nil
		},
		QueryArgs: func(*sql.Conn) ([]any, error) {
			return []any{unifiedQuery{strong: &s.changesConn}}, nil
		},
	}
}

// script is what ScriptSupport needs to remember about one script.
type script struct {
	// changesConn is true if the script has a statement that can change something that
	// only the server's connection for writes has: a PRAGMA, or one that creates a
	// temporary table. Later queries must then run on that connection too.
	changesConn bool
}

// classify implements driver.ScriptSupport.Classify. Each statement is a request of
// its own, and rqlite can't keep a transaction open between requests. It would
// accept some of these statements, such as SAVEPOINT, and the script would go on
// without a transaction.
func (s *script) classify(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	switch stmt.Verb {
	case "PRAGMA":
		s.changesConn = true
	case "CREATE":
		isTemp, err := sqlsplit.HasWord(stmt, sqlsplit.SQLite(), "TEMP", "TEMPORARY")
		if err != nil {
			return driver.StmtClass{}, err
		}
		s.changesConn = s.changesConn || isTemp
	case "BEGIN", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE":
		return driver.StmtClass{}, errz.Errorf(
			"%s is not supported: rqlite runs each statement in its own transaction", stmt.Verb,
		)
	}
	class := driver.DefaultStmtClass(stmt, dialect.DefaultExecModeFor)
	// The /db/query endpoint refuses what writes. For another query, it's used if the query
	// isn't in a script, because /db/request needs more permissions. See unifiedQuery.
	class.QueryArgs = class.Query && class.ChangesRows
	if stmt.Verb == "PRAGMA" {
		toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.SQLite())
		if err != nil {
			return driver.StmtClass{}, err
		}
		class.QueryArgs = slices.Contains(toks, "=")
	}
	return class, nil
}
