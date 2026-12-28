package bigquery

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter. A script runs in a session.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	s := &script{}
	return driver.ScriptSupport{
		Rules:    sqlsplit.BigQuery(),
		Classify: classifyStmt,
		TxOpen:   s.txOpen,
		Start:    s.start,
		Affected: s.affected,
		ErrLine:  scriptErrLine,
	}
}

// script is what ScriptSupport needs to remember about one script.
type script struct {
	conn *conn
}

// start implements driver.ScriptSupport.Start.
func (s *script) start(sqlConn *sql.Conn) (end func(ctx context.Context), err error) {
	err = sqlConn.Raw(func(driverConn any) error {
		var ok bool
		if s.conn, ok = driverConn.(*conn); !ok {
			return errz.Errorf("bigquery: unexpected connection type %T", driverConn)
		}
		return nil
	})
	if err != nil {
		return nil, errz.Err(err)
	}
	s.conn.startSession()
	return func(ctx context.Context) {
		id := s.conn.session.id
		if err := s.conn.endSession(ctx); err != nil {
			lg.FromContext(ctx).Warn("Failed to end BigQuery session, which can still have a transaction open",
				propSessionID, id, lga.Err, err)
		}
	}, nil
}

// affected implements driver.ScriptSupport.Affected.
func (s *script) affected() int64 {
	if s.conn == nil {
		return dialect.RowsAffectedUnsupported // Without a session, BigQuery's client doesn't say.
	}
	return s.conn.session.affected
}

// txOpen implements driver.ScriptSupport.TxOpen. Any statement that runs while a
// transaction is open says so, including the one that ends it. So if the last one says so,
// another is needed to find out.
func (s *script) txOpen(ctx context.Context, sqlConn *sql.Conn) (bool, error) {
	if !s.conn.session.inTx {
		return false, nil
	}
	if _, err := sqlConn.ExecContext(ctx, "SELECT 1"); err != nil {
		return false, errw(err)
	}
	return s.conn.session.inTx, nil
}

// classifyStmt implements driver.ScriptSupport.Classify.
func classifyStmt(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	verb := stmt.Verb
	if isLabeled(stmt.Text) {
		verb = "" // It's the label.
	}
	switch verb {
	case "INSERT", "UPDATE", "DELETE", "MERGE", "TRUNCATE":
		return driver.StmtClass{ChangesRows: true}, nil
	case "CREATE":
		// A procedure can have a RETURN.
	default:
		returns, err := hasReturn(stmt)
		if err != nil {
			return driver.StmtClass{}, err
		}
		if returns {
			// BigQuery would only end this statement, and not the script. The statements
			// that the RETURN is meant to skip would run.
			return driver.StmtClass{}, errz.New("RETURN outside a procedure is not supported")
		}
	}

	mode, err := execModeFor(stmt.Text)
	if err != nil || mode == dialect.ExecModeQuery {
		// If there's an error, it's not a statement. BigQuery's own error for that is
		// better. Statements in the likes of a block can change rows: see script.affected.
		return driver.StmtClass{Query: true, ChangesRows: true}, nil //nolint:nilerr
	}
	return driver.StmtClass{}, nil
}

// hasReturn returns true if stmt has a RETURN statement, other than in a CREATE PROCEDURE.
func hasReturn(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := scriptTokens(stmt)
	if err != nil {
		return false, err
	}
	for i := 0; i < len(toks); i++ {
		if !startsStmt(toks, i) {
			continue
		}
		switch toks[i] {
		case "RETURN":
			// If nothing ends it here, it's a name, as in "SELECT CASE WHEN a THEN return END;".
			if i+1 == len(toks) || toks[i+1] == ";" {
				return true, nil
			}
		case "CREATE":
			// Skip the statement, which can be a CREATE PROCEDURE in a block.
			block := sqlsplit.BigQuery().NewBlock()
			for ; i < len(toks) && (toks[i] != ";" || !block.Ends()); i++ {
				block.Token(toks[i])
			}
		}
	}
	return false, nil
}

// startsStmt returns true if toks[i], a token of a statement in upper case, can be the first
// one of a statement. After THEN and ELSE, it can also be an expression.
func startsStmt(toks []string, i int) bool {
	return i == 0 ||
		slices.Contains([]string{";", ":", "BEGIN", "THEN", "ELSE", "DO", "LOOP", "REPEAT"}, toks[i-1])
}

// scriptTokens returns the tokens of stmt in upper case.
func scriptTokens(stmt sqlsplit.Stmt) ([]string, error) {
	return sqlsplit.Tokens(strings.ToUpper(stmt.Text), sqlsplit.BigQuery())
}

// errLineRe matches the position in an error of BigQuery, such as "at [3:11]". One in a
// procedure has a name too, as in "at [my-project.my_dataset.my_proc:3:11]".
var errLineRe = regexp.MustCompile(`\bat \[([^\[\]]*:)?(\d+):\d+\]`)

// scriptErrLine implements driver.ScriptSupport.ErrLine.
func scriptErrLine(stmt sqlsplit.Stmt, err error) int {
	// BigQuery adds the position to the end. An earlier one can be part of a message that the
	// script made, as with RAISE.
	all := errLineRe.FindAllStringSubmatch(err.Error(), -1)
	if len(all) == 0 {
		return 0
	}
	m := all[len(all)-1]
	if m[1] != "" || strings.Contains(err.Error(), "failed to parse view") {
		return 0 // It's a position in the procedure, or in the view.
	}
	// The position can be in the string that an EXECUTE IMMEDIATE executes. The error
	// doesn't say.
	toks, tokErr := scriptTokens(stmt)
	if tokErr != nil || slices.Contains(toks, "IMMEDIATE") {
		return 0
	}
	line, err := strconv.Atoi(m[2])
	if err != nil || line < 1 || line > 1+strings.Count(stmt.Text, "\n") {
		return 0 // It's not a position in the statement.
	}
	return stmt.Line + line - 1
}
