package diff_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestDiff_SkipRowCounts verifies that a diff counts rows only if it compares the
// counts. The sources have a view that can't be counted, because its query fails
// when it's run.
func TestDiff_SkipRowCounts(t *testing.T) {
	th := testh.New(t)
	newSource := func(handle, tblCol string) source.Source {
		return newSQLiteSource(t, th, handle,
			"CREATE TABLE tbl (v INTEGER, "+tblCol+" TEXT)",
			"INSERT INTO tbl VALUES (1, 'a')",
			"CREATE VIEW vw AS SELECT v FROM tbl WHERE v = abs(-9223372036854775807 - 1)")
	}
	srcA, srcB := newSource("@nocount_a", "a"), newSource("@nocount_b", "b")

	run := func(args ...string) (string, error) {
		tr := testrun.New(th.Context, t, nil).Hush().Add(srcA, srcB)
		err := tr.Exec(append([]string{"diff"}, args...)...)
		return tr.Out.String(), err
	}

	out, err := run("--schema", "@nocount_a", "@nocount_b")
	require.Equal(t, 1, errz.ExitCode(err), "%v", err)
	require.Contains(t, out, "sq diff @nocount_a.tbl @nocount_b.tbl\n")
	require.NotContains(t, out, "@nocount_a.vw")
	require.NotContains(t, out, "row_count")

	_, err = run("--schema", "@nocount_a.vw", "@nocount_b.vw")
	require.NoError(t, err)

	out, err = run("--overview", "-U20", "@nocount_a", "@nocount_b")
	require.Equal(t, 1, errz.ExitCode(err), "%v", err)
	require.Contains(t, out, "\n view_count: 1\n")

	_, err = run("--counts", "@nocount_a", "@nocount_b")
	require.Equal(t, 2, errz.ExitCode(err), "%v", err)
	require.ErrorContains(t, err, "row count is unknown for 2 tables: @nocount_a.vw, @nocount_b.vw")

	// The view has an error only if sq tried to count its rows. Compare it with a
	// different table, so that the output shows the error.
	const wantErr = "-error: integer overflow\n"
	out, err = run("--schema", "@nocount_a.vw", "@nocount_b.tbl")
	require.Equal(t, 1, errz.ExitCode(err), "%v", err)
	require.NotContains(t, out, wantErr)
	for _, args := range [][]string{
		{"@nocount_a.vw", "@nocount_b.tbl"},
		{"--schema", "--counts", "@nocount_a.vw", "@nocount_b.tbl"},
	} {
		out, err = run(args...)
		require.Equal(t, 1, errz.ExitCode(err), "%v: %v", args, err)
		require.Contains(t, out, wantErr, args)
	}
}

// TestDiff_CountOnce verifies that a diff counts each table once if it compares
// the counts, and otherwise not at all. Each
// source has a view whose query takes a number from a sequence each time that
// it's run.
func TestDiff_CountOnce(t *testing.T) {
	th := testh.New(t)
	base := th.Source(sakila.Pg)

	var srcs []*source.Source
	for i := range 2 {
		schma := stringz.UniqTableName(fmt.Sprintf("diff_count_once_%d", i))
		th.ExecSQL(base, "CREATE SCHEMA "+schma)
		t.Cleanup(func() { th.ExecSQL(base, "DROP SCHEMA "+schma+" CASCADE") })
		th.ExecSQL(base, "CREATE SEQUENCE "+schma+".seq")
		th.ExecSQL(base, fmt.Sprintf("CREATE VIEW %[1]s.vw AS SELECT 1 AS id WHERE nextval('%[1]s.seq') > 0", schma))

		src := base.Clone()
		src.Handle = fmt.Sprintf("@once%d", i)
		src.Schema = schma
		srcs = append(srcs, src)
	}

	testCases := []struct {
		args string
		want int64 // The number of times that each source's view is run. The data diff runs it once.
	}{
		{args: "@once0 @once1", want: 1},
		{args: "@once0.vw @once1.vw", want: 1},
		{args: "--counts @once0 @once1", want: 1},
		{args: "--overview --schema --counts @once0 @once1", want: 1},
		{args: "--schema @once0 @once1", want: 0},
		{args: "--schema @once0.vw @once1.vw", want: 0},
		{args: "--overview @once0 @once1", want: 0},
		{args: "--data @once0 @once1", want: 1},
		{args: "--data @once0.vw @once1.vw", want: 1},
		{args: "--schema --data @once0 @once1", want: 1},
		{args: "--schema --data @once0.vw @once1.vw", want: 1},
		{args: "--counts --data @once0 @once1", want: 2},
	}

	db := th.OpenDB(base)
	next := func(src *source.Source) (n int64) {
		require.NoError(t, db.QueryRowContext(th.Context, "SELECT nextval('"+src.Schema+".seq')").Scan(&n))
		return n
	}

	for _, tc := range testCases {
		t.Run(tc.args, func(t *testing.T) {
			before := []int64{next(srcs[0]), next(srcs[1])}
			tr := testrun.New(th.Context, t, nil).Hush().Add(*srcs[0], *srcs[1])
			err := tr.Exec(append([]string{"diff"}, strings.Fields(tc.args)...)...)
			require.Less(t, errz.ExitCode(err), 2, "%v", err)
			for i, src := range srcs {
				require.Equal(t, tc.want, next(src)-before[i]-1, src.Handle)
			}
		})
	}
}

// TestDiff_Postgres_ForeignTable_Unavailable verifies that a foreign table that
// can't be read doesn't stop a diff that needs only the table's definition.
func TestDiff_Postgres_ForeignTable_Unavailable(t *testing.T) {
	th := testh.New(t)
	base := th.Source(sakila.Pg)

	th.CreateFileFDW(base)

	var srcs []*source.Source
	for i, cols := range []string{"id INT", "id INT, name TEXT"} {
		schma := stringz.UniqTableName(fmt.Sprintf("diff_foreign_%d", i))
		server := stringz.UniqTableName(fmt.Sprintf("diff_foreign_server_%d", i))
		th.ExecSQL(base, "CREATE SCHEMA "+schma)
		t.Cleanup(func() { th.ExecSQL(base, "DROP SCHEMA "+schma+" CASCADE") })
		th.ExecSQL(base, "CREATE SERVER "+server+" FOREIGN DATA WRAPPER file_fdw")
		t.Cleanup(func() { th.ExecSQL(base, "DROP SERVER "+server+" CASCADE") })
		th.ExecSQL(base, fmt.Sprintf(
			"CREATE FOREIGN TABLE %s.far (%s) SERVER %s OPTIONS (filename '/no/such/file.csv')", schma, cols, server,
		))
		th.ExecSQL(base, "CREATE TABLE "+schma+".near (id INT)")

		src := base.Clone()
		src.Handle = fmt.Sprintf("@foreign%d", i)
		src.Schema = schma
		srcs = append(srcs, src)
	}

	run := func(args ...string) (string, error) {
		tr := testrun.New(th.Context, t, nil).Hush().Add(*srcs[0], *srcs[1])
		err := tr.Exec(append([]string{"diff"}, args...)...)
		return tr.Out.String(), err
	}

	out, err := run("--schema", "@foreign0", "@foreign1", "-U0")
	require.Equal(t, 1, errz.ExitCode(err), "%v", err)
	require.Contains(t, out, "sq diff @foreign0.far @foreign1.far\n")
	require.Contains(t, out, "\n-column_count: 1\n")
	require.Contains(t, out, "\n+column_count: 2\n")

	out, err = run("--overview", "-U20", "@foreign0", "@foreign1")
	require.Equal(t, 1, errz.ExitCode(err), "%v", err)
	require.Contains(t, out, "\n table_count: 2\n")

	_, err = run("@foreign0", "@foreign1")
	require.Equal(t, 2, errz.ExitCode(err))
	require.ErrorContains(t, err, "/no/such/file.csv")
}
