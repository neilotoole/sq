package cli

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/execz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// initOutputFile handles --output, if it's set. It redirects ru.Stdout to the
// file, except for a command that handles --output itself. The file isn't
// replaced until the command has succeeded: see execute.
func initOutputFile(ctx context.Context, ru *run.Run) error {
	if !cmdFlagChanged(ru.Cmd, flag.FileOutput) {
		return nil
	}

	fpath, _ := ru.Cmd.Flags().GetString(flag.FileOutput)
	fpath, err := filepath.Abs(fpath)
	if err != nil {
		return errz.Wrapf(err, "failed to get absolute path for --%s", flag.FileOutput)
	}

	if err = checkOutputNotDatabase(ctx, ru, fpath); err != nil {
		return err
	}
	if cmdRequiresPlainStdout(ru.Cmd) {
		return nil
	}
	if err = checkScriptNotOutput(ru, fpath); err != nil {
		return err
	}

	// Ensure the parent dir exists
	if err = os.MkdirAll(filepath.Dir(fpath), os.ModePerm); err != nil {
		return errz.Wrapf(err, "failed to make parent dir for --%s", flag.FileOutput)
	}

	if ru.OutputFile, err = ioz.NewOutputFile(ctx, fpath); err != nil {
		return errz.Wrapf(err, "failed to open file specified by flag --%s", flag.FileOutput)
	}
	ru.Stdout = ru.OutputFile.File
	return nil
}

// checkOutputNotDatabase returns an error if outPath, the value of --output, is
// the database file of a SQLite or DuckDB source in the config, whether or not
// the command uses that source. Otherwise, the output would replace the database.
func checkOutputNotDatabase(ctx context.Context, ru *run.Run, outPath string) error {
	out, err := os.Stat(outPath)
	if err != nil || !out.Mode().IsRegular() {
		return nil //nolint:nilerr // There's no database to replace.
	}

	for _, src := range ru.Config.Collection.Sources() {
		if typ := src.Type(); typ != drivertype.SQLite && typ != drivertype.DuckDB {
			continue
		}
		resolved, err := driver.ResolveSourceSecrets(ctx, ru.SecretRegistry, src)
		if err != nil {
			// If the command uses src, opening it returns the error.
			lg.FromContext(ctx).Warn("Can't check if output is the source's database",
				lga.Src, src, lga.Err, err)
			continue
		}
		db, err := os.Stat(databaseFilePath(resolved))
		if err == nil && os.SameFile(db, out) { // SameFile also sees through links.
			return errz.Errorf("--%s is the database file of source %s", flag.FileOutput, src.Handle)
		}
	}
	return nil
}

// databaseFilePath returns the path of the database file of src, a SQLite or
// DuckDB source with a resolved location, or empty string if it has none.
func databaseFilePath(src *source.Source) string {
	if src.Type() == drivertype.DuckDB {
		fpath, _ := duckdb.PathFromLocation(src)
		return fpath
	}

	fpath, err := sqlite3.PathFromLocation(src)
	if err != nil {
		return ""
	}
	// SQLite also accepts a URI, as in "sqlite3://file:/path/to/sakila.db".
	if uriPath, ok := strings.CutPrefix(fpath, "file:"); ok {
		if fpath, err = url.PathUnescape(uriPath); err != nil {
			return ""
		}
		fpath = filepath.FromSlash(ioz.FilePathFromURI(filepath.ToSlash(fpath)))
	}
	return fpath
}

// execDump executes the native dump command that newCmd returns for dumpFile, the
// value of --output, or empty string for stdout. An existing dumpFile is replaced
// only if the command succeeds. Without this, the tool would empty it first.
func execDump(ctx context.Context, dumpFile string, newCmd func(dumpFile string) (*execz.Cmd, error)) error {
	var out *ioz.OutputFile
	if dumpFile != "" {
		if _, ok := ioz.ReplaceablePath(dumpFile); ok {
			var err error
			if out, err = ioz.NewOutputFile(ctx, dumpFile); err != nil {
				return errz.Wrapf(err, "failed to open file specified by flag --%s", flag.FileOutput)
			}
			defer out.Discard()
			dumpFile = out.File.Name()
		}
	}

	execCmd, err := newCmd(dumpFile)
	if err != nil {
		return err
	}
	lg.FromContext(ctx).Info("Executing external cmd", lga.Cmd, execCmd)
	if err = execz.Exec(ctx, execCmd); err != nil || out == nil {
		return err
	}
	return errz.Wrap(out.Commit(ctx), "write output")
}
