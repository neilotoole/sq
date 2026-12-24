package files_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

func TestFiles_DetectType(t *testing.T) {
	testCases := []struct {
		loc      string
		wantType drivertype.Type
		wantErr  string // If non-empty, the error must contain it.
	}{
		{loc: proj.Abs(sakila.PathSL3), wantType: drivertype.SQLite},
		{loc: proj.Abs("drivers/sqlite3/testdata/sakila_db"), wantType: drivertype.SQLite},
		{loc: proj.Abs(testsrc.PathXLSXTestHeader), wantType: drivertype.XLSX},
		{loc: proj.Abs("drivers/xlsx/testdata/test_header_xlsx"), wantType: drivertype.XLSX},
		{loc: proj.Abs("drivers/xlsx/testdata/test_noheader.xlsx"), wantType: drivertype.XLSX},
		{loc: proj.Abs("drivers/csv/testdata/person.csv"), wantType: drivertype.CSV},
		{loc: proj.Abs("drivers/csv/testdata/person_noheader.csv"), wantType: drivertype.CSV},
		{loc: proj.Abs("drivers/csv/testdata/person_csv"), wantType: drivertype.CSV},
		{loc: proj.Abs("drivers/csv/testdata/person.tsv"), wantType: drivertype.TSV},
		{loc: proj.Abs("drivers/csv/testdata/person_noheader.tsv"), wantType: drivertype.TSV},
		{loc: proj.Abs("drivers/csv/testdata/person_tsv"), wantType: drivertype.TSV},
		{loc: proj.Abs("drivers/csv/testdata/person_tsv"), wantType: drivertype.TSV},
		{loc: proj.Abs("drivers/json/testdata/actor.json"), wantType: drivertype.JSON},
		{loc: proj.Abs("drivers/json/testdata/actor.jsona"), wantType: drivertype.JSONA},
		{loc: proj.Abs("drivers/json/testdata/actor.jsonl"), wantType: drivertype.JSONL},
		{
			loc: proj.Abs(fixt.UndetectablePath), wantType: drivertype.None,
			wantErr: "unable to determine driver type",
		},
	}

	for _, tc := range testCases {
		t.Run(filepath.Base(tc.loc), func(t *testing.T) {
			ctx := lg.NewContext(context.Background(), lgt.New(t))
			fs, err := files.New(
				ctx,
				nil,
				testh.TempLockFunc(t),
				tu.TempDir(t, "temp"),
				tu.TempDir(t, "cache"),
			)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, fs.Close()) })
			fs.AddDriverDetectors(testh.DriverDetectors()...)

			typ, err := fs.DetectType(ctx, "@test_"+stringz.Uniq8(), tc.loc)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, tc.wantType, typ)
		})
	}
}

func TestFiles_DriverType(t *testing.T) {
	testCases := []struct {
		loc      string
		wantType drivertype.Type
		wantErr  bool
	}{
		{loc: proj.Expand("sqlite3://${SQ_ROOT}/drivers/sqlite3/testdata/sakila.db"), wantType: drivertype.SQLite},
		{loc: proj.Abs(sakila.PathSL3), wantType: drivertype.SQLite},
		{loc: proj.Abs("drivers/sqlite3/testdata/sakila_db"), wantType: drivertype.SQLite},
		{loc: "sqlserver://sakila:p_ssW0rd@localhost?database=sakila", wantType: drivertype.MSSQL},
		{loc: "postgres://sakila:p_ssW0rd@localhost/sakila", wantType: drivertype.Pg},
		{loc: "mysql://sakila:p_ssW0rd@localhost/sakila", wantType: drivertype.MySQL},
		{loc: proj.Abs(testsrc.PathXLSXTestHeader), wantType: drivertype.XLSX},
		{loc: proj.Abs("drivers/xlsx/testdata/test_header_xlsx"), wantType: drivertype.XLSX},
		{loc: sakila.ExcelSubsetURL(), wantType: drivertype.XLSX},
		{loc: proj.Abs(sakila.PathCSVActor), wantType: drivertype.CSV},
		{loc: proj.Abs("drivers/csv/testdata/person_csv"), wantType: drivertype.CSV},
		{loc: sakila.ActorCSVURL(), wantType: drivertype.CSV},
		{loc: proj.Abs(sakila.PathTSVActor), wantType: drivertype.TSV},
		{loc: proj.Abs("drivers/csv/testdata/person_tsv"), wantType: drivertype.TSV},
		{loc: proj.Abs("drivers/json/testdata/actor.json"), wantType: drivertype.JSON},
		{loc: proj.Abs("drivers/json/testdata/actor.jsona"), wantType: drivertype.JSONA},
		{loc: proj.Abs("drivers/json/testdata/actor.jsonl"), wantType: drivertype.JSONL},
		{loc: proj.Abs(sakila.PathParquetActor), wantType: drivertype.Parquet},
		{loc: proj.Abs("drivers/parquet/testdata/actor.pq"), wantType: drivertype.Parquet},
		{loc: proj.Abs("drivers/parquet/testdata/actor_parquet"), wantType: drivertype.Parquet},
		{loc: "s3://my-bucket/path/to/actor.parquet", wantType: drivertype.Parquet},
		{loc: "gs://my-bucket/actor.pq", wantType: drivertype.Parquet},
		{loc: "hf://datasets/org/ds/data/train.parquet", wantType: drivertype.Parquet},
		// Object-store content can't be sniffed (sq's files package can't
		// read it), so a location without a known extension is an error.
		{loc: "s3://my-bucket/path/to/actor", wantErr: true},
		// Only parquet reads object stores (via DuckDB), so another driver's
		// extension doesn't select that driver.
		{loc: "s3://my-bucket/path/to/actor.csv", wantErr: true},
		{loc: "gs://my-bucket/actor.xlsx", wantErr: true},
		{loc: "s3://my-bucket/actor.json", wantErr: true},
		{loc: "s3://my-bucket/sakila.duckdb", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(location.Redact(tc.loc)), func(t *testing.T) {
			ctx := lg.NewContext(context.Background(), lgt.New(t))

			fs, err := files.New(
				ctx,
				nil,
				testh.TempLockFunc(t),
				tu.TempDir(t, "temp"),
				tu.TempDir(t, "cache"),
			)
			require.NoError(t, err)
			defer func() { assert.NoError(t, fs.Close()) }()
			fs.AddDriverDetectors(testh.DriverDetectors()...)

			gotType, gotErr := fs.DetectType(ctx, "@test_"+stringz.Uniq8(), tc.loc)
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.NoError(t, gotErr)
			require.Equal(t, tc.wantType, gotType)
		})
	}
}

// TestFiles_DriverType_ObjectStoreErrRedacted verifies that the error for an
// object-store location with no parquet extension doesn't print credentials
// from the location.
func TestFiles_DriverType_ObjectStoreErrRedacted(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	fs, err := files.New(
		ctx,
		nil,
		testh.TempLockFunc(t),
		tu.TempDir(t, "temp"),
		tu.TempDir(t, "cache"),
	)
	require.NoError(t, err)
	defer func() { assert.NoError(t, fs.Close()) }()
	fs.AddDriverDetectors(testh.DriverDetectors()...)

	const loc = "s3://alice:mockpass@my-bucket/actor.csv?token=mocktoken"
	_, err = fs.DetectType(ctx, "@test_"+stringz.Uniq8(), loc)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unable to determine driver type")
	require.NotContains(t, err.Error(), "mockpass")
	require.NotContains(t, err.Error(), "mocktoken")
}

func TestDetectMagicNumber(t *testing.T) {
	testCases := []struct {
		loc       string
		wantType  drivertype.Type
		wantScore float32
		wantErr   bool
	}{
		{loc: proj.Abs(sakila.PathSL3), wantType: drivertype.SQLite, wantScore: 1.0},
		{loc: proj.Abs("drivers/sqlite3/testdata/sakila_db"), wantType: drivertype.SQLite, wantScore: 1.0},
		{loc: proj.Abs(sakila.PathDuck), wantType: drivertype.DuckDB, wantScore: 1.0},
	}

	for _, tc := range testCases {
		t.Run(filepath.Base(tc.loc), func(t *testing.T) {
			rFn := func(_ context.Context) (io.ReadCloser, error) { return os.Open(tc.loc) }

			ctx := lg.NewContext(context.Background(), lgt.New(t))

			typ, score, err := files.DetectMagicNumber(ctx, rFn)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.wantType, typ)
			require.Equal(t, tc.wantScore, score)
		})
	}
}

func TestIsDuckDB(t *testing.T) {
	// Construct a 16-byte buffer with "DUCK" at offset 8.
	b := make([]byte, 16)
	copy(b[8:12], []byte("DUCK"))
	require.True(t, files.IsDuckDB(b))

	// SQLite magic should not match.
	require.False(t, files.IsDuckDB([]byte("SQLite format 3\x00")))

	// nil / short buffers should not match.
	require.False(t, files.IsDuckDB(nil))
	require.False(t, files.IsDuckDB([]byte("DUCK")))
	require.False(t, files.IsDuckDB(make([]byte, 11)))
}

func TestFiles_NewReader(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	fpath := sakila.PathCSVActor
	wantBytes := proj.ReadFile(fpath)

	src := &source.Source{
		Handle:   "@test_" + stringz.Uniq8(),
		Type:     drivertype.CSV,
		Location: proj.Abs(fpath),
	}

	fs, err := files.New(
		ctx,
		nil,
		testh.TempLockFunc(t),
		tu.TempDir(t, "tmp"),
		tu.TempDir(t, "cache"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	g := &errgroup.Group{}

	for range 1000 {
		g.Go(func() error {
			r, gErr := fs.NewReader(ctx, src, false)
			require.NoError(t, gErr)

			b, gErr := io.ReadAll(r)
			require.NoError(t, gErr)

			require.Equal(t, wantBytes, b)
			return nil
		})
	}

	err = g.Wait()
	require.NoError(t, err)
}

func TestFiles_Close_SharedTempDir(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	tmpDir := tu.TempDir(t, "temp")
	cacheDir := tu.TempDir(t, "cache")

	fs1, err := files.New(ctx, nil, testh.TempLockFunc(t), tmpDir, cacheDir)
	require.NoError(t, err)
	fs2, err := files.New(ctx, nil, testh.TempLockFunc(t), tmpDir, cacheDir)
	require.NoError(t, err)

	f, err := fs2.CreateTemp("test-*.tmp", false)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	require.NoError(t, fs1.Close())
	require.FileExists(t, f.Name())

	require.NoError(t, fs2.Close())
	require.NoFileExists(t, f.Name())
	require.DirExists(t, tmpDir)
}

// TestFiles_TempDirLock verifies that Files holds the lock on its temp dir
// until Close, which removes the dir and the lock file.
func TestFiles_TempDirLock(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	fs, err := files.New(ctx, nil, testh.TempLockFunc(t), tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
	require.NoError(t, err)

	lockPath := filepath.Join(fs.TempDir(), "pid.lock")
	require.True(t, lockfiletest.HeldExclusive(t, lockPath))

	require.NoError(t, fs.Close())
	require.NoDirExists(t, fs.TempDir())
	require.False(t, lockfiletest.Held(t, lockPath))
}

// TestFiles_New_emptyTempDir verifies that New rejects an empty temp dir,
// which would otherwise be the working dir, and be swept by Close.
func TestFiles_New_emptyTempDir(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	fs, err := files.New(ctx, nil, testh.TempLockFunc(t), "", tu.TempDir(t, "cache"))
	require.Error(t, err)
	require.Nil(t, fs)
}

// TestFiles_Close_sweepsTempDirs_partialRemoval verifies that when a sweep
// fails to remove a stale temp dir, it puts back the dir's lock file, so
// that a later sweep removes the dir.
func TestFiles_Close_sweepsTempDirs_partialRemoval(t *testing.T) {
	// A dir without write permission makes removing its file fail.
	tu.SkipReadOnlyFileUnenforceable(t)

	ctx := lg.NewContext(context.Background(), lgt.New(t))
	tmpDir := tu.TempDir(t, "temp")
	cacheDir := tu.TempDir(t, "cache")

	staleDir := filepath.Join(tmpDir, "files_1_stale")
	lockPath := filepath.Join(staleDir, "pid.lock")
	roDir := filepath.Join(staleDir, "readonly")
	require.NoError(t, os.MkdirAll(roDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(roDir, "join.db"), []byte("data"), 0o600))
	require.NoError(t, os.WriteFile(lockPath, nil, 0o600))
	require.NoError(t, os.Chmod(roDir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })

	old := time.Now().Add(-2 * time.Minute)
	require.NoError(t, os.Chtimes(staleDir, old, old))

	fs, err := files.New(ctx, nil, testh.TempLockFunc(t), tmpDir, cacheDir)
	require.NoError(t, err)
	require.NoError(t, fs.Close())
	require.DirExists(t, staleDir, "the dir can't be removed yet")
	require.FileExists(t, lockPath, "the lock file is put back")

	require.NoError(t, os.Chmod(roDir, 0o700))
	require.NoError(t, os.Chtimes(staleDir, old, old))
	fs, err = files.New(ctx, nil, testh.TempLockFunc(t), tmpDir, cacheDir)
	require.NoError(t, err)
	require.NoError(t, fs.Close())
	require.NoDirExists(t, staleDir, "a later sweep removes the dir")
}

// TestFiles_Close_sweepsTempDirs verifies that closing Files removes the temp
// dirs of other Files instances that no process holds the lock of, as left
// by a killed process, and leaves the others alone.
func TestFiles_Close_sweepsTempDirs(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	tmpDir := tu.TempDir(t, "temp")
	cacheDir := tu.TempDir(t, "cache")

	// newDir creates a dir in tmpDir holding a file, and a lock file if
	// lock is true, and returns the file's path.
	newDir := func(name string, lock bool) (dir, fp string) {
		dir = filepath.Join(tmpDir, name)
		fp = filepath.Join(dir, "joindb", "join.db")
		require.NoError(t, os.MkdirAll(filepath.Dir(fp), 0o700))
		require.NoError(t, os.WriteFile(fp, []byte("data"), 0o600))
		if lock {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "pid.lock"), nil, 0o600))
		}
		return dir, fp
	}

	staleDir, _ := newDir("files_1_stale", true)
	otherDir, otherFile := newDir("files_2_other", true)
	lockfiletest.Hold(t, filepath.Join(otherDir, "pid.lock"))
	noLockDir, noLockFile := newDir("files_3_nolock", false)
	unrelatedDir, unrelatedFile := newDir("unrelated", true)

	// A Files instance in this process, whose lock is held by this process.
	live, err := files.New(ctx, nil, testh.TempLockFunc(t), tmpDir, cacheDir)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, live.Close()) })
	liveTemp, err := live.CreateTemp("test-*.tmp", false)
	require.NoError(t, err)
	require.NoError(t, liveTemp.Close())

	// Every dir so far is old enough to sweep. A new dir isn't, as its
	// owner may be about to lock it.
	old := time.Now().Add(-2 * time.Minute)
	for _, dir := range []string{staleDir, otherDir, noLockDir, unrelatedDir, live.TempDir()} {
		require.NoError(t, os.Chtimes(dir, old, old))
	}
	_, newFile := newDir("files_4_new", true)

	fs, err := files.New(ctx, nil, testh.TempLockFunc(t), tmpDir, cacheDir)
	require.NoError(t, err)
	require.NoError(t, fs.Close())

	require.NoDirExists(t, staleDir, "the stale temp dir is removed")
	require.FileExists(t, otherFile, "another process's temp dir is left alone")
	require.FileExists(t, liveTemp.Name(), "this process's temp dir is left alone")
	require.FileExists(t, noLockFile, "a temp dir with no lock file is left alone")
	require.FileExists(t, newFile, "a new temp dir is left alone")
	require.FileExists(t, unrelatedFile, "a dir without the temp dir prefix is left alone")
}

func TestFiles_Stdin(t *testing.T) {
	testCases := []struct {
		fpath    string
		wantType drivertype.Type
		wantErr  bool
	}{
		{fpath: proj.Abs(sakila.PathCSVActor), wantType: drivertype.CSV},
		{fpath: proj.Abs(sakila.PathTSVActor), wantType: drivertype.TSV},
		{fpath: proj.Abs(sakila.PathXLSX), wantType: drivertype.XLSX},
		{fpath: proj.Abs(sakila.PathDuck), wantType: drivertype.DuckDB},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.fpath), func(t *testing.T) {
			th := testh.New(t)
			fs := th.Files()

			f, err := os.Open(tc.fpath)
			require.NoError(t, err)

			err = fs.AddStdin(th.Context, f) // f is closed by AddStdin
			require.NoError(t, err)

			typ, err := fs.DetectStdinType(th.Context)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.Equal(t, tc.wantType, typ)
		})
	}
}

func TestFiles_Stdin_ErrorWrongOrder(t *testing.T) {
	th := testh.New(t)
	fs := th.Files()

	typ, err := fs.DetectStdinType(th.Context)
	require.Error(t, err, "should error because AddStdin not yet invoked")
	require.Equal(t, drivertype.None, typ)

	f, err := os.Open(proj.Abs(sakila.PathCSVActor))
	require.NoError(t, err)

	require.NoError(t, fs.AddStdin(th.Context, f)) // AddStdin closes f
	typ, err = fs.DetectStdinType(th.Context)
	require.NoError(t, err)
	require.Equal(t, drivertype.CSV, typ)
}

func TestFiles_Filesize(t *testing.T) {
	f, err := os.Open(proj.Abs(sakila.PathCSVActor))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, f.Close()) })

	fi, err := os.Stat(f.Name())
	require.NoError(t, err)
	wantSize := fi.Size()

	th := testh.New(t)
	var cancelFn context.CancelFunc
	th.Context, cancelFn = context.WithTimeout(th.Context, time.Second)
	defer cancelFn()
	fs := th.Files()

	gotSize, err := fs.Filesize(th.Context, &source.Source{
		Handle:   stringz.UniqSuffix("@h"),
		Location: f.Name(),
	})
	require.NoError(t, err)
	require.Equal(t, wantSize, gotSize)

	f2, err := os.Open(proj.Abs(sakila.PathCSVActor))
	require.NoError(t, err)
	// Verify that this works with @stdin as well
	require.NoError(t, fs.AddStdin(th.Context, f2))

	stdinSrc := &source.Source{Handle: "@stdin", Location: "@stdin"}

	// Files.Filesize will block until the stream is fully read.
	r, err := fs.NewReader(th.Context, stdinSrc, false)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, r)
	require.NoError(t, err)

	gotSize2, err := fs.Filesize(th.Context, stdinSrc)
	require.NoError(t, err)
	require.Equal(t, wantSize, gotSize2)
}

func TestFiles_NewBuffer(t *testing.T) {
	th := testh.New(t)
	fs := th.Files()

	want := []byte("hello world")
	buf := fs.NewBuffer()
	n, err := buf.Write(want)
	require.NoError(t, err)
	require.Equal(t, len(want), n)

	got, err := io.ReadAll(buf)
	require.NoError(t, err)
	require.Equal(t, want, got)
	buf.Reset()
	require.NoError(t, buf.Close())
}

// TestFiles_TwoPassReaderCancel leaves the producer open. Cancellation
// during detection must interrupt a read even before there is a writer.
func TestFiles_TwoPassReaderCancel(t *testing.T) {
	for _, name := range []string{"stdin", "download"} {
		t.Run(name, func(t *testing.T) {
			const head = "a,b\n"
			parent, fs := newTestFiles(t)
			src := &source.Source{Type: drivertype.CSV}
			var release func()
			if name == "stdin" {
				in, out, err := os.Pipe()
				require.NoError(t, err)
				defer out.Close()
				require.NoError(t, fs.AddStdin(parent, in))
				_, err = io.WriteString(out, head)
				require.NoError(t, err)
				src.Handle, src.Location = source.StdinHandle, source.StdinHandle
				release = func() { _ = out.Close() }
			} else {
				server, unblock := newBlockingCSVServer(t, head, "1,2\n")
				src.Handle, src.Location = "@remote", server.URL
				release = unblock
			}
			// The download may already be running under a different context.
			sample, err := fs.NewReader(parent, src, false)
			require.NoError(t, err)
			_, err = io.ReadFull(sample, make([]byte, len(head)))
			require.NoError(t, err)
			require.NoError(t, sample.Close())

			ctx, cancel := context.WithCancel(parent)
			defer cancel()
			open, closeReaders, err := fs.TwoPassReader(ctx, src)
			require.NoError(t, err)
			defer closeReaders()
			r, err := open(ctx)
			require.NoError(t, err)
			timer := time.AfterFunc(5*time.Second, release)
			time.AfterFunc(20*time.Millisecond, cancel)
			got, err := readAllAndClose(t, r)
			require.True(t, timer.Stop(), "detection waited for EOF")
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, head, string(got))
		})
	}
}
