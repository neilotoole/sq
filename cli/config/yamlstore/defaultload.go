package yamlstore

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
)

// ConfigDir returns the config dir, and the origin of the config dir.
func ConfigDir(osArgs []string) (cfgDir string, origin config.Origin, err error) {
	var ok bool
	if cfgDir, ok, _ = getConfigDirFromFlag(osArgs); ok {
		origin = config.OriginFlag
	} else if cfgDir, ok = getConfigDirFromEnv(); ok {
		origin = config.OriginEnv
	} else {
		origin = config.OriginDefault
		if cfgDir, err = getDefaultConfigDir(); err != nil {
			return "", "", err
		}
	}

	return cfgDir, origin, nil
}

// Load loads sq config from the default location (~/.config/sq/sq.yml) or
// the location specified in envars or flags. It returns an error if the config
// dir is a regular file, as when --config has the path of sq.yml itself, or is
// below one.
func Load(ctx context.Context, osArgs []string, optsReg *options.Registry,
	upgrades UpgradeRegistry,
) (*config.Config, config.Store, error) {
	cfgDir, origin, err := ConfigDir(osArgs)
	if err != nil {
		return nil, nil, err
	}

	if err = checkConfigDir(cfgDir, origin); err != nil {
		return nil, nil, err
	}

	cfgPath := filepath.Join(cfgDir, "sq.yml")
	extDir := filepath.Join(cfgDir, "ext")
	cfgStore := &Store{
		Path:            cfgPath,
		PathOrigin:      origin,
		ExtPaths:        []string{extDir},
		UpgradeRegistry: upgrades,
		OptionsRegistry: optsReg,
	}

	if !cfgStore.Exists() {
		cfg := config.New()
		if schemaVers := upgrades.highestVersion(); schemaVers != "" {
			// Stamp the fresh config with the config schema version (the
			// highest registered upgrade version), not the build version.
			// config.version tracks the schema, and advances only when a
			// registered upgrade func transforms the config. Stamping the
			// build version here would inflate the version (and, for
			// prerelease builds such as v0.0.0-dev, would mark a
			// current-schema config as predating every upgrade).
			cfg.Version = schemaVers
		}
		return cfg, cfgStore, nil
	}

	// file does exist, let's try to load it
	cfg, err := cfgStore.Load(ctx)
	if err != nil {
		return nil, nil, err
	}

	if _, err = source.VerifyIntegrity(cfg.Collection); err != nil {
		return nil, nil, err
	}

	return cfg, cfgStore, nil
}

// getConfigDirFromFlag parses osArgs looking for flag.ConfigUsage.
// We need to do manual flag parsing because config is loaded before
// cobra is initialized.
func getConfigDirFromFlag(osArgs []string) (dir string, ok bool, err error) {
	fs := pflag.NewFlagSet("bootstrap", pflag.ContinueOnError)
	fs.ParseErrorsAllowlist.UnknownFlags = true
	fs.SetOutput(io.Discard)

	_ = fs.String(flag.Config, "", flag.ConfigUsage)
	// Unless -h is defined, pflag treats it as a request for help, and returns an
	// error. In sq, it's short for --header.
	_ = fs.BoolP(flag.Header, flag.HeaderShort, true, flag.HeaderUsage)
	if err = fs.Parse(osArgs); err != nil {
		return "", false, errz.Err(err)
	}

	if !fs.Changed(flag.Config) {
		return "", false, nil
	}

	if dir, err = fs.GetString(flag.Config); err != nil {
		return "", false, errz.Err(err)
	}

	if dir == "" {
		return "", false, nil
	}

	return dir, true, nil
}

// getDefaultConfigDir returns "~/.config/sq".
func getDefaultConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		// TODO: we should be able to run without the homedir... revisit this
		return "", errz.Wrap(err, "unable to get user home dir")
	}

	cfgDir := filepath.Join(home, ".config", "sq")
	return cfgDir, nil
}

// checkConfigDir returns an error if cfgDir is a regular file, or is below one.
// Without this check, sq.yml wouldn't be found there, and sq would use an empty
// config. It's fine if cfgDir doesn't exist: sq creates it when it saves config.
//
// A special file such as /dev/null isn't an error, because some users pass it to
// ask for an empty config.
func checkConfigDir(cfgDir string, origin config.Origin) error {
	// Store.Path is a clean path, so check the dir that it's in. For example,
	// os.Stat("sq.yml/") fails, but sq would look for "sq.yml/sq.yml".
	cfgDir = filepath.Clean(cfgDir)

	for fp := cfgDir; ; fp = filepath.Dir(fp) {
		fi, err := os.Stat(fp)
		switch {
		case err != nil:
			// It doesn't exist, or can't be accessed. Check its parent.
		case !fi.Mode().IsRegular():
			return nil
		case fp == cfgDir:
			return errz.Errorf("%s must be a directory, not a file: %s", configDirSetting(origin), cfgDir)
		default:
			return errz.Errorf("%s must be a directory: %s: %s is a file", configDirSetting(origin), cfgDir, fp)
		}

		if fp == filepath.Dir(fp) {
			return nil
		}
	}
}

// configDirSetting returns the name of the setting that specifies the config
// dir, for use in an error message. Arg origin is returned by ConfigDir.
func configDirSetting(origin config.Origin) string {
	switch origin {
	case config.OriginFlag:
		return "--" + flag.Config
	case config.OriginEnv:
		if os.Getenv(config.EnvarConfig) != "" {
			return config.EnvarConfig
		}
		return config.EnvarConfigDir
	case config.OriginDefault:
	}
	return "config path"
}

func getConfigDirFromEnv() (string, bool) {
	if cfgDir, ok := os.LookupEnv(config.EnvarConfig); ok && cfgDir != "" {
		return cfgDir, ok
	}

	// Legacy envar, will eventually remove.
	if cfgDir, ok := os.LookupEnv(config.EnvarConfigDir); ok && cfgDir != "" {
		return cfgDir, ok
	}

	return "", false
}
