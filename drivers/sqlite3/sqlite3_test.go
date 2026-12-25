package sqlite3_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/env"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestSmoke(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+sakila.TblFilm)
	require.NoError(t, err)
	require.Equal(t, sakila.TblFilmCount, len(sink.Recs))
}

func TestQueryEmptyTable(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)

	// Get an empty table by copying an existing one
	tblName := th.CopyTable(true, src, tablefq.From(sakila.TblFilm), tablefq.T{}, false)
	require.Equal(t, int64(0), th.RowCount(src, tblName))

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+tblName)
	require.NoError(t, err)
	require.Equal(t, 0, len(sink.Recs))
}

// TestExhibitDriverColumnTypesBehavior shows the unusual
// behavior of SQLite wrt column types. The following is observed:
//
//  1. If rows.ColumnTypes is invoked prior to rows.Next being
//     invoked, the column ScanType will be nil.
//
//     UPDATE: ^^ As of mattn/go-sqlite3@v1.14.16 (and probably earlier)
//     this behavior seems to have changed.
//
//  2. The values returned by rows.ColumnTypes can change after
//     each call to rows.Next. This is because of SQLite's dynamic
//     typing: any value can be stored in any column.
//
// The second fact is potentially problematic for sq, as sq expects
// that the values of a column are each of the same type. Thus, sq
// will likely encounter problems dealing with SQLite tables
// that have mixed data types in columns.
func TestExhibitDriverColumnTypesBehavior(t *testing.T) {
	t.Parallel()

	th, src, _, _, db := testh.NewWith(t, sakila.SL3)
	t.Log("using source: " + src.Location)

	tblName := stringz.UniqTableName("scan_test")
	createStmt := "CREATE TABLE " + tblName + " (col1 REAL)"
	insertStmt := "INSERT INTO " + tblName + " VALUES(?)"
	query := "SELECT * FROM " + tblName

	// Create the table
	th.ExecSQL(src, createStmt)
	t.Cleanup(func() { th.DropTable(src, tablefq.From(tblName)) })

	// 1. Demonstrate that ColumnType.ScanType now correctly returns
	//    a valid value when rows.ColumnTypes is invoked prior to the first
	//    invocation of rows.Next. In earlier versions of the driver,
	//    it was necessary to invoke rows.Next first.
	rows1, err := db.Query(query)
	require.NoError(t, err)
	defer rows1.Close()

	colTypes, err := rows1.ColumnTypes()
	require.NoError(t, err)
	require.Equal(t, colTypes[0].Name(), "col1")
	scanType := colTypes[0].ScanType()
	require.Equal(t, sqlz.RTypeNullFloat64, scanType)

	require.False(t, rows1.Next()) // no rows yet since table is empty
	colTypes, err = rows1.ColumnTypes()
	require.Error(t, err, "ColumnTypes returns an error because the Next call closed rows")
	require.Nil(t, colTypes)

	// 2. In earlier versions of mattn/sqlite3, a column's scan type
	//    could be different for each row. Now, it seems that the
	//    returned scan type is the type of the column in the first
	//    non-null row. This does result in some weirdness: the reported
	//    scan type could be sql.NullFloat64, but passing *interface{} to
	//    row.Scan could result the variable being populated
	//    with, e.g. a string. Such is the SQLite life.

	// Insert values of various types
	_, err = db.Exec(insertStmt, nil)
	require.NoError(t, err)
	_, err = db.Exec(insertStmt, fixt.Float)
	require.NoError(t, err)
	_, err = db.Exec(insertStmt, fixt.Text)
	require.NoError(t, err)

	rows2, err := db.Query(query)
	require.NoError(t, err)
	defer rows2.Close()
	colTypes, err = rows2.ColumnTypes()
	require.NoError(t, err)
	scanType = colTypes[0].ScanType()
	require.Equal(t, sqlz.RTypeNullFloat64, scanType)

	var got any

	// 1st data row (nil)
	require.True(t, rows2.Next())
	require.NoError(t, rows2.Scan(&got))
	require.True(t, nil == got)
	colTypes, err = rows2.ColumnTypes()
	require.NoError(t, err)
	scanType = colTypes[0].ScanType()
	t.Logf("%s", scanType)
	require.Equal(t, sqlz.RTypeNullFloat64, scanType)

	// 2nd data row (float64)
	require.True(t, rows2.Next())
	require.NoError(t, rows2.Scan(&got))
	_, ok := got.(float64)
	require.True(t, ok)
	colTypes, err = rows2.ColumnTypes()
	require.NoError(t, err)
	scanType = colTypes[0].ScanType()
	t.Logf("%s", scanType)
	require.Equal(t, sqlz.RTypeNullFloat64.String(), scanType.String())

	// 3nd data row (string)
	require.True(t, rows2.Next())
	require.NoError(t, rows2.Scan(&got))

	_, ok = got.(string)
	require.True(t, ok, "a string was returned to us")
	colTypes, err = rows2.ColumnTypes()
	require.NoError(t, err)
	scanType = colTypes[0].ScanType()
	t.Log(scanType.String())
	require.NotNil(t, scanType, "scan type should be non-nil because the value is not nil")
	require.Equal(t, sqlz.RTypeNullFloat64.String(), scanType.String(),
		"the scan type is still sql.NullFloat64, even though the returned value is string")

	require.False(t, rows2.Next(), "should be end of rows")
	require.Nil(t, rows2.Err())
}

func TestDriver_CreateTable_NotNullDefault(t *testing.T) {
	t.Parallel()

	th, src, drvr, _, db := testh.NewWith(t, sakila.SL3)

	tblName := stringz.UniqTableName(t.Name())
	colNames, colKinds := fixt.ColNamePerKind(drvr.Dialect().IntBool, false, false)

	tblDef := schema.NewTable(tblName, colNames, colKinds)
	for _, colDef := range tblDef.Cols {
		colDef.NotNull = true
		colDef.HasDefault = true
	}

	err := drvr.CreateTable(th.Context, db, tblDef)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.From(tblName)) })

	th.InsertDefaultRow(src, tblName)

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+tblName)
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	require.Equal(t, len(colNames), len(sink.RecMeta))
	for i := range sink.Recs[0] {
		require.NotNil(t, sink.Recs[0][i])
	}
}

func TestPathFromLocation(t *testing.T) {
	testCases := []struct {
		loc     string
		want    string
		wantErr bool
	}{
		{loc: "sqlite3:///test.db", want: "/test.db"},
		{loc: "postgres:///test.db", wantErr: true},
		{loc: `sqlite3://C:/dir/sakila.db`, want: `C:/dir/sakila.db`},
		// gh720: connection-string parameters must be stripped.
		{loc: "sqlite3:///test.db?mode=ro", want: "/test.db"},
		{loc: "sqlite3:///test.db?cache=shared&mode=rw", want: "/test.db"},
		{loc: "sqlite3:///test.db?immutable=1", want: "/test.db"},
	}

	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			src := &source.Source{
				Handle:   "@h1",
				Type:     drivertype.SQLite,
				Location: tc.loc,
			}

			got, err := sqlite3.PathFromLocation(src)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			want := filepath.FromSlash(tc.want) // for win/unix testing interoperability
			require.Equal(t, want, got)
		})
	}
}

func TestMungeLocation(t *testing.T) {
	cwd, err := os.Getwd()
	require.NoError(t, err)
	cwd = filepath.ToSlash(cwd)

	root, err := filepath.Abs("/")
	require.NoError(t, err)
	t.Log(root)
	root = filepath.ToSlash(root)

	cwdWant := "sqlite3://" + cwd + "/sakila.db"

	t.Log("cwdWant:", cwdWant)
	t.Log("root:", root)
	testCases := []struct {
		in        string
		want      string
		onlyForOS string
		wantErr   bool
	}{
		{
			in:      "",
			wantErr: true,
		},
		{
			in:   "sqlite3:///path/to/sakila.db",
			want: "sqlite3://" + root + "path/to/sakila.db",
		},
		{
			in:   "sqlite3://sakila.db",
			want: cwdWant,
		},
		{
			in:   "sqlite3:sakila.db",
			want: cwdWant,
		},
		{
			in:   "sqlite3:/sakila.db",
			want: "sqlite3://" + root + "sakila.db",
		},
		{
			in:   "sakila.db",
			want: cwdWant,
		},
		{
			in:   "./sakila.db",
			want: cwdWant,
		},
		{
			in:   "/path/to/sakila.db",
			want: "sqlite3://" + root + "path/to/sakila.db",
		},
		// gh720: connection-string parameters must round-trip cleanly.
		{
			in:   "sqlite3:///path/to/sakila.db?mode=ro",
			want: "sqlite3://" + root + "path/to/sakila.db?mode=ro",
		},
		{
			in:   "sqlite3:///path/to/sakila.db?cache=shared&mode=rw",
			want: "sqlite3://" + root + "path/to/sakila.db?cache=shared&mode=rw",
		},
		{
			in:   "sakila.db?mode=ro",
			want: cwdWant + "?mode=ro",
		},
		{
			in:   "sqlite3:sakila.db?immutable=1",
			want: cwdWant + "?immutable=1",
		},
		{
			in:   `C:/Users/neil/work/sq/drivers/sqlite3/testdata/sakila.db`,
			want: `sqlite3://C:/Users/neil/work/sq/drivers/sqlite3/testdata/sakila.db`,
			// The current impl of MungeLocation relies upon OS-specific functions
			// in pkg filepath. Thus, we skip this test on non-Windows OSes.
			// MungeLocation could probably be rewritten to be OS-independent?
			onlyForOS: "windows",
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			if tc.onlyForOS != "" && tc.onlyForOS != runtime.GOOS {
				t.Skipf("Skipping because this test is only for OS {%s}, but have {%s}",
					tc.onlyForOS, runtime.GOOS)
				return
			}

			got, err := sqlite3.MungeLocation(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, got)

			// MungeLocation must be idempotent: connect-time resolution
			// (driver.ResolveSourceSecrets) munges resolved placeholder
			// locations that may already be in canonical form (gh #798).
			again, err := sqlite3.MungeLocation(got)
			require.NoError(t, err)
			require.Equal(t, got, again, "MungeLocation must be idempotent")
		})
	}
}

// TestPlaceholderLocation_Connect verifies end-to-end that a source
// whose stored location is a placeholder resolving to a bare file path
// connects successfully (gh #798). Before the fix, resolution spliced
// the secret value without munging, and the driver rejected the bare
// path with: invalid sqlite3 location: missing "sqlite3://" prefix.
func TestPlaceholderLocation_Connect(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "gh798.db")
	t.Setenv("SQ_TEST_GH798_DB_PATH", dbPath)

	reg := secret.NewRegistry()
	reg.Register("env", env.NewResolver())

	th := testh.New(t)
	ctx := th.Context

	src := &source.Source{
		Handle:   "@gh798",
		Type:     drivertype.SQLite,
		Location: "${env:SQ_TEST_GH798_DB_PATH}",
	}

	resolved, err := driver.ResolveSourceSecrets(ctx, reg, src)
	require.NoError(t, err)
	require.Equal(t, "sqlite3://"+filepath.ToSlash(dbPath), resolved.Location)

	// SQLite creates the file on open, so Ping succeeds iff the
	// resolved location is in canonical driver form.
	drvr := th.DriverFor(resolved)
	require.NoError(t, drvr.Ping(ctx, resolved, driver.ModeReadWrite))
}

// TestReadOnlyOpen_MissingFile verifies that opening or pinging a SQLite
// source whose file doesn't exist returns an error for a read-only mode,
// and doesn't create the file. A read-write open or ping creates the file,
// which is how "sq add" of a new file works (gh1599).
func TestReadOnlyOpen_MissingFile(t *testing.T) {
	testReadOnlyOpenMissingFile(t, false)
}

func TestReadOnlyOpen_MissingFileURI(t *testing.T) {
	testReadOnlyOpenMissingFile(t, true)
}

var sqliteOpenOps = map[string]func(context.Context, driver.Driver, *source.Source, driver.AccessMode) error{
	"open": func(ctx context.Context, drvr driver.Driver, src *source.Source, mode driver.AccessMode) error {
		grip, err := drvr.Open(ctx, src, mode)
		if err != nil {
			return err
		}
		return grip.Close()
	},
	"ping": func(ctx context.Context, drvr driver.Driver, src *source.Source, mode driver.AccessMode) error {
		return drvr.Ping(ctx, src, mode)
	},
}

func testReadOnlyOpenMissingFile(t *testing.T, asURI bool) {
	t.Helper()

	// Use separate files so that one operation creating a file can't hide
	// whether the other does.
	modes := []driver.AccessMode{driver.ModeReadOnly, driver.ModeReadOnlyExplicit, driver.ModeReadWrite}
	for opName, op := range sqliteOpenOps {
		for _, mode := range modes {
			t.Run(opName+"/"+mode.String(), func(t *testing.T) {
				th := testh.New(t)
				ctx := th.Context
				path := filepath.Join(tu.TempDir(t, "db %2F #1"), "missing.db")
				src := &source.Source{
					Handle:   "@missing_" + stringz.Uniq8(),
					Type:     drivertype.SQLite,
					Location: testSQLiteLocation(path, asURI),
				}
				drvr := th.DriverFor(src)

				err := op(ctx, drvr, src, mode)
				if mode.IsReadOnly() {
					assert.EqualError(t, err, src.Handle+": database file does not exist")
					require.NoFileExists(t, path)
					return
				}

				require.NoError(t, err)
				require.FileExists(t, path)

				// Now that the file exists, a read-only open succeeds.
				grip, err := drvr.Open(ctx, src, driver.ModeReadOnly)
				require.NoError(t, err)
				require.NoError(t, grip.Close())
			})
		}
	}
}

func testSQLiteLocation(path string, asURI bool) string {
	p := filepath.ToSlash(path)
	if asURI {
		u := url.URL{Scheme: "file", Path: p, OmitHost: true}
		return sqlite3.Prefix + u.String()
	}
	return sqlite3.Prefix + p
}

// A connection opened after the initial file check must not recreate a
// database that was removed while the pool was open (gh1623).
func TestReadOnlyOpen_NewConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		suffix string
		uri    bool
	}{
		{name: "path"},
		{name: "file_uri", uri: true},
		{name: "explicit_mode", suffix: "?cache=private&mode=ro"},
		{name: "fragment", suffix: "?tag=one#fragment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			path := filepath.Join(tu.TempDir(t, "db %2F #1"), "test.db")

			// Verify that escaping the path opens this exact database.
			seed, err := sql.Open("sqlite3", path)
			require.NoError(t, err)
			_, err = seed.ExecContext(th.Context, "PRAGMA user_version = 42")
			require.NoError(t, seed.Close())
			require.NoError(t, err)

			loc := testSQLiteLocation(path, tc.uri) + tc.suffix
			src := &source.Source{Handle: "@db", Type: drivertype.SQLite, Location: loc}
			drvr := th.DriverFor(src)
			grip, err := drvr.Open(th.Context, src, driver.ModeReadOnly)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, grip.Close()) })
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			var version int
			require.NoError(t, db.QueryRowContext(th.Context, "PRAGMA user_version").Scan(&version))
			require.Equal(t, 42, version)

			// Close the idle connection from Open so PingContext needs a new one.
			db.SetMaxIdleConns(0)
			require.NoError(t, os.Remove(path))
			assert.Error(t, db.PingContext(th.Context))
			require.NoFileExists(t, path)
		})
	}
}

func TestOpen_Memory(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	for _, dsn := range []string{
		":memory:", "file::memory:?cache=shared", "file:?mode=memory&cache=shared",
		"file:memdb?mode=memory", "memdb?mode=memory",
	} {
		for _, mode := range allAccessModes {
			t.Run(dsn+"/"+mode.String(), func(t *testing.T) {
				th := testh.New(t)
				db := openTestDB(t, th, sqlite3.Prefix+dsn, mode)
				var path string
				const q = "SELECT file FROM pragma_database_list WHERE name = 'main'"
				require.NoError(t, db.QueryRowContext(th.Context, q).Scan(&path))
				require.Empty(t, path)
			})
		}
	}
}

func TestReadOnlyOpen_Errors(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	require.NoError(t, os.WriteFile("private.db", nil, 0o600))
	require.NoError(t, os.Mkdir("private-dir", 0o700))

	for _, tc := range []struct{ name, dsn, want string }{
		{"bad_path", "file:private%zz.db", "@db: invalid SQLite file URI"},
		{"bad_query", "file:private.db?_auth_pass=%zz", "@db: invalid SQLite query parameters"},
		{"memory_query", ":memory:?_auth_pass=%zz", "@db: invalid SQLite query parameters"},
		{"missing_query", "missing.db?tag=file&_auth_pass=private", "@db: database file does not exist"},
		{"query_only", "?tag=private", "@db: missing SQLite database path"},
		{"empty_path", "file://?_auth_pass=private", "@db: missing SQLite database path"},
		{"localhost", "file://localhost?_auth_pass=private", "@db: missing SQLite database path"},
		{"stat", "file:private%00.db", "@db: stat database file"},
		{"directory", "private-dir", "ping @db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			loc := sqlite3.Prefix + tc.dsn
			src := &source.Source{Handle: "@db", Type: drivertype.SQLite, Location: loc}
			err := th.DriverFor(src).Ping(th.Context, src, driver.ModeReadOnly)
			if strings.HasPrefix(tc.dsn, "?") {
				assert.NoFileExists(t, tc.dsn)
			}
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "private")
			require.NotContains(t, err.Error(), "%zz")
		})
	}
}

// A resolved secret can be in the path even when there's no query.
func TestReadOnlyOpen_RedactsPathInLogs(t *testing.T) {
	const marker = "private_path_marker"
	th := testh.New(t)
	path := tu.TempFile(t, marker+".db")
	src := &source.Source{
		Handle:          "@probe",
		Type:            drivertype.SQLite,
		Location:        testSQLiteLocation(path, false),
		SecretsResolved: true,
	}
	drvr := th.DriverFor(src)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := lg.NewContext(th.Context, log)

	t.Run("missing_file", func(t *testing.T) {
		_, err := drvr.Open(ctx, src, driver.ModeReadOnly)
		require.EqualError(t, err, "@probe: database file does not exist")
		require.Contains(t, logs.String(), "level=DEBUG")
		require.NotContains(t, logs.String(), marker)
	})

	t.Run("opening_ping", func(t *testing.T) {
		// A directory passes the file check but fails the opening ping.
		require.NoError(t, os.Mkdir(path, 0o700))
		logs.Reset()
		_, err := drvr.Open(ctx, src, driver.ModeReadOnlyExplicit)
		require.ErrorContains(t, err, "open ping @probe")
		require.Contains(t, logs.String(), "level=ERROR")
		require.NotContains(t, logs.String(), marker)
	})
	require.Equal(t, testSQLiteLocation(path, false), src.Location)
}

func TestReadOnlyOpen_ContextErrors(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3).Clone()
	src.Location += "?_foreign_keys=on"
	drvr := th.DriverFor(src)

	for name, op := range sqliteOpenOps {
		t.Run(name+"/canceled", func(t *testing.T) {
			ctx, cancel := context.WithCancel(th.Context)
			cancel()
			err := op(ctx, drvr, src, driver.ModeReadOnly)
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, "context canceled")
		})
		t.Run(name+"/deadline", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(th.Context, 0)
			defer cancel()
			err := op(ctx, drvr, src, driver.ModeReadOnly)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorContains(t, err, "context deadline exceeded")
		})
	}
}

// Both SQLite and go-sqlite3 can include a resolved query value in an
// error, even when the value belongs to an unexpected parameter.
func TestReadOnlyOpen_RedactsQueryValues(t *testing.T) {
	const (
		marker = "review_marker"
		ref    = "${env:SQ_TEST_SQLITE_VALUE}"
	)
	t.Setenv("SQ_TEST_SQLITE_VALUE", marker)
	reg := secret.NewRegistry()
	reg.Register("env", env.NewResolver())
	path := filepath.Join(tu.TempDir(t), "probe.db")
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	for _, tc := range []struct{ name, query, want string }{
		{"mode", "mode=ro?_auth_pass=" + ref, "invalid SQLite mode"},
		{"cache", "cache=shared?_auth_pass=" + ref, "invalid SQLite cache"},
		{"second_mode", "mode=rw&%6dode=" + ref, "invalid SQLite mode"},
		{"second_cache", "cache=private&cache=" + ref, "invalid SQLite cache"},
		{"vfs", "vfs=bad+%2F" + ref, "no such vfs: " + stringz.Redacted},
		{"vfs_fragment", "mode=ro&vfs=" + ref + "#frag", "no such vfs: " + stringz.Redacted},
		{"vfs_overlap", "tag=+bad&vfs=bad" + ref, "no such vfs:" + stringz.Redacted},
		{"nul", "vfs=" + ref + "%00suffix", "invalid SQLite query parameters"},
		{"fragment_nul", "mode=ro#tail&vfs=bad+%2F" + ref + "%00suffix", "invalid SQLite query parameters"},
		{"driver", "_busy_timeout=bad+%22" + ref, "Invalid _busy_timeout: " + stringz.Redacted},
		{"quoted_overlap", "tag=%22bad&_busy_timeout=bad" + ref, "Invalid _busy_timeout: " + stringz.Redacted},
	} {
		for opName, op := range sqliteOpenOps {
			t.Run(tc.name+"/"+opName, func(t *testing.T) {
				th := testh.New(t)
				src := &source.Source{
					Handle:   "@probe",
					Type:     drivertype.SQLite,
					Location: sqlite3.Prefix + filepath.ToSlash(path) + "?" + tc.query,
				}
				resolved, err := driver.ResolveSourceSecrets(th.Context, reg, src)
				require.NoError(t, err)
				require.Contains(t, resolved.Location, marker)

				var logs bytes.Buffer
				log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
				ctx := lg.NewContext(th.Context, log)
				err = op(ctx, th.DriverFor(resolved), resolved, driver.ModeReadOnly)
				require.Error(t, err)
				require.NotContains(t, err.Error(), marker)
				require.NotContains(t, fmt.Sprintf("%+v", err), marker)
				for _, stack := range errz.Stacks(err) {
					require.NotContains(t, stack.Error.Error(), marker)
				}
				require.NotContains(t, logs.String(), marker)
				require.ErrorContains(t, err, src.Handle)
				require.ErrorContains(t, err, tc.want)
			})
		}
	}
}

func TestReadOnlyOpen_LegacyCache(t *testing.T) {
	th := testh.New(t)
	base := th.Source(sakila.SL3)
	for _, cache := range []string{"true", "false", "FAST"} {
		for opName, op := range sqliteOpenOps {
			t.Run(cache+"/"+opName, func(t *testing.T) {
				src := base.Clone()
				src.Location += "?cache=" + cache
				require.NoError(t, op(th.Context, th.DriverFor(src), src, driver.ModeReadOnly))
			})
		}
	}
}

// openTestDB opens a grip on loc in mode, and returns its DB.
func openTestDB(t *testing.T, th *testh.Helper, loc string, mode driver.AccessMode) *sql.DB {
	t.Helper()
	src := &source.Source{Handle: "@db", Type: drivertype.SQLite, Location: loc}
	grip, err := th.DriverFor(src).Open(th.Context, src, mode)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	return db
}

// newTestDBFile creates a database file with a one-row table t, and returns
// the file's path.
func newTestDBFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(tu.TempDir(t, "db %2F #1"), "test.db")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), "CREATE TABLE t (id INTEGER); INSERT INTO t VALUES (1)")
	require.NoError(t, db.Close())
	require.NoError(t, err)
	return path
}

var allAccessModes = []driver.AccessMode{
	driver.ModeReadWrite, driver.ModeReadOnly, driver.ModeReadOnlyExplicit,
}

// The location's mode param applies whichever way sq opens the source: a
// read-write open of a mode=ro source can read but not write (gh2209).
func TestOpen_ModeParam(t *testing.T) {
	for _, tc := range []struct {
		query    string
		writable bool
	}{
		{"", true},
		{"?mode=rw", true},
		{"?mode=rwc", true},
		{"?mode=ro", false},
		{"?immutable=1", false},
	} {
		for _, asURI := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/uri_%v", tc.query, asURI), func(t *testing.T) {
				th := testh.New(t)
				loc := testSQLiteLocation(newTestDBFile(t), asURI) + tc.query
				db := openTestDB(t, th, loc, driver.ModeReadWrite)

				_, err := db.ExecContext(th.Context, "INSERT INTO t VALUES (2)")
				want := 2
				if !tc.writable {
					require.ErrorContains(t, err, "attempt to write a readonly database")
					want = 1
				} else {
					require.NoError(t, err)
				}

				var got int
				require.NoError(t, db.QueryRowContext(th.Context, "SELECT count(*) FROM t").Scan(&got))
				require.Equal(t, want, got)
			})
		}
	}
}

// An immutable source can be read while another connection has the file
// exclusively locked (gh2209).
func TestOpen_ImmutableIgnoresLock(t *testing.T) {
	for _, mode := range allAccessModes {
		t.Run(mode.String(), func(t *testing.T) {
			th := testh.New(t)
			path := newTestDBFile(t)

			locker, err := sql.Open("sqlite3", path)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, locker.Close()) })
			conn, err := locker.Conn(th.Context)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })
			_, err = conn.ExecContext(th.Context, "BEGIN EXCLUSIVE")
			require.NoError(t, err)

			// Without immutable, the lock blocks the open.
			src := &source.Source{
				Handle:   "@db",
				Type:     drivertype.SQLite,
				Location: testSQLiteLocation(path, false) + "?_busy_timeout=1",
			}
			_, err = th.DriverFor(src).Open(th.Context, src, mode)
			require.ErrorContains(t, err, "database is locked")

			db := openTestDB(t, th, src.Location+"&immutable=1", mode)
			var got int
			require.NoError(t, db.QueryRowContext(th.Context, "SELECT count(*) FROM t").Scan(&got))
			require.Equal(t, 1, got)
		})
	}
}

// Only connections that share a cache can read each other's uncommitted rows.
func TestOpen_CacheParam(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", 1},
		{"?cache=private", 1},
		{"?cache=false", 1},
		{"?cache=FAST", 1},
		{"?cache=shared", 2},
		{"?cache=true", 2},
	} {
		t.Run(tc.query, func(t *testing.T) {
			th := testh.New(t)
			db := openTestDB(t, th, testSQLiteLocation(newTestDBFile(t), false)+tc.query, driver.ModeReadWrite)

			writer, err := db.Conn(th.Context)
			require.NoError(t, err)
			defer func() { require.NoError(t, writer.Close()) }()
			reader, err := db.Conn(th.Context)
			require.NoError(t, err)
			defer func() { require.NoError(t, reader.Close()) }()

			_, err = writer.ExecContext(th.Context, "BEGIN; INSERT INTO t VALUES (2)")
			require.NoError(t, err)
			_, err = reader.ExecContext(th.Context, "PRAGMA read_uncommitted = 1")
			require.NoError(t, err)
			var got int
			require.NoError(t, reader.QueryRowContext(th.Context, "SELECT count(*) FROM t").Scan(&got))
			require.Equal(t, tc.want, got)
			_, err = writer.ExecContext(th.Context, "ROLLBACK")
			require.NoError(t, err)
		})
	}
}

// Connections that share a cache also share its access mode. A read-only
// source must not share one with a writable source for the same file, or
// whichever is opened first decides whether both can write (gh2209).
func TestOpen_CacheSharedReadOnly(t *testing.T) {
	for _, param := range []string{"mode=ro", "immutable=1"} {
		for _, roFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ro_first_%v", param, roFirst), func(t *testing.T) {
				th := testh.New(t)
				rwLoc := testSQLiteLocation(newTestDBFile(t), false) + "?cache=shared"
				roLoc := rwLoc + "&" + param

				var rw, ro *sql.DB
				if roFirst {
					ro = openTestDB(t, th, roLoc, driver.ModeReadWrite)
					rw = openTestDB(t, th, rwLoc, driver.ModeReadWrite)
				} else {
					rw = openTestDB(t, th, rwLoc, driver.ModeReadWrite)
					ro = openTestDB(t, th, roLoc, driver.ModeReadWrite)
				}

				_, err := ro.ExecContext(th.Context, "INSERT INTO t VALUES (2)")
				require.ErrorContains(t, err, "attempt to write a readonly database")
				_, err = rw.ExecContext(th.Context, "INSERT INTO t VALUES (3)")
				require.NoError(t, err)
			})
		}
	}
}

// A read-write open creates a missing file only if the location's mode
// allows it (gh2209).
func TestReadWriteOpen_MissingFile(t *testing.T) {
	for _, tc := range []struct {
		query  string
		create bool
	}{
		{"", true},
		{"?mode=rwc", true},
		{"?mode=rw", false},
		{"?mode=ro", false},
		{"?immutable=0", true},
		{"?immutable=1", false},
		{"?mode=rwc&immutable=yes", false},
	} {
		for opName, op := range sqliteOpenOps {
			t.Run(tc.query+"/"+opName, func(t *testing.T) {
				th := testh.New(t)
				path := filepath.Join(tu.TempDir(t, "db %2F #1"), "missing.db")
				src := &source.Source{
					Handle:   "@db",
					Type:     drivertype.SQLite,
					Location: testSQLiteLocation(path, false) + tc.query,
				}
				err := op(th.Context, th.DriverFor(src), src, driver.ModeReadWrite)
				if tc.create {
					require.NoError(t, err)
					require.FileExists(t, path)
					return
				}
				require.EqualError(t, err, "@db: database file does not exist")
				require.NoFileExists(t, path)
			})
		}
	}
}

func TestSQLQuery_Whitespace(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3Whitespace)

	sink, err := th.QuerySQL(src, nil, `SELECT * FROM "film actor"`)
	require.NoError(t, err)
	require.Equal(t, sakila.TblFilmActorCount, len(sink.Recs))

	sink, err = th.QuerySQL(src, nil, `SELECT * FROM "actor"`)
	require.NoError(t, err)
	require.Equal(t, "first name", sink.RecMeta[1].Name())
	require.Equal(t, "first name", sink.RecMeta[1].MungedName())
	require.Equal(t, "last name", sink.RecMeta[2].Name())
	require.Equal(t, "last name", sink.RecMeta[2].MungedName())
}

func TestDriveri_AlterTableColumnKinds(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	ogTbl := &schema.Table{
		Name:          "og_table",
		PKColName:     "",
		AutoIncrement: false,
		Cols:          nil,
	}

	ogColName := &schema.Column{
		Name:    "name",
		Table:   ogTbl,
		Kind:    kind.Text,
		NotNull: true,
	}
	ogColAge := &schema.Column{
		Name:    "age",
		Table:   ogTbl,
		Kind:    kind.Int,
		NotNull: true,
	}
	ogColWeight := &schema.Column{
		Name:    "weight",
		Table:   ogTbl,
		Kind:    kind.Int,
		NotNull: true,
	}

	ogTbl.Cols = []*schema.Column{ogColName, ogColAge, ogColWeight}
	grip := th.Open(src)

	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	err = drvr.CreateTable(th.Context, db, ogTbl)
	require.NoError(t, err)

	gotTblMeta, err := grip.TableMetadata(th.Context, ogTbl.Name)
	require.NoError(t, err)
	require.Equal(t, 3, len(gotTblMeta.Columns))
	require.Equal(t, kind.Int, gotTblMeta.Column("age").Kind)
	require.Equal(t, kind.Int, gotTblMeta.Column("weight").Kind)

	alterColNames := []string{"age", "weight"}
	alterColKinds := []kind.Kind{kind.Text, kind.Float}

	err = drvr.AlterTableColumnKinds(th.Context, db, ogTbl.Name, alterColNames, alterColKinds)
	require.NoError(t, err)

	gotTblMeta, err = grip.TableMetadata(th.Context, ogTbl.Name)
	require.NoError(t, err)
	require.Equal(t, 3, len(gotTblMeta.Columns))
	require.Equal(t, kind.Text.String(), gotTblMeta.Column("age").Kind.String())
	require.Equal(t, kind.Float.String(), gotTblMeta.Column("weight").Kind.String())
}

func TestDriveri_AlterTableColumnKinds_RealText(t *testing.T) {
	th := testh.New(t)
	grip, err := th.Grips().OpenEphemeral(th.Context)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `CREATE TABLE t (id, "a""b" REAL, c NUMERIC);
		INSERT INTO t VALUES (1, -2175.9952394839715, 9007199254740993), (2, NULL, 0.1234567890123456)`)
	require.NoError(t, err)
	require.NoError(t, grip.SQLDriver().AlterTableColumnKinds(th.Context, db, "t",
		[]string{`a"b`, "c"}, []kind.Kind{kind.Text, kind.Text}))
	var a, c string
	require.NoError(t, db.QueryRowContext(th.Context, `SELECT "a""b", c FROM t WHERE id = 1`).Scan(&a, &c))
	require.Equal(t, "-2175.9952394839715", a)
	require.Equal(t, "9007199254740993", c)
	require.NoError(t, db.QueryRowContext(th.Context, `SELECT c FROM t WHERE id = 2 AND "a""b" IS NULL`).Scan(&c))
	require.Equal(t, "0.1234567890123456", c)
}

// TestDriveri_AlterTableColumnKinds_QuotedIdentifier reproduces gh752: a
// column declared with a non-double-quote SQLite identifier-quote style
// (square brackets, backticks, or single quotes) used to fail the lookup in
// AlterTableColumnKinds because sqlparser.ColDef.Name only stripped
// double-quotes. The shared parser now strips all four legal styles.
func TestDriveri_AlterTableColumnKinds_QuotedIdentifier(t *testing.T) {
	testCases := []struct {
		name    string
		colDecl string
	}{
		{name: "double_quote", colDecl: `"age" INTEGER NOT NULL`},
		{name: "single_quote", colDecl: `'age' INTEGER NOT NULL`},
		{name: "backtick", colDecl: "`age` INTEGER NOT NULL"},
		{name: "square_brackets", colDecl: `[age] INTEGER NOT NULL`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := &source.Source{
				Handle:   "@test",
				Type:     drivertype.SQLite,
				Location: "sqlite3://" + tu.TempFile(t, "test.db"),
			}

			grip := th.Open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			_, err = db.ExecContext(th.Context, `CREATE TABLE example (`+tc.colDecl+`)`)
			require.NoError(t, err)

			err = drvr.AlterTableColumnKinds(th.Context, db, "example",
				[]string{"age"}, []kind.Kind{kind.Text})
			require.NoError(t, err)

			md, err := grip.TableMetadata(th.Context, "example")
			require.NoError(t, err)
			require.Equal(t, kind.Text.String(), md.Column("age").Kind.String())
		})
	}
}

// TestDriveri_AlterTruncate_EmbeddedQuoteIdentifier reproduces gh821: the
// AlterTableRename, AlterTableRenameColumn, AlterTableAddColumn, and Truncate
// paths used %q for SQL identifier quoting, which emits Go backslash escaping
// that SQLite rejects for names containing a double quote (e.g. a we"ird table,
// creatable from a CSV header). Each path must use SQL double-quote escaping.
func TestDriveri_AlterTruncate_EmbeddedQuoteIdentifier(t *testing.T) {
	const (
		tblName = `we"ird`
		colName = `na"me`
	)

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = db.ExecContext(th.Context,
		fmt.Sprintf("CREATE TABLE %s (id INTEGER)", stringz.DoubleQuote(tblName)))
	require.NoError(t, err)

	// AlterTableAddColumn: add a column whose name also contains a quote.
	require.NoError(t, drvr.AlterTableAddColumn(th.Context, db, tblName, colName, kind.Text))

	// AlterTableRenameColumn: rename the quoted column to another quoted name.
	const renamedCol = `re"named`
	require.NoError(t, drvr.AlterTableRenameColumn(th.Context, db, tblName, colName, renamedCol))

	md, err := grip.TableMetadata(th.Context, tblName)
	require.NoError(t, err)
	require.Len(t, md.Columns, 2)
	require.Equal(t, renamedCol, md.Columns[1].Name)

	// Truncate: insert a row, then delete all rows via the truncate path.
	_, err = db.ExecContext(th.Context,
		fmt.Sprintf("INSERT INTO %s (id) VALUES (1)", stringz.DoubleQuote(tblName)))
	require.NoError(t, err)
	affected, err := drvr.Truncate(th.Context, src, tblName, false)
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)

	// AlterTableRename: rename the quoted table to another quoted name.
	const newName = `we"ird2`
	require.NoError(t, drvr.AlterTableRename(th.Context, db, tblName, newName))
	exists, err := drvr.TableExists(th.Context, db, newName)
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = drvr.TableExists(th.Context, db, tblName)
	require.NoError(t, err)
	require.False(t, exists)
}

// TestDriveri_AlterTableColumnKinds_EscapedQuoteColumnName reproduces gh789
// case 1: a column literally named my"col (declared in DDL as "my""col")
// failed the column lookup in AlterTableColumnKinds because trimIdentQuotes
// stripped only the outer quote pair without collapsing the doubled escape,
// so ColDef.Name was my""col and never matched. Reachable e.g. from a CSV
// header containing a double quote.
func TestDriveri_AlterTableColumnKinds_EscapedQuoteColumnName(t *testing.T) {
	testCases := []struct {
		name    string
		colDecl string
		colName string
	}{
		{
			name:    "double_quote_escaped",
			colDecl: `"my""col" INTEGER NOT NULL`,
			colName: `my"col`,
		},
		{
			name:    "backtick_escaped",
			colDecl: "`my``col` INTEGER NOT NULL",
			colName: "my`col",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := &source.Source{
				Handle:   "@test",
				Type:     drivertype.SQLite,
				Location: "sqlite3://" + tu.TempFile(t, "test.db"),
			}

			grip := th.Open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			_, err = db.ExecContext(th.Context, `CREATE TABLE example (`+tc.colDecl+`)`)
			require.NoError(t, err)

			err = drvr.AlterTableColumnKinds(th.Context, db, "example",
				[]string{tc.colName}, []kind.Kind{kind.Text})
			require.NoError(t, err)

			md, err := grip.TableMetadata(th.Context, "example")
			require.NoError(t, err)
			require.Len(t, md.Columns, 1)
			require.Equal(t, tc.colName, md.Columns[0].Name)
			require.Equal(t, kind.Text.String(), md.Columns[0].Kind.String())
		})
	}
}

// TestDriveri_AlterTableColumnKinds_SingleQuotedTableName reproduces gh789
// case 2: an externally created database whose stored DDL reads
// CREATE TABLE 'actor' (...) (a form SQLite accepts) failed table-identifier
// extraction because the lexer tokenizes single-quoted names as
// STRING_LITERAL, which ExtractTableIdentFromCreateTableStmt didn't accept.
func TestDriveri_AlterTableColumnKinds_SingleQuotedTableName(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	// Execute exactly this SQL so sqlite_master stores the single-quoted
	// form verbatim.
	_, err = db.ExecContext(th.Context, `CREATE TABLE 'actor' (actor_id INTEGER NOT NULL)`)
	require.NoError(t, err)

	err = drvr.AlterTableColumnKinds(th.Context, db, "actor",
		[]string{"actor_id"}, []kind.Kind{kind.Text})
	require.NoError(t, err)

	md, err := grip.TableMetadata(th.Context, "actor")
	require.NoError(t, err)
	require.Len(t, md.Columns, 1)
	require.Equal(t, kind.Text.String(), md.Column("actor_id").Kind.String())
}

// TestDriveri_CopyTable_SingleQuotedTableName is the CopyTable counterpart
// of gh789 case 2: copying a table whose stored DDL uses the single-quoted
// form CREATE TABLE 'actor' (...) must succeed.
func TestDriveri_CopyTable_SingleQuotedTableName(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = db.ExecContext(th.Context, `CREATE TABLE 'actor' (actor_id INTEGER NOT NULL)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `INSERT INTO actor (actor_id) VALUES (1), (2)`)
	require.NoError(t, err)

	copied, err := drvr.CopyTable(th.Context, db,
		tablefq.From("actor"), tablefq.From("actor_copy"), true)
	require.NoError(t, err)
	require.Equal(t, int64(2), copied)

	md, err := grip.TableMetadata(th.Context, "actor_copy")
	require.NoError(t, err)
	require.Len(t, md.Columns, 1)
	require.Equal(t, "actor_id", md.Columns[0].Name)
}

// TestDriveri_AlterTableColumnKinds_ColumnNamePrefixesType reproduces
// gh750: a column whose name shares its declared-case prefix with the
// type token (e.g. `text_data text`) caused the old
// `strings.Replace(colDef.Raw, colDef.RawType, wantType, 1)` to clobber
// the name's prefix instead of the actual type. The offset-based rewrite
// targets the parsed RawType position directly, so the name is
// preserved.
func TestDriveri_AlterTableColumnKinds_ColumnNamePrefixesType(t *testing.T) {
	testCases := []struct {
		name    string
		colDecl string
		colName string
	}{
		{
			// Name and type both lowercase, name is the type's prefix.
			name:    "lowercase_prefix",
			colDecl: `text_data text NOT NULL`,
			colName: "text_data",
		},
		{
			// Name and type both uppercase, name is the type's prefix.
			name:    "uppercase_prefix",
			colDecl: `TEXT_DATA TEXT NOT NULL`,
			colName: "TEXT_DATA",
		},
		{
			// Square-bracket quoted name that contains the type token.
			name:    "bracket_quoted_prefix",
			colDecl: `[TEXT_DATA] TEXT NOT NULL`,
			colName: "TEXT_DATA",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := &source.Source{
				Handle:   "@test",
				Type:     drivertype.SQLite,
				Location: "sqlite3://" + tu.TempFile(t, "test.db"),
			}

			grip := th.Open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			_, err = db.ExecContext(th.Context, `CREATE TABLE collide (`+tc.colDecl+`)`)
			require.NoError(t, err)

			err = drvr.AlterTableColumnKinds(th.Context, db, "collide",
				[]string{tc.colName}, []kind.Kind{kind.Int})
			require.NoError(t, err)

			md, err := grip.TableMetadata(th.Context, "collide")
			require.NoError(t, err)
			require.Len(t, md.Columns, 1, "the column should still exist after alter")
			require.Equal(t, tc.colName, md.Columns[0].Name,
				"the column name must survive the alter; substring-replace would have clobbered it")
			require.Equal(t, kind.Int.String(), md.Column(tc.colName).Kind.String())
		})
	}
}

// TestDriveri_AlterTableColumnKinds_PreservesAutoincrementSeq reproduces
// gh757: the table-rebuild dance in AlterTableColumnKinds dropped the
// original table, which removed its sqlite_sequence row, so AUTOINCREMENT
// restarted from MAX(rowid)+1 instead of seq+1. With rows previously
// deleted from the high end, the next insert silently reused their ids.
func TestDriveri_AlterTableColumnKinds_PreservesAutoincrementSeq(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = db.ExecContext(th.Context,
		`CREATE TABLE seq_tbl (id INTEGER PRIMARY KEY AUTOINCREMENT, val INTEGER NOT NULL)`)
	require.NoError(t, err)

	for i := 1; i <= 10; i++ {
		_, err = db.ExecContext(th.Context, `INSERT INTO seq_tbl (val) VALUES (?)`, i)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(th.Context, `DELETE FROM seq_tbl WHERE id > 5`)
	require.NoError(t, err)

	var seq, maxID int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT seq FROM sqlite_sequence WHERE name='seq_tbl'`).Scan(&seq))
	require.Equal(t, int64(10), seq)
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT MAX(id) FROM seq_tbl`).Scan(&maxID))
	require.Equal(t, int64(5), maxID)

	require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, "seq_tbl",
		[]string{"val"}, []kind.Kind{kind.Text}))

	res, err := db.ExecContext(th.Context, `INSERT INTO seq_tbl (val) VALUES ('post-alter')`)
	require.NoError(t, err)
	newID, err := res.LastInsertId()
	require.NoError(t, err)
	require.Equal(t, int64(11), newID,
		"AUTOINCREMENT must continue from the preserved sequence (seq+1), not MAX(rowid)+1")
}

// TestDriveri_AlterTableColumnKinds_AutoincrementSeqEmptiedTable covers the
// gh757 fix for a fully-emptied AUTOINCREMENT table: every row is deleted
// before the rebuild, so the copy moves zero rows, yet the preserved
// sequence must still dictate the next id. Guards against a restore
// implementation that only works when the copy carries rows across.
func TestDriveri_AlterTableColumnKinds_AutoincrementSeqEmptiedTable(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = db.ExecContext(th.Context,
		`CREATE TABLE seq_tbl (id INTEGER PRIMARY KEY AUTOINCREMENT, val INTEGER NOT NULL)`)
	require.NoError(t, err)

	for i := 1; i <= 10; i++ {
		_, err = db.ExecContext(th.Context, `INSERT INTO seq_tbl (val) VALUES (?)`, i)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(th.Context, `DELETE FROM seq_tbl`)
	require.NoError(t, err)

	var seq int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT seq FROM sqlite_sequence WHERE name='seq_tbl'`).Scan(&seq))
	require.Equal(t, int64(10), seq)

	require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, "seq_tbl",
		[]string{"val"}, []kind.Kind{kind.Text}))

	res, err := db.ExecContext(th.Context, `INSERT INTO seq_tbl (val) VALUES ('post-alter')`)
	require.NoError(t, err)
	newID, err := res.LastInsertId()
	require.NoError(t, err)
	require.Equal(t, int64(11), newID,
		"AUTOINCREMENT must continue from the preserved sequence even when the table was emptied")
}

// TestDriveri_AlterTableColumnKinds_AutoincrementSeqNeighborUntouched covers
// two gh757 hazards in one: altering a plain (non-AUTOINCREMENT) table must
// succeed when the database's sqlite_sequence table exists but has no row
// for the altered table, and the rebuild must not disturb the sqlite_sequence
// rows of neighboring tables.
func TestDriveri_AlterTableColumnKinds_AutoincrementSeqNeighborUntouched(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = db.ExecContext(th.Context,
		`CREATE TABLE seqful (id INTEGER PRIMARY KEY AUTOINCREMENT, val INTEGER NOT NULL)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `INSERT INTO seqful (val) VALUES (1), (2), (3)`)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context, `CREATE TABLE plain (val INTEGER NOT NULL)`)
	require.NoError(t, err)

	require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, "plain",
		[]string{"val"}, []kind.Kind{kind.Text}),
		"altering a table with no sqlite_sequence row must succeed")

	var seqfulSeq int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT seq FROM sqlite_sequence WHERE name='seqful'`).Scan(&seqfulSeq))
	require.Equal(t, int64(3), seqfulSeq,
		"the neighboring table's sqlite_sequence row must survive the rebuild untouched")

	var n int
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT COUNT(*) FROM sqlite_sequence WHERE name='plain'`).Scan(&n))
	require.Equal(t, 0, n, "no sqlite_sequence row should be invented for a plain table")
}

// TestDriveri_CopyTable_TableIdentInDefaultLiteral verifies that CopyTable
// rewrites only the table identifier and leaves a substring-matching
// occurrence inside a column DEFAULT expression untouched. Regression
// safeguard for gh750's offset-based identifier rewrite.
func TestDriveri_CopyTable_TableIdentInDefaultLiteral(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	// Source table "actor" with a column whose DEFAULT literal contains
	// the substring "actor".
	_, err = db.ExecContext(th.Context,
		`CREATE TABLE actor (id INTEGER, tag TEXT DEFAULT 'actor_tag')`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `INSERT INTO actor (id) VALUES (1)`)
	require.NoError(t, err)

	_, err = drvr.CopyTable(th.Context, db,
		tablefq.T{Table: "actor"}, tablefq.T{Table: "actor_bak"}, true)
	require.NoError(t, err)

	// Destination table exists; the DEFAULT literal's 'actor_tag'
	// substring must have been preserved (not rewritten to 'actor_bak_tag').
	_, err = db.ExecContext(th.Context, `INSERT INTO actor_bak (id) VALUES (2)`)
	require.NoError(t, err)
	var tag string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT tag FROM actor_bak WHERE id=2`).Scan(&tag))
	require.Equal(t, "actor_tag", tag,
		"the DEFAULT literal must not be rewritten by the table-identifier substitution")
}

// openSqliteForFKTest opens a fresh sqlite3 source with a connection
// pinned to a single underlying connection. Pinning is load-bearing for
// FK enforcement assertions: PRAGMA foreign_keys is per-connection in
// SQLite, and without SetMaxOpenConns(1) subsequent ExecContext calls
// might land on a different pool connection where the PRAGMA was never
// set.
func openSqliteForFKTest(t *testing.T) (*testh.Helper, *sql.DB, driver.SQLDriver) {
	t.Helper()
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	_, err = db.ExecContext(th.Context, `PRAGMA foreign_keys = ON`)
	require.NoError(t, err)
	return th, db, grip.SQLDriver()
}

// assertSelfFKRewritten parses destDDL via the sqlparser and asserts
// every REFERENCES target's dequoted name equals dstName (and not
// srcName), regardless of which of SQLite's four identifier-quote styles
// (double-quote, single-quote, backtick, square brackets) the source
// DDL carried. A naive substring check would silently miss a leftover
// source ref written in a quote style not covered by the check.
//
// Only valid for tests whose source DDL contains self-FKs and no
// cross-table FKs.
func assertSelfFKRewritten(t *testing.T, destDDL, srcName, dstName string) {
	t.Helper()
	refs, err := sqlparser.ExtractForeignTableRefsFromCreateTableStmt(destDDL)
	require.NoError(t, err, "destination DDL must parse: %s", destDDL)
	require.NotEmpty(t, refs,
		"destination DDL should still carry at least one REFERENCES clause: %s", destDDL)
	for _, r := range refs {
		require.False(t, strings.EqualFold(r.Table, srcName),
			"REFERENCES must no longer name the source %q (got %q in %s)",
			srcName, r.RawTable, destDDL)
		require.True(t, strings.EqualFold(r.Table, dstName),
			"REFERENCES must name the destination %q (got %q in %s)",
			dstName, r.RawTable, destDDL)
	}
}

// TestDriveri_CopyTable_RewritesSelfFK verifies gh759: a CREATE TABLE
// with a self-referential FOREIGN KEY (REFERENCES <src>(...)) must have
// the FK target rewritten to the destination, so the destination's FKs
// resolve against itself rather than the source.
func TestDriveri_CopyTable_RewritesSelfFK(t *testing.T) {
	testCases := []struct {
		name string
		// ddl is the source CREATE TABLE; %[1]s is the source table name,
		// %[2]s is the FK-target identifier form (so the case_mismatch case
		// can declare the source as `actor` but REFERENCE `Actor`).
		ddl        string
		fkTargetFn func(srcName string) string // produces the REFERENCES target as it appears in ddl.
	}{
		{
			name:       "column_constraint_unquoted",
			ddl:        `CREATE TABLE %[1]s (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES %[2]s(id))`,
			fkTargetFn: func(s string) string { return s },
		},
		{
			name:       "column_constraint_quoted",
			ddl:        `CREATE TABLE "%[1]s" (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES "%[2]s"(id))`,
			fkTargetFn: func(s string) string { return s },
		},
		{
			name: "table_constraint",
			ddl: `CREATE TABLE %[1]s (id INTEGER PRIMARY KEY, parent_id INTEGER, ` +
				`FOREIGN KEY(parent_id) REFERENCES %[2]s(id))`,
			fkTargetFn: func(s string) string { return s },
		},
		{
			// Source is `actor`, FK target is `Actor`; the driver predicate
			// matches them case-insensitively per SQLite's identifier rules.
			name:       "case_mismatch_fk_target",
			ddl:        `CREATE TABLE %[1]s (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES %[2]s(id))`,
			fkTargetFn: func(s string) string { return strings.ToUpper(s[:1]) + s[1:] },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th, db, drvr := openSqliteForFKTest(t)

			const srcName, dstName = "actor", "actor_bak"
			_, err := db.ExecContext(th.Context,
				fmt.Sprintf(tc.ddl, srcName, tc.fkTargetFn(srcName)))
			require.NoError(t, err)
			// Seed the source with id=1 so we can verify the destination FK
			// does NOT resolve to it after the copy.
			_, err = db.ExecContext(th.Context,
				fmt.Sprintf(`INSERT INTO %q (id) VALUES (1)`, srcName))
			require.NoError(t, err)

			_, err = drvr.CopyTable(th.Context, db,
				tablefq.T{Table: srcName}, tablefq.T{Table: dstName}, false)
			require.NoError(t, err)

			var destDDL string
			require.NoError(t, db.QueryRowContext(th.Context,
				`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, dstName).Scan(&destDDL))
			assertSelfFKRewritten(t, destDDL, srcName, dstName)

			// Runtime check: inserting a row whose parent_id points at id=1
			// must fail, because id=1 lives only in the source. If the FK
			// still pointed at the source (the gh759 bug), the insert would
			// succeed.
			_, err = db.ExecContext(th.Context,
				fmt.Sprintf(`INSERT INTO %q (id, parent_id) VALUES (10, 1)`, dstName))
			require.Error(t, err,
				"FK must resolve to the destination; an id present only in the source must not satisfy it")

			// Sanity: a self-referential insert against the destination's own
			// row resolves cleanly.
			_, err = db.ExecContext(th.Context,
				fmt.Sprintf(`INSERT INTO %q (id) VALUES (2)`, dstName))
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context,
				fmt.Sprintf(`INSERT INTO %q (id, parent_id) VALUES (3, 2)`, dstName))
			require.NoError(t, err)
		})
	}
}

// TestDriveri_CopyTable_LeavesCrossFKsAlone verifies the load-bearing
// invariant of gh759: REFERENCES whose target is NOT the source table
// must be left untouched. A regression that inverted the predicate
// would silently re-point cross-table FKs at the destination, a worse
// bug than the original.
func TestDriveri_CopyTable_LeavesCrossFKsAlone(t *testing.T) {
	th, db, drvr := openSqliteForFKTest(t)

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE parent (id INTEGER PRIMARY KEY)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context,
		`CREATE TABLE actor (`+
			`id INTEGER PRIMARY KEY, `+
			`parent_id INTEGER REFERENCES actor(id), `+
			`other_id INTEGER REFERENCES parent(id))`)
	require.NoError(t, err)

	_, err = drvr.CopyTable(th.Context, db,
		tablefq.T{Table: "actor"}, tablefq.T{Table: "actor_bak"}, false)
	require.NoError(t, err)

	var destDDL string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, "actor_bak").Scan(&destDDL))

	require.True(t,
		strings.Contains(destDDL, `REFERENCES actor_bak(`) ||
			strings.Contains(destDDL, `REFERENCES "actor_bak"(`),
		"self-FK must be rewritten to actor_bak, got: %s", destDDL)
	require.True(t,
		strings.Contains(destDDL, `REFERENCES parent(`) ||
			strings.Contains(destDDL, `REFERENCES "parent"(`),
		"cross-table FK to parent must be preserved, got: %s", destDDL)
}

// TestDriveri_CopyTable_MultipleSelfFKs verifies every self-FK in a
// table with more than one REFERENCES <src>(...) is rewritten; guards
// against a regression that returned after the first match.
func TestDriveri_CopyTable_MultipleSelfFKs(t *testing.T) {
	th, db, drvr := openSqliteForFKTest(t)

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE actor (`+
			`id INTEGER PRIMARY KEY, `+
			`parent_id INTEGER REFERENCES actor(id), `+
			`buddy_id INTEGER REFERENCES actor(id))`)
	require.NoError(t, err)

	_, err = drvr.CopyTable(th.Context, db,
		tablefq.T{Table: "actor"}, tablefq.T{Table: "actor_bak"}, false)
	require.NoError(t, err)

	var destDDL string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, "actor_bak").Scan(&destDDL))

	require.Equal(t, 2,
		strings.Count(destDDL, `REFERENCES actor_bak(`)+
			strings.Count(destDDL, `REFERENCES "actor_bak"(`),
		"both self-FKs must point at actor_bak, got: %s", destDDL)
	require.False(t,
		strings.Contains(destDDL, `REFERENCES actor(`) ||
			strings.Contains(destDDL, `REFERENCES "actor"(`),
		"no self-FK may still point at the source, got: %s", destDDL)
}

// TestDriveri_CopyTable_CompositeSelfFK verifies composite-column
// FOREIGN KEY(a, b) REFERENCES self(x, y) is rewritten to point at the
// destination, with the column lists left intact.
func TestDriveri_CopyTable_CompositeSelfFK(t *testing.T) {
	th, db, drvr := openSqliteForFKTest(t)

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE link (`+
			`a INTEGER, b INTEGER, x INTEGER, y INTEGER, `+
			`PRIMARY KEY (x, y), `+
			`FOREIGN KEY(a, b) REFERENCES link(x, y))`)
	require.NoError(t, err)

	_, err = drvr.CopyTable(th.Context, db,
		tablefq.T{Table: "link"}, tablefq.T{Table: "link_bak"}, false)
	require.NoError(t, err)

	var destDDL string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, "link_bak").Scan(&destDDL))

	require.True(t,
		strings.Contains(destDDL, `REFERENCES link_bak(x, y)`) ||
			strings.Contains(destDDL, `REFERENCES "link_bak"(x, y)`),
		"composite FK must be rewritten to link_bak with parent columns preserved, got: %s",
		destDDL)
	require.False(t, strings.Contains(destDDL, `REFERENCES link(`),
		"composite FK must no longer point at link, got: %s", destDDL)
}

// TestDriveri_CopyTable_SchemaQualifiedDest verifies that a destination
// with an explicit schema (e.g. "main"."actor_bak") rewrites the CREATE
// TABLE identifier with the dotted form but the self-FK REFERENCES
// target as a bare table token. SQLite's foreign_table grammar rule is
// a single any_name; emitting "schema"."tbl" as a REFERENCES target
// produces a syntax error from the runtime.
//
// The load-bearing catch is the first require.NoError on CopyTable: a
// regression that reused the schema-qualified destQuoted on the FK
// edits would surface as a CREATE TABLE syntax error before any of the
// downstream assertions run. The structural assertSelfFKRewritten and
// the NotContains "main"."actor_bak" assertion lock the post-fix form;
// the runtime FK enforcement at the end confirms the rewritten FK
// still binds.
func TestDriveri_CopyTable_SchemaQualifiedDest(t *testing.T) {
	th, db, drvr := openSqliteForFKTest(t)

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE actor (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES actor(id))`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `INSERT INTO actor (id) VALUES (1)`)
	require.NoError(t, err)

	_, err = drvr.CopyTable(th.Context, db,
		tablefq.T{Table: "actor"},
		tablefq.T{Schema: "main", Table: "actor_bak"},
		false)
	require.NoError(t, err, "CopyTable to a schema-qualified destination must succeed")

	var destDDL string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, "actor_bak").Scan(&destDDL))
	assertSelfFKRewritten(t, destDDL, "actor", "actor_bak")
	require.NotContains(t, destDDL, `REFERENCES "main"."actor_bak"`,
		"REFERENCES target must be unqualified per the SQLite grammar, got: %s", destDDL)

	// Runtime: FK still enforces against the destination.
	_, err = db.ExecContext(th.Context,
		`INSERT INTO actor_bak (id, parent_id) VALUES (10, 1)`)
	require.Error(t, err, "FK must enforce against the destination row set")
}

// TestDriveri_CopyTable_PreservesOnDeleteCascade is the runtime sibling
// of the sqlparser-level PreservesActionClauses test: verifies that a
// self FK with ON DELETE CASCADE round-trips textually through the
// rewrite and still fires against the destination table at runtime.
// Catches a regression class where the rewrite mangles the action clause
// in some way that survives the parser's eyes but breaks SQLite's.
func TestDriveri_CopyTable_PreservesOnDeleteCascade(t *testing.T) {
	th, db, drvr := openSqliteForFKTest(t)

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE actor (`+
			`id INTEGER PRIMARY KEY, `+
			`parent_id INTEGER REFERENCES actor(id) ON DELETE CASCADE)`)
	require.NoError(t, err)

	_, err = drvr.CopyTable(th.Context, db,
		tablefq.T{Table: "actor"}, tablefq.T{Table: "actor_bak"}, false)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context, `INSERT INTO actor_bak (id) VALUES (1)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context,
		`INSERT INTO actor_bak (id, parent_id) VALUES (2, 1)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context,
		`INSERT INTO actor_bak (id, parent_id) VALUES (3, 2)`)
	require.NoError(t, err)

	_, err = db.ExecContext(th.Context, `DELETE FROM actor_bak WHERE id=1`)
	require.NoError(t, err)

	var count int
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT COUNT(*) FROM actor_bak`).Scan(&count))
	require.Equal(t, 0, count,
		"ON DELETE CASCADE must fire on the destination: deleting id=1 should cascade to id=2 and id=3")
}

// TestBusyTimeoutDefault verifies gh699: every sqlite3 connection gets a
// default busy_timeout so that concurrent access waits for locks instead
// of immediately failing with SQLITE_BUSY ("database is locked"). A
// user-supplied _busy_timeout conn param must still win.
func TestBusyTimeoutDefault(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		connStr string
		want    int
	}{
		{name: "default", connStr: "", want: 5000},
		{name: "user_override", connStr: "?_busy_timeout=1234", want: 1234},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			dbPath := tu.TempFile(t, "gh699.db")

			loc, err := sqlite3.MungeLocation("sqlite3://" + filepath.ToSlash(dbPath) + tc.connStr)
			require.NoError(t, err)

			src := &source.Source{
				Handle:   "@gh699_" + tc.name,
				Type:     drivertype.SQLite,
				Location: loc,
			}

			grip := th.Open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)

			var got int
			require.NoError(t, db.QueryRowContext(th.Context, "PRAGMA busy_timeout").Scan(&got))
			require.Equal(t, tc.want, got)
		})
	}
}

// PrepareInsertConn turns off cache spilling only for an insert into the file
// that the query reads, and not in WAL mode, where spilling isn't blocked
// (gh2212).
func TestPrepareInsertConn(t *testing.T) {
	path, otherPath := newTestDBFile(t), newTestDBFile(t)
	link := filepath.Join(tu.TempDir(t), "link.db")
	hasLink := os.Symlink(path, link) == nil // Can need a privilege on Windows.

	loc := testSQLiteLocation(path, false)
	newSrc := func(typ drivertype.Type, loc string) *source.Source {
		return &source.Source{Handle: "@query", Type: typ, Location: loc}
	}
	for _, tc := range []struct {
		name      string
		destQuery string
		querySrc  *source.Source
		wantSpill bool
	}{
		{"same_location", "", newSrc(drivertype.SQLite, loc), false},
		{"same_file_other_params", "", newSrc(drivertype.SQLite, loc+"?mode=ro"), false},
		{"symlink", "", newSrc(drivertype.SQLite, testSQLiteLocation(link, false)), false},
		{"other_file", "", newSrc(drivertype.SQLite, testSQLiteLocation(otherPath, false)), true},
		{"other_driver", "", newSrc(drivertype.CSV, path), true},
		{"wal", "?_journal_mode=WAL", newSrc(drivertype.SQLite, loc), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "symlink" && !hasLink {
				t.Skip("can't create a symlink")
			}
			th := testh.New(t)
			dest := newSrc(drivertype.SQLite, loc+tc.destQuery)
			db := openTestDB(t, th, dest.Location, driver.ModeReadWrite)
			conn, err := db.Conn(th.Context)
			require.NoError(t, err)
			defer func() { require.NoError(t, conn.Close()) }()

			p, ok := th.DriverFor(dest).(driver.InsertConnPreparer)
			require.True(t, ok)
			require.NoError(t, p.PrepareInsertConn(th.Context, conn, dest, tc.querySrc))

			var spill int
			require.NoError(t, conn.QueryRowContext(th.Context, "PRAGMA cache_spill").Scan(&spill))
			require.Equal(t, tc.wantSpill, spill != 0)
		})
	}
}

// TestPrepareInsertConn_SharedCache verifies gh2228: with cache=shared,
// opening another connection to the shared cache does not re-enable
// cache_spill and stall a large insert from the same file.
func TestPrepareInsertConn_SharedCache(t *testing.T) {
	path := newTestDBFile(t)
	th := testh.New(t)
	ctx, cancel := context.WithTimeout(th.Context, 60*time.Second)
	defer cancel()

	loc := testSQLiteLocation(path, false)
	readDB := openTestDB(t, th, loc, driver.ModeReadOnly)
	_, err := readDB.ExecContext(ctx, "CREATE TABLE u(id INT)")
	require.NoError(t, err)

	dest := &source.Source{
		Handle:   "@shared",
		Type:     drivertype.SQLite,
		Location: loc + "?cache=shared&_busy_timeout=2000",
	}
	querySrc := &source.Source{Handle: "@read", Type: drivertype.SQLite, Location: loc}
	writeDB := openTestDB(t, th, dest.Location, driver.ModeReadWrite)
	wconn, err := writeDB.Conn(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, wconn.Close()) }()

	p, ok := th.DriverFor(dest).(driver.InsertConnPreparer)
	require.True(t, ok)
	require.NoError(t, p.PrepareInsertConn(ctx, wconn, dest, querySrc))

	const q = `WITH RECURSIVE c(x) AS (
		SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x<300000
	) SELECT x AS id FROM c, (SELECT count(*) FROM t)`
	rows, err := readDB.QueryContext(ctx, q)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	require.True(t, rows.Next())

	// Opening a second connection to the same shared cache used to turn
	// cache_spill back on for wconn.
	extraDB := openTestDB(t, th, dest.Location, driver.ModeReadWrite)
	econn, err := extraDB.Conn(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, econn.Close()) }()

	var spill int
	require.NoError(t, wconn.QueryRowContext(ctx, "PRAGMA cache_spill").Scan(&spill))
	require.Equal(t, 0, spill, "opening another cache=shared connection must keep cache_spill OFF")

	tx, err := wconn.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO u(id) VALUES (?)")
	require.NoError(t, err)
	for {
		var id int
		require.NoError(t, rows.Scan(&id))
		_, err = stmt.ExecContext(ctx, id)
		require.NoError(t, err)
		if !rows.Next() {
			break
		}
	}
	require.NoError(t, stmt.Close())
	require.NoError(t, tx.Commit())
}

// TestSourceMetadata_Memory verifies that an in-memory database, which has no
// file to measure, has metadata with no size.
func TestSourceMetadata_Memory(t *testing.T) {
	for _, noSchema := range []bool{true, false} {
		t.Run(fmt.Sprintf("no_schema_%v", noSchema), func(t *testing.T) {
			th := testh.New(t)
			path := filepath.Join(tu.TempDir(t), "mem.db")
			src := &source.Source{
				Handle:   "@mem",
				Type:     drivertype.SQLite,
				Location: testSQLiteLocation(path, false) + "?mode=memory",
			}
			grip, err := th.DriverFor(src).Open(th.Context, src, driver.ModeReadOnly)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, grip.Close()) })

			md, err := grip.SourceMetadata(th.Context, noSchema)
			require.NoError(t, err)
			require.Nil(t, md.Size)
			require.Equal(t, "mem.db", md.Name)
			require.Equal(t, "mem.db.main", md.FQName)
			require.Empty(t, md.Tables)
			require.NoFileExists(t, path)
		})
	}
}

// TestSourceMetadata_FileRemoved verifies that metadata for a file-backed
// database still returns an error if the file is gone.
func TestSourceMetadata_FileRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows can't remove an open file")
	}
	th := testh.New(t)
	path := newTestDBFile(t)
	src := &source.Source{Handle: "@db", Type: drivertype.SQLite, Location: testSQLiteLocation(path, false)}
	grip, err := th.DriverFor(src).Open(th.Context, src, driver.ModeReadOnly)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })
	require.NoError(t, os.Remove(path))

	_, err = grip.SourceMetadata(th.Context, true)
	require.ErrorIs(t, err, os.ErrNotExist)
}

// TestSourceMetadata_LocationWithConnParams reproduces gh720: a
// source-level metadata read must succeed when the source location
// carries a connection-string suffix (e.g. ?mode=ro). The previous
// behavior was os.Stat returning "no such file or directory" because
// PathFromLocation passed through the literal "path?mode=ro" string.
func TestSourceMetadata_LocationWithConnParams(t *testing.T) {
	t.Parallel()

	th := testh.New(t)

	dbPath := tu.TempFile(t, "gh720.db")

	// First, create a tiny db with no conn params.
	bootSrc := &source.Source{
		Handle:   "@bootstrap",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + filepath.ToSlash(dbPath),
	}
	bootGrip := th.Open(bootSrc)
	bootDB, err := bootGrip.DB(th.Context)
	require.NoError(t, err)
	_, err = bootDB.ExecContext(th.Context, `CREATE TABLE t (id INTEGER); INSERT INTO t VALUES (1);`)
	require.NoError(t, err)
	require.NoError(t, bootGrip.Close())

	// Now open with ?mode=ro and read source metadata — this used to fail.
	roLoc, err := sqlite3.MungeLocation("sqlite3://" + filepath.ToSlash(dbPath) + "?mode=ro")
	require.NoError(t, err)

	roSrc := &source.Source{
		Handle:   "@ro",
		Type:     drivertype.SQLite,
		Location: roLoc,
	}
	roGrip := th.Open(roSrc)

	md, err := roGrip.SourceMetadata(th.Context, true)
	require.NoError(t, err, "SourceMetadata must succeed even when Location carries ?mode=ro")
	require.Equal(t, "@ro", md.Handle)
	require.NotNil(t, md.Size, "file size should be non-nil")
	require.NotZero(t, *md.Size, "file size should be non-zero")
	require.Equal(t, filepath.Base(dbPath), md.Name)
}

// TestNewScratchSource_SecretsResolved verifies that the scratch
// source is marked SecretsResolved: its Location is a literal file
// path constructed internally (never a placeholder template), so the
// connect path's '$$' unescape must not reinterpret it. Without the
// marker, a scratch path containing a literal '$$' (e.g. a cache dir
// under a directory named with '$$') would be silently rewritten.
func TestNewScratchSource_SecretsResolved(t *testing.T) {
	ctx := testh.New(t).Context
	fpath := filepath.Join(tu.TempDir(t), "scratch$$db.sqlite")

	src, clnup, err := sqlite3.NewScratchSource(ctx, fpath)
	require.NoError(t, err)
	// The scratch DB file is only created on first open, which this
	// test never does, so clnup's file removal may error: ignore it.
	t.Cleanup(func() { _ = clnup() })

	require.True(t, src.SecretsResolved,
		"internally constructed literal locations must be marked resolved")

	resolved, err := driver.ResolveSourceSecrets(ctx, nil, src)
	require.NoError(t, err)
	require.Equal(t, src.Location, resolved.Location,
		"resolution must not alter the literal scratch path")
}

// TestNewScratchSource_RelaxedDurability verifies gh868: the scratch
// (disposable) cache DB is opened with relaxed durability pragmas, so
// large document ingests don't pay a per-INSERT fsync. The params must
// be both present in the Location and actually applied on the connection
// by the underlying driver.
func TestNewScratchSource_RelaxedDurability(t *testing.T) {
	th := testh.New(t)
	fpath := filepath.Join(tu.TempDir(t), "scratch.sqlite")

	// The scratch cleanup func isn't called: it would run before the helper
	// closes the grip, and on Windows can't remove the open file. tu.TempDir
	// removes the file. TestNewScratchSource_CleanupRemovesJournal covers the
	// cleanup func.
	src, _, err := sqlite3.NewScratchSource(th.Context, fpath)
	require.NoError(t, err)

	require.True(t, strings.HasSuffix(src.Location, "?_synchronous=OFF&_journal_mode=MEMORY"),
		"scratch location must carry the relaxed-durability params")

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	// PRAGMA synchronous reports the numeric level: 0 == OFF.
	var sync int
	require.NoError(t, db.QueryRowContext(th.Context, `PRAGMA synchronous`).Scan(&sync))
	require.Zero(t, sync, "synchronous must be OFF (0)")

	var journalMode string
	require.NoError(t, db.QueryRowContext(th.Context, `PRAGMA journal_mode`).Scan(&journalMode))
	require.Equal(t, "memory", strings.ToLower(journalMode), "journal_mode must be MEMORY")
}

// TestNewScratchSource_CleanupRemovesJournal verifies that the scratch
// cleanup func targets SQLite's rollback journal sibling file
// ("<fpath>-journal"), not the bogus "<fpath>/.db-journal" child path it
// used previously. journal_mode=MEMORY means no journal is normally
// created, so this guards the corrected path against regression (gh868).
func TestNewScratchSource_CleanupRemovesJournal(t *testing.T) {
	th := testh.New(t)
	fpath := filepath.Join(tu.TempDir(t), "scratch.sqlite")

	// Simulate an on-disk scratch DB plus a stale rollback journal.
	require.NoError(t, os.WriteFile(fpath, []byte("db"), 0o600))
	journal := fpath + "-journal"
	require.NoError(t, os.WriteFile(journal, []byte("journal"), 0o600))

	_, clnup, err := sqlite3.NewScratchSource(th.Context, fpath)
	require.NoError(t, err)

	require.NoError(t, clnup())
	require.NoFileExists(t, fpath, "scratch DB file must be removed")
	require.NoFileExists(t, journal, "scratch DB journal sibling must be removed")
}

// TestDriveri_CopyTable_CopiesIndexesAndTriggers verifies gh758:
// CopyTable carries the source table's companion objects (indexes and
// triggers, separate sqlite_master rows) across to the destination,
// renamed to "<orig-name>_<dest-table>". The UNIQUE constraint's
// automatic index has NULL sql in sqlite_master and must be skipped by
// the companion rewrite (the rewritten CREATE TABLE recreates it).
// Trigger timing is also load-bearing: the copied trigger must not fire
// on the rows being copied, only on subsequent inserts into the
// destination.
func TestDriveri_CopyTable_CopiesIndexesAndTriggers(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	for _, stmt := range []string{
		`CREATE TABLE src (id INTEGER PRIMARY KEY, name TEXT, email TEXT UNIQUE)`,
		`CREATE TABLE src_log (id INTEGER PRIMARY KEY, msg TEXT)`,
		`CREATE INDEX idx_src_name ON src (name)`,
		`CREATE TRIGGER trg_src_bi BEFORE INSERT ON src BEGIN
			INSERT INTO src_log (msg) VALUES (NEW.name);
		END`,
		`INSERT INTO src (name, email) VALUES ('alice', 'a@x.com'), ('bob', 'b@x.com')`,
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	copied, err := drvr.CopyTable(th.Context, db,
		tablefq.From("src"), tablefq.From("dst"), true)
	require.NoError(t, err)
	require.Equal(t, int64(2), copied)

	// The copied trigger must not have fired on the copied rows: the
	// source inserts logged 2 rows, and the copy must not add more.
	var logCount int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT count(*) FROM src_log`).Scan(&logCount))
	require.Equal(t, int64(2), logCount,
		"copied trigger must not fire on the rows being copied")

	// The explicit index is carried over, renamed, and re-targeted.
	var idxSQL string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_src_name_dst'
			AND tbl_name='dst'`).Scan(&idxSQL))
	require.Contains(t, idxSQL, `"dst"`)
	require.NotContains(t, idxSQL, `ON src`)

	// Exactly one explicit (non-NULL sql) index on the destination: the
	// UNIQUE constraint's automatic index has NULL sql and must not have
	// been duplicated by the companion copy.
	var explicitIdxCount int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name='dst'
			AND sql IS NOT NULL`).Scan(&explicitIdxCount))
	require.Equal(t, int64(1), explicitIdxCount)

	// The UNIQUE constraint itself survives via the CREATE TABLE rewrite.
	_, err = db.ExecContext(th.Context,
		`INSERT INTO dst (name, email) VALUES ('carol', 'a@x.com')`)
	require.Error(t, err, "UNIQUE(email) must be enforced on the destination")

	// The trigger is carried over, renamed, and re-targeted; its body's
	// cross-table reference (src_log) is left untouched.
	var trgSQL string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT sql FROM sqlite_master WHERE type='trigger' AND name='trg_src_bi_dst'
			AND tbl_name='dst'`).Scan(&trgSQL))
	require.Contains(t, trgSQL, `ON "dst"`)
	require.Contains(t, trgSQL, "src_log",
		"cross-table body reference must be preserved")

	// The copied trigger's side effect fires on insert into the destination.
	_, err = db.ExecContext(th.Context,
		`INSERT INTO dst (name, email) VALUES ('dave', 'd@x.com')`)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT count(*) FROM src_log WHERE msg='dave'`).Scan(&logCount))
	require.Equal(t, int64(1), logCount,
		"copied trigger must fire on insert into the destination")

	// The source's companions are untouched: original names, original table.
	var srcCompanionCount int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT count(*) FROM sqlite_master WHERE tbl_name='src'
			AND name IN ('idx_src_name', 'trg_src_bi')`).Scan(&srcCompanionCount))
	require.Equal(t, int64(2), srcCompanionCount)
}

// TestDriveri_CopyTable_TriggerBodySelfRef verifies that a trigger body
// reference to the trigger's own table is rewritten to the destination,
// mirroring CopyTable's self-FK rewrite semantics: the copied trigger
// operates on the copied table, not the source.
func TestDriveri_CopyTable_TriggerBodySelfRef(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	for _, stmt := range []string{
		`CREATE TABLE src (id INTEGER PRIMARY KEY, name TEXT)`,
		`CREATE TRIGGER trg_upper AFTER INSERT ON src BEGIN
			UPDATE src SET name = upper(NEW.name) WHERE id = NEW.id;
		END`,
		`INSERT INTO src (name) VALUES ('alice')`,
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	_, err = drvr.CopyTable(th.Context, db,
		tablefq.From("src"), tablefq.From("dst"), true)
	require.NoError(t, err)

	var trgSQL string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT sql FROM sqlite_master WHERE type='trigger'
			AND name='trg_upper_dst'`).Scan(&trgSQL))
	require.Contains(t, trgSQL, `UPDATE "dst"`,
		"trigger body self-reference must be rewritten to the destination")

	// The copied trigger acts on the destination only.
	_, err = db.ExecContext(th.Context, `INSERT INTO dst (name) VALUES ('bob')`)
	require.NoError(t, err)

	var gotName string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT name FROM dst WHERE name='BOB'`).Scan(&gotName))
	require.Equal(t, "BOB", gotName)

	var srcCount int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT count(*) FROM src`).Scan(&srcCount))
	require.Equal(t, int64(1), srcCount, "source table must be unaffected")
}

// TestDriveri_CopyTable_NoCompanions_StructureOnly is the regression
// guard for the no-companion path: a plain table with copyData=false
// still copies cleanly after the gh758 companion logic landed.
func TestDriveri_CopyTable_NoCompanions_StructureOnly(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = db.ExecContext(th.Context,
		`CREATE TABLE src (id INTEGER PRIMARY KEY, name TEXT)`)
	require.NoError(t, err)

	copied, err := drvr.CopyTable(th.Context, db,
		tablefq.From("src"), tablefq.From("dst"), false)
	require.NoError(t, err)
	require.Equal(t, int64(0), copied)

	var companionCount int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT count(*) FROM sqlite_master WHERE tbl_name='dst'
			AND type IN ('index','trigger')`).Scan(&companionCount))
	require.Equal(t, int64(0), companionCount)
}

func TestDBSemver(t *testing.T) {
	t.Parallel()
	th, src, _, grip, _ := testh.NewWith(t, sakila.SL3)
	v, err := grip.DBSemver(th.Context)
	require.NoError(t, err)
	require.True(t, semver.IsValid(v), "want canonical semver, got %q", v)
	require.NotEqual(t, "v0.0.0", v, "want a real engine version, got degenerate %q", v)

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, v, md.DBSemver, "metadata.Source.DBSemver must match Grip.DBSemver")
}

// TestDriveri_TableExists_CaseInsensitive verifies that TableExists matches
// the table name case-insensitively, as SQLite resolves identifiers. When it
// didn't, inserting into "@src.ACTOR" for an existing table "actor" failed:
// the insert path saw no such table, and its CREATE TABLE then collided with
// the existing one (gh1311).
func TestDriveri_TableExists_CaseInsensitive(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@tblexists_case",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "tblexists_case.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	_, err = db.ExecContext(th.Context, `CREATE TABLE actor (id INTEGER)`)
	require.NoError(t, err)

	for _, name := range []string{"actor", "ACTOR", "Actor"} {
		exists, err := drvr.TableExists(th.Context, db, name)
		require.NoError(t, err)
		require.True(t, exists, name)
	}

	exists, err := drvr.TableExists(th.Context, db, "actor2")
	require.NoError(t, err)
	require.False(t, exists)
}

// TestDriveri_AlterTruncate_CaseInsensitiveName verifies that AlterTableColumnKinds and
// Truncate find a table, and its AUTOINCREMENT counter, when it's named in a
// different case. Truncate deleted the rows but silently kept the counter
// (gh1311).
func TestDriveri_AlterTruncate_CaseInsensitiveName(t *testing.T) {
	t.Parallel()

	const tblName, upperName = "widget", "WIDGET"
	th := testh.New(t)
	ctx := th.Context
	src := &source.Source{
		Handle:   "@alter_truncate_case",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "alter_truncate_case.db"),
	}
	grip := th.Open(src)
	drvr := grip.SQLDriver()
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	insert := fmt.Sprintf(`INSERT INTO %q (n) VALUES (1), (2), (3)`, tblName)
	getSeq := func() int64 {
		var seq int64
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT seq FROM sqlite_sequence WHERE name = ?`, tblName).Scan(&seq))
		return seq
	}
	_, err = db.ExecContext(ctx, fmt.Sprintf(
		`CREATE TABLE %q (id INTEGER PRIMARY KEY AUTOINCREMENT, n INTEGER)`, tblName,
	))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, insert)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %q WHERE id = 3`, tblName))
	require.NoError(t, err)

	// The table keeps its stored name, and its AUTOINCREMENT counter.
	err = drvr.AlterTableColumnKinds(ctx, db, upperName, []string{"n"}, []kind.Kind{kind.Text})
	require.NoError(t, err)
	md, err := grip.TableMetadata(ctx, upperName)
	require.NoError(t, err)
	require.Equal(t, tblName, md.Name)
	require.Equal(t, kind.Text, md.Column("n").Kind)
	require.Equal(t, int64(3), getSeq())

	affected, err := drvr.Truncate(ctx, src, upperName, true)
	require.NoError(t, err)
	require.Equal(t, int64(2), affected)
	require.Equal(t, int64(0), getSeq())
}

// TestDriveri_CopyTable_CaseInsensitiveName verifies that CopyTable
// resolves the source table name case-insensitively, as SQLite resolves
// identifiers, and that it copies companions whose DDL names the table in
// a different case. A source named in a different case failed to read its
// DDL, and a trigger declared "ON WIDGET" for table "widget" was silently
// left out of the copy, because its tbl_name holds the ON clause's spelling
// (gh1311).
func TestDriveri_CopyTable_CaseInsensitiveName(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@copy_case",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "copy_case.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	for _, stmt := range []string{
		`CREATE TABLE widget (id INTEGER)`,
		`CREATE INDEX widget_ix ON Widget (id)`,
		`CREATE TRIGGER widget_ai AFTER INSERT ON WIDGET BEGIN SELECT 1; END`,
		`INSERT INTO widget VALUES (1)`,
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	testCases := []struct {
		from string
		to   string
	}{
		{from: "widget", to: "dst_exact"},
		{from: "WIDGET", to: "dst_upper"},
	}

	for _, tc := range testCases {
		copied, err := drvr.CopyTable(th.Context, db,
			tablefq.From(tc.from), tablefq.From(tc.to), true)
		require.NoError(t, err, tc.from)
		require.Equal(t, int64(1), copied, tc.from)

		var idxCount, trgCount int64
		require.NoError(t, db.QueryRowContext(th.Context,
			`SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name=?
				AND name=?`, tc.to, "widget_ix_"+tc.to).Scan(&idxCount))
		require.Equal(t, int64(1), idxCount, "index not copied from %s", tc.from)
		require.NoError(t, db.QueryRowContext(th.Context,
			`SELECT count(*) FROM sqlite_master WHERE type='trigger' AND tbl_name=?
				AND name=?`, tc.to, "widget_ai_"+tc.to).Scan(&trgCount))
		require.Equal(t, int64(1), trgCount, "trigger not copied from %s", tc.from)
	}
}

// TestDriveri_CopyTable_TriggerAliasNamedLikeTable verifies that copying a
// table leaves alone a trigger body's alias that shares the table's name.
// The alias names another table, so retargeting it, or a column qualifier
// bound to it, at the copy breaks the copied trigger (gh1311).
func TestDriveri_CopyTable_TriggerAliasNamedLikeTable(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@copy_trg_alias",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "copy_trg_alias.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	for _, stmt := range []string{
		`CREATE TABLE widget (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE other (id INTEGER PRIMARY KEY)`,
		`INSERT INTO other VALUES (500)`,
		`CREATE TABLE audit (id INTEGER)`,
		`CREATE TRIGGER widget_ai AFTER INSERT ON widget BEGIN
			INSERT INTO audit SELECT widget.id FROM other AS widget;
			INSERT INTO audit SELECT widget.id + 1000 FROM widget WHERE widget.id = NEW.id;
			INSERT INTO audit SELECT widget.id + 2000 FROM widget LEFT JOIN other ON 1 WHERE widget.id = NEW.id;
		END`,
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	_, err = drvr.CopyTable(th.Context, db, tablefq.From("widget"), tablefq.From("dst"), true)
	require.NoError(t, err)

	// The first statement reads other through its alias. The others read
	// the trigger's own table, which in the copy is dst.
	_, err = db.ExecContext(th.Context, `INSERT INTO dst (id) VALUES (1)`)
	require.NoError(t, err)

	rows, err := db.QueryContext(th.Context, `SELECT id FROM audit ORDER BY id`)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rows.Close() })
	var got []int64
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		got = append(got, id)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int64{500, 1001, 2001}, got)
}

// TestDriveri_CopyTable_TriggerDestNameCaptured verifies that CopyTable
// fails, rather than silently changing what a copied trigger reads, when a
// CTE in the trigger body is named like the destination table: the
// retargeted reference would read the CTE instead of the copy (gh1311).
func TestDriveri_CopyTable_TriggerDestNameCaptured(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@copy_trg_capture",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "copy_trg_capture.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	for _, stmt := range []string{
		`CREATE TABLE widget (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE audit (id INTEGER)`,
		`CREATE TRIGGER widget_ai AFTER INSERT ON widget BEGIN
			INSERT INTO audit SELECT id FROM (WITH dst AS (SELECT 99 AS id) SELECT id FROM widget);
		END`,
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	_, err = drvr.CopyTable(th.Context, db, tablefq.From("widget"), tablefq.From("dst"), true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "a CTE or alias named {dst} would hide the copied table")

	// The DDL is built before the first write, so the failed copy leaves no
	// destination table.
	var n int64
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT count(*) FROM sqlite_master WHERE name = 'dst'`).Scan(&n))
	require.Zero(t, n)
}

// TestDriveri_CopyTable_NonASCIIFoldNotSelfRef verifies that CopyTable
// compares table names the way SQLite does, folding only ASCII case. A
// Kelvin sign (U+212A) folds to "k" under Unicode rules but not in SQLite,
// so "widget_K" (Kelvin) is a different table from widget_k. With Unicode
// folding, a reference to it in a copied trigger body or FOREIGN KEY was
// mistaken for a self-reference and retargeted at the copy, so the copied
// trigger updated the copy instead of the other table (gh1311).
func TestDriveri_CopyTable_NonASCIIFoldNotSelfRef(t *testing.T) {
	t.Parallel()

	const kelvinTbl = "widget_K"

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@copy_kelvin",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "copy_kelvin.db"),
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	for _, stmt := range []string{
		fmt.Sprintf(`CREATE TABLE %s (id INTEGER PRIMARY KEY)`, stringz.DoubleQuote(kelvinTbl)),
		fmt.Sprintf(`INSERT INTO %s VALUES (100)`, stringz.DoubleQuote(kelvinTbl)),
		fmt.Sprintf(`CREATE TABLE widget_k (id INTEGER PRIMARY KEY, kid INTEGER REFERENCES %s (id))`,
			stringz.DoubleQuote(kelvinTbl)),
		fmt.Sprintf(`CREATE TRIGGER widget_k_ai AFTER INSERT ON widget_k BEGIN
			UPDATE %s SET id = id + 1; END`, stringz.DoubleQuote(kelvinTbl)),
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	_, err = drvr.CopyTable(th.Context, db, tablefq.From("widget_k"), tablefq.From("dst"), true)
	require.NoError(t, err)

	// The copy's FK still references the Kelvin table, not the copy itself.
	md, err := grip.TableMetadata(th.Context, "dst")
	require.NoError(t, err)
	require.NotNil(t, md.FK)
	require.Len(t, md.FK.Outgoing, 1)
	require.Equal(t, kelvinTbl, md.FK.Outgoing[0].RefTable)

	// Firing the copied trigger updates the Kelvin table, not the copy.
	_, err = db.ExecContext(th.Context, `INSERT INTO dst (id) VALUES (1)`)
	require.NoError(t, err)

	var dstID, kelvinID int64
	require.NoError(t, db.QueryRowContext(th.Context, `SELECT id FROM dst`).Scan(&dstID))
	require.Equal(t, int64(1), dstID, "copied trigger must not update the copy")
	require.NoError(t, db.QueryRowContext(th.Context,
		"SELECT id FROM "+stringz.DoubleQuote(kelvinTbl)).Scan(&kelvinID))
	require.Equal(t, int64(101), kelvinID, "copied trigger must update the Kelvin table")
}

// TestUUIDColumn checks how a UUID column reads back, for a column declared
// plain UUID (as in a user database) and for one declared UUID TEXT (as sq
// creates it). Text passes through unchanged, including a 16-character
// string; only an actual 16-byte BLOB is converted to canonical text. Other
// blobs and integers pass through. The UUID TEXT column has TEXT affinity,
// so the integer 123 is stored, and read back, as the text "123".
func TestUUIDColumn(t *testing.T) {
	testCases := []struct {
		decl  string
		want5 any
	}{
		{decl: "UUID", want5: int64(123)},
		{decl: "UUID TEXT COLLATE NOCASE", want5: "123"},
	}

	for _, tc := range testCases {
		t.Run(tc.decl, func(t *testing.T) {
			th := testh.New(t)
			src := &source.Source{
				Handle:   "@test_uuid",
				Type:     drivertype.SQLite,
				Location: "sqlite3://" + tu.TempFile(t, "test.db"),
			}

			grip := th.Open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)

			_, err = db.ExecContext(th.Context, `CREATE TABLE t (id INTEGER, u `+tc.decl+`)`)
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context, `INSERT INTO t VALUES
(1, '01234567-89AB-CDEF-0123-456789ABCDEF'),
(2, X'0123456789abcdef0123456789abcdef'),
(3, 'abcdefghijklmnop'),
(4, X'0123456789abcdef0123456789abcd'),
(5, 123),
(6, NULL)`)
			require.NoError(t, err)

			sink, err := th.QuerySQL(src, nil, "SELECT u FROM t ORDER BY id")
			require.NoError(t, err)
			require.Len(t, sink.Recs, 6)
			require.Equal(t, kind.UUID, sink.RecMeta[0].Kind())

			got := make([]any, len(sink.Recs))
			for i, rec := range sink.Recs {
				got[i] = rec[0]
			}

			require.Equal(t, []any{
				"01234567-89AB-CDEF-0123-456789ABCDEF",
				"01234567-89ab-cdef-0123-456789abcdef",
				"abcdefghijklmnop",
				[]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd},
				tc.want5,
				nil,
			}, got)
		})
	}
}

// TestDriveri_AlterTableColumnKinds_UUID verifies the UUID cases of the
// table rebuild: an untouched UUID column keeps "UUID TEXT COLLATE NOCASE", a
// UUID column changed to TEXT loses its COLLATE NOCASE and compares
// case-sensitively, and a column changed to UUID is declared
// "UUID TEXT COLLATE NOCASE".
func TestDriveri_AlterTableColumnKinds_UUID(t *testing.T) {
	const (
		lower = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		upper = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
	)

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	const tblName = "uuid_alter"
	tblDef := schema.NewTable(tblName, []string{"n", "u", "v", "t"},
		[]kind.Kind{kind.Int, kind.UUID, kind.UUID, kind.Text})
	require.NoError(t, drvr.CreateTable(th.Context, db, tblDef))
	_, err = db.ExecContext(th.Context,
		`INSERT INTO uuid_alter (n, u, v, t) VALUES (1, ?, ?, ?)`, lower, lower, lower)
	require.NoError(t, err)

	readDDL := func() string {
		var ddl string
		require.NoError(t, db.QueryRowContext(th.Context,
			"SELECT sql FROM sqlite_master WHERE type='table' AND name=?", tblName).Scan(&ddl))
		return ddl
	}
	countWhere := func(col string) int {
		var n int
		require.NoError(t, db.QueryRowContext(th.Context,
			fmt.Sprintf("SELECT COUNT(*) FROM uuid_alter WHERE %s = ?", col), upper).Scan(&n))
		return n
	}

	// Rebuild by changing n: the untouched UUID columns keep their collation.
	require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, tblName,
		[]string{"n"}, []kind.Kind{kind.Text}))
	ddl := readDDL()
	require.Contains(t, ddl, `"u" UUID TEXT COLLATE NOCASE`)
	require.Contains(t, ddl, `"v" UUID TEXT COLLATE NOCASE`)
	md, err := grip.TableMetadata(th.Context, tblName)
	require.NoError(t, err)
	require.Equal(t, kind.UUID, md.Column("u").Kind)
	require.Equal(t, 1, countWhere("u"))

	// Change v from UUID to TEXT, and t from TEXT to UUID.
	require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, tblName,
		[]string{"v", "t"}, []kind.Kind{kind.Text, kind.UUID}))
	ddl = readDDL()
	require.Contains(t, ddl, `"u" UUID TEXT COLLATE NOCASE`)
	require.Contains(t, ddl, `"t" UUID TEXT COLLATE NOCASE`)
	// The type is replaced whole, so v isn't left as "TEXT TEXT". And v
	// loses the COLLATE NOCASE that it had as a UUID column, so it is
	// declared, and compares, like any other text column.
	require.Contains(t, ddl, `"v" TEXT`)
	require.NotContains(t, ddl, `"v" TEXT COLLATE`)
	require.Equal(t, 0, countWhere("v"))
	md, err = grip.TableMetadata(th.Context, tblName)
	require.NoError(t, err)
	require.Equal(t, kind.UUID, md.Column("u").Kind)
	require.Equal(t, kind.Text, md.Column("v").Kind)
	require.Equal(t, kind.UUID, md.Column("t").Kind)
	require.Equal(t, 1, countWhere("t"))

	var gotV string
	require.NoError(t, db.QueryRowContext(th.Context, "SELECT v FROM uuid_alter").Scan(&gotV))
	require.Equal(t, lower, gotV)
}

// TestKindUUID_TextAffinity verifies that a kind.UUID column that sq
// creates has TEXT affinity, whether by CREATE TABLE, by
// AlterTableAddColumn, or by AlterTableColumnKinds. A non-UUID value that
// looks like a number, such as 00123, must be stored unchanged as text.
// A column declared plain UUID would have NUMERIC affinity, and would store
// 00123 as the integer 123.
func TestKindUUID_TextAffinity(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	const tblName = "uuid_affinity"
	tblDef := schema.NewTable(tblName, []string{"created", "altered"},
		[]kind.Kind{kind.UUID, kind.Text})
	require.NoError(t, drvr.CreateTable(th.Context, db, tblDef))
	require.NoError(t, drvr.AlterTableAddColumn(th.Context, db, tblName, "added", kind.UUID))
	require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, tblName,
		[]string{"altered"}, []kind.Kind{kind.UUID}))

	md, err := grip.TableMetadata(th.Context, tblName)
	require.NoError(t, err)
	for _, col := range []string{"created", "altered", "added"} {
		require.Equal(t, kind.UUID, md.Column(col).Kind, col)
	}

	_, err = db.ExecContext(th.Context,
		`INSERT INTO uuid_affinity (created, altered, added) VALUES (?, ?, ?)`,
		"00123", "00123", "00123")
	require.NoError(t, err)

	for _, col := range []string{"created", "altered", "added"} {
		var gotType, gotVal string
		require.NoError(t, db.QueryRowContext(th.Context,
			fmt.Sprintf("SELECT typeof(%s), %s FROM uuid_affinity", col, col)).Scan(&gotType, &gotVal))
		require.Equal(t, "text", gotType, col)
		require.Equal(t, "00123", gotVal, col)
	}
}

// TestDriveri_AlterTableColumnKinds_UUIDReplacesCollate verifies that a
// column with its own COLLATE clause, changed to UUID, is declared with the
// single clause COLLATE NOCASE. If the old clause were kept after the new
// one, it would win, and the column would compare case-sensitively.
func TestDriveri_AlterTableColumnKinds_UUIDReplacesCollate(t *testing.T) {
	const (
		lower = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		upper = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
	)

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@test",
		Type:     drivertype.SQLite,
		Location: "sqlite3://" + tu.TempFile(t, "test.db"),
	}
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	const tblName = "uuid_collate"
	_, err = db.ExecContext(th.Context, `CREATE TABLE uuid_collate (
  n INTEGER,
  u TEXT COLLATE BINARY NOT NULL,
  w TEXT NOT NULL COLLATE RTRIM COLLATE BINARY
)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, `INSERT INTO uuid_collate (n, u, w) VALUES (1, ?, ?)`, lower, lower)
	require.NoError(t, err)

	require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, tblName,
		[]string{"u", "w"}, []kind.Kind{kind.UUID, kind.UUID}))

	var ddl string
	require.NoError(t, db.QueryRowContext(th.Context,
		"SELECT sql FROM sqlite_master WHERE type='table' AND name=?", tblName).Scan(&ddl))
	require.Equal(t, 2, strings.Count(strings.ToUpper(ddl), " COLLATE "), ddl)
	require.Contains(t, ddl, "u UUID TEXT COLLATE NOCASE NOT NULL")
	require.Contains(t, ddl, "w UUID TEXT COLLATE NOCASE NOT NULL")

	md, err := grip.TableMetadata(th.Context, tblName)
	require.NoError(t, err)
	require.Equal(t, kind.UUID, md.Column("u").Kind)
	require.Equal(t, kind.UUID, md.Column("w").Kind)

	for _, col := range []string{"u", "w"} {
		var n int
		require.NoError(t, db.QueryRowContext(th.Context,
			fmt.Sprintf("SELECT COUNT(*) FROM uuid_collate WHERE %s = ?", col), upper).Scan(&n))
		require.Equal(t, 1, n, col)
	}
}

// TestDriveri_AlterTableColumnKinds_UUIDCollateAfterComment verifies that
// removing a COLLATE constraint that follows a line comment keeps the
// newline that ends the comment. Otherwise the rest of the column
// definition would become part of the comment: the NOT NULL constraint
// would be silently lost, or, with the closing paren on the same line, the
// rebuilt DDL would be incomplete.
func TestDriveri_AlterTableColumnKinds_UUIDCollateAfterComment(t *testing.T) {
	const (
		lower = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		upper = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
	)

	testCases := []struct {
		name string
		ddl  string
	}{
		{
			name: "paren_own_line",
			ddl:  "CREATE TABLE uuid_comment (\n  n INTEGER,\n  u TEXT -- note\n COLLATE BINARY NOT NULL\n)",
		},
		{
			name: "paren_same_line",
			ddl:  "CREATE TABLE uuid_comment (\n  n INTEGER,\n  u TEXT -- note\n COLLATE BINARY NOT NULL)",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := &source.Source{
				Handle:   "@test",
				Type:     drivertype.SQLite,
				Location: "sqlite3://" + tu.TempFile(t, "test.db"),
			}
			grip := th.Open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			const tblName = "uuid_comment"
			_, err = db.ExecContext(th.Context, tc.ddl)
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context, `INSERT INTO uuid_comment (n, u) VALUES (1, ?)`, lower)
			require.NoError(t, err)

			require.NoError(t, drvr.AlterTableColumnKinds(th.Context, db, tblName,
				[]string{"u"}, []kind.Kind{kind.UUID}))

			var ddl string
			require.NoError(t, db.QueryRowContext(th.Context,
				"SELECT sql FROM sqlite_master WHERE type='table' AND name=?", tblName).Scan(&ddl))
			require.Equal(t, 1, strings.Count(strings.ToUpper(ddl), " COLLATE "), ddl)
			require.Contains(t, ddl, "u UUID TEXT COLLATE NOCASE -- note\n NOT NULL", ddl)

			var notNull int
			require.NoError(t, db.QueryRowContext(th.Context,
				`SELECT "notnull" FROM pragma_table_info('uuid_comment') WHERE name = 'u'`).Scan(&notNull))
			require.Equal(t, 1, notNull)

			var n int
			require.NoError(t, db.QueryRowContext(th.Context,
				"SELECT COUNT(*) FROM uuid_comment WHERE u = ?", upper).Scan(&n))
			require.Equal(t, 1, n)
		})
	}
}
