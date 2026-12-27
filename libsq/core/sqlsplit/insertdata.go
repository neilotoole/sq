package sqlsplit

import (
	"errors"
	"io"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// insertScanner finds the data of an INSERT statement, for Rules.InsertData. It's
// given each token of the statement, from INSERT on.
type insertScanner struct {
	// source is the keyword that says where the rows come from: "VALUES", "FORMAT"
	// or "SELECT". It's empty if that hasn't been found yet.
	source string

	prev  string // The previous token.
	depth int    // Depth of nested parentheses.

	// returning is true if the statement has a RETURNING clause.
	returning bool

	// hasValues is true if anything follows VALUES.
	hasValues bool

	// hasData is true if the data after FORMAT has been read.
	hasData bool
}

// token returns true if tok is the name of a format, so that the data comes next.
// The error is for data that isn't in the script. The database would wait for the
// client to send it.
func (i *insertScanner) token(kind tokenKind, tok string) (dataNext bool, err error) {
	prev := i.prev
	i.prev = tok
	switch tok {
	case "(":
		i.depth++
	case ")":
		i.depth--
	}

	switch i.source {
	case "VALUES":
		i.hasValues = i.hasValues || tok != ";"
	case "FORMAT":
		if strings.EqualFold(tok, "VALUES") {
			// "FORMAT Values" is the same as "VALUES".
			i.source = "VALUES"
			return false, nil
		}
		return kind == tokWord, nil
	case "SELECT":
		if tok == "(" && strings.EqualFold(prev, "INPUT") {
			return false, errz.New("INSERT with input() is not supported")
		}
	default:
		if kind == tokWord {
			return false, i.findSource(prev, tok)
		}
	}
	return false, nil
}

// findSource handles a word that can be the source, or come before it.
func (i *insertScanner) findSource(prev, word string) error {
	word = strings.ToUpper(word)
	switch {
	case prev == "." || isAnyOf(prev, "INSERT", "INTO", "TABLE", "FUNCTION"):
		// It's a name.
	case i.depth == 1 && prev == "(" && !i.returning && (word == "SELECT" || word == "WITH"):
		// As in "INSERT INTO t (SELECT 1)".
		i.source = "SELECT"
	case i.depth > 0:
	case word == "VALUES", word == "FORMAT":
		i.source = word
	case word == "SELECT", word == "WITH":
		i.source = "SELECT"
	case word == "INFILE" && strings.EqualFold(prev, "FROM"):
		return errz.New("INSERT ... FROM INFILE is not supported")
	case word == "RETURNING":
		i.returning = true
	}
	return nil
}

// checkEnd returns an error if the statement ends without the data that it needs.
func (i *insertScanner) checkEnd() error {
	if (i.source == "FORMAT" && !i.hasData) || (i.source == "VALUES" && !i.hasValues) {
		return errNoInsertData()
	}
	return nil
}

// scanInsert gives a token of an INSERT to insert. If the statement's data comes
// next, it reads that, and sets insert.hasData.
func (s *Splitter) scanInsert(insert *insertScanner, kind tokenKind, tok string) error {
	dataNext, err := insert.token(kind, tok)
	if err != nil || !dataNext {
		return err
	}
	insert.hasData = true
	return s.readInsertData()
}

func errNoInsertData() error {
	return errz.New("INSERT has no data")
}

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
		return errNoInsertData()
	}
	if s.peek("\r\n") {
		if err := s.readBytes(1); err != nil {
			return err
		}
	}
	if s.peek("\n") {
		if err := s.readBytes(1); err != nil {
			return err
		}
	}

	start := len(s.buf)
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			if len(s.buf) == start {
				return errNoInsertData()
			}
			return nil
		}
		if err != nil {
			return err
		}
		if c == '\n' && s.peek("\n") {
			s.buf = s.buf[:len(s.buf)-1]
			return nil
		}
	}
}
