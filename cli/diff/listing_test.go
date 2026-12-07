package diff_test

import (
	"bytes"
	"context"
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
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
)

// TestExecTableDiff_OneSideListingFails verifies a table diff when fetching
// one source's table names fails, and the other's succeeds. The failure on one
// side must not discard what the other side's table names say: a listed table
// that can't be read is still an error. And on the side whose table names are
// unknown, a table that isn't found can't be told apart from a listed table
// that can't be read, so the error from fetching the table names is reported,
// rather than diffing the table as empty. A table that is found on that side
// is diffed as usual, and so is a table that is confirmed absent on the other
// side. See #1563.
//
// The left source has a SQLite view, broken, whose underlying table was
// dropped, and a table t with one row. The right source has an empty table,
// empty, and a table t with two other rows, so t differs in data and in row
// count.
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
			wantErr: "listing the tables of @onelist_a failed: injected failure",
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
			wantErr: "listing the tables of @onelist_a failed: injected failure",
		},
		{
			name:    "schema_other_side_fails_absent",
			modes:   diff.Modes{Schema: true, RowCount: true},
			failFor: handleB, tbl1: "nope", tbl2: "t",
			wantDiffs: true,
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
			dir := t.TempDir()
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

			srcA := newSrc(handleA,
				"CREATE TABLE gone (v INTEGER)",
				"CREATE VIEW broken AS SELECT * FROM gone",
				"DROP TABLE gone",
				"CREATE TABLE t (v INTEGER)",
				"INSERT INTO t VALUES (1)",
			)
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

			var listedOK atomic.Bool
			diff.SetTableNamesFunc(cfg, func(ctx context.Context, handle string) ([]string, error) {
				if handle == tc.failFor {
					return nil, errz.Errorf("injected failure fetching table names for %s", handle)
				}
				names, err := ru.MDCache.TableNames(ctx, handle)
				if err == nil {
					listedOK.Store(true)
				}
				return names, err
			})

			src1, src2 := srcA, srcB
			if tc.reversed {
				src1, src2 = srcB, srcA
			}

			hasDiffs, err := diff.ExecTableDiff(ctx, cfg, src1, tc.tbl1, src2, tc.tbl2)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.True(t, listedOK.Load(), "the other side's table names must be fetched")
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
