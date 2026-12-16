package diff_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/diff"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestExecTableDiff_OneSideListingFails verifies a table diff when fetching one
// source's table names fails, and the other's succeeds. The failure on one side
// must not discard what the other side's table names say: a listed table that
// can't be read is still an error. And on the side whose table names are
// unknown, a table that isn't found can't be told apart from a listed table
// that can't be read, so the error from fetching the table names is reported,
// rather than diffing the table as empty. That doesn't apply to a missing table
// whose not-found error names it, as SQLite's does: it's diffed as empty
// without the table names (#1568). DuckDB's doesn't name the table, so there
// the error from fetching the table names is reported. A table that is found on
// that side is diffed as usual, and so is a table that is confirmed absent on
// the other side. See #1563.
//
// The left source has a view, broken, whose underlying table was dropped (on
// SQLite only), and a table t with one row. The right source has an empty
// table, empty, and a table t with two other rows, so t differs in data and in
// row count.
func TestExecTableDiff_OneSideListingFails(t *testing.T) {
	const (
		handleA = "@onelist_a"
		handleB = "@onelist_b"
	)

	testCases := []struct {
		name      string
		modes     diff.Modes
		failFor   string // the handle whose table names can't be fetched
		tbl1      string // handleA.tbl1, or handleB.tbl1 if reversed
		tbl2      string
		reversed  bool
		wantErr   string // empty means no error, and differences found
		wantDiffs bool
		duck      bool // DuckDB sources instead of SQLite
	}{
		{
			name:    "data_other_side_fails",
			modes:   diff.Modes{Data: true},
			failFor: handleB, tbl1: "broken", tbl2: "empty",
			wantErr: "matches a table in source metadata",
		},
		{
			name:    "data_other_side_fails_reversed",
			modes:   diff.Modes{Data: true},
			failFor: handleB, tbl1: "empty", tbl2: "broken", reversed: true,
			wantErr: "matches a table in source metadata",
		},
		{
			name:    "data_same_side_fails",
			modes:   diff.Modes{Data: true},
			failFor: handleA, tbl1: "broken", tbl2: "empty",
			wantErr: "listing the tables of @onelist_a failed: injected failure",
		},
		{
			name:    "data_same_side_fails_absent",
			modes:   diff.Modes{Data: true},
			failFor: handleA, tbl1: "nope", tbl2: "t",
			wantDiffs: true,
		},
		{
			name:    "data_other_side_fails_absent",
			modes:   diff.Modes{Data: true},
			failFor: handleB, tbl1: "nope", tbl2: "t",
			wantDiffs: true,
		},
		{
			name:    "data_same_side_fails_found",
			modes:   diff.Modes{Data: true},
			failFor: handleA, tbl1: "t", tbl2: "t",
			wantDiffs: true,
		},
		{
			name:    "schema_other_side_fails",
			modes:   diff.Modes{Schema: true, RowCount: true},
			failFor: handleB, tbl1: "broken", tbl2: "empty",
			wantErr: "matches a table in source metadata",
		},
		{
			name:    "schema_same_side_fails",
			modes:   diff.Modes{Schema: true, RowCount: true},
			failFor: handleA, tbl1: "broken", tbl2: "empty",
			wantErr: "listing the tables of @onelist_a failed: injected failure",
		},
		{
			name:    "schema_same_side_fails_absent",
			modes:   diff.Modes{Schema: true, RowCount: true},
			failFor: handleA, tbl1: "nope", tbl2: "t",
			wantDiffs: true,
		},
		{
			name:    "schema_other_side_fails_absent",
			modes:   diff.Modes{Schema: true, RowCount: true},
			failFor: handleB, tbl1: "nope", tbl2: "t",
			wantDiffs: true,
		},
		{
			name:    "data_same_side_fails_absent_duckdb",
			modes:   diff.Modes{Data: true},
			failFor: handleA, tbl1: "nope", tbl2: "t", duck: true,
			wantErr: "listing the tables of @onelist_a failed: injected failure",
		},
		{
			name:    "schema_same_side_fails_absent_duckdb",
			modes:   diff.Modes{Schema: true, RowCount: true},
			failFor: handleA, tbl1: "nope", tbl2: "t", duck: true,
			wantErr: "listing the tables of @onelist_a failed: injected failure",
		},
		{
			name:    "schema_same_side_fails_found",
			modes:   diff.Modes{Schema: true, RowCount: true},
			failFor: handleA, tbl1: "t", tbl2: "t",
			wantDiffs: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string, stmts ...string) *source.Source {
				src := &source.Source{
					Handle:   handle,
					Type:     drivertype.SQLite,
					Location: "sqlite3://" + filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db"),
				}
				if tc.duck {
					// Create the file with its own connection, closed before
					// the diff opens it: DuckDB refuses a second connection
					// to the same file with a different configuration.
					path := filepath.Join(dir, strings.TrimPrefix(handle, "@")+".duckdb")
					db, err := sql.Open("duckdb", path)
					require.NoError(t, err)
					for _, stmt := range stmts {
						_, err = db.ExecContext(th.Context, stmt)
						require.NoError(t, err)
					}
					require.NoError(t, db.Close())
					src.Type = drivertype.DuckDB
					src.Location = "duckdb://" + path
					return src
				}
				for _, stmt := range stmts {
					th.ExecSQL(src, stmt)
				}
				return src
			}

			stmtsA := []string{"CREATE TABLE t (v INTEGER)", "INSERT INTO t VALUES (1)"}
			if !tc.duck {
				stmtsA = append([]string{
					"CREATE TABLE gone (v INTEGER)",
					"CREATE VIEW broken AS SELECT * FROM gone",
					"DROP TABLE gone",
				}, stmtsA...)
			}
			srcA := newSrc(handleA, stmtsA...)
			srcB := newSrc(handleB,
				"CREATE TABLE empty (v INTEGER)",
				"CREATE TABLE t (v INTEGER)",
				"INSERT INTO t VALUES (2), (3)",
			)

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			ru := th.Run()
			require.NoError(t, cli.FinishRunInit(ctx, ru))
			require.NoError(t, ru.Config.Collection.Add(srcA))
			require.NoError(t, ru.Config.Collection.Add(srcB))
			ru.Out = &bytes.Buffer{}

			pr := output.NewPrinting()
			modes := tc.modes
			cfg := &diff.Config{
				Run:         ru,
				Modes:       &modes,
				Lines:       3,
				Printing:    pr,
				Colors:      diffdoc.NewColors(),
				Concurrency: tuning.OptErrgroupLimit.Get(options.FromContext(ctx)),
			}
			cfg.RecordHunkWriter = diff.NewRecordHunkWriterAdapter(pr, tablew.NewRecordWriter, cfg.Lines)

			diff.SetTableNamesFunc(cfg, func(ctx context.Context, handle string) ([]string, error) {
				if handle == tc.failFor {
					return nil, errz.Errorf("injected failure fetching table names for %s", handle)
				}
				return ru.MDCache.TableNames(ctx, handle)
			})

			src1, src2 := srcA, srcB
			if tc.reversed {
				src1, src2 = srcB, srcA
			}

			hasDiffs, err := diff.ExecTableDiff(ctx, cfg, src1, tc.tbl1, src2, tc.tbl2)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			if tc.wantErr != "" {
				require.Error(t, err, "diff must not pass as finding no differences")
				require.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantDiffs, hasDiffs)
		})
	}
}

// TestExecTableDiff_HealthyFetchesNoTableNames verifies that a table diff of
// tables that are found, and have metadata, doesn't fetch the sources' table
// names. They're needed only to tell a missing table from a listed table that
// can't be read, and fetching them costs a catalog query per source, which can
// be slow. See #1563.
func TestExecTableDiff_HealthyFetchesNoTableNames(t *testing.T) {
	testCases := []struct {
		name  string
		modes diff.Modes
	}{
		{name: "schema", modes: diff.Modes{Schema: true, RowCount: true}},
		{name: "data", modes: diff.Modes{Data: true}},
		{name: "all", modes: diff.Modes{Schema: true, RowCount: true, Data: true}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			// The tables differ in data and in row count, so that each mode
			// finds differences.
			newSrc := func(handle string, rows int) *source.Source {
				src := &source.Source{
					Handle:   handle,
					Type:     drivertype.SQLite,
					Location: "sqlite3://" + filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db"),
				}
				th.ExecSQL(src, "CREATE TABLE t (v INTEGER)")
				for i := range rows {
					th.ExecSQL(src, fmt.Sprintf("INSERT INTO t VALUES (%d)", 10*rows+i))
				}
				return src
			}
			srcA := newSrc("@healthy_a", 1)
			srcB := newSrc("@healthy_b", 2)

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			ru := th.Run()
			require.NoError(t, cli.FinishRunInit(ctx, ru))
			require.NoError(t, ru.Config.Collection.Add(srcA))
			require.NoError(t, ru.Config.Collection.Add(srcB))
			ru.Out = &bytes.Buffer{}

			pr := output.NewPrinting()
			modes := tc.modes
			cfg := &diff.Config{
				Run:         ru,
				Modes:       &modes,
				Lines:       3,
				Printing:    pr,
				Colors:      diffdoc.NewColors(),
				Concurrency: tuning.OptErrgroupLimit.Get(options.FromContext(ctx)),
			}
			cfg.RecordHunkWriter = diff.NewRecordHunkWriterAdapter(pr, tablew.NewRecordWriter, cfg.Lines)

			var fetches atomic.Int32
			diff.SetTableNamesFunc(cfg, func(ctx context.Context, handle string) ([]string, error) {
				fetches.Add(1)
				return ru.MDCache.TableNames(ctx, handle)
			})

			hasDiffs, err := diff.ExecTableDiff(ctx, cfg, srcA, "t", srcB, "t")
			require.NoError(t, err)
			require.True(t, hasDiffs)
			require.Equal(t, int32(0), fetches.Load(), "table names must not be fetched")
		})
	}
}

// TestExecTableDiff_InterruptedListingReturnsCause verifies that when a diff
// fails while another of its differs is fetching a source's table names, the
// fetch is interrupted, and the diff returns the failure, rather than waiting
// for the fetch, or reporting the interrupted fetch as the error. See #1563.
//
// With --all, the schema and data differs run concurrently. The schema
// differ can fetch the left source's table names, which stalls until its
// context is canceled. The right source's v is a SQLite view whose second
// row fails with an integer overflow and cancels the diff.
func TestExecTableDiff_InterruptedListingReturnsCause(t *testing.T) {
	t.Run("missing_table", func(t *testing.T) {
		testExecTableDiffInterruptedListing(t, "v", 0, false)
	})
	t.Run("peer_with_one_connection", func(t *testing.T) {
		// sqlite_schema is queryable without table metadata of its own, so
		// the schema differ must fall back to listing the tables.
		testExecTableDiffInterruptedListing(t, "sqlite_schema", 1, false)
	})
	t.Run("shared_pool_with_two_connections", func(t *testing.T) {
		testExecTableDiffInterruptedListing(t, "sqlite_schema", 2, true)
	})
}

func testExecTableDiffInterruptedListing(t *testing.T, leftTable string, rightMaxOpen int, sameSource bool) {
	t.Helper()

	dir := tu.TempDir(t)
	th := testh.New(t)

	newSrc := func(handle string, stmts ...string) *source.Source {
		src := &source.Source{
			Handle:   handle,
			Type:     drivertype.SQLite,
			Location: "sqlite3://" + filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db"),
		}
		for _, stmt := range stmts {
			th.ExecSQL(src, stmt)
		}
		return src
	}
	srcB := newSrc("@stall_b",
		"CREATE TABLE t (v INTEGER)",
		"INSERT INTO t VALUES (1), (2)",
		"CREATE VIEW v AS SELECT CASE WHEN v = 2 THEN abs(-9223372036854775807 - 1) ELSE v END AS x FROM t",
	)
	srcB.Options = options.Options{driver.OptConnMaxOpen.Key(): rightMaxOpen}
	srcA := srcB
	if !sameSource {
		srcA = newSrc("@stall_a", "CREATE TABLE keep (v INTEGER)")
	}

	ctx, cancel := context.WithTimeout(th.Context, 10*time.Second)
	defer cancel()

	ru := th.Run()
	require.NoError(t, cli.FinishRunInit(ctx, ru))
	require.NoError(t, ru.Config.Collection.Add(srcB))
	if !sameSource {
		require.NoError(t, ru.Config.Collection.Add(srcA))
	}
	ru.Out = &bytes.Buffer{}

	pr := output.NewPrinting()
	cfg := &diff.Config{
		Run:         ru,
		Modes:       &diff.Modes{Schema: true, RowCount: true, Data: true},
		Lines:       3,
		Printing:    pr,
		Colors:      diffdoc.NewColors(),
		Concurrency: tuning.OptErrgroupLimit.Get(options.FromContext(ctx)),
	}
	cfg.RecordHunkWriter = diff.NewRecordHunkWriterAdapter(pr, tablew.NewRecordWriter, cfg.Lines)

	diff.SetTableNamesFunc(cfg, func(ctx context.Context, handle string) ([]string, error) {
		if handle == srcA.Handle {
			<-ctx.Done()
			return nil, errz.Err(context.Cause(ctx))
		}
		return ru.MDCache.TableNames(ctx, handle)
	})

	_, err := diff.ExecTableDiff(ctx, cfg, srcA, leftTable, srcB, "v")
	require.NoError(t, ctx.Err(), "diff must complete, not block")
	require.Error(t, err)
	require.Contains(t, err.Error(), "integer overflow")
	require.NotContains(t, err.Error(), "listing the tables")
	require.False(t, errz.IsErrContext(err), "want the cause, not a context error: %v", err)
}

// TestExecTableDiff_StopQueryErrorNotDelayed verifies that with --stop, a data
// query error that the diff is certain to report is reported at once, rather
// than once the diff has read the other side up to it. Here the left table is
// missing, so its query waits for the left source's table names, which stall.
// The right query fails on a row that the diff must read before it could stop:
// the first row, which fails to scan, so that the query fails before it
// returns any results, or the second row, which overflows, with --stop 1. See
// #1602.
func TestExecTableDiff_StopQueryErrorNotDelayed(t *testing.T) {
	const stall = 10 * time.Second

	testCases := []struct {
		name    string
		right   []string
		wantErr string
	}{
		{
			name:    "first_row",
			right:   []string{"CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES ('bad')"},
			wantErr: `"bad"`,
		},
		{
			name: "second_row",
			right: []string{
				"CREATE TABLE t (v INTEGER)",
				"INSERT INTO t VALUES (1), (2)",
				"CREATE VIEW v AS SELECT CASE WHEN v = 2 THEN abs(-9223372036854775807 - 1) ELSE v END AS x FROM t",
			},
			wantErr: "integer overflow",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string, stmts ...string) *source.Source {
				src := &source.Source{
					Handle:   handle,
					Type:     drivertype.SQLite,
					Location: "sqlite3://" + filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db"),
				}
				for _, stmt := range stmts {
					th.ExecSQL(src, stmt)
				}
				return src
			}
			srcA := newSrc("@stall_a", "CREATE TABLE keep (v INTEGER)")
			srcB := newSrc("@stall_b", tc.right...)

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			ru := th.Run()
			require.NoError(t, cli.FinishRunInit(ctx, ru))
			require.NoError(t, ru.Config.Collection.Add(srcA))
			require.NoError(t, ru.Config.Collection.Add(srcB))
			ru.Out = &bytes.Buffer{}

			pr := output.NewPrinting()
			cfg := &diff.Config{
				Run:         ru,
				Modes:       &diff.Modes{Data: true},
				StopAfter:   1,
				Printing:    pr,
				Colors:      diffdoc.NewColors(),
				Concurrency: 1,
			}
			cfg.RecordHunkWriter = diff.NewRecordHunkWriterAdapter(pr, tablew.NewRecordWriter, cfg.Lines)

			diff.SetTableNamesFunc(cfg, func(ctx context.Context, handle string) ([]string, error) {
				if handle == srcA.Handle {
					select {
					case <-ctx.Done():
						return nil, errz.Err(context.Cause(ctx))
					case <-time.After(stall):
					}
				}
				return ru.MDCache.TableNames(ctx, handle)
			})

			start := time.Now()
			_, err := diff.ExecTableDiff(ctx, cfg, srcA, "v", srcB, "v")
			elapsed := time.Since(start)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Less(t, elapsed, stall/2, "the diff must not wait for the stalled fetch")
			require.ErrorContains(t, err, tc.wantErr)
			require.False(t, errz.IsErrContext(err), "want the cause, not a context error: %v", err)
		})
	}
}
