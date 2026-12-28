package secret_test

import (
	"bytes"
	"errors"
	"io"
	rand "math/rand/v2"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
)

func TestScrubber_Writer(t *testing.T) {
	s := &secret.Scrubber{}
	s.Add("hunter2pass")
	var b bytes.Buffer
	w := s.Writer(&b)
	for _, step := range []struct{ in, out string }{
		{"Password for user alice: ", "Password for user alice: "}, // shows before there's an answer
		{"a hunter2", "Password for user alice: a "},
		{"pass b\nlast ", "Password for user alice: a xxxxx b\nlast "},
		{"hunter2pass", "Password for user alice: a xxxxx b\nlast "},
	} {
		n, err := io.WriteString(w, step.in)
		require.NoError(t, err)
		require.Equal(t, len(step.in), n)
		require.Equal(t, step.out, b.String())
	}
	require.NoError(t, w.Close())
	require.Equal(t, "Password for user alice: a xxxxx b\nlast xxxxx", b.String())
}

// TestScrubber_Writer_Holds checks which text is held back at the end of a write.
func TestScrubber_Writer_Holds(t *testing.T) {
	testCases := []struct {
		name              string
		scrubber          *secret.Scrubber
		values            []string
		in                []string
		wantNow, wantDone string // before and after Close
	}{
		{name: "nil", in: []string{"hunter2pass caf\xc3"}, wantNow: "hunter2pass caf\xc3"},
		{
			name: "no_values", scrubber: &secret.Scrubber{},
			in: []string{"hunter2pass caf\xc3"}, wantNow: "hunter2pass caf\xc3",
		},
		{
			name: "other_form", scrubber: &secret.Scrubber{}, values: []string{"p@ssw0rd"},
			in: []string{"bad p%40ss"}, wantNow: "bad ", wantDone: "bad p%40ss",
		},
		{
			name: "short_value", scrubber: &secret.Scrubber{}, values: []string{"word"},
			in: []string{"a word"}, wantNow: "a ", wantDone: "a xxxxx",
		},
		{
			// It's in a longer word, so it isn't the start of a match.
			name: "short_value_in_word", scrubber: &secret.Scrubber{}, values: []string{"word"},
			in: []string{"password"}, wantNow: "password",
		},
		{
			name: "short_value_after_escape", scrubber: &secret.Scrubber{}, values: []string{"word"},
			in: []string{`\nwo`}, wantNow: `\n`, wantDone: `\nwo`,
		},
		{
			// The next byte decides whether "caf" is a whole word.
			name: "part_of_character", scrubber: &secret.Scrubber{}, values: []string{"caf"},
			in: []string{"a caf\xc3"}, wantNow: "a ", wantDone: "a xxxxx\xc3",
		},
		{
			name: "rest_of_character", scrubber: &secret.Scrubber{}, values: []string{"caf"},
			in: []string{"a caf\xc3", "\xa9"}, wantNow: "a café",
		},
		{
			// U+1D400 is a letter, and has four bytes.
			name: "rest_of_wide_character", scrubber: &secret.Scrubber{}, values: []string{"caf"},
			in: []string{"a caf\xf0\x9d\x90", "\x80"}, wantNow: "a caf\U0001d400",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.scrubber.Add(tc.values...)
			var b bytes.Buffer
			w := tc.scrubber.Writer(&b)
			for _, in := range tc.in {
				_, err := io.WriteString(w, in)
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantNow, b.String())
			require.NoError(t, w.Close())
			if tc.wantDone == "" {
				tc.wantDone = tc.wantNow
			}
			require.Equal(t, tc.wantDone, b.String())
			require.NoError(t, w.Close())
			require.Equal(t, tc.wantDone, b.String(), "closing twice writes nothing more")
		})
	}
}

// TestScrubber_Writer_SameAsScrub checks that the output is what Scrub returns for
// all of the text, however the text is split.
func TestScrubber_Writer_SameAsScrub(t *testing.T) {
	requireSame := func(t *testing.T, r *rand.Rand, text string, values ...string) {
		t.Helper()
		s := &secret.Scrubber{}
		s.Add(values...)
		var b bytes.Buffer
		w := s.Writer(&b)
		for rest := text; rest != ""; {
			n := 1 + r.IntN(min(len(rest), 6))
			_, err := io.WriteString(w, rest[:n])
			require.NoError(t, err)
			rest = rest[n:]
		}
		require.NoError(t, w.Close())
		require.Equal(t, s.Scrub(text), b.String(), "values %q in %q", values, text)
	}

	r := rand.New(rand.NewPCG(1, 2))

	t.Run("random", func(t *testing.T) {
		pieces := []string{
			"a", "b", "ab", "abcabcab", "é", "%3D", `\n`, " ", "\n", "hunter2pass", "hun", "ter2pass", "xxxxx", "\xff",
		}
		join := func(n int) string {
			var sb strings.Builder
			for range n {
				sb.WriteString(pieces[r.IntN(len(pieces))])
			}
			return sb.String()
		}
		for range 20_000 {
			values := make([]string, r.IntN(4))
			for i := range values {
				values[i] = join(1 + r.IntN(4))
			}
			requireSame(t, r, join(1+r.IntN(20)), values...)
		}
	})

	// The value is short, and its URL-encoded form is long and overlaps itself. It
	// isn't a match here, because of the "x" more than ten bytes back.
	t.Run("long_form_in_word", func(t *testing.T) {
		for range 100 {
			requireSame(t, r, "xa%C3%A9%3Da%C3%A9%3Da% ", "aé=aé=a")
		}
	})
}

// TestScrubber_Writer_Bounded checks that a run of matches with no end doesn't make
// each write cost more than the one before.
func TestScrubber_Writer_Bounded(t *testing.T) {
	s := &secret.Scrubber{}
	s.Add("aaaaaaaa")
	var b bytes.Buffer
	w := s.Writer(&b)

	// alloc returns the bytes allocated by 1,000 writes.
	alloc := func() uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range 1000 {
			_, err := io.WriteString(w, "a")
			require.NoError(t, err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	first := alloc()
	for range 20 {
		alloc()
	}
	require.Less(t, alloc(), 3*first)

	_, err := io.WriteString(w, " b")
	require.NoError(t, err)
	require.Equal(t, "xxxxx b", b.String())
}

// TestScrubber_Writer_Add checks that a value can be added while the writer is in use.
func TestScrubber_Writer_Add(t *testing.T) {
	s := &secret.Scrubber{}
	var b bytes.Buffer
	w := s.Writer(&b)
	for _, step := range []struct{ add, in, out string }{
		{"", "hunter2pass ", "hunter2pass "},
		{"hunter2pass", "hunter2pass ", "xxxxx "},
		// Part of the value is already written.
		{"", "correcthorse", "correcthorse"},
		{"correcthorsebattery", "battery ", "xxxxx "},
	} {
		b.Reset()
		s.Add(step.add)
		_, err := io.WriteString(w, step.in)
		require.NoError(t, err)
		require.Equal(t, step.out, b.String())
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 1000 {
			s.Add(strings.Repeat("z", 8+i%50))
		}
	}()
	b.Reset()
	for range 1000 {
		_, err := io.WriteString(w, "hunter2pass ")
		require.NoError(t, err)
	}
	<-done
	require.NoError(t, w.Close())
	require.Equal(t, strings.Repeat("xxxxx ", 1000), b.String())
}

// failWriter fails each write while err is non-nil.
type failWriter struct {
	err error
	got bytes.Buffer
}

func (w *failWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	return w.got.Write(p)
}

func TestScrubber_Writer_Error(t *testing.T) {
	s := &secret.Scrubber{}
	s.Add("hunter2pass")
	fw := &failWriter{err: errors.New("disk full")}
	w := s.Writer(fw)

	n, err := io.WriteString(w, "a hunter2")
	require.ErrorIs(t, err, fw.err)
	require.Zero(t, n)
	require.ErrorIs(t, w.Close(), fw.err)

	// What failed isn't written again.
	fw.err = nil
	_, err = io.WriteString(w, " b hunter2")
	require.NoError(t, err)
	require.Equal(t, " b ", fw.got.String())
	require.NoError(t, w.Close())
	require.Equal(t, " b hunter2", fw.got.String())
}

// shortWriter writes all but the last byte, and returns no error.
type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestScrubber_Writer_ShortWrite(t *testing.T) {
	s := &secret.Scrubber{}
	s.Add("hunter2pass")
	w := s.Writer(shortWriter{})

	n, err := io.WriteString(w, "a hunter2")
	require.ErrorIs(t, err, io.ErrShortWrite)
	require.Zero(t, n)
	require.ErrorIs(t, w.Close(), io.ErrShortWrite)
}
