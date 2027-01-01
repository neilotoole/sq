package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/env"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// fakeTruncDriver is an SQL driver whose Truncate records the source it
// receives. Its other methods panic via the embedded nil interface if ever
// reached.
type fakeTruncDriver struct {
	driver.SQLDriver
	gotSrc *source.Source
}

func (d *fakeTruncDriver) Truncate(_ context.Context, src *source.Source, _ string, _ bool) (int64, error) {
	d.gotSrc = src
	return 7, nil
}

// TestCmdTblTruncate_ResolvesSecrets checks that "sq tbl truncate" resolves
// the source's secret placeholders before it calls the driver's Truncate,
// which, unlike the other table commands, gets the source rather than a
// grip opened from the resolved source.
func TestCmdTblTruncate_ResolvesSecrets(t *testing.T) {
	const envar = "SQ_TEST_TBL_TRUNCATE_LOC"
	const resolvedLoc = "postgres://user:pass@host/db"
	t.Setenv(envar, resolvedLoc)

	reg := secret.NewRegistry()
	reg.Register("env", env.NewResolver())
	src := &source.Source{
		Handle: "@trunc", Location: location.Parse(drivertype.Pg, "${env:"+envar+"}"),
	}

	drvr := &fakeTruncDriver{}
	affected, err := truncateTable(context.Background(), reg, drvr, src, "actor")
	require.NoError(t, err)
	require.Equal(t, int64(7), affected)
	require.NotNil(t, drvr.gotSrc)
	require.Equal(t, resolvedLoc, drvr.gotSrc.Location.Reveal())
	require.True(t, drvr.gotSrc.Location.Resolved())
	require.Equal(t, "${env:"+envar+"}", src.Location.Reveal(), "the stored source is unchanged")
}

func TestNewTblCopyResult(t *testing.T) {
	t.Run("with data", func(t *testing.T) {
		got := newTblCopyResult("@s", "t", "t2", true, 2)
		require.Equal(t, "@s", got.Target)
		require.Equal(t, "t", got.FromTable)
		require.Equal(t, "t2", got.ToTable)
		require.True(t, got.DataCopied)
		require.NotNil(t, got.RowsAffected)
		require.Equal(t, int64(2), *got.RowsAffected)
	})

	t.Run("without data", func(t *testing.T) {
		got := newTblCopyResult("@s", "t", "t2", false, 0)
		require.False(t, got.DataCopied)
		require.Nil(t, got.RowsAffected)
	})

	t.Run("unsupported row count", func(t *testing.T) {
		got := newTblCopyResult("@s", "t", "t2", true, dialect.RowsAffectedUnsupported)
		require.True(t, got.DataCopied)
		require.Nil(t, got.RowsAffected)
	})
}

func TestNewTblTruncateResult(t *testing.T) {
	t.Run("with count", func(t *testing.T) {
		got := newTblTruncateResult("@s", "actor", 7)
		require.Equal(t, "@s", got.Target)
		require.Equal(t, "actor", got.Table)
		require.NotNil(t, got.RowsAffected)
		require.Equal(t, int64(7), *got.RowsAffected)
	})

	t.Run("zero count", func(t *testing.T) {
		got := newTblTruncateResult("@s", "actor", 0)
		require.NotNil(t, got.RowsAffected)
		require.Equal(t, int64(0), *got.RowsAffected)
	})

	t.Run("unsupported row count", func(t *testing.T) {
		got := newTblTruncateResult("@s", "actor", dialect.RowsAffectedUnsupported)
		require.Nil(t, got.RowsAffected)
	})
}

// fakeTblDriver is an SQL driver whose Truncate calls truncate. Its other
// methods, except DriverMetadata, panic via the embedded nil interface.
type fakeTblDriver struct {
	driver.SQLDriver
	truncate func(tbl string) (int64, error)
}

func (d *fakeTblDriver) DriverMetadata() driver.Metadata {
	return driver.Metadata{Type: drivertype.SQLite, IsSQL: true}
}

func (d *fakeTblDriver) Truncate(_ context.Context, _ *source.Source, tbl string, _ bool) (int64, error) {
	return d.truncate(tbl)
}

func fakeTblHandles(drvr driver.Driver, tbls ...string) []tblHandle {
	src := &source.Source{Handle: "@s", Location: location.Parse(drivertype.SQLite, "sqlite3:///s.db")}
	handles := make([]tblHandle, len(tbls))
	for i, tbl := range tbls {
		handles[i] = tblHandle{drvr: drvr, src: src, handle: src.Handle, tbl: tbl}
	}
	return handles
}

// TestTruncateTables_TextImmediate tests that text output reports each table
// before the next is truncated. Otherwise, killing sq while it waits on a
// later table would lose the report of those already truncated.
func TestTruncateTables_TextImmediate(t *testing.T) {
	buf := &bytes.Buffer{}
	var outputAtCall []string
	drvr := &fakeTblDriver{truncate: func(string) (int64, error) {
		outputAtCall = append(outputAtCall, buf.String())
		return 2, nil
	}}

	w := tablew.NewTblWriter(buf)
	err := truncateTables(t.Context(), secret.NewRegistry(), w, fakeTblHandles(drvr, "a", "b"))
	require.NoError(t, err)
	require.Equal(t, []string{"", "Truncated 2 rows from @s.a\n"}, outputAtCall)
	require.Equal(t, "Truncated 2 rows from @s.a\nTruncated 2 rows from @s.b\n", buf.String())
}

// TestTruncateTables_WriteError tests that after a failed write, such as to a
// closed stdout, truncateTables still truncates the remaining tables, and
// returns an error from truncating in preference to the write error. On
// Windows, that's the error the user sees. Elsewhere, a closed stdout ends the
// process as SIGPIPE would, with nothing printed: see brokenPipeEndsProcess.
func TestTruncateTables_WriteError(t *testing.T) {
	errTruncate := errors.New("no such table")
	stdoutClosed := &fs.PathError{Op: "write", Path: os.Stdout.Name(), Err: syscall.EPIPE}

	writers := map[string]func(io.Writer) output.TblWriter{
		"text": tablew.NewTblWriter,
		"json": func(out io.Writer) output.TblWriter { return jsonw.NewTblWriter(out, output.NewPrinting()) },
	}
	for name, newWriter := range writers {
		t.Run(name, func(t *testing.T) {
			var truncated []string
			drvr := &fakeTblDriver{truncate: func(tbl string) (int64, error) {
				if tbl == "missing" {
					return 0, errTruncate
				}
				truncated = append(truncated, tbl)
				return 2, nil
			}}

			w := newWriter(failWriter{stdoutClosed})
			err := truncateTables(t.Context(), secret.NewRegistry(), w, fakeTblHandles(drvr, "a", "b"))
			require.True(t, IsStdoutBrokenPipe(err))
			require.Equal(t, []string{"a", "b"}, truncated)

			w = newWriter(failWriter{stdoutClosed})
			err = truncateTables(t.Context(), secret.NewRegistry(), w, fakeTblHandles(drvr, "a", "missing"))
			require.ErrorIs(t, err, errTruncate)
			require.False(t, IsStdoutBrokenPipe(err), "PrintError would print nothing on Windows")
		})
	}
}

// failWriter is an io.Writer that always fails with err.
type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }
