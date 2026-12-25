package duckdb

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/driver"
)

// Compile-time check: driveri implements driver.ReadOnlyEscapeDetector.
var _ driver.ReadOnlyEscapeDetector = (*driveri)(nil)

// DetectReadOnlyEscape implements driver.ReadOnlyEscapeDetector. DuckDB's
// read-only mode covers the database that was opened, but these can still write
// (gh2322):
//
//   - ATTACH, if it attaches a database for writing. That can even be the file
//     that's open already, if the SQL detaches it first.
//   - IMPORT DATABASE, and the pragma that does the same, because it runs SQL
//     from files, which can have such an ATTACH.
//
// DuckDB has no setting that prevents this. ATTACH is read-only by default, but
// not if the database at loc can't be read-only, such as an in-memory one.
//
// DuckDB accepts these statements only on their own, and not in a query,
// PREPARE or EXPLAIN, so it's enough to look at how each statement starts. If in
// doubt about an ATTACH, DetectReadOnlyEscape returns true.
func (d *driveri) DetectReadOnlyEscape(loc, sql string) (escape string, ok bool) {
	writable := !d.CanReopenReadOnly(loc)
	for _, stmt := range splitSQL(sql) {
		switch {
		case stmt[0].isWord("ATTACH"):
			if attachesForWriting(stmt[1:], writable) {
				return "attaches a database for writing", true
			}
		case len(stmt) == 1:
		case stmt[0].isWord("IMPORT") && stmt[1].isWord("DATABASE"),
			stmt[0].isWord("PRAGMA") && stmt[1].isName("import_database"):
			return "imports a database", true
		}
	}
	return "", false
}

// attachesForWriting returns true if an ATTACH statement could attach a database
// for writing. Arg toks is what follows ATTACH. If the statement doesn't say,
// the result is byDefault.
//
// It returns false for a new in-memory database, whose data is lost at the end.
func attachesForWriting(toks []sqlToken, byDefault bool) bool {
	var readOnly, readWrite, hasType bool
	for i := 1; i < len(toks); i++ {
		if !toks[i-1].isSymbol("(") && !toks[i-1].isSymbol(",") {
			continue
		}

		// This is the name of an option, or else part of an expression, in
		// which case it doesn't matter what's returned.
		var value []sqlToken
		for _, tok := range toks[i+1:] {
			if tok.isSymbol(",") || tok.isSymbol(")") {
				break
			}
			value = append(value, tok)
		}
		switch {
		case toks[i].isName("read_only"):
			if !isBool(value, "true", "1") {
				return true
			}
			readOnly = true
		case toks[i].isName("read_write"):
			if len(value) == 0 || !isBool(value, "false", "0") {
				readWrite = true
			}
		case toks[i].isName("type"):
			hasType = true
		}
	}

	if !hasType && attachesInMemory(toks) {
		return false
	}
	return readWrite || (byDefault && !readOnly)
}

// attachesInMemory returns true if toks, which is what follows ATTACH, starts
// with the path ":memory:".
func attachesInMemory(toks []sqlToken) bool {
	for i, tok := range toks {
		switch {
		case tok.isWord("OR"), tok.isWord("REPLACE"), tok.isWord("IF"), tok.isWord("NOT"),
			tok.isWord("EXISTS"), tok.isWord("DATABASE"):
			continue
		case tok.kind != tokString || tok.text != ":memory:":
			return false
		default:
			// The path can be an expression, such as ':memory:' || 'x'.
			return i == len(toks)-1 || toks[i+1].isWord("AS") || toks[i+1].isSymbol("(")
		}
	}
	return false
}

// isBool returns true if value, the value of an option, is one of want. No value
// at all means true.
func isBool(value []sqlToken, want ...string) bool {
	switch len(value) {
	case 0:
		return want[0] == "true"
	case 1:
		for _, w := range want {
			if strings.EqualFold(value[0].text, w) {
				return true
			}
		}
	}
	return false
}

type sqlTokenKind int

const (
	tokSymbol sqlTokenKind = iota // Any other single character.
	tokWord                       // A keyword, unquoted name or number.
	tokName                       // A quoted name.
	tokString
)

// sqlToken is a token of SQL. For a quoted name or a string, text is what's in
// the quotes.
type sqlToken struct {
	text string
	kind sqlTokenKind
}

func (t sqlToken) isWord(word string) bool {
	return t.kind == tokWord && strings.EqualFold(t.text, word)
}

// isName returns true if t is name, quoted or not.
func (t sqlToken) isName(name string) bool {
	return t.kind != tokSymbol && strings.EqualFold(t.text, name)
}

func (t sqlToken) isSymbol(symbol string) bool {
	return t.kind == tokSymbol && t.text == symbol
}

// splitSQL returns the tokens of each statement in sql, without comments, empty
// statements and semicolons. It reads sql as DuckDB does.
func splitSQL(sql string) (stmts [][]sqlToken) {
	var stmt []sqlToken
	end := func() {
		if len(stmt) != 0 {
			stmts = append(stmts, stmt)
			stmt = nil
		}
	}
	for len(sql) != 0 {
		if n := sqlSpaceLen(sql); n > 0 {
			sql = sql[n:]
			continue
		}
		if sql[0] == ';' {
			end()
			sql = sql[1:]
			continue
		}
		tok, n := nextSQLToken(sql)
		stmt = append(stmt, tok)
		sql = sql[n:]
	}
	end()
	return stmts
}

// sqlSpaceLen returns the length of the space or comment that s starts with, or
// 0. DuckDB also treats some Unicode characters as a space.
func sqlSpaceLen(s string) int {
	switch {
	case strings.HasPrefix(s, "--"):
		if i := strings.IndexAny(s, "\r\n"); i >= 0 {
			return i
		}
		return len(s)
	case strings.HasPrefix(s, "/*"):
		// Comments can be nested.
		depth := 1
		for i := 2; i < len(s); i++ {
			switch {
			case strings.HasPrefix(s[i:], "/*"):
				depth++
				i++
			case strings.HasPrefix(s[i:], "*/"):
				depth--
				i++
				if depth == 0 {
					return i + 1
				}
			}
		}
		return len(s) // DuckDB returns an error.
	}

	r, n := utf8.DecodeRuneInString(s)
	if unicode.IsSpace(r) || (r >= '\u200b' && r <= '\u200d') || r == '\u2060' || r == '\ufeff' {
		return n
	}
	return 0
}

// nextSQLToken returns the token that s starts with, and its length. Arg s must
// not be empty, or start with a space or comment.
func nextSQLToken(s string) (tok sqlToken, n int) {
	switch s[0] {
	case '\'':
		return quotedToken(s, tokString, false)
	case '"':
		return quotedToken(s, tokName, false)
	case '$':
		// A string such as $$it's$$ or $x$it's$x$.
		if tag, rest, ok := strings.Cut(s[1:], "$"); ok && isDollarTag(tag) {
			delim := s[:len(tag)+2]
			if text, _, ok := strings.Cut(rest, delim); ok {
				return sqlToken{kind: tokString, text: text}, len(text) + 2*len(delim)
			}
		}
	case 'e', 'E':
		// In a string such as E'it\'s', a backslash escapes a quote.
		if strings.HasPrefix(s[1:], "'") {
			tok, n = quotedToken(s[1:], tokString, true)
			return tok, n + 1
		}
	}

	if n = sqlWordLen(s); n > 0 {
		return sqlToken{kind: tokWord, text: s[:n]}, n
	}
	_, n = utf8.DecodeRuneInString(s)
	return sqlToken{text: s[:n]}, n
}

// isDollarTag returns true if tag can be between the dollar signs that start a
// string. It can't start with a digit, because $1 is a query param.
func isDollarTag(tag string) bool {
	return sqlWordLen(tag) == len(tag) && !strings.Contains(tag, "$") &&
		(tag == "" || tag[0] < '0' || tag[0] > '9')
}

// quotedToken returns the token in quotes that s starts with, and its length. If
// backslash is true, a backslash escapes the next character.
func quotedToken(s string, kind sqlTokenKind, backslash bool) (tok sqlToken, n int) {
	var sb strings.Builder
	for i := 1; i < len(s); i++ {
		switch {
		case backslash && s[i] == '\\' && i+1 < len(s):
			i++
		case s[i] != s[0]:
		case i+1 < len(s) && s[i+1] == s[0]:
			i++ // A doubled quote is an escaped one.
		default:
			return sqlToken{kind: kind, text: sb.String()}, i + 1
		}
		sb.WriteByte(s[i])
	}
	return sqlToken{kind: kind, text: sb.String()}, len(s) // DuckDB returns an error.
}

// sqlWordLen returns the length of the word that s starts with, or 0. A word can
// have a dollar sign in it, but can't start with one.
func sqlWordLen(s string) int {
	for i, r := range s {
		switch {
		case r == '_', unicode.IsLetter(r), unicode.IsDigit(r):
		case r == '$' && i > 0:
		case r >= utf8.RuneSelf && sqlSpaceLen(s[i:]) == 0:
		default:
			return i
		}
	}
	return len(s)
}
