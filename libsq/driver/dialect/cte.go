package dialect

import (
	"slices"
	"strings"
)

// withRowKeywords are the keywords that mean that a statement which starts with
// a WITH clause may return rows: RETURNING, such as in Postgres, and SQL
// Server's OUTPUT.
var withRowKeywords = []string{"OUTPUT", "RETURNING"}

// withStmtIsExec returns true if sql starts with a WITH clause, and every
// statement in it changes data and has no clause that returns rows. An example
// is "WITH v(n) AS (VALUES (1)) INSERT INTO t SELECT n FROM v". If in doubt, it
// returns false.
func withStmtIsExec(sql string) bool {
	return startsWithWord(trimSpace(sql), "WITH") && neverReturnsRows(sql, withRowKeywords)
}

// skipWith returns the part of sql that follows its WITH clause, such as
// "DELETE FROM t" for "WITH v AS (SELECT 1) DELETE FROM t". Arg sql must start
// with the word WITH. It returns false if it can't tell where the clause ends.
func (sc noRowsScanner) skipWith(sql string) (string, bool) {
	// word skips the next word, if it's w.
	word := func(w string) bool {
		s := trimSpace(sql)
		if !startsWithWord(s, w) {
			return false
		}
		sql = s[len(w):]
		return true
	}

	word("WITH")
	word("RECURSIVE")

	// Each CTE is: name [(columns)] AS [[NOT] MATERIALIZED] (query)
	for {
		sql = trimSpace(sql)
		n := sc.nameLen(sql)
		if n == 0 {
			return "", false
		}
		sql = trimSpace(sql[n:])
		sql = sql[sc.groupLen(sql):]

		if !word("AS") {
			return "", false
		}
		word("NOT")
		word("MATERIALIZED")

		sql = trimSpace(sql)
		if n = sc.groupLen(sql); n == 0 {
			return "", false
		}
		sql = trimSpace(sql[n:])

		if !strings.HasPrefix(sql, ",") {
			return sql, true
		}
		sql = sql[1:]
	}
}

// nameLen returns the length of the name that s starts with, or 0. The name can
// be quoted. A bracket always quotes a name here, because an array can't be a
// name.
func (sc noRowsScanner) nameLen(s string) int {
	if s == "" {
		return 0
	}
	switch s[0] {
	case '"', '`', '[':
		return noRowsScanner{backslash: sc.backslash, brackets: true}.quotedLen(s)
	default:
		return wordLen(s)
	}
}

// groupLen returns the length of the parenthesized group that s starts with,
// including any nested groups. It returns 0 if there is none, or if it has no
// end, or has a quote that has no end.
func (sc noRowsScanner) groupLen(s string) int {
	if !strings.HasPrefix(s, "(") {
		return 0
	}

	depth := 0
	for i := 0; i < len(s); {
		if n := max(spaceLen(s[i:]), wordLen(s[i:])); n > 0 {
			i += n
			continue
		}

		n := 1
		switch c := s[i]; c {
		case '(':
			depth++
		case ')':
			depth--
		case '\'', '"', '`', '[', '$':
			n = sc.quotedLen(s[i:])
			if n == 0 {
				if c != '$' && (c != '[' || sc.brackets) {
					return 0
				}
				n = 1 // Such as a $1 placeholder or an array.
			}
		}
		i += n
		if depth == 0 {
			return i
		}
	}
	return 0
}

// trimEmptyStmts returns sql without any empty statements at the start, such as
// the one in ";WITH v AS (SELECT 1) SELECT * FROM v". That's a common way to
// write a WITH clause for SQL Server, which can otherwise read it as part of
// the previous statement.
func trimEmptyStmts(sql string) string {
	for {
		s := trimSpace(sql)
		if !strings.HasPrefix(s, ";") {
			return sql
		}
		sql = s[1:]
	}
}

// trimSpace returns s without any whitespace and comments at the start.
func trimSpace(s string) string {
	for s != "" {
		n := spaceLen(s)
		if n == 0 {
			break
		}
		s = s[n:]
	}
	return s
}

// startsWithWord returns true if the first word of s is one of words, which
// must be upper case. The case of s doesn't matter.
func startsWithWord(s string, words ...string) bool {
	return slices.Contains(words, strings.ToUpper(s[:wordLen(s)]))
}
