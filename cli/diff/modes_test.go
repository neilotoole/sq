package diff_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// newSQLiteSource returns a new SQLite source with the given handle, after
// executing stmts on it.
func newSQLiteSource(t *testing.T, th *testh.Helper, handle string, stmts ...string) source.Source {
	t.Helper()
	src := source.Source{
		Handle: handle,
		Location: location.Parse(drivertype.SQLite,
			"sqlite3://"+filepath.Join(tu.TempDir(t), strings.TrimPrefix(handle, "@")+".db")),
	}
	for _, stmt := range stmts {
		th.ExecSQL(&src, stmt)
	}
	return src
}

// TestDiff_Counts verifies that --counts compares row counts without --schema:
// it shows only the counts, and ignores a difference in structure. A table
// that only one source has is a difference, even if the table is empty.
func TestDiff_Counts(t *testing.T) {
	th := testh.New(t)
	srcA := newSQLiteSource(t, th, "@counts_a",
		"CREATE TABLE same (v INTEGER)",
		"CREATE TABLE t (v INTEGER)",
		"INSERT INTO t VALUES (1), (2), (3)",
		"INSERT INTO same VALUES (1)",
	)
	srcB := newSQLiteSource(t, th, "@counts_b",
		"CREATE TABLE same (v INTEGER, extra TEXT)",
		"CREATE TABLE t (v INTEGER)",
		"CREATE TABLE only_b (v INTEGER)",
		"INSERT INTO t VALUES (1), (2)",
		"INSERT INTO same VALUES (1, 'x')",
	)

	const (
		diffT = `sq diff --counts @counts_a.t @counts_b.t
--- @counts_a.t
+++ @counts_b.t
@@ -1 +1 @@
-row_count: 3
+row_count: 2
`
		diffOnlyB = `sq diff --counts @counts_a.only_b @counts_b.only_b
--- @counts_a.only_b
+++ @counts_b.only_b
@@ -0,0 +1 @@
+row_count: 0
`
	)

	testCases := []struct {
		name         string
		args         []string
		want         string   // the exact output, if wantContains is empty
		wantContains []string // for output that also has other diffs
	}{
		{name: "table", args: []string{"--counts", "@counts_a.t", "@counts_b.t"}, want: diffT},
		{name: "table_same", args: []string{"--counts", "@counts_a.same", "@counts_b.same"}},
		{name: "table_absent", args: []string{"--counts", "@counts_a.only_b", "@counts_b.only_b"}, want: diffOnlyB},
		{
			name: "table_data", args: []string{"--counts", "--data", "@counts_a.t", "@counts_b.t"},
			wantContains: []string{diffT, "-3\n"},
		},
		{name: "source", args: []string{"--counts", "@counts_a", "@counts_b"}, want: diffOnlyB + diffT},
		{
			name: "source_overview", args: []string{"--counts", "--overview", "@counts_a", "@counts_b"},
			wantContains: []string{"sq diff --overview @counts_a @counts_b\n", diffT},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(srcA, srcB)
			err := tr.Exec(append([]string{"diff"}, tc.args...)...)
			if tc.want == "" && len(tc.wantContains) == 0 {
				require.NoError(t, err)
				require.Empty(t, tr.Out.String())
				return
			}

			require.Equal(t, 1, errz.ExitCode(err))
			if len(tc.wantContains) == 0 {
				require.Equal(t, tc.want, tr.Out.String())
			}
			for _, want := range tc.wantContains {
				require.Contains(t, tr.Out.String(), want)
			}
		})
	}
}

// TestDiff_Counts_Unknown verifies that --counts without --schema fails if a
// table's row count is unknown, because the counts can't be compared. With
// --schema, the structure is still compared, and an unknown count is omitted.
func TestDiff_Counts_Unknown(t *testing.T) {
	th := testh.New(t)
	src1 := th.Add(testh.UnreadableVTabSource(t, "@vtab1"))
	src2 := th.Add(testh.UnreadableVTabSource(t, "@vtab2"))
	const tbl = ".no_module"

	testCases := []struct {
		name    string
		args    []string
		wantErr string // empty means no error, and no differences
	}{
		{
			name: "table", args: []string{"--counts", src1.Handle + tbl, src2.Handle + tbl},
			wantErr: "row count is unknown for table @vtab1.no_module",
		},
		{
			name: "right_only", args: []string{"--counts", src1.Handle + ".plain", src2.Handle + tbl},
			wantErr: "row count is unknown for table @vtab2.no_module",
		},
		{
			name: "source", args: []string{"--counts", src1.Handle, src2.Handle},
			wantErr: "row count is unknown for table @vtab1.",
		},
		{name: "readable", args: []string{"--counts", src1.Handle + ".plain", src2.Handle + ".plain"}},
		{name: "schema", args: []string{"--schema", "--counts", src1.Handle + tbl, src2.Handle + tbl}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src1, *src2)
			err := tr.Exec(append([]string{"diff"}, tc.args...)...)
			if tc.wantErr == "" {
				require.NoError(t, err)
				require.Empty(t, tr.Out.String())
				return
			}
			require.Equal(t, 2, errz.ExitCode(err))
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestDiff_ModeFlags_Invalid verifies that a diff fails, rather than pass as
// finding no differences, if a flag can't apply to its arguments, or if its
// flags select nothing to compare.
func TestDiff_ModeFlags_Invalid(t *testing.T) {
	const (
		errOverview = "flag --overview is not valid when comparing tables"
		errDBProps  = "flag --dbprops is not valid when comparing tables"
		errNothing  = "nothing to compare: no comparison flag is enabled"
	)
	tables, sources := []string{"@modes_a.t", "@modes_b.t"}, []string{"@modes_a", "@modes_b"}

	testCases := []struct {
		name    string
		flags   []string
		args    []string
		wantErr string // empty means no error, and no differences
	}{
		{name: "table_overview", flags: []string{"--overview"}, args: tables, wantErr: errOverview},
		{name: "table_dbprops", flags: []string{"--dbprops"}, args: tables, wantErr: errDBProps},
		{name: "table_overview_schema", flags: []string{"-OS"}, args: tables, wantErr: errOverview},
		{name: "table_dbprops_data", flags: []string{"-Bd"}, args: tables, wantErr: errDBProps},
		{name: "table_counts_false", flags: []string{"--counts=false"}, args: tables, wantErr: errNothing},
		{name: "table_overview_false", flags: []string{"--overview=false"}, args: tables, wantErr: errNothing},
		{name: "table_all_false", flags: []string{"--all=false"}, args: tables, wantErr: errNothing},
		{name: "source_counts_false", flags: []string{"--counts=false"}, args: sources, wantErr: errNothing},
		{name: "source_all_false", flags: []string{"--all=false"}, args: sources, wantErr: errNothing},
		{name: "table_all", flags: []string{"--all"}, args: tables},
		{name: "table_overview_false_schema", flags: []string{"--overview=false", "--schema"}, args: tables},
		{name: "source_schema_counts_false", flags: []string{"--schema", "--counts=false"}, args: sources},
	}

	th := testh.New(t)
	srcA := newSQLiteSource(t, th, "@modes_a", "CREATE TABLE t (v INTEGER)")
	srcB := newSQLiteSource(t, th, "@modes_b", "CREATE TABLE t (v INTEGER)")

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(srcA, srcB)
			err := tr.Exec(append(append([]string{"diff"}, tc.flags...), tc.args...)...)
			require.Empty(t, tr.Out.String())
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Equal(t, 2, errz.ExitCode(err))
			require.EqualError(t, err, tc.wantErr)
		})
	}
}
