package colorz

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Style is a terminal text style: colors and attributes. It is built from a
// [Spec], with its escape sequences computed once. A Style's spec never
// changes; only its enabled state does (see [Style.EnableColor]), so each
// output stream can have color on or off independently.
//
// A Style whose spec is zero writes zero bytes around its text, as does a
// disabled Style. A nil *Style is valid and writes text unstyled.
//
// The method set mirrors the subset of fatih/color's Color that sq uses, so
// call sites read the same. Unlike fatih/color, text is wrapped only when
// non-empty, and each part of the style is turned off with its own reset
// rather than a full reset (see [Spec.Sequences]).
type Style struct {
	prefix   []byte
	suffix   []byte
	spec     Spec
	disabled bool
}

// NewStyle returns a new, enabled Style for spec.
func NewStyle(spec Spec) *Style {
	s := &Style{spec: spec}
	s.prefix, s.suffix = spec.Sequences()
	return s
}

// Plain returns a new Style that applies no styling.
func Plain() *Style {
	return &Style{}
}

// Spec returns the style's spec.
func (s *Style) Spec() Spec {
	if s == nil {
		return Spec{}
	}
	return s.spec
}

// Equal returns true if s and other have the same spec. The enabled state
// is not compared. Two nil styles are equal, and a nil style equals a style
// with a zero spec.
func (s *Style) Equal(other *Style) bool {
	return s.Spec() == other.Spec()
}

// Clone returns a copy of s, including its enabled state. It returns nil if
// s is nil.
func (s *Style) Clone() *Style {
	if s == nil {
		return nil
	}
	s2 := *s
	return &s2
}

// IsEnabled returns true if s is enabled and non-nil. A style with a zero
// spec can be enabled; it still writes no escape sequences.
func (s *Style) IsEnabled() bool {
	return s != nil && !s.disabled
}

// EnableColor enables s.
func (s *Style) EnableColor() {
	if s != nil {
		s.disabled = false
	}
}

// DisableColor disables s: its text is written unstyled.
func (s *Style) DisableColor() {
	if s != nil {
		s.disabled = true
	}
}

// Seqs returns the style's prefix and suffix, or the zero Seqs if s is nil
// or disabled, or its spec is zero. The returned slices must not be
// modified.
func (s *Style) Seqs() Seqs {
	if s == nil || s.disabled || len(s.prefix) == 0 {
		return Seqs{}
	}
	return Seqs{Prefix: slices.Clip(s.prefix), Suffix: slices.Clip(s.suffix)}
}

// RawSeqs is like [Style.Seqs], but ignores whether s is enabled.
func (s *Style) RawSeqs() Seqs {
	if s == nil || len(s.prefix) == 0 {
		return Seqs{}
	}
	return Seqs{Prefix: slices.Clip(s.prefix), Suffix: slices.Clip(s.suffix)}
}

// HasEffect returns true if s writes escape sequences: it is non-nil,
// enabled, and its spec is non-zero.
func (s *Style) HasEffect() bool {
	return len(s.Seqs().Prefix) > 0
}

// wrap returns str wrapped in the style's sequences. Empty str, a disabled
// style, or a zero spec return str unchanged. If str itself contains an
// escape sequence (data with embedded ANSI codes, or a nested style), it's
// closed with a full reset, so the content can't leak styling into the rest
// of the output.
func (s *Style) wrap(str string) string {
	if str == "" || !s.HasEffect() {
		return str
	}
	suffix := s.suffix
	if strings.IndexByte(str, esc) >= 0 {
		suffix = fullReset
	}
	var sb strings.Builder
	sb.Grow(len(s.prefix) + len(str) + len(suffix))
	sb.Write(s.prefix)
	sb.WriteString(str)
	sb.Write(suffix)
	return sb.String()
}

// esc is the escape byte that starts an ANSI escape sequence.
const esc = 0x1b

// fullReset is SGR 0, which turns off every attribute and color.
var fullReset = []byte("\x1b[0m")

// closing returns the suffix to write after content p: suffix, or a full
// reset if p contains an escape sequence (see Style.wrap).
func closing(suffix, p []byte) []byte {
	if len(suffix) > 0 && bytes.IndexByte(p, esc) >= 0 {
		return fullReset
	}
	return suffix
}

// Sprint is like [fmt.Sprint], with the result styled.
func (s *Style) Sprint(a ...any) string {
	return s.wrap(fmt.Sprint(a...))
}

// Sprintf is like [fmt.Sprintf], with the result styled.
func (s *Style) Sprintf(format string, a ...any) string {
	return s.wrap(fmt.Sprintf(format, a...))
}

// Sprintln is like [fmt.Sprintln], with the result styled. The trailing
// newline is written after the style's suffix.
func (s *Style) Sprintln(a ...any) string {
	return s.wrap(sprintln(a...)) + "\n"
}

// Fprint is like [fmt.Fprint], with the output styled.
func (s *Style) Fprint(w io.Writer, a ...any) (n int, err error) {
	n, err = io.WriteString(w, s.Sprint(a...))
	return n, errz.Err(err)
}

// Fprintf is like [fmt.Fprintf], with the output styled.
func (s *Style) Fprintf(w io.Writer, format string, a ...any) (n int, err error) {
	n, err = io.WriteString(w, s.Sprintf(format, a...))
	return n, errz.Err(err)
}

// Fprintln is like [fmt.Fprintln], with the output styled. The trailing
// newline is written after the style's suffix.
func (s *Style) Fprintln(w io.Writer, a ...any) (n int, err error) {
	n, err = io.WriteString(w, s.Sprintln(a...))
	return n, errz.Err(err)
}

// SprintFunc returns a function that behaves like [Style.Sprint].
func (s *Style) SprintFunc() func(a ...any) string {
	return s.Sprint
}

// FprintFunc returns a function that behaves like [Style.Fprint], without
// the return values.
func (s *Style) FprintFunc() func(w io.Writer, a ...any) {
	return func(w io.Writer, a ...any) {
		_, _ = s.Fprint(w, a...)
	}
}

// sprintln is fmt.Sprintln without the trailing newline.
func sprintln(a ...any) string {
	return strings.TrimSuffix(fmt.Sprintln(a...), "\n")
}
