package sqlsplit

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// CopyData reads the data that follows a statement such as "COPY t FROM STDIN"
// in a script. It ends before the line "\.", which it also reads. See
// Rules.CopyData.
type CopyData struct {
	s   *Splitter
	err error

	// line is that of the statement.
	line int

	// midLine is true if the last byte read wasn't the end of a line.
	midLine bool

	// mu guards err, because a database driver can return while its goroutine
	// still reads the data.
	mu sync.Mutex
}

// isStdio returns true if word is what a COPY statement has in place of a file
// name for data that the client sends or receives. Postgres accepts either word
// for both.
func isStdio(word string) bool {
	return strings.EqualFold(word, "STDIN") || strings.EqualFold(word, "STDOUT")
}

// CopyTarget says where stmt, which is a COPY, copies to. If it's like "COPY t
// FROM 'x.csv'", intoTable is true. The other kind, "COPY t TO 'x.csv'", changes
// no rows in the database. If it's like "COPY t TO STDOUT", toStdout is true.
func CopyTarget(stmt Stmt, rules *Rules) (intoTable, toStdout bool, err error) {
	toks, err := Tokens(stmt.Text, rules)
	if err != nil {
		return false, false, err
	}
	var depth int
	for i, tok := range toks {
		if i > 0 && toks[i-1] == "." {
			continue // It's a name, as in "COPY s.from TO STDOUT".
		}
		switch {
		case tok == "(":
			depth++
		case tok == ")":
			depth--
		case depth > 0:
		case strings.EqualFold(tok, "FROM"):
			return true, false, nil
		case strings.EqualFold(tok, "TO"):
			return false, i+1 < len(toks) && isStdio(toks[i+1]), nil
		}
	}
	return false, false, nil
}

// startCopyData sets s.copyData after a statement on the given line, and moves
// to the line that the data starts on.
func (s *Splitter) startCopyData(line int) error {
	s.copyData = nil
	start := len(s.buf)
	if err := s.readRestOfLine(); err != nil {
		return err
	}
	rest := string(s.buf[start:])
	s.buf = s.buf[:start]
	// There can only be comments, and they have to end on the same line.
	if toks, err := Tokens(rest, s.rules); err != nil || len(toks) > 0 {
		return NewClientDataError("text between a COPY statement and its data")
	}
	s.copyData = &CopyData{s: s, line: line}
	return nil
}

// Err returns the error that ended the data, if any, other than io.EOF.
func (d *CopyData) Err() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if errors.Is(d.err, io.EOF) {
		return nil
	}
	return d.err
}

// Read implements io.Reader.
func (d *CopyData) Read(p []byte) (n int, err error) {
	d.mu.Lock()
	err = d.err
	d.mu.Unlock()
	if err != nil || len(p) == 0 {
		return 0, err
	}

	n, err = d.read(p)
	if err != nil {
		d.mu.Lock()
		d.err = err
		d.mu.Unlock()
	}
	return n, err
}

func (d *CopyData) read(p []byte) (n int, err error) {
	r := d.s.r
	// Return as much as possible at once, because the driver can send the result
	// of each call to the database separately.
	for n < len(p) && (n == 0 || r.Buffered() > 0) {
		if !d.midLine && d.readEnd() {
			return n, io.EOF
		}
		if _, err = r.Peek(1); err != nil {
			if errors.Is(err, io.EOF) {
				return n, NewClientDataError("unterminated COPY data")
			}
			return n, errz.Err(err)
		}
		next, _ := r.Peek(min(r.Buffered(), len(p)-n))
		i := bytes.IndexByte(next, '\n')
		if d.midLine = i < 0; !d.midLine {
			next = next[:i+1]
			d.s.line++
		}
		n += copy(p[n:], next)
		_, _ = r.Discard(len(next))
	}
	return n, nil
}

// readEnd reads the line "\." if it comes next, or else nothing. It returns true
// if it did.
func (d *CopyData) readEnd() bool {
	// Don't wait for more input than it takes to know.
	if !d.s.peek(`\`) || !d.s.peek(`\.`) {
		return false
	}
	n := 2
	next, err := d.s.r.Peek(n + 1)
	if err == nil && next[n] == '\r' {
		n++
		next, err = d.s.r.Peek(n + 1)
	}
	switch {
	case err == nil && next[n] == '\n':
		n++
		d.s.line++
	case !errors.Is(err, io.EOF):
		return false
	}
	_, _ = d.s.r.Discard(n)
	return true
}
