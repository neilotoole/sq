package cli_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/keyring"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// keyringValues returns loc with "ID" for the ID of each keyring placeholder in it, and the value of
// each of those entries.
func keyringValues(t *testing.T, loc string) (template string, values []string) {
	t.Helper()
	template, err := secret.ReplaceRefs(loc, func(_ int, ref secret.Ref) string {
		if ref.Scheme != "keyring" {
			return "${" + ref.Scheme + ":" + ref.Path + "}"
		}
		require.True(t, keyring.IsID(ref.Path))
		value, err := gokeyring.Get("sq", ref.Path)
		require.NoError(t, err)
		values = append(values, value)
		return "${keyring:ID}"
	})
	require.NoError(t, err)
	return template, values
}

func TestCmdAdd(t *testing.T) {
	type query struct {
		// q is the SLQ query to execute
		q        string
		wantRows int
		wantCols int
	}

	actorDataQuery := &query{
		q:        ".data",
		wantRows: sakila.TblActorCount,
		wantCols: len(sakila.TblActorCols()),
	}
	_ = actorDataQuery

	// duckCopy returns the absolute path of a per-test copy of the sakila
	// DuckDB fixture. The "add" cmd pings the source read-write, and on
	// Windows a DuckDB handle on the shared fixture makes concurrent copies
	// of it (e.g. by Helper.Source in another package) fail with a sharing
	// violation. See gh1198.
	duckCopy := func(t *testing.T) string {
		t.Helper()
		fp := filepath.Join(tu.TempDir(t), filepath.Base(sakila.PathDuck))
		require.NoError(t, ioz.CopyFile(fp, proj.Abs(sakila.PathDuck), true))
		return fp
	}

	testCases := []struct {
		// Set only one of loc, locFromHandle, or locFn, to create
		// the first arg to "add" cmd.
		//
		// loc, when set, will be used directly.
		loc string
		// locFromHandle, when set, gets the location from the
		// config source with the given handle.
		locFromHandle string
		// locFn, when set, returns the location. It's invoked
		// in the subtest, so it can create per-test files.
		locFn func(t *testing.T) string

		driver       string // --driver flag
		handle       string // --handle flag
		wantHandle   string
		wantType     drivertype.Type
		wantOptions  options.Options
		wantAddErr   bool
		wantQueryErr bool
		query        *query
	}{
		{
			loc:        "",
			wantAddErr: true,
		},
		{
			loc:        "   ",
			wantAddErr: true,
		},
		{
			loc:        "/",
			wantAddErr: true,
		},
		{
			loc:        "../../",
			wantAddErr: true,
		},
		{
			loc:        "does/not/exist",
			wantAddErr: true,
		},
		{
			loc:        "_",
			wantAddErr: true,
		},
		{
			loc:        ".",
			wantAddErr: true,
		},
		{
			loc:        "/",
			wantAddErr: true,
		},
		{
			loc:        "../does/not/exist.csv",
			wantAddErr: true,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			handle:     "@h1",
			wantHandle: "@h1",
			wantType:   drivertype.CSV,
			query:      actorDataQuery,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			handle:     "@h1",
			wantHandle: "@h1",
			wantType:   drivertype.CSV,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			wantHandle: "@actor",
			wantType:   drivertype.CSV,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			driver:     "csv",
			wantHandle: "@actor",
			wantType:   drivertype.CSV,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			driver:     "xlsx",
			wantHandle: "@actor",
			wantType:   drivertype.XLSX,
			// It's legal to add a CSV file with the xlsx driver.
			wantAddErr: false,
			// But it should fail when we try to query it.
			wantQueryErr: true,
		},
		{
			loc:        proj.Abs(sakila.PathTSVActor),
			handle:     "@h1",
			wantHandle: "@h1",
			wantType:   drivertype.TSV,
			query:      actorDataQuery,
		},
		{
			loc:        proj.Abs(sakila.PathTSVActorNoHeader),
			handle:     "@h1",
			wantHandle: "@h1",
			wantType:   drivertype.TSV,
			query:      actorDataQuery,
		},
		{
			// sqlite can be added both with and without the scheme "sqlite://"
			loc:        "sqlite3://" + proj.Abs(sakila.PathSL3),
			wantHandle: "@sakila",
			wantType:   drivertype.SQLite,
		},
		{
			// with scheme
			loc:        proj.Abs(sakila.PathSL3),
			wantHandle: "@sakila",
			wantType:   drivertype.SQLite,
		},
		{
			// without scheme, relative path
			loc:        proj.Rel(sakila.PathSL3),
			wantHandle: "@sakila",
			wantType:   drivertype.SQLite,
		},
		{
			// duckdb with scheme
			locFn: func(t *testing.T) string {
				t.Helper()
				return "duckdb://" + duckCopy(t)
			},
			wantHandle: "@sakila",
			wantType:   drivertype.DuckDB,
		},
		{
			// duckdb without scheme, absolute path
			locFn:      duckCopy,
			wantHandle: "@sakila",
			wantType:   drivertype.DuckDB,
		},
		{
			// duckdb without scheme, relative path. The copy may be on a
			// different volume from the cwd (e.g. C: vs D: on Windows),
			// where no relative path exists, so chdir into its dir.
			locFn: func(t *testing.T) string {
				t.Helper()
				fp := duckCopy(t)
				t.Chdir(filepath.Dir(fp))
				return filepath.Base(fp)
			},
			wantHandle: "@sakila",
			wantType:   drivertype.DuckDB,
		},
		{
			locFromHandle: sakila.Pg,
			wantHandle:    "@sakila",
			wantType:      drivertype.Pg,
		},
		{
			locFromHandle: sakila.MS,
			wantHandle:    "@sakila",
			wantType:      drivertype.MSSQL,
		},
		{
			locFromHandle: sakila.My,
			wantHandle:    "@sakila",
			wantType:      drivertype.MySQL,
		},
		{
			locFromHandle: sakila.Maria,
			wantHandle:    "@sakila",
			wantType:      drivertype.MySQL,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			handle:     source.StdinHandle, // reserved handle
			wantAddErr: true,
		},

		{
			loc:        proj.Abs(sakila.PathCSVActor),
			handle:     source.ActiveHandle, // reserved handle
			wantAddErr: true,
		},

		{
			loc:        proj.Abs(sakila.PathCSVActor),
			handle:     source.ScratchHandle, // reserved handle
			wantAddErr: true,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			handle:     source.JoinHandle, // reserved handle
			wantAddErr: true,
		},
		{
			loc:        proj.Abs(sakila.PathCSVActor),
			handle:     "@stdin/archive", // group named after a reserved handle
			wantAddErr: true,
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.wantHandle, tc.loc, tc.locFromHandle, tc.driver), func(t *testing.T) {
			if tc.locFromHandle != "" {
				th := testh.New(t)
				tc.loc = th.Source(tc.locFromHandle).Location.Reveal()
			}
			if tc.locFn != nil {
				tc.loc = tc.locFn(t)
			}

			args := []string{"add", tc.loc}
			if tc.handle != "" {
				args = append(args, "--handle="+tc.handle)
			}
			if tc.driver != "" {
				args = append(args, "--driver="+tc.driver)
			}

			tr := testrun.New(context.Background(), t, nil)
			err := tr.Exec(args...)
			if tc.wantAddErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			// Verify that the src was actually added
			gotSrc, err := tr.Run.Config.Collection.Get(tc.wantHandle)
			require.NoError(t, err)
			require.Equal(t, tc.wantHandle, gotSrc.Handle)
			require.Equal(t, tc.wantType, gotSrc.Type())
			require.Equal(t, len(tc.wantOptions), len(gotSrc.Options))

			if tc.query == nil {
				return
			}

			err = tr.Reset().Exec(tc.query.q, "--json")
			if tc.wantQueryErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			var results []map[string]any
			tr.Bind(&results)

			require.Equal(t, tc.query.wantRows, len(results))
			if tc.query.wantRows > 0 {
				require.Equal(t, tc.query.wantCols, len(results[0]))
			}
		})
	}
}

// TestCmdAdd_SQLite_Path has additional tests for sqlite paths.
func TestCmdAdd_SQLite_Path(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	const h1 = `@s1`

	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Exec("add", "-j", "sqlite3://test.db", "--handle", h1))
	got := tr.BindMap()

	absPath, err := filepath.Abs("test.db")
	require.NoError(t, err)
	absPath = filepath.ToSlash(absPath)

	wantLoc := "sqlite3://" + absPath
	require.Equal(t, wantLoc, got["location"])
}

// TestCmdAdd_HandleCase verifies that sq add suggests a lowercase handle and
// rejects a new uppercase one, but still adds to an uppercase group that the
// config already has.
func TestCmdAdd_HandleCase(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fpath := filepath.Join(tu.TempDir(t), "MyData.csv")
	require.NoError(t, os.WriteFile(fpath, []byte("a,b\n1,2\n"), 0o600))

	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Exec("add", "-j", fpath))
	require.Equal(t, "@mydata", tr.BindMap()["handle"])

	err := testrun.New(ctx, t, tr).Exec("add", fpath, "--handle", "@Sales")
	require.ErrorContains(t, err, `new name "Sales" must be lowercase`)

	// An older sq could save a handle such as @Dev/x.
	coll := tr.Run.Config.Collection
	src, err := coll.Get("@mydata")
	require.NoError(t, err)
	old := src.Clone()
	old.Handle = "@Dev/x"
	require.NoError(t, coll.Add(old))
	require.NoError(t, coll.SetActiveGroup("Dev"))
	require.NoError(t, tr.Run.ConfigStore.Save(ctx, tr.Run.Config))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("add", "-j", fpath))
	require.Equal(t, "@Dev/mydata", tr.BindMap()["handle"])

	err = testrun.New(ctx, t, tr).Exec("add", fpath, "--handle", "@dev/X")
	require.ErrorContains(t, err, `new name "X" must be lowercase`)
	err = testrun.New(ctx, t, tr).Exec("add", fpath, "--handle", "@MYDATA")
	require.ErrorContains(t, err, `new name "MYDATA" must be lowercase`)

	require.NoError(t, testrun.New(ctx, t, tr).Exec("mv", "Dev", "dev"))
}

// TestCmdAdd_MissingActiveGroup verifies that sq add repairs a config whose
// active group doesn't exist, which an older sq could save.
func TestCmdAdd_MissingActiveGroup(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fpath := filepath.Join(tu.TempDir(t), "actor.csv")
	require.NoError(t, os.WriteFile(fpath, []byte("a,b\n1,2\n"), 0o600))

	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Run.Config.Collection.UnmarshalJSON([]byte(`{"active.group":"dev","sources":[]}`)))
	require.NoError(t, tr.Run.ConfigStore.Save(ctx, tr.Run.Config))

	tr = testrun.New(ctx, t, tr)
	require.Equal(t, "dev", tr.Run.Config.Collection.ActiveGroup())
	require.NoError(t, tr.Exec("add", "-j", fpath))
	require.Equal(t, "@actor", tr.BindMap()["handle"])

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.Contains(t, tr.OutString(), "@actor")
}

func TestCmdAdd_Active(t *testing.T) {
	t.Parallel()

	const h1, h2, h3, h4 = "@h1", "@h2", "@h3", "@h4"
	ctx := context.Background()

	// Verify that initially there are no sources.
	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Exec("ls"))
	require.Zero(t, tr.Out.Len())

	// Add a new source. It should become the active source.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle", h1))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("src", "-j"))
	m := tr.BindMap()
	require.Equal(t, h1, m["handle"])

	// Add a second src, without the --active flag. The active src
	// should remain h1.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle", h2))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("src", "-j"))
	m = tr.BindMap()
	require.Equal(t, h1, m["handle"], "active source should still be %s", h1)

	// Add a third src, this time with the --active flag. The active src
	// should become h3.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle", h3, "--active"))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("src", "-j"))
	m = tr.BindMap()
	require.Equal(t, h3, m["handle"], "active source now be %s", h3)

	// Same again with a fourth src, but this time using the shorthand -a flag.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle", h4, "-a"))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("src", "-j"))
	m = tr.BindMap()
	require.Equal(t, h4, m["handle"], "active source now be %s", h4)
}

// TestCmdAdd_Keyring verifies that --store keyring stores the full DSN
// in the OS keyring at a fresh opaque ID and writes a bare
// ${keyring:<id>} placeholder into the source Location.
func TestCmdAdd_Keyring(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	const handle = "@sakila_kr"
	const password = "hunter2"
	const dsn = "postgres://alice:" + password + "@localhost:5432/sakila"

	err := tr.Exec("add", dsn,
		"--handle", handle, "--store", "keyring",
		"--driver", "postgres", "--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)

	// Only the password is in the keyring.
	got, values := keyringValues(t, src.Location.Reveal())
	require.Equal(t, "postgres://alice:${keyring:ID}@localhost:5432/sakila", got)
	require.Equal(t, []string{password}, values)
}

// TestCmdAdd_StoreInline_OverridesConfig verifies that --store=inline
// forces inline storage even when secrets.store is set to "keyring".
func TestCmdAdd_StoreInline_OverridesConfig(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.Run.Config.Options["secrets.store"] = "keyring"

	const handle = "@sakila_inline"
	err := tr.Exec("add",
		"postgres://alice:hunter2@localhost:5432/sakila",
		"--handle", handle, "--store", "inline",
		"--driver", "postgres", "--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.Contains(t, src.Location.Reveal(), "hunter2")
	require.NotContains(t, src.Location.Reveal(), "${keyring:")
}

// TestCmdAdd_StoreKeyring_FromConfig verifies that when secrets.store
// is "keyring" and no --store flag is passed, the keyring path is
// taken.
func TestCmdAdd_StoreKeyring_FromConfig(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.Run.Config.Options["secrets.store"] = "keyring"

	const handle = "@sakila_default_kr"
	const dsn = "postgres://alice:hunter2@localhost:5432/sakila"
	err := tr.Exec("add", dsn,
		"--handle", handle,
		"--driver", "postgres", "--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	got, values := keyringValues(t, src.Location.Reveal())
	require.Equal(t, "postgres://alice:${keyring:ID}@localhost:5432/sakila", got)
	require.Equal(t, []string{"hunter2"}, values)
}

// TestCmdAdd_StoreKeyringConfig_PasswordlessFallsThrough verifies that
// when secrets.store=keyring is the config default (no explicit
// --store flag), a source without a password — file path, or URL
// without userinfo — adds successfully via the inline path instead of
// being rejected by applyKeyring's password requirement. The keyring
// default should only fire when there's actually a secret to store.
func TestCmdAdd_StoreKeyringConfig_PasswordlessFallsThrough(t *testing.T) {
	tests := []struct {
		name string
		loc  string
		typ  string
	}{
		{name: "file path", loc: "@INVENTORY@", typ: "csv"},
		{name: "url no password", loc: "postgres://alice@localhost:5432/sakila", typ: "postgres"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gokeyring.MockInit()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			tr.Run.Config.Options["secrets.store"] = "keyring"

			loc := tc.loc
			if loc == "@INVENTORY@" {
				csv := filepath.Join(tu.TempDir(t), "actor.csv")
				require.NoError(t, os.WriteFile(csv, []byte("a,b\n1,2\n"), 0o600))
				loc = csv
			}

			const handle = "@passwordless"
			err := tr.Exec("add", loc,
				"--handle", handle,
				"--driver", tc.typ, "--skip-verify")
			require.NoError(t, err,
				"keyring config default must not reject passwordless adds")

			src, err := tr.Run.Config.Collection.Get(handle)
			require.NoError(t, err)
			require.NotContains(t, src.Location.Reveal(), "${keyring:",
				"no secret to keyring → Location should stay inline")
		})
	}
}

// TestCmdAdd_StoreKeyringExplicit_PasswordlessRejected verifies the
// inverse: when the user explicitly passes --store keyring on a
// passwordless source, the rejection still fires. Explicit user
// intent is honored.
func TestCmdAdd_StoreKeyringExplicit_PasswordlessRejected(t *testing.T) {
	gokeyring.MockInit()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	err := tr.Exec("add", "postgres://alice@localhost:5432/sakila",
		"--handle", "@explicit_no_pw",
		"--store", "keyring",
		"--driver", "postgres", "--skip-verify")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--store",
		"explicit --store keyring without a password still rejects")
}

// TestCmdAdd_StoreInvalidValue verifies that --store rejects unknown
// values with an actionable error. Replaces the prior
// TestCmdAdd_MutuallyExclusive test which is now moot: a single
// string flag can't be mutually exclusive with itself.
func TestCmdAdd_StoreInvalidValue(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	err := tr.Exec("add",
		"postgres://alice:hunter2@localhost:5432/sakila",
		"--handle", "@x", "--store", "bogus",
		"--driver", "postgres", "--skip-verify")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--store",
		"error should name the offending flag")
	require.Contains(t, err.Error(), "inline",
		"error should list valid values")
	require.Contains(t, err.Error(), "keyring",
		"error should list valid values")
}

// TestCmdAdd_Placeholder_FileRelativeIsAbsolutized verifies that a
// bare-relative path inside a ${file:...} placeholder is captured
// against the current working directory at sq-add time, so the
// persisted Location is independent of where sq is later invoked
// from. Mirrors the user-reported friction case
// (`sq add '${file:./pg.dsn}'`).
func TestCmdAdd_Placeholder_FileRelativeIsAbsolutized(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pg.dsn"),
		[]byte("postgres://alice:hunter2@localhost:5432/sakila\n"),
		0o600))

	// Run sq add from inside the temp dir so the relative path resolves
	// against it. Snapshot the real cwd post-chdir so the assertion
	// matches what filepath.Abs will produce — on macOS, /tmp is a
	// symlink to /private/tmp and tu.TempDir returns the unresolved form.
	pwd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Chdir(pwd) })
	require.NoError(t, os.Chdir(dir))
	resolvedDir, err := os.Getwd()
	require.NoError(t, err)

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	const handle = "@from_relative_file"
	require.NoError(t, tr.Exec("add", "${file:./pg.dsn}",
		"--handle", handle, "--skip-verify"))

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	wantLoc := "${file:" + filepath.Join(resolvedDir, "pg.dsn") + "}"
	require.Equal(t, wantLoc, src.Location.Reveal(),
		"./pg.dsn should have been absolutized at add time")
}

// TestCmdAdd_Placeholder_FilePassthroughForms verifies that path
// forms the file resolver already accepts (absolute, ~/) are
// preserved verbatim — absolutizing them would harm portability
// (~/ is user-relative by design) or be pointless (absolute paths).
func TestCmdAdd_Placeholder_FilePassthroughForms(t *testing.T) {
	// The "absolute" case needs a path that is absolute on the host OS, so the
	// add-time absolutize rewrite is a no-op and the location passes through
	// unchanged. A bare Unix path like "/etc/sq/pg.dsn" is drive-relative on
	// Windows and would be rewritten to "D:\etc\sq\pg.dsn".
	absDSN := "/etc/sq/pg.dsn"
	if runtime.GOOS == "windows" {
		absDSN = `C:\etc\sq\pg.dsn`
	}
	tests := []struct {
		name string
		loc  string
	}{
		{name: "absolute", loc: "${file:" + absDSN + "}"},
		{name: "home-relative", loc: "${file:~/.sq/pg.dsn}"},
		{name: "file URI sugar", loc: "${file:///etc/sq/pg.dsn}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			const handle = "@passthrough"
			require.NoError(t, tr.Exec("add", tc.loc,
				"--handle", handle,
				"--driver", "postgres", // skip add-time resolution
				"--skip-verify"))
			src, err := tr.Run.Config.Collection.Get(handle)
			require.NoError(t, err)
			require.Equal(t, tc.loc, src.Location.Reveal(),
				"absolute/~ /file:/// paths must pass through unchanged")
		})
	}
}

// TestCmdAdd_Placeholder_NonFileSchemeUntouched verifies that the
// add-time rewriter is scoped to the file scheme. A relative-looking
// body inside ${env:...} or ${keyring:...} is opaque to sq and must
// not be rewritten — the env-var or keyring-id semantics are unrelated
// to filesystem paths.
func TestCmdAdd_Placeholder_NonFileSchemeUntouched(t *testing.T) {
	t.Setenv("SQ_TEST_DSN_PT", "postgres://alice:hunter2@localhost:5432/sakila")
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	const handle = "@env_relative_looking"
	// "./SQ_TEST_DSN_PT" is what would happen if env-var names that
	// happen to contain "./" were absolutized. They must not be.
	require.NoError(t, tr.Exec("add", "${env:SQ_TEST_DSN_PT}",
		"--handle", handle, "--skip-verify"))
	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.Equal(t, "${env:SQ_TEST_DSN_PT}", src.Location.Reveal())
}

// TestCmdAdd_StoreKeyring_RequiresPassword verifies that --store=keyring
// rejects an invocation with no password — neither inline in the URL
// nor via -p. Without this guard, sq would silently produce a keyring
// entry holding an incomplete DSN; the error tells the user how to fix it.
func TestCmdAdd_StoreKeyring_RequiresPassword(t *testing.T) {
	gokeyring.MockInit()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	err := tr.Exec("add",
		"postgres://alice@localhost:5432/sakila", // no inline password
		"--handle", "@needs_pw", "--store", "keyring",
		"--driver", "postgres", "--skip-verify")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--store",
		"error should name the offending flag")
	require.Contains(t, err.Error(), "keyring",
		"error should name the offending --store value")
	require.Contains(t, err.Error(), "--password",
		"error should point at -p / --password as the recovery path")
}

// TestCmdAdd_Placeholder_AutoResolve_Env verifies that a bare placeholder
// Location triggers add-time resolution to infer the driver. The
// placeholder itself (not the resolved value) is what lands in YAML.
func TestCmdAdd_Placeholder_AutoResolve_Env(t *testing.T) {
	t.Setenv("SQ_TEST_DSN_FOR_ADD", "postgres://alice:hunter2@localhost:5432/sakila")

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	const handle = "@sakila_env"
	err := tr.Exec("add", "${env:SQ_TEST_DSN_FOR_ADD}",
		"--handle", handle, "--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)

	// Location is the placeholder verbatim; the resolved DSN is not persisted.
	require.Equal(t, "${env:SQ_TEST_DSN_FOR_ADD}", src.Location.Reveal())
	// Driver was inferred from the resolved URL's scheme.
	require.Equal(t, drivertype.Pg, src.Type())
}

// TestCmdAdd_BareOpURI_IsAutoWrapped verifies the 1Password copy-paste
// shortcut: a bare "op://..." location (the literal form emitted by
// 1Password's "Copy Secret Reference" and by `op item get --format`)
// is treated as a sugar for the canonical "${op://...}" placeholder,
// so users don't have to add the ${} themselves.
func TestCmdAdd_BareOpURI_IsAutoWrapped(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	// --driver short-circuits add-time resolution, so the test does
	// not need a live op CLI or stub.
	const handle = "@sakila_pg"
	err := tr.Exec("add", "op://Private/sakila_pg/dsn",
		"--handle", handle,
		"--driver", "postgres",
		"--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	// The location stored in YAML is the canonical wrapped form.
	require.Equal(t, "${op://Private/sakila_pg/dsn}", src.Location.Reveal())
	require.Equal(t, drivertype.Pg, src.Type())
}

// TestCmdAdd_Placeholder_NonDSNResolved_GuidesUser verifies that when a
// placeholder's resolved value is a bare value (e.g. just a password,
// not a full DSN), the error names the placeholder, lists the three
// recovery paths, and never leaks the resolved value.
func TestCmdAdd_Placeholder_NonDSNResolved_GuidesUser(t *testing.T) {
	// Resolved value is a bare password, not a DSN. Field name is
	// deliberately "password" — the shape of the value is what matters
	// for inference, not the field name.
	t.Setenv("SQ_TEST_DSN_FOR_ADD_BARE_PW", "hunter2-secret-not-a-dsn")

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	err := tr.Exec("add", "${env:SQ_TEST_DSN_FOR_ADD_BARE_PW}", "--handle", "@x")
	require.Error(t, err)
	msg := err.Error()
	require.Contains(t, msg, "${env:SQ_TEST_DSN_FOR_ADD_BARE_PW}",
		"error should name the placeholder so the user knows which secret failed")
	require.NotContains(t, msg, "hunter2-secret-not-a-dsn",
		"error must not leak the resolved value")
	require.Contains(t, msg, "compose",
		"error should mention composition as a recovery path")
	require.Contains(t, msg, "--driver",
		"error should mention --driver as a recovery path")
	require.Contains(t, msg, "postgres://",
		"error should include a concrete DSN example")
}

// TestCmdAdd_Placeholder_ExplicitDriver verifies that --driver short-circuits
// add-time resolution. The Location need not even resolve at add time.
func TestCmdAdd_Placeholder_ExplicitDriver(t *testing.T) {
	// SQ_TEST_DSN_FOR_ADD_NONEXISTENT is deliberately unset; --driver
	// should make sq not attempt resolution at all.
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	const handle = "@sakila_explicit"
	err := tr.Exec("add", "${env:SQ_TEST_DSN_FOR_ADD_NONEXISTENT}",
		"--handle", handle,
		"--driver", "postgres",
		"--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.Equal(t, "${env:SQ_TEST_DSN_FOR_ADD_NONEXISTENT}", src.Location.Reveal())
	require.Equal(t, drivertype.Pg, src.Type())
}

// TestCmdAdd_Placeholder_ResolveFails verifies that when neither --driver
// nor --skip-verify is set and the placeholder cannot be resolved, the
// error surfaces the disambiguated recovery hint: --driver is the actual
// escape hatch, and --skip-verify alone is NOT sufficient (it only
// skips the post-add ping).
func TestCmdAdd_Placeholder_ResolveFails(t *testing.T) {
	// Variable is deliberately unset.
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	err := tr.Exec("add", "${env:SQ_TEST_DSN_FOR_ADD_MISSING}",
		"--handle", "@x")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--driver",
		"error should hint at --driver as the recovery path")
	require.Contains(t, err.Error(), "--skip-verify",
		"error should clarify what --skip-verify does (only skips post-add ping)")
	require.Contains(t, err.Error(), "post-add ping",
		"error should explicitly say --skip-verify is not enough on its own")
}

func TestCmdAdd_RemoteURLErrorsOmitCredentials(t *testing.T) {
	const (
		canary   = "SqRemoteCanary1816"
		validURL = "hTtPs://example.test/data.csv?sig=" + canary
		badURL   = "hTtPs://example.test:badport/data.csv?sig=" + canary
	)
	t.Setenv("SQ_TEST_REMOTE_ADD_PROVIDED", "value")
	for _, tc := range []struct {
		name, loc, wantMsg string
		args               []string
	}{
		{
			name:    "parse",
			loc:     badURL,
			wantMsg: "invalid HTTP location: invalid port",
		},
		{
			name:    "invalid_placeholder",
			loc:     validURL + "&arg=${" + canary + "}",
			wantMsg: "parse placeholders in remote location",
		},
		{
			name:    "resolve",
			loc:     validURL + "&arg=${unregistered:ref}",
			wantMsg: "unknown secret scheme",
		},
		{
			name:    "infer_after_resolving",
			loc:     badURL + "&arg=${env:SQ_TEST_REMOTE_ADD_PROVIDED}",
			wantMsg: "could not infer driver",
			args:    []string{"--handle", "@remote"},
		},
		{
			name:    "escaped_dollar",
			loc:     "http://127.0.0.1:1/data?sig=" + canary + "&arg=$$",
			wantMsg: "escaped literal",
			args:    []string{"--handle", "@remote"},
		},
		{
			name:    "keyring",
			loc:     badURL,
			wantMsg: "invalid HTTP location: invalid port",
			args:    []string{"--handle", "@remote", "--driver", "csv", "--store", "keyring"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			ctx := lg.NewContext(context.Background(),
				slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
			tr := testrun.New(ctx, t, nil)
			err := tr.Exec(append([]string{"add", tc.loc}, tc.args...)...)
			require.ErrorContains(t, err, tc.wantMsg)
			require.Contains(t, tr.ErrOut.String(), tc.wantMsg)
			require.Contains(t, log.String(), "EXECUTION FAILED")
			require.NotContains(t, tr.ErrOut.String(), canary)
			require.NotContains(t, log.String(), canary)
		})
	}
}

// TestCmdAdd_Placeholder_SkipVerifyWithDriverWorks verifies that
// --skip-verify combined with --driver succeeds for a placeholder
// Location AND does NOT touch the resolver (the env var is
// intentionally absent — if sq tried to resolve, we'd see a
// different error mentioning the env scheme). The two flags are
// orthogonal: --driver suppresses the inference resolve, --skip-verify
// suppresses the post-add ping; both can be set independently.
func TestCmdAdd_Placeholder_SkipVerifyWithDriverWorks(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	const handle = "@skipverify_with_driver"
	require.NoError(t, tr.Exec("add", "${env:SQ_TEST_DSN_FOR_ADD_NEVER_SET}",
		"--handle", handle,
		"--driver", "postgres",
		"--skip-verify"))

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.Equal(t, "${env:SQ_TEST_DSN_FOR_ADD_NEVER_SET}", src.Location.Reveal())
	require.Equal(t, drivertype.Pg, src.Type())
}

// TestCmdAdd_Placeholder_StoreRejected verifies that --store with any
// value (keyring or inline) is incompatible with a placeholder Location:
// the value already lives in an external store, so sq has nothing to
// write.
func TestCmdAdd_Placeholder_StoreRejected(t *testing.T) {
	tests := []struct{ name, store string }{
		{name: "keyring", store: "keyring"},
		{name: "inline", store: "inline"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SQ_TEST_DSN_FOR_REJECTED_"+tc.name,
				"postgres://alice:hunter2@localhost/sakila")
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)

			err := tr.Exec("add", "${env:SQ_TEST_DSN_FOR_REJECTED_"+tc.name+"}",
				"--handle", "@x", "--store", tc.store,
				"--driver", "postgres", "--skip-verify")
			require.Error(t, err)
			require.Contains(t, err.Error(), "--store",
				"error should name the offending flag")
		})
	}
}

func TestPasswordPromptStderr(t *testing.T) {
	gokeyring.MockInit()
	require.NoError(t, gokeyring.Set("sq", "existing", "test"))
	for _, args := range [][]string{
		{"add", "postgres://alice@localhost/db", "--skip-verify", "-j"},
		{"config", "keyring", "create", "new"},
		{"config", "keyring", "update", "existing"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush()
			// The null device is a character device, so it exercises the
			// prompt but fails the terminal read without blocking.
			in, err := os.Open(os.DevNull)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, in.Close()) })
			tr.Run.Stdin = in
			require.Error(t, tr.Exec(append(args, "-p", "-M")...))
			require.Empty(t, tr.Out.String())
			require.True(t, strings.HasPrefix(tr.ErrOut.String(), "Password: [ENTER] \n"), tr.ErrOut.String())
		})
	}
}

// TestCmdAdd_OtherDriverOptBeforePassword verifies that sq add rejects an
// option of another driver before it handles the password: it doesn't prompt
// for one, or store one in the keyring, only to fail. See #2103.
func TestCmdAdd_OtherDriverOptBeforePassword(t *testing.T) {
	gokeyring.MockInit()
	tr := testrun.New(t.Context(), t, nil).Hush()
	// The null device fails the terminal read without blocking, so a prompt
	// would end in a different error.
	in, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, in.Close()) })
	tr.Run.Stdin = in

	err = tr.Exec("add", "postgres://alice@localhost/db", "--handle", "@pg",
		"--skip-verify", "--store", "keyring", "-p", "-M", "--driver.csv.delim=pipe")
	require.Error(t, err)
	require.Contains(t, err.Error(), "option {driver.csv.delim} does not apply to postgres source @pg")
	require.NotContains(t, tr.ErrOut.String(), "Password:")
}

// TestCmdAdd_StoreKeyring_PromptsWhenNoPassword verifies that when
// --store=keyring is set with --password, sq reads the password from
// stdin and stores it in the keyring.
func TestCmdAdd_StoreKeyring_PromptsWhenNoPassword(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.PipeStdin("piped-password\n")

	const handle = "@sakila_kr_prompt"
	err := tr.Exec("add",
		"postgres://alice@localhost:5432/sakila", // no inline password
		"--handle", handle, "--store", "keyring", "--password",
		"--driver", "postgres", "--skip-verify", "-jM")
	require.NoError(t, err)
	require.True(t, json.Valid(tr.Out.Bytes()))
	require.Empty(t, tr.ErrOut.String())

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	got, values := keyringValues(t, src.Location.Reveal())
	require.Equal(t, "postgres://alice:${keyring:ID}@localhost:5432/sakila", got)
	require.Equal(t, []string{"piped-password"}, values)
}

// TestCmdAdd_InlinePassword_EscapesDollar verifies that a prompted or
// piped password containing '$' is escaped ('$' -> '$$') when spliced
// inline into the stored location. The stored location is a
// placeholder template in which '$$' means a literal '$'; without
// escaping, the connect path's unescape would corrupt the literal
// password (e.g. 'pa$$word' -> 'pa$word').
func TestCmdAdd_InlinePassword_EscapesDollar(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.PipeStdin("pa$$word\n")

	const handle = "@sakila_inline_dollar"
	err := tr.Exec("add",
		"postgres://alice@localhost:5432/sakila",
		"--handle", handle, "--store", "inline", "--password",
		"--driver", "postgres", "--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	require.Equal(t, "postgres://alice:pa$$$$word@localhost:5432/sakila", src.Location.Reveal(),
		"literal password must be stored in escaped (template) form")

	// Round-trip: the driver must receive the literal password. Zero
	// refs, so a nil secret.Registry suffices.
	resolved, err := driver.ResolveSourceSecrets(context.Background(), nil, src)
	require.NoError(t, err)
	require.Equal(t, "postgres://alice:pa$$word@localhost:5432/sakila", resolved.Location.Reveal())
}

// TestCmdAdd_KeyringPassword_NotEscaped verifies that the keyring path
// stores the literal (unescaped) password: keyring slots hold literal
// values that Registry.Expand splices raw at connect time, so the
// template escaping applied by the inline path must NOT happen here.
func TestCmdAdd_KeyringPassword_NotEscaped(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.PipeStdin("pa$$word\n")

	const handle = "@sakila_kr_dollar"
	err := tr.Exec("add",
		"postgres://alice@localhost:5432/sakila",
		"--handle", handle, "--store", "keyring", "--password",
		"--driver", "postgres", "--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	got, values := keyringValues(t, src.Location.Reveal())
	require.Equal(t, "postgres://alice:${keyring:ID}@localhost:5432/sakila", got)
	require.Equal(t, []string{"pa$$word"}, values, "keyring holds the literal password, no template escaping")
}

// TestCmdAdd_KeyringInlinePassword_Unescaped verifies that the
// keyring path converts the typed location (a placeholder template,
// where '$$' means a literal '$') to its literal form before storing:
// keyring slots hold literals that Registry.Expand splices raw at
// connect, so storing the template bytes verbatim would hand the
// driver a still-escaped credential.
func TestCmdAdd_KeyringInlinePassword_Unescaped(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	const handle = "@sakila_kr_inline_dollar"
	// Typed template form: '$$' means the literal password is 'p$ss'.
	err := tr.Exec("add",
		"postgres://alice:p$$ss@localhost:5432/sakila",
		"--handle", handle, "--store", "keyring",
		"--driver", "postgres", "--skip-verify")
	require.NoError(t, err)

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	got, values := keyringValues(t, src.Location.Reveal())
	require.Equal(t, "postgres://alice:${keyring:ID}@localhost:5432/sakila", got)
	require.Equal(t, []string{"p$ss"}, values, "keyring must hold the literal password, not the template bytes")
}

// TestCmdAdd_FileLocation_RawDollarDollar verifies that adding a file
// whose typed path contains '$$' fails at add time with a clear error
// when the file exists at the typed path but not at the
// template-interpreted path. Without this check, the add would fail at
// the ping (or, with --skip-verify, persist a broken source) with an
// error naming a path the user never typed, because the connect path
// interprets '$$' as an escaped '$'.
func TestCmdAdd_FileLocation_RawDollarDollar(t *testing.T) {
	dir := tu.TempDir(t)
	fpath := filepath.Join(dir, "data$$file.csv")
	require.NoError(t, os.WriteFile(fpath, []byte("a,b\n1,2\n"), 0o600))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	err := tr.Exec("add", fpath, "--handle", "@raw_dollar", "--skip-verify")
	require.Error(t, err,
		"raw '$$' path whose interpreted form doesn't exist must be rejected at add time")
	require.Contains(t, err.Error(), "$$")
}

// TestCmdAdd_FileLocation_EscapedDollarDollar verifies that the
// documented escaped form works end-to-end: the stored location is the
// typed template, detection and the add-time ping interpret it, and
// the source connects.
func TestCmdAdd_FileLocation_EscapedDollarDollar(t *testing.T) {
	dir := tu.TempDir(t)
	fpath := filepath.Join(dir, "data$$file.csv")
	require.NoError(t, os.WriteFile(fpath, []byte("a,b\n1,2\n"), 0o600))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	escaped := strings.ReplaceAll(fpath, "$", "$$")
	require.NoError(t, tr.Exec("add", escaped, "--handle", "@esc_dollar"),
		"escaped form must pass detection and the add-time ping")

	src, err := tr.Run.Config.Collection.Get("@esc_dollar")
	require.NoError(t, err)
	require.Equal(t, escaped, src.Location.Reveal(), "the typed template form is what gets stored")
}

// TestCmdAdd_SQLiteLocation_RawDollarDollar verifies that the '$$'
// add-time check also covers driver-prefixed file-DB locations. This
// matters doubly for SQLite: it CREATES missing files on open, so
// without the check, the add-time ping would silently create and open
// an empty DB at the interpreted path while the user's real database
// is never touched.
func TestCmdAdd_SQLiteLocation_RawDollarDollar(t *testing.T) {
	dir := tu.TempDir(t)
	fpath := filepath.Join(dir, "my$$file.db")
	require.NoError(t, os.WriteFile(fpath, []byte{}, 0o600))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	err := tr.Exec("add", "sqlite3:"+fpath,
		"--handle", "@sl_raw_dollar", "--driver", "sqlite3", "--skip-verify")
	require.Error(t, err,
		"raw '$$' sqlite path whose interpreted form doesn't exist must be rejected at add time")
	require.Contains(t, err.Error(), "$$")

	// The escaped form works end-to-end (ping included).
	tr = testrun.New(th.Context, t, nil)
	escaped := "sqlite3:" + strings.ReplaceAll(fpath, "$", "$$")
	require.NoError(t, tr.Exec("add", escaped, "--handle", "@sl_esc_dollar", "--driver", "sqlite3"),
		"escaped sqlite form must pass the check and the add-time ping")
}

// TestCmdAdd_RawDollarDollar_DetectionErrorExplainsEscape verifies that
// a detection failure still explains the '$$' interpretation.
func TestCmdAdd_RawDollarDollar_DetectionErrorExplainsEscape(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	// Unrecognized extension and no file at either form: detection
	// byte-sniffs the interpreted path and fails.
	err := tr.Exec("add", filepath.Join(tu.TempDir(t), "data$$file.xyz"),
		"--handle", "@nofile_dollar", "--skip-verify")
	require.Error(t, err)
	require.Contains(t, err.Error(), "$$",
		"detection failure must explain the '$$' interpretation")
}

func TestCmdAdd_AmbiguousURL(t *testing.T) {
	const canary = "SqHandleCanary1816"
	const loc = "http://alice:1234/" + canary + "@host.csv"
	for _, format := range []string{"", "--verbose", "--json", "--yaml"} {
		t.Run(format, func(t *testing.T) {
			var log bytes.Buffer
			ctx := lg.NewContext(context.Background(),
				slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
			tr := testrun.New(ctx, t, nil)
			args := []string{"add", "--skip-verify", loc}
			if format != "" {
				args = append(args, format)
			}
			require.NoError(t, tr.Exec(args...))
			src, err := tr.Run.Config.Collection.Get("@source")
			require.NoError(t, err)
			require.Equal(t, loc, src.Location.Reveal())
			require.Contains(t, tr.Out.String(), "@source")
			require.Contains(t, log.String(), "level=WARN")
			require.Contains(t, log.String(), "Using a generic handle")
			require.NotContains(t, tr.Out.String(), canary)
			require.NotContains(t, tr.ErrOut.String(), canary)
			require.NotContains(t, log.String(), canary)
		})
	}
}

func TestCmdAdd_AmbiguousURLInvalidPort(t *testing.T) {
	for _, port := range []string{"badport", "65536"} {
		t.Run(port, func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil)
			loc := "https://example.test:" + port + "/report@home.csv"
			err := tr.Exec("add", "--driver", "csv", "--skip-verify", loc)
			require.ErrorContains(t, err, "invalid HTTP location: invalid port")
			require.NotContains(t, err.Error(), "report@home")
			require.Empty(t, tr.Run.Config.Collection.Handles())
		})
	}
}

func TestCmdAdd_AmbiguousURLExplicitHandle(t *testing.T) {
	var log bytes.Buffer
	ctx := lg.NewContext(context.Background(),
		slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Exec("add", "--skip-verify", "--handle", "@reports",
		"https://example.test:8443/report@home.csv"))
	require.Equal(t, []string{"@reports"}, tr.Run.Config.Collection.Handles())
	require.NotContains(t, log.String(), "Using a generic handle")

	require.NoError(t, tr.Reset().Exec("ls", "--json"))
	require.Contains(t, tr.Out.String(), "@reports")
	require.Contains(t, tr.Out.String(), "xxxxx")
	require.NotContains(t, tr.Out.String(), "report@home.csv")
}

// TestCmdAdd_MalformedURLOmitsPassword verifies that sq add doesn't show the
// password of a database URL that doesn't parse, with or without --handle.
func TestCmdAdd_MalformedURLOmitsPassword(t *testing.T) {
	const canary = "SqAddCanary1561"
	for _, loc := range []string{
		"postgres://alice:" + canary + "/x@127.0.0.1/sakila",
		"postgres://alice:x/" + canary + "@127.0.0.1/sakila",
		"mysql://alice:" + canary + "#x@127.0.0.1/sakila",
		"postgres://alice:" + canary,
	} {
		for _, args := range [][]string{nil, {"--handle", "@h"}} {
			t.Run(tu.Name(loc, len(args)), func(t *testing.T) {
				var log bytes.Buffer
				ctx := lg.NewContext(context.Background(),
					slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
				tr := testrun.New(ctx, t, nil).Hush()
				err := tr.Exec(append([]string{"add", loc}, args...)...)
				require.ErrorContains(t, err, "location: invalid port at byte")
				require.NotContains(t, err.Error(), canary)
				require.NotContains(t, tr.Out.String(), canary)
				require.NotContains(t, tr.ErrOut.String(), canary)
				require.NotContains(t, log.String(), canary)
				require.Empty(t, tr.Run.Config.Collection.Handles())
			})
		}
	}
}

// TestCmdAdd_PostgresKeywordsOmitPassword checks that the handle has no password in it
// if --driver says that a location is for Postgres, and the location isn't a URL.
func TestCmdAdd_PostgresKeywordsOmitPassword(t *testing.T) {
	const canary = "SqAddCanary2101"
	for _, tc := range []struct {
		loc      string
		wantWarn bool
	}{
		{"${env:PG_BASE}?user=alice&password=" + canary, true},
		{"host=db user=alice password=" + canary + " dbname=${env:DB}", false},
		{"host=db user=alice password=" + canary, false},
	} {
		for _, format := range []string{"--text", "--verbose", "--json", "--yaml"} {
			t.Run(tu.Name(tc.loc, format), func(t *testing.T) {
				var log bytes.Buffer
				ctx := lg.NewContext(context.Background(),
					slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
				tr := testrun.New(ctx, t, nil)
				for _, handle := range []string{"@source", "@source2"} {
					require.NoError(t, tr.Reset().Exec("add", "--driver", "postgres", "--skip-verify", tc.loc, format))
					src, err := tr.Run.Config.Collection.Get(handle)
					require.NoError(t, err)
					require.Equal(t, tc.loc, src.Location.Reveal())
					require.Contains(t, tr.Out.String(), handle)
					require.NotContains(t, tr.Out.String(), canary)
					require.NotContains(t, tr.ErrOut.String(), canary)
				}
				require.Equal(t, []string{"@source", "@source2"}, tr.Run.Config.Collection.Handles())
				require.Equal(t, tc.wantWarn, strings.Contains(log.String(), "Using a generic handle"))
				require.NotContains(t, log.String(), canary)
			})
		}
	}

	t.Run("verify", func(t *testing.T) {
		t.Setenv("SQ_TEST_DB", "sakila")
		var log bytes.Buffer
		ctx := lg.NewContext(context.Background(),
			slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
		tr := testrun.New(ctx, t, nil).Hush()
		err := tr.Exec("add", "--driver", "postgres",
			"host=127.0.0.1 port=1 user=alice password="+canary+" dbname=${env:SQ_TEST_DB}")
		require.ErrorContains(t, err, "ping @source")
		require.NotContains(t, fmt.Sprintf("%+v", err), canary)
		require.NotContains(t, tr.Out.String(), canary)
		require.NotContains(t, tr.ErrOut.String(), canary)
		require.NotContains(t, log.String(), canary)
	})

	for _, tc := range []struct{ driver, loc, want string }{
		{"postgres", "${env:PG_DSN}", "@pg_dsn"},
		{" postgres ", "host=db password=" + canary + " dbname=${env:DB}", "@source"},
	} {
		t.Run(tu.Name(tc.driver, tc.loc), func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil)
			require.NoError(t, tr.Exec("add", "--driver", tc.driver, "--skip-verify", tc.loc))
			require.Equal(t, []string{tc.want}, tr.Run.Config.Collection.Handles())
		})
	}
}

// TestCmdAdd_HandleOmitsPassword checks that for each driver whose locations sq can parse, the
// handle has no password in it, and sq add stores the location as it was typed.
func TestCmdAdd_HandleOmitsPassword(t *testing.T) {
	t.Parallel()

	const placeholderURL = "${env:BASE}?user=alice&password=hunter2"
	for _, tc := range []struct{ driver, loc, want string }{
		{"postgres", placeholderURL, "@source"},
		{"sqlserver", placeholderURL, "@source"},
		{"mysql", placeholderURL, "@source"},
		{"clickhouse", placeholderURL, "@source"},
		{"oracle", placeholderURL, "@source"},
		{"sqlserver", "server=db;user id=alice;password=hunter2;database=${env:DB}", "@source"},
		{"sqlserver", "odbc:server=db;password=hunter2;database=${env:DB}", "@source"},
		{"mysql", "alice:hunter2@tcp(${env:H})/sakila", "@source"},
		{"clickhouse", "//alice:hunter2@${env:H}", "@source"},

		{"sqlserver", "server=db;user id=alice;password=hunter2", "@source"},
		{"sqlserver", "odbc:server=db;password=hunter2", "@source"},
		{"sqlserver", "server=db;password=pa$$hunter2", "@source"},
		{"postgres", "host=db.invalid user=alice password=hunter2", "@source"},

		// Its library reads this as a keyword string.
		{"sqlserver", "postgres://alice:hunter2@h/d", "@source"},

		{"postgres", "postgres://alice:hunter2@h/sakila", "@sakila"},
		{"sqlserver", "sqlserver://alice:hunter2@h?database=sakila", "@sakila"},
		{"mysql", "mysql://alice:hunter2@h/sakila", "@sakila"},
		{"clickhouse", "clickhouse://alice:hunter2@h:9000/sakila", "@sakila"},
		{"clickhouse", "http://alice:hunter2@h:8123/sakila", "@sakila"},
		{"oracle", "oracle://alice:hunter2@h:1521/sakila", "@sakila"},
		{"mysql", "${env:SAKILA}", "@sakila"},
	} {
		t.Run(tu.Name(tc.driver, tc.loc), func(t *testing.T) {
			t.Parallel()

			tr := testrun.New(t.Context(), t, nil).Hush()
			require.NoError(t, tr.Exec("add", "--skip-verify", "--driver", tc.driver, tc.loc))
			src, err := tr.Run.Config.Collection.Get(tc.want)
			require.NoError(t, err)
			require.Equal(t, tc.loc, src.Location.Reveal())
			require.NotContains(t, tr.Out.String()+tr.ErrOut.String(), "hunter2")
		})
	}
}

// TestCmdAdd_ServerNotPath checks that the working directory is added only to the path of a file.
func TestCmdAdd_ServerNotPath(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)

	tr := testrun.New(t.Context(), t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--skip-verify", "--driver", "csv", "actor.csv"))
	src, err := tr.Run.Config.Collection.Get("@actor")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(wd, "actor.csv"), src.Location.Reveal())

	tr = testrun.New(t.Context(), t, nil).Hush()
	err = tr.Exec("add", "--driver", "clickhouse", "jdbc:clickhouse://db.invalid/d")
	require.Error(t, err)
	require.NotContains(t, err.Error(), wd)
	require.Empty(t, tr.Run.Config.Collection.Handles())
}

// TestCmdAdd_PasswordNeedsURL checks that sq add doesn't drop a password that it has nowhere to put.
func TestCmdAdd_PasswordNeedsURL(t *testing.T) {
	for _, store := range []string{"inline", "keyring"} {
		tr := testrun.New(t.Context(), t, nil).Hush()
		tr.PipeStdin("hunter2\n")
		err := tr.Exec("add", "--skip-verify", "--driver", "postgres", "--store", store, "-p",
			"host=db.invalid user=alice")
		require.ErrorContains(t, err, "requires a URL location")
		require.Empty(t, tr.Run.Config.Collection.Handles())
	}
}

// TestCmdAdd_StoreKeyringMalformedURLOmitsPassword verifies that sq add
// --store keyring doesn't show the location that it rejects.
func TestCmdAdd_StoreKeyringMalformedURLOmitsPassword(t *testing.T) {
	const canary = "SqAddCanary1561"
	tr := testrun.New(context.Background(), t, nil).Hush()
	err := tr.Exec("add", "postgres://alice:"+canary, "--handle", "@h", "--driver", "postgres", "--store", "keyring")
	require.ErrorContains(t, err, "invalid postgres location: ")
	require.NotContains(t, err.Error(), canary)
}

// TestCmdInspect_MalformedURLOmitsPlaceholderSecret verifies that inspecting or
// pinging a source whose location isn't a valid URL doesn't show the password,
// which is only in the location once its placeholder is resolved.
func TestCmdInspect_MalformedURLOmitsPlaceholderSecret(t *testing.T) {
	const canary = "SqInspectCanary1561"
	t.Setenv("SQ_TEST_CANARY_PW", canary)
	for _, typ := range []drivertype.Type{
		drivertype.MySQL, drivertype.Oracle, drivertype.Pg, drivertype.MSSQL,
		drivertype.ClickHouse, drivertype.Rqlite, drivertype.Cassandra,
	} {
		t.Run(typ.String(), func(t *testing.T) {
			var log bytes.Buffer
			ctx := lg.NewContext(context.Background(),
				slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
			src := source.Source{
				Handle:   "@h",
				Location: location.Parse(typ, typ.String()+"://alice:${env:SQ_TEST_CANARY_PW}@127.0.0.1:x/sakila"),
			}
			for _, cmd := range []string{"inspect", "ping"} {
				tr := testrun.New(ctx, t, nil).Hush().Add(src)
				err := tr.Exec(cmd, "@h")
				require.Error(t, err)
				require.NotContains(t, err.Error(), canary)
				require.NotContains(t, tr.Out.String(), canary)
				require.NotContains(t, tr.ErrOut.String(), canary)
				require.NotContains(t, log.String(), canary)
			}
		})
	}
}

func TestCmdAdd_AmbiguousURLVerify(t *testing.T) {
	const path = "/report@home.csv"
	var requested atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		requested.Store(true)
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte("id,name\n1,alice\n"))
	}))
	defer srv.Close()

	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("add", srv.URL+path))
	require.True(t, requested.Load())
	require.Equal(t, []string{"@source"}, tr.Run.Config.Collection.Handles())
}

// TestCmdAdd_DetectTypeRegistersSecrets checks that a remote location's secrets
// are added to the run's scrubber even if sq can't detect the driver type. By
// then, sq has sent them in a request, and logged the response.
func TestCmdAdd_DetectTypeRegistersSecrets(t *testing.T) {
	var reqs atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, password, _ := r.BasicAuth(); password == "hunter2pass" {
			reqs.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	loc := "http://alice:hunter2pass@" + srv.Listener.Addr().String() + "/x?token=tok3nvalue"
	t.Setenv("SQ_TEST_ADD_DETECT", loc)

	for _, arg := range []string{loc, "${env:SQ_TEST_ADD_DETECT}"} {
		t.Run(tu.Name(arg), func(t *testing.T) {
			reqs.Store(0)
			tr := testrun.New(t.Context(), t, nil).Hush()
			require.Error(t, tr.Exec("add", "--handle", "@a", arg))
			require.Positive(t, reqs.Load())
			require.Equal(t, "xxxxx xxxxx xxxxx",
				tr.Run.SecretRegistry.Scrubber().Scrub("alice hunter2pass tok3nvalue"))
		})
	}
}

// TestCmdAdd_ErrorNamesDriver checks that an error still names the driver if the
// password is the same word.
func TestCmdAdd_ErrorNamesDriver(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil)
	require.Error(t, tr.Exec("add", "--handle", "@m", "--driver.csv.delim=comma", "mysql://root:mysql@127.0.0.1:1/x"))
	require.Contains(t, tr.ErrOut.String(), "option {driver.csv.delim} does not apply to mysql source @m")
}

func TestCmdAdd_FileDetectionOmitsCredentials(t *testing.T) {
	const canary = "SqAddCanary1561"

	for _, tc := range []struct {
		name, path, wantMsg string
		setup               func(string) error
	}{
		{name: "missing_file", path: "host=db password=" + canary, wantMsg: "detect: open"},
		{name: "escaped_dollar", path: "user/" + canary + "$$@db/service", wantMsg: "escaped literal"},
		{
			name:    "unknown_type",
			path:    "server=db;password=" + canary,
			wantMsg: "unable to determine driver type",
			setup:   func(loc string) error { return os.WriteFile(loc, nil, 0o600) },
		},
		{
			name:    "directory",
			path:    "server=db;password=" + canary,
			wantMsg: "detect:",
			setup:   func(loc string) error { return os.Mkdir(loc, 0o700) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc := filepath.Join(tu.TempDir(t), tc.path)
			if tc.setup != nil {
				require.NoError(t, tc.setup(loc))
			}

			var log bytes.Buffer
			ctx := lg.NewContext(context.Background(),
				slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
			tr := testrun.New(ctx, t, nil)
			err := tr.Exec("add", loc)
			require.Error(t, err)
			if tc.setup == nil {
				require.ErrorIs(t, err, os.ErrNotExist)
			}
			require.Contains(t, tr.ErrOut.String(), tc.wantMsg)
			require.Contains(t, log.String(), "EXECUTION FAILED")
			require.NotContains(t, tr.ErrOut.String(), canary)
			require.NotContains(t, log.String(), canary)
		})
	}
}

// TestCmdAdd_DetectionMasksPassword checks that if sq add can't tell which driver a location
// with a placeholder is for, its errors and log don't show any of the password.
func TestCmdAdd_DetectionMasksPassword(t *testing.T) {
	t.Setenv("SQ_TEST_ADD_SET", "db")

	for i, tc := range []struct{ loc, want string }{
		// SQL Server
		{`server=${env:H};password="hun;ter2"`, "xxxxx"},
		{`server=${env:H};user id=alice;password="hun;database=ter2;x"`, "xxxxx"},
		{`server=${env:H};password="hun://ter2;x"`, "xxxxx"},
		{"server=${env:H};password=hun;ter2", "xxxxx"},
		{"server=${env:H};password=hun;ter2=x", "xxxxx"},
		{"server=${env:H};password={hun;database=ter2}", "xxxxx"},
		{"odbc:server=${env:H};password={hun;ter2}", "xxxxx"},
		{`odbc:server=${env:H};password="hun;database=ter2;pwd=x"`, "xxxxx"},

		// Postgres
		{"host=${env:H} password='hun;ter2' user=alice", "xxxxx"},
		{"host=${env:H} password='hun ter2' user=alice", "xxxxx"},
		{"host=${env:H} password=hun;ter2=x user=alice", "xxxxx"},
		{"host=${env:H} password=hun;database=ter2", "xxxxx"},
		{`host=${env:H} password=hun\ ter2 user=alice`, "xxxxx"},
		{"user=${env:H} password=hun;database=ter2", "xxxxx"},
		{"password='hun;database=ter2;pwd=x' dbname=${env:H}", "xxxxx"},

		// Others
		{"alice:hun/ter2@tcp(${env:H})/db", "xxxxx"},
		{"alice:hun=ter2@tcp(${env:H})/db?parseTime=true", "xxxxx"},
		{"alice/hunter2@${env:H}", "xxxxx"},
		{"alice/hun://ter2@${env:H}", "xxxxx"},
		{"${env:H}://alice:hunter2@h/d", "${env:H}xxxxx"},
		{"mongodb://alice:hunter2@${env:H}/d", "xxxxx"}, // sq doesn't know the scheme.
		{"${env:H}?user=alice&password=hun&ter2", "${env:H}?user=xxxxx&password=xxxxx&xxxxx"},
		{`${env:H}?user=alice;password="hun;ter2"`, "${env:H}?xxxxx"},

		// These have no password, or one that's masked as before.
		{"${env:H}", "${env:H}"},
		{"${env:H}/data.xyz", "${env:H}/data.xyz"},
		{"${env:H}/report@2024.xyz", "${env:H}/report@2024.xyz"},
		{"postgres://alice:hunter2@h:x/${env:H}", "postgres://xxxxx"},
	} {
		for envar, wantErr := range map[string]string{
			"SQ_TEST_ADD_SET":   "could not infer driver from %s: ",
			"SQ_TEST_ADD_UNSET": "resolve %s (pass --driver",
		} {
			loc := strings.ReplaceAll(tc.loc, "env:H", "env:"+envar)
			t.Run(tu.Name(i, envar), func(t *testing.T) { // The log has the name of the test.
				var log bytes.Buffer
				ctx := lg.NewContext(t.Context(),
					slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
				tr := testrun.New(ctx, t, nil).Hush()
				err := tr.Exec("add", "--skip-verify", "--handle", "@h", loc)
				require.ErrorContains(t, err, fmt.Sprintf(wantErr, strings.ReplaceAll(tc.want, "env:H", "env:"+envar)))
				for _, got := range []string{tr.Out.String(), tr.ErrOut.String(), log.String(), err.Error()} {
					require.NotContains(t, got, "hun")
					require.NotContains(t, got, "ter2")
				}
			})
		}
	}
}

// TestCmdAdd_FileDetectionMasksQuotedPassword is like TestCmdAdd_DetectionMasksPassword, but the
// location has no placeholder, so sq looks for a file with that name.
func TestCmdAdd_FileDetectionMasksQuotedPassword(t *testing.T) {
	for i, loc := range []string{
		`server=db;password="hun;ter2"`,
		"odbc:server=db;password={hun;ter2}",
		"host=db password='hun;ter2' user=alice",
		"alice:hun/ter2@tcp(h)/db",
		"alice/hunter2@h",
	} {
		for _, suffix := range []string{"", "$$"} {
			t.Run(tu.Name(i, suffix), func(t *testing.T) {
				var log bytes.Buffer
				ctx := lg.NewContext(t.Context(),
					slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
				tr := testrun.New(ctx, t, nil).Hush()
				err := tr.Exec("add", "--skip-verify", loc+suffix)
				// The reason that follows differs on Windows, where some of these can't be file names.
				require.ErrorContains(t, err, "detect: open <location>: ")
				for _, got := range []string{tr.Out.String(), tr.ErrOut.String(), log.String(), err.Error()} {
					require.NotContains(t, got, "hun")
					require.NotContains(t, got, "ter2")
				}
			})
		}
	}
}

// newRqliteMockHandlerForCLI returns an HTTP handler that satisfies gorqlite's
// cluster discovery protocol, suitable for CLI-level seam tests. hostPtr is a
// pointer to the "host:port" string of the test server resolved at request time
// so the handler can be constructed before the server URL is known.
//
// The handler responds to:
//   - GET /status  — returns a minimal JSON body with a top-level "node" key.
//   - GET /nodes   — returns the test server as the single leader, using the
//     scheme dictated by tlsNodes: "https" when true, "http" when false.
//   - GET /db/query — returns a minimal single-row result (used by PingContext).
//
// The tlsNodes parameter controls the scheme in the /nodes response. Set it to
// true when the test server itself is a TLS server (httptest.NewTLSServer), and
// false for plain HTTP servers. A mismatch causes gorqlite to connect to the
// wrong scheme during cluster discovery, and Ping will fail.
func newRqliteMockHandlerForCLI(hostPtr *string, tlsNodes bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/status":
			// Return a store.leader raft addr with no matching metadata api_addr
			// so gorqlite falls back to /nodes to resolve the HTTP API address.
			_, _ = w.Write([]byte(`{"node":{},"store":{"leader":"127.0.0.1:4002","metadata":{}}}`))
		case "/nodes":
			// Return the test server itself as the reachable leader with the
			// appropriate scheme so gorqlite connects via the right protocol.
			scheme := "http"
			if tlsNodes {
				scheme = "https"
			}
			body := fmt.Sprintf(
				`{"1":{"api_addr":"%s://%s","addr":"127.0.0.1:4002","reachable":true,"leader":true}}`,
				scheme, *hostPtr,
			)
			_, _ = w.Write([]byte(body))
		case "/db/query":
			_, _ = w.Write([]byte(`{"results":[{"columns":["1"],"types":["integer"],"values":[[1]]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// TestCmdAdd_Rqlite_ConnParamDetection exercises the sq add detection seam
// end-to-end against httptest servers. The TLS subtest swaps
// http.DefaultTransport so the detector's default-verification probe trusts the
// test server's cert; for that reason this test must not run in parallel.
func TestCmdAdd_Rqlite_ConnParamDetection(t *testing.T) {
	t.Run("tls_endpoint_detected_and_persisted", func(t *testing.T) {
		var host string
		server := httptest.NewTLSServer(newRqliteMockHandlerForCLI(&host, true))
		t.Cleanup(server.Close)
		host = server.Listener.Addr().String()

		// The CLI-built detector uses http.DefaultTransport (nil transport).
		// Swap in one that trusts the test cert so the HTTPS probe succeeds.
		ogTransport := http.DefaultTransport
		http.DefaultTransport = server.Client().Transport
		t.Cleanup(func() { http.DefaultTransport = ogTransport })

		tr := testrun.New(context.Background(), t, nil)
		err := tr.Exec("add", "--handle", "@rq_detect", "rqlite://"+host)
		require.NoError(t, err)

		src, err := tr.Run.Config.Collection.Get("@rq_detect")
		require.NoError(t, err)
		require.Contains(t, src.Location.Reveal(), "tls=true",
			"detection must persist tls=true for a TLS-only endpoint")
	})

	t.Run("plain_http_endpoint_not_rewritten", func(t *testing.T) {
		var host string
		server := httptest.NewServer(newRqliteMockHandlerForCLI(&host, false))
		t.Cleanup(server.Close)
		host = server.Listener.Addr().String()

		tr := testrun.New(context.Background(), t, nil)
		err := tr.Exec("add", "--handle", "@rq_plain", "rqlite://"+host)
		require.NoError(t, err)

		src, err := tr.Run.Config.Collection.Get("@rq_plain")
		require.NoError(t, err)
		require.NotContains(t, src.Location.Reveal(), "tls",
			"plain-HTTP endpoint must not be rewritten")
	})

	t.Run("skip_verify_means_zero_probes", func(t *testing.T) {
		var host string
		var hits atomic.Int64
		inner := newRqliteMockHandlerForCLI(&host, false)
		server := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				inner.ServeHTTP(w, r)
			},
		))
		t.Cleanup(server.Close)
		host = server.Listener.Addr().String()

		tr := testrun.New(context.Background(), t, nil)
		err := tr.Exec("add", "--skip-verify", "--handle", "@rq_skip",
			"rqlite://"+host)
		require.NoError(t, err)
		require.Equal(t, int64(0), hits.Load(),
			"--skip-verify must suppress detection AND ping")
	})

	t.Run("placeholder_location_not_rewritten", func(t *testing.T) {
		// A ${env:...} placeholder location: detection must skip, so the
		// persisted location is byte-identical to the input.
		t.Setenv("SQ_TEST_RQ_DSN", "rqlite://localhost:4001")

		tr := testrun.New(context.Background(), t, nil)
		err := tr.Exec("add", "--skip-verify", "--driver", "rqlite",
			"--handle", "@rq_ph", "${env:SQ_TEST_RQ_DSN}")
		require.NoError(t, err)

		src, err := tr.Run.Config.Collection.Get("@rq_ph")
		require.NoError(t, err)
		require.Equal(t, "${env:SQ_TEST_RQ_DSN}", src.Location.Reveal(),
			"placeholder location must be persisted untouched")
	})

	t.Run("placeholder_gate_skips_detection", func(t *testing.T) {
		// Pins the placeholder gate in detectConnParamsForAdd
		// specifically (the prior subtest exits via the --skip-verify
		// gate and never reaches it). A TLS endpoint behind a
		// placeholder, WITHOUT --skip-verify and WITHOUT a transport
		// swap: the add must fail, and the failure mode reveals which
		// code ran. With the gate, detection is skipped and Ping fails
		// with the TLS-signal hint. Without the gate, detection would
		// run against the resolved location, hit the untrusted test
		// cert, and fail with the cert-verification error instead.
		var host string
		server := httptest.NewTLSServer(newRqliteMockHandlerForCLI(&host, true))
		t.Cleanup(server.Close)
		host = server.Listener.Addr().String()

		t.Setenv("SQ_TEST_RQ_TLS_DSN", "rqlite://"+host)

		tr := testrun.New(context.Background(), t, nil)
		err := tr.Exec("add", "--driver", "rqlite",
			"--handle", "@rq_ph_tls", "${env:SQ_TEST_RQ_TLS_DSN}")
		require.Error(t, err)
		require.Contains(t, err.Error(), "appears to require TLS",
			"failure must come from Ping enrichment, proving detection was skipped")
		require.NotContains(t, err.Error(), "certificate could not be verified",
			"detection's cert error would mean the placeholder gate did not fire")
	})

	t.Run("probe_registers_password", func(t *testing.T) {
		// The probe fails, as the cert isn't trusted, so there's no ping.
		var host string
		server := httptest.NewTLSServer(newRqliteMockHandlerForCLI(&host, true))
		t.Cleanup(server.Close)
		host = server.Listener.Addr().String()

		tr := testrun.New(t.Context(), t, nil)
		err := tr.Exec("add", "--handle", "@rq_pw", "rqlite://alice:hunter2@"+host)
		require.ErrorContains(t, err, "certificate could not be verified")
		require.Equal(t, "alice xxxxx", tr.Run.SecretRegistry.Scrubber().Scrub("alice hunter2"))
	})
}

// TestFilterToAdvertisedParams pins the subset-invariant contract clause:
// detected keys not advertised by the driver's ConnParams are dropped (a driver
// bug must not fail the user's add).
func TestFilterToAdvertisedParams(t *testing.T) {
	tr := testrun.New(context.Background(), t, nil)
	drvr, err := tr.Run.DriverRegistry.DriverFor(drivertype.Rqlite)
	require.NoError(t, err)

	src := &source.Source{
		Handle:   "@rq",
		Location: location.Parse(drivertype.Rqlite, "rqlite://host:4001"),
	}
	in := url.Values{
		"tls":           {"true"}, // advertised by rqlite ConnParams
		"bogusDetected": {"x"},    // NOT advertised: must be dropped
	}
	out := cli.FilterToAdvertisedParams(context.Background(), drvr, src, in)
	require.Equal(t, url.Values{"tls": []string{"true"}}, out)

	t.Run("non-sql driver drops all params", func(t *testing.T) {
		// A non-SQLDriver advertises no ConnParams, so nothing can be
		// validated against the subset invariant: everything is dropped.
		out := cli.FilterToAdvertisedParams(context.Background(), nonSQLDriverStub{}, src,
			url.Values{"tls": {"true"}})
		require.Empty(t, out)
	})
}

// nonSQLDriverStub implements driver.Driver but NOT driver.SQLDriver.
// Only the type assertion in filterToAdvertisedParams matters; the
// methods are never called.
type nonSQLDriverStub struct{}

func (nonSQLDriverStub) Open(context.Context, *source.Source, driver.AccessMode) (driver.Grip, error) {
	panic("not implemented")
}

func (nonSQLDriverStub) Ping(context.Context, *source.Source, driver.AccessMode) error {
	panic("not implemented")
}

func (nonSQLDriverStub) DriverMetadata() driver.Metadata {
	return driver.Metadata{}
}

func (nonSQLDriverStub) ValidateSource(*source.Source) (*source.Source, error) {
	panic("not implemented")
}

// dollarDirNames are directory names containing bytes significant in
// the placeholder-template grammar. Adding a source via a relative
// path from inside such a directory splices these filesystem bytes
// into the stored location template, which must escape them (gh #797).
var dollarDirNames = []string{
	"q$exports",
	"q$$exports",
	"${env:X}",
}

// chdirDollarDir creates dirName under a fresh temp dir, chdirs into
// it, and returns the resolved cwd (os.Getwd after chdir, so macOS
// /tmp symlinks don't skew expectations). Subtests using a dirName
// that can't exist on Windows (':' is invalid in a path component)
// are skipped there; the plain '$' dir names still run.
func chdirDollarDir(t *testing.T, dirName string) string {
	t.Helper()
	tu.SkipWindowsIf(t, strings.Contains(dirName, ":"),
		"dir name %q contains ':', which is invalid in a Windows path component", dirName)
	dir := filepath.Join(tu.TempDir(t), dirName)
	require.NoError(t, os.Mkdir(dir, 0o750))
	t.Chdir(dir)
	cwd, err := os.Getwd()
	require.NoError(t, err)
	return cwd
}

// TestCmdAdd_CwdDollarDir_CSV is the gh #797 round trip for the
// generic document-file path (location.Abs): sq add of a relative CSV
// path from inside a directory whose name contains '$' bytes must (a)
// succeed, (b) store a template that resolves back to the true
// filesystem path, (c) form no accidental ${scheme:path} ref, and (d)
// remain queryable end to end.
func TestCmdAdd_CwdDollarDir_CSV(t *testing.T) {
	for _, dirName := range dollarDirNames {
		t.Run(tu.Name(dirName), func(t *testing.T) {
			cwd := chdirDollarDir(t, dirName)
			require.NoError(t, os.WriteFile("actor.csv", []byte("a,b\n1,2\n3,4\n"), 0o600))

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			const handle = "@actor797"
			// No --skip-verify: the post-add ping exercises the
			// connect-time resolution of the stored template.
			require.NoError(t, tr.Exec("add", "actor.csv", "--handle", handle),
				"sq add of a relative path must succeed when the cwd contains '$' bytes")

			src, err := tr.Run.Config.Collection.Get(handle)
			require.NoError(t, err)

			refs, err := secret.ExtractRefs(src.Location.Reveal())
			require.NoError(t, err, "stored template must parse cleanly")
			require.Empty(t, refs, "filesystem-derived bytes must not form placeholder refs")

			resolvedSrc, err := driver.ResolveSourceSecrets(th.Context, nil, src)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(cwd, "actor.csv"), resolvedSrc.Location.Reveal(),
				"resolved location must be the true filesystem path")

			// And the source is actually queryable.
			tr = testrun.New(th.Context, t, tr)
			require.NoError(t, tr.Exec(".data", "--json"))
			var results []map[string]any
			tr.Bind(&results)
			require.Len(t, results, 2)
		})
	}
}

// TestCmdAdd_CwdDollarDir_FileDB is the gh #797 round trip for the
// file-DB munge path (sqlite3, duckdb). The sqlite3 case pings (which
// would create a stray DB file at a misinterpreted path if the cwd
// bytes weren't escaped); duckdb skips verification since no real
// duckdb database file is available here.
func TestCmdAdd_CwdDollarDir_FileDB(t *testing.T) {
	drvrs := []struct {
		typ        drivertype.Type
		prefix     string
		fname      string
		skipVerify bool
	}{
		{typ: drivertype.SQLite, prefix: "sqlite3://", fname: "sakila.db"},
		{typ: drivertype.DuckDB, prefix: "duckdb://", fname: "sakila.duckdb", skipVerify: true},
	}

	for _, drvr := range drvrs {
		for _, dirName := range dollarDirNames {
			t.Run(tu.Name(drvr.typ.String(), dirName), func(t *testing.T) {
				cwd := chdirDollarDir(t, dirName)
				require.NoError(t, os.WriteFile(drvr.fname, nil, 0o600))

				th := testh.New(t)
				tr := testrun.New(th.Context, t, nil)
				const handle = "@filedb797"
				args := []string{"add", drvr.fname, "--driver", drvr.typ.String(), "--handle", handle}
				if drvr.skipVerify {
					args = append(args, "--skip-verify")
				}
				require.NoError(t, tr.Exec(args...),
					"sq add of a relative path must succeed when the cwd contains '$' bytes")

				src, err := tr.Run.Config.Collection.Get(handle)
				require.NoError(t, err)

				wantTmpl := drvr.prefix + filepath.ToSlash(filepath.Join(secret.Escape(cwd), drvr.fname))
				require.Equal(t, wantTmpl, src.Location.Reveal(),
					"stored template must escape the cwd-derived bytes")

				refs, err := secret.ExtractRefs(src.Location.Reveal())
				require.NoError(t, err, "stored template must parse cleanly")
				require.Empty(t, refs, "filesystem-derived bytes must not form placeholder refs")

				resolvedSrc, err := driver.ResolveSourceSecrets(th.Context, nil, src)
				require.NoError(t, err)
				wantLit := drvr.prefix + filepath.ToSlash(filepath.Join(cwd, drvr.fname))
				require.Equal(t, wantLit, resolvedSrc.Location.Reveal(),
					"resolved location must be the true filesystem path")

				// The DB file the user pointed at must be the only file in
				// the dir: a misinterpreted path would have caused sqlite3
				// to create a stray DB elsewhere (or fail the ping).
				entries, err := os.ReadDir(cwd)
				require.NoError(t, err)
				require.Len(t, entries, 1)
				require.Equal(t, drvr.fname, entries[0].Name())
			})
		}
	}
}

// TestCmdAdd_DriverOptions verifies which driver option flags sq add saves to
// the new source, and that querying the source honors them. A TSV source keeps
// the CSV driver options, which the TSV driver honors (#2100). An option of
// another driver is an error, and no source is added (#2103).
func TestCmdAdd_DriverOptions(t *testing.T) {
	t.Parallel()

	const pipeData = "a|b\n1|2\n"

	testCases := []struct {
		name     string
		driver   string
		data     string // file contents; pipeData if empty
		args     []string
		wantOpts options.Options
		// wantRow, when non-nil, is the single row that querying .data on
		// the new source returns.
		wantRow map[string]any
		// wantErr, when non-empty, is a substring of the error that sq add
		// returns.
		wantErr string
	}{
		{
			name:     "csv_delim",
			driver:   "csv",
			args:     []string{"--driver.csv.delim=pipe"},
			wantOpts: options.Options{"driver.csv.delim": "pipe"},
			wantRow:  map[string]any{"a": float64(1), "b": float64(2)},
		},
		{
			name:     "tsv_delim",
			driver:   "tsv",
			args:     []string{"--driver.csv.delim=pipe"},
			wantOpts: options.Options{"driver.csv.delim": "pipe"},
			wantRow:  map[string]any{"a": float64(1), "b": float64(2)},
		},
		{
			name:     "tsv_empty_as_null_default",
			driver:   "tsv",
			data:     "a\tb\n1\t\n",
			wantOpts: options.Options{},
			wantRow:  map[string]any{"a": float64(1), "b": nil},
		},
		{
			name:     "tsv_empty_as_null_false",
			driver:   "tsv",
			data:     "a\tb\n1\t\n",
			args:     []string{"--driver.csv.empty-as-null=false"},
			wantOpts: options.Options{"driver.csv.empty-as-null": false},
			wantRow:  map[string]any{"a": float64(1), "b": ""},
		},
		{
			name:    "tsv_other_driver_opt",
			driver:  "tsv",
			args:    []string{"--driver.databricks.ansi-mode=false"},
			wantErr: "option {driver.databricks.ansi-mode} does not apply to tsv source @data",
		},
		{
			name:    "csv_other_driver_opt",
			driver:  "csv",
			args:    []string{"--driver.databricks.ansi-mode=false"},
			wantErr: "option {driver.databricks.ansi-mode} does not apply to csv source @data",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data := tc.data
			if data == "" {
				data = pipeData
			}
			fp := filepath.Join(tu.TempDir(t), "data.txt")
			require.NoError(t, os.WriteFile(fp, []byte(data), 0o600))

			tr := testrun.New(context.Background(), t, nil)
			args := append([]string{"add", fp, "--handle=@data", "--driver=" + tc.driver}, tc.args...)
			err := tr.Exec(args...)
			if tc.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErr)
				_, err = tr.Run.Config.Collection.Get("@data")
				require.Error(t, err, "no source is added")
				return
			}
			require.NoError(t, err)

			gotSrc, err := tr.Run.Config.Collection.Get("@data")
			require.NoError(t, err)
			gotOpts := gotSrc.Options
			if gotOpts == nil {
				gotOpts = options.Options{}
			}
			require.Equal(t, tc.wantOpts, gotOpts)

			if tc.wantRow == nil {
				return
			}

			require.NoError(t, tr.Reset().Exec("@data.data", "--json"))
			var results []map[string]any
			tr.Bind(&results)
			require.Equal(t, []map[string]any{tc.wantRow}, results)
		})
	}
}

func TestCmdAdd_MalformedPlaceholder(t *testing.T) {
	const canary = "SqPlaceholderCanary"
	var log bytes.Buffer
	ctx := lg.NewContext(t.Context(),
		slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	tr := testrun.New(ctx, t, nil)
	err := tr.Exec("add", "postgres://alice:${"+canary+"}@db.example.test/sakila")
	require.ErrorContains(t, err, "missing ':' separator")
	require.Contains(t, tr.ErrOut.String(), "offset 17")
	require.Contains(t, log.String(), "EXECUTION FAILED")
	require.NotContains(t, tr.ErrOut.String(), canary)
	require.NotContains(t, log.String(), canary)
}

// absPath returns path, which starts with "/", as an absolute path on this OS.
func absPath(path string) string {
	if runtime.GOOS == "windows" {
		return "C:" + path
	}
	return path
}

// TestCmdAdd_StoreKeyring_AnySecret verifies that sq add moves any secret to the
// keyring, and not only a password before the "@" of a URL.
func TestCmdAdd_StoreKeyring_AnySecret(t *testing.T) {
	testCases := []struct {
		typ  drivertype.Type
		loc  string
		want string
	}{
		{drivertype.Pg, "postgres://localhost/sakila?user=alice&password=hunter2", "hunter2"},
		{drivertype.DuckDB, "duckdb://" + absPath("/data/x.duckdb") + "?s3_secret_access_key=hunter2", "hunter2"},
		{drivertype.CSV, "https://acme.com/x.csv?token=hunter2", "hunter2"},
		{drivertype.MySQL, "mysql://alice:@hunter2@localhost/sakila", "@hunter2"},
		// Go's URL parser rejects these, but the drivers accept them.
		{drivertype.Pg, "postgres://alice:hunt^er{2}@localhost/sakila", "hunt^er{2}"},
		{drivertype.Pg, "postgres://alice:hunter2@h1:5432,h2/sakila", "hunter2"},
		{drivertype.SQLite, "sqlite3://" + absPath("/data/100%.db") + "?_auth_pass=hunter2", "hunter2"},
	}
	for _, tc := range testCases {
		for _, fromConfig := range []bool{false, true} {
			t.Run(tu.Name(tc.typ, tc.loc, "config", fromConfig), func(t *testing.T) {
				gokeyring.MockInit()
				tr := testrun.New(testh.New(t).Context, t, nil)
				args := []string{"add", tc.loc, "--handle", "@h", "--driver", tc.typ.String(), "--skip-verify"}
				if fromConfig {
					tr.Run.Config.Options["secrets.store"] = "keyring"
				} else {
					args = append(args, "--store", "keyring")
				}
				require.NoError(t, tr.Exec(args...))

				src, err := tr.Run.Config.Collection.Get("@h")
				require.NoError(t, err)
				got, values := keyringValues(t, src.Location.Reveal())
				require.Equal(t, strings.Replace(tc.loc, tc.want, "${keyring:ID}", 1), got)
				require.Equal(t, []string{tc.want}, values)
			})
		}
	}
}

// TestCmdAdd_StoreKeyring_NoSecret verifies the error if there's nothing to put in
// the keyring.
func TestCmdAdd_StoreKeyring_NoSecret(t *testing.T) {
	testCases := []struct {
		typ drivertype.Type
		loc string
	}{
		{drivertype.CSV, "/data/x.csv"},
		{drivertype.DuckDB, "duckdb:///data/x.duckdb?access_mode=read_only"},
		{drivertype.Pg, "postgres://alice@db/sakila"},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.typ), func(t *testing.T) {
			gokeyring.MockInit()
			tr := testrun.New(testh.New(t).Context, t, nil).Hush()
			err := tr.Exec("add", tc.loc, "--handle", "@h", "--driver", tc.typ.String(),
				"--skip-verify", "--store", "keyring")
			require.EqualError(t, err, "--store keyring requires a password or other secret in the location, or --password")
		})
	}
}

// TestCmdAdd_StoreKeyringConfig_Malformed verifies that sq add doesn't save a secret in
// sq.yml if secrets.store is keyring, but the location is malformed.
func TestCmdAdd_StoreKeyringConfig_Malformed(t *testing.T) {
	gokeyring.MockInit()
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.Run.Config.Options["secrets.store"] = "keyring"
	err := tr.Exec("add", "mysql://alice:hunter2@db:port/sakila", "--handle", "@h", "--driver", "mysql", "--skip-verify")
	require.EqualError(t, err, "invalid mysql location: invalid port at byte 26")
	require.False(t, tr.Run.Config.Collection.IsExistingSource("@h"))
}

// TestCmdAdd_StoreKeyringConfig_ValidatesLocation verifies that the driver checks a
// location before it goes in the keyring, because it can't check a placeholder.
func TestCmdAdd_StoreKeyringConfig_ValidatesLocation(t *testing.T) {
	gokeyring.MockInit()
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.Run.Config.Options["secrets.store"] = "keyring"
	err := tr.Exec("add", "rqlite://localhost:4001?tls=bogus&password=hunter2",
		"--handle", "@h", "--driver", "rqlite", "--skip-verify")
	require.ErrorContains(t, err, `rqlite: tls must be "true" or "false"`)
	require.False(t, tr.Run.Config.Collection.IsExistingSource("@h"))
}

// TestCmdAdd_StoreKeyring_PasswordForFile verifies that sq add doesn't ignore a password
// that can't be added to the location.
func TestCmdAdd_StoreKeyring_PasswordForFile(t *testing.T) {
	gokeyring.MockInit()
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.PipeStdin("hunter2\n")
	err := tr.Exec("add", "/data/x.csv", "--handle", "@h", "--driver", "csv", "--skip-verify",
		"--store", "keyring", "-p")
	require.EqualError(t, err, "--store keyring requires a URL location")
	require.False(t, tr.Run.Config.Collection.IsExistingSource("@h"))
}

// TestCmdAdd_Placeholder_PasswordRejected verifies that sq add doesn't ignore -p if
// the location has a placeholder.
func TestCmdAdd_Placeholder_PasswordRejected(t *testing.T) {
	for _, loc := range []string{"${env:DSN}", "postgres://alice@${env:DB_HOST}/sakila"} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			tr := testrun.New(testh.New(t).Context, t, nil).Hush()
			tr.PipeStdin("hunter2\n")
			err := tr.Exec("add", loc, "--handle", "@h", "--driver", "postgres", "--skip-verify", "-p")
			require.EqualError(t, err, "--password is not supported when the location has a ${...} placeholder")
			require.False(t, tr.Run.Config.Collection.IsExistingSource("@h"))
		})
	}
}

// TestCmdAdd_StoreKeyringConfig_Placeholder verifies that if secrets.store is keyring, sq add moves
// a secret that's next to a placeholder, and leaves the placeholder where it is.
func TestCmdAdd_StoreKeyringConfig_Placeholder(t *testing.T) {
	const secretAndRef = "postgres://alice:hunter2@${env:DB_HOST}/sakila"
	testCases := []struct {
		name, store, loc string
		typ              drivertype.Type // Postgres by default
		want             string          // The same as loc by default
		wantValues       []string
	}{
		{
			name: "secret", store: "keyring", loc: secretAndRef,
			want:       "postgres://alice:${keyring:ID}@${env:DB_HOST}/sakila",
			wantValues: []string{"hunter2"},
		},
		{name: "inline", store: "inline", loc: secretAndRef},
		{name: "no_secret", store: "keyring", loc: "postgres://alice:${env:DB_PW}@db/sakila"},
		{name: "all", store: "keyring", loc: "${env:DSN}"},
		{name: "empty_password", store: "keyring", loc: "mysql://root:@${env:DB_HOST}/sakila", typ: drivertype.MySQL},
		{name: "http_user", store: "keyring", loc: "https://alice:${env:PW}@acme.com/x.csv", typ: drivertype.CSV},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gokeyring.MockInit()
			tr := testrun.New(testh.New(t).Context, t, nil).Hush()
			tr.Run.Config.Options["secrets.store"] = tc.store
			typ := cmp.Or(tc.typ, drivertype.Pg)
			require.NoError(t, tr.Exec("add", tc.loc, "--handle", "@h", "--driver", typ.String(), "--skip-verify"))
			require.Empty(t, tr.ErrOut.String())

			src, err := tr.Run.Config.Collection.Get("@h")
			require.NoError(t, err)
			got, values := keyringValues(t, src.Location.Reveal())
			require.Equal(t, cmp.Or(tc.want, tc.loc), got)
			require.Equal(t, tc.wantValues, values)
		})
	}
}

// TestCmdAdd_StoreKeyringConfig_MissingEntry verifies that sq add can move a secret that's next to a
// placeholder for an entry that doesn't exist, if it never reads that entry.
func TestCmdAdd_StoreKeyringConfig_MissingEntry(t *testing.T) {
	gokeyring.MockInit()
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.Run.Config.Options["secrets.store"] = "keyring"
	require.NoError(t, tr.Exec("add", "postgres://alice:hunter2@${keyring:nosuch}/sakila",
		"--handle", "@h", "--driver", "postgres", "--skip-verify"))
	src, err := tr.Run.Config.Collection.Get("@h")
	require.NoError(t, err)
	require.NotContains(t, src.Location.Reveal(), "hunter2")
	require.Contains(t, src.Location.Reveal(), "@${keyring:nosuch}/sakila")
}

// TestCmdAdd_StoreKeyring_Connects verifies that sq connects with the same secrets after sq add or
// migrate moves them to the keyring.
func TestCmdAdd_StoreKeyring_Connects(t *testing.T) {
	const user, password, token = "alice", "p@ss/$$w%:1", "a b&c$$d"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUser, gotPassword, _ := r.BasicAuth()
		if gotUser != user || gotPassword != password || r.URL.Query().Get("token") != token {
			http.Error(w, "wrong login", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte("name,city\nbob,oslo\n"))
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL + "/x.csv")
	require.NoError(t, err)
	u.User = url.UserPassword(user, password)
	u.RawQuery = url.Values{"token": {token}}.Encode()
	loc := secret.Escape(u.String())

	for _, migrate := range []bool{false, true} {
		t.Run(tu.Name("migrate", migrate), func(t *testing.T) {
			gokeyring.MockInit()
			tr := testrun.New(testh.New(t).Context, t, nil)
			if migrate {
				tr.Add(source.Source{Handle: "@h", Location: location.Parse(drivertype.CSV, loc)})
				require.NoError(t, tr.Exec("config", "keyring", "migrate", "@h", "--yes"))
			} else {
				require.NoError(t, tr.Exec("add", loc, "--handle", "@h", "--driver", "csv", "--store", "keyring"))
			}
			src, err := tr.Run.Config.Collection.Get("@h")
			require.NoError(t, err)
			_, values := keyringValues(t, src.Location.Reveal())
			require.Equal(t, []string{user, password, url.QueryEscape(token)}, values)

			tr = testrun.New(testh.New(t).Context, t, tr)
			require.NoError(t, tr.Exec("@h.data", "--csv", "--no-cache"))
			require.Equal(t, "name,city\nbob,oslo\n", tr.Out.String())
		})
	}
}

// TestCmdAdd_StoreKeyring_RollBack verifies that sq add deletes each keyring entry that it added if
// it can't save the source.
func TestCmdAdd_StoreKeyring_RollBack(t *testing.T) {
	gokeyring.MockInit()
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	// There's no server on this port, so the ping fails.
	err := tr.Exec("add", "postgres://alice:hunter2@127.0.0.1:1/sakila?sslpassword=hunter3",
		"--handle", "@h", "--store", "keyring")
	require.Error(t, err)
	require.False(t, tr.Run.Config.Collection.IsExistingSource("@h"))
	ids, err := keyring.NewStore().List(context.Background())
	require.NoError(t, err)
	require.Empty(t, ids)
}

// TestCmdAdd_InvalidLocation verifies that sq add refuses a location that sq can't read, even with
// --skip-verify, and that it says why without quoting it.
func TestCmdAdd_InvalidLocation(t *testing.T) {
	const envar = "SQ_TEST_ADD_INVALID_LOCATION"
	testCases := []struct {
		loc  string
		typ  drivertype.Type // Detected by default.
		want string
	}{
		{loc: "postgres://alice:hunter2@127.0.0.1:1x/d", want: "invalid postgres location: invalid port at byte 36"},
		{loc: "mysql://alice:hunter2/x@127.0.0.1:1/d", want: "invalid mysql location: invalid port at byte 15"},
		{
			loc: "odbc:server=127.0.0.1;port=1;pwd={hunter2", typ: drivertype.MSSQL,
			want: "invalid sqlserver location: brace isn't closed at byte 34",
		},
		{
			loc: "sftp://alice:hunter2@127.0.0.1:1/x.csv", typ: drivertype.CSV,
			want: "invalid csv location: unsupported scheme",
		},
		{
			loc: "postgres://alice:hunter2@127.0.0.1:1/d", typ: drivertype.DuckDB,
			want: "invalid duckdb location: doesn't start with 'duckdb://'",
		},
	}
	for _, tc := range testCases {
		for _, how := range []string{"typed", "skip-verify", "placeholder"} {
			t.Run(tu.Name(tc.loc, how), func(t *testing.T) {
				gokeyring.MockInit()
				loc, want := tc.loc, tc.want
				args := []string{"--handle", "@h"}
				if tc.typ != "" {
					args = append(args, "--driver", tc.typ.String())
				}
				switch how {
				case "skip-verify":
					args = append(args, "--skip-verify")
				case "placeholder":
					if tc.typ == "" {
						return // The driver can't be detected.
					}
					t.Setenv(envar, loc)
					loc = "${env:" + envar + "}"
					want, _, _ = strings.Cut(want, " at byte") // The user can't see the text.
					want = "source @h: " + want
				}
				tr := testrun.New(testh.New(t).Context, t, nil).Hush()
				err := tr.Exec(append([]string{"add", loc}, args...)...)
				require.EqualError(t, err, want)
				require.NotContains(t, fmt.Sprintf("%+v", err), "hunter2")
				require.NotContains(t, tr.Out.String()+tr.ErrOut.String(), "hunter2")
				require.False(t, tr.Run.Config.Collection.IsExistingSource("@h"))
			})
		}
	}
}

// TestCmdAdd_InvalidLocation_DetectedDriver verifies that sq add checks the location once it has
// detected the driver, even with --skip-verify, and that the error shows the handle and no secrets.
func TestCmdAdd_InvalidLocation_DetectedDriver(t *testing.T) {
	const envar = "SQ_TEST_ADD_INVALID_LOCATION"
	db := proj.Abs(sakila.PathSL3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, db)
	}))
	t.Cleanup(srv.Close)

	for _, tc := range []struct{ loc, val, want string }{
		{srv.URL + "/x.db", "", "invalid sqlite3 location: doesn't start with 'sqlite3://'"},
		{"${env:" + envar + "}", srv.URL + "/x.db", "invalid sqlite3 location: doesn't start with 'sqlite3://'"},
		{"${env:" + envar + "}", "oracle://alice:hunter2@h/svc", "invalid oracle location: "},
	} {
		for _, args := range [][]string{nil, {"--skip-verify"}} {
			t.Run(tu.Name(tc.loc, tc.val, len(args)), func(t *testing.T) {
				t.Setenv(envar, tc.val)
				tr := testrun.New(testh.New(t).Context, t, nil).Hush()
				err := tr.Exec(append([]string{"add", tc.loc, "--handle", "@h"}, args...)...)
				require.ErrorContains(t, err, tc.want)
				require.NotContains(t, fmt.Sprintf("%+v", err), "hunter2")
				require.False(t, tr.Run.Config.Collection.IsExistingSource("@h"))
			})
		}
	}
}

// TestCmdAdd_UnsupportedDriver verifies that a wrong driver name is the error, not a location that
// the driver can't read.
func TestCmdAdd_UnsupportedDriver(t *testing.T) {
	for _, typ := range []string{"mssql", "postgresql", "sqlite", "mariadb"} {
		tr := testrun.New(testh.New(t).Context, t, nil).Hush()
		err := tr.Exec("add", "--driver", typ, "sqlserver://alice:hunter2@127.0.0.1:1/d")
		require.EqualError(t, err, "unsupported driver type {"+typ+"}")
	}
}

// TestInvalidLocation_StaysInConfig verifies that a source whose location sq can't read doesn't get
// in the way of other commands, and that its location isn't changed.
func TestInvalidLocation_StaysInConfig(t *testing.T) {
	const loc = "postgres://alice:hunter2/x@127.0.0.1:1/d"
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.Add(source.Source{Handle: "@bad", Location: location.Parse(drivertype.Pg, loc)})
	for _, args := range [][]string{
		{"ls", "-v"},
		{"src", "@bad"},
		{"mv", "@bad", "@prod/bad"},
		{"config", "set", "--src", "@prod/bad", "conn.max-open", "10"},
	} {
		tr = testrun.New(testh.New(t).Context, t, tr).Hush()
		require.NoError(t, tr.Exec(args...), args)
		require.NotContains(t, tr.Out.String(), "hunter2")
	}
	src, err := tr.Run.Config.Collection.Get("@prod/bad")
	require.NoError(t, err)
	require.Equal(t, loc, src.Location.Reveal())
	data, err := os.ReadFile(filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml"))
	require.NoError(t, err)
	require.Contains(t, string(data), "location: "+loc+"\n")

	tr = testrun.New(testh.New(t).Context, t, tr).Hush()
	require.NoError(t, tr.Exec("rm", "@prod/bad"))
	require.False(t, tr.Run.Config.Collection.IsExistingSource("@prod/bad"))
}
