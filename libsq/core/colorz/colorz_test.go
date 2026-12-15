package colorz

import (
	"bytes"
	"errors"
	"testing"

	"github.com/fatih/color"
	"github.com/stretchr/testify/require"
)

func TestPrinter(t *testing.T) {
	t.Parallel()

	c := color.New(color.FgBlue)
	c.EnableColor()

	var (
		p   = NewPrinter(c)
		buf = &bytes.Buffer{}
		n   int
		err error
	)

	n, err = p.Fragment(buf, []byte("hello"))
	require.NoError(t, err)
	require.Equal(t, 14, n)
	require.Equal(t, "\x1b[34mhello\x1b[0m", buf.String())

	n, err = p.Fragment(buf, []byte("world"))
	require.NoError(t, err)
	require.Equal(t, 14, n)
	require.Equal(t, "\x1b[34mhello\x1b[0m\x1b[34mworld\x1b[0m", buf.String())

	buf.Reset()
	n, err = p.Line(buf, []byte("single line"))
	require.NoError(t, err)
	require.Equal(t, 21, n)
	require.Equal(t, "\x1b[34msingle line\x1b[0m\n", buf.String())

	buf.Reset()
	n, err = p.Block(buf, []byte("Hello,\nworld!"))
	require.NoError(t, err)
	require.Equal(t, 31, n)
	require.Equal(t, "\x1b[34mHello,\x1b[0m\n\x1b[34mworld!\x1b[0m", buf.String())
}

func TestHasEffect(t *testing.T) {
	// Neutralize ambient NO_COLOR / FORCE_COLOR: color.New captures NO_COLOR
	// into the instance, which would defeat the color.NoColor override below
	// and make the test environment-dependent.
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")

	c := color.New(color.FgBlue)
	c.EnableColor()
	got := HasEffect(c)
	require.True(t, got)

	c.DisableColor()
	got = HasEffect(c)
	require.False(t, got)

	c.EnableColor()
	got = HasEffect(c)
	require.True(t, got)

	got = HasEffect(nil)
	require.False(t, got)

	previous := color.NoColor
	t.Cleanup(func() {
		color.NoColor = previous
	})

	color.NoColor = true
	c = color.New(color.FgBlue)
	got = HasEffect(c)
	require.False(t, got)

	color.NoColor = false
	c = color.New(color.FgBlue)
	got = HasEffect(c)
	require.True(t, got)
}

// TestClone verifies that Clone returns an independent copy preserving SGR
// attributes and per-instance color state without consulting NO_COLOR or
// sharing slice backing arrays.
//
// This test writes color.NoColor and calls t.Setenv, so it must not run in
// parallel.
func TestClone(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")

	prevNoColor := color.NoColor
	t.Cleanup(func() { color.NoColor = prevNoColor })

	require.Nil(t, Clone(nil))

	t.Run("attributes", func(t *testing.T) {
		cases := []struct {
			name  string
			color *color.Color
		}{
			{name: "empty", color: color.New()},
			{name: "single", color: color.New(color.FgBlue)},
			{name: "multi", color: color.New(color.FgRed, color.Bold, color.Underline)},
			{name: "rgb_fg", color: color.RGB(12, 34, 56)},
			{name: "rgb_bg", color: color.BgRGB(78, 90, 12)},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tc.color.EnableColor()
				got := Clone(tc.color)
				require.NotNil(t, got)
				require.NotSame(t, tc.color, got)
				require.True(t, tc.color.Equals(got))
				require.Equal(t, tc.color.Sprint("hello"), got.Sprint("hello"))
			})
		}
	})

	t.Run("state_enabled", func(t *testing.T) {
		color.NoColor = true
		orig := color.New(color.FgBlue)
		orig.EnableColor()

		cloned := Clone(orig)
		require.True(t, HasEffect(cloned))
		require.Equal(t, orig.Sprint("x"), cloned.Sprint("x"))

		cloned.DisableColor()
		require.False(t, HasEffect(cloned))
		require.True(t, HasEffect(orig))
	})

	t.Run("state_disabled", func(t *testing.T) {
		color.NoColor = false
		orig := color.New(color.FgBlue)
		orig.DisableColor()

		cloned := Clone(orig)
		require.False(t, HasEffect(cloned))
		require.Equal(t, "x", cloned.Sprint("x"))

		cloned.EnableColor()
		require.True(t, HasEffect(cloned))
		require.False(t, HasEffect(orig))
	})

	t.Run("state_unset_follows_global_and_ignores_env", func(t *testing.T) {
		// Create orig while NO_COLOR is empty so its noColor pointer stays nil.
		t.Setenv("NO_COLOR", "")
		orig := color.New(color.FgBlue)

		// Set NO_COLOR before cloning; Clone must not call color.New or bake
		// NO_COLOR into the clone.
		t.Setenv("NO_COLOR", "1")
		cloned := Clone(orig)
		require.NotSame(t, orig, cloned)
		require.True(t, orig.Equals(cloned))

		color.NoColor = false
		require.True(t, HasEffect(cloned))
		require.Equal(t, "\x1b[34mx\x1b[0m", cloned.Sprint("x"))

		color.NoColor = true
		require.False(t, HasEffect(cloned))
		require.Equal(t, "x", cloned.Sprint("x"))

		// Changing cloned must not alter orig's nil noColor state.
		cloned.DisableColor()
		color.NoColor = false
		require.True(t, HasEffect(orig))
		require.False(t, HasEffect(cloned))
	})

	t.Run("slice_backing_array_independence", func(t *testing.T) {
		// Grow params via Add so cap > len (len=3, cap=4).
		orig := color.New(color.FgBlue)
		orig.EnableColor()
		orig.Add(color.Bold)
		orig.Add(color.Underline)

		origOut := orig.Sprint("x")
		cloned := Clone(orig)
		require.True(t, orig.Equals(cloned))

		// Mutating clone must not affect orig.
		cloned.Add(color.Faint)
		require.Equal(t, origOut, orig.Sprint("x"))
		require.NotEqual(t, origOut, cloned.Sprint("x"))
		require.False(t, orig.Equals(cloned))

		// Mutating orig must not affect a separate clone.
		cloned2 := Clone(orig)
		cloned2Out := cloned2.Sprint("x")
		orig.Add(color.Italic)
		require.Equal(t, cloned2Out, cloned2.Sprint("x"))
		require.False(t, orig.Equals(cloned2))
	})
}

// failAfterWriter accepts n bytes, then fails every write with err.
type failAfterWriter struct {
	buf bytes.Buffer
	n   int
	err error
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.n {
		return 0, w.err
	}
	return w.buf.Write(p)
}

func TestNewStripWriter(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := NewStripWriter(buf)
	n, err := w.Write([]byte("\x1b[34mblue\x1b[0m plain"))
	require.NoError(t, err)
	require.Equal(t, len("\x1b[34mblue\x1b[0m plain"), n)
	require.Equal(t, "blue plain", buf.String())

	// The error from the destination is returned, and keeps being returned.
	wantErr := errors.New("broken pipe")
	dest := &failAfterWriter{n: 4, err: wantErr}
	w = NewStripWriter(dest)
	_, err = w.Write([]byte("\x1b[34mblue\x1b[0m"))
	require.NoError(t, err)
	for _, s := range []string{"no escapes", "\x1b[34mescaped"} {
		n, err = w.Write([]byte(s))
		require.ErrorIs(t, err, wantErr)
		require.Zero(t, n)
	}
	require.Equal(t, "blue", dest.buf.String())
}
