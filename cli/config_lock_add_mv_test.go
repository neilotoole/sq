package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret/keyring"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// noLockWaitContext returns a context with no config lock timeout, so that a
// command that needs the lock fails at once if it's busy.
func noLockWaitContext(t *testing.T) context.Context {
	t.Helper()
	return options.NewContext(t.Context(), options.Options{
		config.OptConfigLockTimeout.Key(): time.Duration(0),
	})
}

// checkConfigLockScope makes tr fail the test if it saves config without the
// config lock, or writes output while holding it.
func checkConfigLockScope(t *testing.T, tr *testrun.TestRun) *lockCheckStore {
	t.Helper()
	store := &lockCheckStore{Store: tr.Run.ConfigStore, tb: t}
	lock, err := store.Lockfile()
	require.NoError(t, err)
	tr.Run.ConfigStore = store
	tr.Run.Stdout = termz.WithoutColor(&lockCheckWriter{Writer: tr.Out, tb: t, lock: lock})
	return store
}

// TestCmdMv_ConfigLock verifies that sq mv changes the config as reloaded
// under the config lock, and releases the lock before it writes output, which
// can block on a secret. See #2206.
func TestCmdMv_ConfigLock(t *testing.T) {
	t.Parallel()

	newSrc := source.Source{
		Handle: "@prod/new", Location: location.Parse(drivertype.Pg, "postgres://localhost/new"),
	}

	testCases := []struct {
		name string

		// handle is the handle of the active source. It defaults to "@dev/db".
		handle string

		from, to, want string
	}{
		{name: "rename_handle", from: "@dev/db", to: "@dev/db2", want: "@dev/db2"},
		{name: "handle_to_group", from: "@dev/db", to: "staging", want: "@staging/db"},
		{name: "rename_active", from: "@active", to: "@dev/db2", want: "@dev/db2"},
		{name: "active_to_group", from: "@active", to: "staging", want: "@staging/db"},
		{name: "active_in_root_to_group", handle: "@db", from: "@active", to: "staging", want: "@staging/db"},
		{name: "active_to_root", from: "@active", to: "/", want: "@db"},
		{name: "rename_group", from: "dev", to: "staging", want: "@staging/db"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := noLockWaitContext(t)
			src := source.Source{
				Handle: tc.handle, Location: location.Parse(drivertype.Pg, "postgres://localhost/dev"),
			}
			if src.Handle == "" {
				src.Handle = "@dev/db"
			}
			tr := testrun.New(ctx, t, nil).Add(src)
			stale := testrun.New(ctx, t, tr)
			testrun.New(ctx, t, tr).Add(newSrc)

			store := checkConfigLockScope(t, stale)
			require.NoError(t, stale.Exec("mv", tc.from, tc.to, "--json"))
			require.Equal(t, 1, store.saves)
			require.Contains(t, stale.OutString(), tc.want)

			coll := testrun.New(ctx, t, tr).Run.Config.Collection
			require.True(t, coll.IsExistingSource(tc.want))
			require.Equal(t, tc.want, coll.ActiveHandle(), "the moved source stays active")
			require.True(t, coll.IsExistingSource(newSrc.Handle))
		})
	}
}

// TestCmdAdd_ConfigLock verifies that sq add takes the config lock only to
// change config and to ping a DuckDB source, and not while it resolves
// secrets, pings any other source or writes output. See #2206.
func TestCmdAdd_ConfigLock(t *testing.T) {
	csvPath := filepath.Join(tu.TempDir(t), "actor.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("id,name\n1,alice\n"), 0o600))

	t.Run("busy", func(t *testing.T) {
		const missing = "postgres://alice:${env:SQ_TEST_GH2206_MISSING}@localhost/db"
		// The ping creates the file.
		dir := tu.TempDir(t)
		sqliteDB, duckDB := filepath.Join(dir, "sqlite.db"), filepath.Join(dir, "duck.db")

		testCases := []struct {
			name string
			args []string

			// busy is true if the command gets as far as taking the lock.
			// Otherwise it fails before that.
			busy bool

			// wantFile is the file that the ping should create, and wantNoFile
			// is the one that it shouldn't, because it waits for the lock.
			wantFile, wantNoFile string
		}{
			{name: "infer_driver", args: []string{missing, "--skip-verify"}},
			{name: "resolve_for_ping", args: []string{missing, "--driver", "postgres"}},
			{
				name: "resolve_for_duckdb_ping",
				args: []string{"${env:SQ_TEST_GH2206_MISSING}", "--driver", "duckdb"},
			},
			{name: "save", args: []string{"sqlite3://" + filepath.ToSlash(sqliteDB)}, busy: true, wantFile: sqliteDB},
			// Two processes can't open a DuckDB file read-write at once, so
			// that ping takes the lock.
			{name: "duckdb_ping", args: []string{"duckdb://" + filepath.ToSlash(duckDB)}, busy: true, wantNoFile: duckDB},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				ctx := noLockWaitContext(t)
				tr := testrun.New(ctx, t, nil)
				lock, err := tr.Run.ConfigStore.Lockfile()
				require.NoError(t, err)
				lockfiletest.Hold(t, lock.String())

				err = testrun.New(ctx, t, tr).Exec(append([]string{"add", "--handle", "@x"}, tc.args...)...)
				require.Error(t, err)
				if tc.busy {
					require.ErrorIs(t, err, lockfile.ErrBusy)
				} else {
					require.NotErrorIs(t, err, lockfile.ErrBusy)
				}
				if tc.wantFile != "" {
					require.FileExists(t, tc.wantFile)
				}
				if tc.wantNoFile != "" {
					require.NoFileExists(t, tc.wantNoFile)
				}
				require.False(t, testrun.New(ctx, t, tr).Run.Config.Collection.IsExistingSource("@x"))
			})
		}
	})

	t.Run("reload", func(t *testing.T) {
		ctx := noLockWaitContext(t)
		tr := testrun.New(ctx, t, nil)
		stale := testrun.New(ctx, t, tr)
		// Another run adds the same file, and gets the handle that the stale
		// run is about to suggest.
		require.NoError(t, testrun.New(ctx, t, tr).Exec("add", csvPath))

		store := checkConfigLockScope(t, stale)
		require.NoError(t, stale.Exec("add", csvPath, "--json"))
		require.Equal(t, 1, store.saves)
		require.Contains(t, stale.OutString(), "@actor2")

		coll := testrun.New(ctx, t, tr).Run.Config.Collection
		require.Equal(t, []string{"@actor", "@actor2"}, coll.Handles())
		require.Equal(t, "@actor", coll.ActiveHandle(), "the first source added stays active")
	})

	// Another run changes the active group, so that the name suggested from the
	// reloaded config is reserved, and another must be used.
	t.Run("handle_reserved", func(t *testing.T) {
		activeCSV := filepath.Join(tu.TempDir(t), "active.csv")
		require.NoError(t, os.WriteFile(activeCSV, []byte("id,name\n1,alice\n"), 0o600))

		ctx := noLockWaitContext(t)
		tr := testrun.New(ctx, t, nil).Add(
			source.Source{
				Handle: "@dev/db", Location: location.Parse(drivertype.Pg, "postgres://localhost/dev"),
			},
		)
		require.NoError(t, testrun.New(ctx, t, tr).Exec("group", "dev"))
		stale := testrun.New(ctx, t, tr)
		require.NoError(t, testrun.New(ctx, t, tr).Exec("group", "/"))

		require.NoError(t, stale.Exec("add", activeCSV))
		require.Equal(t, []string{"@dev/db", "@active2"}, testrun.New(ctx, t, tr).Run.Config.Collection.Handles())
	})

	t.Run("handle_taken", func(t *testing.T) {
		gokeyring.MockInit()
		ctx := noLockWaitContext(t)
		tr := testrun.New(ctx, t, nil)
		stale := testrun.New(ctx, t, tr)
		require.NoError(t, testrun.New(ctx, t, tr).Exec("add", csvPath, "--handle", "@x"))

		var ids []string
		stale.Run.ConfigStore = &loadHookStore{Store: stale.Run.ConfigStore, hook: func() {
			ids = keyringEntries(t)
		}}
		err := stale.Exec("add", "postgres://alice:pw@localhost/db", "--handle", "@x",
			"--store", "keyring", "--skip-verify")
		require.ErrorContains(t, err, "source handle already exists: @x")
		require.Len(t, ids, 1, "the keyring entry is stored before the lock is taken")
		require.Empty(t, keyringEntries(t), "the keyring entry must be rolled back")

		src, err := testrun.New(ctx, t, tr).Run.Config.Collection.Get("@x")
		require.NoError(t, err)
		require.Equal(t, csvPath, src.Location.Reveal())
	})

	// Another run adds a source whose handle differs only by case. A new sq can't
	// add @Csv, but an older one can.
	t.Run("handle_taken_in_other_case", func(t *testing.T) {
		ctx := noLockWaitContext(t)
		tr := testrun.New(ctx, t, nil)
		stale := testrun.New(ctx, t, tr)
		testrun.New(ctx, t, tr).Add(
			source.Source{Handle: "@Csv", Location: location.Parse(drivertype.CSV, csvPath)},
		)

		err := stale.Exec("add", csvPath, "--handle", "@csv")
		require.ErrorContains(t, err, "differs only by case from existing handle @Csv")
		require.Equal(t, []string{"@Csv"}, testrun.New(ctx, t, tr).Run.Config.Collection.Handles())
	})

	// A handle that can't be added is rejected before the ping, which creates a
	// SQLite file that doesn't exist.
	t.Run("conflict_before_ping", func(t *testing.T) {
		ctx := noLockWaitContext(t)
		tr := testrun.New(ctx, t, nil).Add(
			source.Source{
				Handle: "@prod/db", Location: location.Parse(drivertype.Pg, "postgres://localhost/prod"),
			},
		)
		dbPath := filepath.Join(tu.TempDir(t), "new.db")

		err := testrun.New(ctx, t, tr).Exec("add", "sqlite3://"+filepath.ToSlash(dbPath), "--handle", "@prod")
		require.ErrorContains(t, err, "clashes with existing group")
		require.NoFileExists(t, dbPath)

		err = testrun.New(ctx, t, tr).Exec("add", "sqlite3://"+filepath.ToSlash(dbPath), "--handle", "@New")
		require.ErrorContains(t, err, "must be lowercase")
		require.NoFileExists(t, dbPath)
	})

	// Until config is saved, no source refers to the keyring entry, so sq
	// config keyring prune can delete it.
	t.Run("keyring_entry_pruned", func(t *testing.T) {
		const dsn = "sqlite3://"
		testCases := []struct {
			name    string
			loc     string
			args    []string
			wantErr bool
		}{
			{
				name: "created_by_add", loc: "postgres://alice:pw@localhost/db",
				args: []string{"--store", "keyring", "--skip-verify"}, wantErr: true,
			},
			{name: "created_by_user", loc: "${keyring:mine}", wantErr: true},
			// Without --driver, the entry is read to infer the driver.
			{
				name: "created_by_user_skip_verify", loc: "${keyring:mine}",
				args: []string{"--skip-verify"}, wantErr: true,
			},
			// With both flags, the user's entry doesn't need to exist.
			{
				name: "created_by_user_never_read", loc: "${keyring:mine}",
				args: []string{"--driver", "sqlite3", "--skip-verify"},
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				gokeyring.MockInit()
				ctx := noLockWaitContext(t)
				dbPath := filepath.Join(tu.TempDir(t), "a.db")
				require.NoError(t, keyring.NewStore().Set(ctx, "mine", dsn+filepath.ToSlash(dbPath)))

				tr := testrun.New(ctx, t, nil)
				stale := testrun.New(ctx, t, tr)
				stale.Run.ConfigStore = &loadHookStore{Store: stale.Run.ConfigStore, hook: func() {
					for _, id := range keyringEntries(t) {
						require.NoError(t, keyring.NewStore().Delete(ctx, id))
					}
				}}

				err := stale.Exec(append([]string{"add", tc.loc, "--handle", "@x"}, tc.args...)...)
				if tc.wantErr {
					require.ErrorContains(t, err, "keyring entry was deleted")
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, !tc.wantErr,
					testrun.New(ctx, t, tr).Run.Config.Collection.IsExistingSource("@x"))
			})
		}
	})
}

// loadHookStore is a config.Store that calls hook before each Load, which is
// when a command reloads config under the config lock.
type loadHookStore struct {
	config.Store
	hook func()
}

// Load implements config.Store.
func (s *loadHookStore) Load(ctx context.Context) (*config.Config, error) {
	s.hook()
	return s.Store.Load(ctx)
}

// keyringEntries returns the paths of the entries in the (mock) keyring.
func keyringEntries(t *testing.T) []string {
	t.Helper()
	paths, err := keyring.NewStore().List(t.Context())
	require.NoError(t, err)
	return paths
}
