package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// newInternalFiles constructs a *Files for white-box tests.
func newInternalFiles(t *testing.T) *Files {
	t.Helper()
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	lockFn := func(context.Context) (unlock func(), err error) {
		return func() {}, nil
	}
	fs, err := New(ctx, nil, lockfile.LockFunc(lockFn), tu.TempDir(t), tu.TempDir(t))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })
	return fs
}

// TestFiles_filepath covers the file, SQL, and stdin branches of the
// unexported filepath method.
func TestFiles_filepath(t *testing.T) {
	fs := newInternalFiles(t)

	t.Run("file", func(t *testing.T) {
		src := &source.Source{Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}
		fp, err := fs.filepath(src)
		require.NoError(t, err)
		require.Equal(t, "/tmp/a.csv", fp)
	})

	t.Run("sql", func(t *testing.T) {
		src := &source.Source{
			Handle: "@pg", Type: drivertype.Pg, Location: location.Parse(drivertype.Pg, "postgres://u:p@localhost/db"),
		}
		_, err := fs.filepath(src)
		require.Error(t, err)
	})

	t.Run("stdin", func(t *testing.T) {
		src := &source.Source{Handle: source.StdinHandle, Location: location.Parse(drivertype.None, source.StdinHandle)}
		_, err := fs.filepath(src)
		require.Error(t, err)
	})
}

// TestFiles_sourceHash_Nil verifies sourceHash(nil) returns "".
func TestFiles_sourceHash_Nil(t *testing.T) {
	fs := newInternalFiles(t)
	require.Empty(t, fs.sourceHash(nil))
}

// TestFiles_WriteIngestChecksum_FilepathError covers the early error return of
// WriteIngestChecksum when fs.filepath fails (a SQL source has no filepath).
func TestFiles_WriteIngestChecksum_FilepathError(t *testing.T) {
	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	sqlSrc := &source.Source{
		Handle: "@pg", Type: drivertype.Pg, Location: location.Parse(drivertype.Pg, "postgres://u:p@localhost/db"),
	}
	backingSrc := &source.Source{
		Handle: "@pg_cached", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, ""),
	}
	err := fs.WriteIngestChecksum(ctx, sqlSrc, backingSrc)
	require.Error(t, err, "SQL source has no filepath -> error")
}

// TestDriverFromFileExt verifies that the extensions of sq's own file formats
// resolve to a driver type without consulting the OS MIME table. Windows
// reads MIME types from the registry, which may have no entry for .tsv, and
// content sniffing cannot identify a small TSV file.
func TestDriverFromFileExt(t *testing.T) {
	testCases := []struct {
		ext      string
		wantType drivertype.Type
		wantOK   bool
	}{
		{ext: ".csv", wantType: drivertype.CSV, wantOK: true},
		{ext: ".CSV", wantType: drivertype.CSV, wantOK: true},
		{ext: ".tsv", wantType: drivertype.TSV, wantOK: true},
		{ext: ".Tsv", wantType: drivertype.TSV, wantOK: true},
		{ext: ".xlsx", wantType: drivertype.XLSX, wantOK: true},
		{ext: ".duckdb", wantType: drivertype.DuckDB, wantOK: true},
		{ext: ".ddb", wantType: drivertype.DuckDB, wantOK: true},
		{ext: ".json", wantType: drivertype.None, wantOK: false},
		{ext: ".xls", wantType: drivertype.None, wantOK: false},
		{ext: "", wantType: drivertype.None, wantOK: false},
	}

	for _, tc := range testCases {
		t.Run(tc.ext, func(t *testing.T) {
			gotType, gotOK := driverFromFileExt(tc.ext)
			require.Equal(t, tc.wantOK, gotOK)
			require.Equal(t, tc.wantType, gotType)
		})
	}
}

// TestFiles_CachePaths_Versioned verifies that the ingest cache DB and
// checksum file names carry the ingest cache version, while the cache dir
// stays the unversioned CacheDirFor (which also locates downloads).
func TestFiles_CachePaths_Versioned(t *testing.T) {
	fs := newInternalFiles(t)
	src := &source.Source{Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, "/tmp/a.csv")}

	srcCacheDir, cacheDB, checksums, err := fs.CachePaths(src)
	require.NoError(t, err)

	wantDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.Equal(t, wantDir, srcCacheDir)

	require.Equal(t, filepath.Join(srcCacheDir, "cache.v5.sqlite.db"), cacheDB)
	require.Equal(t, filepath.Join(srcCacheDir, "checksums.v5.txt"), checksums)
}

// TestFiles_CachedBackingSourceFor_IgnoresOldCache verifies that an ingest
// cache written by an older sq isn't used, even though its checksum
// matches the unchanged source file.
func TestFiles_CachedBackingSourceFor_IgnoresOldCache(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	fs := newInternalFiles(t)

	fp := filepath.Join(tu.TempDir(t), "data.csv")
	require.NoError(t, os.WriteFile(fp, []byte("a,b\n1,2\n"), 0o600))
	src := &source.Source{Handle: "@h", Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, fp)}

	srcCacheDir, err := fs.CacheDirFor(src)
	require.NoError(t, err)
	require.NoError(t, ioz.RequireDir(srcCacheDir))

	sum, err := checksum.ForFile(fp)
	require.NoError(t, err)
	require.NoError(t, checksum.WriteFile(filepath.Join(srcCacheDir, "checksums.txt"), sum, fp))
	require.NoError(t, os.WriteFile(filepath.Join(srcCacheDir, "cache.sqlite.db"), []byte("old"), 0o600))
	require.NoError(t, checksum.WriteFile(filepath.Join(srcCacheDir, "checksums.v2.txt"), sum, fp))
	require.NoError(t, os.WriteFile(filepath.Join(srcCacheDir, "cache.v2.sqlite.db"), []byte("old"), 0o600))
	require.NoError(t, checksum.WriteFile(filepath.Join(srcCacheDir, "checksums.v3.txt"), sum, fp))
	require.NoError(t, os.WriteFile(filepath.Join(srcCacheDir, "cache.v3.sqlite.db"), []byte("old"), 0o600))

	_, ok, err := fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.False(t, ok, "old caches must not be used")

	// The same files under the current names are used.
	_, cacheDB, checksums, err := fs.CachePaths(src)
	require.NoError(t, err)
	require.NoError(t, checksum.WriteFile(checksums, sum, fp))
	require.NoError(t, os.WriteFile(cacheDB, []byte("current"), 0o600))

	_, ok, err = fs.CachedBackingSourceFor(ctx, src)
	require.NoError(t, err)
	require.True(t, ok)
}
