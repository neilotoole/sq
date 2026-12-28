//go:build unix && !aix

package files_test

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestFiles_InheritedStdin duplicates a blocking descriptor to reproduce
// a pipe inherited from a shell. An os.Pipe alone is already pollable.
func TestFiles_InheritedStdin(t *testing.T) {
	parent, w, err := os.Pipe()
	require.NoError(t, err)
	defer parent.Close()
	defer w.Close()
	parentFD := parent.Fd()
	fd, err := unix.FcntlInt(parentFD, unix.F_DUPFD_CLOEXEC, 0)
	require.NoError(t, err)
	stdin := os.NewFile(uintptr(fd), "stdin")
	require.ErrorIs(t, stdin.SetReadDeadline(time.Time{}), os.ErrNoDeadline)

	ctx, fs := newTestFiles(t)
	require.NoError(t, fs.AddStdin(ctx, stdin))
	src := &source.Source{Handle: source.StdinHandle, Location: location.Parse(drivertype.None, source.StdinHandle)}
	r, err := fs.NewReader(ctx, src, true)
	require.NoError(t, err)
	interrupt, closeReader := files.IngestReaderCleanup(ctx, r)
	defer closeReader()

	// Keep the writer open until the timeout, even after interrupting Read.
	timer := time.AfterFunc(5*time.Second, func() { _ = w.Close() })
	time.AfterFunc(20*time.Millisecond, interrupt)
	_, err = io.ReadAll(r)
	require.True(t, timer.Stop(), "read waited for EOF")
	require.ErrorIs(t, err, os.ErrClosed)
	closeReader()
	flags, err := unix.FcntlInt(parentFD, unix.F_GETFL, 0)
	require.NoError(t, err)
	require.Zero(t, flags&unix.O_NONBLOCK)
}

// TestFiles_StdinFIFO checks that a read already waiting on a named FIFO
// sees EOF when the last writer closes (Go issue 24164).
func TestFiles_StdinFIFO(t *testing.T) {
	t.Run("named", func(t *testing.T) { testStdinFIFO(t, false) })
	t.Run("unlinked", func(t *testing.T) { testStdinFIFO(t, true) })
}

func testStdinFIFO(t *testing.T, unlink bool) {
	t.Helper()
	path := filepath.Join(tu.TempDir(t), "stdin.fifo")
	require.NoError(t, unix.Mkfifo(path, 0o600))

	// Open without waiting for a writer, then reproduce a blocking
	// descriptor inherited from the shell, with no path in its name.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	require.NoError(t, err)
	if err = unix.SetNonblock(fd, false); err != nil {
		_ = unix.Close(fd)
		t.Fatal(err)
	}
	stdin := os.NewFile(uintptr(fd), "stdin")
	w, err := os.OpenFile(path, os.O_WRONLY, 0)
	require.NoError(t, err)
	defer w.Close()
	if unlink {
		require.NoError(t, os.Remove(path))
	}

	ctx, fs := newTestFiles(t)
	require.NoError(t, fs.AddStdin(ctx, stdin))
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		// Catch kqueue registration even if the writer happens to close
		// before the reader blocks.
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		require.NoError(t, err)
		require.Zero(t, flags&unix.O_NONBLOCK)
	}

	src := &source.Source{Handle: source.StdinHandle, Location: location.Parse(drivertype.None, source.StdinHandle)}
	r, err := fs.NewReader(ctx, src, true)
	require.NoError(t, err)
	interrupt, closeReader := files.IngestReaderCleanup(ctx, r)
	defer closeReader()

	const input = "input"
	_, err = w.WriteString(input)
	require.NoError(t, err)
	buf := make([]byte, len(input))
	_, err = io.ReadFull(r, buf)
	require.NoError(t, err)
	require.Equal(t, input, string(buf))

	// Give the next read time to block before closing the writer.
	timer := time.AfterFunc(5*time.Second, interrupt)
	time.AfterFunc(20*time.Millisecond, func() { _ = w.Close() })
	_, err = r.Read(buf)
	require.True(t, timer.Stop(), "read hung after the last writer closed")
	require.ErrorIs(t, err, io.EOF)
}

// TestFiles_StdinReadDeadline checks that AddStdin preserves a deadline
// on a pipe that the Go poller already manages.
func TestFiles_StdinReadDeadline(t *testing.T) {
	stdin, w, err := os.Pipe()
	require.NoError(t, err)
	_, err = io.WriteString(w, "input")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, stdin.SetReadDeadline(time.Now().Add(-time.Second)))

	ctx, fs := newTestFiles(t)
	require.NoError(t, fs.AddStdin(ctx, stdin))
	src := &source.Source{Handle: source.StdinHandle, Location: location.Parse(drivertype.None, source.StdinHandle)}
	r, err := fs.NewReader(ctx, src, true)
	require.NoError(t, err)
	_, err = readAllAndClose(t, r)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
}
