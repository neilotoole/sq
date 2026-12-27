// Package sqlsplit splits a SQL script into its statements.
//
// It isn't a SQL parser. It knows only what it needs to tell which semicolons
// end a statement: how the dialect writes strings, quoted names and comments,
// and which statements have semicolons in their body. If it can't tell where a
// statement ends, it returns an error, and never part of a statement.
package sqlsplit

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Stmt is one statement of a script.
type Stmt struct {
	// Text is the statement as written, from its first token to its last. The
	// semicolon that ends it is included, if there is one.
	Text string

	// Verb is the upper-case keyword that says what the statement does, such as
	// "SELECT". That's its first word, except that for a statement that starts
	// with a WITH clause, it's the first word after the clause. It's empty if
	// the statement doesn't start with a word.
	Verb string

	// Line is the line that the statement's first token is on, from 1.
	Line int

	// Ordinal is the statement's position in the script, from 1.
	Ordinal int

	// Returning is true if the statement has the word RETURNING outside quotes
	// and parentheses.
	Returning bool
}

// Rules describes how a SQL dialect is split. In every dialect, comments are
// written "-- x" and "/* x */", and ' and " are quotes that are escaped by
// doubling them.
type Rules struct {
	// NewBlock returns a new tracker for one statement. If nil, every
	// semicolon outside quotes and comments ends a statement.
	NewBlock func() BlockTracker

	// BacktickQuotes means that names can be quoted as in `my table`.
	BacktickQuotes bool

	// BracketQuotes means that names can be quoted as in [my table].
	BracketQuotes bool

	// DotCommands means that a statement can't start with a dot, but that the
	// database's own client has commands that do, such as ".mode csv". They're
	// not SQL, and are an error.
	DotCommands bool
}

// BlockTracker finds the end of a statement that has semicolons in its body.
type BlockTracker interface {
	// Token is called with each token of the statement, in order, other than
	// comments. A quoted token includes its quotes.
	Token(tok string)

	// Ends returns true if the statement is complete, so that a semicolon after
	// the tokens so far, or the end of the script, ends it.
	Ends() bool

	// Construct names the kind of statement for which Ends returns false, such
	// as "CREATE TRIGGER". It's for error messages.
	Construct() string
}

const bom = "\uFEFF"

// Splitter reads the statements of a script. It holds only one statement in
// memory at a time.
type Splitter struct {
	r     *bufio.Reader
	rules *Rules

	// err is the error that ended the script, if any.
	err error

	// buf holds the current statement.
	buf []byte

	// line is the current line, from 1.
	line int

	// ordinal is that of the last statement.
	ordinal int
}

// New returns a Splitter that reads from r.
func New(r io.Reader, rules *Rules) *Splitter {
	return &Splitter{r: bufio.NewReader(r), rules: rules, line: 1}
}

// Tokens returns the tokens of stmt, which is a [Stmt.Text], other than comments.
// A quoted token includes its quotes. See [Unquote].
func Tokens(stmt string, rules *Rules) ([]string, error) {
	s := New(strings.NewReader(stmt), rules)
	var toks []string
	for {
		start := len(s.buf)
		kind, err := s.token(len(toks) > 0)
		if errors.Is(err, io.EOF) {
			return toks, nil
		}
		if err != nil {
			return nil, err
		}
		if kind != tokSpace {
			toks = append(toks, string(s.buf[start:]))
		}
	}
}

// Unquote returns the name that tok, a token from [Tokens], stands for. If tok
// isn't quoted, that's tok itself.
func Unquote(tok string) string {
	if len(tok) < 2 {
		return tok
	}
	quote, inner := tok[:1], tok[1:len(tok)-1]
	switch quote {
	case "[":
		return inner
	case "'", `"`, "`":
		return strings.ReplaceAll(inner, quote+quote, quote)
	default:
		return tok
	}
}

// Next returns the next statement, or [io.EOF] if there are no more. On any
// other error, the returned Stmt has only the Ordinal of the statement that
// couldn't be read, and the Line where the problem starts, such as that of the
// opening quote of a string that doesn't end. After an error, Next always
// returns that error.
func (s *Splitter) Next() (Stmt, error) {
	if s.err != nil {
		return Stmt{Line: s.line, Ordinal: s.ordinal}, s.err
	}

	s.buf = s.buf[:0]
	s.ordinal++
	stmt, err := s.next()
	stmt.Ordinal = s.ordinal
	if err != nil {
		s.err, s.line = err, stmt.Line
	}
	return stmt, err
}

func (s *Splitter) next() (Stmt, error) {
	var (
		stmt    Stmt
		scan    verbScanner
		tracker BlockTracker
		end     int // The end of the last token in s.buf.
	)
	if s.rules.NewBlock != nil {
		tracker = s.rules.NewBlock()
	}
	result := func() Stmt {
		stmt.Text, stmt.Verb, stmt.Returning = string(s.buf[:end]), scan.verb, scan.returning
		return stmt
	}

	for {
		started := end > 0
		if !started {
			// Drop what lies between statements.
			s.buf = s.buf[:0]
		}

		line, start := s.line, len(s.buf)
		kind, err := s.token(started)
		if errors.Is(err, io.EOF) {
			switch {
			case !started:
				return stmt, io.EOF
			case tracker != nil && !tracker.Ends():
				return Stmt{Line: stmt.Line}, errz.Errorf("unterminated %s", tracker.Construct())
			default:
				return result(), nil
			}
		}
		if err != nil {
			return Stmt{Line: line}, err
		}

		tok := string(s.buf[start:])
		isEnd := tok == ";" && (tracker == nil || tracker.Ends())
		if kind == tokSpace || (!started && isEnd) {
			continue
		}

		if !started {
			stmt.Line = line
		}
		end = len(s.buf)
		if isEnd {
			return result(), nil
		}
		if tracker != nil {
			tracker.Token(tok)
		}
		scan.token(kind, tok)
	}
}

type tokenKind int

const (
	tokSpace tokenKind = iota // Whitespace, or a comment.
	tokWord
	tokOther // A quoted token, or any other single byte.
)

// token reads one token, and appends it to s.buf. Arg started is false if no
// token of the current statement has been read. The error is io.EOF only if
// there's nothing left to read.
func (s *Splitter) token(started bool) (tokenKind, error) {
	c, err := s.readByte()
	if err != nil {
		return 0, err
	}

	switch {
	case isSpace(c):
		return tokSpace, nil
	case c == '-' && s.peek("-"):
		return tokSpace, s.readLine()
	case c == '/' && s.peek("*"):
		return tokSpace, s.readBlockComment()
	case !started && c == bom[0] && s.peek(bom[1:]):
		_, _ = s.r.Discard(len(bom) - 1)
		return tokSpace, nil
	case !started && c == '.' && s.rules.DotCommands:
		return 0, s.dotCommandErr()
	case c == '\'', c == '"', c == '`' && s.rules.BacktickQuotes:
		return tokOther, s.readQuoted(c, true)
	case c == '[' && s.rules.BracketQuotes:
		return tokOther, s.readQuoted(']', false)
	case !isWordByte(c):
		return tokOther, nil
	}

	for {
		next, err := s.r.Peek(1)
		if err != nil || !isWordByte(next[0]) {
			// The next call to readByte returns err.
			return tokWord, nil //nolint:nilerr
		}
		if _, err = s.readByte(); err != nil {
			return 0, err
		}
	}
}

// readByte reads one byte, and appends it to s.buf.
func (s *Splitter) readByte() (byte, error) {
	c, err := s.r.ReadByte()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return 0, io.EOF
		}
		return 0, errz.Err(err)
	}
	if c == 0 {
		return 0, errz.New("NUL byte: input is not UTF-8 SQL text")
	}
	if c == '\n' {
		s.line++
	}
	s.buf = append(s.buf, c)
	return c, nil
}

// peek returns true if want comes next.
func (s *Splitter) peek(want string) bool {
	got, _ := s.r.Peek(len(want))
	return string(got) == want
}

// readLine reads to the end of the line, or of the script.
func (s *Splitter) readLine() error {
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) || (err == nil && c == '\n') {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// readBlockComment reads the rest of a comment, whose "/" has been read.
func (s *Splitter) readBlockComment() error {
	start := len(s.buf) + 1 // After the "*", so that "/*/" isn't a comment.
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			return errz.New("unterminated comment")
		}
		if err != nil {
			return err
		}
		if c == '/' && bytes.HasSuffix(s.buf[start:], []byte("*/")) {
			return nil
		}
	}
}

// readQuoted reads the rest of a string or quoted name, whose opening quote has
// been read. Arg end is the closing quote. If doubled is true, two of them in a
// row are an escaped quote.
func (s *Splitter) readQuoted(end byte, doubled bool) error {
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			return errz.New("unterminated quote")
		}
		if err != nil {
			return err
		}
		if c != end {
			continue
		}
		if !doubled || !s.peek(string(end)) {
			return nil
		}
		if _, err = s.readByte(); err != nil {
			return err
		}
	}
}

// dotCommandErr returns the error for a client command, whose "." has been
// read.
func (s *Splitter) dotCommandErr() error {
	const maxLen = 20 // Longer than any command's name.
	name := "."
	for len(name) < maxLen {
		c, err := s.r.ReadByte()
		if err != nil || !isWordByte(c) {
			break
		}
		name += string(rune(c))
	}
	return errz.Errorf("client command %q is not supported", name)
}

// isSpace returns true for what databases treat as whitespace. That doesn't
// include a vertical tab.
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// isWordByte returns true if c can be in an unquoted name, a keyword or a
// number. All bytes of a multibyte character can be.
func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 ||
		(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// verbScanner finds Stmt.Verb and Stmt.Returning.
type verbScanner struct {
	verb      string
	prev      string // The previous token.
	depth     int    // Depth of nested parentheses.
	returning bool
}

func (v *verbScanner) token(kind tokenKind, tok string) {
	defer func() { v.prev = tok }()

	switch {
	case tok == "(":
		v.depth++
	case tok == ")":
		v.depth--
	case kind != tokWord || v.depth > 0:
	case v.prev == "":
		v.verb = strings.ToUpper(tok)
	case v.verb == "WITH" && v.prev == ")" && !strings.EqualFold(tok, "AS"):
		// Each query of a WITH clause is in parentheses, and so is the list of
		// its columns, but AS follows that.
		v.verb = strings.ToUpper(tok)
	case strings.EqualFold(tok, "RETURNING"):
		v.returning = true
	}
}
