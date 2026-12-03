package diffdb_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/diffdb"
)

// recorder is a diffdb.TestingT that records failures instead of failing
// the enclosing test, so that the tests can assert on what Verify reports.
type recorder struct {
	errs []string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

// fakeDB is an in-memory table set whose snapshot function the tests drive.
type fakeDB struct {
	tbls []diffdb.Table
	err  error
}

func (f *fakeDB) snapshot(context.Context) ([]diffdb.Table, error) {
	if f.err != nil {
		return nil, f.err
	}
	return append([]diffdb.Table(nil), f.tbls...), nil
}

func (f *fakeDB) set(tbls ...diffdb.Table) {
	f.tbls = tbls
}

// errConnRefused stands in for an error from the database driver.
var errConnRefused = errors.New("connection refused")

func isScratch(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), "scratch_")
}

func TestChecker(t *testing.T) {
	actor := diffdb.Table{Name: "actor", RowCount: 200}
	film := diffdb.Table{Name: "film", RowCount: 1000}

	testCases := []struct {
		name    string
		after   []diffdb.Table
		created []string
		// wantErrs holds a substring of each expected failure, in order.
		// Empty means Verify must pass.
		wantErrs []string
	}{
		{
			name:  "unchanged",
			after: []diffdb.Table{actor, film},
		},
		{
			name:     "tracked_table_removed",
			after:    []diffdb.Table{actor},
			wantErrs: []string{"same set of tracked tables"},
		},
		{
			name:     "tracked_table_added",
			after:    []diffdb.Table{actor, film, {Name: "leftover"}},
			wantErrs: []string{"same set of tracked tables"},
		},
		{
			name:     "row_count_changed",
			after:    []diffdb.Table{{Name: "actor", RowCount: 201}, film},
			wantErrs: []string{"row count for {actor} is expected to be 200 but got 201"},
		},
		{
			name:  "ignored_table_churn",
			after: []diffdb.Table{actor, film, {Name: "scratch_other_test", RowCount: 3}},
		},
		{
			name:    "created_table_dropped",
			after:   []diffdb.Table{actor, film},
			created: []string{"scratch_mine"},
		},
		{
			name:     "created_table_still_exists",
			after:    []diffdb.Table{actor, film, {Name: "scratch_mine"}},
			created:  []string{"scratch_mine"},
			wantErrs: []string{"table {scratch_mine} was created by this test but still exists"},
		},
		{
			name:     "created_table_case_insensitive",
			after:    []diffdb.Table{actor, film, {Name: "SCRATCH_MINE"}},
			created:  []string{"scratch_mine"},
			wantErrs: []string{"table {scratch_mine} was created by this test but still exists"},
		},
		{
			name:    "created_and_tracked_both_fail",
			after:   []diffdb.Table{{Name: "actor", RowCount: 0}, film, {Name: "scratch_mine"}},
			created: []string{"scratch_mine"},
			wantErrs: []string{
				"row count for {actor}",
				"table {scratch_mine} was created by this test",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeDB{}
			db.set(actor, film, diffdb.Table{Name: "scratch_preexisting"})

			cfg := diffdb.Config{
				Name:     "@test",
				Snapshot: db.snapshot,
				Ignore:   isScratch,
			}
			if tc.created != nil {
				cfg.Created = func() []string { return tc.created }
			}

			c, err := diffdb.New(context.Background(), cfg)
			require.NoError(t, err)

			db.set(tc.after...)
			rec := &recorder{}
			ok := c.Verify(context.Background(), rec)

			require.Equal(t, len(tc.wantErrs) == 0, ok, "Verify result; errs: %v", rec.errs)
			require.Len(t, rec.errs, len(tc.wantErrs), "errs: %v", rec.errs)
			for i, want := range tc.wantErrs {
				require.Contains(t, rec.errs[i], want)
				require.Contains(t, rec.errs[i], "diffdb: @test")
			}
		})
	}
}

func TestChecker_NoIgnore(t *testing.T) {
	db := &fakeDB{}
	db.set(diffdb.Table{Name: "actor"})

	c, err := diffdb.New(context.Background(), diffdb.Config{Snapshot: db.snapshot})
	require.NoError(t, err)

	// With no Ignore func, every table is tracked, scratch-looking or not.
	db.set(diffdb.Table{Name: "actor"}, diffdb.Table{Name: "scratch_x"})
	rec := &recorder{}
	require.False(t, c.Verify(context.Background(), rec))
	require.Len(t, rec.errs, 1)
	require.Contains(t, rec.errs[0], "diffdb: should have the same set of tracked tables")
}

func TestNew_Errors(t *testing.T) {
	_, err := diffdb.New(context.Background(), diffdb.Config{})
	require.Error(t, err)

	db := &fakeDB{err: errConnRefused}
	_, err = diffdb.New(context.Background(), diffdb.Config{Name: "@test", Snapshot: db.snapshot})
	require.Error(t, err)
	require.Contains(t, err.Error(), "diffdb: @test: before snapshot")
	require.ErrorIs(t, err, errConnRefused)
}

func TestVerify_SnapshotError(t *testing.T) {
	db := &fakeDB{}
	db.set(diffdb.Table{Name: "actor"})

	c, err := diffdb.New(context.Background(), diffdb.Config{Name: "@test", Snapshot: db.snapshot})
	require.NoError(t, err)

	db.err = errConnRefused
	rec := &recorder{}
	require.False(t, c.Verify(context.Background(), rec))
	require.Len(t, rec.errs, 1)
	require.Contains(t, rec.errs[0], "diffdb: @test: after snapshot")
}
