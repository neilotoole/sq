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
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Stmt is one statement of a script.
type Stmt struct {
	// CopyData is the data that follows the statement in the script, if it's one
	// such as "COPY t FROM STDIN", or else nil. See Rules.CopyData. It must be
	// read before the next call to Next, which skips what's left of it.
	CopyData *CopyData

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

	// ExtraSpace returns true if r is whitespace, for a character other than a
	// space, tab, newline, carriage return or form feed, which always are. It
	// can be nil. It matters for a character that would otherwise be part of a
	// word, such as a no-break space.
	ExtraSpace func(r rune) bool

	// BacktickQuotes means that names can be quoted as in `my table`.
	BacktickQuotes bool

	// BracketQuotes means that names can be quoted as in [my table].
	BracketQuotes bool

	// DollarQuotes means that strings can be quoted as in $$it's$$ or
	// $x$it's$x$. Nothing in them is an escape.
	DollarQuotes bool

	// EscapeStrings means that in a string such as E'it\'s', a backslash escapes
	// the next character.
	EscapeStrings bool

	// ContinuedStrings means that if two strings have only whitespace and "--"
	// comments between them, with at least one newline, they're one string. A
	// backslash is then an escape in the second if it is in the first. See
	// EscapeStrings.
	ContinuedStrings bool

	// NestedComments means that a comment such as "/* a /* b */ c */" is one
	// comment.
	NestedComments bool

	// CREndsComment means that a carriage return ends a "--" comment, as a
	// newline does.
	CREndsComment bool

	// DotCommands means that a statement can't start with a dot, but that the
	// database's own client has commands that do, such as ".mode csv". They're
	// not SQL, and are an error.
	DotCommands bool

	// BackslashCommands means that a statement can't start with a backslash, but
	// that the database's own client has commands that do, such as "\connect".
	// They're an error, other than "\restrict" and "\unrestrict". Postgres's
	// pg_dump writes those to limit which other commands the client accepts, so
	// they're skipped.
	BackslashCommands bool

	// CopyData means that a statement such as "COPY t FROM STDIN" is followed by
	// its data. The data starts on the next line, and ends before a line that's
	// only "\.".
	CopyData bool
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

const (
	bom     = "\uFEFF"
	bufSize = 64 * 1024
)

// Splitter reads the statements of a script. It holds only one statement in
// memory at a time.
type Splitter struct {
	r     *bufio.Reader
	src   *countReader // What r reads from.
	rules *Rules

	// copyData is that of the last statement, if any.
	copyData *CopyData

	// err is the error that ended the script, if any.
	err error

	// buf holds the current statement.
	buf []byte

	// str is what the next token has to do with an E'' string before it. See
	// Rules.ContinuedStrings.
	str stringState

	// line is the current line, from 1.
	line int

	// ordinal is that of the last statement.
	ordinal int
}

// New returns a Splitter that reads from r.
func New(r io.Reader, rules *Rules) *Splitter {
	src := &countReader{r: r}
	return &Splitter{r: bufio.NewReaderSize(src, bufSize), src: src, rules: rules, line: 1}
}

// Offset returns the number of bytes of the script up to the end of what Next
// last returned, or up to the end of its CopyData once that has been read. It
// doesn't include what the Splitter has only buffered.
func (s *Splitter) Offset() int64 {
	return s.src.n - int64(s.r.Buffered())
}

// countReader counts the bytes read from r.
type countReader struct {
	r io.Reader
	n int64
}

// Read implements io.Reader.
func (c *countReader) Read(p []byte) (n int, err error) {
	n, err = c.r.Read(p)
	c.n += int64(n)
	return n, err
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

	if s.copyData != nil {
		_, err := io.Copy(io.Discard, s.copyData)
		if err != nil {
			s.err, s.line = err, s.copyData.line
			return Stmt{Line: s.line, Ordinal: s.ordinal}, err
		}
		s.copyData = nil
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
	result := func() (Stmt, error) {
		stmt.Text, stmt.Verb, stmt.Returning = string(s.buf[:end]), scan.verb, scan.returning
		if s.rules.CopyData && scan.copiesStdin {
			if err := s.startCopyData(stmt.Line); err != nil {
				return Stmt{Line: stmt.Line}, err
			}
			stmt.CopyData = s.copyData
		}
		return stmt, nil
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
				return result()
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
			return result()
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

// stringState is the type of Splitter.str.
type stringState int

const (
	strNone      stringState = iota // No E'' string ended just before.
	strEnded                        // One did, on the same line.
	strContinues                    // One did, on an earlier line, so a string is part of it.
)

// token reads one token, and appends it to s.buf. Arg started is false if no
// token of the current statement has been read. The error is io.EOF only if
// there's nothing left to read.
func (s *Splitter) token(started bool) (tokenKind, error) {
	str := s.str
	s.str = strNone
	if n := s.extraSpaceLen(); n > 0 {
		s.str = str
		return tokSpace, s.readBytes(n)
	}
	c, err := s.readByte()
	if err != nil {
		return 0, err
	}

	switch {
	case isSpace(c):
		if str == strEnded && (c == '\n' || c == '\r') {
			str = strContinues
		}
		s.str = str
		return tokSpace, nil
	case c == '-' && s.peek("-"):
		if str == strEnded {
			str = strContinues // The comment ends with a newline.
		}
		s.str = str
		return tokSpace, s.readLine()
	case c == '/' && s.peek("*"):
		return tokSpace, s.readBlockComment()
	case !started && c == bom[0] && s.peek(bom[1:]):
		_, _ = s.r.Discard(len(bom) - 1)
		return tokSpace, nil
	case !started && c == '.' && s.rules.DotCommands:
		return 0, s.dotCommandErr()
	case !started && c == '\\' && s.rules.BackslashCommands:
		return tokSpace, s.readBackslashCommand()
	case c == '\'' && str == strContinues:
		s.str = strEnded
		return tokOther, s.readQuoted(c, true, true)
	case c == '\'', c == '"', c == '`' && s.rules.BacktickQuotes:
		return tokOther, s.readQuoted(c, true, false)
	case c == '[' && s.rules.BracketQuotes:
		return tokOther, s.readQuoted(']', false, false)
	case (c == 'e' || c == 'E') && s.rules.EscapeStrings && s.peek("'"):
		if _, err = s.readByte(); err != nil {
			return 0, err
		}
		if s.rules.ContinuedStrings {
			s.str = strEnded
		}
		return tokOther, s.readQuoted('\'', true, true)
	case c == '$' && s.rules.DollarQuotes:
		if tag, ok := s.peekDollarTag(); ok {
			return tokOther, s.readDollarQuoted(tag)
		}
		return tokOther, nil // A parameter, such as $1.
	case !isWordByte(c):
		return tokOther, nil
	}

	for {
		next, err := s.r.Peek(1)
		if err != nil || !isWordByte(next[0]) || s.extraSpaceLen() > 0 {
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

// readBytes reads n bytes, and appends them to s.buf.
func (s *Splitter) readBytes(n int) error {
	for range n {
		if _, err := s.readByte(); err != nil {
			return err
		}
	}
	return nil
}

// extraSpaceLen returns the length of the character that comes next, if it's in
// Rules.ExtraSpace, or else 0.
func (s *Splitter) extraSpaceLen() int {
	if s.rules.ExtraSpace == nil {
		return 0
	}
	if next, err := s.r.Peek(1); err != nil || (next[0] >= ' ' && next[0] < utf8.RuneSelf) {
		return 0
	}
	next, _ := s.r.Peek(utf8.UTFMax) // It can be shorter, at the end of the script.
	if r, n := utf8.DecodeRune(next); s.rules.ExtraSpace(r) {
		return n
	}
	return 0
}

// peek returns true if want comes next.
func (s *Splitter) peek(want string) bool {
	got, _ := s.r.Peek(len(want))
	return string(got) == want
}

// readLine reads the rest of a "--" comment.
func (s *Splitter) readLine() error {
	return s.readTo(func(c byte) bool { return c == '\n' || (c == '\r' && s.rules.CREndsComment) })
}

// readRestOfLine reads up to the next newline, and appends what it reads to
// s.buf.
func (s *Splitter) readRestOfLine() error {
	return s.readTo(func(c byte) bool { return c == '\n' })
}

// readTo reads up to the first byte for which isEnd returns true, or else to the
// end of the script.
func (s *Splitter) readTo(isEnd func(c byte) bool) error {
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) || (err == nil && isEnd(c)) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// readBlockComment reads the rest of a comment, whose "/" has been read.
func (s *Splitter) readBlockComment() error {
	if _, err := s.readByte(); err != nil { // The "*".
		return err
	}
	depth := 1
	var prev byte // The previous byte, unless it was part of a "/*" or "*/".
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			return errz.New("unterminated comment")
		}
		if err != nil {
			return err
		}
		switch {
		case prev == '*' && c == '/':
			if depth--; depth == 0 {
				return nil
			}
			c = 0
		case prev == '/' && c == '*' && s.rules.NestedComments:
			depth++
			c = 0
		}
		prev = c
	}
}

// readQuoted reads the rest of a string or quoted name, whose opening quote has
// been read. Arg end is the closing quote. If doubled is true, two of them in a
// row are an escaped quote. If backslash is true, a backslash escapes any
// character.
func (s *Splitter) readQuoted(end byte, doubled, backslash bool) error {
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			return errz.New("unterminated quote")
		}
		if err != nil {
			return err
		}
		if c == '\\' && backslash {
			// At the end of the script, the next read returns io.EOF too.
			if _, err = s.readByte(); err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			continue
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

// peekDollarTag returns the tag of a dollar-quoted string, whose first "$" has
// been read. The tag of $$a$$ is empty, and that of $x$a$x$ is "x". If what comes
// next isn't a tag and a "$", ok is false.
func (s *Splitter) peekDollarTag() (tag string, ok bool) {
	for n := 1; ; n++ {
		next, err := s.r.Peek(n)
		if err != nil {
			return "", false
		}
		c := next[n-1]
		switch {
		case c == '$':
			tag = string(next[:n-1])
			return tag, s.rules.ExtraSpace == nil || !strings.ContainsFunc(tag, s.rules.ExtraSpace)
		case !isWordByte(c), n == 1 && c >= '0' && c <= '9':
			return "", false
		}
	}
}

// readDollarQuoted reads the rest of a dollar-quoted string, whose first "$" has
// been read.
func (s *Splitter) readDollarQuoted(tag string) error {
	if err := s.readBytes(len(tag) + 1); err != nil {
		return err
	}
	start, end := len(s.buf), []byte("$"+tag+"$")
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			return errz.New("unterminated quote")
		}
		if err != nil {
			return err
		}
		if c == '$' && bytes.HasSuffix(s.buf[start:], end) {
			return nil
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

// readBackslashCommand reads the rest of the line of a client command, whose
// backslash has been read. It returns an error unless the command can be
// skipped.
func (s *Splitter) readBackslashCommand() error {
	const maxLen = 20 // Longer than any command's name.
	name := `\`
	for len(name) < maxLen {
		next, err := s.r.Peek(1)
		if err != nil || isSpace(next[0]) || (len(name) > 1 && !isWordByte(next[0])) {
			break
		}
		if _, err = s.readByte(); err != nil {
			return err
		}
		name += string(rune(next[0]))
	}
	if name == `\restrict` || name == `\unrestrict` {
		start := len(s.buf)
		if err := s.readRestOfLine(); err != nil {
			return err
		}
		// Another command, or SQL, can follow a backslash.
		if !bytes.ContainsRune(s.buf[start:], '\\') {
			return nil
		}
	}
	// %q would double the backslash.
	return errz.Errorf(`client command "%s" is not supported`, name)
}

// isSpace returns true for what all databases treat as whitespace. That doesn't
// include a vertical tab. See Rules.ExtraSpace.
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

	// copiesStdin is true for a statement such as "COPY t FROM STDIN".
	copiesStdin bool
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
	case v.verb == "COPY" && strings.EqualFold(v.prev, "FROM") && IsStdio(tok):
		v.copiesStdin = true
	}
}
