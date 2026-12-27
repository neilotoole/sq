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
		TxState:  txState,

		// START TRANSACTION and COMMIT would release the locks of LOCK TABLES. This
		// begins a transaction with the next statement, and then commits it.
		BeginTx:  "SET autocommit = 0",
		CommitTx: "SET autocommit = 1",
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
	case "ANALYZE":
		class.MayChangeRows, err = analyzeMayChangeRows(stmt)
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

// analyzeMayChangeRows returns true if stmt is like "ANALYZE DELETE FROM t", which
// runs the DELETE in MariaDB. It's not for "ANALYZE TABLE t UPDATE HISTOGRAM ON a".
func analyzeMayChangeRows(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.MySQL())
	if err != nil {
		return false, err
	}
	for _, tok := range toks[1:] {
		switch strings.ToUpper(tok) {
		case "LOCAL", "NO_WRITE_TO_BINLOG":
			continue
		case "TABLE", "TABLES":
			return false, nil
		default:
		}
		break
	}
	return sqlsplit.HasWord(stmt, sqlsplit.MySQL(), "INSERT", "UPDATE", "DELETE", "REPLACE")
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

// txState implements driver.ScriptSupport.TxState. MariaDB has a variable that
// says whether there's a transaction. For MySQL, see mysqlTxOpen.
func txState(ctx context.Context, conn *sql.Conn) (driver.TxState, error) {
	var open, autocommit bool
	err := conn.QueryRowContext(ctx, "SELECT @@in_transaction, @@autocommit").Scan(&open, &autocommit)
	if hasErrCode(err, errNumUnknownSysVar) {
		if open, err = mysqlTxOpen(ctx, conn); err == nil {
			err = conn.QueryRowContext(ctx, "SELECT @@autocommit").Scan(&autocommit)
		}
	}
	switch {
	case err != nil:
		return driver.TxNone, errw(err)
	case open:
		return driver.TxOpen, nil
	case !autocommit:
		return driver.TxPending, nil
	default:
		return driver.TxNone, nil
	}
}

// mysqlTxOpen returns true if conn, which is to MySQL, has a transaction open.
// MySQL has no function for this that every user can call, but it refuses to
// change the characteristics of a transaction that's in progress. If there's none,
// this undoes what the script has set for the next one. That doesn't matter at the
// end of the script. Before then, TxState is only called for statements that both
// change and return rows, which MySQL doesn't have.
func mysqlTxOpen(ctx context.Context, conn *sql.Conn) (bool, error) {
	_, err := conn.ExecContext(ctx, "SET TRANSACTION READ WRITE")
	if hasErrCode(err, errNumTxInProgress) {
		return true, nil
	}
	return false, err
}
