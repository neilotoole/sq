package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// errNotUTF8 is the error for a script in another encoding, such as Windows-1252.
var errNotUTF8 = errors.New("input is not UTF-8 SQL text")

// ScriptSupport implements driver.Scripter. A statement of a script is a batch, which
// can have any number of statements. See sqlsplit.SQLServer.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	batch := &batchResult{}
	return driver.ScriptSupport{
		Rules: sqlsplit.SQLServer(),
		Classify: func(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
			if !utf8.ValidString(stmt.Text) {
				// go-mssqldb would send "?" instead of each invalid byte.
				return driver.StmtClass{}, errz.Err(errNotUTF8)
			}
			batch.changesRows = mayChangeRows(stmt)
			return driver.StmtClass{Query: true, ChangesRows: true, QueryArgs: true}, nil
		},
		TxOpen:    txOpen,
		QueryArgs: func(*sql.Conn) ([]any, error) { return []any{batch}, nil },
		Affected: func() int64 {
			if batch.changesRows && !batch.counted {
				// For example, a procedure has "SET NOCOUNT ON", or it's a TRUNCATE.
				return dialect.RowsAffectedUnsupported
			}
			return batch.affected
		},
		ErrLine: scriptErrLine,
	}
}

// mayChangeRows returns true if the first statement of stmt, which is a batch, can change
// rows. The others aren't checked.
func mayChangeRows(stmt sqlsplit.Stmt) bool {
	switch stmt.Verb {
	case "DELETE", "INSERT", "MERGE", "TRUNCATE":
		return true
	case "EXEC", "EXECUTE", "UPDATE":
		// "EXECUTE AS USER = 'a'" and "UPDATE STATISTICS t" can't. After a WITH, the
		// first token isn't the verb.
		toks := batchTokens(stmt.Text)
		return len(toks) < 2 || !strings.EqualFold(toks[0], stmt.Verb) ||
			(!strings.EqualFold(toks[1], "AS") && !strings.EqualFold(toks[1], "STATISTICS"))
	default:
		return false
	}
}

// noExecSettings are the settings with which the server doesn't run a query, but
// parses it, or returns something about it. For each, there's a "SET x OFF" that
// works while any of the others is on, except that PARSEONLY has to be the first.
var noExecSettings = []string{
	"PARSEONLY", "SHOWPLAN_ALL", "SHOWPLAN_TEXT", "SHOWPLAN_XML", "NOEXEC", "FMTONLY",
}

// txOpen implements driver.ScriptSupport.TxOpen.
//
// If the script has left one of noExecSettings on, the server doesn't answer the
// query. There can still be a transaction, whose COMMIT the server didn't run because
// of that setting. So this turns them all off, and asks again.
func txOpen(ctx context.Context, conn *sql.Conn) (open bool, err error) {
	count, ok, err := tranCount(ctx, conn)
	if err != nil {
		return false, err
	}
	if !ok {
		for _, setting := range noExecSettings {
			// It has to be a batch of its own. If one fails, the next query shows whether
			// that matters.
			if _, err = conn.ExecContext(ctx, "SET "+setting+" OFF"); err != nil {
				lg.FromContext(ctx).Debug("Failed to turn off setting", lga.Key, setting, lga.Err, err)
			}
		}
		if count, ok, err = tranCount(ctx, conn); err != nil {
			return false, err
		}
	}
	if !ok {
		return false, errz.New("server didn't return the number of open transactions")
	}
	return count > 0, nil
}

// tranCount returns the number of open transactions. If ok is false, the server
// returned something else. See noExecSettings.
func tranCount(ctx context.Context, conn *sql.Conn) (count int64, ok bool, err error) {
	rows, err := conn.QueryContext(ctx, "SELECT @@TRANCOUNT")
	if err != nil {
		return 0, false, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	cols, err := rows.Columns()
	if err != nil {
		return 0, false, errw(err)
	}
	if rows.Next() && len(cols) == 1 {
		var val any
		if err = rows.Scan(&val); err != nil {
			return 0, false, errw(err)
		}
		count, ok = val.(int64)
	}
	return count, ok, errw(rows.Err())
}

// scriptErrLine implements driver.ScriptSupport.ErrLine. See isLineOfBatch.
func scriptErrLine(stmt sqlsplit.Stmt, err error) int {
	if errors.Is(err, errNotUTF8) {
		valid := stmt.Text
		for i, r := range stmt.Text {
			if _, size := utf8.DecodeRuneInString(stmt.Text[i:]); r == utf8.RuneError && size == 1 {
				valid = stmt.Text[:i]
				break
			}
		}
		return stmt.TextLine + strings.Count(valid, "\n")
	}
	msErr, ok := errors.AsType[mssql.Error](err)
	if !ok || msErr.LineNo < 1 {
		return 0
	}
	line := int(msErr.LineNo)
	if line > strings.Count(stmt.Text, "\n")+1 || !isLineOfBatch(batchTokens(stmt.Text), msErr.ProcName) {
		return 0
	}
	return stmt.TextLine + line - 1
}

// batchTokens returns the tokens of batch, other than comments and any semicolons that
// it starts with.
func batchTokens(batch string) []string {
	toks, _ := tokens(batch) // For a script, an error isn't possible: the splitter has already read it.
	return toks
}

// tokens is like batchTokens, but can return an error, such as for an unterminated quote.
func tokens(batch string) ([]string, error) {
	toks, err := sqlsplit.Tokens(batch, sqlsplit.SQLServer())
	if err != nil {
		return nil, errz.Err(err)
	}
	for len(toks) > 0 && toks[0] == ";" {
		toks = toks[1:]
	}
	return toks, nil
}

// isLineOfBatch returns true if the line number of an error is known to be that of the
// batch whose tokens are toks. Arg proc is the error's mssql.Error.ProcName.
//
// The server numbers the lines from the start of the batch or procedure that the error
// is in. If it's a procedure, proc is its name. But if it's SQL in a string that EXEC
// or a procedure ran, proc is empty, as it is for the batch itself. So if the batch
// can have run any, it's not known. This doesn't find a trigger that does so.
func isLineOfBatch(toks []string, proc string) bool {
	if name, ok := definedModule(toks); ok {
		// The batch is the definition, and hasn't run anything.
		return proc == "" || strings.EqualFold(proc, name)
	}
	return proc == "" && !mayRunString(toks)
}

// definedModule returns the name of the procedure, function, trigger or view that a
// batch creates or alters, without its schema. If the batch does something else, ok is
// false. A batch that has such a statement can't have any others.
func definedModule(toks []string) (name string, ok bool) {
	next := func() string {
		if len(toks) == 0 {
			return ""
		}
		tok := toks[0]
		toks = toks[1:]
		return tok
	}

	switch strings.ToUpper(next()) {
	case "CREATE":
		if len(toks) > 1 && strings.EqualFold(toks[0], "OR") {
			toks = toks[2:] // As in "CREATE OR ALTER".
		}
	case "ALTER":
	default:
		return "", false
	}
	switch strings.ToUpper(next()) {
	case "PROC", "PROCEDURE", "FUNCTION", "TRIGGER", "VIEW":
	default:
		return "", false
	}

	// An unquoted name such as "#p" is several tokens. It ends before the second of two
	// words, as in "p AS".
	var afterWord bool
	for tok := next(); tok != ""; tok = next() {
		switch {
		case tok == ".":
			name, afterWord = "", false // That was the schema.
		case tok == "#":
			name, afterWord = name+tok, false
		case afterWord || strings.ContainsAny(tok[:1], "@(;"):
			return name, true
		default:
			name, afterWord = name+unquoteName(tok), true
		}
	}
	return name, true
}

// unquoteName returns the name in tok, which can be in quotes, as in [my table].
func unquoteName(tok string) string {
	if len(tok) < 2 {
		return tok
	}
	switch tok[0] {
	case '[':
		return strings.ReplaceAll(tok[1:len(tok)-1], "]]", "]")
	case '"':
		return strings.ReplaceAll(tok[1:len(tok)-1], `""`, `"`)
	default:
		return tok
	}
}

// stmtWords are the keywords that a statement can start with, and that can't be a name
// unless it's quoted.
var stmtWords = []string{
	"ADD", "ALTER", "BACKUP", "BEGIN", "BREAK", "BULK", "CHECKPOINT", "CLOSE", "COMMIT", "CONTINUE", "CREATE", "DBCC",
	"DEALLOCATE", "DECLARE", "DELETE", "DENY", "DROP", "EXEC", "EXECUTE", "FETCH", "GOTO", "GRANT", "IF", "INSERT", "KILL",
	"LINENO", "MERGE", "OPEN", "PRINT", "RAISERROR", "READTEXT", "RECONFIGURE", "RESTORE", "RETURN", "REVERT", "REVOKE",
	"ROLLBACK", "SAVE", "SELECT", "SET", "SETUSER", "SHUTDOWN", "TRUNCATE", "UPDATE", "UPDATETEXT", "USE", "WAITFOR",
	"WHILE", "WITH", "WRITETEXT",
}

// otherStmtWords are like stmtWords, but can also be a name.
var otherStmtWords = []string{"DISABLE", "ENABLE", "GET", "MOVE", "RECEIVE", "SEND", "THROW"}

// mayRunString returns true if a batch can run SQL that's in a string, as in
// "EXEC('SELECT 1')". So can any procedure. LINENO has the same effect: it changes
// the line numbers of the errors that follow.
func mayRunString(toks []string) bool {
	if len(toks) == 0 {
		return false
	}
	// The first statement can call a procedure without EXEC, as in "sp_who 'a'".
	first := strings.ToUpper(toks[0])
	if first != "(" && !slices.Contains(stmtWords, first) && !slices.Contains(otherStmtWords, first) {
		return true
	}
	for i, tok := range toks {
		switch strings.ToUpper(tok) {
		case "LINENO":
			return true
		case "EXEC", "EXECUTE":
			if i+1 == len(toks) {
				return true
			}
			switch strings.ToUpper(toks[i+1]) {
			case "AS", "ON", "TO", ",":
				// As in "EXECUTE AS USER = 'a'" and "GRANT EXECUTE ON p TO a".
			default:
				return true
			}
		}
	}
	return false
}

// hasFetch returns true if a batch has a FETCH statement.
func hasFetch(toks []string) bool {
	for i, tok := range toks {
		if !strings.EqualFold(tok, "FETCH") {
			continue
		}
		if i > 0 && (strings.EqualFold(toks[i-1], "ROW") || strings.EqualFold(toks[i-1], "ROWS")) {
			continue // As in "ORDER BY a OFFSET 5 ROWS FETCH NEXT 5 ROWS ONLY".
		}
		return true
	}
	return false
}

// startsWithOutput returns true if the first statement of a batch changes rows and
// returns them, because it has an OUTPUT clause without INTO. The server doesn't allow
// that for a table with a trigger. For any other statement that changes rows, the
// results can only be those of a trigger.
func startsWithOutput(toks []string) bool {
	verbs := []string{"INSERT", "UPDATE", "DELETE", "MERGE"}
	if len(toks) == 0 || !slices.Contains(append(verbs, "WITH"), strings.ToUpper(toks[0])) {
		return false
	}
	var (
		verb, prev string
		depth      int
		hasOutput  bool // An OUTPUT, for which there has been no INTO.
	)
	for _, tok := range toks {
		word := strings.ToUpper(tok)
		switch {
		case word == "(":
			depth++
		case word == ")":
			depth--
		case depth > 0:
		case verb == "":
			// It can come after a WITH clause.
			if word == "SELECT" {
				return false
			}
			if slices.Contains(verbs, word) {
				verb = word
			}
		case word == "OUTPUT" && !slices.Contains(beforeName, prev):
			if hasOutput {
				return true // There can be two, and only the first can have an INTO.
			}
			hasOutput = true
		case word == "INTO":
			hasOutput = false
		case word == ";":
			return hasOutput
		case verb == "MERGE":
			// It has other verbs inside, and always ends with a semicolon.
		case word == "WITH", word == "SET" && verb == "UPDATE":
			// As in "INSERT INTO t WITH (TABLOCK)".
		case word == "VALUES", word == "DEFAULT", word == "WHERE", slices.Contains(stmtWords, word):
			return hasOutput
		}
		prev = word
	}
	return hasOutput
}

// beforeName are the tokens after which OUTPUT, which isn't a reserved word, is a name.
var beforeName = []string{"INSERT", "INTO", "UPDATE", "DELETE", "FROM", "MERGE", "SET", ",", ".", "@", "#", "="}
