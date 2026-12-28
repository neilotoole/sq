package databricks

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// queryVerbs are the statement verbs for which Databricks returns rows, in
// addition to those that dialect.DefaultExecModeFor already classifies as
// queries. Each verb is upper case.
var queryVerbs = map[string]bool{
	"SET":      true,
	"SHOW":     true,
	"DESCRIBE": true,
	"DESC":     true,
	"EXPLAIN":  true,
	"OPTIMIZE": true,
	"VACUUM":   true,
	"RESTORE":  true,
	"VALUES":   true,
	"FROM":     true,
	"TABLE":    true,
	"CALL":     true,
}

// execModeFor implements dialect.Dialect.ExecModeFor for Databricks. It
// classifies by the statement's first keyword, ignoring case, leading
// whitespace and comments, and otherwise defers to
// dialect.DefaultExecModeFor.
//
// After a WITH clause, the outer verb decides. EXECUTE IMMEDIATE is
// classified by its statement when that is a string literal, and is a query
// otherwise. A BEGIN ... END block returns the rows of its last query, so it's
// a query if it has one. This is a keyword scan, not a SQL parser.
func execModeFor(sql string) (dialect.ExecMode, error) {
	return classify(sql, 0)
}

// maxExecDepth limits nested EXECUTE IMMEDIATE literals.
const maxExecDepth = 8

func classify(sql string, depth int) (dialect.ExecMode, error) {
	sc := &scanner{s: sql}
	sc.skip()
	// The statement without its leading comments, which go to
	// dialect.DefaultExecModeFor, whose comment handling doesn't nest.
	stmt := sc.rest()
	tok := sc.next()
	if tok.kind == tokOpen {
		// A parenthesized query, such as (SELECT 1) UNION (SELECT 2).
		return dialect.ExecModeQuery, nil
	}
	if tok.kind != tokWord {
		return dialect.DefaultExecModeFor(stmt)
	}

	verb := strings.ToUpper(tok.text)
	if verb == "WITH" {
		rest, ok := sc.skipCTEs()
		if !ok {
			// Malformed or unrecognized: the default for WITH is a query.
			return dialect.ExecModeQuery, nil
		}
		return classify(rest, depth)
	}

	switch verb {
	case "BEGIN":
		if sc.blockHasQuery() {
			return dialect.ExecModeQuery, nil
		}
		return dialect.ExecModeExec, nil
	case "EXECUTE":
		if next := sc.next(); next.kind == tokWord && strings.EqualFold(next.text, "IMMEDIATE") {
			return classifyImmediate(sc, depth)
		}
		return dialect.DefaultExecModeFor(stmt)
	case "COPY":
		if next := sc.next(); next.kind == tokWord && strings.EqualFold(next.text, "INTO") {
			return dialect.ExecModeQuery, nil
		}
		return dialect.DefaultExecModeFor(stmt)
	case "FSCK":
		// FSCK REPAIR TABLE t DRY RUN returns the files that would be removed.
		var words []string
		for t := sc.next(); t.kind != tokEOF; t = sc.next() {
			if t.kind == tokWord {
				words = append(words, strings.ToUpper(t.text))
			}
		}
		n := len(words)
		if n >= 2 && words[n-2] == "DRY" && words[n-1] == "RUN" {
			return dialect.ExecModeQuery, nil
		}
		return dialect.ExecModeExec, nil
	}

	if queryVerbs[verb] {
		return dialect.ExecModeQuery, nil
	}
	return dialect.DefaultExecModeFor(stmt)
}

// classifyImmediate classifies the operand of EXECUTE IMMEDIATE, with sc
// positioned just after IMMEDIATE.
func classifyImmediate(sc *scanner, depth int) (dialect.ExecMode, error) {
	text, ok := sc.literal()
	if !ok || depth >= maxExecDepth {
		return dialect.ExecModeQuery, nil
	}
	mode, err := classify(text, depth+1)
	if err != nil {
		// An empty or unparseable literal is left to the server to reject.
		return dialect.ExecModeQuery, nil //nolint:nilerr
	}
	return mode, nil
}

// immediateLiteral returns the statement in stmt, if that's an EXECUTE IMMEDIATE of
// a string literal.
func immediateLiteral(stmt string) (text string, ok bool) {
	sc := &scanner{s: stmt}
	if !strings.EqualFold(sc.next().text, "EXECUTE") || !strings.EqualFold(sc.next().text, "IMMEDIATE") {
		return "", false
	}
	return sc.literal()
}

// blockHasQuery returns true if the BEGIN ... END block, whose BEGIN has been scanned, has
// a statement that can return rows. That's also the case if it's not certain. It returns
// false for BEGIN TRANSACTION.
func (sc *scanner) blockHasQuery() bool {
	atStart := true // A statement can start with the next token.
	for {
		start := sc.pos
		tok := sc.next()
		switch tok.kind { //nolint:exhaustive // The others can't start a statement.
		case tokEOF:
			return false
		case tokOpen:
			if atStart {
				return true
			}
		case tokWord:
			verb := strings.ToUpper(tok.text)
			switch verb {
			case "HANDLER":
				return true // Its action follows its conditions.
			case "BEGIN", "ATOMIC", "THEN", "ELSE", "DO", "LOOP", "REPEAT":
				atStart = true
				continue
			case "SET":
			case "WITH", "EXECUTE", "COPY", "FSCK":
				if atStart {
					if mode, err := classify(sc.s[start:], 0); err != nil || mode == dialect.ExecModeQuery {
						return true
					}
				}
			default:
				if !atStart {
					break
				}
				mode, err := dialect.DefaultExecModeFor(verb)
				if queryVerbs[verb] || (err == nil && mode == dialect.ExecModeQuery) {
					return true
				}
			}
		}
		atStart = tok.kind == tokOther && (tok.text == ";" || tok.text == ":")
	}
}

type tokKind int

const (
	tokEOF tokKind = iota
	tokWord
	tokString
	tokOpen
	tokClose
	tokComma
	tokOther
)

type token struct {
	text string
	kind tokKind
}

// scanner tokenizes just enough SQL to find statement keywords. It skips
// whitespace, "--" comments and nested "/* */" comments.
type scanner struct {
	s   string
	pos int
}

// rest returns the unscanned remainder of the input.
func (sc *scanner) rest() string { return sc.s[sc.pos:] }

// next skips whitespace and comments, and scans the token that follows.
func (sc *scanner) next() token {
	sc.skip()
	if sc.pos >= len(sc.s) {
		return token{kind: tokEOF}
	}
	return sc.token()
}

// literal scans the string literal that comes next. Several in a row are one. It returns
// false if what comes next isn't a literal, or is only a part of an expression.
func (sc *scanner) literal() (text string, ok bool) {
	tok := sc.next()
	for ; tok.kind == tokString; tok = sc.next() {
		text, ok = text+tok.text, true
	}
	// A literal followed by || is a concatenation.
	return text, ok && (tok.kind != tokOther || tok.text != "|")
}

// skip advances past whitespace and comments.
func (sc *scanner) skip() {
	s := sc.s
	for sc.pos < len(s) {
		c := s[sc.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			sc.pos++
		case sc.unicodeSpace() > 0:
			sc.pos += sc.unicodeSpace()
		case c == '-' && strings.HasPrefix(s[sc.pos:], "--"):
			sc.skipLineComment()
		case c == '/' && strings.HasPrefix(s[sc.pos:], "/*"):
			sc.skipBlockComment()
		default:
			return
		}
	}
}

// isUnicodeSpace returns true if r isn't ASCII, but is whitespace to Databricks.
var isUnicodeSpace = sqlsplit.Databricks().ExtraSpace

// unicodeSpace returns the length of the character at sc.pos if isUnicodeSpace, or else
// zero.
func (sc *scanner) unicodeSpace() int {
	if sc.s[sc.pos] < utf8.RuneSelf {
		return 0
	}
	r, n := utf8.DecodeRuneInString(sc.s[sc.pos:])
	if !isUnicodeSpace(r) {
		return 0
	}
	return n
}

// skipLineComment advances past the "--" comment that starts at sc.pos. It ends at a
// carriage return or a newline, but not at a newline right after a backslash.
func (sc *scanner) skipLineComment() {
	s := sc.s
	for ; sc.pos < len(s); sc.pos++ {
		if s[sc.pos] == '\r' || (s[sc.pos] == '\n' && s[sc.pos-1] != '\\') {
			sc.pos++
			return
		}
	}
}

// skipBlockComment advances past the block comment that starts at sc.pos.
// Databricks block comments nest, so each "/*" inside the comment needs its
// own "*/". An unterminated comment runs to the end of the input.
func (sc *scanner) skipBlockComment() {
	s := sc.s
	depth := 0
	for sc.pos < len(s) {
		switch {
		case strings.HasPrefix(s[sc.pos:], "/*"):
			depth++
			sc.pos += 2
		case strings.HasPrefix(s[sc.pos:], "*/"):
			depth--
			sc.pos += 2
			if depth == 0 {
				return
			}
		default:
			sc.pos++
		}
	}
}

// token scans the token at sc.pos, which is not whitespace or a comment.
func (sc *scanner) token() token {
	s := sc.s
	c := s[sc.pos]
	switch {
	case c == '(':
		sc.pos++
		return token{text: "(", kind: tokOpen}
	case c == ')':
		sc.pos++
		return token{text: ")", kind: tokClose}
	case c == ',':
		sc.pos++
		return token{text: ",", kind: tokComma}
	case c == '\'' || c == '"' || c == '`':
		return sc.quoted(c)
	case (c == 'r' || c == 'R') && sc.pos+1 < len(s) && (s[sc.pos+1] == '\'' || s[sc.pos+1] == '"'):
		return sc.rawString()
	case isWordByte(c):
		start := sc.pos
		for sc.pos < len(s) && isWordByte(s[sc.pos]) && sc.unicodeSpace() == 0 {
			sc.pos++
		}
		return token{text: s[start:sc.pos], kind: tokWord}
	default:
		sc.pos++
		return token{text: string(c), kind: tokOther}
	}
}

func isWordByte(c byte) bool {
	return c == '_' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') || c >= 0x80
}

// quoted scans a string or quoted identifier delimited by q. A doubled q
// escapes the delimiter, and in a string a backslash escape is decoded as
// Databricks decodes it (see unescape). The token text is the unescaped
// content, and an identifier (backtick) is a word.
func (sc *scanner) quoted(q byte) token {
	s := sc.s
	sc.pos++
	var b strings.Builder
	for sc.pos < len(s) {
		c := s[sc.pos]
		switch {
		case c == '\\' && q != '`' && sc.pos+1 < len(s):
			sc.pos += unescape(&b, s[sc.pos:])
		case c == q && sc.pos+1 < len(s) && s[sc.pos+1] == q:
			b.WriteByte(q)
			sc.pos += 2
		case c == q:
			sc.pos++
			kind := tokString
			if q == '`' {
				kind = tokWord
			}
			return token{text: b.String(), kind: kind}
		default:
			b.WriteByte(c)
			sc.pos++
		}
	}
	return token{text: b.String(), kind: tokString}
}

// rawString scans a string such as r'a\b', in which nothing is an escape.
func (sc *scanner) rawString() token {
	text, _, _ := strings.Cut(sc.s[sc.pos+2:], sc.s[sc.pos+1:sc.pos+2])
	sc.pos = min(sc.pos+len(text)+len("r''"), len(sc.s))
	return token{text: text, kind: tokString}
}

// skipCTEs advances past the CTE definitions of a WITH clause, which the
// scanner has already consumed the WITH keyword of, and returns the
// statement text that follows them. It returns false if the clause is
// malformed.
func (sc *scanner) skipCTEs() (rest string, ok bool) {
	for {
		// Scan to the opening paren of the CTE body (past the name, an
		// optional column list, AS, and an optional [NOT] MATERIALIZED).
		sawAS := false
		for {
			t := sc.next()
			switch {
			case t.kind == tokEOF:
				return "", false
			case t.kind == tokWord && strings.EqualFold(t.text, "AS"):
				sawAS = true
			case t.kind == tokOpen && sawAS:
				if !sc.skipParens() {
					return "", false
				}
				goto afterBody
			case t.kind == tokOpen:
				// A column list: name (a, b) AS (...).
				if !sc.skipParens() {
					return "", false
				}
			}
		}
	afterBody:
		save := sc.pos
		t := sc.next()
		switch t.kind { //nolint:exhaustive // Any other token starts the outer statement.
		case tokComma:
			continue
		case tokEOF:
			return "", false
		default:
			sc.pos = save
			return sc.rest(), true
		}
	}
}

// skipParens advances past the matching close paren, the open paren having
// been consumed. It returns false if there is none.
func (sc *scanner) skipParens() bool {
	depth := 1
	for depth > 0 {
		switch t := sc.next(); t.kind { //nolint:exhaustive // Only parens and EOF matter.
		case tokEOF:
			return false
		case tokOpen:
			depth++
		case tokClose:
			depth--
		}
	}
	return true
}

// unescape decodes the backslash escape at the start of s, which has at
// least two bytes, into b, and returns the number of bytes of s it used. It
// follows the Databricks rules for string literals: \uXXXX and \UXXXXXXXX
// are Unicode code points, \ooo (the first digit 0 or 1) is an octal byte,
// \0, \b, \n, \r, \t and \Z are control characters, \% and \_ keep
// their backslash, and any other escaped character stands for itself.
func unescape(b *strings.Builder, s string) int {
	c := s[1]
	if n := map[byte]int{'u': 4, 'U': 8}[c]; n > 0 && len(s) >= 2+n {
		if v, err := strconv.ParseUint(s[2:2+n], 16, 32); err == nil && v <= unicode.MaxRune {
			b.WriteRune(rune(v))
			return 2 + n
		}
	}
	if isOctalEscape(s) {
		v, _ := strconv.ParseUint(s[1:4], 8, 8)
		b.WriteByte(byte(v))
		return 4
	}
	switch c {
	case '0':
		b.WriteByte(0)
	case 'b':
		b.WriteByte('\b')
	case 'n':
		b.WriteByte('\n')
	case 'r':
		b.WriteByte('\r')
	case 't':
		b.WriteByte('\t')
	case 'Z':
		b.WriteByte(0x1A)
	case '%', '_':
		b.WriteByte('\\')
		b.WriteByte(c)
	default:
		b.WriteByte(c)
	}
	return 2
}

// isOctalEscape reports whether s, which starts with a backslash, continues
// with an octal escape: a 0 or 1, then two digits from 0 to 7.
func isOctalEscape(s string) bool {
	return len(s) >= 4 && (s[1] == '0' || s[1] == '1') &&
		s[2] >= '0' && s[2] <= '7' && s[3] >= '0' && s[3] <= '7'
}
