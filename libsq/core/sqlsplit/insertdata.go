package sqlsplit

import (
	"errors"
	"io"
	"strings"
)

// insertScanner finds the data of an INSERT statement, for Rules.InsertData. It's
// given each token of the statement after INSERT.
type insertScanner struct {
	// source is the keyword that says where the rows come from: "VALUES", "FORMAT"
	// or "SELECT". It's empty if that hasn't been found yet.
	source string

	// openWord is the first word in parentheses, if only opening ones came before it:
	// the start of a query, or the name of a column. It's empty otherwise.
	openWord string

	prev string // The previous token.

	// input looks for a call of the function input, before or after INSERT.
	input inputScanner

	depth int // Depth of nested parentheses, brackets and braces.

	// target is how much of the name of the table has been read.
	target insertTarget

	// isFunction is true for "INSERT INTO FUNCTION f(a)".
	isFunction bool

	// atOpen is true if the statement's tokens in parentheses, so far, are only
	// opening ones. So SELECT can come next, as in "INSERT INTO t (SELECT 1)".
	atOpen bool

	// afterFrom is true if FROM, outside parentheses, is the previous token.
	afterFrom bool

	// returning is true if the statement has a RETURNING clause.
	returning bool

	// hasValues is true if anything follows VALUES.
	hasValues bool

	// hasData is true if the data after FORMAT has been read.
	hasData bool
}

// insertTarget is the type of insertScanner.target.
type insertTarget int

const (
	targetInto  insertTarget = iota // INTO is next.
	targetStart                     // Then TABLE or FUNCTION, or the name.
	targetTable                     // Then FUNCTION, or the name.
	targetName                      // Then the name, or a part of it.
	targetParam                     // Then the rest of a parameter, as in "{t:Identifier}".
	targetDot                       // Then a dot and another part, or what follows the name.
	targetEnd                       // The whole name has been read.
)

// token returns true if tok is the name of a format, so that the data comes next.
// The error is for data that isn't in the script. The database would wait for the
// client to send it.
func (i *insertScanner) token(kind tokenKind, tok string) (dataNext bool, err error) {
	prev := i.prev
	i.prev = tok
	if i.readTarget(tok) {
		return false, nil
	}
	afterName := i.target == targetDot
	i.target = targetEnd

	atOpen := i.atOpen
	i.atOpen = false
	switch tok {
	case "(":
		// In "RETURNING (SELECT 1)", or after the name of a function, it's not the source.
		notSource := strings.EqualFold(prev, "RETURNING") || (afterName && i.isFunction)
		i.atOpen = atOpen || (i.depth == 0 && !notSource)
		i.depth++
	case "[", "{":
		i.depth++
	case ")", "]", "}":
		i.depth--
	}

	switch i.source {
	case "VALUES":
		i.hasValues = i.hasValues || tok != ";"
	case "FORMAT":
		if strings.EqualFold(unquoteName(tok), "VALUES") {
			// "FORMAT Values" is the same as "VALUES".
			i.source = "VALUES"
			return false, nil
		}
		return kind == tokWord || unquoteName(tok) != tok, nil
	case "":
		return false, i.findSource(kind, prev, tok, atOpen)
	}
	return false, nil
}

// readTarget returns true if tok is INTO, or is part of the name of the table.
func (i *insertScanner) readTarget(tok string) bool {
	switch i.target {
	case targetInto:
		i.target = targetStart
	case targetStart, targetTable:
		switch {
		case i.target == targetStart && strings.EqualFold(tok, "TABLE"):
			i.target = targetTable
		case strings.EqualFold(tok, "FUNCTION"):
			i.target, i.isFunction = targetName, true
		default:
			i.readName(tok)
		}
	case targetName:
		i.readName(tok)
	case targetParam:
		if tok == "}" {
			i.target = targetDot
		}
	case targetDot:
		if tok != "." {
			return false
		}
		i.target = targetName
	case targetEnd:
		return false
	}
	return true
}

// readName handles the first token of a part of the table's name.
func (i *insertScanner) readName(tok string) {
	i.target = targetDot
	if tok == "{" {
		i.target = targetParam
	}
}

// findSource handles a token that can be the source, or come before it. Arg atOpen
// is that of insertScanner before tok.
func (i *insertScanner) findSource(kind tokenKind, prev, tok string, atOpen bool) error {
	if i.openWord != "" {
		switch {
		case tok == "." && prev == i.openWord:
			return nil // As in "(select.a, b)" or "(SELECT .5)".
		case prev == ".":
			if tok[0] >= '0' && tok[0] <= '9' {
				i.source = "SELECT"
			}
		case tok != "," && tok != ")":
			i.source = "SELECT"
		}
		i.openWord = ""
		return nil
	}
	word := strings.ToUpper(tok)
	if i.afterFrom {
		if word == "INFILE" {
			return NewClientDataError("INSERT ... FROM INFILE is not supported")
		}
		i.source = "SELECT" // As in "INSERT INTO t FROM u SELECT a".
		return nil
	}
	if kind != tokWord {
		return nil
	}

	switch {
	case atOpen && isAnyOf(word, "SELECT", "WITH", "FROM"):
		i.openWord = tok
	case i.depth > 0:
	case prev == "," || strings.EqualFold(prev, "SETTINGS"):
		// It's the name of a setting.
	case word == "FROM":
		i.afterFrom = true
	case isAnyOf(word, "VALUES", "FORMAT"):
		i.source = word
	case isAnyOf(word, "SELECT", "WITH"):
		i.source = "SELECT"
	case word == "RETURNING":
		i.returning = true
	}
	return nil
}

// inputScanner finds a call of the table function input, as in "FROM input('a Int8')",
// which returns the rows that the client sends.
type inputScanner struct {
	// prev has the previous two tokens, with the last one first.
	prev [2]string

	// inWith has a value for each open parenthesis, and one for the statement itself. It's
	// true in the list of a WITH clause, where each query has a name.
	inWith []bool

	// found is true if there's a call.
	found bool
}

// token is given each token of the statement. A call of a user-defined function named
// input counts too, because it isn't always clear which one it is, and ClickHouse waits
// for the data of the other.
func (i *inputScanner) token(tok string) {
	if i.inWith == nil {
		i.inWith = []bool{false}
	}
	last := len(i.inWith) - 1
	if tok == "(" && strings.EqualFold(unquoteName(i.prev[0]), "INPUT") {
		// It's a name in "WITH input (a) AS (SELECT 1)", and in "INSERT INTO input (a)".
		isName := isAnyOf(i.prev[1], "INTO", "TABLE", ".") ||
			(i.inWith[last] && isAnyOf(i.prev[1], "WITH", "RECURSIVE", ","))
		i.found = i.found || !isName
	}
	i.prev = [2]string{tok, i.prev[0]}

	switch {
	case tok == "(":
		i.inWith = append(i.inWith, false)
	case tok == ")" && last > 0:
		i.inWith = i.inWith[:last]
	case isAnyOf(tok, "WITH"):
		i.inWith[last] = true
	case isAnyOf(tok, "SELECT", "FROM", "INSERT"):
		i.inWith[last] = false
	}
}

// unquoteName returns the name that tok has in quotes. If tok isn't a quoted name,
// it returns tok. It doesn't replace escapes.
func unquoteName(tok string) string {
	for _, quotes := range [][2]string{{`"`, `"`}, {"`", "`"}, {"“", "”"}} {
		if name, ok := strings.CutPrefix(tok, quotes[0]); ok {
			return strings.TrimSuffix(name, quotes[1])
		}
	}
	return tok
}

// checkEnd returns an error if the statement ends without the data that it needs.
func (i *insertScanner) checkEnd() error {
	if (i.source == "FORMAT" && !i.hasData) || (i.source == "VALUES" && !i.hasValues) {
		return errInsertNoData()
	}
	return nil
}

// scanInsert gives a token of a statement to scan, and to insert if the statement is
// an INSERT. If the statement's data comes next, it reads that, and sets
// insert.hasData.
func (s *Splitter) scanInsert(scan *verbScanner, insert *insertScanner, kind tokenKind, tok string) error {
	insert.input.token(tok)
	if isVerb := scan.token(kind, tok); isVerb || scan.verb != "INSERT" {
		return nil
	}
	if insert.input.found {
		return NewClientDataError("INSERT with input() is not supported")
	}
	dataNext, err := insert.token(kind, tok)
	if err != nil || !dataNext {
		return err
	}
	insert.hasData = true
	return s.readInsertData()
}

// errInsertNoData returns the error for an INSERT whose data should follow it, but
// doesn't. If it's sent like that, ClickHouse waits for the data.
func errInsertNoData() error { return NewClientDataError("INSERT has no data") }

// readInsertData reads the data that follows a clause such as "FORMAT CSV", and
// appends it to s.buf. It ends before a blank line, or else at the end of the
// script. As in the database's own client, a line that ends with "\r\n" isn't
// blank, and a semicolon is part of the data.
func (s *Splitter) readInsertData() error {
	for s.peek(" ") || s.peek("\t") || s.peek("\f") {
		if err := s.readBytes(1); err != nil {
			return err
		}
	}
	if s.peek(";") {
		return errInsertNoData()
	}
	// The database skips these too, and then waits if there's nothing else.
	for _, c := range []string{"\r", "\n"} {
		if s.peek(c) {
			if err := s.readBytes(1); err != nil {
				return err
			}
		}
	}

	start := len(s.buf)
	for {
		c, err := s.readByte()
		isEOF := errors.Is(err, io.EOF)
		if err != nil && !isEOF {
			return err
		}
		if !isEOF && (c != '\n' || !s.peek("\n")) {
			continue
		}
		if !isEOF {
			s.buf = s.buf[:len(s.buf)-1]
		}
		if len(s.buf) == start {
			return errInsertNoData()
		}
		return nil
	}
}
