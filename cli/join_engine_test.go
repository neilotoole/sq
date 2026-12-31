package cli_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestJoinEngine checks that driver.OptJoinEngine, from config or a flag,
// determines which database executes a query that no single source can.
func TestJoinEngine(t *testing.T) {
	t.Parallel()

	const (
		// Each function exists only in one of the databases.
		sqliteFn, duckFn = "_sqlite_version()", "_version()"
		join             = "@sakila_sl3.actor | join(@sakila_duck.film_actor, .actor_id) | .[0:1] | "
	)
	testCases := []struct {
		name     string
		config   string
		args     []string
		wantDuck bool
	}{
		{name: "default"},
		{name: "config", config: "duckdb", wantDuck: true},
		{name: "flag", args: []string{"--join.engine=duckdb"}, wantDuck: true},
		{name: "flag_over_config", config: "duckdb", args: []string{"--join.engine=sqlite"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.SL3), *th.Source(sakila.Duck))
			if tc.config != "" {
				require.NoError(t, tr.Exec("config", "set", "join.engine", tc.config))
			}
			okFn, badFn := sqliteFn, duckFn
			if tc.wantDuck {
				okFn, badFn = duckFn, sqliteFn
			}
			require.NoError(t, tr.Reset().Exec(append(tc.args, "slq", join+okFn)...))
			require.Error(t, tr.Reset().Exec(append(tc.args, "slq", join+badFn)...))
		})
	}
}

// TestJoinEngine_ingest checks that driver.OptJoinEngine doesn't change the
// database that documents are ingested into, so that a cached document works
// with either engine.
func TestJoinEngine_ingest(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.CSVActor), *th.Source(sakila.SL3))
	var ingestDB os.FileInfo
	for _, engine := range []string{"sqlite", "duckdb", "sqlite"} {
		tr = tr.Reset()
		require.NoError(t, tr.Exec("slq", "--csv", "--no-header", "--join.engine="+engine,
			"@sakila_csv_actor.data | join(@sakila_sl3.actor, .actor_id) | count"))
		require.Equal(t, "200\n", tr.Out.String(), engine)
		require.NoError(t, tr.Reset().Exec("sql", "--src=@sakila_csv_actor", "SELECT sqlite_version()"))

		// Another ingest would write a new file.
		var got os.FileInfo
		require.NoError(t, filepath.WalkDir(tr.Run.Files.CacheDir(), func(fpath string, d fs.DirEntry, err error) error {
			if err != nil || filepath.Ext(fpath) != ".db" {
				return err
			}
			require.Nil(t, got, "more than one ingest DB")
			got, err = d.Info()
			return err
		}))
		require.NotNil(t, got)
		if ingestDB == nil {
			ingestDB = got
		}
		require.True(t, os.SameFile(ingestDB, got), engine)
		require.Equal(t, ingestDB.ModTime(), got.ModTime(), engine)
	}
}

// TestJoinEngine_invalid checks that an unknown engine is an error.
func TestJoinEngine_invalid(t *testing.T) {
	t.Parallel()
	const wantErr = "option {join.engine} must be {sqlite} or {duckdb}, but got {pg}"
	tr := testrun.New(t.Context(), t, nil).Hush()
	require.ErrorContains(t, tr.Exec("slq", "--join.engine=pg", "1+2"), wantErr)
	require.ErrorContains(t, tr.Reset().Exec("config", "set", "join.engine", "pg"), wantErr)
	require.ErrorContains(t, tr.Reset().Exec("sql", "--join.engine=duckdb", "SELECT 1"), "unknown flag",
		"sq sql has no join")
}

// TestOpt_hidden checks that a hidden option appears where sq lists options only
// if it's set.
func TestOpt_hidden(t *testing.T) {
	t.Parallel()
	key := driver.OptJoinEngine.Key()
	require.True(t, driver.OptJoinEngine.HasTag(options.TagHidden))

	tr := testrun.New(t.Context(), t, nil).Hush()
	requireListed := func(t *testing.T, want bool) {
		t.Helper()
		check := func(got, what string) {
			t.Helper()
			if want {
				require.Contains(t, got, key, what)
			} else {
				require.NotContains(t, got, key, what)
			}
		}
		for _, args := range [][]string{
			{"config", "ls", "--text"},
			{"config", "ls", "--text", "-v"},
			{"config", "ls", "--json"},
			{"config", "ls", "--json", "-v"},
			{"config", "ls", "--yaml"},
			{"config", "ls", "--yaml", "-v"},
		} {
			tr = tr.Reset()
			require.NoError(t, tr.Exec(args...))
			check(tr.Out.String(), strings.Join(args, " "))
		}
		for _, args := range [][]string{{"config", "get", "join"}, {"config", "set", "join"}} {
			got := testComplete(t, tr.Reset(), args...)
			require.Equal(t, want, len(got.values) > 0, args)
		}
	}

	// The user names the option, so it's shown even if it isn't set.
	for _, args := range [][]string{{"config", "get", "-v", key}, {"config", "set", "-D", "-v", key}} {
		for _, format := range []string{"--text", "--json", "--yaml"} {
			tr = tr.Reset()
			require.NoError(t, tr.Exec(append(args, format)...))
			require.Contains(t, tr.Out.String(), driver.JoinEngineSQLite, "%s %s", args, format)
		}
	}

	requireListed(t, false)
	require.NoError(t, tr.Reset().Exec("config", "set", key, "duckdb"))
	requireListed(t, true)
	require.NoError(t, tr.Reset().Exec("config", "set", "-D", key))
	requireListed(t, false)

	for _, args := range [][]string{{"--help"}, {"slq", "--help"}, {"help", "--json"}} {
		tr = tr.Reset()
		require.NoError(t, tr.Exec(args...))
		require.NotContains(t, tr.Out.String(), key, args)
	}
}
