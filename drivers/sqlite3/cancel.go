package sqlite3

import (
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.QueryWriteDetector = (*driveri)(nil)

// QueryMayWrite implements driver.QueryWriteDetector. SQLite does all the work of a
// statement such as INSERT ... RETURNING before it returns the first row. If the query is
// canceled before that, SQLite normally undoes it. But SQLite doesn't notice that right
// away, for example while it writes a huge value. It can then save the row all the same,
// which QueryMayWrite doesn't say, because go-sqlite3's error is the same.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	return started && mayWrite(query)
}

// readPragmas are the pragmas that only read, although they can have an argument. Any
// other one can set something then. "PRAGMA a(b)" is the same as "PRAGMA a = b".
var readPragmas = []string{
	"FOREIGN_KEY_CHECK", "FOREIGN_KEY_LIST", "INDEX_INFO", "INDEX_LIST", "INDEX_XINFO", "INTEGRITY_CHECK",
	"QUICK_CHECK", "TABLE_INFO", "TABLE_LIST", "TABLE_XINFO",
}

// writePragmas are the pragmas that can write without an argument.
var writePragmas = []string{"INCREMENTAL_VACUUM", "OPTIMIZE", "WAL_CHECKPOINT"}

// mayWrite returns true if any statement in query isn't known to only read. It doesn't
// know what a function does.
func mayWrite(query string) bool {
	rules := sqlsplit.SQLite()
	// An INSERT can have a lot of data, and sq is about to exit, so don't read it.
	if verb, err := sqlsplit.FirstVerb(query, rules); err == nil && verbMayWrite(verb) {
		return true
	}
	splitter := sqlsplit.New(strings.NewReader(query), rules)
	for {
		stmt, err := splitter.Next()
		if err != nil {
			return !errors.Is(err, io.EOF)
		}
		if verbMayWrite(stmt.Verb) || (stmt.Verb == "PRAGMA" && pragmaMayWrite(stmt)) {
			return true
		}
	}
}

// verbMayWrite returns true if a statement with verb isn't known to only read. That's
// false for a PRAGMA: see pragmaMayWrite. EXPLAIN doesn't run its statement.
func verbMayWrite(verb string) bool {
	return !slices.Contains([]string{"SELECT", "VALUES", "EXPLAIN", "PRAGMA"}, verb)
}

// pragmaMayWrite returns true if stmt, a PRAGMA, may change something. For example,
// "PRAGMA journal_mode = WAL" changes the database file.
func pragmaMayWrite(stmt sqlsplit.Stmt) bool {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.SQLite())
	if err != nil {
		return true
	}
	toks = toks[1:]
	if len(toks) > 2 && toks[1] == "." {
		toks = toks[2:] // It's like "PRAGMA main.journal_mode".
	}
	if len(toks) == 0 {
		return false
	}
	name := strings.ToUpper(strings.Trim(toks[0], "\"'`[]"))
	hasArg := len(toks) > 1 && (toks[1] == "=" || toks[1] == "(")
	if hasArg {
		return !slices.Contains(readPragmas, name)
	}
	return slices.Contains(writePragmas, name)
}
