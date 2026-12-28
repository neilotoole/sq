package cassandra

import (
	"context"
	"database/sql"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	return driver.ScriptSupport{
		Rules:    sqlsplit.Cassandra(),
		Classify: classifyStmt,
		// A batch is one statement, and Cassandra has no other transactions.
		TxOpen: func(context.Context, *sql.Conn) (bool, error) { return false, nil },
	}
}

// classifyStmt implements driver.ScriptSupport.Classify. It doesn't say which
// statements change rows, because Cassandra doesn't count them.
func classifyStmt(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	mode, err := execModeFor(stmt.Text)
	// The error is for text without a word. The server's error for that is better.
	return driver.StmtClass{Query: err == nil && mode == dialect.ExecModeQuery}, nil
}

// useKeyspace returns the keyspace of a statement such as "USE my_keyspace". If cql
// isn't one, ok is false.
func useKeyspace(cql string) (keyspace string, ok bool) {
	if words := keywords(cql); len(words) == 0 || words[0] != "USE" {
		return "", false // Without splitting a long statement into tokens.
	}
	toks, err := sqlsplit.Tokens(cql, sqlsplit.Cassandra())
	if err != nil {
		return "", false
	}
	for len(toks) > 0 && toks[len(toks)-1] == ";" {
		toks = toks[:len(toks)-1]
	}
	if len(toks) != 2 {
		return "", false
	}
	if name, isQuoted := strings.CutPrefix(toks[1], `"`); isQuoted {
		name = strings.ReplaceAll(strings.TrimSuffix(name, `"`), `""`, `"`)
		return name, name != ""
	}
	return strings.ToLower(toks[1]), keyspaceRx.MatchString(toks[1])
}
