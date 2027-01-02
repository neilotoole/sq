package mysql

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	// released is true if the last statement closed the connection.
	var released bool
	return driver.ScriptSupport{
		Rules: sqlsplit.MySQL(),
		Classify: func(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
			if released, err = isRelease(stmt); err != nil {
				return class, err
			}
			return classifyStmt(stmt)
		},
		IsPartial: isPartial,
		TxOpen: func(ctx context.Context, conn *sql.Conn) (bool, error) {
			if released {
				return false, nil
			}
			return txOpen(ctx, conn)
		},
	}
}

// isPartial implements driver.ScriptSupport.IsPartial. For example, it returns true for
// "CREATE PROCEDURE p() BEGIN SELECT 1;".
func isPartial(stmt sqlsplit.Stmt) bool {
	toks, err := sqlsplit.Tokens(strings.ToUpper(stmt.Text), sqlsplit.MySQL())
	if err != nil || len(toks) == 0 || slices.Index(toks, ";") != len(toks)-1 {
		return false
	}
	toks, ok := routineBody(toks)
	if !ok {
		return false
	}

	depth := 0 // Of what an END closes.
	for i, tok := range toks {
		if i > 0 && (toks[i-1] == "@" || toks[i-1] == ".") {
			continue // It's a name, as in "@end" or "t.end".
		}
		switch tok {
		case "BEGIN", "CASE", "LOOP", "WHILE":
			depth++
		case "REPEAT":
			if toks[i+1] != "(" { // There's also a function.
				depth++
			}
		case "THEN", "DO":
			// If nothing is open, it's that of an IF, or of MariaDB's FOR. The IF itself
			// could be the function.
			if depth == 0 {
				depth++
			}
		case "END":
			depth--
		}
	}
	return depth > 0
}

// routineBody returns the part of a statement that can have the body of a routine. Arg
// toks are the statement's tokens in upper case. If it can't have one, ok is false.
func routineBody(toks []string) (body []string, ok bool) {
	switch toks[0] {
	case "CREATE", "ALTER":
	case "SET":
		i := setStatementForIndex(toks)
		if i < 0 {
			return nil, false
		}
		return routineBody(toks[i+1:])
	case "BEGIN":
		// Without a routine, MariaDB has "BEGIN NOT ATOMIC". Otherwise, it's a transaction.
		return toks, len(toks) > 1 && toks[1] == "NOT"
	case "CASE", "FOR", "IF", "LOOP", "REPEAT", "WHILE":
		return toks, true // Only in MariaDB.
	default:
		return nil, false
	}

	hasDefiner := false
	for i, tok := range toks {
		switch tok {
		case "DEFINER":
			// It can be like "CURRENT_USER()" or "user@localhost".
			hasDefiner = true
		case "PROCEDURE", "FUNCTION", "TRIGGER":
			return toks[i+1:], true
		case "EVENT":
			// It has a DO in front of its body.
			do := slices.Index(toks, "DO")
			return toks[do+1:], do > 0
		case "VIEW":
			return nil, false // What follows can be a name, such as "event".
		case "DATABASE", "INDEX", "ROLE", "SCHEMA", "SEQUENCE", "SERVER", "TABLE", "TABLESPACE", "USER", "(":
			if !hasDefiner {
				return nil, false // As above.
			}
		}
	}
	return nil, false
}

// isRelease returns true if stmt is like "COMMIT RELEASE", which ends the
// transaction, and then makes the server close the connection.
func isRelease(stmt sqlsplit.Stmt) (bool, error) {
	if stmt.Verb != "COMMIT" && stmt.Verb != "ROLLBACK" {
		return false, nil
	}
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.MySQL())
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(toks, func(tok string) bool { return strings.EqualFold(tok, "RELEASE") })
	// "ROLLBACK TO release" is about a savepoint.
	return i > 0 && !strings.EqualFold(toks[i-1], "NO") && !slices.ContainsFunc(toks[:i], func(tok string) bool {
		return strings.EqualFold(tok, "TO")
	}), nil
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
		var isQuery bool
		isQuery, err = analyzeIsQuery(stmt)
		return driver.StmtClass{Query: isQuery, Uncounted: !isQuery}, err
	case "CREATE":
		// "CREATE TABLE t AS SELECT 1" has a number of affected rows. That of "CREATE INDEX"
		// is the number of rows that MySQL copied to do it.
		class.ChangesRows, err = createsTable(stmt)
	case "ALTER":
		// So can this, but "ALTER TABLE t CHECK PARTITION p" returns rows.
		var isPartition bool
		if isPartition, err = alterIsPartition(stmt); err != nil || !isPartition {
			return class, err
		}
		class.Uncounted = true
	case "", "WITH", "CALL", "EXECUTE":
		// The verb of "(SELECT 1) INTO @a" is empty. This is also for a statement that a
		// SET STATEMENT runs, which libsq.ExecStmt can't see.
		class.Uncounted = true
	case "BEGIN", "CASE", "FOR", "IF", "LOOP", "REPEAT", "WHILE":
		// It's a block in MariaDB, except for a BEGIN that begins a transaction.
		var toks []string
		toks, err = sqlsplit.Tokens(strings.ToUpper(stmt.Text), sqlsplit.MySQL())
		class.Uncounted = stmt.Verb != "BEGIN" || (len(toks) > 1 && toks[1] == "NOT")
	default:
	}
	class.Query = class.Query || !class.ChangesRows
	return class, err
}

// alterIsPartition returns true if stmt, whose verb is ALTER, is like "ALTER TABLE t
// CHECK PARTITION p". That's not so for an ALTER EVENT that has one in its body.
func alterIsPartition(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := sqlsplit.Tokens(strings.ToUpper(stmt.Text), sqlsplit.MySQL())
	if err != nil {
		return false, err
	}
	// It can be "ALTER ONLINE IGNORE TABLE" in MariaDB.
	return slices.Contains(toks[1:min(len(toks), 4)], "TABLE") && slices.Contains(toks, "PARTITION"), nil
}

// analyzeIsQuery returns true if stmt, whose verb is ANALYZE, returns rows that can be
// read. That's so for "ANALYZE TABLE t" and "ANALYZE FORMAT=JSON DELETE FROM t". Without
// the FORMAT, MariaDB runs the DELETE, and then returns columns that can't be read
// (#1388), so that it would seem to have failed.
func analyzeIsQuery(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := sqlsplit.Tokens(strings.ToUpper(stmt.Text), sqlsplit.MySQL())
	if err != nil {
		return false, err
	}
	start := toks[1:min(len(toks), 4)]
	return slices.Contains(start, "TABLE") || slices.Contains(start, "TABLES") ||
		slices.Equal(start, []string{"FORMAT", "=", "JSON"}), nil
}

// createsTable returns true if stmt, whose verb is CREATE, is a CREATE TABLE.
func createsTable(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := sqlsplit.Tokens(strings.ToUpper(stmt.Text), sqlsplit.MySQL())
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(toks, func(tok string) bool {
		return !slices.Contains([]string{"CREATE", "OR", "REPLACE", "TEMPORARY"}, tok)
	})
	return i > 0 && toks[i] == "TABLE", nil
}

// setStatementFor returns the class of the statement that stmt runs, if stmt is
// like "SET STATEMENT max_statement_time=1 FOR DELETE FROM t", which MariaDB has.
// Otherwise, ok is false.
func setStatementFor(stmt sqlsplit.Stmt) (class driver.StmtClass, ok bool, err error) {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.MySQL())
	if err != nil {
		return class, false, err
	}
	i := setStatementForIndex(toks)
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

// setStatementForIndex returns the index of the FOR in toks, which are those of a
// statement whose verb is SET, or -1 if it's not a SET STATEMENT.
func setStatementForIndex(toks []string) int {
	if len(toks) < 2 || !strings.EqualFold(toks[1], "STATEMENT") {
		return -1
	}
	// A FOR in parentheses is part of a value, as in "SUBSTRING('60' FROM 1 FOR 2)".
	depth := 0
	return slices.IndexFunc(toks, func(tok string) bool {
		switch tok {
		case "(":
			depth++
		case ")":
			depth--
		default:
		}
		return depth == 0 && strings.EqualFold(tok, "FOR")
	})
}

// execModeFor implements dialect.Dialect.ExecModeFor. Statements such as "CHECK
// TABLE t" return rows. That's also how they report an error.
func execModeFor(stmt string) (dialect.ExecMode, error) {
	if isReportStmt(stmt) {
		return dialect.ExecModeQuery, nil
	}
	return dialect.DefaultExecModeFor(stmt)
}

// isReportStmt returns true if stmt is a single statement like "CHECK TABLE t".
// With multiStatements=true in the location, there can be more, and an error of a
// later one is lost if they're run as a query.
func isReportStmt(stmt string) bool {
	sp := sqlsplit.New(strings.NewReader(stmt), sqlsplit.MySQL())
	first, err := sp.Next()
	if err != nil {
		return false
	}
	if _, err = sp.Next(); !errors.Is(err, io.EOF) {
		return false
	}

	switch first.Verb {
	case "CACHE", "CHECK", "CHECKSUM", "HELP", "OPTIMIZE", "REPAIR":
		return true
	case "ANALYZE":
		// In MariaDB, "ANALYZE DELETE FROM t" runs the DELETE, and then returns columns
		// that can't be read (#1388), so that it would seem to have failed.
		toks, err := sqlsplit.Tokens(first.Text, sqlsplit.MySQL())
		return err == nil && slices.ContainsFunc(toks[1:min(len(toks), 3)], func(tok string) bool {
			return strings.EqualFold(tok, "TABLE") || strings.EqualFold(tok, "TABLES")
		})
	default:
		return false
	}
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
