package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdSrcGroup_ConfigLock verifies that sq src @HANDLE and sq group GROUP
// reload, change and save config under the config lock. Otherwise they could
// overwrite a change saved by a concurrent sq process.
func TestCmdSrcGroup_ConfigLock(t *testing.T) {
	t.Parallel()

	const password = "p_ssW0rd"

	devSrc := source.Source{
		Handle: "@dev/db", Location: location.Parse(drivertype.Pg, "postgres://localhost/dev"),
	}
	prodSrc := source.Source{
		Handle: "@prod/db", Location: location.Parse(drivertype.Pg, "postgres://localhost/prod"),
	}
	// newSrc is added by another run while the command under test waits for
	// the config lock.
	newSrc := source.Source{
		Handle:   "@prod/new",
		Location: location.Parse(drivertype.Pg, "postgres://sakila:"+password+"@localhost/new"),
	}

	testCases := []struct {
		cmd string

		// arg selects one of the sources above, and newArg selects newSrc.
		arg, newArg string

		// active returns the value that the command sets.
		active func(coll *source.Collection) string
	}{
		{cmd: "src", arg: "@prod/db", newArg: "@prod/new", active: (*source.Collection).ActiveHandle},
		{cmd: "group", arg: "prod", newArg: "prod", active: (*source.Collection).ActiveGroup},
	}

	for _, tc := range testCases {
		t.Run(tc.cmd, func(t *testing.T) {
			t.Parallel()

			// With no lock timeout, a command that needs the lock fails at once
			// if it's busy.
			ctx := options.NewContext(t.Context(), options.Options{
				config.OptConfigLockTimeout.Key(): time.Duration(0),
			})

			t.Run("busy", func(t *testing.T) {
				tr := testrun.New(ctx, t, nil).Add(devSrc, prodSrc)
				lock, err := tr.Run.ConfigStore.Lockfile()
				require.NoError(t, err)
				lockfiletest.Hold(t, lock.String())

				// The get form only reads config, so it doesn't need the lock.
				require.NoError(t, testrun.New(ctx, t, tr).Exec(tc.cmd))
				err = testrun.New(ctx, t, tr).Exec(tc.cmd, tc.arg)
				require.ErrorIs(t, err, lockfile.ErrBusy)
			})

			t.Run("reload", func(t *testing.T) {
				tr := testrun.New(ctx, t, nil).Add(devSrc, prodSrc)
				stale := testrun.New(ctx, t, tr)
				testrun.New(ctx, t, tr).Add(newSrc)

				store := &lockCheckStore{Store: stale.Run.ConfigStore, tb: t}
				lock, err := store.Lockfile()
				require.NoError(t, err)
				stale.Run.ConfigStore = store
				stale.Run.Stdout = termz.WithoutColor(&lockCheckWriter{Writer: stale.Out, tb: t, lock: lock})
				require.NoError(t, stale.Exec(tc.cmd, tc.arg, "--json"))
				require.Equal(t, 1, store.saves)
				require.Contains(t, stale.OutString(), prodSrc.Handle)

				coll := testrun.New(ctx, t, tr).Run.Config.Collection
				require.Equal(t, tc.arg, tc.active(coll))
				require.True(t, coll.IsExistingSource(newSrc.Handle))
			})

			// The output can include a source that was added while the command
			// waited for the lock. If secrets.reveal was turned off before that,
			// the output must not reveal the source.
			t.Run("redact", func(t *testing.T) {
				tr := testrun.New(ctx, t, nil).Add(devSrc, prodSrc)
				require.NoError(t, testrun.New(ctx, t, tr).Exec("config", "set", "secrets.reveal", "true"))
				text, json, yaml := testrun.New(ctx, t, tr), testrun.New(ctx, t, tr), testrun.New(ctx, t, tr)
				reveal := testrun.New(ctx, t, tr)
				require.NoError(t, testrun.New(ctx, t, tr).Exec("config", "set", "secrets.reveal", "false"))
				testrun.New(ctx, t, tr).Add(newSrc)

				require.NoError(t, text.Exec(tc.cmd, tc.newArg, "--text", "--verbose"))
				require.NotContains(t, text.OutString(), password)
				require.NoError(t, json.Exec(tc.cmd, tc.newArg, "--json"))
				require.Contains(t, json.OutString(), "sakila:xxxxx@")
				require.NoError(t, yaml.Exec(tc.cmd, tc.newArg, "--yaml"))
				require.Contains(t, yaml.OutString(), "sakila:xxxxx@")

				// The --reveal flag overrides config.
				require.NoError(t, reveal.Exec(tc.cmd, tc.newArg, "--json", "--reveal"))
				require.Contains(t, reveal.OutString(), password)
			})
		})
	}
}

// lockCheckStore is a config.Store that verifies that the config lock is held
// exclusive during Save.
type lockCheckStore struct {
	config.Store
	tb    testing.TB
	saves int
}

// Save implements config.Store.
func (s *lockCheckStore) Save(ctx context.Context, cfg *config.Config) error {
	lock, err := s.Lockfile()
	require.NoError(s.tb, err)
	require.True(s.tb, lockfiletest.HeldExclusive(s.tb, lock.String()))
	s.saves++
	return s.Store.Save(ctx, cfg)
}

// lockCheckWriter is an io.Writer that verifies that this process doesn't
// hold lock during Write.
type lockCheckWriter struct {
	io.Writer
	tb   testing.TB
	lock lockfile.Lockfile
}

// Write implements io.Writer.
func (w *lockCheckWriter) Write(p []byte) (int, error) {
	require.False(w.tb, w.lock.HeldByProcess())
	return w.Writer.Write(p)
}

// TestConfigDir_notWritable verifies that a command that needs the config lock
// says that the config dir isn't writable, instead of naming the lock file, and
// that other commands still work.
func TestConfigDir_notWritable(t *testing.T) {
	// Don't write to the user's log.
	t.Setenv(config.EnvarLogEnabled, "false")

	dir := tu.TempDir(t)
	csvPath := filepath.Join(tu.TempDir(t), "person.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("uid,name\n1,alice\n"), 0o600))
	duckPath := filepath.Join(tu.TempDir(t), "new.duckdb")
	sq := func(args ...string) error {
		return cli.Execute(t.Context(), nil, nil, io.Discard, io.Discard, append([]string{"--config", dir}, args...))
	}
	require.NoError(t, sq("add", csvPath, "--handle", "@person"))

	tu.MakeDirReadOnly(t, dir)
	notWritable := "config directory isn't writable: " + dir

	require.NoError(t, sq("ls"))
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"config_set", []string{"config", "set", "format", "json"}},
		{"src", []string{"src", "@person"}},
		{"rm", []string{"rm", "@person"}},
		{"add_csv", []string{"add", csvPath, "--handle", "@person2"}},
		{"add_duckdb", []string{"add", "duckdb://" + duckPath, "--handle", "@duck"}},
		// It takes the lock, but doesn't save config.
		{"cache_clear", []string{"cache", "clear"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := sq(tc.args...)
			require.Equal(t, notWritable, errz.HumanMessage(err))
			// The log gets the full error.
			require.ErrorContains(t, err, "config.pid.lock: permission denied")
		})
	}

	t.Run("cannot_create", func(t *testing.T) {
		newDir := filepath.Join(dir, "new")
		err := cli.Execute(t.Context(), nil, nil, io.Discard, io.Discard,
			[]string{"--config", newDir, "config", "set", "format", "json"})
		require.Equal(t, "can't create config directory: "+newDir, errz.HumanMessage(err))
	})
}

// TestConfigDir_notWritable_lockFileExists verifies the message if sq can use a
// lock file that was left in the config dir, but can't write sq.yml.
func TestConfigDir_notWritable_lockFileExists(t *testing.T) {
	t.Setenv(config.EnvarLogEnabled, "false")

	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.pid.lock"), nil, 0o600))
	tu.MakeDirReadOnly(t, dir)

	err := cli.Execute(t.Context(), nil, nil, io.Discard, io.Discard,
		[]string{"--config", dir, "config", "set", "format", "json"})
	require.Equal(t, "config directory isn't writable: "+dir, errz.HumanMessage(err))
	require.ErrorContains(t, err, "failed to save config file: ")
}
