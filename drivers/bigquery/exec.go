package bigquery

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// execModeFor implements dialect.Dialect.ExecModeFor. It returns
// dialect.ExecModeQuery for several statements, since the last one may return
// rows, and an exec would lose them. A block such as BEGIN...END, or a CREATE
// PROCEDURE that has one, counts as several. A single statement is classified
// by its first word.
func execModeFor(sql string) (dialect.ExecMode, error) {
	var (
		stmt  string // The first statement and what follows it.
		verb  string // The first token of stmt.
		ended bool   // True after the end of the first statement.
	)
	for start, end := nextToken(sql, 0); start < len(sql); start, end = nextToken(sql, end) {
		switch tok := sql[start:end]; {
		case tok == ";":
			ended = stmt != ""
		case stmt == "":
			stmt, verb = sql[start:], strings.ToUpper(tok)
		case ended:
			return dialect.ExecModeQuery, nil
		}
	}

	if isLabeled(stmt) {
		return dialect.ExecModeQuery, nil
	}
	switch verb {
	case "(", "EXECUTE", "GRAPH":
		// A query in parentheses, EXECUTE IMMEDIATE, which can run a query, and a
		// graph query. The default doesn't know that these can return rows.
		return dialect.ExecModeQuery, nil
	default:
		return dialect.DefaultExecModeFor(stmt)
	}
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, _ bool) bool { return mayWrite(query) }

// mayWrite returns true if any statement in sql isn't known to only read. That
// includes a block, a CALL, and an EXECUTE IMMEDIATE, whatever they run.
func mayWrite(sql string) bool {
	first := true
	for start, end := nextToken(sql, 0); start < len(sql); start, end = nextToken(sql, end) {
		tok := sql[start:end]
		if tok == ";" {
			first = true
			continue
		}
		if first && !slices.Contains(readVerbs, strings.ToUpper(tok)) {
			return true
		}
		first = false
	}
	return false
}

// readVerbs are the first tokens of the statements that only read, or that only
// change the variables of the script that they're in.
var readVerbs = []string{"SELECT", "WITH", "FROM", "(", "GRAPH", "DECLARE", "SET"}

// isLabeled returns true if sql starts with a label, as in "a: LOOP ... END LOOP a". Only a
// statement such as a block, which can return rows, has one. The label can be any word that
// isn't reserved, such as INSERT.
func isLabeled(sql string) bool {
	_, end := nextToken(sql, 0)
	start, end := nextToken(sql, end)
	return sql[start:end] == ":"
}

// usesParam returns true if sql uses the named query parameter name.
func usesParam(sql, name string) bool {
	for start, end := nextToken(sql, 0); start < len(sql); start, end = nextToken(sql, end) {
		// Parameter names ignore case, and can have backticks.
		tok := sql[start:end]
		if strings.EqualFold(tok, "@"+name) || strings.EqualFold(tok, "@`"+name+"`") {
			return true
		}
	}
	return false
}

// nextToken returns the bounds of the first token of sql at or after pos. If
// there are no more tokens, start is len(sql). It skips comments and
// whitespace, including the likes of U+00A0, which pasted SQL can have.
//
// A token is a string or identifier with its quotes, a word, a parameter or
// system variable with its "@" or "@@", or any other character. The prefix of a
// string, such as the r in r'\d', is a word.
//
// It only knows enough of [BigQuery's lexical structure] to tell what's in
// quotes or a comment. Those that aren't terminated extend to the end of sql.
//
// [BigQuery's lexical structure]: https://cloud.google.com/bigquery/docs/reference/standard-sql/lexical
func nextToken(sql string, pos int) (start, end int) {
	for pos < len(sql) {
		rest := sql[pos:]
		r, size := utf8.DecodeRuneInString(rest)
		switch {
		case unicode.IsSpace(r):
			pos += size
		case rest[0] == '#', strings.HasPrefix(rest, "--"):
			pos += endOf(rest, strings.IndexAny(rest, "\r\n"), 1)
		case strings.HasPrefix(rest, "/*"):
			pos += len("/*") // The "/*" and "*/" can't share a "*".
			pos += endOf(sql[pos:], strings.Index(sql[pos:], "*/"), len("*/"))
		default:
			return pos, pos + tokenLen(rest)
		}
	}
	return len(sql), len(sql)
}

// endOf returns the offset in s just after the delimiter that starts at i and
// has length n, or len(s) if i is negative.
func endOf(s string, i, n int) int {
	if i < 0 {
		return len(s)
	}
	return i + n
}

// tokenLen returns the length of the token at the start of s, which isn't
// empty.
func tokenLen(s string) int {
	switch s[0] {
	case '\'', '"', '`':
		return quotedLen(s)
	}
	word := strings.TrimLeft(s, "@")
	ats := len(s) - len(word)
	if ats > 0 && strings.HasPrefix(word, "`") {
		return ats + quotedLen(word)
	}
	n := strings.IndexFunc(word, func(r rune) bool { return !isWordRune(r) })
	if n < 0 {
		return len(s)
	}
	return max(ats+n, 1)
}

// isWordRune returns true if r can be in a word. That includes every character
// that isn't ASCII, other than whitespace.
func isWordRune(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
		r >= utf8.RuneSelf && !unicode.IsSpace(r)
}

// quotedLen returns the length of the string or identifier at the start of s,
// with its quotes. A backslash keeps a quote from ending it, even in a raw
// string.
func quotedLen(s string) int {
	quote := s[:1]
	if triple := strings.Repeat(quote, 3); quote != "`" && strings.HasPrefix(s, triple) {
		quote = triple
	}
	for i := len(quote); i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case strings.HasPrefix(s[i:], quote):
			return i + len(quote)
		}
	}
	return len(s)
}
