package colorz

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrinter(t *testing.T) {
	t.Parallel()

	c := NewStyle(Spec{Fg: Color{Kind: ColorANSI, N: 4}})

	var (
		p   = NewPrinter(c)
		buf = &bytes.Buffer{}
		n   int
		err error
	)

	n, err = p.Fragment(buf, []byte("hello"))
	require.NoError(t, err)
	require.Equal(t, 15, n)
	require.Equal(t, "\x1b[34mhello\x1b[39m", buf.String())

	n, err = p.Fragment(buf, []byte("world"))
	require.NoError(t, err)
	require.Equal(t, 15, n)
	require.Equal(t, "\x1b[34mhello\x1b[39m\x1b[34mworld\x1b[39m", buf.String())

	buf.Reset()
	n, err = p.Line(buf, []byte("single line"))
	require.NoError(t, err)
	require.Equal(t, 22, n)
	require.Equal(t, "\x1b[34msingle line\x1b[39m\n", buf.String())

	buf.Reset()
	n, err = p.Block(buf, []byte("Hello,\nworld!"))
	require.NoError(t, err)
	require.Equal(t, 33, n)
	require.Equal(t, "\x1b[34mHello,\x1b[39m\n\x1b[34mworld!\x1b[39m", buf.String())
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
