package sqlsplit

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// SQLServer returns the rules for SQL Server's dialect, Transact-SQL. A script is
// split into batches, as SQL Server's own tools do. See Rules.GoBatches.
func SQLServer() *Rules {
	return &Rules{
		ExtraSpace:     unicode.IsSpace,
		BracketQuotes:  true,
		BracketDoubled: true,
		NestedComments: true,
		CREndsComment:  true,
		GoBatches:      true,
	}
}

const goCommand = "GO"

// nextBatch implements Next for Rules.GoBatches. A batch that has only comments and
// semicolons is skipped.
func (s *Splitter) nextBatch() (Stmt, error) {
	for {
		if s.batchCount > 0 {
			s.batchCount--
			return s.batch, nil
		}
		s.buf = s.buf[:0]
		stmt, count, err := s.readBatch()
		if errors.Is(err, io.EOF) && stmt.Line > 0 {
			// The end of the script ends the batch. The next call returns io.EOF.
			return stmt, nil
		}
		if err != nil {
			return stmt, err
		}
		if stmt.Line > 0 {
			s.batch, s.batchCount = stmt, count
		}
	}
}

// readBatch reads up to the end of the next GO line, and returns how many times that
// says to run the batch. The error is io.EOF if the script ends without a GO line.
// The returned Stmt's Line is zero if there's nothing to run.
func (s *Splitter) readBatch() (stmt Stmt, count int, err error) {
	scan := verbScanner{rules: s.rules}
	stmt.TextLine = s.line
	// atStart is true if the line has had only whitespace and comments so far. A comment
	// can start on an earlier line, and a string can't. That's as in sqlcmd, except that
	// for sqlcmd, there can't be SQL before such a comment: it doesn't take the GO in
	// "SELECT 1 /*\n*/ GO" for a GO line.
	atStart := true
	for {
		line, start := s.line, len(s.buf)
		kind, err := s.token(stmt.Line > 0)
		if errors.Is(err, io.EOF) {
			stmt.Text, stmt.Verb = string(s.buf), scan.verb
			return stmt, 1, io.EOF
		}
		if err != nil {
			return Stmt{Line: line}, 0, err
		}

		tok := s.buf[start:]
		switch {
		case kind == tokSpace:
			if tok[0] == bom[0] && len(tok) == 1 {
				s.buf = s.buf[:start] // What token leaves of a byte order mark.
			}
			atStart = atStart || bytes.ContainsAny(tok, "\r\n")
			continue
		case !atStart:
		case kind == tokWord && strings.EqualFold(string(tok), goCommand) && !s.peekAny(".,@#"):
			stmt.Text, stmt.Verb = string(s.buf[:start]), scan.verb
			if count, err = s.readGoCount(); err != nil {
				return Stmt{Line: line}, 0, err
			}
			return stmt, count, nil
		case kind == tokWord && isSqlcmdWord(string(tok)) && s.atLineEnd():
			return Stmt{Line: line}, 0, errz.Errorf("client command %q is not supported", string(tok))
		case s.atSqlcmdCommand(tok[0]):
			return Stmt{Line: line}, 0, s.sqlcmdCommandErr(tok[0])
		}

		atStart = false
		if stmt.Line == 0 {
			if tok[0] == ';' {
				continue // As in ";WITH a AS ...".
			}
			stmt.Line = line
		}
		if scan.verb == "" || scan.verb == "WITH" {
			scan.token(kind, string(tok))
		}
	}
}

// readGoCount reads the rest of a GO line, whose "GO" has been read, and returns the
// count that follows it, such as 5 for "GO 5", or else 1.
func (s *Splitter) readGoCount() (int, error) {
	start := len(s.buf)
	if err := s.readTo(func(c byte) bool { return c == '\n' || c == '\r' }); err != nil {
		return 0, err
	}
	rest := string(s.buf[start:])
	if strings.HasSuffix(rest, "\r") && s.peek("\n") {
		if _, err := s.readByte(); err != nil {
			return 0, err
		}
	}

	arg, _, _ := strings.Cut(rest, "--")
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return 1, nil
	}
	count, err := strconv.ParseUint(arg, 10, 31)
	if err != nil {
		return 0, errz.Errorf("invalid GO line: %q", goCommand+strings.TrimRight(rest, "\r\n"))
	}
	return int(count), nil
}

// isSqlcmdWord returns true if a line with only word is a command for the client
// sqlcmd, although it has no colon. There's also EXIT, but that can't be a name in SQL,
// so the database returns an error for it. It would take any of the others for one: in
// "SELECT 1\nQUIT", that's the name of the column.
func isSqlcmdWord(word string) bool { return isAnyOf(word, "QUIT", "RESET", "ED") }

// atLineEnd returns true if there's only whitespace, or a "--" comment, before the end
// of the line.
func (s *Splitter) atLineEnd() bool {
	for n := 1; ; n++ {
		next, err := s.r.Peek(n)
		if len(next) < n {
			return errors.Is(err, io.EOF)
		}
		switch next[n-1] {
		case ' ', '\t':
		case '\r', '\n':
			return true
		case '-':
			next, _ = s.r.Peek(n + 1)
			return bytes.HasSuffix(next, []byte("--"))
		default:
			return false
		}
	}
}

// atSqlcmdCommand returns true if c, which has been read and is the first on its
// line, starts a command for the client sqlcmd, such as ":setvar a 1" or "!!dir".
func (s *Splitter) atSqlcmdCommand(c byte) bool {
	switch c {
	case ':':
		next, _ := s.r.Peek(1)
		return s.peek("!!") || (len(next) > 0 && unicode.IsLetter(rune(next[0])))
	case '!':
		return s.peek("!")
	default:
		return false
	}
}

// sqlcmdCommandErr returns the error for a command that starts with c. See
// atSqlcmdCommand.
func (s *Splitter) sqlcmdCommandErr(c byte) error {
	const maxLen = 20 // Longer than any command's name.
	next, _ := s.r.Peek(maxLen)
	isName := func(r rune) bool { return r == '!' || unicode.IsLetter(r) }
	end := bytes.IndexFunc(next, func(r rune) bool { return !isName(r) })
	if end < 0 {
		end = len(next)
	}
	if bytes.HasPrefix(next, []byte("!")) {
		end = bytes.LastIndexByte(next[:end], '!') + 1 // Not the "dir" of "!!dir".
	}
	return errz.Errorf("client command %q is not supported", string(c)+string(next[:end]))
}

// peekAny returns true if one of chars comes next.
func (s *Splitter) peekAny(chars string) bool {
	next, _ := s.r.Peek(1)
	return len(next) > 0 && strings.IndexByte(chars, next[0]) >= 0
}
