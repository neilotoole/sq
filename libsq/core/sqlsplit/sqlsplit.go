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
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Stmt is one statement of a script.
type Stmt struct {
	// CopyData is the data that follows the statement in the script, if it's one
	// such as "COPY t FROM STDIN", or else nil. See Rules.CopyData. It must be
	// read before the next call to Next, which skips what's left of it.
	CopyData *CopyData

	// Lead is the whitespace and comments before the statement, as written. A database
	// can give a comment there a meaning, such as a hint. It doesn't include what comes
	// before an empty statement or a client command. With Rules.GoBatches, it's empty,
	// because Text has the comments.
	Lead string

	// Text is the statement as written, from its first token to its last. The
	// semicolon that ends it is included, if there is one, other than with
	// Rules.SlashLines. If something else ends it, that isn't included. See
	// Rules.DelimiterCommand. For an INSERT with data in the script, it ends with
	// the data. See Rules.InsertData.
	Text string

	// Verb is the upper-case keyword that says what the statement does, such as
	// "SELECT". That's its first word, except that for a statement that starts
	// with a WITH clause, it's that of the statement after the clause. If that
	// can't be found, it's "WITH". See also Rules.ExecuteAs. It's empty if the
	// statement doesn't start with a word.
	Verb string

	// Line is the line that the statement's first token is on, from 1.
	Line int

	// TextLine is the line that Text starts on, from 1, if that isn't at the first
	// token. It's set only with Rules.GoBatches.
	TextLine int

	// Ordinal is the statement's position in the script, from 1.
	Ordinal int

	// Returning is true if the statement has the word RETURNING outside quotes
	// and parentheses, other than where it can only be a name, as in "SELECT 1 AS
	// returning". In MySQL, it can be true for other names too. With
	// Rules.InsertData, it's true only for an INSERT that has the clause.
	Returning bool
}

// Rules describes how a SQL dialect is split. In every dialect, comments are
// written "-- x" and "/* x */", and ' and " are quotes that are escaped by
// doubling them. BackslashEscapes adds another way.
type Rules struct {
	// NewBlock returns a new tracker for one statement. If nil, every
	// semicolon outside quotes and comments ends a statement.
	NewBlock func() BlockTracker

	// ExtraSpace returns true if r is whitespace, for a character other than a
	// space, tab, newline, carriage return or form feed, which always are. It
	// can be nil. It matters for a character that would otherwise be part of a
	// word, such as a no-break space.
	ExtraSpace func(r rune) bool

	// ASCIIWords means that a character that isn't ASCII can't be part of a name,
	// unless it's quoted. So a quote can come right after one.
	ASCIIWords bool

	// BacktickQuotes means that names can be quoted as in `my table`.
	BacktickQuotes bool

	// BackslashInBacktick means that between backticks, a backslash escapes the
	// next character. See BacktickQuotes.
	BackslashInBacktick bool

	// CurlyQuotes means that strings can be quoted as in ‘my text’, and names as in
	// “my table”. Nothing in them is an escape.
	CurlyQuotes bool

	// BracketQuotes means that names can be quoted as in [my table].
	BracketQuotes bool

	// BracketDoubled means that in BracketQuotes, "]]" is a bracket that's part of
	// the name.
	BracketDoubled bool

	// DollarQuotes means that strings can be quoted as in $$it's$$ or
	// $x$it's$x$. Nothing in them is an escape.
	DollarQuotes bool

	// DollarTagDigits means that the tag of a DollarQuotes string can start with a
	// digit, as in $1$it's$1$.
	DollarTagDigits bool

	// NoDollarTags means that a DollarQuotes string can't have a tag, and that "$"
	// can't be part of a name. So a string can come right after a word, as in
	// "AS$$a$$".
	NoDollarTags bool

	// NoDollarWords means that "$" can't be part of a name, but that a DollarQuotes
	// string can have a tag. So one can come right after a word, as in "AS$x$a$x$".
	NoDollarWords bool

	// EscapeStrings means that in a string such as E'it\'s', a backslash escapes
	// the next character.
	EscapeStrings bool

	// BackslashEscapes means that between ' or " quotes, a backslash escapes the
	// next character.
	BackslashEscapes bool

	// TripleQuotes means that strings can also be quoted as in '''it's''' or """a "b" c""".
	// See also BackslashEscapes.
	TripleQuotes bool

	// RawStrings means that nothing in a string such as r'a\' or R"a\" is an escape,
	// and that the next such quote ends it, even if there are two.
	RawStrings bool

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

	// BackslashContinuesComment means that a "--" comment doesn't end at a newline
	// that comes right after a backslash.
	BackslashContinuesComment bool

	// DashNeedsSpace means that "--" starts a comment only if whitespace, or
	// another control character, follows it. So "5--1" is a subtraction.
	DashNeedsSpace bool

	// HashComments means that "#" starts a comment, as "--" does.
	HashComments bool

	// HashNeedsSpace means that "#" starts a comment only if a space or a "!"
	// follows it. See HashComments.
	HashNeedsSpace bool

	// HashWords means that "#" can be part of a name.
	HashWords bool

	// SlashComments means that "//" starts a comment, as "--" does.
	SlashComments bool

	// QQuotes means that strings can be quoted as in q'[it's]' or nq'!it's!'. What
	// follows the first quote ends the string, with another quote. An opening bracket
	// ends with the closing one.
	QQuotes bool

	// SlashLines means that a line with only "/" ends a statement, as in Oracle's
	// SQL*Plus. If BlockTracker.Ends returns false, nothing else does, other than the
	// end of the script. The "/" isn't part of the statement, and neither is a
	// semicolon that ends one, because Oracle doesn't always accept that. If no
	// statement has started, such a line is an error, because SQL*Plus would run the
	// previous statement again.
	SlashLines bool

	// SQLPlusCommands means that the database's own client is SQL*Plus. Its commands,
	// such as "SET ECHO OFF", are an error. Most end with the line, so what follows
	// would otherwise be taken for a part of them.
	SQLPlusCommands bool

	// InsertData means that the data of an INSERT can be in the script, as text in
	// a format that isn't SQL. In "INSERT INTO t FORMAT CSV 1,a", it's what follows
	// the name of the format, and it ends before the next blank line. It's part of
	// the statement. The format "Values" is SQL, and ends at a semicolon. An INSERT
	// that needs data that isn't in the script is an error, because the database
	// would wait for it.
	InsertData bool

	// OnlyQueryAfterWith means that a WITH clause can only be followed by a query, or
	// by "INSERT INTO". The clause can have any keyword as a name, as in "WITH 1 AS
	// update SELECT update", or as a function, as in "WITH replace(a, 'b', 'c') AS d
	// SELECT d".
	OnlyQueryAfterWith bool

	// ExecuteAs means that a statement can follow "EXECUTE AS my_user". Stmt.Verb is
	// then that of the statement.
	ExecuteAs bool

	// VersionComments means that the content of a comment such as
	// "/*!40101 SET a = 1 */" is SQL, which the database runs if its version is at
	// least 4.1.1. MariaDB also has "/*M!".
	VersionComments bool

	// DelimiterCommand means that the database's own client has the command
	// "DELIMITER x", on a line of its own, after which x ends a statement, and not
	// a semicolon. It isn't part of any statement. A script uses it for
	// statements that have semicolons in their body.
	DelimiterCommand bool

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

	// GoBatches means that a script isn't split at semicolons, but into batches, by
	// lines that have only the word GO. So a Stmt is a batch, and can have any number
	// of statements. Its Text has all that's between two GO lines, including comments,
	// because the database stores those with a procedure. Its Verb is that of its
	// first statement. With a line such as "GO 5", Next returns the batch five times.
	// GO is a command of the database's own clients, and not SQL. A line that has
	// another command of theirs, such as ":setvar a 1", is an error.
	GoBatches bool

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

// errVersionComment is for a Rules.VersionComments comment that doesn't end.
var errVersionComment = errors.New("unterminated comment")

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

	// delim is what ends a statement if a DELIMITER command has changed that, or
	// else empty. See Rules.DelimiterCommand.
	delim string

	// err is the error that ended the script, if any.
	err error

	// buf holds the current statement.
	buf []byte

	// batch is what Next returns batchCount more times. See Rules.GoBatches.
	batch      Stmt
	batchCount int

	// str is what the next token has to do with an E'' string before it. See
	// Rules.ContinuedStrings.
	str stringState

	// line is the current line, from 1.
	line int

	// versionLine is the line that the last Rules.VersionComments comment starts on.
	versionLine int

	// ordinal is that of the last statement.
	ordinal int

	// inVersion is true inside a comment such as "/*!40101 SET a = 1 */".
	inVersion bool

	// lineBlank is true if only spaces, tabs and carriage returns have been read
	// since the last newline. It's false on the first line.
	lineBlank bool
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

// countReader counts the bytes read from r. Once r returns an error, countReader
// always returns it, and doesn't read r again. A Splitter can look ahead without
// checking for an error, and must then still get it from the next read.
type countReader struct {
	r   io.Reader
	err error
	n   int64
}

// Read implements io.Reader.
func (c *countReader) Read(p []byte) (n int, err error) {
	if c.err != nil {
		return 0, c.err
	}
	n, c.err = c.r.Read(p)
	c.n += int64(n)
	return n, c.err
}

// Tokens returns the tokens of stmt, which is a [Stmt.Text], other than comments.
// A quoted token includes its quotes. If there's an error, it also returns the
// tokens before that.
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
			return toks, err
		}
		if kind != tokSpace && kind != tokVersion {
			toks = append(toks, string(s.buf[start:]))
		}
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
	next := s.next
	if s.rules.GoBatches {
		next = s.nextBatch
	}
	stmt, err := next()
	stmt.Ordinal = s.ordinal
	if err != nil {
		s.err, s.line = err, stmt.Line
	}
	return stmt, err
}

func (s *Splitter) next() (Stmt, error) {
	var (
		stmt    Stmt
		scan    = verbScanner{rules: s.rules}
		insert  insertScanner
		tracker BlockTracker
		lead    []byte
		end     int // The end of the last token in s.buf.
	)
	if s.rules.NewBlock != nil {
		tracker = s.rules.NewBlock()
	}
	result := func() (Stmt, error) {
		stmt.Text, stmt.Verb, stmt.Returning = string(s.buf[:end]), scan.verb, scan.returning
		if s.rules.InsertData {
			stmt.Returning = insert.returning
			if err := insert.checkEnd(); err != nil {
				return Stmt{Line: stmt.Line}, err
			}
		}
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
			case !s.scriptEnds(tracker):
				return Stmt{Line: stmt.Line}, errz.Errorf("unterminated %s", tracker.Construct())
			default:
				return result()
			}
		}
		if errors.Is(err, errVersionComment) {
			line = s.versionLine
		}
		if err != nil {
			return Stmt{Line: line}, err
		}

		tok := string(s.buf[start:])
		isEnd := kind == tokDelim || (tok == ";" && s.semicolonEnds(tracker))
		if isEnd && s.rules.SlashLines {
			kind = tokDelim // The semicolon isn't part of the statement.
		}
		if kind == tokSpace || (!started && isEnd) {
			lead = appendLead(lead, tok, isEnd) // It's used only if the statement hasn't started.
			continue
		}
		if kind == tokDelim {
			return result()
		}

		if !started {
			stmt.Line, stmt.Lead = line, string(lead)
		}
		end = len(s.buf)
		if isEnd {
			return result()
		}
		if kind == tokVersion {
			continue
		}
		if end, err = s.track(tracker, tok); err != nil {
			return Stmt{Line: stmt.Line}, err
		}
		if !s.rules.InsertData {
			scan.token(kind, tok)
			continue
		}
		if err = s.scanInsert(&scan, &insert, kind, tok); err != nil {
			return Stmt{Line: stmt.Line}, err
		}
		if insert.hasData {
			end = len(s.buf)
			return result()
		}
	}
}

// appendLead returns lead, which becomes Stmt.Lead, with tok appended. If tok ends an
// empty statement, or is a client command, it returns an empty slice.
func appendLead(lead []byte, tok string, isEnd bool) []byte {
	if isEnd || !isSpaceOrComment(tok) {
		return lead[:0]
	}
	return append(lead, tok...)
}

// isSpaceOrComment returns false if tok, whose kind is tokSpace, is a client command,
// or what token leaves of a byte order mark.
func isSpaceOrComment(tok string) bool {
	switch tok[0] {
	case 'd', 'D', '\\':
		return false
	default:
		return tok != bom[:1]
	}
}

// semicolonEnds returns true if a semicolon ends the statement. Arg tracker can be
// nil.
func (s *Splitter) semicolonEnds(tracker BlockTracker) bool {
	return s.delim == "" && !s.inVersion && (tracker == nil || tracker.Ends())
}

// scriptEnds is like semicolonEnds, for the end of the script.
func (s *Splitter) scriptEnds(tracker BlockTracker) bool {
	return tracker == nil || tracker.Ends() || s.rules.SlashLines
}

// track passes tok, which is the last token in s.buf, to tracker, which can be nil.
// It returns the end of the statement so far.
func (s *Splitter) track(tracker BlockTracker, tok string) (end int, err error) {
	if tracker == nil {
		return len(s.buf), nil
	}
	tracker.Token(tok)
	if t, ok := tracker.(*oracleTracker); ok && t.isForeign() {
		return s.readForeign()
	}
	return len(s.buf), nil
}

type tokenKind int

const (
	tokSpace tokenKind = iota // Whitespace, or a comment.
	tokWord
	tokOther   // A quoted token, or any other single byte.
	tokVersion // The "/*!40101" or "*/" of a Rules.VersionComments comment.
	tokDelim   // Splitter.delim.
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
	if s.atDelim() {
		return tokDelim, s.readBytes(len(s.delim))
	}
	if s.atSlashLine(started) {
		return s.readSlashLine(started)
	}
	c, err := s.readByte()
	if errors.Is(err, io.EOF) && s.inVersion {
		return 0, errz.Err(errVersionComment)
	}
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
	case s.peekLineComment(c):
		return tokSpace, s.readLine()
	case c == '-' && s.peekDashComment():
		if str == strEnded {
			str = strContinues // The comment ends with a newline.
		}
		s.str = str
		return tokSpace, s.readLine()
	case c == '/' && s.peek("*"):
		if s.rules.VersionComments && (s.peek("*!") || s.peek("*M!")) {
			return s.readVersionComment()
		}
		return tokSpace, s.readBlockComment()
	case c == '*' && s.inVersion && s.peek("/"):
		s.inVersion = false
		return tokVersion, s.readBytes(1)
	case !started && s.isClientCommand(c):
		return tokSpace, s.readClientCommand(c)
	case !started && c == bom[0] && s.peek(bom[1:]):
		_, _ = s.r.Discard(len(bom) - 1)
		return tokSpace, nil
	case c == '\'' && str == strContinues:
		s.str = strEnded
		return tokOther, s.readQuoted(c, true, true)
	case s.peekTripleQuote(c):
		return tokOther, s.readTripleQuoted(c)
	case c == '\'', c == '"':
		return tokOther, s.readQuoted(c, true, s.rules.BackslashEscapes)
	case c == '`' && s.rules.BacktickQuotes:
		return tokOther, s.readQuoted(c, true, s.rules.BackslashInBacktick)
	case s.peekCurlyQuote(c):
		return tokOther, s.readCurlyQuoted()
	case c == '[' && s.rules.BracketQuotes:
		return tokOther, s.readQuoted(']', s.rules.BracketDoubled, false)
	case (c == 'e' || c == 'E') && s.rules.EscapeStrings && s.peek("'"):
		if _, err = s.readByte(); err != nil {
			return 0, err
		}
		if s.rules.ContinuedStrings {
			s.str = strEnded
		}
		return tokOther, s.readQuoted('\'', true, true)
	case s.peekRawString(c):
		return tokOther, s.readRawString()
	case s.peekQQuote(c) > 0:
		return tokOther, s.readQQuoted(s.peekQQuote(c))
	case c == '$' && s.rules.DollarQuotes:
		if tag, ok := s.peekDollarTag(); ok {
			return tokOther, s.readDollarQuoted(tag)
		}
		return tokOther, nil // A parameter, such as $1.
	case !s.isWordByte(c):
		return tokOther, nil
	default:
		return tokWord, s.readWord()
	}
}

// peekTripleQuote returns true if c, which has been read, starts a Rules.TripleQuotes
// string.
func (s *Splitter) peekTripleQuote(c byte) bool {
	return s.rules.TripleQuotes && (c == '\'' || c == '"') && s.peek(string([]byte{c, c}))
}

// readTripleQuoted reads the rest of a Rules.TripleQuotes string, whose first quote has
// been read.
func (s *Splitter) readTripleQuoted(quote byte) error {
	err := s.readBytes(2)
	for n := 0; err == nil && n < 3; {
		start := len(s.buf)
		if err = s.readQuoted(quote, false, s.rules.BackslashEscapes); err != nil {
			return err
		}
		if len(s.buf)-start > 1 {
			n = 0 // There's something else before this quote.
		}
		n++
	}
	return err
}

// peekRawString returns true if c, which has been read, starts a Rules.RawStrings
// string.
func (s *Splitter) peekRawString(c byte) bool {
	return s.rules.RawStrings && (c == 'r' || c == 'R') && (s.peek("'") || s.peek(`"`))
}

// readRawString reads the rest of a Rules.RawStrings string, whose "r" has been read.
func (s *Splitter) readRawString() error {
	quote, err := s.readByte()
	if err != nil {
		return err
	}
	return s.readQuoted(quote, false, false)
}

// readWord reads the rest of a word, whose first byte has been read.
func (s *Splitter) readWord() error {
	for {
		next, err := s.r.Peek(1)
		if err != nil || !s.isWordByte(next[0]) || s.extraSpaceLen() > 0 || s.atDelim() {
			// The next call to readByte returns err.
			return nil //nolint:nilerr
		}
		if _, err = s.readByte(); err != nil {
			return err
		}
	}
}

// isClientCommand returns true if c, which has been read and starts a statement,
// is instead the start of a command for the database's own client.
func (s *Splitter) isClientCommand(c byte) bool {
	switch c {
	case '.':
		return s.rules.DotCommands
	case '\\':
		return s.rules.BackslashCommands
	case 'd', 'D':
		if s.rules.DelimiterCommand {
			return s.peekDelimiterCommand()
		}
	}
	return s.peekSQLPlusCommand(c) != ""
}

// readClientCommand reads the rest of a command that starts with c. The error is
// for one that's not supported.
func (s *Splitter) readClientCommand(c byte) error {
	switch c {
	case '.':
		return s.dotCommandErr()
	case '\\':
		return s.readBackslashCommand()
	}
	if s.rules.DelimiterCommand {
		return s.readDelimiterCommand()
	}
	return errz.Errorf("client command %q is not supported", s.peekSQLPlusCommand(c))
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
	switch c {
	case '\n':
		s.line++
		s.lineBlank = true
	case ' ', '\t', '\r':
	default:
		s.lineBlank = false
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

// atDelim returns true if s.delim is set, and comes next.
func (s *Splitter) atDelim() bool {
	return s.delim != "" && s.peek(s.delim)
}

// peekDashComment returns true if the "-" that has been read starts a comment.
func (s *Splitter) peekDashComment() bool {
	if !s.rules.DashNeedsSpace {
		return s.peek("-")
	}
	next, _ := s.r.Peek(2) // Only "-" at the end of the script.
	return len(next) > 0 && next[0] == '-' && (len(next) == 1 || next[1] <= ' ' || next[1] == 0x7f)
}

// peekLineComment returns true if c, which has been read, starts a comment like
// "# a" or "// a". See also peekDashComment.
func (s *Splitter) peekLineComment(c byte) bool {
	switch c {
	case '#':
		return s.rules.HashComments && (!s.rules.HashNeedsSpace || s.peek(" ") || s.peek("!"))
	case '/':
		return s.rules.SlashComments && s.peek("/")
	default:
		return false
	}
}

// readVersionComment reads the start of a comment whose content is SQL, and
// whose "/" has been read. See Rules.VersionComments.
func (s *Splitter) readVersionComment() (tokenKind, error) {
	n := len("*!")
	if s.peek("*M") {
		n++
	}
	// The version is five or six digits. What follows one can be a digit too.
	const maxLen = 6
	next, _ := s.r.Peek(n + maxLen)
	version := next[min(n, len(next)):]
	version = version[:len(version)-len(bytes.TrimLeft(version, "0123456789"))]
	if string(version) == "999999" {
		// No database has this version, so it's a comment. MariaDB's dumps start
		// with one that holds a command for its client, and not SQL.
		return tokSpace, s.readBlockComment()
	}
	s.inVersion, s.versionLine = true, s.line
	return tokVersion, s.readBytes(n + len(version))
}

const delimiterCommand = "DELIMITER"

// peekDelimiterCommand returns true if the "D" that has been read starts a
// DELIMITER command.
func (s *Splitter) peekDelimiterCommand() bool {
	next, _ := s.r.Peek(len(delimiterCommand)) // Without the first letter, but with what follows.
	word := len(delimiterCommand) - 1
	return len(next) >= word && strings.EqualFold(string(next[:word]), delimiterCommand[1:]) &&
		(len(next) == word || isSpace(next[word]))
}

// readDelimiterCommand reads the rest of a DELIMITER command, whose first letter
// has been read. The delimiter can be in quotes. The client ignores what follows
// it on the line.
func (s *Splitter) readDelimiterCommand() error {
	start := len(s.buf) + len(delimiterCommand) - 1
	if err := s.readRestOfLine(); err != nil {
		return err
	}
	arg := strings.TrimSpace(string(s.buf[start:]))
	if arg != "" && strings.ContainsRune("'\"`", rune(arg[0])) {
		arg, _, _ = strings.Cut(arg[1:], arg[:1])
	} else if i := strings.IndexFunc(arg, unicode.IsSpace); i >= 0 {
		arg = arg[:i]
	}
	switch {
	case arg == "":
		return errz.New("DELIMITER command without a delimiter")
	case strings.Contains(arg, `\`):
		return errz.New("DELIMITER command with a backslash in the delimiter")
	case arg == ";":
		arg = ""
	}
	s.delim = arg
	return nil
}

// readLine reads the rest of a "--" or "#" comment.
func (s *Splitter) readLine() error {
	return s.readTo(func(c byte) bool {
		if c == '\n' && s.rules.BackslashContinuesComment && s.buf[len(s.buf)-2] == '\\' {
			return false
		}
		return c == '\n' || (c == '\r' && s.rules.CREndsComment)
	})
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

// peekCurlyQuote returns true if c, which has been read, starts an opening curly
// quote. See Rules.CurlyQuotes.
func (s *Splitter) peekCurlyQuote(c byte) bool {
	return s.rules.CurlyQuotes && c == "‘"[0] && (s.peek("‘"[1:]) || s.peek("“"[1:]))
}

// readCurlyQuoted reads the rest of a string or name in curly quotes. The first
// byte of its opening quote has been read.
func (s *Splitter) readCurlyQuoted() error {
	end := []byte("’")
	if s.peek("“"[1:]) {
		end = []byte("”")
	}
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			return errz.New("unterminated quote")
		}
		if err != nil {
			return err
		}
		if c == end[len(end)-1] && bytes.HasSuffix(s.buf, end) {
			return nil
		}
	}
}

// peekDollarTag returns the tag of a dollar-quoted string, whose first "$" has
// been read. The tag of $$a$$ is empty, and that of $x$a$x$ is "x". If what comes
// next isn't a tag and a "$", ok is false.
func (s *Splitter) peekDollarTag() (tag string, ok bool) {
	if s.rules.NoDollarTags {
		return "", s.peek("$")
	}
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
		case !s.isWordByte(c), n == 1 && c >= '0' && c <= '9' && !s.rules.DollarTagDigits:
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
	return s.readQuotedTo("$" + tag + "$")
}

// readQuotedTo reads the rest of a quoted string, up to and including end.
func (s *Splitter) readQuotedTo(end string) error {
	start, suffix := len(s.buf), []byte(end)
	for {
		c, err := s.readByte()
		if errors.Is(err, io.EOF) {
			return errz.New("unterminated quote")
		}
		if err != nil {
			return err
		}
		if c == end[len(end)-1] && bytes.HasSuffix(s.buf[start:], suffix) {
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

// isWordByte is like the function of that name, but honors Rules.ASCIIWords,
// Rules.NoDollarTags, Rules.NoDollarWords and Rules.HashWords.
func (s *Splitter) isWordByte(c byte) bool {
	switch {
	case c == '#':
		return s.rules.HashWords
	case c == '$':
		return !s.rules.NoDollarTags && !s.rules.NoDollarWords
	case c >= utf8.RuneSelf:
		return !s.rules.ASCIIWords
	default:
		return isWordByte(c)
	}
}

// isWordByte returns true if c can be in an unquoted name, a keyword or a
// number. All bytes of a multibyte character can be.
func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 ||
		(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// FirstVerb returns the [Stmt.Verb] of the first statement of sql, or [io.EOF] if there's
// none. It reads no further than it needs to, and so it's fast even if the statement has
// a lot of data, as an INSERT can. It also doesn't see an error in what follows.
//
// It takes any semicolon for the end of the statement. So it's only for a database in
// which none can come before the verb, such as SQLite or ClickHouse. In Oracle, a WITH
// clause can have a function, with semicolons in its body.
func FirstVerb(sql string, rules *Rules) (string, error) {
	s := New(strings.NewReader(sql), rules)
	scan := verbScanner{rules: rules}
	for started := false; ; {
		start := len(s.buf)
		kind, err := s.token(started)
		if errors.Is(err, io.EOF) && started {
			return scan.verb, nil
		}
		if err != nil {
			return "", err
		}
		tok := string(s.buf[start:])
		switch {
		case kind == tokSpace:
			continue
		case kind == tokDelim, tok == ";":
			if started {
				return scan.verb, nil
			}
			continue // It ends an empty statement.
		}
		started = true
		scan.token(kind, tok)
		if scan.done() {
			return scan.verb, nil
		}
	}
}

// HasWord returns true if stmt has any of words, which are in upper case,
// outside quotes and comments. It can be a name there, and not a keyword.
func HasWord(stmt Stmt, rules *Rules, words ...string) (bool, error) {
	toks, err := Tokens(stmt.Text, rules)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(toks, func(tok string) bool { return isAnyOf(tok, words...) }), nil
}

// isAnyOf returns true if tok is one of words, which are in upper case.
func isAnyOf(tok string, words ...string) bool {
	return slices.Contains(words, strings.ToUpper(tok))
}

// verbScanner finds Stmt.Verb and Stmt.Returning.
type verbScanner struct {
	rules *Rules
	verb  string
	prev  string // The previous token.
	prev2 string // The one before prev.
	depth int    // Depth of nested parentheses.

	// started is true if the statement's first token has been read, other than
	// those of an "EXECUTE AS my_user" that comes before it.
	started bool

	// returning is Stmt.Returning.
	returning bool

	// afterDot is true if the next token is part of a qualified name: prev is a
	// dot, and not that of a number, as in "1.".
	afterDot bool

	// prevIsName is true if prev is part of a qualified name, such as "from" in
	// "t.from".
	prevIsName bool

	// copiesStdin is true for a statement such as "COPY t FROM STDIN".
	copiesStdin bool

	// maybeName is true if verb is a SELECT after a WITH clause, which can turn out
	// to be a name in the clause. See Rules.OnlyQueryAfterWith.
	maybeName bool
}

// token returns true if tok is the statement's verb.
func (v *verbScanner) token(kind tokenKind, tok string) (isVerb bool) {
	defer func() {
		v.started = true
		v.prevIsName = v.afterDot
		v.afterDot = tok == "." && (v.prev == "" || v.prev[0] < '0' || v.prev[0] > '9')
		v.prev2, v.prev = v.prev, tok
	}()

	if v.verb == "EXECUTE" && v.rules.ExecuteAs && v.isAfterUser(kind, tok) {
		v.verb, v.started = "", false
	}
	switch {
	case tok == "(":
		if v.verb == "WITH" && v.depth == 0 && v.prev == ")" && !v.rules.OnlyQueryAfterWith {
			// As in "WITH x AS (SELECT 1) (SELECT * FROM x) LIMIT 1". Between the
			// parentheses of the clause itself, there's always a word or a comma.
			v.verb = "SELECT"
		}
		v.depth++
	case tok == ")":
		v.depth--
	case v.depth > 0:
	case v.maybeName && v.verb == "INSERT" && strings.EqualFold(v.prev, "OUTFILE") &&
		strings.EqualFold(v.prev2, "INTO") && IsClickHouseString(tok):
		// As in "WITH 1 AS a SELECT a insert INTO OUTFILE 'b'". Without a string, OUTFILE is
		// the name of a table.
		v.verb = "SELECT"
	case kind != tokWord:
	case !v.started:
		v.verb = strings.ToUpper(tok)
		return true
	case (v.verb == "WITH" || v.maybeName) && v.rules.OnlyQueryAfterWith &&
		strings.EqualFold(tok, "INTO") && strings.EqualFold(v.prev, "INSERT"):
		// If there was a SELECT before, it was a name, as in "WITH 1 AS select, 1 + select
		// AS a INSERT INTO t SELECT a".
		v.verb = "INSERT"
	case v.verb == "WITH" && v.rules.OnlyQueryAfterWith:
		if strings.EqualFold(tok, "SELECT") && !isAnyOf(v.prev, "WITH", "RECURSIVE", ",", "AS") {
			v.verb, v.maybeName = "SELECT", true
			return true
		}
	case v.verb == "WITH":
		if v.isVerbAfterWith(tok) {
			v.verb = strings.ToUpper(tok)
			return true
		}
	case v.isReturning(tok):
		v.returning = true
	case v.verb == "COPY" && strings.EqualFold(v.prev, "FROM") && isStdio(tok):
		v.copiesStdin = true
	}
	return false
}

// done returns true if no token that follows can change verb.
func (v *verbScanner) done() bool {
	switch {
	case !v.started, v.verb == "WITH", v.verb == "EXECUTE" && v.rules.ExecuteAs:
		return false
	case !v.maybeName:
		return true
	default:
		// After "INSERT INTO", a file can follow. See token.
		return v.verb == "INSERT" && !strings.EqualFold(v.prev, "INTO") &&
			(!strings.EqualFold(v.prev, "OUTFILE") || !strings.EqualFold(v.prev2, "INTO"))
	}
}

// isAfterUser returns true if tok starts the statement that follows a clause such
// as "EXECUTE AS my_user" or "EXECUTE AS my_user@my_host".
func (v *verbScanner) isAfterUser(kind tokenKind, tok string) bool {
	if strings.EqualFold(v.prev, "AS") && strings.EqualFold(v.prev2, "EXECUTE") {
		return false // It's the name of the user.
	}
	return (kind == tokWord || tok == "(") && !strings.EqualFold(v.prev, "EXECUTE") && v.prev != "@"
}

// isVerbAfterWith returns true if tok starts the statement that follows a WITH
// clause. More than the queries in parentheses can come before it: Postgres has
// "SEARCH DEPTH FIRST BY a SET b" and "CYCLE a SET b USING c", for example. See
// also Rules.OnlyQueryAfterWith.
func (v *verbScanner) isVerbAfterWith(tok string) bool {
	return isAnyOf(tok, "SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE", "VALUES", "TABLE", "FROM",
		"PIVOT", "UNPIVOT") &&
		// After these, it's a name.
		!isAnyOf(v.prev, "WITH", "RECURSIVE", ",", "BY", "SET", "USING", "CYCLE")
}

// isReturning returns true if tok starts a RETURNING clause, and false if it can
// only be a name. After most other words, it could be either: a column can be named
// "by", and DuckDB has "WHEN MATCHED THEN UPDATE RETURNING a". It's then taken for a
// clause, because otherwise its rows would be lost. Only MySQL, which has no such
// clause, allows the name there.
func (v *verbScanner) isReturning(tok string) bool {
	return strings.EqualFold(tok, "RETURNING") && !v.afterDot &&
		(v.prevIsName || !isAnyOf(v.prev, "AS", "INTO", "FROM"))
}
