package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// e2eErrorDetail and friends mirror the relevant subset of sq's JSON error
// wire form for the end-to-end test below.
type e2eErrorDetail struct {
	Error      string         `json:"error"`
	ParseError *e2eParseError `json:"parse_error"`
}

type e2eParseError struct {
	Issues []e2eParseIssue `json:"issues"`
}

type e2eParseIssue struct {
	Line int    `json:"line"`
	Col  int    `json:"col"`
	Msg  string `json:"msg"`
}

// TestPrintError_ParseError_EndToEnd runs a malformed SLQ query through the
// real CLI and asserts the rich, position-highlighted error reaches stderr
// in text mode, and the structured parse_error reaches --json output. This
// guards the full chain (query -> ast.Parse -> error propagation -> writer)
// that the other tests, which hand-build a ParseError, do not exercise.
func TestPrintError_ParseError_EndToEnd(t *testing.T) {
	const badQuery = ".actor | this_is_invalid(.first_name)"

	t.Run("text", func(t *testing.T) {
		th := testh.New(t)
		tr := testrun.New(th.Context, t, nil)
		require.Error(t, tr.Exec("slq", badQuery))
		got := tr.ErrOut.String()
		require.Contains(t, got, "syntax error at line 1, col 10: unexpected 'this_is_invalid'")
		require.Contains(t, got, "~~~", "expected the caret line in the rich render")
	})

	t.Run("json", func(t *testing.T) {
		// Error output format is controlled by error.format, independent of
		// the record-output --json/--format flag.
		th := testh.New(t)
		tr := testrun.New(th.Context, t, nil)
		require.Error(t, tr.Exec("slq", "--error.format=json", badQuery))

		var got e2eErrorDetail
		require.NoError(t, json.Unmarshal(tr.ErrOut.Bytes(), &got))
		require.NotNil(t, got.ParseError, "parse_error must be present in --json error output")
		require.NotEmpty(t, got.ParseError.Issues)
		require.Equal(t, 1, got.ParseError.Issues[0].Line, "JSON line is 1-based")
		require.Equal(t, 10, got.ParseError.Issues[0].Col,
			"JSON col is 1-based, matching the text output's 'col 10'")
		require.Contains(t, got.ParseError.Issues[0].Msg, "unexpected 'this_is_invalid'")
	})
}

func TestPrintError_ArgumentValidation(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	for _, tc := range []struct {
		name   string
		config string
		args   []string
		json   bool
	}{
		{"flag", "text", []string{"src", "bad", "--error.format", "json"}, true},
		{"config", "json", []string{"src", "bad"}, true},
		{"override", "json", []string{"--error.format=text", "src", "bad"}, false},
		{"stdout only", "text", []string{"src", "bad", "--json"}, false},
		{"positional", "text", []string{"src", "--", "--error.format=json"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush()
			tr.Run.Config.Options[cli.OptErrorFormat.Key()] = tc.config
			require.ErrorContains(t, tr.Exec(tc.args...), "invalid handle")
			require.Empty(t, tr.Out.String())
			if tc.json {
				var detail e2eErrorDetail
				require.NoError(t, json.Unmarshal(tr.ErrOut.Bytes(), &detail))
				require.Contains(t, detail.Error, "invalid handle")
			} else {
				require.Contains(t, tr.ErrOut.String(), "sq: invalid handle")
			}
		})
	}
}

// TestPrintError_ParseError_Bootstrap covers PrintError's bootstrap fallback
// (ru.Writers == nil), where a *ast.ParseError is rendered directly instead
// of via the run's error writer.
func TestPrintError_ParseError_Bootstrap(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.Run.Writers = nil // force the bootstrap fallback path

	pe := &ast.ParseError{
		Input: ".actor | this_is_invalid",
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   9,
				Span:  &ast.Span{Start: 9, Stop: 23},
				Token: "this_is_invalid",
				Msg:   "unexpected 'this_is_invalid'",
			},
		},
	}

	cli.PrintError(th.Context, tr.Run, errz.Err(pe))

	got := tr.ErrOut.String()
	require.Contains(t, got, "syntax error at line 1, col 10: unexpected 'this_is_invalid'")
	require.Contains(t, got, "~~~", "bootstrap path should still render the caret")
}

// TestPrintError_GenericError_Bootstrap asserts that a non-parse error in the
// bootstrap fallback also reaches errOut (not os.Stderr directly), so all
// three bootstrap branches (JSON, parse error, generic) write consistently.
func TestPrintError_GenericError_Bootstrap(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	tr.Run.Writers = nil // force the bootstrap fallback path

	cli.PrintError(th.Context, tr.Run, errz.New("something broke"))

	require.Contains(t, tr.ErrOut.String(), "sq: something broke",
		"generic bootstrap error must reach errOut, consistent with the parse-error path")
}

// humanReadableError is a test double implementing errz.HumanReadable.
type humanReadableError struct{ human, full string }

func (e *humanReadableError) Error() string      { return e.full }
func (e *humanReadableError) HumanError() string { return e.human }

func TestHumanizeError_HumanReadable(t *testing.T) {
	inner := &humanReadableError{
		human: "short and friendly (see docs).",
		full:  "long diagnostic dump: tried all peers unsuccessfully...",
	}
	err := errz.Wrap(errz.Err(inner), "failed to read @rq source metadata")

	got := cli.HumanizeError(err)
	require.Equal(t, inner.human, got.Error(),
		"a HumanReadable in the chain must replace the full rendered chain")

	// Plain errors pass through with message intact.
	plain := errz.New("ordinary failure")
	require.Equal(t, "ordinary failure", cli.HumanizeError(plain).Error())
}

// TestPrintError_HumanReadable_EndToEnd covers the full path from
// PrintError through the run's error writer: a HumanReadable error in
// the chain must yield the concise human form on stderr, not the full
// diagnostic chain.
func TestPrintError_HumanReadable_EndToEnd(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	// Run a trivial command so the run's writers are initialized.
	require.NoError(t, tr.Exec("ls"))

	inner := &humanReadableError{
		human: "@x: short human form",
		full:  "long diagnostic dump: tried all peers unsuccessfully",
	}
	err := errz.Wrap(errz.Err(inner), "failed to read @x source metadata")
	cli.PrintError(th.Context, tr.Run, err)

	got := tr.ErrOut.String()
	require.Contains(t, got, "short human form")
	require.NotContains(t, got, "long diagnostic dump",
		"text output must print the human form, not the full chain")
	require.NotContains(t, got, "failed to read @x source metadata",
		"humanization replaces the outer operation context too")
}

// TestHumanizeError_ContextPrecedence pins that cancellation/timeout
// messages win over a HumanReadable in the same chain: the user's own
// interruption must not be reported as a confident domain diagnosis.
func TestHumanizeError_ContextPrecedence(t *testing.T) {
	err := errz.WithHuman(errz.Err(context.Canceled), "@x: confident domain diagnosis")
	require.Equal(t, "canceled", cli.HumanizeError(err).Error())
}

// TestHumanizeError_CanceledWrite verifies that a canceled statement doesn't print
// as merely canceled if its changes may have been saved. In a script, and for an
// --insert, the message already says what was done.
func TestHumanizeError_CanceledWrite(t *testing.T) {
	err := driver.NewCanceledWriteError(errz.Err(context.Canceled))
	require.ErrorIs(t, err, context.Canceled)
	require.EqualError(t, err, "context canceled")
	require.EqualError(t, cli.HumanizeError(errz.Wrap(err, "failed tbl copy @a.b --> @a.c")),
		"canceled: the write may have been saved")

	require.EqualError(t, cli.HumanizeError(&libsq.ScriptError{Cause: err, Name: "x.sql", Line: 7, Stmt: 3}),
		"sql: x.sql:7: statement 3 interrupted (2 completed)")
	require.EqualError(t, cli.HumanizeError(&libsq.PartialWriteError{Cause: err, Table: "t", Unconfirmed: 2}),
		"insert into t: 0 rows written; 2 rows in an unconfirmed batch: context canceled")
}

func TestIsStdoutBrokenPipe(t *testing.T) {
	stdoutEPIPE := &fs.PathError{Op: "write", Path: os.Stdout.Name(), Err: syscall.EPIPE}

	testCases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "stdout_epipe", err: stdoutEPIPE, want: true},
		{name: "stdout_epipe_wrapped", err: errz.Wrap(stdoutEPIPE, "write output"), want: true},
		{
			name: "stdout_other_errno",
			err:  &fs.PathError{Op: "write", Path: os.Stdout.Name(), Err: syscall.ENOSPC},
			want: false,
		},
		{
			name: "stdout_read",
			err:  &fs.PathError{Op: "read", Path: os.Stdout.Name(), Err: syscall.EPIPE},
			want: false,
		},
		{
			name: "other_file_epipe",
			err:  &fs.PathError{Op: "write", Path: "/tmp/fifo", Err: syscall.EPIPE},
			want: false,
		},
		{
			name: "socket_epipe",
			err:  &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)},
			want: false,
		},
		{name: "plain_epipe", err: syscall.EPIPE, want: false},
		{
			// The EPIPE must be the stdout write's own error.
			name: "joined_stdout_enospc_socket_epipe",
			err: errors.Join(
				&fs.PathError{Op: "write", Path: os.Stdout.Name(), Err: syscall.ENOSPC},
				&net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)},
			),
			want: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, cli.IsStdoutBrokenPipe(tc.err))
		})
	}
}

// failWriter fails every write with err.
type failWriter struct {
	err error
}

func (w failWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestDiscoveryErrors(t *testing.T) {
	t.Run("diff", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := cli.Execute(t.Context(), nil, nil, &stdout, &stderr, []string{"diff", "@a", "@b", "--jsonschema"})
		require.ErrorContains(t, err, "unknown flag")
		require.Equal(t, 2, errz.ExitCode(err))
		require.Empty(t, stdout.String())
	})

	t.Run("invalid_error_format", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := cli.Execute(t.Context(), nil, nil, &stdout, &stderr, []string{"help", "--json", "--error.format=invalid"})
		require.Error(t, err)
		require.Empty(t, stdout.String())
		require.NotEmpty(t, stderr.String())
	})

	for _, args := range [][]string{
		{"help", "--format", "text"},
		{"inspect", "--jsonschema", "--help"},
		{"jsonschema"},
		{"help", "--json"},
		{"inspect", "--jsonschema"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, failWriter{err: syscall.ENOSPC}, &stderr, args)
			require.ErrorIs(t, err, syscall.ENOSPC)
			require.NotEmpty(t, stderr.String())

			stderr.Reset()
			pipe := &fs.PathError{Op: "write", Path: os.Stdout.Name(), Err: syscall.EPIPE}
			err = cli.Execute(t.Context(), nil, nil, failWriter{err: pipe}, &stderr, args)
			require.True(t, cli.IsStdoutBrokenPipe(err))
			require.Empty(t, stderr.String())
		})
	}
}

func TestArgumentErrorStack(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil).Hush()
	require.Error(t, tr.Exec("src", "bad", "-EM"))
	require.Contains(t, tr.ErrOut.String(), ".go:")
}

// TestExecute_droppedOutputWriteError verifies that a failed write to stdout
// fails the command, even when the output writer ignores the error, as the
// text writer does.
func TestExecute_droppedOutputWriteError(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Duck)

	wantErr := errors.New("write failed")
	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	tr.Run.Stdout = failWriter{err: wantErr}
	err := tr.Exec("--text", ".actor")
	require.ErrorIs(t, err, wantErr)
}

// TestExecute_completionErrorPrintedOnce verifies that an error from cobra's
// built-in completion command is printed once, by sq, and not also by cobra
// with its "Error:" prefix.
func TestExecute_completionErrorPrintedOnce(t *testing.T) {
	tr := testrun.New(context.Background(), t, nil).Hush()
	err := tr.Exec("completion", "bash", "extra")
	require.Error(t, err)
	require.NotContains(t, tr.ErrOut.String(), "Error:")
	require.Equal(t, 1, strings.Count(tr.ErrOut.String(), `unknown command "extra"`), tr.ErrOut.String())
}

// TestHumanizeError_CanceledPartialWrite verifies that a canceled --insert
// that wrote rows, or may have, keeps the partial-write message, and any
// source error alongside it, while a cancel that wrote nothing still prints
// as "canceled".
func TestHumanizeError_CanceledPartialWrite(t *testing.T) {
	partial := func(written, unconfirmed int64, created bool) error {
		return errz.Err(&libsq.PartialWriteError{
			Cause:          errz.Err(context.Canceled),
			Table:          "actor",
			Written:        written,
			Unconfirmed:    unconfirmed,
			MayHaveCreated: created,
		})
	}
	wrap := func(err error) error { return errz.Wrap(err, "insert @dbx.actor failed") }
	srcErr := errz.New("query failed: division by zero")
	humanSrcErr := errz.WithHuman(errz.New("tried all peers unsuccessfully: dial tcp: refused"),
		"@rq: no node answered (see docs)")

	testCases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "rows_written",
			err:  wrap(partial(3, 0, false)),
			want: "insert @dbx.actor failed: insert into actor: 3 rows written: context canceled",
		},
		{
			name: "unconfirmed_batch",
			err:  wrap(partial(0, 2, false)),
			want: "insert @dbx.actor failed: insert into actor: 0 rows written; " +
				"2 rows in an unconfirmed batch: context canceled",
		},
		{
			name: "may_have_created",
			err:  wrap(partial(0, 0, true)),
			want: "insert @dbx.actor failed: insert into actor: 0 rows written; " +
				"the table may have been created by this command: context canceled",
		},
		{
			name: "source_error_kept",
			err:  wrap(errz.Combine(srcErr, partial(0, 0, false))),
			want: "insert @dbx.actor failed: query failed: division by zero; " +
				"insert into actor: 0 rows written: context canceled",
		},
		{
			// A human-readable source error used to replace the whole
			// message, row counts included (#1858).
			name: "human_source_error_keeps_counts",
			err:  wrap(errz.Combine(humanSrcErr, partial(3, 0, false))),
			want: "insert into actor: 3 rows written: @rq: no node answered (see docs)",
		},
		{
			name: "human_source_error_keeps_unconfirmed_batch",
			err:  wrap(errz.Combine(humanSrcErr, partial(0, 2, false))),
			want: "insert into actor: 0 rows written; 2 rows in an unconfirmed batch: " +
				"@rq: no node answered (see docs)",
		},
		{
			name: "nothing_written",
			err:  wrap(partial(0, 0, false)),
			want: "canceled",
		},
		{
			// A plain cancel still prints as "canceled", whatever else
			// the chain holds.
			name: "human_source_error_plain_cancel",
			err:  wrap(errz.Combine(humanSrcErr, errz.Err(context.Canceled))),
			want: "canceled",
		},
		{
			name: "plain_cancel",
			err:  wrap(errz.Err(context.Canceled)),
			want: "canceled",
		},
		{
			name: "source_error_plain_cancel",
			err:  wrap(errz.Combine(srcErr, errz.Err(context.Canceled))),
			want: "canceled",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, cli.HumanizeError(tc.err).Error())
		})
	}
}

// TestHumanizeError_PartialWriteHumanCause verifies that a failed --insert
// that wasn't canceled keeps the report of what it wrote when its cause has a
// human-readable message, which used to replace the report. See #2168.
func TestHumanizeError_PartialWriteHumanCause(t *testing.T) {
	const human = "@rq: no node answered (see docs)"
	cause := errz.WithHuman(errz.New("tried all peers unsuccessfully: dial tcp: refused"), human)

	testCases := []struct {
		name string
		pwe  libsq.PartialWriteError
		want string
	}{
		{
			name: "rows_written",
			pwe:  libsq.PartialWriteError{Written: 3, Unconfirmed: 2},
			want: "insert into actor: 3 rows written; 2 rows in an unconfirmed batch: " + human,
		},
		{
			name: "may_have_created",
			pwe:  libsq.PartialWriteError{MayHaveCreated: true},
			want: "insert into actor: 0 rows written; " +
				"the table may have been created by this command: " + human,
		},
		{
			name: "nothing_written",
			want: "insert into actor: 0 rows written: " + human,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.pwe.Table = "actor"
			tc.pwe.Cause = cause
			err := errz.Wrap(errz.Err(&tc.pwe), "insert @rq.actor failed")
			require.Equal(t, tc.want, cli.HumanizeError(err).Error())
		})
	}
}
