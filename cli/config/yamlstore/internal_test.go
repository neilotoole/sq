package yamlstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// setBuildVersion sets the build version for the lifecycle of test t.
// This is a local copy to avoid import cycle with testh package.
func setBuildVersion(tb testing.TB, vers string) {
	tb.Helper()
	prevVers := buildinfo.Version
	tb.Setenv(buildinfo.EnvOverrideVersion, vers)
	buildinfo.Version = vers
	tb.Cleanup(func() {
		buildinfo.Version = prevVers
	})
}

func Test_getConfigDirFromFlag(t *testing.T) {
	testCases := []struct {
		in      []string
		want    string
		wantOK  bool
		wantErr bool
	}{
		{in: nil, wantOK: false},
		{in: []string{}, wantOK: false},
		{in: []string{"sq", "--" + flag.Config + "=/home"}, wantOK: true, want: "/home"},
		{in: []string{"sq", "--" + flag.Config, "/home"}, wantOK: true, want: "/home"},
		{in: []string{"sq", "some", "args"}, wantOK: false, want: ""},
		{in: []string{"sq", "--some=value", "args"}, wantOK: false, want: ""},
		{in: []string{"sq", "-h"}, wantOK: false, want: ""},
		{in: []string{"sq", "-Ch", "--" + flag.Config, "/home"}, wantOK: true, want: "/home"},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, strings.Join(tc.in, " ")), func(t *testing.T) {
			got, gotOK, gotErr := getConfigDirFromFlag(tc.in)
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.NoError(t, gotErr)
			if !tc.wantOK {
				require.False(t, gotOK)
				require.Empty(t, got)
				return
			}

			require.True(t, tc.wantOK)
			require.Equal(t, tc.want, got)
		})
	}
}

// writeTestConfig writes content to sq.yml in a temp dir, returning
// the config path.
func writeTestConfig(t *testing.T, content string) (cfgDir, cfgPath string) {
	t.Helper()
	cfgDir = tu.TempDir(t)
	cfgPath = filepath.Join(cfgDir, "sq.yml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(content), 0o644))
	return cfgDir, cfgPath
}

// TestLoad_configDirIsFile verifies that Load returns an error if the config
// dir is a file, such as sq.yml itself, or is below one, instead of using an
// empty config.
func TestLoad_configDirIsFile(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	cfgDir, cfgPath := writeTestConfig(t, "config.version: v0.54.0\n")
	sep := string(filepath.Separator)

	// The default config dir is below the home dir.
	home := tu.TempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(config.EnvarConfig, "")
	t.Setenv(config.EnvarConfigDir, "")

	requireDir := func(t *testing.T, wantDir string, args ...string) {
		t.Helper()
		_, store, err := Load(ctx, append([]string{"sq"}, args...), &options.Registry{}, nil)
		require.NoError(t, err)
		require.Equal(t, wantDir, store.Location())
	}
	requireErr := func(t *testing.T, wantErr string, args ...string) {
		t.Helper()
		_, _, err := Load(ctx, append([]string{"sq"}, args...), &options.Registry{}, nil)
		require.EqualError(t, err, wantErr)
	}

	t.Run("dir", func(t *testing.T) {
		requireDir(t, cfgDir, "--config", cfgDir)
		requireDir(t, cfgDir, "--config", cfgDir+sep)
		newDir := filepath.Join(cfgDir, "a", "b")
		requireDir(t, newDir, "--config", newDir)
	})

	t.Run("flag", func(t *testing.T) {
		wantErr := "--config must be a directory, not a file: " + cfgPath
		requireErr(t, wantErr, "--config", cfgPath)
		requireErr(t, wantErr, "--config", cfgPath+sep)
		// Dir "nowhere" doesn't exist, but the store's path is a clean path.
		requireErr(t, wantErr, "--config", cfgDir+sep+"nowhere"+sep+".."+sep+"sq.yml")
	})

	t.Run("below_file", func(t *testing.T) {
		for _, dir := range []string{filepath.Join(cfgPath, "a"), filepath.Join(cfgPath, "a", "b")} {
			requireErr(t, "--config must be a directory: "+dir+": "+cfgPath+" is a file", "--config", dir)
		}
	})

	t.Run("envar", func(t *testing.T) {
		t.Setenv(config.EnvarConfigDir, cfgPath)
		requireErr(t, "SQ_CONFIGDIR must be a directory, not a file: "+cfgPath)

		// SQ_CONFIG overrides SQ_CONFIGDIR, and the flag overrides both.
		t.Setenv(config.EnvarConfig, cfgDir)
		requireDir(t, cfgDir)
		t.Setenv(config.EnvarConfig, cfgPath)
		requireErr(t, "SQ_CONFIG must be a directory, not a file: "+cfgPath)
		requireDir(t, cfgDir, "--config", cfgDir)
	})

	t.Run("default", func(t *testing.T) {
		defaultDir := filepath.Join(home, ".config", "sq")
		requireDir(t, defaultDir)
		require.NoError(t, os.MkdirAll(filepath.Dir(defaultDir), 0o700))
		require.NoError(t, os.WriteFile(defaultDir, nil, 0o600))
		requireErr(t, "config path must be a directory, not a file: "+defaultDir)
	})

	t.Run("null_device", func(t *testing.T) {
		// The null device isn't a directory either, but it's a well-known way to
		// ask for no config.
		_, _, err := Load(ctx, []string{"sq", "--config", os.DevNull}, &options.Registry{}, nil)
		require.NoError(t, err)
	})
}

// TestStore_dirNotWritable verifies the message for the user when the config dir
// isn't writable, and the store has to write to it.
func TestStore_dirNotWritable(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	const notWritable = "config directory isn't writable: "

	t.Run("save", func(t *testing.T) {
		dir, cfgPath := writeTestConfig(t, "config.version: v0.54.0\n")
		tu.MakeDirReadOnly(t, dir)
		err := (&Store{Path: cfgPath, OptionsRegistry: &options.Registry{}}).Save(ctx, config.New())
		require.ErrorContains(t, err, "failed to save config file: ")
		require.ErrorIs(t, err, fs.ErrPermission)
		require.Equal(t, notWritable+dir, errz.HumanMessage(err))
	})

	t.Run("upgrade", func(t *testing.T) {
		dir, cfgPath := writeTestConfig(t, "config.version: v0.1.0\n")
		tu.MakeDirReadOnly(t, dir)
		upgrades := UpgradeRegistry{
			"v0.2.0": func(_ context.Context, before []byte) ([]byte, error) { return before, nil },
		}
		_, err := (&Store{Path: cfgPath, OptionsRegistry: &options.Registry{}, UpgradeRegistry: upgrades}).Load(ctx)
		require.ErrorIs(t, err, fs.ErrPermission)
		require.Equal(t, "failed to upgrade config: "+notWritable+dir, errz.HumanMessage(err))
	})

	t.Run("repair", func(t *testing.T) {
		dir, cfgPath := writeTestConfig(t, "config.version: v0.54.0\ncollection:\n  active.source: '@ghost'\n")
		tu.MakeDirReadOnly(t, dir)
		_, err := (&Store{Path: cfgPath, OptionsRegistry: &options.Registry{}}).Load(ctx)
		require.ErrorIs(t, err, fs.ErrPermission)
		// The message still says what's wrong with config.
		require.Contains(t, errz.HumanMessage(err), "@ghost")
		require.Contains(t, errz.HumanMessage(err), "; failed to repair config: "+notWritable+dir)
	})
}

func Test_combineHuman(t *testing.T) {
	err1, err2 := errz.New("bad config"), errz.New("full error")

	got := combineHuman(err1, err2)
	require.EqualError(t, got, "bad config; full error")
	require.Equal(t, got.Error(), errz.HumanMessage(got))

	got = combineHuman(err1, errz.WrapHuman(errz.WithHuman(err2, "short error"), "failed to repair config"))
	require.EqualError(t, got, "bad config; failed to repair config: full error")
	require.Equal(t, "bad config; failed to repair config: short error", errz.HumanMessage(got))
	require.ErrorIs(t, got, err1)
	require.ErrorIs(t, got, err2)
}

// requireNoBackupFiles asserts that dir contains no ".bak." files.
func requireNoBackupFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		require.NotContains(t, e.Name(), ".bak.",
			"no backup file expected")
	}
}

// Test_checkNeedsUpgrade_newerConfigVersion verifies that checkNeedsUpgrade
// returns errConfigVersionNewerThanBuild when the config version is newer
// than the (non-prerelease) build version.
func Test_checkNeedsUpgrade_newerConfigVersion(t *testing.T) {
	// Set a non-prerelease build version.
	setBuildVersion(t, "v0.48.0")

	// Create temp config with newer version.
	_, cfgPath := writeTestConfig(t, "config.version: v99.0.0\n")

	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, UpgradeRegistry: UpgradeRegistry{}}

	// Should return errConfigVersionNewerThanBuild.
	needsUpgrade, foundVers, err := store.checkNeedsUpgrade(ctx, store.UpgradeRegistry.highestVersion())
	require.ErrorIs(t, err, errConfigVersionNewerThanBuild)
	require.False(t, needsUpgrade)
	require.Equal(t, "v99.0.0", foundVers)
}

// Test_checkNeedsUpgrade_newerConfigVersion_prerelease verifies that
// checkNeedsUpgrade does NOT return an error when the build version is a
// prerelease, even if the config version is newer. Prerelease builds are
// exempt from the version check.
func Test_checkNeedsUpgrade_newerConfigVersion_prerelease(t *testing.T) {
	// Prerelease builds should NOT error.
	setBuildVersion(t, "v0.48.0-dev")

	_, cfgPath := writeTestConfig(t, "config.version: v99.0.0\n")

	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, UpgradeRegistry: UpgradeRegistry{}}

	// Should NOT error for prerelease.
	needsUpgrade, foundVers, err := store.checkNeedsUpgrade(ctx, store.UpgradeRegistry.highestVersion())
	require.NoError(t, err)
	require.False(t, needsUpgrade)
	require.Equal(t, "v99.0.0", foundVers)
}

// Test_checkNeedsUpgrade_schemaVersion verifies that needsUpgrade is
// determined by comparing the config version against the highest
// version in the UpgradeRegistry (the schema version), not against
// the build version.
func Test_checkNeedsUpgrade_schemaVersion(t *testing.T) {
	noop := func(_ context.Context, before []byte) ([]byte, error) {
		return before, nil
	}

	testCases := []struct {
		name            string
		buildVers       string
		cfgVers         string
		registry        UpgradeRegistry
		wantNeeds       bool
		wantNewerThanBd bool
	}{
		{
			// A release without schema changes: config carries an
			// inflated (binary-stamped) version above the highest
			// registered upgrade. No upgrade, no error.
			name:      "inflated version tolerated",
			buildVers: "v0.55.0",
			cfgVers:   "v0.48.0",
			registry:  UpgradeRegistry{"v0.34.0": noop},
			wantNeeds: false,
		},
		{
			name:      "config at schema version",
			buildVers: "v0.55.0",
			cfgVers:   "v0.54.0",
			registry:  UpgradeRegistry{"v0.34.0": noop, "v0.54.0": noop},
			wantNeeds: false,
		},
		{
			name:      "config below schema version",
			buildVers: "v0.54.0",
			cfgVers:   "v0.53.0",
			registry:  UpgradeRegistry{"v0.34.0": noop, "v0.54.0": noop},
			wantNeeds: true,
		},
		{
			// Inflated version between registered upgrades: only the
			// later upgrade is outstanding.
			name:      "inflated version below newest upgrade",
			buildVers: "v0.55.0",
			cfgVers:   "v0.48.0",
			registry:  UpgradeRegistry{"v0.34.0": noop, "v0.54.0": noop},
			wantNeeds: true,
		},
		{
			name:      "empty registry",
			buildVers: "v0.55.0",
			cfgVers:   "v0.48.0",
			registry:  UpgradeRegistry{},
			wantNeeds: false,
		},
		{
			name:            "config newer than build",
			buildVers:       "v0.55.0",
			cfgVers:         "v0.58.0",
			registry:        UpgradeRegistry{"v0.34.0": noop, "v0.54.0": noop},
			wantNeeds:       false,
			wantNewerThanBd: true,
		},
		{
			// Misbuilt binary: a registered upgrade key (v0.55.0) exceeds
			// the build version (v0.50.0), and the config (v0.52.0) sits
			// between them. The schema axis alone would say needsUpgrade
			// (0.52 < 0.55), but the config is newer than the build, so
			// the upgrade must be suppressed (wantNeeds=false) and the
			// newer-than-build error returned. This exercises the explicit
			// override in checkNeedsUpgrade.
			name:            "registry key above build version",
			buildVers:       "v0.50.0",
			cfgVers:         "v0.52.0",
			registry:        UpgradeRegistry{"v0.34.0": noop, "v0.55.0": noop},
			wantNeeds:       false,
			wantNewerThanBd: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setBuildVersion(t, tc.buildVers)
			_, cfgPath := writeTestConfig(t, "config.version: "+tc.cfgVers+"\n")
			ctx := lg.NewContext(context.Background(), lgt.New(t))
			store := &Store{Path: cfgPath, UpgradeRegistry: tc.registry}

			needsUpgrade, foundVers, err := store.checkNeedsUpgrade(ctx, store.UpgradeRegistry.highestVersion())
			if tc.wantNewerThanBd {
				require.ErrorIs(t, err, errConfigVersionNewerThanBuild)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantNeeds, needsUpgrade)
			require.Equal(t, tc.cfgVers, foundVers)
		})
	}
}

// Test_Store_Load_SchemaCurrent_NoRewrite verifies that loading a
// config whose version is at or above the highest registered upgrade
// version does not rewrite the config file at all, even when the
// build version is newer. The load-save cycle is not byte-preserving
// (unknown keys and YAML comments are dropped on re-marshal), so a
// release without schema changes must leave the file untouched.
func Test_Store_Load_SchemaCurrent_NoRewrite(t *testing.T) {
	setBuildVersion(t, "v0.48.0")

	// The config carries a YAML comment and a key unknown to this
	// build's config.Config struct: both would be destroyed by any
	// load-save rewrite.
	const cfgContent = `config.version: v0.47.0
# A comment that a re-marshal would destroy.
future_field: some value unknown to this build
`
	cfgDir, cfgPath := writeTestConfig(t, cfgContent)

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	noop := func(_ context.Context, before []byte) ([]byte, error) {
		return before, nil
	}
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		// The registered upgrade is below the config version: nothing
		// outstanding. This mirrors production for any release that
		// doesn't change the config schema.
		UpgradeRegistry: UpgradeRegistry{"v0.34.0": noop},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.Equal(t, "v0.47.0", cfg.Version,
		"config.version must not be inflated to the build version")

	gotContent, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, cfgContent, string(gotContent),
		"config file must be byte-identical after load")
	requireNoBackupFiles(t, cfgDir)
}

// Test_Store_Load_UpgradeStampsSchemaVersion verifies that when an
// upgrade does run, config.version is stamped with the highest
// registered upgrade version (the schema version), not the build
// version, and that the pre-upgrade backup is written.
func Test_Store_Load_UpgradeStampsSchemaVersion(t *testing.T) {
	setBuildVersion(t, "v0.55.0")

	const cfgContent = "config.version: v0.48.0\n"
	_, cfgPath := writeTestConfig(t, cfgContent)

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	var ran34, ran54 bool
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{
			"v0.34.0": func(_ context.Context, before []byte) ([]byte, error) {
				ran34 = true
				return before, nil
			},
			"v0.54.0": func(_ context.Context, before []byte) ([]byte, error) {
				ran54 = true
				return before, nil
			},
		},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.False(t, ran34, "v0.34.0 upgrade is below the config version; must not run")
	require.True(t, ran54, "v0.54.0 upgrade must run")
	require.Equal(t, "v0.54.0", cfg.Version,
		"config.version must be stamped with the schema version, not the build version")

	gotVers, err := LoadVersionFromFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, "v0.54.0", gotVers)

	backupContent, err := os.ReadFile(backupFilePath(cfgPath, "v0.48.0"))
	require.NoError(t, err, "pre-upgrade backup must exist")
	require.Equal(t, cfgContent, string(backupContent))
}

// Test_Store_Load_Upgrade_PreservesGuardBackup verifies that the
// pre-upgrade backup is written at most once: when a backup for the
// same version already exists (here, the downgrade guard's pristine
// copy of a newer config, written by Store.backupNewerConfig in an
// older binary), the upgrade must not overwrite it with the degraded
// on-disk config.
func Test_Store_Load_Upgrade_PreservesGuardBackup(t *testing.T) {
	setBuildVersion(t, "v0.56.0")

	// The on-disk config: stamped v0.55.0, already degraded by an
	// older (downgraded) binary's re-marshaling save.
	const degraded = "config.version: v0.55.0\n"
	_, cfgPath := writeTestConfig(t, degraded)

	// The guard backup: the pristine v0.55-written config that the
	// downgrade guard preserved before the older binary's first save.
	const pristine = `config.version: v0.55.0
# Comment from the newer sq version.
future_field: data the older build didn't understand
`
	backupPath := backupFilePath(cfgPath, "v0.55.0")
	require.NoError(t, os.WriteFile(backupPath, []byte(pristine), 0o644))

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	var ran bool
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{
			"v0.56.0": func(_ context.Context, before []byte) ([]byte, error) {
				ran = true
				return before, nil
			},
		},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.True(t, ran, "v0.56.0 upgrade must run")
	require.Equal(t, "v0.56.0", cfg.Version)

	got, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, pristine, string(got),
		"existing guard backup must not be clobbered by the pre-upgrade backup")
}

// Test_Store_Save_NewerConfig_BackupBeforeSave verifies the downgrade
// guard: when the loaded config's version is newer than the build
// version (the config was written by a newer sq version), the first
// mutating Save writes a verbatim backup of the on-disk config before
// overwriting it, because the re-marshal through this build's
// config.Config struct drops fields unknown to it.
func Test_Store_Save_NewerConfig_BackupBeforeSave(t *testing.T) {
	setBuildVersion(t, "v0.48.0")

	const cfgContent = `config.version: v0.58.0
# Comment from a newer sq version.
future_field: data this build doesn't understand
`
	cfgDir, cfgPath := writeTestConfig(t, cfgContent)

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.Equal(t, "v0.58.0", cfg.Version)

	// Load alone must not rewrite or back up.
	gotContent, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, cfgContent, string(gotContent))
	requireNoBackupFiles(t, cfgDir)

	// First Save: backup written, then config overwritten.
	require.NoError(t, store.Save(ctx, cfg))

	backupPath := backupFilePath(cfgPath, "v0.58.0")
	backupContent, err := os.ReadFile(backupPath)
	require.NoError(t, err, "backup must exist after mutating Save")
	require.Equal(t, cfgContent, string(backupContent),
		"backup must hold the verbatim pre-save config")

	gotContent, err = os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.NotEqual(t, cfgContent, string(gotContent),
		"config file was re-marshaled by Save")

	// Second Save: the existing backup must not be overwritten with
	// the already-degraded config.
	require.NoError(t, store.Save(ctx, cfg))
	backupContent, err = os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, cfgContent, string(backupContent),
		"backup must not be overwritten by subsequent saves")
}

// Test_Store_Load_ClearsNewerCfgVers_OnReload verifies that the sticky
// newer-than-build state is cleared when the same Store later loads a
// config that is no longer newer than the build (e.g. another process
// normalized it while we held it). Otherwise a stale newerCfgVers would
// trigger a spurious backup on the next Save.
func Test_Store_Load_ClearsNewerCfgVers_OnReload(t *testing.T) {
	setBuildVersion(t, "v0.48.0")

	const newerContent = `config.version: v0.58.0
future_field: data this build doesn't understand
`
	cfgDir, cfgPath := writeTestConfig(t, newerContent)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{},
	}

	// First load: config is newer than the build, so newerCfgVers is set.
	_, err := store.Load(ctx)
	require.NoError(t, err)
	require.Equal(t, "v0.58.0", store.newerCfgVers,
		"a newer-than-build config must set newerCfgVers")

	// The config on disk is replaced with a current one and reloaded on
	// the same Store; the sticky flag must be cleared.
	require.NoError(t, os.WriteFile(cfgPath, []byte("config.version: v0.48.0\n"), 0o600))
	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.Empty(t, store.newerCfgVers,
		"reloading a non-newer config must clear the sticky newerCfgVers")

	// A subsequent Save must not write a backup: the config is no longer
	// newer than the build.
	require.NoError(t, store.Save(ctx, cfg))
	requireNoBackupFiles(t, cfgDir)
}

// Test_Store_backupNewerConfig_NonRegularBackupPath verifies that when
// the backup path exists but is not a regular file (e.g. a directory),
// Save fails and does not overwrite the config, rather than treating the
// non-regular path as a valid backup and silently proceeding.
func Test_Store_backupNewerConfig_NonRegularBackupPath(t *testing.T) {
	setBuildVersion(t, "v0.48.0")

	const cfgContent = "config.version: v0.58.0\nfuture_field: keep\n"
	_, cfgPath := writeTestConfig(t, cfgContent)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)

	// Put a directory where the backup file would go: it can't serve as
	// a backup, and Save must refuse rather than skip the backup.
	require.NoError(t, os.Mkdir(backupFilePath(cfgPath, "v0.58.0"), 0o700))

	err = store.Save(ctx, cfg)
	require.Error(t, err, "Save must fail when the backup path is not a regular file")

	got, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, cfgContent, string(got),
		"config must be left intact when the backup couldn't be written")
}

// Test_Store_Load_MultiStepUpgrade_Chains verifies that a Load spanning
// two registered upgrade funcs runs them in ascending version order,
// threads each func's output into the next, stamps the highest version,
// and persists a re-loadable config (the canonicalization the removed
// outer load-save cycle used to provide is done inside doUpgrade).
func Test_Store_Load_MultiStepUpgrade_Chains(t *testing.T) {
	setBuildVersion(t, "v0.55.0")

	var order []string
	var step2Input string
	step1 := func(_ context.Context, before []byte) ([]byte, error) {
		order = append(order, "v0.40.0")
		return append(before, []byte("# step1\n")...), nil
	}
	step2 := func(_ context.Context, before []byte) ([]byte, error) {
		order = append(order, "v0.50.0")
		step2Input = string(before)
		return append(before, []byte("# step2\n")...), nil
	}

	_, cfgPath := writeTestConfig(t, "config.version: v0.30.0\n")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{"v0.40.0": step1, "v0.50.0": step2},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"v0.40.0", "v0.50.0"}, order,
		"both upgrade funcs must run, in ascending version order")
	require.Contains(t, step2Input, "# step1",
		"each func must receive the previous func's output")
	require.Equal(t, "v0.50.0", cfg.Version,
		"config.version must be stamped to the highest registered upgrade")

	// The on-disk config must be re-loadable and stamped, and a second
	// load must not re-run the upgrades.
	reloaded, err := store.Load(ctx)
	require.NoError(t, err)
	require.Equal(t, "v0.50.0", reloaded.Version)
	require.Len(t, order, 2, "a second load must not re-run the upgrade funcs")
}

// Test_LoadVersionFromFile covers the version-field parsing edge cases:
// a malformed or missing config.version is a load-time error a real
// (hand-edited or corrupted) config can hit.
func Test_LoadVersionFromFile(t *testing.T) {
	testCases := []struct {
		name    string
		content string
		want    string
		wantErr string // error-message substring; "" means expect success
	}{
		{"valid", "config.version: v0.34.0\n", "v0.34.0", ""},
		{"legacy version field", "version: v0.34.0\n", "v0.34.0", ""},
		{"legacy config_version field", "config_version: v0.34.0\n", "v0.34.0", ""},
		{"missing field", "options:\n  format: json\n", "", "does not have a version field"},
		{"empty string value", "config.version: \"\"\n", "", "does not have a version field"},
		{"non-string value", "config.version: 123\n", "", "invalid value for"},
		{"invalid semver", "config.version: not-a-version\n", "", "invalid semver value for"},
		{"malformed yaml", "key: [unclosed\n", "", "unmarshal"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, cfgPath := writeTestConfig(t, tc.content)
			got, err := LoadVersionFromFile(cfgPath)
			if tc.wantErr == "" {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// Test_checkNeedsUpgrade_belowMinVersion verifies that a config version
// below MinConfigVersion is a fatal error, not silently upgraded.
func Test_checkNeedsUpgrade_belowMinVersion(t *testing.T) {
	setBuildVersion(t, "v0.55.0")
	noop := func(_ context.Context, before []byte) ([]byte, error) { return before, nil }

	// v0.0.0-aaa sorts below MinConfigVersion (v0.0.0-dev) by prerelease.
	_, cfgPath := writeTestConfig(t, "config.version: v0.0.0-aaa\n")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, UpgradeRegistry: UpgradeRegistry{"v0.34.0": noop}}

	_, _, err := store.checkNeedsUpgrade(ctx, store.UpgradeRegistry.highestVersion())
	require.Error(t, err)
	require.Contains(t, err.Error(), "less than minimum")
}

// Test_Store_doUpgrade_DirectCalls covers doUpgrade's two guard branches
// reached only by a direct caller: an invalid target version, and a
// target with no upgrade funcs in range (config left untouched).
func Test_Store_doUpgrade_DirectCalls(t *testing.T) {
	noop := func(_ context.Context, before []byte) ([]byte, error) { return before, nil }
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	const cfgContent = "config.version: v0.34.0\n"
	_, cfgPath := writeTestConfig(t, cfgContent)
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{"v0.34.0": noop},
	}

	// Invalid target version is rejected before any file change.
	_, err := store.doUpgrade(ctx, "v0.34.0", "not-a-semver")
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid semver")

	// No upgrade funcs in range: the config is loaded and returned
	// untouched, with no error.
	cfg, err := store.doUpgrade(ctx, "v0.34.0", "v0.34.0")
	require.NoError(t, err)
	require.NotNil(t, cfg)
	got, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, cfgContent, string(got), "no-op upgrade must not rewrite the config")
}

// Test_Store_Load_UpgradeFuncError verifies that a failing upgrade func
// surfaces as a load error and leaves the config file unchanged (the
// upgraded bytes are written only after every func succeeds).
func Test_Store_Load_UpgradeFuncError(t *testing.T) {
	setBuildVersion(t, "v0.55.0")
	boom := func(_ context.Context, _ []byte) ([]byte, error) {
		return nil, fs.ErrInvalid // any non-nil error
	}

	const cfgContent = "config.version: v0.30.0\n"
	cfgDir, cfgPath := writeTestConfig(t, cfgContent)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{"v0.50.0": boom},
	}

	_, err := store.Load(ctx)
	require.Error(t, err, "a failing upgrade func must fail the load")

	// The original config must be intact (only a verbatim backup may
	// have been written before the func ran).
	got, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, cfgContent, string(got),
		"a failed upgrade must not corrupt the config")
	_ = cfgDir
}

// Test_Store_applyVersionCheck_FatalClearsNewerCfgVers verifies that a
// fatal (non-newer-than-build) check error clears newerCfgVers, so a
// reused Store can't carry stale state into a later Save's backup.
func Test_Store_applyVersionCheck_FatalClearsNewerCfgVers(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: "irrelevant.yml", newerCfgVers: "v0.58.0"}

	// fs.ErrNotExist stands in for any fatal, non-newer check error.
	err := store.applyVersionCheck(ctx, "v0.30.0", fs.ErrNotExist)
	require.Error(t, err)
	require.Empty(t, store.newerCfgVers,
		"a fatal version-check error must clear newerCfgVers")
}

// Test_Store_backupNewerConfig_ConfigDeleted verifies that if the config
// file is gone by the time Save runs, backupNewerConfig treats it as
// nothing-to-back-up: it clears the flag and returns nil rather than
// failing.
func Test_Store_backupNewerConfig_ConfigDeleted(t *testing.T) {
	_, cfgPath := writeTestConfig(t, "config.version: v0.58.0\n")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, newerCfgVers: "v0.58.0"}

	require.NoError(t, os.Remove(cfgPath))

	require.NoError(t, store.backupNewerConfig(ctx))
	require.Empty(t, store.newerCfgVers,
		"flag must be cleared when there is nothing on disk to back up")
}

// Test_Store_doLoad_EmptyVersionStampsBuildVersion verifies the fallback
// stamping for a config with no version field, loaded via a registry-less
// Store (the only path that reaches doLoad with an empty version, since a
// registry makes the missing version fatal in checkNeedsUpgrade).
func Test_Store_doLoad_EmptyVersionStampsBuildVersion(t *testing.T) {
	setBuildVersion(t, "v0.55.0")
	_, cfgPath := writeTestConfig(t, "options:\n  format: json\n")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, OptionsRegistry: &options.Registry{}} // UpgradeRegistry nil

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.Equal(t, "v0.55.0", cfg.Version,
		"an empty version stamps the build version when no registry is configured")
}

// Test_Store_doLoad_ProcessesSourceOptions verifies that per-source options are
// run through the registry on load, the same as the base config options.
// Without this a source option loaded from YAML keeps its raw string form, so
// options.Duration.Get's type assertion fails and every consumer silently falls
// back to the option's default.
func Test_Store_doLoad_ProcessesSourceOptions(t *testing.T) {
	opt := options.NewDuration("conn.max-idle-time", nil, 2*time.Second, "", "")
	reg := &options.Registry{}
	reg.Add(opt)

	const cfgYAML = `config.version: v0.55.0
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: 'sqlite3://test.db'
      options:
        conn.max-idle-time: 100s
`
	_, cfgPath := writeTestConfig(t, cfgYAML)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, OptionsRegistry: reg}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)

	src, err := cfg.Collection.Get("@src")
	require.NoError(t, err)
	// On unmodified master src.Options holds the string "100s", so Get returns the
	// 2s default instead of the configured value.
	require.Equal(t, 100*time.Second, opt.Get(src.Options),
		"a source option must be processed into its typed form on load")
}

// Test_Store_doLoad_KeepsUnprocessableSourceOption verifies that a source
// option whose value can't be processed is left verbatim, and that the load
// still succeeds. Rejecting the config here would abort bootstrap for every
// command, including the config commands needed to repair the value.
func Test_Store_doLoad_KeepsUnprocessableSourceOption(t *testing.T) {
	optIdle := options.NewDuration("conn.max-idle-time", nil, 2*time.Second, "", "")
	optLife := options.NewDuration("conn.max-lifetime", nil, 10*time.Minute, "", "")
	reg := &options.Registry{}
	reg.Add(optIdle, optLife)

	const cfgYAML = `config.version: v0.55.0
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: 'sqlite3://test.db'
      options:
        conn.max-idle-time: 5 minutes
        conn.max-lifetime: 5m
`
	_, cfgPath := writeTestConfig(t, cfgYAML)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, OptionsRegistry: reg}

	cfg, err := store.Load(ctx)
	require.NoError(t, err, "an unprocessable source option must not fail the load")

	src, err := cfg.Collection.Get("@src")
	require.NoError(t, err)
	require.Equal(t, "5 minutes", src.Options[optIdle.Key()],
		"the unprocessable value is kept verbatim for Save to reject")
	require.Equal(t, 5*time.Minute, optLife.Get(src.Options),
		"a sibling option is still processed")
}

// Test_Store_doLoad_KeepsUnregisteredSourceOption verifies that a source
// option key that isn't in the registry survives the load. Registry.Process
// rebuilds the map from registered keys only, which would make an unknown
// key (a typo, or one written by a newer sq) vanish before the user sees it.
func Test_Store_doLoad_KeepsUnregisteredSourceOption(t *testing.T) {
	opt := options.NewDuration("conn.max-idle-time", nil, 2*time.Second, "", "")
	reg := &options.Registry{}
	reg.Add(opt)

	const cfgYAML = `config.version: v0.55.0
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: 'sqlite3://test.db'
      options:
        conn.max-idle-time: 100s
        unregistered.key: hello
`
	_, cfgPath := writeTestConfig(t, cfgYAML)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, OptionsRegistry: reg}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)

	src, err := cfg.Collection.Get("@src")
	require.NoError(t, err)
	require.Equal(t, "hello", src.Options["unregistered.key"],
		"an unregistered source option key must survive the load")
	require.Equal(t, 100*time.Second, opt.Get(src.Options),
		"a registered option is still processed alongside it")
}

// Test_Store_doLoad_SourceWithoutOptions verifies that a source carrying no
// options at all loads cleanly, leaving Source.Options nil.
func Test_Store_doLoad_SourceWithoutOptions(t *testing.T) {
	reg := &options.Registry{}
	reg.Add(options.NewDuration("conn.max-idle-time", nil, 2*time.Second, "", ""))

	const cfgYAML = `config.version: v0.55.0
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: 'sqlite3://test.db'
`
	_, cfgPath := writeTestConfig(t, cfgYAML)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, OptionsRegistry: reg}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)

	src, err := cfg.Collection.Get("@src")
	require.NoError(t, err)
	require.Nil(t, src.Options, "a source with no options keeps nil Options")
}

// Test_Store_doLoad_SourceOptionUnsetByProcess verifies that when an Opt's
// Process treats a value as unset and removes the key, the load honors that
// removal rather than leaving a nil entry behind. options.Bool does this for
// an empty string.
func Test_Store_doLoad_SourceOptionUnsetByProcess(t *testing.T) {
	opt := options.NewBool("ingest.header", nil, false, "", "")
	reg := &options.Registry{}
	reg.Add(opt)

	const cfgYAML = `config.version: v0.55.0
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: csv
      location: '/tmp/test.csv'
      options:
        ingest.header: ""
`
	_, cfgPath := writeTestConfig(t, cfgYAML)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, OptionsRegistry: reg}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)

	src, err := cfg.Collection.Get("@src")
	require.NoError(t, err)
	require.NotContains(t, src.Options, opt.Key(),
		"a value that Process treats as unset is removed, not left as nil")
}

// Test_Store_writeConfigBackupOnce_DirError verifies that an unusable
// backup directory (here a non-directory in the path, ENOTDIR) aborts the
// backup rather than silently proceeding without one.
func Test_Store_writeConfigBackupOnce_DirError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ENOTDIR path semantics differ on Windows")
	}
	tmp := tu.TempDir(t)
	notDir := filepath.Join(tmp, "notdir")
	require.NoError(t, os.WriteFile(notDir, []byte("x"), 0o600))

	ctx := lg.NewContext(context.Background(), lgt.New(t))
	// fs.Path sits under a regular file, so creating the temp backup in
	// that "directory" fails with ENOTDIR.
	store := &Store{Path: filepath.Join(notDir, "sq.yml")}

	_, err := store.writeConfigBackupOnce(ctx, "v0.58.0", []byte("data"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "config backup")
}

// Test_Store_writeConfigBackupOnce_CreatesBackup verifies the happy path:
// a complete backup with the verbatim content and 0600 perms.
func Test_Store_writeConfigBackupOnce_CreatesBackup(t *testing.T) {
	_, cfgPath := writeTestConfig(t, "config.version: v0.58.0\n")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath}
	backupPath := backupFilePath(cfgPath, "v0.58.0")

	wrote, err := store.writeConfigBackupOnce(ctx, "v0.58.0", []byte("backup-data"))
	require.NoError(t, err)
	require.True(t, wrote)

	got, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, "backup-data", string(got))

	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(backupPath)
		require.NoError(t, statErr)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
			"backup must be created with 0600 perms")
	}
}

// Test_Store_writeConfigBackupOnce_DoesNotClobber verifies the
// at-most-once guarantee: once a backup exists, a second call reports
// wrote=false and leaves the existing (pristine) backup intact rather
// than replacing it with possibly-degraded content.
func Test_Store_writeConfigBackupOnce_DoesNotClobber(t *testing.T) {
	_, cfgPath := writeTestConfig(t, "config.version: v0.58.0\n")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath}

	backupPath := backupFilePath(cfgPath, "v0.58.0")

	wrote, err := store.writeConfigBackupOnce(ctx, "v0.58.0", []byte("original"))
	require.NoError(t, err)
	require.True(t, wrote, "first call must create the backup")
	got, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, "original", string(got))

	wrote, err = store.writeConfigBackupOnce(ctx, "v0.58.0", []byte("degraded"))
	require.NoError(t, err)
	require.False(t, wrote, "second call must not write over an existing backup")
	got, err = os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, "original", string(got),
		"the existing backup must not be clobbered")
}

// Test_Store_writeConfigBackupOnce_RejectsSymlink verifies that an
// existing symlink at the backup path is not accepted as a valid backup
// (O_EXCL won't follow it, and the Lstat check rejects it), and that the
// symlink's target is never written through.
func Test_Store_writeConfigBackupOnce_RejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on Windows")
	}
	_, cfgPath := writeTestConfig(t, "config.version: v0.58.0\n")
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath}
	backupPath := backupFilePath(cfgPath, "v0.58.0")

	target := filepath.Join(filepath.Dir(cfgPath), "elsewhere.txt")
	require.NoError(t, os.WriteFile(target, []byte("not the backup"), 0o600))
	require.NoError(t, os.Symlink(target, backupPath))

	wrote, err := store.writeConfigBackupOnce(ctx, "v0.58.0", []byte("data"))
	require.Error(t, err)
	require.False(t, wrote)
	require.Contains(t, err.Error(), "not a regular file")

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "not the backup", string(got),
		"a symlinked backup path must not be written through")
}

// Test_Store_writeConfigBackupOnce_ConcurrentAtMostOnce stresses the
// at-most-once guarantee under real concurrency: many goroutines race to
// create the same backup; exactly one must win, and the resulting backup
// must hold exactly one writer's complete, uncorrupted content.
func Test_Store_writeConfigBackupOnce_ConcurrentAtMostOnce(t *testing.T) {
	_, cfgPath := writeTestConfig(t, "config.version: v0.58.0\n")
	store := &Store{Path: cfgPath}
	backupPath := backupFilePath(cfgPath, "v0.58.0")

	const n = 16 // < 26, so each writer's byte is a distinct lowercase letter
	var wg sync.WaitGroup
	var wroteCount atomic.Int32
	wg.Add(n)
	for i := range n {
		go func() {
			defer wg.Done()
			ctx := lg.NewContext(context.Background(), lgt.New(t))
			wrote, err := store.writeConfigBackupOnce(ctx, "v0.58.0", []byte{byte('a' + i)})
			assert.NoError(t, err)
			if wrote {
				wroteCount.Add(1)
			}
		}()
	}
	wg.Wait()

	require.Equal(t, int32(1), wroteCount.Load(),
		"exactly one concurrent writer must create the backup")

	got, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Len(t, got, 1, "backup must hold exactly one writer's complete data")
	require.True(t, got[0] >= 'a' && got[0] < 'a'+n,
		"backup content must be exactly one writer's byte, uncorrupted")
}

// Test_Store_Load_RejectsBrokenConfig verifies that a broken config fails
// Load with a clear error rather than panicking or silently loading a
// degraded config. Broken config loading would be fatal, so each case
// must surface a diagnostic error.
func Test_Store_Load_RejectsBrokenConfig(t *testing.T) {
	setBuildVersion(t, "v0.55.0")
	noop := func(_ context.Context, b []byte) ([]byte, error) { return b, nil }

	testCases := []struct {
		name     string
		content  string
		registry UpgradeRegistry
		wantErr  string
	}{
		{
			name:     "malformed version",
			content:  "config.version: not-a-version\n",
			registry: UpgradeRegistry{"v0.34.0": noop},
			wantErr:  "invalid semver",
		},
		{
			name:     "missing version",
			content:  "options:\n  format: json\n",
			registry: UpgradeRegistry{"v0.34.0": noop},
			wantErr:  "does not have a version field",
		},
		{
			name:     "below minimum version",
			content:  "config.version: v0.0.0-aaa\n",
			registry: UpgradeRegistry{"v0.34.0": noop},
			wantErr:  "less than minimum",
		},
		{
			// Registry-less so checkNeedsUpgrade is skipped and the parse
			// error surfaces from doLoad's unmarshal instead.
			name:     "malformed yaml",
			content:  "key: [unclosed\n",
			registry: nil,
			wantErr:  "unmarshal",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, cfgPath := writeTestConfig(t, tc.content)
			ctx := lg.NewContext(context.Background(), lgt.New(t))
			store := &Store{
				Path:            cfgPath,
				OptionsRegistry: &options.Registry{},
				UpgradeRegistry: tc.registry,
			}

			_, err := store.Load(ctx)
			require.Error(t, err, "broken config must fail load")
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// Test_Store_Load_BrokenConfigOmitsPassword verifies that the error for a config
// with invalid YAML doesn't show the lines around the problem, which can have a
// source's password.
func Test_Store_Load_BrokenConfigOmitsPassword(t *testing.T) {
	setBuildVersion(t, "v0.55.0")
	noop := func(_ context.Context, b []byte) ([]byte, error) { return b, nil }

	const cfgContent = `config.version: v0.34.0
collection:
  sources:
    - handle: "@pg"
      driver: postgres
      location: postgres://alice:hunter2@db/sakila
      %s
`
	testCases := []struct {
		name    string
		line    string
		wantErr string
	}{
		{"syntax", `catalog: "sakila`, "[7:16]"},
		{"type", "options: 7", "[7:16]"},
	}

	for _, tc := range testCases {
		for _, registry := range []UpgradeRegistry{nil, {"v0.34.0": noop}} {
			t.Run(tu.Name(tc.name, registry != nil), func(t *testing.T) {
				_, cfgPath := writeTestConfig(t, fmt.Sprintf(cfgContent, tc.line))
				store := &Store{Path: cfgPath, OptionsRegistry: &options.Registry{}, UpgradeRegistry: registry}

				_, err := store.Load(lg.NewContext(context.Background(), lgt.New(t)))
				require.ErrorContains(t, err, tc.wantErr)
				require.NotContains(t, fmt.Sprintf("%+v", err), "hunter2")
			})
		}
	}
}

// Test_Store_Load_RepairsDanglingActiveSource verifies doLoad's integrity
// repair path: a config whose active.source references a missing handle is
// repaired (active source unset) and persisted, and a re-load then
// succeeds.
func Test_Store_Load_RepairsDanglingActiveSource(t *testing.T) {
	setBuildVersion(t, "v0.55.0")
	noop := func(_ context.Context, b []byte) ([]byte, error) { return b, nil }

	const cfgContent = `config.version: v0.34.0
collection:
  active.source: '@ghost'
  sources:
    - handle: '@real'
      driver: sqlite3
      location: sqlite3:///tmp/real.db
`
	_, cfgPath := writeTestConfig(t, cfgContent)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{"v0.34.0": noop},
	}

	// First load detects the dangling active source, repairs it, and
	// returns the repair notice as an error.
	_, err := store.Load(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "has been repaired")

	// The repair was persisted, so a second load succeeds.
	reloaded, err := store.Load(ctx)
	require.NoError(t, err)
	require.NotNil(t, reloaded)
	require.Empty(t, reloaded.Collection.ActiveHandle(),
		"the dangling active source must have been unset")
}

// Test_Store_backupNewerConfig_StatError verifies that a stat error
// on the backup path other than fs.ErrNotExist (e.g. a permission
// error) fails the backup, rather than being treated as a missing
// backup file.
func Test_Store_backupNewerConfig_StatError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dir permissions are not enforced this way on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("dir permissions are not enforced for root")
	}

	cfgDir, cfgPath := writeTestConfig(t, "config.version: v0.58.0\n")

	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, newerCfgVers: "v0.58.0"}

	// Remove the execute bit from the config dir, so that stat on the
	// backup path fails with a permission error, not fs.ErrNotExist.
	require.NoError(t, os.Chmod(cfgDir, 0o600))
	t.Cleanup(func() {
		// Restore perms so tu.TempDir cleanup can remove the dir.
		require.NoError(t, os.Chmod(cfgDir, 0o755))
	})

	err := store.backupNewerConfig(ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, fs.ErrPermission)
	require.Equal(t, "v0.58.0", store.newerCfgVers,
		"newerCfgVers must not be cleared on failure, so a retry can still back up")
}

// Test_Store_Save_NewerConfig_Prerelease_NoBackup verifies that
// prerelease builds, which are exempt from the newer-than-build
// check, do not write a backup on Save.
func Test_Store_Save_NewerConfig_Prerelease_NoBackup(t *testing.T) {
	setBuildVersion(t, "v0.48.0-dev")

	cfgDir, cfgPath := writeTestConfig(t, "config.version: v0.58.0\n")

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Save(ctx, cfg))
	requireNoBackupFiles(t, cfgDir)
}

// Test_Store_Save_InflatedVersion_NoBackup verifies the compatibility
// case: a config stamped with an inflated (binary) version by an
// older sq release, where the version exceeds this build's highest
// registered upgrade but not the build version, must not trigger the
// downgrade guard.
func Test_Store_Save_InflatedVersion_NoBackup(t *testing.T) {
	setBuildVersion(t, "v0.55.0")

	cfgDir, cfgPath := writeTestConfig(t, "config.version: v0.48.0\n")

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	noop := func(_ context.Context, before []byte) ([]byte, error) {
		return before, nil
	}
	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{"v0.34.0": noop},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Save(ctx, cfg))
	requireNoBackupFiles(t, cfgDir)
}

// Test_Load_FreshConfig_StampsSchemaVersion verifies that when no
// config file exists, the fresh config is stamped with the schema
// version (the highest registered upgrade version), not the build
// version. With an empty registry, the config.New default (the build
// version) is retained.
func Test_Load_FreshConfig_StampsSchemaVersion(t *testing.T) {
	noop := func(_ context.Context, before []byte) ([]byte, error) {
		return before, nil
	}

	testCases := []struct {
		name     string
		registry UpgradeRegistry
		wantVers string
	}{
		{
			name:     "registry with upgrades",
			registry: UpgradeRegistry{"v0.34.0": noop, "v0.54.0": noop},
			wantVers: "v0.54.0",
		},
		{
			name:     "empty registry",
			registry: UpgradeRegistry{},
			wantVers: "v0.99.0",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setBuildVersion(t, "v0.99.0")
			t.Setenv(config.EnvarConfig, tu.TempDir(t))
			ctx := lg.NewContext(context.Background(), lgt.New(t))

			cfg, _, err := Load(ctx, nil, &options.Registry{}, tc.registry)
			require.NoError(t, err)
			require.Equal(t, tc.wantVers, cfg.Version)
		})
	}
}

// Test_Store_Load_newerConfigVersion verifies that Store.Load succeeds
// (returns no error) when the config version is newer than the build version.
// The sentinel error errConfigVersionNewerThanBuild should be handled
// internally, logging a warning but allowing the config to load.
func Test_Store_Load_newerConfigVersion(t *testing.T) {
	// Set a non-prerelease build version.
	setBuildVersion(t, "v0.48.0")

	// Create a minimal valid config with a newer version.
	cfgDir := tu.TempDir(t)
	cfgPath := filepath.Join(cfgDir, "sq.yml")
	cfgContent := `config.version: v99.0.0
`
	err := os.WriteFile(cfgPath, []byte(cfgContent), 0o644)
	require.NoError(t, err)

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: &options.Registry{},
		UpgradeRegistry: UpgradeRegistry{},
	}

	// Load should succeed despite the config version being newer.
	cfg, err := store.Load(ctx)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.Equal(t, "v99.0.0", cfg.Version)
}

// Test_Store_doLoad_KeepsUnprocessableBaseOption verifies that a base config
// option whose value can't be processed, or that its validator rejects, is
// kept verbatim and the load still succeeds, as for a source option.
// Rejecting the config here would stop every command from running, including
// the config commands needed to repair the value. Save still rejects it.
func Test_Store_doLoad_KeepsUnprocessableBaseOption(t *testing.T) {
	optIdle := options.NewDuration("conn.max-idle-time", nil, 2*time.Second, "", "")
	optLife := options.NewDuration("conn.max-lifetime", nil, 10*time.Minute, "", "")
	optSample := options.NewInt("ingest.sample-size", nil, 256, func(i int) error {
		if i < 1 {
			return errors.New("must be at least 1")
		}
		return nil
	}, "", "")
	reg := &options.Registry{}
	reg.Add(optIdle, optLife, optSample)

	const cfgYAML = `config.version: v0.55.0
options:
  conn.max-idle-time: 5 minutes
  conn.max-lifetime: 5m
  ingest.sample-size: 0
  unregistered.key: hello
`
	_, cfgPath := writeTestConfig(t, cfgYAML)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	store := &Store{Path: cfgPath, OptionsRegistry: reg}

	cfg, err := store.Load(ctx)
	require.NoError(t, err, "an unprocessable base option must not fail the load")

	require.Equal(t, "5 minutes", cfg.Options[optIdle.Key()],
		"the unprocessable value is kept verbatim for Save to reject")
	require.Equal(t, 2*time.Second, optIdle.Get(cfg.Options),
		"Get falls back to the default for the unprocessable value")
	require.Equal(t, 256, optSample.Get(cfg.Options),
		"Get falls back to the default for a value the validator rejects")
	require.Equal(t, 5*time.Minute, optLife.Get(cfg.Options),
		"a sibling option is still processed")
	require.Equal(t, "hello", cfg.Options["unregistered.key"],
		"an unregistered base option key must survive the load")

	err = store.Save(ctx, cfg)
	require.Error(t, err, "Save must still reject the invalid values")

	// A failed Save leaves cfg unusable, so load it again to repair it.
	cfg, err = store.Load(ctx)
	require.NoError(t, err)
	cfg.Options[optIdle.Key()] = 5 * time.Minute
	cfg.Options[optSample.Key()] = 100
	require.NoError(t, store.Save(ctx, cfg), "Save succeeds once the values are repaired")
}

// Test_Store_doLoad_WarnsOnUnprocessableOption verifies that an option value
// kept verbatim on load, in base config or on a source, is logged as a
// warning naming the option.
func Test_Store_doLoad_WarnsOnUnprocessableOption(t *testing.T) {
	opt := options.NewDuration("conn.max-idle-time", nil, 2*time.Second, "", "")
	reg := &options.Registry{}
	reg.Add(opt)

	const cfgYAML = `config.version: v0.55.0
options:
  conn.max-idle-time: 5 minutes
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: 'sqlite3://test.db'
      options:
        conn.max-idle-time: 7 minutes
`
	_, cfgPath := writeTestConfig(t, cfgYAML)
	buf := &bytes.Buffer{}
	ctx := lg.NewContext(context.Background(), slog.New(slog.NewTextHandler(buf, nil)))
	store := &Store{Path: cfgPath, OptionsRegistry: reg}

	_, err := store.Load(ctx)
	require.NoError(t, err)

	var warnings []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "level=WARN") {
			warnings = append(warnings, line)
		}
	}
	require.Len(t, warnings, 2, "got log:\n%s", buf.String())
	require.Contains(t, warnings[0], "conn.max-idle-time")
	require.Contains(t, warnings[0], "5 minutes")
	require.Contains(t, warnings[1], "conn.max-idle-time")
	require.Contains(t, warnings[1], "@src")
}

// Test_Store_Load_UpgradeKeepsInvalidOption verifies that a config upgrade
// succeeds on the first load when the config holds an option value that
// fails validation, in base config or on a source. The upgrade's final save
// must keep the value verbatim, as load does, rather than reject it: a
// value such as ingest.sample-size 0 may have been valid when it was saved.
func Test_Store_Load_UpgradeKeepsInvalidOption(t *testing.T) {
	setBuildVersion(t, "v0.55.0")

	optSample := options.NewInt("ingest.sample-size", nil, 256, func(i int) error {
		if i < 1 {
			return errors.New("must be at least 1")
		}
		return nil
	}, "", "")
	optIdle := options.NewDuration("conn.max-idle-time", nil, 2*time.Second, "", "")
	reg := &options.Registry{}
	reg.Add(optSample, optIdle)

	const cfgContent = `config.version: v0.48.0
options:
  ingest.sample-size: 0
collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: 'sqlite3://test.db'
      options:
        conn.max-idle-time: 5 minutes
`
	_, cfgPath := writeTestConfig(t, cfgContent)
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	store := &Store{
		Path:            cfgPath,
		OptionsRegistry: reg,
		UpgradeRegistry: UpgradeRegistry{
			"v0.54.0": func(_ context.Context, before []byte) ([]byte, error) {
				return before, nil
			},
		},
	}

	cfg, err := store.Load(ctx)
	require.NoError(t, err, "the upgrade must not fail on an invalid option value")
	require.Equal(t, "v0.54.0", cfg.Version)
	require.EqualValues(t, 0, cfg.Options[optSample.Key()], "the invalid value is kept verbatim")
	require.Equal(t, 256, optSample.Get(cfg.Options))

	src, err := cfg.Collection.Get("@src")
	require.NoError(t, err)
	require.Equal(t, "5 minutes", src.Options[optIdle.Key()], "the invalid value is kept verbatim")

	gotVers, err := LoadVersionFromFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, "v0.54.0", gotVers, "the upgraded config is saved with its new version")

	data, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Contains(t, string(data), "ingest.sample-size: 0", "the saved config keeps the value")
	require.Contains(t, string(data), "conn.max-idle-time: 5 minutes", "the saved config keeps the value")
}

// TestStore_Save_EncodeError verifies that a config can't be encoded other than
// through its record, which would write a file without the sources, and that a
// save that fails to encode leaves the file as it was.
func TestStore_Save_EncodeError(t *testing.T) {
	ctx := lg.NewContext(context.Background(), lgt.New(t))

	cfg := config.New()
	require.NoError(t, cfg.Collection.Add(&source.Source{
		Handle: "@pg", Location: location.Parse(drivertype.Pg, "postgres://u:hunter2@h/d"),
	}))

	noColl := config.New()
	noColl.Collection = nil
	for _, v := range []any{cfg, *cfg, noColl, *noColl} {
		_, err := json.Marshal(v)
		require.Error(t, err)
		_, err = ioz.MarshalYAML(v)
		require.Error(t, err)
	}

	store := &Store{Path: filepath.Join(tu.TempDir(t), "sq.yml"), OptionsRegistry: &options.Registry{}}
	require.NoError(t, store.save(ctx, cfg, false))
	before, err := os.ReadFile(store.Path)
	require.NoError(t, err)
	require.Contains(t, string(before), "postgres://u:hunter2@h/d")

	// A channel can't be encoded. The options aren't validated, so that the
	// value reaches the encoder.
	cfg.Options["unencodable"] = make(chan int)
	require.Error(t, store.save(ctx, cfg, false))
	after, err := os.ReadFile(store.Path)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after))
}
