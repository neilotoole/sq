package mysql

import (
	"context"
	"database/sql"
	"slices"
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
		TxOpen:   txOpen,
	}
}

// classifyStmt implements driver.ScriptSupport.Classify. Many kinds of statement
// can return rows, such as "HANDLER t READ FIRST", "XA RECOVER", and "SET
// STATEMENT ... FOR SELECT 1" in MariaDB. A statement that returns none can be run
// as a query too, but the number of rows that it affected is then lost. So only
// the statements for which that counts aren't queries.
func classifyStmt(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
	class = driver.DefaultStmtClass(stmt, execModeFor)
	switch stmt.Verb {
	case "LOAD":
		// The others are LOAD DATA and LOAD XML.
		var isIndex bool
		isIndex, err = sqlsplit.HasWord(stmt, sqlsplit.MySQL(), "INDEX")
		class.ChangesRows = !isIndex
	case "SET":
		inner, ok, innerErr := setStatementFor(stmt)
		if innerErr != nil || ok {
			return inner, innerErr
		}
	default:
	}
	class.Query = class.Query || !class.ChangesRows
	return class, err
}

// setStatementFor returns the class of the statement that stmt runs, if stmt is
// like "SET STATEMENT max_statement_time=1 FOR DELETE FROM t", which MariaDB has.
// Otherwise, ok is false.
func setStatementFor(stmt sqlsplit.Stmt) (class driver.StmtClass, ok bool, err error) {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.MySQL())
	if err != nil || len(toks) < 2 || !strings.EqualFold(toks[1], "STATEMENT") {
		return class, false, err
	}
	// A FOR in parentheses is part of a value, as in "SUBSTRING('60' FROM 1 FOR 2)".
	depth := 0
	i := slices.IndexFunc(toks, func(tok string) bool {
		switch tok {
		case "(":
			depth++
		case ")":
			depth--
		default:
		}
		return depth == 0 && strings.EqualFold(tok, "FOR")
	})
	if i < 0 {
		return class, false, nil
	}
	inner, err := sqlsplit.New(strings.NewReader(strings.Join(toks[i+1:], " ")), sqlsplit.MySQL()).Next()
	if err != nil {
		return class, false, nil //nolint:nilerr // The database's error is better.
	}
	class, err = classifyStmt(inner)
	return class, true, err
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

// txOpen implements driver.ScriptSupport.TxOpen. MariaDB has a variable that says
// whether there's a transaction. MySQL has nothing for this that every user can
// use, but it refuses to change the characteristics of a transaction that's in
// progress.
func txOpen(ctx context.Context, conn *sql.Conn) (open bool, err error) {
	err = conn.QueryRowContext(ctx, "SELECT @@in_transaction").Scan(&open)
	if !hasErrCode(err, errNumUnknownSysVar) {
		return open, errw(err)
	}
	_, err = conn.ExecContext(ctx, "SET TRANSACTION READ WRITE")
	if hasErrCode(err, errNumTxInProgress) {
		return true, nil
	}
	return false, errw(err)
}
