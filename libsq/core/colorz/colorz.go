// Package colorz provides supplemental color functionality.
package colorz

import (
	"bytes"
	"io"

	colorable "github.com/mattn/go-colorable"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
)

// NewPrinter returns a new Printer that uses s for colorization. If s is nil,
// or if s has no effect (see [Style.HasEffect]), the returned Printer will not
// perform colorization.
func NewPrinter(s *Style) Printer {
	seqs := s.Seqs()
	if len(seqs.Prefix) == 0 {
		return monoPrinter{}
	}

	return colorPrinter{prefix: seqs.Prefix, suffix: seqs.Suffix}
}

// Printer provides color-aware printing.
type Printer interface {
	// Fragment prints colorized b to w. If b is empty, w is not written to.
	// Colorization breaks if b contains internal line breaks; instead use
	// [Printer.Block].
	Fragment(w io.Writer, b []byte) (n int, err error)

	// Line prints colorized b to w, always terminating with a newline. If b is
	// empty, a single newline is printed. Colorization breaks if b contains
	// internal line breaks; instead use [Printer.Block].
	Line(w io.Writer, b []byte) (n int, err error)

	// Block prints colorized b to w, preserving line breaks. If b terminates with
	// a newline, that newline is written to w; if not, a terminating newline is
	// not written. If b is empty, w is not written to.
	Block(w io.Writer, b []byte) (n int, err error)
}

var _ Printer = (*monoPrinter)(nil)

type monoPrinter struct{}

func (p monoPrinter) Block(w io.Writer, b []byte) (n int, err error) {
	return writeAll(w, 0, b)
}

var newline = []byte{'\n'}

// writeAll writes each non-empty chunk to w in order, accumulating the byte
// count into n (seeded by the caller with any bytes already written). It stops
// at the first write error, returning the running count and the error wrapped
// via errz.Err. Empty chunks are skipped, so passing one is a no-op.
func writeAll(w io.Writer, n int, chunks ...[]byte) (int, error) {
	for _, c := range chunks {
		if len(c) == 0 {
			continue
		}
		n2, err := w.Write(c)
		n += n2
		if err != nil {
			return n, errz.Err(err)
		}
	}
	return n, nil
}

func (p monoPrinter) Line(w io.Writer, b []byte) (n int, err error) {
	if len(b) == 0 {
		return writeAll(w, 0, newline)
	}

	if n, err = writeAll(w, 0, b); err != nil {
		return n, err
	}

	if b[len(b)-1] == '\n' {
		return n, nil
	}

	return writeAll(w, n, newline)
}

func (p monoPrinter) Fragment(w io.Writer, b []byte) (n int, err error) {
	return writeAll(w, 0, b)
}

var _ Printer = (*colorPrinter)(nil)

type colorPrinter struct {
	prefix, suffix []byte
}

func (p colorPrinter) Fragment(w io.Writer, b []byte) (n int, err error) {
	if len(b) == 0 {
		return 0, nil
	}
	return writeAll(w, 0, p.prefix, b, closing(p.suffix, b))
}

func (p colorPrinter) Line(w io.Writer, b []byte) (n int, err error) {
	if len(b) == 0 {
		return writeAll(w, 0, newline)
	}

	if n, err = writeAll(w, 0, p.prefix, b, closing(p.suffix, b)); err != nil {
		return n, err
	}

	if b[len(b)-1] == '\n' {
		return n, nil
	}

	return writeAll(w, n, newline)
}

func (p colorPrinter) Block(w io.Writer, b []byte) (n int, err error) {
	if len(b) == 0 {
		return 0, nil
	}

	// Split on '\n' manually rather than via bufio.Scanner. Scanner caps a
	// single line at bufio.MaxScanTokenSize (64KB) and strips a '\r' preceding
	// the '\n'; doing it by hand removes the size limit and preserves the exact
	// bytes (including any '\r') of each line.
	for len(b) > 0 {
		line, rest, hasNewline := bytes.Cut(b, newline)
		b = rest

		// Only wrap non-empty line content in color sequences; a blank line
		// emits just its newline, with no empty colorized span.
		if len(line) > 0 {
			if n, err = writeAll(w, n, p.prefix, line, closing(p.suffix, line)); err != nil {
				return n, err
			}
		}

		if hasNewline {
			if n, err = writeAll(w, n, newline); err != nil {
				return n, err
			}
		}
	}

	return n, nil
}

// Seqs represents the prefix and suffix bytes for a terminal color sequence.
// Use [Style.Seqs] or [ExtractSeqs] to get the Seqs for a [Style].
type Seqs struct {
	Prefix []byte
	Suffix []byte
}

// Write writes p to w, prefixed and suffixed by s.Prefix and s.Suffix. If p is
// empty, Write is a no-op. If s.Prefix is empty, p is written uncolored (i.e.
// without the prefix/suffix). Write does not check for internal line breaks in
// p, which could break colorization.
// Note also that Write does not return the typical (n, err) for a Write method;
// it is intended for use with types such as [bytes.Buffer] where errors are not
// a significant concern.
func (s Seqs) Write(w io.Writer, p []byte) {
	switch {
	case len(p) == 0:
		return
	case len(s.Prefix) == 0:
		// No colorization.
		_, _ = w.Write(p)
	default:
		_, _ = w.Write(s.Prefix)
		_, _ = w.Write(p)
		_, _ = w.Write(closing(s.Suffix, p))
	}
}

// Writeln is like Write, but it always writes a terminating newline. If p is
// empty, only a newline is written. If p is already newline-terminated, an
// additional newline is NOT written.
func (s Seqs) Writeln(w io.Writer, p []byte) {
	if len(p) == 0 {
		_, _ = w.Write(newline)
		return
	}

	s.Write(w, p)
	if p[len(p)-1] != '\n' {
		_, _ = w.Write(newline)
	}
}

// Append appends colorized p to dest, returning the result. If p is empty, dest
// is returned unmodified. If s.Prefix is empty, p is appended uncolored (i.e.
// without the prefix/suffix).
func (s Seqs) Append(dest, p []byte) []byte {
	switch {
	case len(p) == 0:
		return dest
	case len(s.Prefix) == 0:
		// No colorization.
		return append(dest, p...)
	default:
		dest = append(dest, s.Prefix...)
		dest = append(dest, p...)
		dest = append(dest, closing(s.Suffix, p)...)
		return dest
	}
}

// Appendln appends colorized p to dest and then a newline, returning the
// result. If p is already newline-terminated, an additional newline is NOT
// appended, matching [Seqs.Writeln].
func (s Seqs) Appendln(dest, p []byte) []byte {
	dest = s.Append(dest, p)
	if len(p) == 0 || p[len(p)-1] != '\n' {
		dest = append(dest, '\n')
	}
	return dest
}

// ExtractSeqs returns the prefix and suffix bytes for s, even if s is
// disabled. If s is nil, or its spec is zero, the zero value is returned.
func ExtractSeqs(s *Style) Seqs {
	return s.RawSeqs()
}

// Strip returns a copy of b with all terminal color sequences removed.
func Strip(b []byte) []byte {
	if len(b) == 0 {
		return b
	}

	buf := bytes.Buffer{}
	_, _ = colorable.NewNonColorable(&buf).Write(b)
	return buf.Bytes()
}

// NewStripWriter returns a writer that removes terminal color sequences from
// what it writes to w, like [colorable.NewNonColorable]. Unlike that writer,
// it returns the error from w: NonColorable discards it, so a caller writing
// to a closed pipe would never find out. Once a write to w fails, every later
// write returns the same error without writing. A failed write reports 0 bytes
// written, even if part of p was written: what reached w is p with the color
// sequences removed, so it has no simple relation to a count of p's bytes.
func NewStripWriter(w io.Writer) io.Writer {
	sw := &stripWriter{dest: &ioz.WrittenWriter{W: w}}
	sw.nc = colorable.NewNonColorable(sw.dest)
	return sw
}

type stripWriter struct {
	nc   io.Writer
	dest *ioz.WrittenWriter
}

// Write implements io.Writer.
func (sw *stripWriter) Write(p []byte) (int, error) {
	if sw.dest.Err != nil {
		return 0, sw.dest.Err
	}

	// NonColorable always reports success; the real outcome is in sw.dest.
	_, _ = sw.nc.Write(p)
	if sw.dest.Err != nil {
		return 0, sw.dest.Err
	}
	return len(p), nil
}
