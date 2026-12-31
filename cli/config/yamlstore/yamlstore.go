// Package yamlstore contains an implementation of config.Store that
// uses YAML files for persistence.
package yamlstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// Origin of the config path.
// See Store.PathOrigin.

var _ config.Store = (*Store)(nil)

// Store provides persistence of config via YAML file.
// It implements config.Store.
type Store struct {
	// If HookLoad is non-nil, it is invoked by Load
	// on Path's bytes before the YAML is unmarshalled.
	// This allows expansion of variables etc.
	HookLoad func(data []byte) ([]byte, error)

	// UpgradeRegistry holds upgrade funcs for upgrading the config file.
	UpgradeRegistry UpgradeRegistry

	// OptionsRegistry holds options.
	OptionsRegistry *options.Registry
	// Path is the location of the config file
	Path string

	// PathOrigin is one of "flag", "env", or "default".
	PathOrigin config.Origin

	// newerCfgVers is set by Load when the config file's version is
	// newer than the build version (the config was written by a newer
	// sq version). When non-empty, Save writes a verbatim backup of
	// the config file before overwriting it: see backupNewerConfig.
	newerCfgVers string

	// ExtPaths holds locations of potential ext config, both dirs and files (with suffix ".sq.yml")
	ExtPaths []string
}

// Lockfile implements Store.Lockfile.
func (fs *Store) Lockfile() (lockfile.Lockfile, error) {
	fp := filepath.Join(filepath.Dir(fs.Path), "config.pid.lock")
	fp, err := filepath.Abs(fp)
	if err != nil {
		return "", errz.Wrap(err, "failed to get abs path for lockfile")
	}
	return lockfile.Lockfile(fp), nil
}

// String returns a log/debug-friendly representation.
func (fs *Store) String() string {
	return fmt.Sprintf("config via %s: %v", fs.PathOrigin, fs.Path)
}

// Location implements Store. It returns the location of the config dir.
func (fs *Store) Location() string {
	return filepath.Dir(fs.Path)
}

// Load reads config from disk. It implements Store.
func (fs *Store) Load(ctx context.Context) (*config.Config, error) {
	log := lg.FromContext(ctx)
	log.Debug("Loading config from file", lga.Path, fs.Path)

	if fs.UpgradeRegistry != nil {
		// The config schema version (highest registered upgrade version),
		// derived once and used for both the needsUpgrade decision and the
		// upgrade target, so the two can't drift.
		schemaVers := fs.UpgradeRegistry.highestVersion()

		mightNeedUpgrade, foundVers, checkErr := fs.checkNeedsUpgrade(ctx, schemaVers)
		if err := fs.applyVersionCheck(ctx, foundVers, checkErr); err != nil {
			return nil, err
		}

		if mightNeedUpgrade {
			// The config might need to be upgraded. But, there's an edge case
			// where another process might upgrade the config file before we
			// get a chance to do so. So, we acquire the config lock, and
			// then check again if it still needs upgrade.
			//
			// Config isn't loaded yet, so we don't know what the lock timeout
			// is set to: use the default.
			unlock, err := fs.acquireLock(ctx, config.OptConfigLockTimeout.Default())
			if err != nil {
				return nil, wrapHuman(err, "failed to upgrade config")
			}
			defer unlock()

			// Lock is acquired; re-check, because another process may have
			// upgraded the config while we were waiting for the lock.
			mightNeedUpgrade, foundVers, checkErr = fs.checkNeedsUpgrade(ctx, schemaVers)
			if err = fs.applyVersionCheck(ctx, foundVers, checkErr); err != nil {
				return nil, err
			}

			if mightNeedUpgrade {
				// Upgrade to the config schema version, NOT the sq build version.
				log.Info("Upgrade config?", lga.From, foundVers, lga.To, schemaVers)
				// doUpgrade re-marshals the upgraded config from the struct
				// (canonical key order) and saves it, so no extra load-save
				// cycle is needed here; the doLoad below returns it.
				if _, err = fs.doUpgrade(ctx, foundVers, schemaVers); err != nil {
					return nil, err
				}
			}
		}
	}

	return fs.doLoad(ctx)
}

// applyVersionCheck records or clears the newer-than-build state from a
// checkNeedsUpgrade result and returns the fatal error (already wrapped),
// if any. A result that is not errConfigVersionNewerThanBuild clears
// fs.newerCfgVers, so a post-lock re-check (or a later Load on a reused
// Store) that no longer sees a newer-than-build config doesn't leave the
// flag set and trigger a spurious backup on the next Save.
func (fs *Store) applyVersionCheck(ctx context.Context, foundVers string, checkErr error) error {
	switch {
	case checkErr == nil:
		fs.newerCfgVers = ""
		return nil
	case errors.Is(checkErr, errConfigVersionNewerThanBuild):
		// The config was created by a newer sq version, so it may contain
		// fields this version doesn't recognize. Continue optimistically
		// (this lets users downgrade sq for testing/debugging); the next
		// Save writes a verbatim backup of the config first. See
		// backupNewerConfig.
		fs.newerCfgVers = foundVers
		lg.FromContext(ctx).Warn("Config version is newer than sq version; continuing anyway",
			lga.ConfigVersion, foundVers,
			lga.BuildVersion, buildinfo.Version)
		return nil
	default:
		// A fatal check error leaves the version state indeterminate.
		// Clear newerCfgVers anyway so a later Save on a reused Store
		// can't act on a stale newer-than-build result from an earlier
		// Load (the doc's "any non-newer result clears it" invariant).
		fs.newerCfgVers = ""
		return errz.Wrapf(checkErr, "config: %s", fs.Path)
	}
}

// doLoad reads config from disk. If the config's integrity can be repaired
// (see source.VerifyIntegrity), doLoad saves the repaired config and returns
// an error that reports the repair.
//
// The repair is made under the config lock, on config as reread once the lock
// is held, so that it can't overwrite a change saved by another process. It's
// fine for the caller to already hold the lock, as the lock is re-entrant.
func (fs *Store) doLoad(ctx context.Context) (*config.Config, error) {
	cfg, repaired, err := fs.read(ctx)
	if !repaired {
		return cfg, err
	}

	unlock, lockErr := fs.acquireLock(ctx, config.OptConfigLockTimeout.Get(cfg.Options))
	if lockErr != nil {
		return nil, combineHuman(err, wrapHuman(lockErr, "failed to repair config"))
	}
	defer unlock()

	// Another process may have repaired or changed config in the meantime.
	if cfg, repaired, err = fs.read(ctx); !repaired {
		return cfg, err
	}

	if saveErr := fs.Save(ctx, cfg); saveErr != nil {
		return nil, combineHuman(err, wrapHuman(saveErr, "failed to repair config"))
	}
	return nil, errz.Combine(err, errz.New("config has been repaired: please try again"))
}

// read reads config from disk, without saving anything. If repaired is true,
// cfg has been repaired and should be saved, and err is non-nil and says
// what was wrong. Otherwise, cfg is nil if err is non-nil.
func (fs *Store) read(ctx context.Context) (cfg *config.Config, repaired bool, err error) {
	data, err := os.ReadFile(fs.Path)
	if err != nil {
		return nil, false, errz.Wrapf(err, "config: failed to load file: %s", fs.Path)
	}

	loadHookFn := fs.HookLoad
	if loadHookFn != nil {
		data, err = loadHookFn(data)
		if err != nil {
			return nil, false, err
		}
	}

	cfg = config.New()
	if err = ioz.UnmarshallYAML(data, cfg); err != nil {
		return nil, false, errz.Wrapf(err, "config: %s: failed to unmarshal config YAML", fs.Path)
	}

	if cfg.Version == "" {
		cfg.Version = buildinfo.Version
	}

	if cfg.Options == nil {
		cfg.Options = options.Options{}
	}

	// Process the base options leniently, as for each source's options
	// below: a value that can't be processed is kept, and logged, instead
	// of failing the load. See processOptionsLenient.
	cfg.Options = processOptionsLenient(ctx, fs.OptionsRegistry, cfg.Options, "")

	if cfg.Collection == nil {
		cfg.Collection = &source.Collection{}
	}

	// Process each source's options into their typed form. Without this, a
	// source option loaded from YAML keeps its raw (e.g. string) form, so
	// consumers such as options.Duration.Get fail the type assertion and
	// silently fall back to the option's default. See #1165.
	_ = cfg.Collection.Visit(func(src *source.Source) error {
		src.Options = processOptionsLenient(ctx, fs.OptionsRegistry, src.Options, src.Handle)
		return nil
	})

	if repaired, err = source.VerifyIntegrity(cfg.Collection); err != nil {
		err = errz.Wrapf(err, "config: %s", fs.Path)
		if repaired {
			return cfg, true, err
		}
		return nil, false, err
	}

	if err = fs.loadExt(cfg); err != nil {
		return nil, false, err
	}

	return cfg, false, nil
}

// processOptionsLenient returns a copy of o in which each registered option's
// value has been processed into its typed form, e.g. the string "1m30s"
// becomes a time.Duration. It is the load-path counterpart to
// options.Registry.Process, which canonicalizeConfig applies on save.
//
// It differs from Registry.Process in two deliberate ways: a value that
// cannot be processed is kept verbatim instead of returning an error, and a
// key that is not registered is kept instead of being discarded. Load is not
// the place to reject a config, because a config that will not load cannot be
// repaired using sq's own config commands, and an unrecognized key is easier
// to correct when the user can still see it. Save remains the gate that
// rejects invalid values and drops unknown keys.
//
// A value kept verbatim is logged as a warning. Arg handle is the source
// handle, or empty for the base config options.
func processOptionsLenient(ctx context.Context, reg *options.Registry, o options.Options,
	handle string,
) options.Options {
	if o == nil {
		return nil
	}

	o2 := o.Clone()
	for _, opt := range reg.Opts() {
		key := opt.Key()
		v, ok := o2[key]
		if !ok {
			continue
		}

		processed, err := opt.Process(options.Options{key: v})
		if err != nil {
			// Keep the raw value. Save is where an invalid value is rejected.
			// Until then, the option's Get returns its default.
			log := lg.FromContext(ctx).With(lga.Key, key, lga.Val, v, lga.Err, err)
			if handle != "" {
				log = log.With(lga.Handle, handle)
			}
			log.Warn("Config option has invalid value: using default")
			continue
		}

		if pv, ok := processed[key]; ok {
			o2[key] = pv
			continue
		}

		// Process dropped the key, meaning it considers the value unset,
		// e.g. an empty string for an options.Bool. Match that.
		delete(o2, key)
	}

	return o2
}

// Save writes config to disk. It implements Store.
func (fs *Store) Save(ctx context.Context, cfg *config.Config) error {
	return fs.save(ctx, cfg, true)
}

// save writes cfg to disk. If strictOpts is true, cfg's options are
// validated and an invalid value is an error; unregistered keys are
// dropped. If false, the options are written as they are: doUpgrade uses
// this, because a config being upgraded may hold a value that was valid
// when it was saved but that this version rejects, and the upgrade
// shouldn't fail on it. Load keeps such a value too. See
// processOptionsLenient.
func (fs *Store) save(ctx context.Context, cfg *config.Config, strictOpts bool) error {
	if fs == nil {
		return errz.New("config file store is nil")
	}

	if err := canonicalizeConfig(fs.OptionsRegistry, cfg, strictOpts); err != nil {
		return err
	}

	if err := fs.backupNewerConfig(ctx); err != nil {
		return err
	}

	// The file keeps each location as it is, secrets and placeholders included.
	data, err := ioz.MarshalYAML(cfg.Record(location.Loc.Reveal))
	if err != nil {
		return err
	}
	// Include the editor directive on ordinary saves and after a migration.
	data = append([]byte(config.SchemaDirectivePrefix+buildinfo.ConfigSchemaURL()+"\n"), data...)

	return fs.write(ctx, data)
}

// backupNewerConfig writes a verbatim backup of the config file before
// Save overwrites it, when Load found the config's version to be newer
// than the build version (fs.newerCfgVers is non-empty). The config
// was written by a newer sq version and may contain fields unknown to
// this build's config.Config struct; Save's re-marshal silently drops
// such fields, so the backup is the only surviving copy. The backup is
// written at most once: if the backup file already exists, it holds
// the newer config from an earlier run, and overwriting it with the
// current (possibly already-degraded) file would destroy that.
func (fs *Store) backupNewerConfig(ctx context.Context) error {
	if fs.newerCfgVers == "" {
		return nil
	}

	data, err := os.ReadFile(fs.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Nothing on disk to back up.
			fs.newerCfgVers = ""
			return nil
		}
		return errz.Wrapf(err, "failed to read config for backup before save: %s", fs.Path)
	}

	// Leave newerCfgVers set on error so a retried Save tries again.
	wrote, err := fs.writeConfigBackupOnce(ctx, fs.newerCfgVers, data)
	if err != nil {
		return err
	}
	if wrote {
		lg.FromContext(ctx).Warn(
			"Config version is newer than sq version; wrote verbatim backup of config before save",
			lga.ConfigVersion, fs.newerCfgVers,
			lga.BuildVersion, buildinfo.Version,
			lga.Path, backupFilePath(fs.Path, fs.newerCfgVers),
		)
	}
	fs.newerCfgVers = ""
	return nil
}

// writeConfigBackupOnce writes data (the verbatim current config bytes) to
// the backup path for config version vers, unless a backup for that version
// already exists. The backup is never overwritten: an existing one may be
// the downgrade guard's pristine copy of a newer config, or an identical
// earlier copy, so rewriting loses nothing and risks clobbering it. The
// backup name deliberately does not end in ".sq.yml" (see backupFilePath).
//
// The backup is created with O_CREATE|O_EXCL, so the create is atomic
// against a concurrent writer (only one process can create the file) and an
// existing backup is never clobbered. This is portable, unlike a hard link
// (which fails on filesystems without hard-link support) or an atomic
// rename (which replaces the destination). O_EXCL also refuses to follow a
// symlink, and the ErrExist branch confirms via Lstat that any existing
// entry is a real regular file, not a symlink or directory. The bytes are
// fsync'd before close, since the backup's purpose is recoverability.
//
// The only window not covered is a crash between the exclusive create and
// the write, which leaves a zero-length backup. That gap is not closed by
// size-checking an existing backup: the create-then-write window makes a
// concurrent writer's brand-new backup transiently empty too, so a
// size-based "is it complete?" test races with legitimate concurrent writes
// (it would remove or reject another process's in-progress backup). A
// crash in that microsecond window during a downgrade-guard save is far
// rarer than the races this guards against.
//
// It returns wrote=true only when it created a new backup file. A failure is
// returned as an error; both callers (doUpgrade and backupNewerConfig) treat
// a backup failure as fatal, because the backup's purpose is guaranteed
// recoverability.
func (fs *Store) writeConfigBackupOnce(ctx context.Context, vers string, data []byte) (wrote bool, err error) {
	backupPath := backupFilePath(fs.Path, vers)

	f, err := os.OpenFile(backupPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, ioz.RWPerms)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			// A backup already exists. Confirm with Lstat (don't follow a
			// symlink) that it's a real regular file before treating it as
			// the existing backup and letting the caller overwrite the
			// config.
			info, lstatErr := os.Lstat(backupPath)
			if lstatErr != nil {
				return false, errz.Wrapf(lstatErr, "failed to stat existing config backup: %s", backupPath)
			}
			if !info.Mode().IsRegular() {
				return false, errz.Errorf("config backup path exists but is not a regular file: %s", backupPath)
			}
			lg.FromContext(ctx).Info("Config backup already exists; not overwriting", lga.Path, backupPath)
			return false, nil
		}
		return false, errz.Wrapf(err, "failed to create config backup: %s", backupPath)
	}

	return writeBackupContents(f, backupPath, data)
}

// writeBackupContents writes data to f (an exclusively-created backup file),
// fsyncs it, and closes it. On any failure it removes the file so a partial
// backup is never left behind to be mistaken for a complete one.
func writeBackupContents(f *os.File, backupPath string, data []byte) (wrote bool, err error) {
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(backupPath)
		return false, errz.Wrapf(err, "failed to write config backup: %s", backupPath)
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(backupPath)
		return false, errz.Wrapf(err, "failed to sync config backup: %s", backupPath)
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(backupPath)
		return false, errz.Wrapf(err, "failed to close config backup: %s", backupPath)
	}
	return true, nil
}

// Write writes the config bytes to disk.
func (fs *Store) write(ctx context.Context, data []byte) error {
	// It's possible that the parent dir of fs.Path doesn't exist.
	dir := filepath.Dir(fs.Path)
	if err := ioz.RequireDir(dir); err != nil {
		return config.WrapDirErr(err, dir, "failed to make parent dir of config file: "+dir)
	}

	if err := ioz.WriteFileAtomic(fs.Path, data, ioz.RWPerms); err != nil {
		return config.WrapDirErr(err, dir, "failed to save config file")
	}

	lg.FromContext(ctx).Info("Wrote config file", lga.Path, fs.Path)
	return nil
}

// Exists returns true if the backing file can be accessed, false if it doesn't
// exist or on any error.
func (fs *Store) Exists() bool {
	_, err := os.Stat(fs.Path)
	return err == nil
}

// acquireLock acquires the config lock, waiting up to timeout, and returns an
// unlock func.
func (fs *Store) acquireLock(ctx context.Context, timeout time.Duration) (unlock func(), err error) {
	lock, err := fs.Lockfile()
	if err != nil {
		return nil, errz.Wrap(err, "failed to get config lock")
	}

	if err = lock.Lock(ctx, timeout); err != nil {
		return nil, config.WrapDirErr(err, filepath.Dir(lock.String()), "acquire config lock")
	}

	return func() {
		lg.WarnIfFuncError(lg.FromContext(ctx), "Release config lock", lock.Unlock)
	}, nil
}

// wrapHuman wraps err with msg. If err has a message for the user (see
// errz.HumanReadable), that message gets the prefix msg too. With errz.Wrap
// alone, the user wouldn't see msg.
func wrapHuman(err error, msg string) error {
	wrapped := errz.Wrap(err, msg)
	if _, ok := errors.AsType[errz.HumanReadable](err); !ok {
		return wrapped
	}
	return errz.WithHuman(wrapped, msg+": "+errz.HumanMessage(err))
}

// combineHuman combines err1 and err2. If err2 has a message for the user (see
// errz.HumanReadable), the user sees that message after err1. With errz.Combine
// alone, the user wouldn't see err1.
func combineHuman(err1, err2 error) error {
	combined := errz.Combine(err1, err2)
	if _, ok := errors.AsType[errz.HumanReadable](err2); !ok {
		return combined
	}
	return errz.WithHuman(combined, errz.HumanMessage(err1)+"; "+errz.HumanMessage(err2))
}

// canonicalizeConfig checks cfg's validity, and patches cfg to the canonical
// form. For example, an unknown or nil value in an options.Options is
// deleted, and an invalid option value is an error.
//
// If strictOpts is false, the options are not processed: an invalid value
// or an unknown key is kept, and isn't an error. Nil values are still
// deleted.
func canonicalizeConfig(optsReg *options.Registry, cfg *config.Config, strictOpts bool) error {
	var err error
	if err = config.Valid(cfg); err != nil {
		return err
	}

	if strictOpts {
		cfg.Options, err = optsReg.Process(cfg.Options)
		if err != nil {
			return errz.Wrapf(err, "processing 'config.options'")
		}
	}

	cfg.Options = options.DeleteNil(cfg.Options)
	if cfg.Collection == nil {
		return nil
	}

	if err = cfg.Collection.Visit(func(src *source.Source) error {
		if strictOpts {
			if src.Options, err = optsReg.Process(src.Options); err != nil {
				return errz.Wrapf(err, "processing source options for %s", src.Handle)
			}
		}

		src.Options = options.DeleteNil(src.Options)
		return nil
	}); err != nil {
		return err
	}

	return config.Valid(cfg)
}
