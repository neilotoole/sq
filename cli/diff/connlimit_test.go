package diff_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/diff"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// hangTimeout is how long a test in this file waits before it treats a diff as
// hung. A passing diff takes about a second at most, but far longer on an
// overloaded machine, so the limit is generous. Keep it well below the time
// that the billion-row views in these tests take to read (over two minutes on
// a fast machine): a diff that fails to cancel such a read must hit the limit.
const hangTimeout = time.Minute

// TestDiff_Data_ConnMaxOpen verifies that a data diff doesn't hang when a
// source's conn.max-open is too low for the diff's concurrent data queries.
// Each table diff streams a query on each side at once, and holds each
// query's connection until the query finishes, so a diff that can't get both
// of its connections waits forever. The tables have more rows than the record
// buffer holds, so a query can't finish, and release its connection, before
// the diff reads its records. See #1610.
//
// Two existing tables of one source need two connections: with conn.max-open
// 1, the diff fails before it streams data. Otherwise, the diff runs only as many
// table diffs at once as the sources' conn.max-open allows, so that table
// diffs, each holding one connection and waiting for another, can't use up
// a source's connections.
func TestDiff_Data_ConnMaxOpen(t *testing.T) {
	testCases := []struct {
		name string
		// maxOpen is conn.max-open for each source. Zero leaves it unset.
		maxOpen int
		// baseMaxOpen is conn.max-open in base config, which applies to a
		// source that doesn't set the option itself. See #2245.
		baseMaxOpen int
		// sameSrc diffs the source @left against itself, rather than against
		// @right.
		sameSrc bool
		// csv makes @left a CSV source, whose single table is "data". A
		// CSV source is queried through a separate cache database, which
		// its conn.max-open doesn't limit, so the limit doesn't apply.
		csv bool
		// rightRuntimeLimit sets the right connection pool limit through
		// database/sql instead of the source options.
		rightRuntimeLimit bool
		// tables diffs these tables of @left against those of the other
		// source, by name: each is the left table name, then the right. If
		// tables is nil, the whole sources are diffed.
		tables []string
		// wantErr is the error expected, if any.
		wantErr string
	}{
		{
			name:    "same_source_max_open_1",
			maxOpen: 1,
			sameSrc: true,
			tables:  []string{"t1", "t2"},
			wantErr: "needs two connections",
		},
		{name: "same_source_max_open_2", maxOpen: 2, sameSrc: true, tables: []string{"t1", "t2"}},
		{
			name:        "same_source_base_max_open_1",
			baseMaxOpen: 1,
			sameSrc:     true,
			tables:      []string{"t1", "t2"},
			wantErr:     "needs two connections",
		},
		{name: "same_source_all_tables_max_open_1", maxOpen: 1, sameSrc: true, wantErr: "needs two connections"},
		{name: "same_source_all_tables_max_open_2", maxOpen: 2, sameSrc: true},
		{name: "same_source_all_tables_max_open_3", maxOpen: 3, sameSrc: true},
		{name: "two_sources_all_tables_max_open_1", maxOpen: 1},
		{name: "two_sources_runtime_max_open_1", maxOpen: 1, rightRuntimeLimit: true},
		{name: "csv_same_source_max_open_1", maxOpen: 1, sameSrc: true, csv: true, tables: []string{"data", "data"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			// Each table has more rows than the record buffer holds. A SQLite
			// source has eight tables. In @right, every value differs from
			// @left's. In @left, t2 differs from t1, so that diffing them
			// reports differences.
			const rows = 200
			tables := []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8"}
			var left *source.Source
			if tc.csv {
				left = newCSVDiffSource(t, dir, "@left", rows)
			} else {
				left = newSQLiteDiffSource(th, dir, "@left", tables, rows, 0)
			}
			right := left
			if !tc.sameSrc {
				right = newSQLiteDiffSource(th, dir, "@right", tables, rows, 10)
			}
			for _, src := range []*source.Source{left, right} {
				if tc.maxOpen > 0 && (src != right || !tc.rightRuntimeLimit) {
					src.Options = options.Options{driver.OptConnMaxOpen.Key(): tc.maxOpen}
				}
			}

			ctx, cancel := context.WithTimeout(th.Context, hangTimeout)
			defer cancel()
			baseOpts := options.Options{tuning.OptRecBufSize.Key(): 16}
			if tc.baseMaxOpen > 0 {
				baseOpts[driver.OptConnMaxOpen.Key()] = tc.baseMaxOpen
			}
			ctx = options.NewContext(ctx, baseOpts)

			ru := th.Run()
			// Without Files, FinishRunInit creates one whose ingest cache is
			// in the user's cache dir, so give it test dirs instead.
			var err error
			ru.Files, err = files.New(ctx, ru.OptionsRegistry, testh.TempLockFunc(t),
				tu.TempDir(t, "temp"), tu.TempDir(t, "cache"))
			require.NoError(t, err)
			require.NoError(t, cli.FinishRunInit(ctx, ru))
			t.Cleanup(func() { require.NoError(t, ru.Cleanup.Run()) })
			require.NoError(t, ru.Config.Collection.Add(left))
			if right != left {
				require.NoError(t, ru.Config.Collection.Add(right))
			}
			if tc.rightRuntimeLimit {
				grip, err := ru.Grips.Open(ctx, right, driver.ModeReadOnly)
				require.NoError(t, err)
				db, err := grip.DB(ctx)
				require.NoError(t, err)
				db.SetMaxOpenConns(tc.maxOpen)
			}
			out := &bytes.Buffer{}
			ru.Out = out

			pr := output.NewPrinting()
			cfg := &diff.Config{
				Run:         ru,
				Modes:       &diff.Modes{Data: true},
				Lines:       3,
				HunkMaxSize: cli.OptDiffHunkMaxSize.Default(),
				Printing:    pr,
				Colors:      diffdoc.NewColors(),
				Concurrency: tuning.OptErrgroupLimit.Default(),
			}
			cfg.RecordHunkWriter = diff.NewRecordHunkWriterAdapter(pr, tablew.NewRecordWriter, cfg.Lines)

			// A query waiting for a connection gives up at ctx's deadline, so
			// a hang fails the test at the deadline. The diff runs on a
			// goroutine as a backstop, in case a wait doesn't honor ctx.
			type result struct {
				hasDiffs bool
				err      error
			}
			resultCh := make(chan result, 1)
			go func() {
				var r result
				if tc.tables != nil {
					r.hasDiffs, r.err = diff.ExecTableDiff(ctx, cfg, left, tc.tables[0], right, tc.tables[1])
				} else {
					r.hasDiffs, r.err = diff.ExecSourceDiff(ctx, cfg, left, right)
				}
				resultCh <- r
			}()

			var r result
			select {
			case <-time.After(hangTimeout + 15*time.Second):
				t.Fatal("diff didn't return")
			case r = <-resultCh:
			}
			require.NoError(t, ctx.Err(), "diff must return, not block")

			if tc.wantErr != "" {
				require.ErrorContains(t, r.err, tc.wantErr)
				require.False(t, r.hasDiffs)
				return
			}
			require.NoError(t, r.err)
			// A source diffed against itself compares each table with itself,
			// so it has no differences, and so does a table diffed against
			// itself.
			selfDiff := tc.sameSrc && (tc.tables == nil || tc.tables[0] == tc.tables[1])
			require.Equal(t, !selfDiff, r.hasDiffs)

			// Every table of @right differs from @left's, so a diff of the
			// whole sources reports each table: a limit on how many tables are
			// compared at once mustn't skip any.
			if !tc.sameSrc && tc.tables == nil {
				for _, tbl := range tables {
					require.Contains(t, out.String(), "@left."+tbl+" @right."+tbl)
				}
			}
		})
	}
}

func newSQLiteDiffSource(th *testh.Helper, dir, handle string, tables []string, rows, shift int) *source.Source {
	src := &source.Source{
		Handle:   handle,
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
	}
	for i, tbl := range tables {
		th.ExecSQL(src, "CREATE TABLE "+tbl+" (v INTEGER)")
		th.ExecSQL(src, `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < ?)
INSERT INTO `+tbl+` SELECT i + ? FROM seq`, rows, shift+min(i, 1))
	}
	return src
}

func newCSVDiffSource(t *testing.T, dir, handle string, rows int) *source.Source {
	t.Helper()
	var sb strings.Builder
	sb.WriteString("v\n")
	for i := range rows {
		sb.WriteString(strconv.Itoa(i) + "\n")
	}
	loc := filepath.Join(dir, strings.TrimPrefix(handle, "@")+".csv")
	require.NoError(t, os.WriteFile(loc, []byte(sb.String()), 0o600))
	return &source.Source{Handle: handle, Type: drivertype.CSV, Location: location.Parse(drivertype.CSV, loc)}
}

// A data query error must cancel overview and schema work even when one source
// has only one connection. The slow view sorts first, so a table's metadata
// lookup must also run outside the connection limit for streams.
func TestDiff_All_ConnMaxOpen_CancelsMetadata(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)
	left := source.Source{
		Handle:   "@left",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "left.db")),
	}
	right := source.Source{
		Handle:   "@right",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "right.db")),
	}
	th.ExecSQL(&left, `CREATE VIEW a_slow AS
WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 1000000000)
SELECT i FROM seq`)
	th.ExecSQL(&right, "CREATE TABLE b_values (v INTEGER)")
	th.ExecSQL(&right, "INSERT INTO b_values VALUES (1), (2)")
	th.ExecSQL(&right, `CREATE VIEW z_error AS
SELECT CASE WHEN v = 2 THEN abs(-9223372036854775807 - 1) ELSE v END AS x FROM b_values`)
	right.Options = options.Options{driver.OptConnMaxOpen.Key(): 1}

	ctx, cancel := context.WithTimeout(th.Context, hangTimeout)
	defer cancel()
	tr := testrun.New(ctx, t, nil).Hush().Add(left, right)
	err := tr.Exec("diff", "--all", "--stop", "0", left.Handle, right.Handle)
	require.NoError(t, ctx.Err(), "data query error must cancel the ongoing metadata queries")
	require.ErrorContains(t, err, "integer overflow")
}

func TestDiff_Data_ConnMaxOpen_OneCappedSource(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)
	left := source.Source{
		Handle:   "@left",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "left.db")),
	}
	right := source.Source{
		Handle:   "@right",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "right.db")),
	}
	th.ExecSQL(&left, "PRAGMA user_version = 1")
	left.Options = options.Options{driver.OptConnMaxOpen.Key(): 1}
	// Counting rows for metadata can skip the slow expression. Reading the
	// second row stalls, so the error from z_error must be able to cancel it.
	th.ExecSQL(&right, `CREATE VIEW a_slow AS SELECT 1 AS x
UNION ALL SELECT (WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 1000000000)
SELECT sum(i) FROM seq)`)
	th.ExecSQL(&right, `CREATE VIEW z_error AS
WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 3000000)
SELECT CASE WHEN i = 2 THEN abs(-9223372036854775807 - 1) ELSE i END AS x FROM seq`)

	ctx, cancel := context.WithTimeout(th.Context, hangTimeout)
	defer cancel()
	tr := testrun.New(ctx, t, nil).Hush().Add(left, right)
	err := tr.Exec("diff", "--data", "--stop", "0", left.Handle, right.Handle)
	require.NoError(t, ctx.Err(), "one capped pool must not stall a query against the other source")
	require.ErrorContains(t, err, "integer overflow")
}

func TestExecSourceDiff_ConnMaxOpen_CancelsHunkWriter(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)
	left := &source.Source{
		Handle:   "@left",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "left.db")),
		Options:  options.Options{driver.OptConnMaxOpen.Key(): 1},
	}
	right := &source.Source{
		Handle:   "@right",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "right.db")),
		Options:  options.Options{driver.OptConnMaxOpen.Key(): 1},
	}
	th.ExecSQL(left, "CREATE TABLE a (v INTEGER)")
	th.ExecSQL(left, "INSERT INTO a VALUES (1)")
	th.ExecSQL(left, "CREATE TABLE z_error (x INTEGER)")
	th.ExecSQL(left, "INSERT INTO z_error VALUES (1), (2)")
	th.ExecSQL(right, "CREATE TABLE a (v INTEGER)")
	th.ExecSQL(right, "INSERT INTO a VALUES (2)")
	// The count delays the metadata for z_error. Its data query fails at
	// the second row, while the completed reads of a wait on their renderer.
	th.ExecSQL(right, `CREATE VIEW z_error AS
WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 3000000)
SELECT CASE WHEN i = 2 THEN abs(-9223372036854775807 - 1) ELSE i END AS x FROM seq`)

	ctx, cancel := context.WithTimeout(th.Context, hangTimeout)
	defer cancel()
	ru := th.Run()
	require.NoError(t, cli.FinishRunInit(ctx, ru))
	require.NoError(t, ru.Config.Collection.Add(left))
	require.NoError(t, ru.Config.Collection.Add(right))
	ru.Out = &bytes.Buffer{}
	_, _, err := ru.MDCache.TableMetaPair(ctx,
		source.Table{Handle: left.Handle, Name: "a"}, source.Table{Handle: right.Handle, Name: "a"})
	require.NoError(t, err)

	cfg := &diff.Config{
		Run:              ru,
		Modes:            &diff.Modes{Data: true},
		Lines:            3,
		HunkMaxSize:      cli.OptDiffHunkMaxSize.Default(),
		RecordHunkWriter: blockedHunkWriter{},
		Colors:           diffdoc.NewColors(),
		Concurrency:      tuning.OptErrgroupLimit.Default(),
	}
	_, err = diff.ExecSourceDiff(ctx, cfg, left, right)
	require.NoError(t, ctx.Err(), "data query error must cancel the other table's renderer")
	require.ErrorContains(t, err, "integer overflow")
}

func TestDiff_Data_ConnMaxOpenOne(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)
	empty := source.Source{
		Handle:   "@empty",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "empty.db")),
	}
	src := source.Source{
		Handle:   "@s",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, "s.db")),
	}
	th.ExecSQL(&empty, "PRAGMA user_version = 1")
	th.ExecSQL(&src, "CREATE TABLE present (v TEXT)")
	// More rows than the default record buffer holds.
	th.ExecSQL(&src, `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 2048)
INSERT INTO present SELECT printf('row-%04d', i) FROM seq`)
	th.ExecSQL(&src, "CREATE VIEW broken AS SELECT * FROM dropped")
	th.ExecSQL(&src, `CREATE VIEW slow AS
WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 1000000000)
SELECT i FROM seq`)
	empty.Options = options.Options{driver.OptConnMaxOpen.Key(): 1}
	src.Options = options.Options{driver.OptConnMaxOpen.Key(): 1}

	testCases := []struct {
		name         string
		mode         string
		left, right  string
		wantExit     int
		wantErr      string
		prefix, line string
	}{
		{name: "empty_source", mode: "--data", left: "@empty", right: "@empty"},
		{
			name: "right_missing", mode: "--data", left: "@s.present", right: "@s.missing",
			wantExit: 1, prefix: "-", line: "row-2048",
		},
		{
			name: "left_missing_all", mode: "--all", left: "@s.missing", right: "@s.present",
			wantExit: 1, prefix: "+", line: "row-2048",
		},
		{
			name: "both_missing", mode: "--data", left: "@s.missing", right: "@s.other_missing",
			wantExit: 2, wantErr: "table not found in either source",
		},
		{
			name: "unlisted_queryable", mode: "--data", left: "@s.present", right: "@s.sqlite_schema",
			wantExit: 2, wantErr: "needs two connections",
		},
		{
			name: "listed_broken_view", mode: "--data", left: "@s.broken", right: "@s.missing",
			wantExit: 2, wantErr: "matches a table in source metadata, but its query failed",
		},
		{
			name: "broken_view_before_slow_peer", mode: "--data", left: "@s.broken", right: "@s.slow",
			wantExit: 2, wantErr: "matches a table in source metadata, but its query failed",
		},
		{
			name: "broken_view_before_slow_schema", mode: "--all", left: "@s.broken", right: "@s.slow",
			wantExit: 2, wantErr: "matches a table in source metadata, but its query failed",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(th.Context, hangTimeout)
			defer cancel()
			tr := testrun.New(ctx, t, nil).Hush().Add(empty, src)
			err := tr.Exec("diff", tc.mode, "--stop", "0", tc.left, tc.right)
			require.NoError(t, ctx.Err(), "diff must complete")
			switch tc.wantExit {
			case 0:
				require.NoError(t, err)
				require.Empty(t, tr.OutString())
			case 1:
				require.Error(t, err)
				require.Equal(t, 1, errz.ExitCode(err))
				requireHasDiffLine(t, tr.OutString(), tc.prefix, tc.line, "last row of the one-sided diff")
			case 2:
				require.ErrorContains(t, err, tc.wantErr)
				require.Equal(t, 2, errz.ExitCode(err))
			}
		})
	}
}
