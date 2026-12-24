package dialect

import (
	"slices"
	"strings"
)

// noRowsVerbs are the first words of the statements that NeverReturnsRows can
// return true for.
var noRowsVerbs = []string{
	"ALTER", "CREATE", "DELETE", "DROP", "GRANT", "INSERT", "MERGE", "REPLACE", "REVOKE", "TRUNCATE", "UPDATE",
}

// defaultRowKeywords is used if Dialect.RowKeywords is empty.
var defaultRowKeywords = []string{"RETURNING"}

// NeverReturnsRows returns true if sql is a single statement that changes data
// or schema and returns no rows, such as "DELETE FROM t". It's for refusing
// such a statement before it runs, where a query is needed.
//
// It scans for keywords, and doesn't parse the SQL. If in doubt, it returns
// false, so false doesn't mean that sql returns rows. In particular, it
// returns false for:
//
//   - Several statements, because a later one can return rows.
//   - A statement with one of Dialect.RowKeywords outside parentheses, such as
//     "DELETE FROM t RETURNING id".
//   - A statement that starts with any other word, such as SET, DECLARE or
//     DuckDB's SUMMARIZE, or with WITH, even if it goes on to change data.
//
// Compare to Dialect.ExecModeFor, which looks only at how sql starts, and
// returns ExecModeExec for some input that returns rows.
func (d Dialect) NeverReturnsRows(sql string) bool {
	if mode, err := d.ExecModeFor(sql); err != nil || mode != ExecModeExec {
		return false
	}

	rowKeywords := d.RowKeywords
	if len(rowKeywords) == 0 {
		rowKeywords = defaultRowKeywords
	}

	var (
		seenVerb bool // The first word has been scanned.
		ended    bool // A semicolon has been scanned.
		depth    int  // Depth of nested parentheses.
	)
	for sql != "" {
		if n := skipLen(sql); n > 0 {
			sql = sql[n:]
			continue
		}
		if ended && sql[0] != ';' {
			return false // Another statement follows.
		}

		n := wordLen(sql)
		if n == 0 {
			switch sql[0] {
			case ';':
				ended = true
			case '(':
				depth++
			case ')':
				depth--
			}
			sql = sql[1:]
			continue
		}

		word := strings.ToUpper(sql[:n])
		sql = sql[n:]
		switch {
		case !seenVerb:
			if !slices.Contains(noRowsVerbs, word) {
				return false
			}
			seenVerb = true
		case depth <= 0 && slices.Contains(rowKeywords, word):
			return false
		}
	}
	return seenVerb
}

// skipLen returns the length of the whitespace, comment, string or quoted name
// that s starts with, or 0. A doubled quote reads as two strings, which makes
// no difference here. If a comment or string has no end, only its first byte
// is skipped, so that what follows is still scanned. That happens if a string
// has a backslash before a quote, which only some databases treat as an escape.
func skipLen(s string) int {
	start := 1
	var end string
	switch {
	case strings.IndexByte(" \t\r\n\f\v", s[0]) >= 0:
		return 1
	case strings.HasPrefix(s, "--"):
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return i
		}
		return len(s)
	case strings.HasPrefix(s, "/*"):
		start, end = 2, "*/"
	case s[0] == '\'', s[0] == '"', s[0] == '`':
		end = s[:1]
	default:
		return 0
	}
	if i := strings.Index(s[start:], end); i >= 0 {
		return start + i + len(end)
	}
	return 1
}

// wordLen returns the length of the word that s starts with, or 0.
func wordLen(s string) int {
	for i := range len(s) {
		c := s[i]
		if c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c < 0x80 {
			return i
		}
	}
	return len(s)
}
