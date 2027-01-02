package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

// scripts is a SQL driver that can run scripts.
type scripts struct {
	driver.SQLDriver
	support driver.ScriptSupport
}

// ScriptSupport implements driver.Scripter.
func (s scripts) ScriptSupport() driver.ScriptSupport { return s.support }

func TestSplitSQLArg(t *testing.T) {
	isPartial := func(stmt sqlsplit.Stmt) bool { return stmt.Text == "PARTIAL;" }
	for _, tc := range []struct {
		name  string
		rules *sqlsplit.Rules
		input string
		want  sqlArg // Without its stmt.
		text  string // That of stmt.
	}{
		{"one", sqlsplit.Postgres(), "SELECT 1;", sqlArg{}, "SELECT 1;"},
		{"several", sqlsplit.Postgres(), "SELECT 1; SELECT 2", sqlArg{several: true}, "SELECT 1;"},
		{"second_bad", sqlsplit.Postgres(), "SELECT 1; SELECT '", sqlArg{unsplit: true}, ""},
		{"third_bad", sqlsplit.Postgres(), "SELECT 1; SELECT 2; SELECT '", sqlArg{unsplit: true}, ""},
		{"open_comment", sqlsplit.SQLite(), "SELECT 1; /* a", sqlArg{unsplit: true}, ""},
		{"none", sqlsplit.Postgres(), " -- a", sqlArg{unsplit: true}, ""},
		// With the SQL mode NO_BACKSLASH_ESCAPES, this is valid.
		{"backslash", sqlsplit.MySQL(), `SELECT 'a\'`, sqlArg{unsplit: true}, ""},
		{"partial", sqlsplit.MySQL(), "PARTIAL; END", sqlArg{}, "PARTIAL; END"},
		{"partial_with_comment", sqlsplit.MySQL(), " /* a; */ PARTIAL; END;", sqlArg{}, " /* a; */ PARTIAL; END;"},
		// In MySQL, a nonbreaking space can be part of a name.
		{"partial_nbsp", sqlsplit.MySQL(), "PARTIAL; END t\u00a0", sqlArg{}, "PARTIAL; END t\u00a0"},
		{"partial_second", sqlsplit.MySQL(), "SELECT 1; PARTIAL; END", sqlArg{several: true, unsplit: true}, ""},
		{"copy", sqlsplit.Postgres(), "COPY t FROM STDIN;\n1\n2\n\\.\n", sqlArg{}, "COPY t FROM STDIN;"},
		{
			"copy_several", sqlsplit.Postgres(), "COPY t FROM STDIN;\n1\n\\.\nSELECT 1",
			sqlArg{several: true},
			"COPY t FROM STDIN;",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitSQLArg(scripts{support: driver.ScriptSupport{Rules: tc.rules, IsPartial: isPartial}}, tc.input)
			require.NoError(t, err)
			require.Equal(t, tc.text, got.stmt.Text)
			require.Equal(t, tc.want.several, got.several)
			require.Equal(t, tc.want.unsplit, got.unsplit)
			if strings.HasPrefix(tc.name, "partial") {
				require.Empty(t, got.stmt.Lead, "it's in the text, and must not be sent twice")
			}
			if tc.name == "copy" {
				data, err := io.ReadAll(got.stmt.CopyData)
				require.NoError(t, err)
				require.Equal(t, "1\n2\n", string(data))
			}
		})
	}

	for _, tc := range []struct {
		rules *sqlsplit.Rules
		input string
		want  string
	}{
		{sqlsplit.ClickHouse(), "INSERT INTO t VALUES", "INSERT has no data"},
		{sqlsplit.ClickHouse(), "SELECT 1; INSERT INTO t VALUES", "INSERT has no data"},
		{sqlsplit.ClickHouse(), "INSERT INTO t FROM INFILE 'a' FORMAT CSV", "INSERT ... FROM INFILE is not supported"},
		{sqlsplit.ClickHouse(), "INSERT INTO t SELECT * FROM input('a Int8')", "INSERT with input() is not supported"},
		{sqlsplit.Postgres(), "COPY t FROM STDIN", "unterminated COPY data"},
		{sqlsplit.Postgres(), "COPY t FROM STDIN;\n1\n", "unterminated COPY data"},
		{sqlsplit.Postgres(), "COPY t FROM STDIN; SELECT 1", "text between a COPY statement and its data"},
	} {
		_, err := splitSQLArg(scripts{support: driver.ScriptSupport{Rules: tc.rules}}, tc.input)
		require.EqualError(t, err, tc.want, tc.input)
	}

	got, err := splitSQLArg(noScripts{}, "SELECT 1; SELECT 2")
	require.NoError(t, err)
	require.True(t, got.unsplit)
}

func TestCheckInsertOneStmt(t *testing.T) {
	const several = "sql: --insert can't be used with several statements"
	drvr := scripts{support: driver.ScriptSupport{
		Rules:     sqlsplit.MySQL(),
		IsPartial: func(stmt sqlsplit.Stmt) bool { return stmt.Text == "PARTIAL;" },
		Classify: func(stmt sqlsplit.Stmt) (class driver.StmtClass, err error) {
			switch stmt.Verb {
			case "GET":
				err = sqlsplit.NewClientDataError("GET is not supported")
			case "RETURN":
				err = errors.New("not in a script")
			}
			return class, err
		},
	}}
	for input, want := range map[string]string{
		"SELECT 1;":              "",
		"PARTIAL; END":           "",
		"SELECT 'a":              "",
		"RETURN":                 "",
		"GET 'a'":                "sql: GET is not supported",
		"SELECT 1; SELECT 2":     several,
		"SELECT 1; PARTIAL; END": several,
	} {
		err := checkInsertOneStmt(drvr, input)
		if want == "" {
			require.NoError(t, err, input)
			continue
		}
		require.EqualError(t, err, want, input)
	}

	drvr = scripts{support: driver.ScriptSupport{Rules: sqlsplit.Postgres()}}
	require.EqualError(t, checkInsertOneStmt(drvr, "COPY t FROM STDIN"), "sql: unterminated COPY data")
	require.NoError(t, checkInsertOneStmt(noScripts{}, "SELECT 1; SELECT 2"))
}

// writeDetector is a SQL driver for which a query that starts with DELETE writes.
type writeDetector struct{ driver.SQLDriver }

// QueryMayWrite implements driver.QueryWriteDetector.
func (writeDetector) QueryMayWrite(query string, _ bool) bool {
	return strings.HasPrefix(query, "DELETE")
}

// detectorGrip is a grip whose driver is a writeDetector.
type detectorGrip struct{ driver.Grip }

// SQLDriver implements driver.Grip.
func (detectorGrip) SQLDriver() driver.SQLDriver { return writeDetector{} }

func TestCanceledInsertErr(t *testing.T) {
	const (
		sel, del   = "SELECT a FROM s", "DELETE FROM s RETURNING a"
		maybeSaved = "canceled: the write may have been saved"
	)
	canceled := errz.Err(context.Canceled)
	canceledWrite := driver.NewCanceledWriteError(context.Canceled)
	partial := func(written int64) error {
		return errz.Err(&libsq.PartialWriteError{Cause: context.Canceled, Table: "t", Written: written})
	}

	testCases := []struct {
		name          string
		query         string
		queryErr, err error
		want          string
	}{
		{"select", sel, nil, canceled, "canceled"},
		{"select_partial", sel, nil, partial(5), "insert @d.t failed: insert into t: 5 rows written: context canceled"},
		{"completed", del, nil, canceled, maybeSaved},
		{"completed_none_written", del, nil, partial(0), maybeSaved},
		{
			"completed_partial", del, nil, partial(5),
			"insert @d.t failed: insert into t: 5 rows written; the source may have changed too: context canceled",
		},
		{"query_canceled", del, canceledWrite, canceledWrite, maybeSaved},
		{
			"query_canceled_partial", del, canceledWrite, partial(5),
			"insert @d.t failed: insert into t: 5 rows written; the source may have changed too: context canceled",
		},
		{"query_undone", del, canceled, canceled, "canceled"},
		{
			"query_undone_partial", del, canceled, partial(5),
			"insert @d.t failed: insert into t: 5 rows written: context canceled",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := canceledInsertErr(detectorGrip{}, tc.query, tc.queryErr, tc.err)
			require.ErrorIs(t, err, context.Canceled)
			require.EqualError(t, humanizeError(errz.Wrap(err, "insert @d.t failed")), tc.want)
		})
	}

	// It isn't about an error other than the cancellation.
	err := errz.New("disk full")
	require.Same(t, err, canceledInsertErr(detectorGrip{}, del, nil, err))
}
