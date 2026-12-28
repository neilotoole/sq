package dialect

import (
	"slices"
	"strings"
)

// noRowsVerbs are the first words of the statements that NeverReturnsRows can
// return true for.
var noRowsVerbs = []string{
	"ALTER", "COMMENT", "CREATE", "DELETE", "DROP", "GRANT", "INSERT", "MERGE",
	"RENAME", "REPLACE", "REVOKE", "TRUNCATE", "UPDATE",
}

// defaultRowKeywords is used if Dialect.RowKeywords is empty.
var defaultRowKeywords = []string{"RETURNING"}

// NeverReturnsRows returns true if every statement in sql changes data or
// schema and has no clause that returns rows, such as "DELETE FROM t". It's
// for refusing such input before it runs, where a query is needed.
//
// It scans for keywords, and doesn't parse the SQL. If in doubt, it returns
// false, so false doesn't mean that sql returns rows. In particular, it
// returns false if a statement:
//
//   - Has one of Dialect.RowKeywords outside parentheses, such as
//     "DELETE FROM t RETURNING id".
//   - Starts with any other word, such as SET, DECLARE or DuckDB's SUMMARIZE.
//     For a statement that starts with a WITH clause, that means the first word
//     after the clause.
//   - Has a semicolon in its body, as CREATE TRIGGER can.
//
// Some databases, such as DuckDB and Databricks, return the number of affected
// rows as a row. NeverReturnsRows doesn't count that.
//
// Compare to Dialect.ExecModeFor, which usually looks only at how sql starts,
// and returns ExecModeExec for some input that returns rows.
func (d Dialect) NeverReturnsRows(sql string) bool {
	if mode, err := d.ExecModeFor(sql); err != nil || mode != ExecModeExec {
		return false
	}

	rowKeywords := d.RowKeywords
	if len(rowKeywords) == 0 {
		rowKeywords = defaultRowKeywords
	}
	return neverReturnsRows(sql, rowKeywords)
}

// neverReturnsRows implements Dialect.NeverReturnsRows, without its check of
// Dialect.ExecModeFor.
func neverReturnsRows(sql string, rowKeywords []string) bool {
	// Databases disagree on whether a backslash escapes a quote, and on
	// whether brackets quote a name or make an array. A wrong guess could hide
	// a later query, so sql must pass each of the main ways that databases read
	// it. This doesn't cover every difference, such as MySQL's "#" comments.
	for _, sc := range []noRowsScanner{
		{},                // Such as Postgres and DuckDB.
		{backslash: true}, // Such as MySQL.
		{brackets: true},  // SQL Server and SQLite.
	} {
		if !sc.scan(sql, rowKeywords) {
			return false
		}
	}
	return true
}

// noRowsScanner implements neverReturnsRows for one way to read SQL.
type noRowsScanner struct {
	// backslash means that a backslash in a quoted string or name escapes the
	// next character.
	backslash bool

	// brackets means that brackets quote a name, as in [my table].
	brackets bool
}

func (sc noRowsScanner) scan(sql string, rowKeywords []string) bool {
	depth := 0       // Depth of nested parentheses.
	atStart := true  // At the start of a statement.
	hasStmt := false // A statement has been scanned.
	for len(sql) != 0 {
		if n := spaceLen(sql); n > 0 {
			sql = sql[n:]
			continue
		}

		if sql[0] == ';' {
			depth, atStart = 0, true
			sql = sql[1:]
			continue
		}

		n := wordLen(sql)
		if atStart {
			if startsWithWord(sql, "WITH") {
				// The statement after the WITH clause decides.
				var ok bool
				if sql, ok = sc.skipWith(sql); !ok {
					return false
				}
				n = wordLen(sql)
			}
			if !startsWithWord(sql, noRowsVerbs...) {
				return false
			}
			atStart, hasStmt = false, true
			sql = sql[n:]
			continue
		}

		if n > 0 {
			if depth <= 0 && slices.Contains(rowKeywords, strings.ToUpper(sql[:n])) {
				return false
			}
			sql = sql[n:]
			continue
		}

		switch sql[0] {
		case '(':
			depth++
		case ')':
			depth--
		}
		sql = sql[max(1, sc.quotedLen(sql)):]
	}
	return hasStmt
}

// quotedLen returns the length of the string or quoted name that s starts
// with. It returns 0 if there is none, or if it has no end.
func (sc noRowsScanner) quotedLen(s string) int {
	end := s[0]
	switch end {
	case '\'', '"', '`':
	case '[':
		if !sc.brackets {
			return 0
		}
		end = ']'
	case '$':
		// A Postgres or DuckDB string, such as $$it's$$ or $x$it's$x$.
		tag, rest, ok := strings.Cut(s[1:], "$")
		if !ok || wordLen(tag) != len(tag) {
			return 0
		}
		n := len(tag) + 2
		if i := strings.Index(rest, s[:n]); i >= 0 {
			return n + i + n
		}
		return 0
	default:
		return 0
	}

	for i := 1; i < len(s); i++ {
		switch {
		case sc.backslash && s[i] == '\\':
			i++
		case s[i] != end:
		case i+1 < len(s) && s[i+1] == end:
			i++ // A doubled quote is an escaped one.
		default:
			return i + 1
		}
	}
	return 0
}

// spaceLen returns the length of the whitespace or comment that s starts with,
// or 0. A block comment that has no end isn't counted as one.
func spaceLen(s string) int {
	switch {
	case strings.IndexByte(" \t\r\n\f\v", s[0]) >= 0:
		return 1
	case strings.HasPrefix(s, "--"):
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return i
		}
		return len(s)
	case strings.HasPrefix(s, "/*"):
		if i := strings.Index(s[2:], "*/"); i >= 0 {
			return i + 4
		}
	}
	return 0
}

// wordLen returns the length of the word that s starts with, or 0. A word can
// have a dollar sign in it, but can't start with one.
func wordLen(s string) int {
	for i := range len(s) {
		switch c := s[i]; {
		case c == '_', c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= 0x80:
		case c == '$' && i > 0:
		default:
			return i
		}
	}
	return len(s)
}
