package duckdb

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/duckdb/duckdb-go/v2/mapping"

	"github.com/neilotoole/sq/libsq/core/errz"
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
//   - RESET access_mode, because ATTACH is then for writing by default. If the
//     database at loc can't be read-only, such as an in-memory one, that's the
//     default anyway.
//
// DuckDB has a setting that prevents this, enable_external_access, but it also
// prevents SQL from reading other files.
//
// DuckDB accepts these statements only on their own, and not in a query,
// PREPARE or EXPLAIN, so it's enough to look at how each statement starts. If in
// doubt about an ATTACH, DetectReadOnlyEscape reports it. It also asks DuckDB
// how many statements there are, in case splitSQL gets that wrong.
func (d *driveri) DetectReadOnlyEscape(loc, stmt string) (escape string, err error) {
	// None of these words can be written in another way, with an escape for
	// example. Most SQL has none, and then there's no need to ask DuckDB.
	lower := strings.ToLower(stmt)
	if !strings.Contains(lower, "attach") && !strings.Contains(lower, "import") &&
		!strings.Contains(lower, accessModeKey) {
		return "", nil
	}

	writable := !d.CanReopenReadOnly(loc)
	stmts := splitSQL(stmt)
	attaches := 0
	for _, toks := range stmts {
		switch first := toks[0]; {
		case first.isWord("ATTACH"):
			attaches++
			if attachesForWriting(toks[1:], writable) {
				return "attaches a database for writing", nil
			}
		case len(toks) == 1:
		case first.isWord("IMPORT") && toks[1].isWord("DATABASE"),
			first.isWord("PRAGMA") && toks[1].isName("import_database"):
			return "imports a database", nil
		case (first.isWord("SET") || first.isWord("RESET")) && !toks[1].isWord("VARIABLE"):
			// The name can follow a word such as GLOBAL.
			if toks[1].isName(accessModeKey) || (len(toks) > 2 && toks[2].isName(accessModeKey)) {
				return "changes " + accessModeKey, nil
			}
		}
	}

	conn, closeConn, err := openParserConn()
	if err != nil {
		return "", err
	}
	defer closeConn()
	count, duckAttaches := conn.countStatements(stmt)
	// If count is 0, the SQL is invalid, and DuckDB returns an error when it runs.
	if count != 0 && (count != len(stmts) || duckAttaches > attaches) {
		return "couldn't be checked for writes", nil
	}
	return "", nil
}

// parserConn is a connection to an empty in-memory database that's used only to
// parse SQL. The database can't access files.
type parserConn struct {
	conn mapping.Connection
}

// openParserConn returns a new parserConn. If err is nil, the caller must call
// closeConn.
func openParserConn() (conn *parserConn, closeConn func(), err error) {
	var config mapping.Config
	if mapping.CreateConfig(&config) == mapping.StateError {
		return nil, nil, errz.New("duckdb: create config of SQL parser")
	}
	defer mapping.DestroyConfig(&config)
	if mapping.SetConfig(config, "enable_external_access", "false") == mapping.StateError {
		return nil, nil, errz.New("duckdb: set config of SQL parser")
	}

	var db mapping.Database
	var errMsg string
	if mapping.OpenExt("", &db, config, &errMsg) == mapping.StateError {
		mapping.Close(&db)
		return nil, nil, errz.Errorf("duckdb: open SQL parser: %s", errMsg)
	}
	conn = &parserConn{}
	if mapping.Connect(db, &conn.conn) == mapping.StateError {
		mapping.Close(&db)
		return nil, nil, errz.New("duckdb: connect to SQL parser")
	}
	return conn, func() {
		mapping.Disconnect(&conn.conn)
		mapping.Close(&db)
	}, nil
}

// countStatements returns the number of statements in sql, and how many of them
// are known to be an ATTACH. It doesn't run them. The count is 0 if sql is
// invalid.
func (c *parserConn) countStatements(sql string) (count, attaches int) {
	var stmts mapping.ExtractedStatements
	n := mapping.ExtractStatements(c.conn, sql, &stmts)
	defer mapping.DestroyExtracted(&stmts)
	for i := range n {
		count++
		// This fails for most statements, because the tables don't exist here. It
		// succeeds for an ATTACH, unless that uses a variable, for example.
		var prepared mapping.PreparedStatement
		if mapping.PrepareExtractedStatement(c.conn, stmts, i, &prepared) != mapping.StateError &&
			mapping.PreparedStatementType(prepared) == mapping.StatementTypeAttach {
			attaches++
		}
		mapping.DestroyPrepare(&prepared)
	}
	return count, attaches
}

// harmlessAttachOptions are the options of ATTACH, apart from those for the
// access mode, that are known not to affect whether it's for writing.
var harmlessAttachOptions = []string{
	"block_size", "compress", "default_table", "encryption_cipher", "encryption_key", "hidden", "recovery_mode",
	"row_group_size", "schema", "secret", "storage_version", "type", "vacuum_rebuild_indexes",
}

// attachesForWriting returns true if an ATTACH statement could attach a database
// for writing. Arg toks is what follows ATTACH. If the statement doesn't say,
// the result is byDefault.
//
// It returns false for a new in-memory database, whose data is lost at the end.
func attachesForWriting(toks []sqlToken, byDefault bool) bool {
	var readOnly, readWrite, unknown, otherType bool
	for _, opt := range attachOptions(toks) {
		name, value := opt[0], opt[1:]
		switch {
		case name.isName("read_only"), name.isName("readonly"):
			if !isBool(value, true) {
				return true
			}
			readOnly = true
		case name.isName("read_write"), name.isName("readwrite"):
			if isBool(value, false) {
				readOnly = true
			} else {
				readWrite = true
			}
		case name.isName("type"):
			otherType = len(value) != 1 || !value[0].isName("duckdb")
		case !slices.ContainsFunc(harmlessAttachOptions, name.isName):
			unknown = true
		}
	}

	if !otherType && attachesInMemory(toks) {
		return false
	}
	return readWrite || (!readOnly && (byDefault || unknown))
}

// attachOptions returns the options of an ATTACH statement. Each one is its name
// and the tokens of its value, if any. Arg toks is what follows ATTACH.
func attachOptions(toks []sqlToken) (opts [][]sqlToken) {
	// The options are in parentheses, at the end. The path can also have
	// parentheses, if it's an expression, but it's followed by something else.
	if len(toks) == 0 || !toks[len(toks)-1].isSymbol(")") {
		return nil
	}
	depth, end := 0, len(toks)-1
	for i := end; i >= 0; i-- {
		switch {
		case toks[i].isSymbol(")"):
			depth++
		case toks[i].isSymbol("("):
			depth--
		}
		if depth == 0 || (depth == 1 && toks[i].isSymbol(",")) {
			// Token i is the "(" or "," before an option.
			if i+1 < end {
				opts = append(opts, toks[i+1:end])
			}
			end = i
		}
		if depth == 0 {
			break
		}
	}
	return opts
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

// isBool returns true if value, the value of an option, is certain to be want. No
// value at all means true.
func isBool(value []sqlToken, want bool) bool {
	if len(value) == 0 {
		return want
	}
	words := []string{"false", "f", "no", "n", "0"}
	if want {
		words = []string{"true", "t", "yes", "y", "1"}
	}
	return len(value) == 1 && slices.ContainsFunc(words, value[0].isName)
}

type sqlTokenKind int

const (
	tokSymbol sqlTokenKind = iota // Any other single character.
	tokWord                       // A keyword, unquoted name or number.
	tokName                       // A quoted name.
	tokString
)

// sqlToken is a token of SQL. For a quoted name or a string, text is what's in
// the quotes. In a string such as E'a\tb', it has the escapes as they are.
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
// 0. DuckDB also treats some Unicode characters as a space, but not the same ones
// as unicode.IsSpace.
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
	switch {
	case r == ' ', r >= '\t' && r <= '\r', r == '\u00a0', r >= '\u2000' && r <= '\u200b', r == '\u202f',
		r == '\u205f', r == '\u2060', r == '\u3000', r == '\ufeff':
		return n
	default:
		return 0
	}
}

// nextSQLToken returns the token that s starts with, and its length. Arg s must
// not be empty, or start with a space or comment.
func nextSQLToken(s string) (tok sqlToken, n int) {
	switch s[0] {
	case '\'':
		return quotedToken(s, tokString, false)
	case '"', '`':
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
			sb.WriteByte(s[i])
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

// sqlWordLen returns the length of the word that s starts with, or 0. In DuckDB, a
// word can have any character that isn't a space or ASCII punctuation, even a
// control character. It can have a dollar sign in it, but can't start with one.
func sqlWordLen(s string) int {
	for i, r := range s {
		switch {
		case r == '$' && i > 0, r == '_', r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= ' ' && r < '\x7f', sqlSpaceLen(s[i:]) > 0:
			return i
		}
	}
	return len(s)
}
