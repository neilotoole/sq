package sqlsplit

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Oracle returns the rules for Oracle. How a statement ends is as in SQL*Plus,
// Oracle's own client. But where SQL*Plus looks only at the end of a line, even in
// a string or a comment, these rules find the end anywhere outside those.
func Oracle() *Rules {
	return &Rules{
		NewBlock:        func() BlockTracker { return &oracleTracker{} },
		ExtraSpace:      func(r rune) bool { return r == '\v' || r == '\u3000' },
		HashWords:       true,
		QQuotes:         true,
		SlashLines:      true,
		SQLPlusCommands: true,
	}
}

var _ BlockTracker = (*oracleTracker)(nil)

// oracleTracker implements BlockTracker for Oracle. It finds the statements that
// have PL/SQL or another language in them, and so end only at a Rules.SlashLines
// line. SQL*Plus does the same for CREATE TYPE and CREATE LIBRARY, always.
type oracleTracker struct {
	prev  string // The previous token.
	state oracleState

	// afterWith is true if the last two tokens are WITH FUNCTION or WITH PROCEDURE.
	afterWith bool

	// isCreate is true if the statement starts with CREATE.
	isCreate bool
}

// oracleState is what an oracleTracker knows about the statement.
type oracleState int

const (
	oracleStart  oracleState = iota
	oracleCreate             // CREATE, and perhaps OR REPLACE and the like.
	oracleMLE                // CREATE MLE.
	oracleSQL                // It has no PL/SQL so far.
	oraclePLSQL
	oracleForeign // The rest is in Java or JavaScript.
)

// Token implements BlockTracker.
func (t *oracleTracker) Token(tok string) {
	switch t.state {
	case oracleStart:
		switch {
		case isAnyOf(tok, "BEGIN", "DECLARE", "<"): // As in "<<my_label>>".
			t.state = oraclePLSQL
		case isAnyOf(tok, "CREATE"):
			t.state, t.isCreate = oracleCreate, true
		default:
			t.state = oracleSQL
		}
	case oracleCreate:
		switch {
		case isAnyOf(tok, "OR", "REPLACE", "AND", "RESOLVE", "COMPILE", "NOFORCE", "EDITIONABLE", "NONEDITIONABLE"):
		case isAnyOf(tok, "FUNCTION", "PROCEDURE", "PACKAGE", "TRIGGER", "TYPE", "LIBRARY"):
			t.state = oraclePLSQL
		case isAnyOf(tok, "JAVA"):
			t.state = oracleForeign
		case isAnyOf(tok, "MLE"):
			t.state = oracleMLE
		default:
			t.state = oracleSQL
		}
	case oracleMLE:
		t.state = oracleSQL
		if isAnyOf(tok, "MODULE") {
			t.state = oracleForeign
		}
	case oracleSQL:
		// A query, wherever it is, can have functions of its own, as in "WITH FUNCTION
		// f RETURN NUMBER IS ...". In "WITH function AS (SELECT ...)", it's a name.
		if t.afterWith && !isAnyOf(tok, "AS", "(") {
			t.state = oraclePLSQL
		}
	case oraclePLSQL:
		// As in "CREATE FUNCTION f RETURN NUMBER AS MLE LANGUAGE JAVASCRIPT {{ ... }}".
		if t.isCreate && isAnyOf(t.prev, "MLE") && isAnyOf(tok, "LANGUAGE") {
			t.state = oracleForeign
		}
	case oracleForeign:
		return
	}
	t.afterWith = isAnyOf(t.prev, "WITH") && isAnyOf(tok, "FUNCTION", "PROCEDURE")
	t.prev = tok
}

// Ends implements BlockTracker.
func (t *oracleTracker) Ends() bool {
	return t.state != oraclePLSQL && t.state != oracleForeign
}

// Construct implements BlockTracker. It isn't used, because the end of the script
// ends any statement. See Rules.SlashLines.
func (t *oracleTracker) Construct() string { return "PL/SQL" }

// isForeign returns true if the rest of the statement is in a language whose
// quotes and comments aren't those of Oracle.
func (t *oracleTracker) isForeign() bool { return t.state == oracleForeign }

// atSlashLine returns true if a "/" comes next that is alone on its line. See
// Rules.SlashLines.
func (s *Splitter) atSlashLine(started bool) bool {
	if !s.rules.SlashLines || !s.peek("/") {
		return false
	}
	if started && !s.lineBlank {
		return false
	}
	for n := 2; ; n++ {
		next, err := s.r.Peek(n)
		if err != nil {
			// If it's bufio.ErrBufferFull, what ends the line is unknown. With more
			// spaces than that, it's an unlikely way to end a statement.
			return errors.Is(err, io.EOF)
		}
		switch next[n-1] {
		case '\n':
			return true
		case ' ', '\t', '\r':
		default:
			return false
		}
	}
}

// readSlashLine reads a "/" for which atSlashLine is true. SQL*Plus runs what's in
// its buffer, which still holds the last statement if no other has started.
func (s *Splitter) readSlashLine(started bool) (tokenKind, error) {
	if !started {
		if s.ordinal == 1 {
			return 0, errz.New(`"/" without a statement`)
		}
		return 0, errz.New(`"/" would run the previous statement again, which is not supported`)
	}
	return tokDelim, s.readBytes(1)
}

// readForeign reads up to the next Rules.SlashLines line, or else to the end of the
// script. It returns the end of what it read in s.buf, without trailing whitespace.
func (s *Splitter) readForeign() (end int, err error) {
	for !s.atSlashLine(true) {
		if _, err = s.readByte(); errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	return len(bytes.TrimRight(s.buf, " \t\r\n\f\v")), nil
}

// peekQQuote returns 0 unless c, which has been read, starts a string such as
// q'[a]' or nq'[a]'. It then returns how many bytes follow c, up to and including
// the quote. See Rules.QQuotes.
func (s *Splitter) peekQQuote(c byte) int {
	if !s.rules.QQuotes || !strings.ContainsRune("qQnN", rune(c)) {
		return 0
	}
	want := "'"
	if c == 'n' || c == 'N' {
		want = "q'"
	}
	next, _ := s.r.Peek(len(want) + 1)
	if len(next) <= len(want) || !strings.EqualFold(string(next[:len(want)]), want) {
		return 0
	}
	if isSpace(next[len(want)]) {
		return 0
	}
	return len(want)
}

// readQQuoted reads the rest of a string such as q'[a]'. Arg n is from peekQQuote.
func (s *Splitter) readQQuoted(n int) error {
	if err := s.readBytes(n); err != nil {
		return err
	}
	next, _ := s.r.Peek(utf8.UTFMax) // It can be shorter, at the end of the script.
	_, size := utf8.DecodeRune(next)
	end := string(next[:size])
	if i := strings.Index("[{<(", end); i >= 0 {
		end = "]}>)"[i : i+1]
	}
	if err := s.readBytes(size); err != nil {
		return err
	}
	return s.readQuotedTo(end + "'")
}

// sqlPlusCommands has the commands of SQL*Plus. In each, a "|" comes after the
// shortest abbreviation. Those with only one letter aren't here, and neither are
// any that have the name of an SQL statement. SET is a special case.
var sqlPlusCommands = []string{
	"ACC|EPT", "APP|END", "ARCHIVE|", "ATTR|IBUTE", "BRE|AK", "BTI|TLE", "CL|EAR", "COL|UMN", "COMP|UTE", "CONN|ECT",
	"COPY|", "DEF|INE", "DEL|", "DESC|RIBE", "DISC|ONNECT", "ED|IT", "EXEC|UTE", "EXIT|", "GET|", "HELP|", "HIST|ORY",
	"HO|ST", "INPUT|", "LIST|", "PASSW|ORD", "PAU|SE", "PRI|NT", "PRO|MPT", "QUIT|", "RECOVER|", "REM|ARK", "REPF|OOTER",
	"REPH|EADER", "RUN|", "SAV|E", "SET|", "SHO|W", "SHUTDOWN|", "SPO|OL", "STA|RT", "STARTUP|", "STORE|", "TIMI|NG",
	"TTI|TLE", "UNDEF|INE", "VAR|IABLE", "WHENEVER|", "XQUERY|",
}

// peekSQLPlusCommand returns the name of the SQL*Plus command that starts with c,
// which has been read, or "" if it isn't one. See Rules.SQLPlusCommands.
func (s *Splitter) peekSQLPlusCommand(c byte) string {
	if !s.rules.SQLPlusCommands {
		return ""
	}
	if c == '@' || c == '!' {
		return string(rune(c))
	}
	const maxLen = 64 // Enough for two words.
	next, _ := s.r.Peek(maxLen)
	next, _, _ = bytes.Cut(next, []byte("\n"))
	word, rest := s.cutWord(string(rune(c)) + string(next))
	for _, cmd := range sqlPlusCommands {
		short, tail, _ := strings.Cut(cmd, "|")
		if !strings.HasPrefix(word, short) || !strings.HasPrefix(short+tail, word) {
			continue
		}
		if word != "SET" {
			return word
		}
		rest, _ = s.cutWord(strings.TrimLeft(rest, " \t"))
		if isAnyOf(rest, "ROLE", "TRANSACTION", "CONSTRAINT", "CONSTRAINTS") {
			return "" // It's SQL.
		}
		return strings.TrimSpace(word + " " + rest)
	}
	return ""
}

// cutWord returns the word that text starts with, in upper case, and what follows it.
func (s *Splitter) cutWord(text string) (word, rest string) {
	n := 0
	for n < len(text) && s.isWordByte(text[n]) {
		n++
	}
	return strings.ToUpper(text[:n]), text[n:]
}
