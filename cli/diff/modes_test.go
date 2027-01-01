package diff_test

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/diff"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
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
// table's row count is unknown, because the counts can't be compared. The error
// comes after the other comparisons, so that their differences are still
// printed, and it lists every such table. With --schema, the structure is still
// compared, and an unknown count is omitted.
func TestDiff_Counts_Unknown(t *testing.T) {
	th := testh.New(t)
	src1 := th.Add(testh.UnreadableVTabSource(t, "@vtab1"))
	src2 := th.Add(testh.UnreadableVTabSource(t, "@vtab2"))
	// Sorted by name, one of the tables that differ comes before the unreadable
	// tables, and the other after them.
	for _, stmt := range []string{"CREATE TABLE aaa (v INTEGER)", "CREATE TABLE zzz (v INTEGER)"} {
		th.ExecSQL(src1, stmt)
		th.ExecSQL(src2, stmt)
	}
	th.ExecSQL(src2, "INSERT INTO aaa VALUES (1)")
	th.ExecSQL(src2, "INSERT INTO zzz VALUES (1)")

	const (
		tbl      = ".no_module"
		wantDiff = `sq diff --counts @vtab1.%[1]s @vtab2.%[1]s
--- @vtab1.%[1]s
+++ @vtab2.%[1]s
@@ -1 +1 @@
-row_count: 0
+row_count: 1
`
		wantErrSource = "row count is unknown for 4 tables: " +
			"@vtab1.no_module, @vtab1.no_tokenizer, @vtab2.no_module, @vtab2.no_tokenizer"
	)
	wantOutSource := fmt.Sprintf(wantDiff, "aaa") + fmt.Sprintf(wantDiff, "zzz")

	testCases := []struct {
		name    string
		args    []string
		wantOut string
		wantErr string // empty means no error, and no differences
	}{
		{
			name: "table", args: []string{"--counts", src1.Handle + tbl, src2.Handle + tbl},
			wantErr: "row count is unknown for 2 tables: @vtab1.no_module, @vtab2.no_module",
		},
		{
			name: "right_only", args: []string{"--counts", src1.Handle + ".plain", src2.Handle + tbl},
			wantErr: "row count is unknown for table @vtab2.no_module",
		},
		{
			name: "left_absent", args: []string{"--counts", src1.Handle + ".absent", src2.Handle + tbl},
			wantErr: "row count is unknown for table @vtab2.no_module",
		},
		{
			name: "same_table", args: []string{"--counts", src1.Handle + tbl, src1.Handle + tbl},
			wantErr: "row count is unknown for table @vtab1.no_module",
		},
		{
			// SQLite ignores the case of a table name, so it's the same table.
			name: "same_table_other_case", args: []string{"--counts", src1.Handle + tbl, src1.Handle + ".NO_MODULE"},
			wantErr: "row count is unknown for table @vtab1.no_module",
		},
		{
			name: "source", args: []string{"--counts", src1.Handle, src2.Handle},
			wantOut: wantOutSource, wantErr: wantErrSource,
		},
		{name: "readable", args: []string{"--counts", src1.Handle + ".plain", src2.Handle + ".plain"}},
		{name: "schema", args: []string{"--schema", "--counts", src1.Handle + tbl, src2.Handle + tbl}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src1, *src2)
			err := tr.Exec(append([]string{"diff"}, tc.args...)...)
			require.Equal(t, tc.wantOut, tr.Out.String())
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Equal(t, 2, errz.ExitCode(err))
			require.EqualError(t, err, tc.wantErr)
		})
	}
}

// TestDiff_Counts_Postgres_Matview verifies that a diff of the row counts of two
// Postgres sources includes materialized views, and that the row count of one
// that isn't filled is unknown.
func TestDiff_Counts_Postgres_Matview(t *testing.T) {
	th := testh.New(t)
	base := th.Source(sakila.Pg)

	var srcs []*source.Source
	for i, rows := range []int{3, 2} {
		schma := stringz.UniqTableName(fmt.Sprintf("diff_matview_%d", i))
		th.ExecSQL(base, "CREATE SCHEMA "+schma)
		t.Cleanup(func() { th.ExecSQL(base, "DROP SCHEMA "+schma+" CASCADE") })
		th.ExecSQL(base, fmt.Sprintf("CREATE MATERIALIZED VIEW %s.mv AS SELECT generate_series(1, %d) AS id", schma, rows))
		th.ExecSQL(base, "CREATE MATERIALIZED VIEW "+schma+".mv_same AS SELECT 1 AS id")
		th.ExecSQL(base, "CREATE MATERIALIZED VIEW "+schma+".mv_unfilled AS SELECT 1 AS id WITH NO DATA")

		src := base.Clone()
		src.Handle = fmt.Sprintf("@matview%d", i)
		src.Schema = schma
		srcs = append(srcs, src)
	}

	tr := testrun.New(th.Context, t, nil).Hush().Add(*srcs[0], *srcs[1])
	err := tr.Exec("diff", "--counts", "@matview0", "@matview1")
	require.Equal(t, 2, errz.ExitCode(err))
	require.EqualError(t, err, "row count is unknown for 2 tables: @matview0.mv_unfilled, @matview1.mv_unfilled")
	require.Equal(t, `sq diff --counts @matview0.mv @matview1.mv
--- @matview0.mv
+++ @matview1.mv
@@ -1 +1 @@
-row_count: 3
+row_count: 2
`, tr.Out.String())
}

// TestDiff_Postgres_Matview_Unreadable verifies that a materialized view that
// only one side's user can read is treated as missing from the other side, as a
// table is, and that the diff goes on to the other tables.
func TestDiff_Postgres_Matview_Unreadable(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	src.Handle = "@full"
	src.Schema = stringz.UniqTableName("diff_unreadable")
	role := stringz.UniqTableName("diff_unreadable_role")
	const password = "p_ssW0rd"

	exec := func(format string, a ...any) { th.ExecSQL(th.Source(sakila.Pg), fmt.Sprintf(format, a...)) }
	exec("CREATE ROLE %s LOGIN PASSWORD '%s'", role, password)
	t.Cleanup(func() { exec("DROP ROLE %s", role) })
	exec("CREATE SCHEMA %s", src.Schema)
	t.Cleanup(func() { exec("DROP SCHEMA %s CASCADE", src.Schema) })
	exec("CREATE MATERIALIZED VIEW %s.mv AS SELECT 1 AS id", src.Schema)
	exec("CREATE TABLE %s.tbl (id INT)", src.Schema)
	exec("CREATE TABLE %s.zz_tbl (id INT)", src.Schema)
	exec("GRANT USAGE ON SCHEMA %s TO %s", src.Schema, role)
	exec("GRANT SELECT ON %s.zz_tbl TO %s", src.Schema, role)

	limited := src.Clone()
	limited.Handle = "@limited"
	u, err := url.Parse(src.Location.Reveal())
	require.NoError(t, err)
	u.User = url.UserPassword(role, password)
	limited.Location = src.Location.WithText(u.String())

	tr := testrun.New(th.Context, t, nil).Hush().Add(*limited, *src)
	err = tr.Exec("diff", "--counts", "@limited", "@full")
	require.Equal(t, 1, errz.ExitCode(err), "%v", err)
	require.Equal(t, `sq diff --counts @limited.mv @full.mv
--- @limited.mv
+++ @full.mv
@@ -0,0 +1 @@
+row_count: 1
sq diff --counts @limited.tbl @full.tbl
--- @limited.tbl
+++ @full.tbl
@@ -0,0 +1 @@
+row_count: 0
`, tr.Out.String())
}

// TestDiff_Counts_Unknown_OtherError verifies that if a diff fails for another
// reason, that error is returned, even if there are also unknown row counts.
// Here, the data diff fails, because it can't read the tables.
func TestDiff_Counts_Unknown_OtherError(t *testing.T) {
	th := testh.New(t)
	src1 := th.Add(testh.UnreadableVTabSource(t, "@vtab1"))
	src2 := th.Add(testh.UnreadableVTabSource(t, "@vtab2"))

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src1, *src2)
	err := tr.Exec("diff", "--counts", "--data", src1.Handle+".no_module", src2.Handle+".no_module")
	require.Equal(t, 2, errz.ExitCode(err))
	require.ErrorContains(t, err, testh.VTabNoModuleErr)
	require.NotContains(t, err.Error(), "row count is unknown")
}

// TestExecTableDiff_CountsUnknown_Data verifies that a diff of row counts and
// data still compares the rows if a row count is unknown, and then returns the
// error. On Cassandra, for example, sq can read a table's rows, but the count is
// always unknown. Here, the test sets the cached count of a SQLite table to
// unknown.
func TestExecTableDiff_CountsUnknown_Data(t *testing.T) {
	testCases := []struct {
		name      string
		rowB      int // the only row of the right table; the left table's is 1
		wantDiffs bool
	}{
		{name: "rows_same", rowB: 1, wantDiffs: false},
		{name: "rows_differ", rowB: 2, wantDiffs: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			srcA := newSQLiteSource(t, th, "@unknown_a", "CREATE TABLE t (v INTEGER)", "INSERT INTO t VALUES (1)")
			srcB := newSQLiteSource(t, th, "@unknown_b", "CREATE TABLE t (v INTEGER)",
				fmt.Sprintf("INSERT INTO t VALUES (%d)", tc.rowB))

			ru := th.Run()
			require.NoError(t, cli.FinishRunInit(th.Context, ru))
			require.NoError(t, ru.Config.Collection.Add(&srcA))
			require.NoError(t, ru.Config.Collection.Add(&srcB))
			out := &bytes.Buffer{}
			ru.Out = out

			tdA := source.Table{Handle: srcA.Handle, Name: "t"}
			tdB := source.Table{Handle: srcB.Handle, Name: "t"}
			modes := &diff.Modes{RowCount: true, Data: true}
			mdA, _, err := ru.MDCache.TableMetaPair(th.Context, tdA, tdB, diff.MetadataOpts(modes))
			require.NoError(t, err)
			mdA.Meta.RowCount = -1

			pr := output.NewPrinting()
			pr.EnableColor(false)
			hasDiffs, err := diff.ExecTableDiff(th.Context, &diff.Config{
				Run:              ru,
				Modes:            modes,
				Lines:            3,
				HunkMaxSize:      100,
				Printing:         pr,
				Colors:           pr.Diff.Clone(),
				Concurrency:      2,
				RecordHunkWriter: tablew.NewDiffWriter(pr),
			}, &srcA, "t", &srcB, "t")
			require.EqualError(t, err, "row count is unknown for table @unknown_a.t")
			require.Equal(t, tc.wantDiffs, hasDiffs)
			require.Equal(t, tc.wantDiffs, strings.Contains(out.String(), "-1\n+2\n"), out.String())
			require.NotContains(t, out.String(), "row_count")
		})
	}
}

// TestExecSourceDiff_Overview_MetadataOpts verifies that the overview doesn't read
// row counts or foreign keys, which it doesn't show. The test changes the cached
// metadata that was read without them, and the overview has to show that change.
func TestExecSourceDiff_Overview_MetadataOpts(t *testing.T) {
	th := testh.New(t)
	srcA := newSQLiteSource(t, th, "@overview_a", "CREATE TABLE t (v INTEGER)")
	srcB := newSQLiteSource(t, th, "@overview_b", "CREATE TABLE t (v INTEGER)")

	ru := th.Run()
	require.NoError(t, cli.FinishRunInit(th.Context, ru))
	require.NoError(t, ru.Config.Collection.Add(&srcA))
	require.NoError(t, ru.Config.Collection.Add(&srcB))
	out := &bytes.Buffer{}
	ru.Out = out

	mdA, _, err := ru.MDCache.SourceMetaPair(th.Context, &srcA, &srcB,
		driver.MetadataOpts{SkipRowCounts: true, SkipForeignKeys: true})
	require.NoError(t, err)
	mdA.Name = "from_cache"

	pr := output.NewPrinting()
	pr.EnableColor(false)
	_, err = diff.ExecSourceDiff(th.Context, &diff.Config{
		Run:              ru,
		Modes:            &diff.Modes{Overview: true, RowCount: true},
		Lines:            3,
		HunkMaxSize:      100,
		Printing:         pr,
		Colors:           pr.Diff.Clone(),
		Concurrency:      2,
		RecordHunkWriter: tablew.NewDiffWriter(pr),
	}, &srcA, &srcB)
	require.NoError(t, err)
	require.Contains(t, out.String(), "\n-name: from_cache\n")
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

// TestDiff_DBProps_SQLiteModuleList verifies that a diff of two SQLite databases
// with the same content has no difference in module_list. The other parts of the
// diff run queries at the same time as the dbprops are read, and some SQLite
// modules are added to a connection only when it first uses them.
func TestDiff_DBProps_SQLiteModuleList(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`

	th := testh.New(t)
	left := newSQLiteSource(t, th, "@left", ddl)
	right := newSQLiteSource(t, th, "@right", ddl)

	for _, args := range [][]string{{"--all"}, {"--schema", "--dbprops"}, {"--data", "--dbprops"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(left, right)
			// The databases have different file paths, so there's always a difference.
			err := tr.Exec(append([]string{"diff", left.Handle, right.Handle}, args...)...)
			require.Equal(t, 1, errz.ExitCode(err))
			out := tr.Out.String()
			require.Contains(t, out, "right.db")
			require.NotRegexp(t, `(?m)^[-+]- (pragma|json)_`, out)
		})
	}
}

// TestDiff_DBProps_SQLiteBrokenView verifies that a diff of two SQLite databases
// with the same views has no difference in table_list, if one of the views is
// broken and the views were created in a different order.
func TestDiff_DBProps_SQLiteBrokenView(t *testing.T) {
	const (
		ddlTable = "CREATE TABLE t (a, b)"
		ddlView  = "CREATE VIEW v AS SELECT * FROM t"
		ddlBad   = "CREATE VIEW bad AS SELECT * FROM missing"
	)

	th := testh.New(t)
	left := newSQLiteSource(t, th, "@left", ddlTable, ddlView, ddlBad)
	right := newSQLiteSource(t, th, "@right", ddlTable, ddlBad, ddlView)

	tr := testrun.New(th.Context, t, nil).Hush().Add(left, right)
	// The databases have different file paths, so there's always a difference.
	err := tr.Exec("diff", left.Handle, right.Handle, "--dbprops")
	require.Equal(t, 1, errz.ExitCode(err))
	out := tr.Out.String()
	require.Contains(t, out, "right.db")
	require.NotContains(t, out, "ncol")
}

// TestDiff_DBProps_IngestCache verifies that the dbprops of a document source
// don't depend on whether it was already in the ingest cache.
func TestDiff_DBProps_IngestCache(t *testing.T) {
	th := testh.New(t)
	base := testrun.New(th.Context, t, nil).Hush()
	for _, name := range []string{"left", "right"} {
		fpath := filepath.Join(tu.TempDir(t), name+".csv")
		require.NoError(t, os.WriteFile(fpath, []byte("id,v\n1,a\n"), 0o600))
		base.Add(source.Source{Handle: "@" + name, Location: location.Parse(drivertype.CSV, fpath)})
	}

	// Ingest only the left source before the diff.
	require.NoError(t, testrun.New(th.Context, t, base).Hush().Exec("inspect", "@left"))

	tr := testrun.New(th.Context, t, base).Hush()
	// The cache databases have different file paths, so there's always a difference.
	err := tr.Exec("diff", "@left", "@right", "--dbprops")
	require.Equal(t, 1, errz.ExitCode(err))
	var changed []string
	for line := range strings.Lines(tr.Out.String()) {
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
			continue
		}
		if line[0] == '-' || line[0] == '+' {
			changed = append(changed, line)
		}
	}
	require.Len(t, changed, 2, "only the file in database_list should differ")
	require.Contains(t, changed[0], "-- file: ")
	require.Contains(t, changed[1], "+- file: ")
}
