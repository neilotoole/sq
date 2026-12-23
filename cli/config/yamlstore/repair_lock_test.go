package yamlstore

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
)

// danglingConfig is a config whose active source doesn't exist.
const danglingConfig = `config.version: v0.34.0
collection:
  active.source: "@gone"
  sources:
  - handle: "@a"
    driver: postgres
    location: postgres://localhost/a
`

// Test_Store_Load_RepairLock verifies that Load repairs config under the
// config lock, starting from the config as it is once the lock is held.
// Otherwise the repair could overwrite a change saved by a concurrent sq
// process. See #2206.
func Test_Store_Load_RepairLock(t *testing.T) {
	const sourceB = `  - handle: "@b"
    driver: postgres
    location: postgres://localhost/b
`

	testCases := []struct {
		name string

		// concurrent is the config that another process saves after Load
		// first reads config.
		concurrent string

		wantErr string
	}{
		{
			name:       "still_dangling",
			concurrent: danglingConfig + sourceB,
			wantErr:    "has been repaired",
		},
		{
			name:       "already_repaired",
			concurrent: strings.Replace(danglingConfig, "@gone", "@a", 1) + sourceB,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, cfgPath := writeTestConfig(t, danglingConfig)
			ctx := lg.NewContext(t.Context(), lgt.New(t))
			store := &Store{Path: cfgPath, OptionsRegistry: &options.Registry{}}
			lock, err := store.Lockfile()
			require.NoError(t, err)

			var reads int
			store.HookLoad = func(data []byte) ([]byte, error) {
				reads++
				if reads == 1 {
					require.False(t, lock.HeldByProcess(), "a plain load doesn't take the lock")
					require.NoError(t, os.WriteFile(cfgPath, []byte(tc.concurrent), 0o600))
				} else {
					require.True(t, lock.HeldByProcess())
				}
				return data, nil
			}

			cfg, err := store.Load(ctx)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, "@a", cfg.Collection.ActiveHandle())
			}
			require.Equal(t, 2, reads)
			require.False(t, lock.HeldByProcess())

			store.HookLoad = nil
			cfg, err = store.Load(ctx)
			require.NoError(t, err)
			require.True(t, cfg.Collection.IsExistingSource("@b"), "the concurrent change must survive")
		})
	}
}

// Test_Store_Load_RepairLockBusy verifies that Load doesn't save a repair
// while another process holds the config lock, and that it waits for the lock
// only as long as config.lock.timeout allows.
func Test_Store_Load_RepairLockBusy(t *testing.T) {
	const cfgContent = danglingConfig + "options:\n  config.lock.timeout: 1ms\n"
	_, cfgPath := writeTestConfig(t, cfgContent)
	reg := &options.Registry{}
	reg.Add(config.OptConfigLockTimeout)
	store := &Store{Path: cfgPath, OptionsRegistry: reg}
	lock, err := store.Lockfile()
	require.NoError(t, err)
	lockfiletest.Hold(t, lock.String())

	start := time.Now()
	_, err = store.Load(lg.NewContext(t.Context(), lgt.New(t)))
	require.Less(t, time.Since(start), config.OptConfigLockTimeout.Default())
	require.ErrorIs(t, err, lockfile.ErrBusy)
	require.ErrorContains(t, err, "active source {@gone} does not exist in collection")
	require.NotContains(t, err.Error(), "has been repaired")

	got, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, cfgContent, string(got))
}
