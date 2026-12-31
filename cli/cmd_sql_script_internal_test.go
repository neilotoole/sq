package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCtxReader_Cancel verifies that canceling ctx ends a read that is waiting
// for input.
func TestCtxReader_Cancel(t *testing.T) {
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = pw.Close()
		_ = pr.Close()
	})
	_, err = pw.WriteString("abc")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &ctxReader{ctx: ctx, r: pr}
	buf := make([]byte, 10)
	n, err := r.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "abc", string(buf[:n]))

	time.AfterFunc(50*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		_, err := r.Read(buf)
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(30 * time.Second):
		t.Fatal("Read didn't return")
	}
}

func TestCtxReader(t *testing.T) {
	want := strings.Repeat("0123456789", 10000)
	require.NoError(t, iotest.TestReader(&ctxReader{ctx: t.Context(), r: strings.NewReader(want)}, []byte(want)))

	r := &ctxReader{ctx: t.Context(), r: io.MultiReader(strings.NewReader("a"), iotest.ErrReader(os.ErrPermission))}
	got, err := io.ReadAll(r)
	require.ErrorIs(t, err, os.ErrPermission)
	require.Equal(t, "a", string(got))
}

type humanTestError struct{ error }

func (humanTestError) HumanError() string { return "human" }

// TestHumanizeError_Script verifies that the user can tell how much of a failed
// or canceled script ran.
func TestHumanizeError_Script(t *testing.T) {
	testCases := []struct {
		name  string
		stmt  int
		cause error
		want  string
	}{
		{"canceled", 3, context.Canceled, "sql: x.sql:7: statement 3 interrupted (2 completed)"},
		{"canceled_first_stmt", 1, context.Canceled, "sql: x.sql:7: statement 1 interrupted (0 completed)"},
		{"canceled_before_stmts", 1, context.Canceled, "canceled"},
		{"canceled_between_stmts", 2, context.Canceled, "sql: x.sql: 1 statement completed: canceled"},
		{"human", 1, humanTestError{errors.New("raw")}, "sql: x.sql:7: statement 1 failed (0 completed): human"},
		{"other", 1, errors.New("raw"), "sql: x.sql:7: statement 1 failed (0 completed): raw"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			line := 7
			if tc.name == "canceled_between_stmts" || tc.name == "canceled_before_stmts" {
				line = 0
			}
			err := errz.Wrap(errz.Err(&libsq.ScriptError{Name: "x.sql", Line: line, Stmt: tc.stmt, Cause: tc.cause}), "sql")
			require.EqualError(t, humanizeError(err), tc.want)
		})
	}
}

// TestPeekActiveSrc_Script verifies that piped input doesn't hide the active
// source if it's a script.
func TestPeekActiveSrc_Script(t *testing.T) {
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	defer func() { require.NoError(t, pr.Close()) }()
	defer func() { require.NoError(t, pw.Close()) }()

	src := &source.Source{Handle: "@a", Location: location.Parse(drivertype.SQLite, "sqlite3://a.db")}
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	_, err = coll.SetActive(src.Handle, false)
	require.NoError(t, err)

	for fpath, want := range map[string]*source.Source{"-": src, "/dev/stdin": src, "x.sql": nil} {
		cmd := newSQLCmd()
		require.NoError(t, cmd.Flags().Set(flag.SQLScript, fpath))
		got := peekActiveSrc(&run.Run{Cmd: cmd, Stdin: pr, Config: &config.Config{Collection: coll}})
		require.Equal(t, want, got, fpath)
	}
}

func TestScriptSize(t *testing.T) {
	fpath := filepath.Join(tu.TempDir(t), "x.sql")
	require.NoError(t, os.WriteFile(fpath, []byte("SELECT 1;"), 0o600))
	f, err := os.Open(fpath)
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	require.Equal(t, int64(9), scriptSize(f))

	// What has already been read doesn't count, and the position is unchanged.
	_, err = f.Seek(4, io.SeekStart)
	require.NoError(t, err)
	require.Equal(t, int64(5), scriptSize(f))
	require.Equal(t, int64(5), scriptSize(f))

	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	defer func() { require.NoError(t, pr.Close()) }()
	defer func() { require.NoError(t, pw.Close()) }()
	require.Equal(t, int64(0), scriptSize(pr))
	require.Equal(t, int64(0), scriptSize(nil))
}

// noScripts is a SQL driver that can't run scripts. Every driver in sq can.
type noScripts struct{ driver.SQLDriver }

// Dialect implements driver.SQLDriver.
func (noScripts) Dialect() dialect.Dialect { return dialect.Dialect{Type: "nope"} }

// TestCheckScriptDialect tests a driver that doesn't implement driver.Scripter.
func TestCheckScriptDialect(t *testing.T) {
	require.EqualError(t, checkScriptDialect(noScripts{}), "sql: --script is not supported for nope")
}

func TestScriptDone(t *testing.T) {
	t.Parallel()
	errScript, errWrite := errors.New("script"), errors.New("write")
	outPath := filepath.Join(tu.TempDir(t), "out.xlsx")

	testCases := []struct {
		name      string
		outPath   string
		err       error
		wantErr   error
		wantWrite bool
	}{
		{name: "ok", wantErr: errWrite, wantWrite: true},
		{name: "ok_file", outPath: outPath, wantErr: errWrite, wantWrite: true},
		{name: "fails", err: errScript, wantErr: errScript, wantWrite: true},
		{name: "canceled", err: context.Canceled, wantErr: context.Canceled, wantWrite: true},
		{name: "fails_file", outPath: outPath, err: errScript, wantErr: errScript},
		// It's written to directly, as stdout is.
		{name: "fails_device", outPath: os.DevNull, err: errScript, wantErr: errScript, wantWrite: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gotWrite bool
			ru := &run.Run{Writers: &output.Writers{ScriptDone: func() error {
				gotWrite = true
				return errWrite
			}}}
			if tc.outPath != "" {
				var err error
				ru.OutputFile, err = ioz.NewOutputFile(t.Context(), tc.outPath)
				require.NoError(t, err)
				defer ru.OutputFile.Discard()
			}
			require.Equal(t, tc.wantErr, scriptDone(t.Context(), ru, tc.err))
			require.Equal(t, tc.wantWrite, gotWrite)
		})
	}
}
