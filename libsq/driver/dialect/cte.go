package dialect

import (
	"slices"
	"strings"
)

// cteExecVerbs are the statements that can follow a WITH clause and that
// withStmtIsExec can return true for.
var cteExecVerbs = []string{"DELETE", "INSERT", "MERGE", "UPDATE"}

// cteRowKeywords are the keywords that mean a statement after a WITH clause
// may return rows, such as Postgres's RETURNING and SQL Server's OUTPUT.
var cteRowKeywords = []string{"OUTPUT", "RETURNING"}

// withStmtIsExec returns true if sql is a single statement that starts with a
// WITH clause, whose main statement is INSERT, UPDATE, DELETE or MERGE, and
// that has no clause outside parentheses that returns rows. An example is
// "WITH v(n) AS (VALUES (1)) INSERT INTO t SELECT n FROM v".
//
// It scans for keywords, and doesn't parse the SQL. If in doubt, it returns
// false. Like Dialect.NeverReturnsRows, sql must pass each of the main ways
// that databases read quotes.
func withStmtIsExec(sql string) bool {
	for _, sc := range []noRowsScanner{
		{},                // Such as Postgres and DuckDB.
		{backslash: true}, // Such as MySQL.
		{brackets: true},  // SQL Server and SQLite.
	} {
		if !sc.withStmtIsExec(sql) {
			return false
		}
	}
	return true
}

// cteToken is a token returned by noRowsScanner.cteTokens. A parenthesized
// group, including any nested groups, is a single token.
type cteToken struct {
	// word is the upper-cased word, or empty if the token isn't a word.
	word string

	// char is the first character of a token that isn't a word: '(' for a
	// group, ',' or ';', or the opening quote of a string or quoted name.
	char byte
}

// cteTokens splits sql into tokens, skipping whitespace and comments. It
// returns false if sql has an unbalanced parenthesis or an unterminated quote.
func (sc noRowsScanner) cteTokens(sql string) ([]cteToken, bool) {
	var toks []cteToken
	depth := 0
	for len(sql) != 0 {
		if n := spaceLen(sql); n > 0 {
			sql = sql[n:]
			continue
		}

		if n := wordLen(sql); n > 0 {
			if depth == 0 {
				toks = append(toks, cteToken{word: strings.ToUpper(sql[:n])})
			}
			sql = sql[n:]
			continue
		}

		c := sql[0]
		n := 1
		switch c {
		case '(':
			if depth == 0 {
				toks = append(toks, cteToken{char: c})
			}
			depth++
		case ')':
			depth--
			if depth < 0 {
				return nil, false
			}
		case '\'', '"', '`', '[', '$':
			if n = sc.quotedLen(sql); n == 0 {
				if c != '$' && (c != '[' || sc.brackets) {
					return nil, false // An unterminated quote.
				}
				n = 1
			}
			if depth == 0 {
				toks = append(toks, cteToken{char: c})
			}
		default:
			if depth == 0 {
				toks = append(toks, cteToken{char: c})
			}
		}
		sql = sql[n:]
	}
	return toks, depth == 0
}

func (sc noRowsScanner) withStmtIsExec(sql string) bool {
	toks, ok := sc.cteTokens(sql)
	if !ok {
		return false
	}

	i := 0
	next := func() cteToken {
		if i >= len(toks) {
			return cteToken{}
		}
		i++
		return toks[i-1]
	}
	peekWord := func(words ...string) bool {
		if i < len(toks) && slices.Contains(words, toks[i].word) {
			i++
			return true
		}
		return false
	}

	if !peekWord("WITH") {
		return false
	}
	peekWord("RECURSIVE")

	// Each CTE is: name [(columns)] AS [NOT] [MATERIALIZED] (query)
	for {
		if name := next(); name.word == "" && !strings.ContainsRune("\"`[", rune(name.char)) {
			return false
		}
		if i < len(toks) && toks[i].char == '(' {
			i++ // Column list.
		}
		if !peekWord("AS") {
			return false
		}
		peekWord("NOT")
		peekWord("MATERIALIZED")
		if next().char != '(' {
			return false
		}
		if i < len(toks) && toks[i].char == ',' {
			i++
			continue
		}
		break
	}

	if !peekWord(cteExecVerbs...) {
		return false
	}

	for ; i < len(toks); i++ {
		switch {
		case slices.Contains(cteRowKeywords, toks[i].word):
			return false
		case toks[i].char == ';':
			// Only a trailing semicolon is allowed.
			return i == len(toks)-1
		}
	}
	return true
}
