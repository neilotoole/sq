package duckdb_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/tu"
)

// copyToTempDuckDB copies the shared sakila DuckDB fixture to a fresh
// temp file so the test can mutate (or assert non-mutation of) the
// file without touching the shared fixture used by other tests.
func copyToTempDuckDB(t *testing.T) string {
	t.Helper()
	srcPath := proj.Abs("drivers/duckdb/testdata/sakila.duckdb")
	dstPath := filepath.Join(tu.TempDir(t), "sakila.duckdb")

	in, err := os.Open(srcPath)
	require.NoError(t, err)
	defer in.Close()

	out, err := os.Create(dstPath)
	require.NoError(t, err)
	// Belt-and-braces: explicit Close after Copy catches deferred fsync
	// errors, while the deferred Close ensures the fd is released if
	// require.NoError(io.Copy) fails the test mid-flight (relevant on
	// Windows where an open handle blocks subsequent file ops).
	defer func() { _ = out.Close() }()

	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())
	return dstPath
}

// TestReadOnly_Concurrent_TwoOpens opens the same DuckDB file via two
// grips concurrently with read-only contexts; both must succeed.
// Without RO, DuckDB's process-exclusive write lock would reject the
// second open.
func TestReadOnly_Concurrent_TwoOpens(t *testing.T) {
	t.Parallel()
	path := copyToTempDuckDB(t)

	prov := &duckdb.Provider{Log: lgt.New(t)}
	drvr, err := prov.DriverFor(testh.DuckDBType())
	require.NoError(t, err)

	openOne := func() error {
		ctx := context.Background()
		src := testh.MakeDuckDBSource("@ro_concurrent", path)
		grip, err := drvr.Open(ctx, src, driver.ModeReadOnly)
		if err != nil {
			return err
		}
		defer grip.Close()
		_, err = grip.DB(ctx)
		return err
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			errs <- openOne()
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err, "concurrent RO opens must both succeed")
	}
}

// TestReadOnly_FileChmod0444 verifies that an RO open works against a
// file the process has read-only access to. Without RO, DuckDB's
// open-time WAL touch fails with permission denied.
func TestReadOnly_FileChmod0444(t *testing.T) {
	tu.SkipReadOnlyFileUnenforceable(t)
	t.Parallel()
	path := copyToTempDuckDB(t)

	require.NoError(t, os.Chmod(path, 0o444))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	prov := &duckdb.Provider{Log: lgt.New(t)}
	drvr, err := prov.DriverFor(testh.DuckDBType())
	require.NoError(t, err)

	ctx := context.Background()
	src := testh.MakeDuckDBSource("@ro_chmod", path)
	grip, err := drvr.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err, "RO open of 0444 file must succeed")
	defer grip.Close()
}

// TestReadOnly_URLAccessModeWins verifies that a user-supplied
// ?access_mode=READ_WRITE in the location overrides the RO context
// (the documented escape hatch). Concretely: the connection must be
// writable, so we execute a CREATE TABLE and confirm no error.
func TestReadOnly_URLAccessModeWins(t *testing.T) {
	t.Parallel()
	path := copyToTempDuckDB(t)

	prov := &duckdb.Provider{Log: lgt.New(t)}
	drvr, err := prov.DriverFor(testh.DuckDBType())
	require.NoError(t, err)

	src := testh.MakeDuckDBSource("@ro_url_override", path)
	src.Location = src.Location.WithText(src.Location.Reveal() + "?access_mode=READ_WRITE")

	ctx := context.Background()
	grip, err := drvr.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err)
	defer grip.Close()
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	// A write operation must succeed: the URL's access_mode=READ_WRITE takes
	// precedence over the RO context.
	_, err = db.ExecContext(ctx, "CREATE TABLE _rw_probe (id INTEGER)")
	require.NoError(t, err,
		"write must succeed when access_mode=READ_WRITE is explicit in URL")
}

// TestReadOnly_Explicit_ConflictWithURL verifies the driver-level
// defense-in-depth guard: an explicit read-only open against a location
// that explicitly demands write access (access_mode=READ_WRITE) is
// refused, covering callers that bypass the CLI's preemptive conflict
// check. Implicit ModeReadOnly, by contrast, lets the URL win (see
// TestReadOnly_URLAccessModeWins).
func TestReadOnly_Explicit_ConflictWithURL(t *testing.T) {
	t.Parallel()
	path := copyToTempDuckDB(t)

	prov := &duckdb.Provider{Log: lgt.New(t)}
	drvr, err := prov.DriverFor(testh.DuckDBType())
	require.NoError(t, err)

	src := testh.MakeDuckDBSource("@ro_explicit_conflict", path)
	src.Location = src.Location.WithText(src.Location.Reveal() + "?access_mode=READ_WRITE")

	ctx := context.Background()
	_, err = drvr.Open(ctx, src, driver.ModeReadOnlyExplicit)
	require.Error(t, err,
		"explicit read-only must be refused when the location demands READ_WRITE")
	require.Contains(t, err.Error(), "access_mode=READ_WRITE")
}

// TestReadOnly_LocationForms verifies that a read-only open never leaves the
// database writable, however its location is written. duckdb-go and sq must
// read the location's params in the same way (gh2239).
func TestReadOnly_LocationForms(t *testing.T) {
	t.Parallel()

	const (
		errHash          = "cannot open @src read-only: its file path contains '#'"
		errIgnored       = "cannot open @src: its location sets access_mode where DuckDB ignores it"
		errContradictory = "cannot open @src: its location sets access_mode to both "
	)
	testCases := []struct {
		name   string
		file   string
		params string
		mode   driver.AccessMode
		// wantOpenErr is the error from Open. If empty, Open must succeed.
		wantOpenErr string
		// wantWritable is true if a write is expected to succeed.
		wantWritable bool
	}{
		{name: "plain", mode: driver.ModeReadOnlyExplicit},
		{name: "fragment", params: "?threads=2#f", mode: driver.ModeReadOnlyExplicit},
		{name: "fragment_implicit", params: "?threads=2#f", mode: driver.ModeReadOnly},
		{name: "fragment_only", params: "?#f", mode: driver.ModeReadOnlyExplicit},
		{name: "fragment_automatic", params: "?access_mode=AUTOMATIC#f", mode: driver.ModeReadOnlyExplicit},
		{
			name: "fragment_read_write", params: "?access_mode=READ_WRITE#f", mode: driver.ModeReadOnlyExplicit,
			wantOpenErr: "its location sets access_mode=READ_WRITE",
		},
		{name: "malformed_escape", params: "?bad=%zz", mode: driver.ModeReadOnlyExplicit},
		{name: "malformed_escape_implicit", params: "?bad=%zz", mode: driver.ModeReadOnly},
		{name: "malformed_semicolon", params: "?threads=2;x=1", mode: driver.ModeReadOnlyExplicit},
		{name: "uppercase_automatic", params: "?ACCESS_MODE=AUTOMATIC", mode: driver.ModeReadOnlyExplicit},
		{
			name: "uppercase_read_write", params: "?ACCESS_MODE=READ_WRITE", mode: driver.ModeReadOnlyExplicit,
			wantOpenErr: "its location sets ACCESS_MODE=READ_WRITE",
		},
		{name: "undefined", params: "?access_mode=UNDEFINED", mode: driver.ModeReadOnlyExplicit},
		{name: "read_only_lowercase", params: "?Access_Mode=read_only", mode: driver.ModeReadWrite},

		// DuckDB cuts the value at the NUL. Only the check after opening finds it.
		{
			name: "nul", params: "?access_mode=READ_WRITE%00", mode: driver.ModeReadOnlyExplicit,
			wantOpenErr: "cannot open @src read-only: DuckDB opened it for writing",
		},

		// DuckDB would use either value.
		{
			name: "contradictory", params: "?access_mode=READ_ONLY&ACCESS_MODE=AUTOMATIC",
			mode: driver.ModeReadWrite, wantOpenErr: errContradictory,
		},
		{
			name: "contradictory_implicit", params: "?access_mode=READ_ONLY&ACCESS_MODE=AUTOMATIC",
			mode: driver.ModeReadOnly, wantOpenErr: errContradictory,
		},
		{
			name: "contradictory_explicit", params: "?access_mode=READ_ONLY&ACCESS_MODE=AUTOMATIC",
			mode: driver.ModeReadOnlyExplicit, wantOpenErr: errContradictory,
		},
		{name: "same_value_twice", params: "?access_mode=READ_ONLY&ACCESS_MODE=read_only", mode: driver.ModeReadWrite},
		{
			name: "contradictory_same_key", params: "?access_mode=READ_WRITE&access_mode=READ_ONLY",
			mode: driver.ModeReadWrite, wantOpenErr: errContradictory + "READ_WRITE and READ_ONLY",
		},
		{
			name: "contradictory_same_key_read_only_first", params: "?access_mode=READ_ONLY&access_mode=READ_WRITE",
			mode: driver.ModeReadWrite, wantOpenErr: errContradictory + "READ_WRITE and READ_ONLY",
		},
		{
			name:   "contradictory_three_values",
			params: "?access_mode=AUTOMATIC&ACCESS_MODE=UNDEFINED&access_mode=READ_ONLY",
			mode:   driver.ModeReadOnlyExplicit, wantOpenErr: errContradictory,
		},
		{
			name: "same_key_read_only_twice", params: "?access_mode=READ_ONLY&access_mode=read_only",
			mode: driver.ModeReadWrite,
		},

		// Nothing asks for READ_ONLY, so it doesn't matter which value DuckDB uses.
		{
			name: "writable_values", params: "?access_mode=UNDEFINED&ACCESS_MODE=AUTOMATIC",
			mode: driver.ModeReadWrite, wantWritable: true,
		},
		{
			name: "writable_values_explicit", params: "?access_mode=UNDEFINED&ACCESS_MODE=AUTOMATIC",
			mode: driver.ModeReadOnlyExplicit,
		},
		{
			name: "writable_values_read_write", params: "?access_mode=READ_WRITE&ACCESS_MODE=AUTOMATIC",
			mode: driver.ModeReadWrite, wantWritable: true,
		},
		{
			name: "ignored_read_write", params: "?access_mode=READ_WRITE;threads=2",
			mode: driver.ModeReadWrite, wantWritable: true,
		},
		{
			name: "ignored_read_write_explicit", params: "?access_mode=READ_WRITE;threads=2",
			mode: driver.ModeReadOnlyExplicit,
		},
		{
			name: "ignored_automatic_fragment", params: "?threads=2#access_mode=automatic",
			mode: driver.ModeReadWrite, wantWritable: true,
		},
		// DuckDB would refuse this value if it saw it.
		{
			name: "ignored_unknown_value", params: "?access_mode=READONLY;threads=2",
			mode: driver.ModeReadWrite, wantOpenErr: errIgnored,
		},

		// duckdb-go would skip access_mode.
		{
			name: "ignored_semicolon", params: "?access_mode=READ_ONLY;threads=2",
			mode: driver.ModeReadWrite, wantOpenErr: errIgnored,
		},
		{
			name: "ignored_semicolon_last", params: "?threads=2;access_mode=READ_ONLY",
			mode: driver.ModeReadWrite, wantOpenErr: errIgnored,
		},
		{
			name: "ignored_escape", params: "?access_mode=READ_ONLY%",
			mode: driver.ModeReadWrite, wantOpenErr: errIgnored,
		},
		{
			name: "ignored_fragment", params: "?threads=2#x&access_mode=READ_ONLY",
			mode: driver.ModeReadWrite, wantOpenErr: errIgnored,
		},
		{
			name: "ignored_fragment_start", params: "?threads=2#ACCESS%5FMODE=READ_ONLY",
			mode: driver.ModeReadWrite, wantOpenErr: errIgnored,
		},
		{
			name: "ignored_hash_in_path", file: "a#b.duckdb", params: "?access_mode=READ_ONLY;threads=2",
			mode: driver.ModeReadWrite, wantOpenErr: errIgnored,
		},
		{
			name: "hash_in_path_access_mode_read_write", file: "a#b.duckdb", params: "?access_mode=READ_WRITE",
			mode: driver.ModeReadWrite, wantWritable: true,
		},
		{name: "hash_in_path", file: "a#b.duckdb", mode: driver.ModeReadOnlyExplicit, wantOpenErr: errHash},
		{
			name: "hash_in_path_params", file: "a#b.duckdb", params: "?threads=2",
			mode: driver.ModeReadOnlyExplicit, wantOpenErr: errHash,
		},
		{
			name: "hash_in_path_read_only", file: "a#b.duckdb", params: "?access_mode=READ_ONLY",
			mode: driver.ModeReadWrite, wantOpenErr: errHash,
		},
		{
			name: "hash_in_path_read_only_implicit", file: "a#b.duckdb", params: "?access_mode=read_only",
			mode: driver.ModeReadOnly, wantOpenErr: errHash,
		},
		// Read-only is only sq's preference here, and nothing asked for it.
		{name: "hash_in_path_implicit", file: "a#b.duckdb", mode: driver.ModeReadOnly, wantWritable: true},
		{name: "hash_in_path_read_write", file: "a#b.duckdb", mode: driver.ModeReadWrite, wantWritable: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := copyToTempDuckDB(t)
			if tc.file != "" {
				newPath := filepath.Join(filepath.Dir(path), tc.file)
				require.NoError(t, os.Rename(path, newPath))
				path = newPath
			}

			drvr, err := (&duckdb.Provider{Log: lgt.New(t)}).DriverFor(testh.DuckDBType())
			require.NoError(t, err)
			src := testh.MakeDuckDBSource("@src", path)
			src.Location = src.Location.WithText(src.Location.Reveal() + tc.params)

			ctx := context.Background()
			grip, err := drvr.Open(ctx, src, tc.mode)
			if tc.wantOpenErr != "" {
				require.ErrorContains(t, err, tc.wantOpenErr)
				require.ErrorContains(t, drvr.Ping(ctx, src, tc.mode), tc.wantOpenErr)
				return
			}
			require.NoError(t, err)
			defer func() { require.NoError(t, grip.Close()) }()
			db, err := grip.DB(ctx)
			require.NoError(t, err)

			_, err = db.ExecContext(ctx, "CREATE TABLE probe (id INTEGER)")
			if tc.wantWritable {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "read-only")
		})
	}
}

// TestReadOnly_InMemory verifies that sq opens an in-memory database whatever
// its location says about access_mode, if DuckDB does. There's no file to
// protect, and the database can't be read-only.
func TestReadOnly_InMemory(t *testing.T) {
	t.Parallel()

	for _, loc := range []string{
		"duckdb://",
		"duckdb://:memory:",
		"duckdb://:memory:?threads=2",
		"duckdb://?threads=2#access_mode=READ_ONLY",
		"duckdb://:memory:?access_mode=READ_ONLY;threads=2",
	} {
		for _, mode := range []driver.AccessMode{
			driver.ModeReadWrite, driver.ModeReadOnly, driver.ModeReadOnlyExplicit,
		} {
			t.Run(loc+"/"+mode.String(), func(t *testing.T) {
				t.Parallel()
				drvr, err := (&duckdb.Provider{Log: lgt.New(t)}).DriverFor(testh.DuckDBType())
				require.NoError(t, err)
				src := testh.MakeDuckDBSource("@mem", "")
				src.Location = src.Location.WithText(loc)
				grip, err := drvr.Open(context.Background(), src, mode)
				require.NoError(t, err)
				require.NoError(t, grip.Close())
			})
		}
	}
}

// TestReadOnly_CheckedAfterOpen verifies that a location that sets
// access_mode=READ_ONLY never leaves the file writable, without --readonly,
// even if sq's own checks of the location miss a contradiction. DuckDB cuts the
// second key at the NUL, and then uses either value, at random.
func TestReadOnly_CheckedAfterOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := copyToTempDuckDB(t)
	drvr, err := (&duckdb.Provider{Log: lgt.New(t)}).DriverFor(testh.DuckDBType())
	require.NoError(t, err)
	src := testh.MakeDuckDBSource("@src", path)
	src.Location = src.Location.WithText(src.Location.Reveal() + "?access_mode=READ_ONLY&access_mode%00=AUTOMATIC")

	var refused int
	for range 40 {
		grip, err := drvr.Open(ctx, src, driver.ModeReadWrite)
		if err != nil {
			require.ErrorContains(t, err, "cannot open @src read-only: DuckDB opened it for writing")
			refused++
			continue
		}
		db, err := grip.DB(ctx)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "CREATE TABLE probe (id INTEGER)")
		require.ErrorContains(t, err, "read-only")
		require.NoError(t, grip.Close())
	}
	require.NotZero(t, refused, "DuckDB never opened the file for writing, so this tested nothing")
}
