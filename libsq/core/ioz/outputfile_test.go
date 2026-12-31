package ioz_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/testh/tu"
)

func requireContent(t *testing.T, fpath, want string) {
	t.Helper()
	got, err := os.ReadFile(fpath)
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

func requireDirLen(t *testing.T, dir string, want int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, want)
}

func TestOutputFile(t *testing.T) {
	t.Parallel()
	dir := tu.TempDir(t)
	fpath := filepath.Join(dir, "out")

	write := func(ctx context.Context, s string) *ioz.OutputFile {
		o, err := ioz.NewOutputFile(ctx, fpath)
		require.NoError(t, err)
		_, err = o.File.WriteString(s)
		require.NoError(t, err)
		return o
	}

	write(t.Context(), "discarded").Discard()
	requireDirLen(t, dir, 0)

	o := write(t.Context(), "one")
	require.NoFileExists(t, fpath)
	require.NoError(t, o.Commit(t.Context()))
	o.Discard() // Does nothing.
	requireContent(t, fpath, "one")

	o = write(t.Context(), "two")
	requireContent(t, fpath, "one")
	require.NoError(t, o.Commit(t.Context()))
	requireContent(t, fpath, "two")

	// The error from closing the file is returned.
	o = write(t.Context(), "three")
	require.NoError(t, o.File.Close())
	require.ErrorIs(t, o.Commit(t.Context()), os.ErrClosed)
	requireContent(t, fpath, "two")

	ctx, cancel := context.WithCancel(t.Context())
	o = write(ctx, "four")
	cancel()
	require.ErrorIs(t, o.Commit(ctx), context.Canceled)
	requireContent(t, fpath, "two")
	requireDirLen(t, dir, 1)
}

func TestOutputFile_Symlink(t *testing.T) {
	t.Parallel()
	for _, exists := range []bool{true, false} {
		dir := tu.TempDir(t)
		require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
		target := filepath.Join(dir, "sub", "target")
		if exists {
			require.NoError(t, os.WriteFile(target, []byte("old"), 0o600))
		}
		link, link2 := filepath.Join(dir, "link"), filepath.Join(dir, "link2")
		if err := os.Symlink(filepath.Join("sub", "target"), link); err != nil {
			t.Skipf("can't create symlink: %v", err)
		}
		require.NoError(t, os.Symlink(link, link2))

		o, err := ioz.NewOutputFile(t.Context(), link2)
		require.NoError(t, err)
		_, err = o.File.WriteString("new")
		require.NoError(t, err)
		require.NoError(t, o.Commit(t.Context()))
		requireContent(t, target, "new")
		for _, l := range []string{link, link2} {
			fi, err := os.Lstat(l)
			require.NoError(t, err)
			require.NotZero(t, fi.Mode()&os.ModeSymlink)
		}
	}
}

// TestReplaceablePath_RootedSymlink verifies that on Windows, a link to a path
// with no drive letter is resolved on the link's own drive.
func TestReplaceablePath_RootedSymlink(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(tu.TempDir(t))
	require.NoError(t, err)
	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	link := filepath.Join(dir, "link")
	if err = os.Symlink(target[len(filepath.VolumeName(target)):], link); err != nil {
		t.Skipf("can't create symlink: %v", err)
	}
	got, ok := ioz.ReplaceablePath(link)
	require.True(t, ok)
	require.Equal(t, target, got)
}

func TestOutputFile_Perms(t *testing.T) {
	t.Parallel()
	tu.SkipWindows(t, "Unix permissions")
	dir := tu.TempDir(t)

	for _, perm := range []os.FileMode{0o600, 0o666, 0o755} {
		fpath := filepath.Join(dir, "existing")
		require.NoError(t, os.WriteFile(fpath, nil, 0o600))
		require.NoError(t, os.Chmod(fpath, perm))
		o, err := ioz.NewOutputFile(t.Context(), fpath)
		require.NoError(t, err)
		require.NoError(t, o.Commit(t.Context()))
		require.Equal(t, perm, tu.MustStat(t, fpath).Mode().Perm())
	}

	// A new file gets the same permissions as with os.Create.
	f, err := os.Create(filepath.Join(dir, "created"))
	require.NoError(t, err)
	require.NoError(t, f.Close())
	fpath := filepath.Join(dir, "new")
	o, err := ioz.NewOutputFile(t.Context(), fpath)
	require.NoError(t, err)
	require.NoError(t, o.Commit(t.Context()))
	require.Equal(t, tu.MustStat(t, f.Name()).Mode(), tu.MustStat(t, fpath).Mode())

	if os.Geteuid() != 0 {
		// A read-only file isn't replaced.
		require.NoError(t, os.Chmod(fpath, 0o400))
		_, err = ioz.NewOutputFile(t.Context(), fpath)
		require.ErrorIs(t, err, os.ErrPermission)
	}
}

func TestOutputFile_RemovedWhenCanceled(t *testing.T) {
	t.Parallel()
	tu.SkipWindows(t, "Windows can't remove an open file")
	dir := tu.TempDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	o, err := ioz.NewOutputFile(ctx, filepath.Join(dir, "out"))
	require.NoError(t, err)
	defer o.Discard()
	requireDirLen(t, dir, 1)
	cancel()
	require.Eventually(t, func() bool {
		entries, err := os.ReadDir(dir)
		return err == nil && len(entries) == 0
	}, 10*time.Second, 5*time.Millisecond)
}

// TestOutputFile_AlreadyCanceled verifies that opening the file doesn't race with
// removing it.
func TestOutputFile_AlreadyCanceled(t *testing.T) {
	t.Parallel()
	dir := tu.TempDir(t)
	fpath := filepath.Join(dir, "out")
	require.NoError(t, os.WriteFile(fpath, []byte("old"), 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 200 {
		o, err := ioz.NewOutputFile(ctx, fpath)
		require.NoError(t, err)
		require.ErrorIs(t, o.Commit(ctx), context.Canceled)
	}
	requireContent(t, fpath, "old")
	requireDirLen(t, dir, 1)
}

func TestReplaceablePath_NotRegular(t *testing.T) {
	t.Parallel()
	_, ok := ioz.ReplaceablePath(tu.TempDir(t))
	require.False(t, ok, "dir")
	_, ok = ioz.ReplaceablePath(os.DevNull)
	require.False(t, ok, "null device")

	tu.SkipWindows(t, "Windows has no /dev")
	link := filepath.Join(tu.TempDir(t), "link")
	require.NoError(t, os.Symlink("/dev/stdout", link))
	for _, fpath := range []string{"/dev/stdout", "/dev/fd/1", link} {
		_, ok = ioz.ReplaceablePath(fpath)
		require.False(t, ok, fpath)
	}
}
