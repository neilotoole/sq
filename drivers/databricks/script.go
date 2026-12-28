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
		TxOpen:   func(context.Context, *sql.Conn) (bool, error) { return s.tx.open, nil },
		ErrLine:  scriptErrLine,
	}
}

// script is what ScriptSupport needs to remember about one script.
type script struct {
	conn *scrubConn
	tx   scriptTx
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
	if err := s.tx.track(stmt); err != nil {
		return driver.StmtClass{}, err
	}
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
		// These are for files in a volume. The warehouse only returns a URL for the
		// client to use, and databricks-sql-go needs to be told which local files it can
		// access.
		return driver.StmtClass{}, errz.Errorf("%s is not supported", stmt.Verb)
	case "SET":
		// "SET a = 1" returns the setting, which nobody needs for each of them.
		assigns, err := isAssignment(stmt)
		return driver.StmtClass{Query: !assigns}, err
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
	if n := len(toks); toks[n-1] == ";" {
		toks = toks[:n-1]
	}
	return toks, nil
}

// scriptTx knows whether a script has a transaction open. There's no statement that
// returns that, and one that would fail in a transaction can also start one. All
// statements but the last have completed, so it's enough to look at those.
type scriptTx struct {
	open bool

	// manual is true after "SET AUTOCOMMIT = FALSE". Any statement then starts a
	// transaction, if none is open.
	manual bool
}

// track is called with each statement of the script, in order.
func (tx *scriptTx) track(stmt sqlsplit.Stmt) error {
	switch stmt.Verb {
	case "COMMIT", "ROLLBACK":
		tx.open = false
		return nil
	case "BEGIN":
		toks, err := scriptTokens(stmt)
		if err != nil {
			return err
		}
		if len(toks) > 1 && (toks[1] == "TRANSACTION" || toks[1] == "WORK") {
			tx.open = true
			return nil
		}
	case "SET":
		toks, err := scriptTokens(stmt)
		if err != nil {
			return err
		}
		if len(toks) > 1 && toks[1] == "AUTOCOMMIT" {
			if len(toks) > 2 {
				tx.manual = toks[len(toks)-1] == "FALSE"
			}
			return nil
		}
	case "EXECUTE":
		// The statement can also be in a variable, or be put together from parts. It's
		// then not known.
		if text, ok := immediateLiteral(stmt.Text); ok {
			inner, err := sqlsplit.New(strings.NewReader(text), sqlsplit.Databricks()).Next()
			if err == nil {
				return tx.track(inner)
			}
		}
	}
	tx.open = tx.open || tx.manual
	return nil
}

// errLineRe matches the position in an error of the warehouse, such as "(line 3, pos
// 11)", "; line 3 pos 9" or "(line 3, position 1)".
var errLineRe = regexp.MustCompile(`(?:\(|; )line (\d+),? pos(?:ition)? \d+`)

// scriptErrLine implements driver.ScriptSupport.ErrLine.
func scriptErrLine(stmt sqlsplit.Stmt, err error) int {
	m := errLineRe.FindStringSubmatch(err.Error())
	if m == nil {
		return 0
	}
	line, err := strconv.Atoi(m[1])
	if err != nil || line < 1 || line > 1+strings.Count(stmt.Text, "\n") {
		return 0 // It's not a position in the statement.
	}
	return stmt.Line + line - 1
}
