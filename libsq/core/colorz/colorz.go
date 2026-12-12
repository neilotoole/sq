// Package colorz provides supplemental color functionality.
package colorz

import (
	"bytes"
	"io"
	"reflect"

	"github.com/fatih/color"
	colorable "github.com/mattn/go-colorable"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
)

// NewPrinter returns a new Printer that uses c for colorization. If c is nil,
// or if c has no effect (see [HasEffect]), the returned Printer will not
// perform colorization.
func NewPrinter(c *color.Color) Printer {
	if !HasEffect(c) {
		return monoPrinter{}
	}

	codes := ExtractSeqs(c)
	if len(codes.Prefix) == 0 {
		return monoPrinter{}
	}

	return colorPrinter{prefix: codes.Prefix, suffix: codes.Suffix}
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
	return writeAll(w, 0, p.prefix, b, p.suffix)
}

func (p colorPrinter) Line(w io.Writer, b []byte) (n int, err error) {
	if len(b) == 0 {
		return writeAll(w, 0, newline)
	}

	if n, err = writeAll(w, 0, p.prefix, b, p.suffix); err != nil {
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
			if n, err = writeAll(w, n, p.prefix, line, p.suffix); err != nil {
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

// HasEffect returns true if c has an effect, i.e. if c is non-nil and produces
// a non-empty color sequence. For example, if [color.Color.DisableColor] is
// invoked on c, HasEffect returns false.
func HasEffect(c *color.Color) bool {
	if c == nil {
		return false
	}

	return c.Sprint(" ") != " "
}

// Seqs represents the prefix and suffix bytes for a terminal color sequence.
// Use [ExtractSeqs] to build a Seqs from a [color.Color].
//
// REVISIT: Life would be simpler if we just implemented our own Color type that
// embedded fatih/color.Color. There's a lot of messing around in this pkg.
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
		_, _ = w.Write(s.Suffix)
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
		dest = append(dest, s.Suffix...)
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

// ExtractSeqs extracts the prefix and suffix bytes for the terminal color
// sequence produced by c. The prefix and suffix are extracted even if c is
// disabled, e.g. via [color.Color.DisableColor]. If c is nil, or if there's no
// color sequence, the zero value is returned.
func ExtractSeqs(c *color.Color) Seqs {
	var seqs Seqs

	if c == nil {
		return seqs
	}

	// Dirty hack ahead: print a space using c, then grab the bytes printed before
	// and after the space, and those are the bytes we need for the prefix and
	// suffix. There's got to be a better way to do this.

	// Make a copy because the pkg-level color.NoColor could be false.
	c2 := *c
	c2.EnableColor()

	b := []byte(c2.Sprint(" "))
	i := bytes.IndexByte(b, ' ')
	if i <= 0 {
		// Shouldn't be possible.
		return seqs
	}
	// i > 0 here, so prefix is guaranteed non-empty.
	seqs.Prefix = b[:i]
	seqs.Suffix = b[i+1:]
	return seqs
}

// Clone returns an independent copy of c, or nil if c is nil. The copy has its
// own SGR attributes, so Add on either color does not affect the other. It
// keeps c's per-instance color state: enabled, disabled, or unset (following
// the package-level color.NoColor).
//
// fatih/color has no accessors for those fields, so Clone reads them by
// reflection. TestClone fails if a fatih/color release renames them.
func Clone(c *color.Color) *color.Color {
	if c == nil {
		return nil
	}

	// Construct the struct directly rather than calling color.New, which reads
	// NO_COLOR and disables the color when that envar is non-empty.
	c2 := &color.Color{}
	rv := reflect.ValueOf(c).Elem()

	params := rv.FieldByName("params")
	attrs := make([]color.Attribute, params.Len())
	for i := range attrs {
		attrs[i] = color.Attribute(params.Index(i).Int())
	}
	c2.Add(attrs...)

	if noColor := rv.FieldByName("noColor"); !noColor.IsNil() {
		if noColor.Elem().Bool() {
			c2.DisableColor()
		} else {
			c2.EnableColor()
		}
	}

	return c2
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
