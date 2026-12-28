package secret

import (
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// Writer returns a writer that scrubs text and writes it to w. It writes at once,
// except for text at the end that can be the start of a secret. That's written with
// the next text, or by Close. All in all, it writes what Scrub returns for all of the
// text. It doesn't close w.
//
// Values can be added to s while the writer is in use, but the writer itself isn't
// safe for concurrent use. Text that w fails to write isn't written again.
func (s *Scrubber) Writer(w io.Writer) io.WriteCloser {
	return &scrubWriter{scrub: s, w: w}
}

var _ io.WriteCloser = (*scrubWriter)(nil)

// scrubWriter implements [Scrubber.Writer].
type scrubWriter struct {
	w     io.Writer
	scrub *Scrubber

	// buf is the end of the text so far. The first done bytes are dealt with, and
	// are kept because a match can depend on them. The rest is held.
	buf  []byte
	done int

	// maskDue is true if buf[:done] ends with a match whose mask isn't written yet.
	// The match can still be merged with the next one.
	maskDue bool
}

// Write implements [io.Writer].
func (w *scrubWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	text := string(w.buf)
	spans := w.scrub.spans(text)
	hold, longest := w.scrub.holdFrom(text, w.done)
	out := w.advance(text, spans, hold)

	// Keep enough for a match that starts in buf[:done] and goes on after it, and for
	// the text that isWholeWord looks at before that match.
	drop := max(0, w.done-longest-maxEscapeLen)
	w.buf = slices.Delete(w.buf, 0, drop)
	w.done -= drop

	if err := w.write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close implements [io.Closer]. It writes the text that's held.
func (w *scrubWriter) Close() error {
	text := string(w.buf)
	out := w.advance(text, w.scrub.spans(text), len(text))
	if w.maskDue {
		out += stringz.Redacted
		w.maskDue = false
	}
	return w.write(out)
}

func (w *scrubWriter) write(s string) error {
	if s == "" {
		return nil
	}
	n, err := io.WriteString(w.w, s)
	if err == nil && n < len(s) {
		return errz.Err(io.ErrShortWrite)
	}
	return err
}

// advance moves w.done to end, and returns what to write for the text in between.
// Arg text is w.buf, and spans has its matches.
func (w *scrubWriter) advance(text string, spans []span, end int) string {
	var sb strings.Builder
	writeText := func(to int) {
		if to <= w.done {
			return
		}
		if w.maskDue {
			sb.WriteString(stringz.Redacted)
			w.maskDue = false
		}
		sb.WriteString(text[w.done:to])
		w.done = to
	}

	for _, sp := range spans {
		if sp.start >= end {
			break
		}
		if sp.end <= w.done {
			continue
		}
		writeText(sp.start)
		w.maskDue = true
		w.done = min(sp.end, end)
	}
	writeText(end)
	return sb.String()
}

// holdFrom returns the first index in text, at or after start, from which the rest of
// text can be the start of a match, or all of one. An incomplete character at the end
// of text counts as not there yet. If there's nothing to hold, it returns len(text).
// It also returns the length of the longest form.
func (s *Scrubber) holdFrom(text string, start int) (hold, longest int) {
	if s == nil {
		return len(text), 0
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.forms) == 0 {
		return len(text), 0
	}

	text = trimPartialRune(text)
	hold = max(start, len(text))
	for form, wordOnly := range s.forms {
		longest = max(longest, len(form))
		for i := max(start, len(text)-len(form)); i < hold; i++ {
			if !strings.HasPrefix(form, text[i:]) {
				continue
			}
			// If the text before i rules out a whole word, no later text can change that.
			before := text[max(0, i-maxEscapeLen):i]
			if !wordOnly || isWholeWord(before+form, len(before), len(before)+len(form)) {
				hold = i
			}
		}
	}
	return hold, longest
}

// trimPartialRune returns s without the UTF-8 character at its end, if only part of
// that character is there.
func trimPartialRune(s string) string {
	for i := len(s) - 1; i >= 0 && i > len(s)-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i]
			}
			break
		}
	}
	return s
}
