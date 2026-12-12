package ioz_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/testh/tu"
)

func TestRenameDir_simple(t *testing.T) {
	src := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(src, "f.txt"), []byte("hi"), 0o600))

	dst := filepath.Join(tu.TempDir(t), "newname")
	require.NoError(t, ioz.RenameDir(src, dst))
	require.True(t, ioz.DirExists(dst))
	require.False(t, ioz.DirExists(src))

	got, err := os.ReadFile(filepath.Join(dst, "f.txt"))
	require.NoError(t, err)
	require.Equal(t, "hi", string(got))
}

func TestRenameDir_overExistingDir(t *testing.T) {
	// newpath already exists as a non-empty dir, exercising the staging path.
	src := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(src, "new.txt"), []byte("new"), 0o600))

	dst := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dst, "old.txt"), []byte("old"), 0o600))

	require.NoError(t, ioz.RenameDir(src, dst))

	// dst now holds src's content; the old content is gone.
	require.True(t, ioz.FileAccessible(filepath.Join(dst, "new.txt")))
	require.False(t, ioz.FileAccessible(filepath.Join(dst, "old.txt")))
	require.False(t, ioz.DirExists(src))

	// No staging dir should be left behind. RenameDir stages newpath aside as
	// "<uniq8>_<base(newpath)>" in newpath's parent, so check for that suffix.
	parent := filepath.Dir(dst)
	entries, err := os.ReadDir(parent)
	require.NoError(t, err)
	stagingSuffix := "_" + filepath.Base(dst)
	for _, e := range entries {
		require.NotContains(t, e.Name(), stagingSuffix, "staging dir must be cleaned up")
	}
}

func TestRenameDir_samePathNoOp(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hi"), 0o600))

	// Renaming a dir onto itself is a no-op, matching os.Rename.
	require.NoError(t, ioz.RenameDir(dir, dir))
	require.True(t, ioz.FileAccessible(filepath.Join(dir, "f.txt")))
}

func TestRenameDir_errors(t *testing.T) {
	t.Run("source_not_exist", func(t *testing.T) {
		err := ioz.RenameDir(filepath.Join(tu.TempDir(t), "nope"), filepath.Join(tu.TempDir(t), "dst"))
		require.Error(t, err)
	})

	t.Run("source_not_dir", func(t *testing.T) {
		f := filepath.Join(tu.TempDir(t), "afile")
		require.NoError(t, os.WriteFile(f, []byte("x"), 0o600))
		err := ioz.RenameDir(f, filepath.Join(tu.TempDir(t), "dst"))
		require.Error(t, err)
		require.Contains(t, err.Error(), "not a dir")
	})
}

func TestReadDir(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.txt"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".hidden"), []byte("x"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))

	t.Run("default", func(t *testing.T) {
		paths, err := ioz.ReadDir(dir, false, false, false)
		require.NoError(t, err)
		sort.Strings(paths)
		require.Equal(t, []string{"a.txt", "b.txt", "sub"}, paths)
	})

	t.Run("includeDot", func(t *testing.T) {
		paths, err := ioz.ReadDir(dir, false, false, true)
		require.NoError(t, err)
		require.Contains(t, paths, ".hidden")
	})

	t.Run("markDirs", func(t *testing.T) {
		paths, err := ioz.ReadDir(dir, false, true, false)
		require.NoError(t, err)
		require.Contains(t, paths, "sub/")
	})

	t.Run("includeDirPath", func(t *testing.T) {
		paths, err := ioz.ReadDir(dir, true, false, false)
		require.NoError(t, err)
		for _, p := range paths {
			require.True(t, strings.HasPrefix(p, dir), "path %q should be prefixed with dir", p)
		}
	})

	t.Run("includeDirPath_markDirs_preservesSlash", func(t *testing.T) {
		paths, err := ioz.ReadDir(dir, true, true, false)
		require.NoError(t, err)
		var foundSub bool
		for _, p := range paths {
			if strings.HasSuffix(p, "sub/") {
				foundSub = true
				require.True(t, strings.HasPrefix(p, dir))
			}
		}
		require.True(t, foundSub, "marked dir with full path must retain trailing slash")
	})
}

func TestReadDir_errors(t *testing.T) {
	t.Run("not_exist", func(t *testing.T) {
		_, err := ioz.ReadDir(filepath.Join(tu.TempDir(t), "nope"), false, false, false)
		require.Error(t, err)
	})

	t.Run("not_a_dir", func(t *testing.T) {
		f := filepath.Join(tu.TempDir(t), "afile")
		require.NoError(t, os.WriteFile(f, []byte("x"), 0o600))
		_, err := ioz.ReadDir(f, false, false, false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "not a dir")
	})
}

func TestReadDir_symlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks are unreliable on Windows")
	}
	dir := tu.TempDir(t)
	target := filepath.Join(tu.TempDir(t), "realdir")
	require.NoError(t, os.Mkdir(target, 0o700))

	// A symlink that resolves to a directory.
	require.NoError(t, os.Symlink(target, filepath.Join(dir, "linktodir")))
	// A broken symlink, to exercise the EvalSymlinks error path under markDirs.
	brokenTarget := filepath.Join(tu.TempDir(t), "missing_target_dir")
	require.NoError(t, os.Symlink(brokenTarget, filepath.Join(dir, "broken")))

	t.Run("symlinked_dir_marked", func(t *testing.T) {
		// Drop the broken link so only the good symlink is present.
		d2 := tu.TempDir(t)
		require.NoError(t, os.Symlink(target, filepath.Join(d2, "linktodir")))
		paths, err := ioz.ReadDir(d2, false, true, false)
		require.NoError(t, err)
		require.Contains(t, paths, "linktodir/")
	})

	t.Run("broken_symlink_yields_error_but_continues", func(t *testing.T) {
		paths, err := ioz.ReadDir(dir, false, true, false)
		require.Error(t, err, "broken symlink under markDirs should produce an error")
		// The error must identify the unresolvable target, proving it was
		// accumulated rather than swallowed.
		require.ErrorContains(t, err, "missing_target_dir")
		// The good symlink is still listed despite the broken one's error,
		// proving ReadDir accumulates the error and continues.
		require.Contains(t, paths, "linktodir/")
		require.NotContains(t, paths, "broken", "unresolvable symlink should be omitted from paths")
	})
}

func TestDirExists(t *testing.T) {
	require.True(t, ioz.DirExists(tu.TempDir(t)))
	require.False(t, ioz.DirExists(filepath.Join(tu.TempDir(t), "nope")))

	f := filepath.Join(tu.TempDir(t), "afile")
	require.NoError(t, os.WriteFile(f, []byte("x"), 0o600))
	require.False(t, ioz.DirExists(f), "a regular file is not a dir")
}

func TestRequireDir(t *testing.T) {
	dir := filepath.Join(tu.TempDir(t), "a", "b", "c")
	require.NoError(t, ioz.RequireDir(dir))
	require.True(t, ioz.DirExists(dir))
	// Idempotent.
	require.NoError(t, ioz.RequireDir(dir))
}

func TestDirSize(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), []byte("12345"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "b"), []byte("678"), 0o600))

	size, err := ioz.DirSize(dir)
	require.NoError(t, err)
	require.Equal(t, int64(8), size)
}

func TestDirSize_notExist(t *testing.T) {
	_, err := ioz.DirSize(filepath.Join(tu.TempDir(t), "nope"))
	require.Error(t, err)
}

func TestPrintTree(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))

	buf := &strings.Builder{}
	require.NoError(t, ioz.PrintTree(buf, dir, true, false))
	out := buf.String()
	require.Contains(t, out, "a.txt")
	require.Contains(t, out, "sub")
}

func TestPrintTree_missingLoc(t *testing.T) {
	buf := &strings.Builder{}
	err := ioz.PrintTree(buf, filepath.Join(tu.TempDir(t), "nope"), false, false)
	require.Error(t, err, "an inaccessible loc must return an error, not silent empty output")
}

func TestPruneEmptyDirTree(t *testing.T) {
	t.Run("not_absolute", func(t *testing.T) {
		_, err := ioz.PruneEmptyDirTree(context.Background(), "relative/path")
		require.Error(t, err)
		require.Contains(t, err.Error(), "must be absolute")
	})

	t.Run("collapses_empty_chains_spares_files", func(t *testing.T) {
		root := tu.TempDir(t)
		// root/a            (empty leaf)
		// root/b/c          (b holds only the empty dir c)
		// root/d/file       (d holds a file, spared)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "b", "c"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "d"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, "d", "file"), []byte("x"), 0o600))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 3, count, "a, c, and (now-empty) b should all be pruned")

		require.False(t, ioz.DirExists(filepath.Join(root, "a")))
		require.False(t, ioz.DirExists(filepath.Join(root, "b")), "dir containing only empty dirs must be pruned")
		require.False(t, ioz.DirExists(filepath.Join(root, "b", "c")))
		require.True(t, ioz.DirExists(filepath.Join(root, "d")), "dir with a file must be spared")
		require.True(t, ioz.DirExists(root), "the root itself is never pruned")
	})

	// The root is never pruned, so a file in it doesn't spare its subdirs.
	t.Run("file_in_root", func(t *testing.T) {
		root := tu.TempDir(t)
		// root/file         (spared)
		// root/a            (empty leaf)
		// root/b/c          (b holds only the empty dir c)
		// root/d/file       (d holds a file, spared)
		// root/d/e          (spared with d)
		// root/z            (empty leaf, read after root/file)
		rootFile := filepath.Join(root, "file")
		dFile := filepath.Join(root, "d", "file")
		require.NoError(t, os.WriteFile(rootFile, []byte("x"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "b", "c"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "d", "e"), 0o700))
		require.NoError(t, os.WriteFile(dFile, []byte("x"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "z"), 0o700))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 4, count, "a, c, (now-empty) b, and z should all be pruned")

		require.False(t, ioz.DirExists(filepath.Join(root, "a")))
		require.False(t, ioz.DirExists(filepath.Join(root, "b")))
		require.False(t, ioz.DirExists(filepath.Join(root, "z")), "a dir read after a file in the root is pruned")
		require.True(t, ioz.FileAccessible(rootFile), "a file in the root must be spared")
		require.True(t, ioz.FileAccessible(dFile), "a file below the root must be spared")
		require.True(t, ioz.DirExists(filepath.Join(root, "d", "e")), "a dir with a file spares its subdirs")
	})

	t.Run("symlink_in_root_not_followed", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks are unreliable on Windows")
		}
		root := tu.TempDir(t)
		emptyOutside := filepath.Join(tu.TempDir(t), "real", "empty")
		require.NoError(t, os.MkdirAll(emptyOutside, 0o700))
		link := filepath.Join(root, "link")
		require.NoError(t, os.Symlink(filepath.Dir(emptyOutside), link))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "z"), 0o700))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 2, count, "only a and z are pruned")
		require.False(t, ioz.DirExists(filepath.Join(root, "a")))
		require.False(t, ioz.DirExists(filepath.Join(root, "z")), "a dir read after a symlink in the root is pruned")
		_, err = os.Lstat(link)
		require.NoError(t, err, "the symlink must be spared")
		require.True(t, ioz.DirExists(emptyOutside), "the walk must not follow a symlink in the root")
	})

	// A file created in a dir after the dir was read as empty, such as a
	// lock file that another process now holds, must not be removed.
	t.Run("file_created_after_read", func(t *testing.T) {
		root := tu.TempDir(t)
		leaf := filepath.Join(root, "a", "b")
		require.NoError(t, os.MkdirAll(leaf, 0o700))
		lockFile := filepath.Join(leaf, "pid.lock")

		t.Cleanup(ioz.SetPruneRemoveFn(func(dir string) error {
			if dir == leaf {
				require.NoError(t, os.WriteFile(lockFile, nil, 0o600))
			}
			return os.Remove(dir)
		}))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 0, count)
		require.True(t, ioz.FileAccessible(lockFile), "a file created after the read must survive")
	})

	// A dir that another process removes after it was read is gone, so
	// its parent is pruned, but it isn't counted.
	t.Run("dir_removed_after_read", func(t *testing.T) {
		root := tu.TempDir(t)
		parent := filepath.Join(root, "a")
		leaf := filepath.Join(parent, "b")
		require.NoError(t, os.MkdirAll(leaf, 0o700))

		t.Cleanup(ioz.SetPruneRemoveFn(func(dir string) error {
			if dir == leaf {
				require.NoError(t, os.Remove(dir))
			}
			return os.Remove(dir)
		}))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 1, count, "only the parent is counted")
		require.False(t, ioz.DirExists(parent))
	})

	// A remove that fails because a file was in the dir, which is gone again
	// by the time the failure is checked, is tried once more.
	t.Run("transient_file", func(t *testing.T) {
		root := tu.TempDir(t)
		leaf := filepath.Join(root, "a")
		require.NoError(t, os.MkdirAll(leaf, 0o700))

		var calls int
		t.Cleanup(ioz.SetPruneRemoveFn(func(dir string) error {
			calls++
			if calls == 1 {
				return &os.PathError{Op: "remove", Path: dir, Err: errors.New("directory not empty")}
			}
			return os.Remove(dir)
		}))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 1, count)
		require.Equal(t, 2, calls)
		require.False(t, ioz.DirExists(leaf))
	})

	// A remove that fails because a file was in the dir, where another
	// process then removes the file and the dir before the failure is
	// checked: the dir is gone, so its parent is pruned.
	t.Run("transient_file_then_dir_removed", func(t *testing.T) {
		root := tu.TempDir(t)
		parent := filepath.Join(root, "a")
		leaf := filepath.Join(parent, "b")
		require.NoError(t, os.MkdirAll(leaf, 0o700))

		t.Cleanup(ioz.SetPruneRemoveFn(func(dir string) error {
			if dir == leaf {
				require.NoError(t, os.Remove(dir))
				return &os.PathError{Op: "remove", Path: dir, Err: errors.New("directory not empty")}
			}
			return os.Remove(dir)
		}))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 1, count, "only the parent is counted")
		require.False(t, ioz.DirExists(parent))
	})

	// A dir that another process removes after its parent was read, but
	// before the walk reads it, is gone: it isn't counted, and doesn't stop
	// the walk.
	t.Run("dir_removed_before_read", func(t *testing.T) {
		root := tu.TempDir(t)
		parent := filepath.Join(root, "a", "b")
		first := filepath.Join(parent, "c")
		second := filepath.Join(parent, "d")
		require.NoError(t, os.MkdirAll(first, 0o700))
		require.NoError(t, os.MkdirAll(second, 0o700))

		// The walk reads parent, then prunes c, then reads d. Pruning c
		// removes d too, before the walk reads it.
		t.Cleanup(ioz.SetPruneRemoveFn(func(dir string) error {
			if dir == first {
				require.NoError(t, os.Remove(second))
			}
			return os.Remove(dir)
		}))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Equal(t, 3, count, "c, b and a are counted, d isn't")
		require.False(t, ioz.DirExists(filepath.Join(root, "a")))
	})

	t.Run("empty_root_not_removed", func(t *testing.T) {
		root := tu.TempDir(t)
		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Zero(t, count)
		require.True(t, ioz.DirExists(root))
	})

	t.Run("symlink_to_dir_spares_parent", func(t *testing.T) {
		// countNonDirs treats a symlink (even to a dir) as a non-dir, so a dir
		// whose only entry is a symlink-to-dir must be spared. This pins the
		// invariant the post-order removal relies on.
		if runtime.GOOS == "windows" {
			t.Skip("symlinks are unreliable on Windows")
		}
		root := tu.TempDir(t)
		realDir := filepath.Join(tu.TempDir(t), "real")
		require.NoError(t, os.Mkdir(realDir, 0o700))

		sub := filepath.Join(root, "sub")
		require.NoError(t, os.Mkdir(sub, 0o700))
		require.NoError(t, os.Symlink(realDir, filepath.Join(sub, "link")))

		count, err := ioz.PruneEmptyDirTree(context.Background(), root)
		require.NoError(t, err)
		require.Zero(t, count)
		require.True(t, ioz.DirExists(sub), "dir holding a symlink must not be pruned")
	})

	t.Run("context_cancelled", func(t *testing.T) {
		root := tu.TempDir(t)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o700))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := ioz.PruneEmptyDirTree(ctx, root)
		require.Error(t, err)
	})
}
