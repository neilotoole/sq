package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/execz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/secret"
)

// initOutputFile handles --output, if it's set. It redirects ru.Stdout to the
// file, except for a command that handles --output itself. The file isn't
// replaced until the command has succeeded: see execute.
func initOutputFile(ctx context.Context, ru *run.Run) error {
	if !cmdFlagChanged(ru.Cmd, flag.FileOutput) || cmdRequiresPlainStdout(ru.Cmd) {
		return nil
	}

	fpath, _ := ru.Cmd.Flags().GetString(flag.FileOutput)
	fpath, err := filepath.Abs(fpath)
	if err != nil {
		return errz.Wrapf(err, "failed to get absolute path for --%s", flag.FileOutput)
	}

	if err = checkScriptNotOutput(ru, fpath); err != nil {
		return err
	}

	// Ensure the parent dir exists
	if err = os.MkdirAll(filepath.Dir(fpath), os.ModePerm); err != nil {
		return errz.Wrapf(err, "failed to make parent dir for --%s", flag.FileOutput)
	}

	if ru.OutputFile, err = openOutputFile(ctx, fpath); err != nil {
		return err
	}
	ru.Stdout = ru.OutputFile.File
	return nil
}

// openOutputFile opens the file at fpath, the value of --output. The caller must
// call commitOutputFile or Discard.
func openOutputFile(ctx context.Context, fpath string) (*ioz.OutputFile, error) {
	if dst, ok := ioz.ReplaceablePath(fpath); ok {
		if err := checkOutputNotDatabase(dst); err != nil {
			return nil, err
		}
	}
	out, err := ioz.NewOutputFile(ctx, fpath)
	return out, errz.Wrapf(err, "failed to open file specified by flag --%s", flag.FileOutput)
}

// commitOutputFile moves out to its destination.
func commitOutputFile(ctx context.Context, out *ioz.OutputFile) error {
	if dst := out.Path(); dst != "" {
		// Check again: the command itself can have created a database there, as
		// with --insert.
		if err := checkOutputNotDatabase(dst); err != nil {
			out.Discard()
			return err
		}
	}
	return errz.Wrap(out.Commit(ctx), "write output")
}

// checkOutputNotDatabase returns an error if fpath, the file that --output would
// replace, is a SQLite or DuckDB database. It goes by the file's content, so it
// doesn't matter whether the database is a source, or how it's specified.
func checkOutputNotDatabase(fpath string) error {
	f, err := os.Open(fpath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			// The file can be writable, but not readable.
			return nil
		}
		return errz.Err(err)
	}
	defer func() { _ = f.Close() }()

	header := make([]byte, 16)
	n, err := io.ReadFull(f, header)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return errz.Err(err)
	}
	header = header[:n]

	var name string
	switch {
	case bytes.HasPrefix(header, []byte("SQLite format 3\x00")):
		name = "SQLite"
	case len(header) >= 12 && string(header[8:12]) == "DUCK":
		// The first 8 bytes are a checksum.
		name = "DuckDB"
	default:
		return nil
	}
	return errz.Errorf("--%s is an existing %s database", flag.FileOutput, name)
}

// execDump executes the native dump command that newCmd returns for dumpFile, the
// value of --output, or empty string for stdout. An existing dumpFile is replaced
// only if the command succeeds. Without this, the tool would empty it first. What
// the tool writes to stderr is masked by scrub.
func execDump(ctx context.Context, dumpFile string, scrub *secret.Scrubber,
	newCmd func(dumpFile string) (*execz.Cmd, error),
) error {
	var out *ioz.OutputFile
	if dumpFile != "" {
		if _, ok := ioz.ReplaceablePath(dumpFile); ok {
			var err error
			if out, err = openOutputFile(ctx, dumpFile); err != nil {
				return err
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
	if err = execz.Exec(ctx, execCmd, scrub); err != nil || out == nil {
		return err
	}
	return commitOutputFile(ctx, out)
}
