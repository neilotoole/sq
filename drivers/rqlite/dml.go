package rqlite

import (
	"database/sql/driver"
	"iter"
	"strings"
	"unicode"
)

// containsDML reports whether the SQL text contains a top-level DML
// statement: INSERT, UPDATE, DELETE or REPLACE, including one that follows a
// WITH clause.
//
// This exists because rqlite before v10.9.1 reports rows_affected as
// SQLite's changes() value, which INSERT, UPDATE and DELETE set, and other
// statements leave alone (apart from a virtual table's internal writes). For
// SQL text with no DML, the server's count is usually the row count of the
// most recent INSERT, UPDATE or DELETE on the server's connection, which may
// belong to another client (gh1592, gh1661, rqlite/rqlite#3127). For text
// with DML, the server's count belongs to the text's last DML statement,
// which is what SQLite reports.
//
// The text is split into statements on semicolons outside parentheses,
// string literals, quoted identifiers and comments. Like SQLite, the scan
// stops at a NUL byte. A CREATE TRIGGER statement runs to the END of its
// body, so the statements in a trigger body are part of the trigger, and
// don't count as DML. Each statement in a trigger body ends with a
// semicolon, so the END that closes the body is the one right after a
// semicolon; any other END is a CASE expression's, or a column named end.
//
// A statement counts as DML if its first keyword is a DML keyword, or if its
// first keyword is WITH and the statement that follows the WITH clause is
// DML. That statement starts right after the closing parenthesis of the last
// common table expression, so a table expression named replace isn't taken
// for a REPLACE statement. A statement that starts with EXPLAIN [QUERY PLAN]
// doesn't count: it changes no rows. The statement it explains still
// decides where it ends, as for EXPLAIN CREATE TRIGGER.
func containsDML(sql string) bool {
	var (
		first       string // The statement's first keyword.
		last        string // The previous token in the statement.
		words       int    // The number of words so far in the statement.
		depth       int    // The parenthesis depth.
		explain     bool   // The statement starts with EXPLAIN [QUERY PLAN].
		trigger     bool   // The statement is CREATE [TEMP] TRIGGER.
		bodyEnded   bool   // The trigger body has ended.
		withDecided bool   // The statement after a WITH clause has started.
		dml         bool   // The statement is DML.
	)

	for tok := range sqlTokens(sql) {
		prev := last
		last = tok
		switch tok {
		case "(":
			depth++
			continue
		case ")":
			if depth > 0 {
				depth--
			}
			continue
		case ",":
			// A comma is a token so that in WITH a AS (...), replace AS (...),
			// the token before replace is the comma, not ")", and REPLACE
			// isn't taken for the statement after the WITH clause.
			continue
		case ";":
			if depth > 0 || (trigger && !bodyEnded) {
				// A semicolon inside parentheses, such as in a virtual table's
				// arguments, or inside a trigger body.
				continue
			}
			if dml {
				return true
			}
			// The statement wasn't DML, so dml is already false. No check
			// reads prev at a statement's first word, so resetting last is
			// only for tidiness.
			first, last, words = "", "", 0
			explain, trigger, bodyEnded, withDecided = false, false, false, false
			continue
		}

		words++
		switch {
		case words == 1 && tok == "EXPLAIN",
			words == 1 && explain && (tok == "QUERY" || tok == "PLAN"):
			// Count the explained statement's words from its first keyword.
			explain = true
			words = 0
		case words == 1:
			first = tok
			dml = !explain && isDMLKeyword(tok)
		case first == "WITH" && !withDecided && depth == 0 && prev == ")" &&
			(isDMLKeyword(tok) || tok == "SELECT" || tok == "VALUES"):
			// The statement that follows the WITH clause. A later word can't
			// change it: in SELECT replace(...), REPLACE is a function.
			dml = !explain && isDMLKeyword(tok)
			withDecided = true
		case first == "CREATE" && tok == "TRIGGER" &&
			(words == 2 || (words == 3 && (prev == "TEMP" || prev == "TEMPORARY"))):
			trigger = true
		case trigger && prev == ";" && tok == "END":
			bodyEnded = true
		}
	}

	// The last statement needn't end with a semicolon.
	return dml
}

// isDMLKeyword reports whether word, in upper case, is the keyword that
// starts a SQLite DML statement.
func isDMLKeyword(word string) bool {
	switch word {
	case "INSERT", "UPDATE", "DELETE", "REPLACE":
		return true
	default:
		return false
	}
}

// sqlTokens yields the tokens of sql that containsDML and isVacuum need: each
// word in upper case, and each ";", ",", "(" and ")". A word is a run of ASCII
// letters, digits, underscores, dollar signs and non-ASCII characters: a
// keyword or unquoted identifier, or part of a number, so 1.25 yields 1 and
// 25. It skips whitespace, comments, string literals, quoted identifiers,
// bind parameters and other punctuation. Like SQLite, it treats a UTF-8 byte
// order mark at the start of a token as whitespace, and stops at a NUL byte.
// An unterminated comment, string literal or quoted identifier runs to the
// end of the text.
//
// Its tokens start and end where SQLite's do, apart from numbers and blob
// literals, which can't affect the result, and one deliberate difference:
// it splits a run of word characters into words at Unicode whitespace, such
// as a no-break space, which SQLite reads as part of the word. Two things in
// front of SQLite treat it as whitespace. rqlite's SQLite driver
// (go-sqlite3) trims it from the start of each statement after the first,
// after which SQLite skips byte order marks there, so the scan drops them
// from the start of a word after a split too. And when rqlite rewrites SQL
// (as it does for SQL that calls random()), its parser treats it as
// whitespace at the start of a token, and before rqlite v10.6.0 also inside
// a word, so that "INSERT\u00a0INTO" runs as an INSERT. Where SQLite reads
// the run as one word, the split doesn't change the result: a word
// containing Unicode whitespace can't be valid where the scan looks for a
// keyword, so the statement fails.
func sqlTokens(sql string) iter.Seq[string] {
	if i := strings.IndexByte(sql, 0); i >= 0 {
		sql = sql[:i]
	}
	return func(yield func(string) bool) {
		for i := 0; i < len(sql); {
			c := sql[i]
			switch {
			case c == ';' || c == ',' || c == '(' || c == ')':
				if !yield(sql[i : i+1]) {
					return
				}
				i++
			case c == '-' && strings.HasPrefix(sql[i:], "--"):
				i = skipPast(sql, i+2, "\n")
			case c == '/' && strings.HasPrefix(sql[i:], "/*"):
				i = skipPast(sql, i+2, "*/")
			case c == '\'' || c == '"' || c == '`':
				// A doubled quote inside the literal is an escaped quote, which
				// skipPast handles as two literals back to back.
				i = skipPast(sql, i+1, string(c))
			case c == '[':
				i = skipPast(sql, i+1, "]")
			case c == '$' || c == '@' || c == ':' || c == '#':
				i = skipBindParam(sql, i)
			case c == '?':
				// A numbered parameter, ? or ?NNN.
				i++
				for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
					i++
				}
			case strings.HasPrefix(sql[i:], byteOrderMark):
				i += len(byteOrderMark)
			case isWordByte(c):
				// SQLite's token is the whole run of word bytes. The scan
				// splits it into words at Unicode whitespace. A word after a
				// split can start a statement once go-sqlite3 trims the
				// whitespace, and SQLite then skips byte order marks there.
				j := i + 1
				for j < len(sql) && isWordByte(sql[j]) {
					j++
				}
				for _, word := range strings.FieldsFunc(sql[i:j], unicode.IsSpace) {
					if word = strings.TrimLeft(word, byteOrderMark); word == "" {
						continue
					}
					if !yield(strings.ToUpper(word)) {
						return
					}
				}
				i = j
			default:
				i++
			}
		}
	}
}

// byteOrderMark is the UTF-8 encoding of U+FEFF.
const byteOrderMark = "\uFEFF"

// skipPast returns the index just past the first occurrence of end in sql at
// or after i, or len(sql) if there is none.
func skipPast(sql string, i int, end string) int {
	j := strings.Index(sql[i:], end)
	if j < 0 {
		return len(sql)
	}
	return i + j + len(end)
}

// skipBindParam returns the index just past the bind parameter, such as
// :name, @name, #name or $name, that starts at sql[i]. It follows SQLite's
// tokenizer: a name may contain "::", and may end in a Tcl-style suffix
// that runs from "(" to the first ")" or whitespace, so that $p(a;--b) is a
// single parameter.
func skipBindParam(sql string, i int) int {
	j, n := i+1, 0 // n counts the name's word bytes.
	for j < len(sql) {
		c := sql[j]
		switch {
		case isWordByte(c):
			n++
			j++
		case c == '(' && n > 0:
			j++
			for j < len(sql) && !isASCIISpace(sql[j]) && sql[j] != ')' {
				j++
			}
			if j < len(sql) && sql[j] == ')' {
				j++
			}
			return j
		case c == ':' && strings.HasPrefix(sql[j:], "::"):
			j += 2
		default:
			return j
		}
	}
	return j
}

// isASCIISpace reports whether c is an ASCII whitespace byte, as SQLite's
// sqlite3Isspace defines it, which ends a Tcl-style parameter's suffix.
func isASCIISpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

// isWordByte reports whether c can be part of a word: an ASCII letter or
// digit, underscore, dollar sign, or a byte of a multi-byte UTF-8 character,
// which SQLite allows in identifiers.
func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '_' || c == '$' || c >= 0x80
}

// noRowsResult is a driver.Result that reports zero rows affected, and
// otherwise defers to the result the rqlite server returned. sqStmt returns
// it for SQL text that contains no DML; see containsDML.
type noRowsResult struct {
	driver.Result
}

// RowsAffected implements driver.Result. SQL text with no DML has no row
// count of its own. SQLite's changes() value after it is left over from an
// earlier INSERT, UPDATE or DELETE (CREATE TABLE ... AS SELECT fills a table
// without updating it), or comes from a virtual table's internal writes, as
// with CREATE VIRTUAL TABLE ... USING fts5. rqlite before v10.9.1 reports
// that value (gh1592), so it is reported as zero.
func (noRowsResult) RowsAffected() (int64, error) {
	return 0, nil
}
