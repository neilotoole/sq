package databricks

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strconv"
	"strings"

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
		Rules:    sqlsplit.Databricks(),
		Classify: s.classify,
		Start:    s.start,
		TxOpen:   txOpen,
		ErrLine:  scriptErrLine,
	}
}

// script is what ScriptSupport needs to remember about one script.
type script struct {
	conn *scrubConn
}

// start implements driver.ScriptSupport.Start.
func (s *script) start(sqlConn *sql.Conn) (end func(ctx context.Context), err error) {
	err = sqlConn.Raw(func(driverConn any) error {
		var ok bool
		if s.conn, ok = driverConn.(*scrubConn); !ok {
			return errz.Errorf("databricks: unexpected connection type %T", driverConn)
		}
		return nil
	})
	return func(context.Context) {}, errz.Err(err)
}

// classify implements driver.ScriptSupport.Classify.
func (s *script) classify(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	class, err := classifyStmt(stmt)
	if s.conn != nil {
		s.conn.dropEmptyResult = class.Query && !isQueryVerb(stmt.Verb)
	}
	return class, err
}

// classifyStmt is script.classify, without what the script has to remember.
func classifyStmt(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	switch stmt.Verb {
	case "INSERT", "UPDATE", "DELETE", "MERGE":
		return driver.StmtClass{ChangesRows: true}, nil
	case "GET", "PUT", "REMOVE":
		// These are for files in a volume. The warehouse only returns a URL, and the client
		// then has to upload, download or delete the file. databricks-sql-go does that only
		// if it's told which local files it can access, even for REMOVE, which uses none.
		return driver.StmtClass{}, sqlsplit.NewClientDataError(stmt.Verb + " is not supported")
	case "SET":
		// "SET a = 1" returns the setting, which nobody needs for each one in a script.
		assigns, err := isAssignment(stmt)
		return driver.StmtClass{Query: !assigns, QueryAlone: assigns}, err
	case "EXECUTE":
		// The statement can also be in a variable, or be put together from parts. It's
		// then not known, and could be a query.
		text, ok := immediateLiteral(stmt.Text)
		if !ok {
			return driver.StmtClass{Query: true}, nil
		}
		inner, err := sqlsplit.New(strings.NewReader(text), sqlsplit.Databricks()).Next()
		if err != nil {
			return driver.StmtClass{Query: true}, nil //nolint:nilerr // As below.
		}
		return classifyStmt(inner)
	default:
		mode, err := execModeFor(stmt.Text)
		if err != nil {
			// It's not a statement. The database's own error for that is better.
			return driver.StmtClass{Query: true}, nil //nolint:nilerr
		}
		return driver.StmtClass{Query: mode == dialect.ExecModeQuery}, nil
	}
}

// isQueryVerb returns true if a statement with the given verb always has a result.
// The verb is empty for a query in parentheses.
func isQueryVerb(verb string) bool {
	return slices.Contains([]string{"", "SELECT", "WITH", "VALUES", "FROM", "TABLE"}, verb)
}

// isAssignment returns true if stmt, whose verb is SET, sets something. "SET" and
// "SET a" don't.
func isAssignment(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := scriptTokens(stmt)
	if err != nil {
		return false, err
	}
	return slices.Contains(toks, "=") ||
		(len(toks) > 2 && slices.Contains([]string{"CATALOG", "TIME", "VAR", "VARIABLE"}, toks[1])), nil
}

// scriptTokens returns the tokens of stmt in upper case, without the semicolon that
// ends it.
func scriptTokens(stmt sqlsplit.Stmt) ([]string, error) {
	toks, err := sqlsplit.Tokens(strings.ToUpper(stmt.Text), sqlsplit.Databricks())
	if err != nil {
		return nil, err
	}
	if n := len(toks); n > 0 && toks[n-1] == ";" {
		toks = toks[:n-1]
	}
	return toks, nil
}

// txOpen implements driver.ScriptSupport.TxOpen. Auto-commit can't be turned on while a
// transaction is open, whatever started it: BEGIN TRANSACTION, or any statement after
// "SET AUTOCOMMIT = FALSE", which can also be in a block or a procedure.
func txOpen(ctx context.Context, conn *sql.Conn) (bool, error) {
	_, err := conn.ExecContext(ctx, "SET AUTOCOMMIT = TRUE")
	if err != nil && strings.Contains(err.Error(), "[AUTOCOMMIT_SET_") {
		// AUTOCOMMIT_SET_DURING_ACTIVE_TRANSACTION, or
		// AUTOCOMMIT_SET_TRUE_DURING_AUTOCOMMIT_TRANSACTION.
		return true, nil
	}
	return false, errw(err)
}

// errLineRe matches the position in an error of the warehouse, such as "(line 3, pos
// 11)", "; line 3 pos 9" or "== SQL (line 3, position 1) ==". The first group is for one
// in something else, as in "== SQL of VIEW a.b.c (line 3, position 1) ==".
var errLineRe = regexp.MustCompile(`(== SQL of [^\n]*)?(?:\(|; )line (\d+),? pos(?:ition)? \d+`)

// scriptErrLine implements driver.ScriptSupport.ErrLine.
func scriptErrLine(stmt sqlsplit.Stmt, err error) int {
	// If the statement calls a procedure, or executes a string, the position can be in
	// that. The error doesn't say.
	toks, tokErr := scriptTokens(stmt)
	if tokErr != nil || slices.Contains(toks, "CALL") || slices.Contains(toks, "IMMEDIATE") {
		return 0
	}
	for _, m := range errLineRe.FindAllStringSubmatch(err.Error(), -1) {
		if m[1] != "" {
			continue
		}
		line, err := strconv.Atoi(m[2])
		if err != nil || line < 1 || line > 1+strings.Count(stmt.Text, "\n") {
			return 0 // It's not a position in the statement.
		}
		return stmt.Line + line - 1
	}
	return 0
}
