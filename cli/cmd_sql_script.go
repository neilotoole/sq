package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// isStdinScript returns true if fpath, the value of --script, means stdin.
func isStdinScript(fpath string) bool {
	return fpath == "-" || fpath == "/dev/stdin"
}

// execSQLScript implements "sq sql --script".
func execSQLScript(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	fpath, _ := cmd.Flags().GetString(flag.SQLScript)
	switch {
	case len(args) > 0:
		return errz.Errorf("sql: --%s can't be used with a SQL argument", flag.SQLScript)
	case fpath == "":
		return errz.Errorf("sql: invalid --%s value: empty", flag.SQLScript)
	case cmdFlagChanged(cmd, flag.Insert):
		return errz.Errorf("sql: --%s can't be used with --%s", flag.SQLScript, flag.Insert)
	}

	name, script := "<stdin>", ru.Stdin
	if !isStdinScript(fpath) {
		var err error
		if script, err = openScript(ctx, fpath); err != nil {
			return errz.Wrap(err, "sql")
		}
		defer lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseFileReader, script)
		name = filepath.Base(fpath)
	}

	src, readOnly, err := resolveSQLSource(cmd)
	if err != nil {
		return err
	}

	mode := driver.ModeReadWrite
	if readOnly {
		mode = driver.ModeReadOnlyExplicit
	}
	if ru.Grips.IsSQLSource(src) {
		// Check this before opening src.
		var drvr driver.SQLDriver
		if drvr, err = ru.DriverRegistry.SQLDriverFor(src.Type()); err != nil {
			return err
		}
		if err = checkScriptDialect(drvr); err != nil {
			return err
		}
	} else {
		mode = driver.ModeReadOnlyExplicit
	}

	grip, err := ru.Grips.Open(ctx, src, mode)
	if err != nil {
		return err
	}
	if err = checkScriptDialect(grip.SQLDriver()); err != nil {
		return err
	}

	return runScript(ctx, ru, src, grip, mode, script, libsq.ScriptOpts{Name: name, Size: scriptSize(script)})
}

// runScript runs the script in r, and prints its results and a summary. Arg grip is that
// of src, opened with mode. The functions of opts aren't used.
func runScript(ctx context.Context, ru *run.Run, src *source.Source, grip driver.Grip, mode driver.AccessMode,
	r io.Reader, opts libsq.ScriptOpts,
) error {
	opts.CheckStmt = func(stmt string) error {
		err := checkDocumentSourceStmt(ru.Grips, src, stmt)
		if err == nil && mode == driver.ModeReadOnlyExplicit {
			err = checkReadOnlyEscape(grip, stmt)
		}
		return err
	}
	opts.NewRecordWriter = scriptRecordWriterFunc(ctx, ru)

	start := time.Now()
	res, err := libsq.ExecScript(ctx, grip, &ctxReader{ctx: ctx, r: r}, opts)
	err = scriptDone(ctx, ru, err)
	if err != nil {
		return errz.Wrap(err, "sql")
	}

	w := ru.Writers.StmtExec
	if res.Results > 0 {
		// Leave stdout to the records.
		w = ru.Writers.StmtExecErr
	}
	ru.DataWritten = true
	return w.ScriptExecuted(ctx, src, res.Stmts, res.Affected, time.Since(start))
}

// scriptRecordWriterFunc returns a func for libsq.ScriptOpts.NewRecordWriter.
func scriptRecordWriterFunc(ctx context.Context, ru *run.Run) func(n int) (libsq.RecordWriter, error) {
	return func(n int) (libsq.RecordWriter, error) {
		recw, err := ru.Writers.ScriptRecord(n)
		if err != nil {
			return nil, err
		}
		return output.NewRecordWriterAdapter(ctx, recw), nil
	}
}

// scriptDone calls output.Writers.ScriptDone, unless the output is discarded. Arg err is
// the error of the script, or of the statement, whose results were written. If it's not
// nil, scriptDone returns it.
func scriptDone(ctx context.Context, ru *run.Run, err error) error {
	if err == nil {
		return ru.Writers.ScriptDone()
	}
	if ru.OutputFile != nil && ru.OutputFile.Path() != "" {
		// The command fails, so nothing replaces the file. It can take a while to write a
		// large workbook, and after Ctrl-C there's little time until sq is stopped.
		return err
	}
	if doneErr := ru.Writers.ScriptDone(); doneErr != nil {
		lg.FromContext(ctx).Warn("Failed to write the results until the error", lga.Err, doneErr)
	}
	return err
}

// checkScriptNotOutput returns an error if "sq sql --script" would read its script
// from the file at outPath, the value of --output. Otherwise, the output would
// replace the script.
func checkScriptNotOutput(ru *run.Run, outPath string) error {
	if ru.Cmd.Name() != "sql" || !cmdFlagChanged(ru.Cmd, flag.SQLScript) {
		return nil
	}

	var script os.FileInfo
	var err error
	if fpath, _ := ru.Cmd.Flags().GetString(flag.SQLScript); !isStdinScript(fpath) {
		script, err = statScript(fpath)
	} else if ru.Stdin != nil {
		script, err = ru.Stdin.Stat()
	}
	if err != nil || script == nil || !script.Mode().IsRegular() {
		// The output can't replace the script. If the script can't be
		// read, execSQLScript returns the error.
		return nil //nolint:nilerr
	}

	// SameFile also sees through links.
	if out, err := os.Stat(outPath); err == nil && os.SameFile(script, out) {
		return errz.Errorf("sql: --%s is the same file as the script", flag.FileOutput)
	}
	return nil
}

// statScript is like os.Stat, but for a path such as /dev/fd/3 that refers to a
// regular file that's already open, it describes that file. On macOS, os.Stat
// returns something that isn't the same file.
func statScript(fpath string) (os.FileInfo, error) {
	fi, err := os.Stat(fpath)
	if err != nil || !fi.Mode().IsRegular() {
		return fi, err // Opening a named pipe could block.
	}
	f, err := os.Open(fpath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}

// openScript opens the file at fpath, which can also be a named pipe. Opening a
// pipe blocks until it has a writer, and can't be interrupted. If ctx is done
// first, openScript returns, and leaves behind the goroutine that opens it.
func openScript(ctx context.Context, fpath string) (*os.File, error) {
	type result struct {
		f   *os.File
		err error
	}
	opened := make(chan result)
	go func() {
		f, err := os.Open(fpath)
		select {
		case opened <- result{f: f, err: err}:
		case <-ctx.Done():
			if err == nil {
				_ = f.Close()
			}
		}
	}()

	var res result
	select {
	case <-ctx.Done():
		return nil, errz.Err(ctx.Err())
	case res = <-opened:
	}
	f, err := res.f, res.err
	if err != nil {
		return nil, errz.Err(err)
	}
	fi, err := f.Stat()
	if err == nil && fi.IsDir() {
		err = errz.Errorf("%s is a directory", fpath)
	}
	if err != nil {
		_ = f.Close()
		return nil, errz.Err(err)
	}
	return f, nil
}

// scriptSize returns the number of bytes left to read in f, or zero if that isn't
// known, as for a pipe.
func scriptSize(f *os.File) int64 {
	if f == nil {
		return 0
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	// Whatever opened stdin can have read some of it.
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0
	}
	return max(fi.Size()-pos, 0)
}

// checkScriptDialect returns an error if drvr can't run SQL scripts.
func checkScriptDialect(drvr driver.SQLDriver) error {
	if _, ok := drvr.(driver.Scripter); !ok {
		return errz.Errorf("sql: --%s is not supported for %s", flag.SQLScript, drvr.Dialect().Type)
	}
	return nil
}

// ctxReader reads from r until ctx is done. A read of a terminal or a named
// pipe can't always be interrupted, so Read doesn't wait for it: the goroutine
// that is reading r is left behind, until its read returns or sq exits.
type ctxReader struct {
	ctx context.Context
	r   io.Reader

	// pending receives the result of a read of r.
	pending chan ctxRead

	// data is what has been read from r, but not from the ctxReader. If err is
	// set, it follows data.
	data []byte
	err  error

	buf []byte
}

type ctxRead struct {
	err error
	n   int
}

// Read implements io.Reader.
func (r *ctxReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	if len(r.data) == 0 && r.err == nil {
		if r.buf == nil {
			r.buf = make([]byte, 64*1024)
			r.pending = make(chan ctxRead, 1)
		}
		go func() {
			n, err := r.r.Read(r.buf)
			r.pending <- ctxRead{n: n, err: err}
		}()

		select {
		case <-r.ctx.Done():
			r.err = errz.Err(r.ctx.Err())
			return 0, r.err
		case read := <-r.pending:
			r.data, r.err = r.buf[:read.n], read.err
		}
	}

	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, r.err
	}
	return n, nil
}
