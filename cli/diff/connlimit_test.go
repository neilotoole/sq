package diff_test

import (
	"bytes"
	"context"
	"path/filepath"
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
		// base config value doesn't limit the diff.
		baseMaxOpen int
		// sameSrc diffs the source @left against itself, rather than against
		// @right.
		sameSrc bool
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
		{name: "two_sources_all_tables_max_open_2", maxOpen: 2},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			// Each source has eight tables of 5,000 rows, which is more than
			// the record buffer holds. In @right, every value differs from
			// @left's. In @left, t2 differs from t1, so that diffing them
			// reports differences.
			newSrc := func(handle string, shift int) *source.Source {
				src := &source.Source{
					Handle:   handle,
					Type:     drivertype.SQLite,
					Location: "sqlite3://" + filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db"),
				}
				for i, tbl := range []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8"} {
					th.ExecSQL(src, "CREATE TABLE "+tbl+" (v INTEGER)")
					th.ExecSQL(src, `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 5000)
INSERT INTO `+tbl+` SELECT i + ? FROM seq`, shift+min(i, 1))
				}
				if tc.maxOpen > 0 {
					src.Options = options.Options{driver.OptConnMaxOpen.Key(): tc.maxOpen}
				}
				return src
			}
			left := newSrc("@left", 0)
			right := left
			if !tc.sameSrc {
				right = newSrc("@right", 10)
			}

			ctx, cancel := context.WithTimeout(th.Context, 10*time.Second)
			defer cancel()
			baseOpts := options.Options{tuning.OptRecBufSize.Key(): 1024}
			if tc.baseMaxOpen > 0 {
				baseOpts[driver.OptConnMaxOpen.Key()] = tc.baseMaxOpen
			}
			ctx = options.NewContext(ctx, baseOpts)

			ru := th.Run()
			require.NoError(t, cli.FinishRunInit(ctx, ru))
			require.NoError(t, ru.Config.Collection.Add(left))
			if right != left {
				require.NoError(t, ru.Config.Collection.Add(right))
			}
			ru.Out = &bytes.Buffer{}

			pr := output.NewPrinting()
			cfg := &diff.Config{
				Run:         ru,
				Modes:       &diff.Modes{Data: true},
				Lines:       3,
				Printing:    pr,
				Colors:      diffdoc.NewColors(),
				Concurrency: tuning.OptErrgroupLimit.Default(),
			}
			cfg.RecordHunkWriter = diff.NewRecordHunkWriterAdapter(pr, tablew.NewRecordWriter, cfg.Lines)

			// The hang ignores ctx, so the diff runs on a goroutine: the test
			// fails at the deadline, rather than blocking until the test
			// binary times out.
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
			// so it has no differences.
			selfDiff := tc.sameSrc && tc.tables == nil
			require.Equal(t, !selfDiff, r.hasDiffs)
		})
	}
}
