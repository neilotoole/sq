package sl3shared

import (
	"strings"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
)

// moduleColumns returns the column names that a CREATE VIRTUAL TABLE
// statement declares in its module arguments, for a stand-in of a virtual
// table whose module isn't available. It's a best effort: SQLite passes the
// arguments to the module as text, and only the module knows what they
// mean. moduleColumns treats each argument that starts with a name and has
// no "=" as a column, which is how FTS3, FTS4, FTS5 and R*Tree declare
// columns (R*Tree marks an auxiliary column with a leading "+"), and skips
// options such as tokenize=porter. For FTS3, FTS4 and FTS5 it adds the
// hidden columns that queries use: one named like the table, plus docid for
// FTS3 and FTS4, or rank for FTS5. It returns nil if ddl has no arguments,
// or if it can't read ddl.
func moduleColumns(tblName, ddl string) []string {
	toks := sqlTokens(ddl)
	// CREATE VIRTUAL TABLE [IF NOT EXISTS] [schema .] name USING module (
	i := 3
	if i < len(toks) && toks[i].isWord("IF") {
		i += 3
	}
	i++ // The table name.
	if i < len(toks) && toks[i].isPunct(".") {
		i += 2
	}
	if i+2 >= len(toks) || !toks[i].isWord("USING") || !toks[i+1].isName() || !toks[i+2].isPunct("(") {
		return nil
	}
	module := foldIdent(toks[i+1].name())

	var cols []string
	seen := map[string]bool{}
	add := func(name string) {
		if key := foldIdent(name); name != "" && !seen[key] {
			seen[key] = true
			cols = append(cols, name)
		}
	}

	var arg []sqlToken
	depth := 0
	for _, tok := range toks[i+3:] {
		switch {
		case tok.isPunct("("):
			depth++
		case tok.isPunct(")") && depth > 0:
			depth--
		case (tok.isPunct(",") || tok.isPunct(")")) && depth == 0:
			add(argColumn(arg))
			arg = arg[:0]
			if tok.isPunct(")") {
				switch module {
				case "fts3", "fts4":
					add(tblName)
					add("docid")
				case "fts5":
					add(tblName)
					add("rank")
				}
				return cols
			}
			continue
		}
		arg = append(arg, tok)
	}
	// No closing parenthesis.
	return nil
}

// argColumn returns the column a module argument declares, or "" if it
// doesn't declare one.
func argColumn(arg []sqlToken) string {
	if len(arg) > 0 && arg[0].isPunct("+") {
		arg = arg[1:]
	}
	if len(arg) == 0 || !arg[0].isName() {
		return ""
	}
	for _, tok := range arg {
		if tok.isPunct("=") {
			return ""
		}
	}
	return arg[0].name()
}

// sqlToken is a token of SQL text, as sqlTokens splits it.
type sqlToken struct {
	text string
	// quote is the opening quote character of a quoted token, or 0.
	quote byte
	punct bool
}

// isWord reports whether t is the unquoted word w, compared as SQLite
// compares identifiers.
func (t sqlToken) isWord(w string) bool {
	return t.quote == 0 && !t.punct && sqlparser.EqualIdent(t.text, w)
}

// isPunct reports whether t is the punctuation p.
func (t sqlToken) isPunct(p string) bool {
	return t.punct && t.text == p
}

// isName reports whether t can be a name: a word, or a quoted token.
func (t sqlToken) isName() bool {
	return !t.punct
}

// name returns t as a name, without its quotes.
func (t sqlToken) name() string {
	switch t.quote {
	case 0:
		return t.text
	case '[':
		return t.text[1 : len(t.text)-1]
	default:
		q := string(t.quote)
		return strings.ReplaceAll(t.text[1:len(t.text)-1], q+q, q)
	}
}

// sqlTokens splits SQL text into words, quoted tokens and single-character
// punctuation, skipping whitespace and comments. An unterminated quote or
// comment runs to the end of s.
func sqlTokens(s string) []sqlToken {
	var toks []sqlToken
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		case strings.HasPrefix(s[i:], "--"):
			end := strings.IndexByte(s[i:], '\n')
			if end < 0 {
				return toks
			}
			i += end + 1
		case strings.HasPrefix(s[i:], "/*"):
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return toks
			}
			i += end + 4
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for j < len(s) {
				if s[j] == c {
					if j+1 < len(s) && s[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			if j >= len(s) {
				return toks
			}
			toks = append(toks, sqlToken{text: s[i : j+1], quote: c})
			i = j + 1
		case c == '[':
			end := strings.IndexByte(s[i:], ']')
			if end < 0 {
				return toks
			}
			toks = append(toks, sqlToken{text: s[i : i+end+1], quote: c})
			i += end + 1
		case isWordByte(c):
			j := i + 1
			for j < len(s) && isWordByte(s[j]) {
				j++
			}
			toks = append(toks, sqlToken{text: s[i:j]})
			i = j
		default:
			toks = append(toks, sqlToken{text: s[i : i+1], punct: true})
			i++
		}
	}
	return toks
}

// isWordByte reports whether c can be part of an unquoted word. Bytes of
// non-ASCII characters can, as in SQLite.
func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 ||
		('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9')
}
