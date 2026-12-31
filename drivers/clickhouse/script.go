package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	s := &script{}
	return driver.ScriptSupport{
		Rules:    sqlsplit.ClickHouse(),
		Classify: s.classify,
		TxOpen:   s.txOpen,
	}
}

// script is what ScriptSupport needs to remember about one script.
type script struct {
	// hasBegin is true if the script has a BEGIN statement.
	hasBegin bool
}

// classify implements driver.ScriptSupport.Classify.
func (s *script) classify(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	s.hasBegin = s.hasBegin || stmt.Verb == "BEGIN"

	class := driver.StmtClass{Query: returnsRows(stmt), ChangesRows: stmt.Verb == "INSERT"}
	if !class.Query || class.ChangesRows || stmt.Verb == "EXPLAIN" {
		return class, nil // An EXPLAIN doesn't run the query that it's for.
	}
	// Only ClickHouse's own client writes the file. The server ignores the clause. Without a
	// string after it, it's something else, as in "SELECT into outfile FROM t".
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.ClickHouse())
	if err != nil {
		return class, err
	}
	for i := 2; i < len(toks); i++ {
		if strings.EqualFold(toks[i-2], "INTO") && strings.EqualFold(toks[i-1], "OUTFILE") &&
			isString(toks[i]) {
			return class, sqlsplit.NewClientDataError("INTO OUTFILE is not supported")
		}
	}
	return class, nil
}

// isString returns true if tok, from sqlsplit.Tokens, is a string, and not a quoted name.
// It can be in dollar quotes, but "$" can also be in a name.
func isString(tok string) bool {
	return strings.HasPrefix(tok, "'") || strings.HasPrefix(tok, "‘") ||
		(len(tok) > 1 && strings.HasPrefix(tok, "$") && strings.HasSuffix(tok, "$"))
}

// txOpen implements driver.ScriptSupport.TxOpen. A server has transactions only if
// its experimental support for them is on. Otherwise, BEGIN fails.
func (s *script) txOpen(ctx context.Context, conn *sql.Conn) (open bool, err error) {
	if !s.hasBegin {
		return false, nil
	}
	err = conn.QueryRowContext(ctx, "SELECT transactionID().1 != 0").Scan(&open)
	return open, errw(err)
}

// returnsRows returns true if stmt is a query, or another statement that returns
// rows. If a statement that returns none is run as a query, clickhouse-go returns
// io.EOF. So KILL isn't one of these: before ClickHouse 26, it returns no result if
// there's nothing to kill.
func returnsRows(stmt sqlsplit.Stmt) bool {
	switch stmt.Verb {
	case "INSERT":
		return stmt.Returning
	case "BACKUP", "CHECK", "EXISTS", "RESTORE":
		return true
	case "":
		// It's a query such as "(SELECT 1)", or not a statement.
		return true
	default:
		mode, err := dialect.DefaultExecModeFor(stmt.Verb)
		return err == nil && mode == dialect.ExecModeQuery
	}
}

// execModeFor implements dialect.Dialect.ExecModeFor. It differs from
// dialect.DefaultExecModeFor in the statements for which returnsRows does.
func execModeFor(stmt string) (dialect.ExecMode, error) {
	sp := sqlsplit.New(strings.NewReader(stmt), sqlsplit.ClickHouse())
	first, err := sp.Next()
	if err == nil {
		_, err = sp.Next()
	}
	switch {
	case !errors.Is(err, io.EOF) || first.Text == "":
		// ClickHouse's own error for this is better.
		return dialect.DefaultExecModeFor(stmt)
	case returnsRows(first):
		return dialect.ExecModeQuery, nil
	default:
		return dialect.ExecModeExec, nil
	}
}
