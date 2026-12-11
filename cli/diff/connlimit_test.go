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
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDiff_Data_ConnMaxOpen verifies that a data diff doesn't hang when a
// source's conn.max-open is too low for the diff's concurrent data queries.
// Each table diff streams a query on each side at once, and holds each
// query's connection until the query finishes, so a diff that can't get both
// of its connections waits forever. The tables have more rows than the record
// buffer holds, so a query can't finish, and release its connection, before
// the diff reads its records. See #1610.
//
// Two tables of one source need two connections: with conn.max-open 1, the
// diff fails before it runs a query. Otherwise, the diff runs only as many
// table diffs at once as the sources' conn.max-open allows, so that table
// diffs, each holding one connection and waiting for another, can't use up
// a source's connections.
func TestDiff_Data_ConnMaxOpen(t *testing.T) {
	testCases := []struct {
		name string
		// maxOpen is conn.max-open for each source. Zero leaves it unset.
		maxOpen int
		// baseMaxOpen is conn.max-open in base config. Zero leaves it unset.
		// Drivers apply only a source's own conn.max-open to its pool, so a
		// base config value doesn't limit the diff. When #1687 is fixed, the
		// base config value will count, and this case will expect an error.
		baseMaxOpen int
		// sameSrc diffs the source @left against itself, rather than against
		// @right.
		sameSrc bool
		// csv makes @left a CSV source, whose single table is "data". A
		// CSV source is queried through a separate cache database, which
		// its conn.max-open doesn't limit, so the limit doesn't apply.
		csv bool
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
		{name: "same_source_base_max_open_1", baseMaxOpen: 1, sameSrc: true, tables: []string{"t1", "t2"}},
		{name: "same_source_all_tables_max_open_1", maxOpen: 1, sameSrc: true, wantErr: "needs two connections"},
		{name: "same_source_all_tables_max_open_2", maxOpen: 2, sameSrc: true},
		{name: "same_source_all_tables_max_open_3", maxOpen: 3, sameSrc: true},
		{name: "two_sources_all_tables_max_open_1", maxOpen: 1},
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
			newSrc := func(handle string, shift int) *source.Source {
				src := &source.Source{
					Handle:   handle,
					Type:     drivertype.SQLite,
					Location: "sqlite3://" + filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db"),
				}
				for i, tbl := range tables {
					th.ExecSQL(src, "CREATE TABLE "+tbl+" (v INTEGER)")
					th.ExecSQL(src, `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < ?)
INSERT INTO `+tbl+` SELECT i + ? FROM seq`, rows, shift+min(i, 1))
				}
				return src
			}
			newCSVSrc := func(handle string) *source.Source {
				var sb strings.Builder
				sb.WriteString("v\n")
				for i := range rows {
					sb.WriteString(strconv.Itoa(i) + "\n")
				}
				loc := filepath.Join(dir, strings.TrimPrefix(handle, "@")+".csv")
				require.NoError(t, os.WriteFile(loc, []byte(sb.String()), 0o600))
				return &source.Source{Handle: handle, Type: drivertype.CSV, Location: loc}
			}

			var left *source.Source
			if tc.csv {
				left = newCSVSrc("@left")
			} else {
				left = newSrc("@left", 0)
			}
			right := left
			if !tc.sameSrc {
				right = newSrc("@right", 10)
			}
			for _, src := range []*source.Source{left, right} {
				if tc.maxOpen > 0 {
					src.Options = options.Options{driver.OptConnMaxOpen.Key(): tc.maxOpen}
				}
			}

			ctx, cancel := context.WithTimeout(th.Context, 10*time.Second)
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
			case <-time.After(15 * time.Second):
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
