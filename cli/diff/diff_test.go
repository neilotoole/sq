package diff_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/datasize"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDiff_Data_ReadOnly is a regression guard for the diff --data path
// opening sources read-only. The table-data comparison runs SLQ via a
// run.QueryContext; if its AccessMode is left at the ModeReadWrite
// default, DuckDB sources are opened read-write and take a write lock.
//
// The test makes the DuckDB file read-only on disk (0444), so a
// read-write open fails (DuckDB can't take a write lock on it) while a
// read-only open succeeds. diff is wholly read-only, so it must succeed.
func TestDiff_Data_ReadOnly(t *testing.T) {
	tu.SkipReadOnlyFileUnenforceable(t)
	th := testh.New(t)
	src := th.Source(sakila.Duck)
	path := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	// th.Source returns a per-test copy, so chmod-ing it is safe.
	require.NoError(t, os.Chmod(path, 0o444))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) }) // let TempDir cleanup remove it

	// Diff a table against itself: no differences (clean exit), but the
	// data path still opens the source and runs the row queries. With a
	// read-write open this fails on the 0444 file; read-only succeeds.
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("diff", "--data",
		src.Handle+".actor", src.Handle+".actor"),
		"sq diff --data must open the source read-only (no write lock)")
}

func TestDiff_OverviewRedactsResolvedLocation(t *testing.T) {
	const password = "${env:SYNTHETIC_DIFF_PASSWORD}"
	t.Setenv("SQ_TEST_DIFF_LOCATION", "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_a.db")+"?_auth_pass="+password)
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Hush().Add(
		source.Source{
			Handle:   "@test_a",
			Location: location.Parse(drivertype.SQLite, "${env:SQ_TEST_DIFF_LOCATION}"),
		},
		source.Source{
			Handle:   "@test_b",
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_b.db")),
		},
	)

	err := tr.Exec("diff", "--overview", "@test_a", "@test_b")
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err))
	require.Contains(t, tr.Out.String(), "?_auth_pass=xxxxx")
	require.NotContains(t, tr.Out.String(), password)
}

func TestSchemaDiff(t *testing.T) {
	th := testh.New(t)

	tr := testrun.New(th.Context, t, nil)
	_ = tr.Reset().Exec("config", "set", "debug.progress.force", "true")

	tr = tr.Add(
		source.Source{
			Handle:   "@test_a",
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_a.db")),
		},
		source.Source{
			Handle:   "@test_b",
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_b.db")),
		},
	)

	err := tr.Reset().Exec("diff", "@test_a", "@test_b", "--schema")

	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err), "should be exit code 1 on differences")
	fmt.Fprintln(os.Stdout, tr.Out.String())
}

// TestDiff_unsupportedFormat is a regression guard for the format validation
// that moved out of OptDiffDataFormat's (globally-shared) validFn into
// getDiffRecordWriter. diff renders data only for text-based formats; xlsx,
// raw, and the inspect-only mermaid-erd format must still be rejected with a
// clear error.
func TestDiff_unsupportedFormat(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(
		source.Source{
			Handle:   "@test_a",
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_a.db")),
		},
		source.Source{
			Handle:   "@test_b",
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_b.db")),
		},
	)

	for _, fm := range []string{"xlsx", "raw", "mermaid-erd"} {
		t.Run(fm, func(t *testing.T) {
			err := tr.Reset().Exec("diff", "@test_a", "@test_b", "--data", "-f", fm)
			require.Error(t, err)
			require.Contains(t, err.Error(), "diff does not support output format")
		})
	}
}

// TestDiff_usageErrorExitCode verifies that sq diff exits 2 on usage errors.
func TestDiff_usageErrorExitCode(t *testing.T) {
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(
		source.Source{
			Handle:   "@test_a",
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_a.db")),
		},
		source.Source{
			Handle:   "@test_b",
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+proj.Abs("cli/diff/testdata/sakila_b.db")),
		},
	)

	testCases := map[string][]string{
		"unknown_flag":        {"diff", "--bogus", "@test_a", "@test_b"},
		"one_arg":             {"diff", "@test_a"},
		"three_args":          {"diff", "@test_a", "@test_b", "@test_a"},
		"all_and_data":        {"diff", "--all", "--data", "@test_a", "@test_b"},
		"invalid_format":      {"diff", "--format=bogus", "@test_a", "@test_b"},
		"missing_pprof_value": {"diff", "@test_a", "@test_b", "--debug.pprof"},
	}
	for name, args := range testCases {
		t.Run(name, func(t *testing.T) {
			err := tr.Reset().Exec(args...)
			require.Error(t, err)
			require.Equal(t, 2, errz.ExitCode(err))
		})
	}

	t.Run("all_and_data_json", func(t *testing.T) {
		tr.Reset()
		err := tr.Exec("--error.format=json", "diff", "--all", "--data", "@test_a", "@test_b")
		require.Error(t, err)
		require.Equal(t, 2, errz.ExitCode(err))

		var diagnostic struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(tr.ErrOut.Bytes(), &diagnostic))
		require.Contains(t, diagnostic.Error, "[all data]")
	})
}

// TestDiff_Data_PKAlignScatteredInserts is the end-to-end gate for issue #947.
// It confirms that sq diff --data, when both tables share an integer primary
// key, reports exactly one clean "added" line per row that exists in the right
// table but is absent (at a scattered PK position) in the left table, rather
// than the positional cascade the pre-#947 code produced.
//
// Fixture: the Sakila actor table (actor_id INTEGER PRIMARY KEY, 200 rows).
// We delete 5 scattered actor_ids from a left-side copy, so the right-side
// (intact) copy has those 5 rows as scattered inserts.
func TestDiff_Data_PKAlignScatteredInserts(t *testing.T) {
	// wantAdded is the count of rows present in the right table but not in
	// the left table: exactly one per scattered actor_id we delete below.
	const wantAdded = 5

	th := testh.New(t)
	srcA := th.Source(sakila.SL3) // writable temp copy of sakila; handle @sakila_sl3

	// Remove 5 scattered rows from the left copy. After this, srcA.actor has
	// 195 rows, and the intact right copy has 5 extra rows at those scattered
	// PK positions, mirroring the payment-table scenario from issue #947.
	th.ExecSQL(srcA, "DELETE FROM actor WHERE actor_id IN (2, 4, 6, 8, 10)")
	require.Equal(t, int64(sakila.TblActorCount-wantAdded), th.RowCount(srcA, sakila.TblActor))

	// Build the right-side source: an intact copy of the original Sakila
	// fixture with all 200 actor rows.
	origPath := proj.Abs(sakila.PathSL3)
	dstPath := filepath.Join(tu.TempDir(t), "sakila_right.db")
	require.NoError(t, ioz.CopyFile(dstPath, origPath, true))
	srcB := source.Source{
		Handle:   "@test_right",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+dstPath),
	}

	// --unified 0 suppresses context so each diff line is exactly one data row
	// (no surrounding context), keeping the assertion count unambiguous.
	// --stop 0 disables truncation.
	tr := testrun.New(th.Context, t, nil).Hush().Add(*srcA).Add(srcB)
	err := tr.Exec(
		"diff", "--data", "--unified", "0", "--stop", "0",
		srcA.Handle+"."+sakila.TblActor,
		srcB.Handle+"."+sakila.TblActor,
	)

	// sq diff exits with code 1 when differences exist; that surfaces as a
	// non-nil error here.
	require.Error(t, err, "diff must report differences (exit code 1)")
	require.Equal(t, 1, errz.ExitCode(err), "sq diff exits 1 when differences exist")

	got := tr.Out.String()
	t.Log("diff output:\n" + got) // diagnostic: confirms clean adds in test log

	// Count added (+) and removed (-) data lines. Skip the file-header lines
	// (--- / +++) and hunk-header lines (@@ ... @@).
	var added, removed int
	for _, line := range strings.Split(got, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			// file header line, not a data row
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}

	t.Logf("added=%d removed=%d (want added=%d removed=0)", added, removed, wantAdded)

	// The critical assertion: PK-aware diff produces exactly wantAdded "+"
	// lines, one per scattered insert. The pre-#947 positional alignment
	// would have cascaded to ~190 diff lines for the same input.
	require.Equal(t, wantAdded, added,
		"PK-aware diff must report exactly one added line per scattered insert; "+
			"positional alignment would cascade to far more diff lines")
	require.Zero(t, removed,
		"no rows were removed from the right table; zero removed lines expected")
}

// TestDiff_Data_PKAlignDefaultContext is the default-context (3 lines) gate for
// issue #947. Unlike TestDiff_Data_PKAlignScatteredInserts, which pins
// --unified 0 (hiding the writer's mid-stream single-sided cascade behind the
// absence of context lines), this test runs with the DEFAULT context so that
// the unchanged neighbour rows of each scattered insert/delete are rendered.
//
// The bug it guards: the text/csv hunk writers pre-render only the non-nil
// records into per-side buffers, then walk the pairs scanning one line per
// non-equal pair WITHOUT checking which side is nil. A single-sided pair
// (added: Rec1()==nil, removed: Rec2()==nil) made the scanner consume the line
// belonging to a later pair, mislabeling an unchanged neighbour as a deletion
// or insertion and cascading down the hunk.
//
// We assert, for both the text and csv formats:
//   - ADDED scenario  (right has scattered rows the left lacks): exactly N "+"
//     lines, ZERO "-" lines, and unchanged neighbours appear as context lines.
//   - REMOVED scenario (left has scattered rows the right lacks): exactly N "-"
//     lines, ZERO "+" lines, neighbours as context.
func TestDiff_Data_PKAlignDefaultContext(t *testing.T) {
	// Scattered actor_ids, spaced far apart so each forms its own hunk with a
	// full 3-line context window on each side (no clamping, no hunk overlap).
	ids := []int{50, 100, 150}
	const wantN = 3

	for _, format := range []string{"text", "csv"} {
		format := format
		t.Run(format, func(t *testing.T) {
			t.Run("added", func(t *testing.T) {
				// Modified copy on the LEFT (missing the rows); intact copy on the
				// RIGHT. The right rows absent from the left are "added".
				added, removed, ctxLines := runDiffDefaultContext(t, format, ids, false)
				t.Logf("added=%d removed=%d context=%d (want added=%d removed=0)",
					added, removed, ctxLines, wantN)
				require.Equal(t, wantN, added,
					"PK-aware diff must report exactly one added line per scattered insert")
				require.Zero(t, removed,
					"no rows removed; the writer must not mislabel neighbours as deletions")
				require.Positive(t, ctxLines,
					"unchanged neighbours must render as context lines, not diff lines")
			})

			t.Run("removed", func(t *testing.T) {
				// Intact copy on the LEFT; modified copy (missing the rows) on the
				// RIGHT. The left rows absent from the right are "removed".
				added, removed, ctxLines := runDiffDefaultContext(t, format, ids, true)
				t.Logf("added=%d removed=%d context=%d (want removed=%d added=0)",
					added, removed, ctxLines, wantN)
				require.Equal(t, wantN, removed,
					"PK-aware diff must report exactly one removed line per scattered delete")
				require.Zero(t, added,
					"no rows added; the writer must not mislabel neighbours as insertions")
				require.Positive(t, ctxLines,
					"unchanged neighbours must render as context lines, not diff lines")
			})
		})
	}
}

// runDiffDefaultContext sets up an intact Sakila actor table and a modified
// copy with the given actor_ids deleted, then runs sq diff --data at the
// default context with the given output format. If intactLeft is true the
// intact copy is the left diff operand (so the deleted rows surface as
// removals); otherwise the modified copy is on the left (deleted rows surface
// as additions). It returns the count of "+" (added), "-" (removed), and " "
// (context) data lines, excluding the ---/+++ file headers and @@ hunk headers.
func runDiffDefaultContext(t *testing.T, format string, ids []int, intactLeft bool,
) (added, removed, ctxLines int) {
	t.Helper()
	th := testh.New(t)

	// modified: writable temp copy of sakila with the scattered rows deleted.
	srcMod := th.Source(sakila.SL3)
	idStrs := make([]string, len(ids))
	for i, id := range ids {
		idStrs[i] = strconv.Itoa(id)
	}
	th.ExecSQL(srcMod, "DELETE FROM actor WHERE actor_id IN ("+strings.Join(idStrs, ", ")+")")
	require.Equal(t, int64(sakila.TblActorCount-len(ids)), th.RowCount(srcMod, sakila.TblActor))

	// intact: fresh untouched copy of the sakila fixture (all 200 actor rows).
	origPath := proj.Abs(sakila.PathSL3)
	dstPath := filepath.Join(tu.TempDir(t), "sakila_intact.db")
	require.NoError(t, ioz.CopyFile(dstPath, origPath, true))
	srcIntact := source.Source{
		Handle:   "@test_intact",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+dstPath),
	}

	left, right := srcMod.Handle, srcIntact.Handle
	if intactLeft {
		left, right = srcIntact.Handle, srcMod.Handle
	}

	tr := testrun.New(th.Context, t, nil).Hush().Add(*srcMod).Add(srcIntact)
	args := []string{"diff", "--data", "--stop", "0"}
	if format != "text" {
		args = append(args, "-f", format)
	}
	args = append(args, left+"."+sakila.TblActor, right+"."+sakila.TblActor)

	err := tr.Exec(args...)
	require.Error(t, err, "diff must report differences (exit code 1)")
	require.Equal(t, 1, errz.ExitCode(err), "sq diff exits 1 when differences exist")

	got := tr.Out.String()
	t.Log("diff output:\n" + got)

	for _, line := range strings.Split(got, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			// file header line, not a data row
		case strings.HasPrefix(line, "@@"):
			// hunk header line, not a data row
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		case strings.HasPrefix(line, " "):
			ctxLines++
		}
	}
	return added, removed, ctxLines
}

// TestDiff_Data_PKAlignChangedAdjacent is the gate for the residual #947 writer
// bug where a CHANGED row that is adjacent (in PK order, same differing run) to
// an ADDED or REMOVED row had one of its diff lines silently dropped.
//
// The pre-fix text/csv writers rendered a contiguous run of differing pairs with
// TWO break-on-nil loops (a deletion loop emitting Rec1 lines and an insertion
// loop emitting Rec2 lines), then advanced the outer index by max(j,k)-1. When a
// single-sided pair (added: Rec1()==nil, removed: Rec2()==nil) preceded a changed
// pair in the same run, the corresponding loop broke at the single-sided pair and
// never reached the changed pair's line, and the index jump skipped it:
//
//   - changed adjacent to ADDED   → the changed row's "-old" line was dropped.
//   - changed adjacent to REMOVED → the changed row's "+new" line was dropped.
//
// We build a copied actor table where actor_id K is single-sided (deleted from
// one side) and the adjacent actor_id K+1 is changed (a non-key column set to a
// distinct sentinel on each side). We then assert the rendered diff contains BOTH
// the changed row's "-old" line (left sentinel) AND its "+new" line (right
// sentinel), for text AND csv.
func TestDiff_Data_PKAlignChangedAdjacent(t *testing.T) {
	const (
		k        = 50 // single-sided actor_id (added/removed)
		changeID = 51 // adjacent changed actor_id (k+1)
		leftSent = "LEFTSENT"
		rightSnt = "RIGHTSENT"
	)

	for _, format := range []string{"text", "csv"} {
		format := format
		t.Run(format, func(t *testing.T) {
			t.Run("added", func(t *testing.T) {
				// Modified copy on the LEFT: actor_id k deleted (so it surfaces as
				// "added" relative to the left), and the adjacent changed row set to
				// the left sentinel. Intact copy on the RIGHT with the right sentinel.
				got := runDiffChangedAdjacent(t, format,
					func(th *testh.Helper, left, right *source.Source) {
						th.ExecSQL(left, fmt.Sprintf(
							"DELETE FROM actor WHERE actor_id = %d", k,
						))
						th.ExecSQL(left, fmt.Sprintf(
							"UPDATE actor SET first_name = '%s' WHERE actor_id = %d", leftSent, changeID,
						))
						th.ExecSQL(right, fmt.Sprintf(
							"UPDATE actor SET first_name = '%s' WHERE actor_id = %d", rightSnt, changeID,
						))
					})

				requireHasDiffLine(t, got, "-", leftSent,
					"changed row's -old line (adjacent to an added row) must not be dropped")
				requireHasDiffLine(t, got, "+", rightSnt,
					"changed row's +new line must be present")
			})

			t.Run("removed", func(t *testing.T) {
				// Intact copy on the LEFT with the left sentinel. Modified copy on the
				// RIGHT: actor_id k deleted (so it surfaces as "removed"), adjacent
				// changed row set to the right sentinel.
				got := runDiffChangedAdjacent(t, format,
					func(th *testh.Helper, left, right *source.Source) {
						th.ExecSQL(right, fmt.Sprintf(
							"DELETE FROM actor WHERE actor_id = %d", k,
						))
						th.ExecSQL(right, fmt.Sprintf(
							"UPDATE actor SET first_name = '%s' WHERE actor_id = %d", rightSnt, changeID,
						))
						th.ExecSQL(left, fmt.Sprintf(
							"UPDATE actor SET first_name = '%s' WHERE actor_id = %d", leftSent, changeID,
						))
					})

				requireHasDiffLine(t, got, "-", leftSent,
					"changed row's -old line must be present")
				requireHasDiffLine(t, got, "+", rightSnt,
					"changed row's +new line (adjacent to a removed row) must not be dropped")
			})
		})
	}
}

// runDiffChangedAdjacent sets up two writable copies of the Sakila actor table
// (left @test_left, right @test_right), applies mutate to them, then runs
// sq diff --data at the default context with the given format and returns the
// rendered output.
func runDiffChangedAdjacent(t *testing.T, format string,
	mutate func(th *testh.Helper, left, right *source.Source),
) string {
	t.Helper()
	th := testh.New(t)

	srcLeft := th.Source(sakila.SL3) // writable temp copy

	// Build a second writable copy for the right operand.
	origPath := proj.Abs(sakila.PathSL3)
	dstPath := filepath.Join(tu.TempDir(t), "sakila_right.db")
	require.NoError(t, ioz.CopyFile(dstPath, origPath, true))
	srcRight := source.Source{
		Handle:   "@test_right",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+dstPath),
	}

	mutate(th, srcLeft, &srcRight)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*srcLeft).Add(srcRight)
	args := []string{"diff", "--data", "--stop", "0"}
	if format != "text" {
		args = append(args, "-f", format)
	}
	args = append(args, srcLeft.Handle+"."+sakila.TblActor, srcRight.Handle+"."+sakila.TblActor)

	err := tr.Exec(args...)
	require.Error(t, err, "diff must report differences (exit code 1)")
	require.Equal(t, 1, errz.ExitCode(err), "sq diff exits 1 when differences exist")

	got := tr.Out.String()
	t.Log("diff output:\n" + got)
	return got
}

// TestDiff_Data_PKAlignDifferentOrdinal is the cross-table PK ordinal regression
// test. It verifies that sq diff --data correctly aligns rows by PK when the PK
// column sits at different ordinal positions in the two tables.
//
//	left:  CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)  -- id at index 0
//	right: CREATE TABLE t (name TEXT, id INTEGER PRIMARY KEY)  -- id at index 1
//
// Pre-fix, collateByKey resolved PK column indexes from rs1 (left) only, then
// applied those same indexes to both sides. On the right table, index 0 is the
// name TEXT column, not id. compareIntKey cast rec2[0] to int64, got a string,
// and returned "PK value at index 0 in right record is string, want int64" →
// exit 2. Post-fix, keyIdxs are resolved independently per side (keyIdxs1=[0],
// keyIdxs2=[1]), so rec2[1] (the id column) is read correctly.
//
// With all three rows present on both sides, the PK merge pairs each id with
// its counterpart. Because the column order differs, record.Equal compares
// [id,name] vs [name,id] positionally and marks each pair as "changed" (not
// equal), so the diff exits 1 (differences exist), not 0. The critical
// assertion is that exit code is 1, NOT 2.
func TestDiff_Data_PKAlignDifferentOrdinal(t *testing.T) {
	const tbl = "t"

	th := testh.New(t)

	leftPath := filepath.Join(tu.TempDir(t), "left_ordinal.db")
	rightPath := filepath.Join(tu.TempDir(t), "right_ordinal.db")

	srcLeft := source.Source{
		Handle:   "@test_left",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+leftPath),
	}
	srcRight := source.Source{
		Handle:   "@test_right",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+rightPath),
	}

	// Left: id at column index 0.
	th.ExecSQL(&srcLeft, `CREATE TABLE "t" ("id" INTEGER PRIMARY KEY, "name" TEXT)`)
	th.ExecSQL(&srcLeft, `INSERT INTO "t" VALUES (1,'alice'), (2,'bob'), (3,'carol')`)

	// Right: id at column index 1 (name comes first).
	th.ExecSQL(&srcRight, `CREATE TABLE "t" ("name" TEXT, "id" INTEGER PRIMARY KEY)`)
	th.ExecSQL(&srcRight, `INSERT INTO "t" VALUES ('alice',1), ('bob',2), ('carol',3)`)

	// --unified 0 suppresses context so each diff line is exactly one data row.
	tr := testrun.New(th.Context, t, nil).Hush().Add(srcLeft, srcRight)
	err := tr.Exec(
		"diff", "--data", "--unified", "0", "--stop", "0",
		srcLeft.Handle+"."+tbl,
		srcRight.Handle+"."+tbl,
	)

	got := tr.Out.String()
	t.Log("diff output:\n" + got)

	// The tables differ (column order makes each row appear changed), so exit 1.
	// Pre-fix this would be exit 2 ("PK value ... is string, want int64").
	require.Error(t, err, "diff must report differences (column order makes rows appear changed)")
	require.Equal(t, 1, errz.ExitCode(err),
		"exit 2 means the PK index bug is still present; post-fix must exit 1")

	// Count added (+) and removed (-) data lines. With all three rows paired by
	// PK (same id values on both sides), there must be zero "added" and zero
	// "removed" lines. Each changed pair produces one "-" and one "+", so
	// added_diff_lines == removed_diff_lines == 3.
	var added, removed int
	for _, line := range strings.Split(got, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			// file header line
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	t.Logf("added=%d removed=%d (want added==removed==3, no single-sided pairs)", added, removed)
	require.Equal(t, 3, added,
		"each of the 3 changed pairs produces one + line; pre-fix exit 2 produces zero lines")
	require.Equal(t, 3, removed,
		"each of the 3 changed pairs produces one - line; miskeyed alignment would produce wrong counts")
	require.Equal(t, added, removed,
		"no rows are missing on either side: added and removed line counts must match")
}

// requireHasDiffLine asserts that got contains a diff data line beginning with
// the single-character prefix ("-" or "+") and containing substr, excluding the
// ---/+++ file-header lines.
func requireHasDiffLine(t *testing.T, got, prefix, substr, msg string) {
	t.Helper()
	header := prefix + prefix + prefix // "---" or "+++"
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, header) {
			continue // file header line, not a data row
		}
		if strings.HasPrefix(line, prefix) && strings.Contains(line, substr) {
			return
		}
	}
	t.Fatalf("%s: no %q data line containing %q found in diff output:\n%s", msg, prefix, substr, got)
}

// TestDiff_Data_PKAlignSpecialCharPK is an integration gate for the D-2A/D-2B
// bug class: dataQuery formerly emitted `.name` (unquoted) for PK column
// selectors, which broke when the PK column name contained an SLQ operator
// character (e.g., `+`). The fix always emits `."name"` (double-quoted).
//
// This test creates two SQLite tables whose INTEGER PRIMARY KEY column is
// named `my+id`, a name that causes `order_by(.my+id)` to be mis-parsed
// by the SLQ engine as `.my` with ascending direction (D-2A) or to abort with
// a syntax error (D-2B), depending on whether a column named `my` exists.
// Post-fix, `order_by(."my+id")` is emitted, the SLQ lexer recognises the
// quoted NAME token, and the diff engine correctly aligns rows by their PK.
func TestDiff_Data_PKAlignSpecialCharPK(t *testing.T) {
	const tbl = "items"

	th := testh.New(t)

	// Create two fresh SQLite databases with a table whose PK column name
	// contains '+', the SLQ sort-direction operator.
	leftPath := filepath.Join(tu.TempDir(t), "left.db")
	rightPath := filepath.Join(tu.TempDir(t), "right.db")

	srcLeft := source.Source{
		Handle:   "@test_left",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+leftPath),
	}
	srcRight := source.Source{
		Handle:   "@test_right",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+rightPath),
	}

	// Create the table on both sides with a PK column named "my+id".
	const createDDL = `CREATE TABLE "items" ("my+id" INTEGER PRIMARY KEY, val TEXT)`
	th.ExecSQL(&srcLeft, createDDL)
	th.ExecSQL(&srcRight, createDDL)

	// Left: rows 1, 3, 4 (missing row 2).
	th.ExecSQL(&srcLeft, `INSERT INTO "items" VALUES (1,'a'), (3,'c'), (4,'d')`)
	// Right: rows 1, 2, 3, 4 (row 2 is the scattered-insert that should appear as "added").
	th.ExecSQL(&srcRight, `INSERT INTO "items" VALUES (1,'a'), (2,'b'), (3,'c'), (4,'d')`)

	// --unified 0 suppresses context rows so each diff line is exactly one data
	// row, keeping the assertion count unambiguous.
	tr := testrun.New(th.Context, t, nil).Hush().Add(srcLeft, srcRight)
	err := tr.Exec(
		"diff", "--data", "--unified", "0", "--stop", "0",
		srcLeft.Handle+"."+tbl,
		srcRight.Handle+"."+tbl,
	)

	require.Error(t, err, "diff must report differences (exit code 1)")
	require.Equal(t, 1, errz.ExitCode(err),
		"sq diff exits 1 when differences exist; exit 2 indicates a query error "+
			"(likely a misquoted order_by selector)")

	got := tr.Out.String()
	t.Log("diff output:\n" + got)

	var added, removed int
	for _, line := range strings.Split(got, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			// file header: skip
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}

	t.Logf("added=%d removed=%d (want added=1 removed=0)", added, removed)
	require.Equal(t, 1, added,
		"PK-aware diff must report exactly one added row for the scattered PK value; "+
			"a misquoted selector silently misaligns rows or aborts with exit 2")
	require.Zero(t, removed,
		"no rows were removed from the right table; zero removed lines expected")
}

// TestDiff_Data_NullablePKFallsBack verifies that a table whose integer
// primary key can hold NULL falls back to positional alignment instead of
// aborting. SQLite allows NULL in a primary key column that isn't the rowid
// alias, such as "id INT PRIMARY KEY". Key-aware merging can't order or compare
// a NULL key, so before the fix the diff failed with exit code 2 ("PK value
// ... is <nil>, want int64").
//
// The complementary case, an "INTEGER PRIMARY KEY" rowid alias without an
// explicit NOT NULL still getting key-aware alignment, is covered by
// TestDiff_Data_PKAlignSpecialCharPK.
func TestDiff_Data_NullablePKFallsBack(t *testing.T) {
	const tbl = "items"

	th := testh.New(t)
	srcLeft := source.Source{
		Handle:   "@test_left",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "left.db")),
	}
	srcRight := source.Source{
		Handle:   "@test_right",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "right.db")),
	}

	const createDDL = `CREATE TABLE "items" (id INT PRIMARY KEY, val TEXT)`
	th.ExecSQL(&srcLeft, createDDL)
	th.ExecSQL(&srcRight, createDDL)
	th.ExecSQL(&srcLeft, `INSERT INTO "items" VALUES (1,'a'), (NULL,'z'), (3,'c')`)
	th.ExecSQL(&srcRight, `INSERT INTO "items" VALUES (1,'a'), (2,'b'), (3,'c')`)

	tr := testrun.New(th.Context, t, nil).Hush().Add(srcLeft, srcRight)
	err := tr.Exec(
		"diff", "--data", "--stop", "0",
		srcLeft.Handle+"."+tbl,
		srcRight.Handle+"."+tbl,
	)

	got := tr.Out.String()
	t.Log("diff output:\n" + got)

	require.Error(t, err, "diff must report differences (exit code 1)")
	require.Equal(t, 1, errz.ExitCode(err),
		"sq diff exits 1 when differences exist; exit 2 means the diff aborted")
	require.Contains(t, got, "rows aligned by position",
		"a nullable primary key must fall back to positional alignment")
}

// runSQLiteDiff creates the table t in two fresh SQLite databases, using
// ddlLeft and ddlRight, fills each with its insert statement, and runs
// "sq diff --data" on the two tables with the extra args. It returns the
// output and the error from the run.
func runSQLiteDiff(t *testing.T, ddlLeft, ddlRight, insertLeft, insertRight string,
	args ...string,
) (string, error) {
	t.Helper()
	return runSQLiteDiffOpts(t, nil, ddlLeft, ddlRight, insertLeft, insertRight, args...)
}

// runSQLiteDiffOpts is runSQLiteDiff, with each of opts set in the config.
func runSQLiteDiffOpts(t *testing.T, opts map[string]any,
	ddlLeft, ddlRight, insertLeft, insertRight string, args ...string,
) (string, error) {
	t.Helper()

	th := testh.New(t)
	srcLeft := source.Source{
		Handle:   "@test_left",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "left.db")),
	}
	srcRight := source.Source{
		Handle:   "@test_right",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "right.db")),
	}
	th.ExecSQL(&srcLeft, ddlLeft)
	th.ExecSQL(&srcRight, ddlRight)
	th.ExecSQL(&srcLeft, insertLeft)
	th.ExecSQL(&srcRight, insertRight)

	tr := testrun.New(th.Context, t, nil).Hush().Add(srcLeft, srcRight)
	if _, ok := opts["monochrome"]; ok {
		tr.UseColorEnv()
	}
	for k, v := range opts {
		tr.Run.Config.Options[k] = v
	}
	cmdArgs := append([]string{"diff", "--data"}, args...)
	cmdArgs = append(cmdArgs, srcLeft.Handle+".t", srcRight.Handle+".t")
	err := tr.Exec(cmdArgs...)
	got := tr.Out.String()
	t.Log("diff output:\n" + got)
	return got, err
}

// TestDiff_Data_TextMultilineValue verifies that the text format prints every
// line of a row that has a value with newlines, each with the row's prefix, and
// that the rows after it are still the right ones.
func TestDiff_Data_TextMultilineValue(t *testing.T) {
	const (
		ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT, w TEXT)`
		// The column has another name, so each table's rows are rendered on
		// their own, with their own column widths.
		ddlRenamed = `CREATE TABLE t (id INTEGER PRIMARY KEY, v2 TEXT, w TEXT)`
		l123       = `'l1'||char(10)||'l2'||char(10)||'l3'`
		insertLeft = `INSERT INTO t VALUES (1,'a','x'),(2,` + l123 + `,'x'),(3,'c','x'),(4,'d','x'),(5,'e','x')`
	)

	testCases := []struct {
		name        string
		insertRight string
		want        []string
	}{
		{
			name:        "multiline_context",
			insertRight: `INSERT INTO t VALUES (1,'a','x'),(2,` + l123 + `,'x'),(3,'c','x'),(4,'D','x'),(5,'e','x')`,
			want: []string{
				"@@ -1,5 +1,5 @@",
				" 1  a       x",
				" 2  l1      x",
				"    l2",
				"    l3",
				" 3  c       x",
				"-4  d       x",
				"+4  D       x",
				" 5  e       x",
			},
		},
		{
			// The value has a different number of lines in each table, and one
			// of the lines is empty. Rows are also removed and added.
			name: "multiline_change",
			insertRight: `INSERT INTO t VALUES (1,'a','x'),(2,'l1'||char(10)||char(10)||'l3'||char(10)||'l4','x'),` +
				`(4,'d','x'),(5,'e','x'),(6,'m'||char(10)||'n','x')`,
			want: []string{
				"@@ -1,5 +1,5 @@",
				" 1  a       x",
				"-2  l1      x",
				"-   l2",
				"-   l3",
				"-3  c       x",
				"+2  l1      x",
				"+",
				"+   l3",
				"+   l4",
				" 4  d       x",
				" 5  e       x",
				"+6  m       x",
				"+   n",
			},
		},
	}

	for _, tc := range testCases {
		for name, ddlRight := range map[string]string{"same_columns": ddl, "renamed_column": ddlRenamed} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				got, err := runSQLiteDiff(t, ddl, ddlRight, insertLeft, tc.insertRight, "--format", "text")
				require.Error(t, err)
				require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)
				lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
				require.Greater(t, len(lines), 2)
				require.Equal(t, tc.want, lines[2:])
			})
		}
	}
}

// TestDiff_Data_CSVMultilineValue verifies that the csv and tsv formats give
// each line of a row the row's prefix, if a value has newlines. A line of a
// value can itself start with "+" or "-".
func TestDiff_Data_CSVMultilineValue(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT, w TEXT)`

	got := map[string][]string{}
	for _, format := range []string{"csv", "tsv"} {
		out, err := runSQLiteDiff(t, ddl, ddl,
			`INSERT INTO t VALUES (1,'l1'||char(10)||'+l2','x'),(2,'b'||char(10)||char(10)||'c','x'),(3,'d','x')`,
			`INSERT INTO t VALUES (1,'l1'||char(10)||'+l2','x'),(2,'b'||char(10)||'-C','x'),(3,'d','x'),`+
				`(4,'m'||char(10)||'n','x')`,
			"--format", format)
		require.Error(t, err)
		require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		require.Greater(t, len(lines), 2)
		got[format] = lines[2:]
	}

	want := []string{
		"@@ -1,3 +1,4 @@",
		` 1,"l1`,
		` +l2",x`,
		`-2,"b`,
		`-`,
		`-c",x`,
		`+2,"b`,
		`+-C",x`,
		` 3,d,x`,
		`+4,"m`,
		`+n",x`,
	}
	require.Equal(t, want, got["csv"])
	for i := range want[1:] {
		want[i+1] = strings.ReplaceAll(want[i+1], ",", "\t")
	}
	require.Equal(t, want, got["tsv"])
}

// TestDiff_Data_TextColumnWidths verifies that the text format gives both sides
// the same column widths if the tables have the same columns, so that a changed
// value is easy to compare. If the columns differ, each side has its own widths.
func TestDiff_Data_TextColumnWidths(t *testing.T) {
	const (
		ddl         = `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT, w TEXT)`
		ddlRenamed  = `CREATE TABLE t (id INTEGER PRIMARY KEY, v2 TEXT, w TEXT)`
		insertLeft  = `INSERT INTO t VALUES (1,'a','x'),(2,'b','x')`
		insertRight = `INSERT INTO t VALUES (1,'a','x'),(2,'wider','x')`
	)

	testCases := []struct {
		name     string
		ddlRight string
		want     []string
	}{
		{
			name:     "same_columns",
			ddlRight: ddl,
			want:     []string{" 1  a      x", "-2  b      x", "+2  wider  x"},
		},
		{
			name:     "renamed_column",
			ddlRight: ddlRenamed,
			want:     []string{" 1  a  x", "-2  b  x", "+2  wider  x"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runSQLiteDiff(t, ddl, tc.ddlRight, insertLeft, insertRight, "--format", "text")
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)
			lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
			require.Greater(t, len(lines), 3)
			require.Equal(t, tc.want, lines[3:])
		})
	}
}

// TestDiff_Data_TextLongValue verifies that the text format prints a row that's
// longer than the scan buffer limit, and the rows after it. The writer used to
// read the rendered rows with a scanner, which stopped at such a row.
func TestDiff_Data_TextLongValue(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`
	long := strings.Repeat("z", 9000)
	got, err := runSQLiteDiffOpts(t,
		map[string]any{scannerz.OptScanBufLimit.Key(): datasize.MustParseString("8KB")}, ddl, ddl,
		`INSERT INTO t VALUES (1,'a'),(2,'`+long+`'),(3,'c')`,
		`INSERT INTO t VALUES (1,'a'),(2,'`+long+`'),(3,'C')`,
		"--format", "text")
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)
	require.Contains(t, got, "\n 1  a\n 2  "+long+"\n-3  c\n+3  C\n")
}

// TestDiff_Data_NoColorFragments verifies that a data diff larger than
// 32 KiB leaves no fragments of color sequences at the start of lines when
// the output is not a color terminal (issue #1780). The text, csv and tsv
// diff writers used to emit color sequences even with color off; the strip
// writer removed them per Write call, so a sequence split across the
// 32 KiB io.Copy chunks in the differ leaked its tail as text. Every output
// line must start with a space, +, - or @, and no line may contain ESC.
func TestDiff_Data_NoColorFragments(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, n INTEGER, v TEXT)`
	gen := func(side string) string {
		return `WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 15999) ` +
			`INSERT INTO t(id, n, v) SELECT i, i % 200, '` + side + `' || i FROM s`
	}

	for _, format := range []string{"text", "csv", "tsv"} {
		t.Run(format, func(t *testing.T) {
			th := testh.New(t)
			srcLeft := source.Source{
				Handle:   "@test_left",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "left.db")),
			}
			srcRight := source.Source{
				Handle:   "@test_right",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "right.db")),
			}
			th.ExecSQL(&srcLeft, ddl)
			th.ExecSQL(&srcRight, ddl)
			th.ExecSQL(&srcLeft, gen("left"))
			th.ExecSQL(&srcRight, gen("right"))

			tr := testrun.New(th.Context, t, nil).Hush().Add(srcLeft, srcRight)
			err := tr.Exec("diff", "--data", "--stop", "0", "--format", format,
				srcLeft.Handle+".t", srcRight.Handle+".t")
			require.Error(t, err, "diff must report differences")
			require.Equal(t, 1, errz.ExitCode(err))

			got := tr.Out.String()
			require.NotContains(t, got, "\x1b", "format %s output must contain no escape sequences", format)
			for i, line := range strings.Split(got, "\n") {
				if line == "" {
					continue
				}
				require.Contains(t, " +-@", line[:1],
					"format %s line %d starts with a color fragment: %q", format, i+1, line)
			}
		})
	}
}

// diffDataLines returns the "+" and "-" data lines of a diff, excluding the
// ---/+++ file header lines.
func diffDataLines(got string) []string {
	var lines []string
	for _, line := range strings.Split(got, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-"):
			lines = append(lines, line)
		}
	}
	return lines
}

// TestDiff_Data_PKAlignSortsRows verifies that the key-aware path really sorts
// the rows of each side by key. The key is an indexed INT NOT NULL PRIMARY
// KEY, not a rowid alias, so SQLite returns the rows of a plain scan in
// insertion order, and each side inserts its rows in a different order. If
// the ORDER BY were dropped or ineffective, the merge would read unsorted
// rows and report rows that are in both tables as added and removed. The key
// column name has a space in it, which must survive the SLQ order_by.
func TestDiff_Data_PKAlignSortsRows(t *testing.T) {
	const ddl = `CREATE TABLE t ("my id" INT NOT NULL PRIMARY KEY, val TEXT)`
	got, err := runSQLiteDiff(t, ddl, ddl,
		`INSERT INTO t VALUES (3,'c'), (1,'a'), (4,'d')`,
		`INSERT INTO t VALUES (4,'d'), (2,'b'), (1,'a'), (3,'c')`,
		"--unified", "0", "--stop", "0", "--format", "csv",
	)
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err))
	require.NotContains(t, got, "rows aligned by position")
	require.Equal(t, []string{"+2,b"}, diffDataLines(got))
}

// TestDiff_Data_ChangeAfterTimeOrDecimal verifies that a change in a column
// that comes after a time or decimal column with matching values is reported.
// record.Equal returned as soon as it compared a time or decimal field, so the
// columns after it were never compared, and the diff reported no change and
// exited 0. Both the key-aware and the positional row alignment are covered.
// See #1775.
func TestDiff_Data_ChangeAfterTimeOrDecimal(t *testing.T) {
	testCases := []struct {
		name       string
		ddl        string
		left       string
		rite       string
		want       []string
		positional bool
	}{
		{
			name: "time_keyed",
			ddl:  `CREATE TABLE t (id INTEGER PRIMARY KEY, ts DATETIME, v TEXT)`,
			left: `INSERT INTO t VALUES (1, '2024-01-01 00:00:00', 'x')`,
			rite: `INSERT INTO t VALUES (1, '2024-01-01 00:00:00', 'y')`,
			want: []string{"-1,2024-01-01T00:00:00Z,x", "+1,2024-01-01T00:00:00Z,y"},
		},
		{
			name:       "time_positional",
			ddl:        `CREATE TABLE t (id INTEGER, ts DATETIME, v TEXT)`,
			left:       `INSERT INTO t VALUES (1, '2024-01-01 00:00:00', 'x')`,
			rite:       `INSERT INTO t VALUES (1, '2024-01-01 00:00:00', 'y')`,
			want:       []string{"-1,2024-01-01T00:00:00Z,x", "+1,2024-01-01T00:00:00Z,y"},
			positional: true,
		},
		{
			name: "decimal_keyed",
			ddl:  `CREATE TABLE t (id INTEGER PRIMARY KEY, n DECIMAL(10,2), v TEXT)`,
			left: `INSERT INTO t VALUES (1, 1.5, 'x')`,
			rite: `INSERT INTO t VALUES (1, 1.5, 'y')`,
			want: []string{"-1,1.5,x", "+1,1.5,y"},
		},
		{
			name:       "decimal_positional",
			ddl:        `CREATE TABLE t (id INTEGER, n DECIMAL(10,2), v TEXT)`,
			left:       `INSERT INTO t VALUES (1, 1.5, 'x')`,
			rite:       `INSERT INTO t VALUES (1, 1.5, 'y')`,
			want:       []string{"-1,1.5,x", "+1,1.5,y"},
			positional: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runSQLiteDiff(t, tc.ddl, tc.ddl, tc.left, tc.rite,
				"--unified", "0", "--stop", "0", "--format", "csv",
			)
			require.Error(t, err, "the diff must report the change in v")
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
			require.Equal(t, tc.want, diffDataLines(got))
			// "aligned by position" matches both positional notes, with and
			// without the rows sorted first.
			if tc.positional {
				require.Contains(t, got, "aligned by position")
			} else {
				require.NotContains(t, got, "aligned by position")
			}
		})
	}
}

// TestDiff_Data_TimeOffsetChange verifies that a time value whose UTC offset
// changed, at the same instant, is reported. The two values print differently,
// but record.Equal compared only the instant and the location name, and a
// fixed offset parsed from text has no name, so the diff reported no change
// and exited 0. See #1843.
func TestDiff_Data_TimeOffsetChange(t *testing.T) {
	want := []string{"-1,2024-01-01T12:00:00+01:00", "+1,2024-01-01T13:00:00+02:00"}
	testCases := []struct {
		name       string
		ddl        string
		positional bool
	}{
		{name: "keyed", ddl: `CREATE TABLE t (id INTEGER PRIMARY KEY, ts DATETIME)`},
		{name: "positional", ddl: `CREATE TABLE t (id INTEGER, ts DATETIME)`, positional: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runSQLiteDiff(t, tc.ddl, tc.ddl,
				`INSERT INTO t VALUES (1, '2024-01-01T12:00:00+01:00')`,
				`INSERT INTO t VALUES (1, '2024-01-01T13:00:00+02:00')`,
				"--unified", "0", "--stop", "0", "--format", "csv",
			)
			require.Error(t, err, "the diff must report the change in ts")
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
			require.Equal(t, want, diffDataLines(got))
			if tc.positional {
				require.Contains(t, got, "aligned by position")
			} else {
				require.NotContains(t, got, "aligned by position")
			}
		})
	}
}

// diffDataFormats are the formats that TestDiff_Data_SubsecondChange runs
// the diff in. Text, CSV and TSV have their own diff writers, and the rest
// go through the diff.RecordHunkWriter adapter.
var diffDataFormats = []string{
	"text", "csv", "tsv", "json", "jsona", "jsonl", "yaml", "markdown", "html", "xml",
}

// TestDiff_Data_SubsecondChange verifies that a change of less than a second
// in a datetime value is reported in every format, with the same exit
// status. By default, the diff renders the fractional seconds, so the change
// is visible. If format.datetime is set to a format without fractional
// seconds, the changed record renders the same on both sides, but the diff
// still prints it as removed and added, and exits 1.
func TestDiff_Data_SubsecondChange(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, ts DATETIME)`
	const insertLeft = `INSERT INTO t VALUES (1, '2024-01-01T12:00:00.100Z')`
	const insertRight = `INSERT INTO t VALUES (1, '2024-01-01T12:00:00.200Z')`

	for _, fm := range diffDataFormats {
		t.Run(fm, func(t *testing.T) {
			t.Run("default", func(t *testing.T) {
				got, err := runSQLiteDiff(t, ddl, ddl, insertLeft, insertRight,
					"--unified", "0", "--format", fm,
				)
				require.Error(t, err, "the diff must report the change in ts")
				require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
				require.Contains(t, got, "2024-01-01T12:00:00.1Z")
				require.Contains(t, got, "2024-01-01T12:00:00.2Z")
			})

			t.Run("format.datetime=RFC3339", func(t *testing.T) {
				got, err := runSQLiteDiffOpts(t, map[string]any{"format.datetime": "RFC3339"},
					ddl, ddl, insertLeft, insertRight,
					"--unified", "0", "--format", fm,
				)
				require.Error(t, err, "the diff must report the change in ts")
				require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
				require.NotContains(t, got, ".1Z")

				// The removed and added lines are identical.
				var removed, added []string
				for _, line := range diffDataLines(got) {
					if strings.HasPrefix(line, "-") {
						removed = append(removed, line[1:])
					} else {
						added = append(added, line[1:])
					}
				}
				require.NotEmpty(t, removed)
				require.Equal(t, removed, added)
				require.Contains(t, strings.Join(removed, "\n"), "2024-01-01T12:00:00Z")
			})
		})
	}
}

// TestDiff_Data_HiddenChangeHunk verifies how a format other than text, CSV
// and TSV prints a hunk with a changed record that renders the same in both
// tables, here because format.datetime omits fractional seconds. The hunk
// prints each run of changed records, as removed and then added, under a
// header that gives the run's first row and number of lines, and leaves out
// the unchanged records: here, the context records, and those between runs.
func TestDiff_Data_HiddenChangeHunk(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT, ts DATETIME)`
	const insert = `INSERT INTO t VALUES `
	val := func(id, name, ms string) string {
		return "(" + id + ", '" + name + "', '2024-01-01 12:00:00." + ms + "')"
	}
	row := func(sign, id, name string) string {
		return sign + `{"id": ` + id + `, "name": "` + name + `", "ts": "2024-01-01T12:00:00Z"}`
	}
	insertLeft := insert + strings.Join([]string{
		val("1", "a", "100"), val("2", "b", "100"), val("3", "c", "100"),
		val("4", "d", "100"), val("5", "e", "100"), val("6", "f", "100"),
	}, ", ")

	testCases := []struct {
		name        string
		format      string // Defaults to jsonl.
		insertRight string
		lines       string
		wantHeaders []string
		want        []string // If nil, not checked.
	}{
		{
			name: "hidden_only",
			insertRight: insert + strings.Join([]string{
				val("1", "a", "100"), val("2", "b", "100"), val("3", "c", "100"),
				val("4", "d", "100"), val("5", "e", "200"), val("6", "f", "100"),
			}, ", "),
			lines:       "3",
			wantHeaders: []string{"@@ -5 +5 @@"},
			want:        []string{row("-", "5", "e"), row("+", "5", "e")},
		},
		{
			name: "hidden_and_visible_adjacent",
			insertRight: insert + strings.Join([]string{
				val("1", "a", "100"), val("2", "b", "100"), val("3", "c", "100"),
				val("4", "D", "100"), val("5", "e", "200"), val("6", "f", "100"),
			}, ", "),
			lines:       "0",
			wantHeaders: []string{"@@ -4,2 +4,2 @@"},
			want: []string{
				row("-", "4", "d"), row("-", "5", "e"),
				row("+", "4", "D"), row("+", "5", "e"),
			},
		},
		{
			name: "hidden_and_visible_apart",
			insertRight: insert + strings.Join([]string{
				val("1", "a", "100"), val("2", "B", "100"), val("3", "c", "100"),
				val("4", "d", "100"), val("5", "e", "200"), val("6", "f", "100"),
			}, ", "),
			lines:       "3",
			wantHeaders: []string{"@@ -2 +2 @@", "@@ -5 +5 @@"},
			want: []string{
				row("-", "2", "b"), row("+", "2", "B"),
				row("-", "5", "e"), row("+", "5", "e"),
			},
		},
		{
			// In json, each record is several lines, which the headers count,
			// so the headers also give the rows.
			name:   "hidden_and_visible_apart_json",
			format: "json",
			insertRight: insert + strings.Join([]string{
				val("1", "a", "100"), val("2", "B", "100"), val("3", "c", "100"),
				val("4", "d", "100"), val("5", "e", "200"), val("6", "f", "100"),
			}, ", "),
			lines:       "3",
			wantHeaders: []string{"@@ -2,7 +2,7 @@ row 2", "@@ -5,7 +5,7 @@ row 5"},
		},
		{
			// Row 3 is removed, so the row numbers after it differ.
			name:   "hidden_with_removed_and_added_json",
			format: "json",
			insertRight: insert + strings.Join([]string{
				val("1", "a", "100"), val("2", "b", "100"),
				val("4", "d", "100"), val("5", "e", "200"), val("6", "f", "100"), val("7", "g", "100"),
			}, ", "),
			lines: "3",
			wantHeaders: []string{
				"@@ -3,7 +2,0 @@ row 3 left",
				"@@ -5,7 +5,7 @@ row 5 left, 4 right",
				"@@ -6,0 +7,7 @@ row 6 right",
			},
		},
		{
			name: "hidden_with_removed_and_added",
			insertRight: insert + strings.Join([]string{
				val("1", "a", "100"), val("2", "b", "100"),
				val("4", "d", "200"), val("5", "e", "100"), val("6", "f", "100"), val("7", "g", "100"),
			}, ", "),
			lines:       "3",
			wantHeaders: []string{"@@ -3,2 +3 @@", "@@ -6,0 +7 @@"},
			want: []string{
				row("-", "3", "c"), row("-", "4", "d"), row("+", "4", "d"),
				row("+", "7", "g"),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.format == "" {
				tc.format = "jsonl"
			}
			got, err := runSQLiteDiffOpts(t, map[string]any{"format.datetime": "RFC3339"},
				ddl, ddl, insertLeft, tc.insertRight,
				"--unified", tc.lines, "--stop", "0", "--format", tc.format,
			)
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
			require.Equal(t, tc.wantHeaders, parseHunkHeaders(got))
			if tc.want != nil {
				require.Equal(t, tc.want, diffDataLines(got))
			}
		})
	}
}

func TestDiff_Data_ColoredLongLines(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")

	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT, ts DATETIME)`
	const insert = `INSERT INTO t VALUES `
	payload := strings.Repeat("x", 500)
	val := func(id int, name, ms string) string {
		return fmt.Sprintf("(%d, '%s', '2024-01-01 12:00:00.%s')", id, name, ms)
	}
	row := func(sign string, id int, name string) string {
		return fmt.Sprintf(`%s{"id": %d, "name": %q, "ts": "2024-01-01T12:00:00Z"}`, sign, id, name)
	}
	insertLeft := insert + val(1, "before", "100") + ", " + val(2, payload, "100")
	opts := map[string]any{
		"format.datetime":          "RFC3339",
		"monochrome":               false,
		"tuning.scan-buffer-limit": "256B",
	}

	for _, tc := range []struct {
		name, rightName, rightMS string
	}{
		{name: "hidden_timestamp_change", rightName: payload, rightMS: "200"},
		{name: "visible_text_change", rightName: payload + " changed", rightMS: "100"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			insertRight := insert + val(1, "after", "100") + ", " + val(2, tc.rightName, tc.rightMS)
			got, err := runSQLiteDiffOpts(t, opts, ddl, ddl, insertLeft, insertRight,
				"--unified", "0", "--stop", "0", "--format", "jsonl")
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)
			require.Regexp(t, `\x1b\[[0-9;]*m[-+]\{`, got, "the diff data should be colored")
			require.Equal(t, []string{
				row("-", 1, "before"), row("-", 2, payload),
				row("+", 1, "after"), row("+", 2, tc.rightName),
			}, diffDataLines(string(colorz.Strip([]byte(got)))))
		})
	}
}

// TestDiff_Data_ColoredRows verifies that the text, csv and tsv formats color
// each hunk header and data line when color is on. TestDiff_Data_NoColorFragments
// covers the same formats with color off.
func TestDiff_Data_ColoredRows(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")

	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`
	const insertLeft = `INSERT INTO t VALUES (1, 'same'), (2, 'before')`
	const insertRight = `INSERT INTO t VALUES (1, 'same'), (2, 'after')`
	opts := map[string]any{"monochrome": false}

	for _, format := range []string{"text", "csv", "tsv"} {
		t.Run(format, func(t *testing.T) {
			got, err := runSQLiteDiffOpts(t, opts, ddl, ddl, insertLeft, insertRight,
				"--stop", "0", "--format", format)
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)

			const seq = `\x1b\[[0-9;]+m`
			for _, content := range []string{`@@ .+ @@`, ` 1.+same`, `-2.+before`, `\+2.+after`} {
				require.Regexp(t, `(?m)^`+seq+content+` *`+seq+`$`, got)
			}
		})
	}
}

// TestDiff_Data_ColoredHunkRows verifies that the rows in a hunk header have
// the color of a hunk comment, in the first header of a group of rows and in
// the later ones.
func TestDiff_Data_ColoredHunkRows(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")

	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`
	got, err := runSQLiteDiffOpts(t, map[string]any{"monochrome": false}, ddl, ddl,
		`INSERT INTO t VALUES (1, 'a'), (2, 'b')`,
		`INSERT INTO t VALUES (1, 'A'), (2, 'B')`,
		"--unified", "0", "--format", "json")
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)

	const seq = `(\x1b\[[0-9;]+m)`
	re := regexp.MustCompile(`(?m)^` + seq + `@@ .+ @@` + seq + seq + `( row \d)` + seq + `$`)
	matches := re.FindAllStringSubmatch(got, -1)
	require.Len(t, matches, 2)
	for i, m := range matches {
		require.Equal(t, fmt.Sprintf(" row %d", i+1), m[4])
		require.NotEqual(t, m[1], m[3], "the rows should have their own color")
	}
}

// TestDiff_Data_RemovedAndAddedRenderAlike verifies that a removed record
// and an added record that render the same are still reported. The tables
// have their columns in a different order, so the jsona format, which doesn't
// print column names, renders the removed id 1 and the added id 2 alike.
func TestDiff_Data_RemovedAndAddedRenderAlike(t *testing.T) {
	got, err := runSQLiteDiff(t,
		`CREATE TABLE t (id INTEGER PRIMARY KEY, payload INTEGER)`,
		`CREATE TABLE t (payload INTEGER, id INTEGER PRIMARY KEY)`,
		`INSERT INTO t VALUES (1, 2)`,
		`INSERT INTO t VALUES (1, 2)`,
		"--unified", "0", "--format", "jsona",
	)
	require.Error(t, err, "the diff must report the removed and added rows")
	require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
	require.Equal(t, []string{"-[1, 2]", "+[1, 2]"}, diffDataLines(got))
}

// TestDiff_Data_ColumnKindsDiffer verifies that the diff reports a column
// whose kind differs between the tables, such as a time in one and an
// integer in the other, in each format, rather than failing to render one
// table's value with the other table's kind.
func TestDiff_Data_ColumnKindsDiffer(t *testing.T) {
	testCases := []struct {
		name        string
		ddlLeft     string
		ddlRight    string
		insertLeft  string
		insertRight string
		// wantLeft and wantRight are how ts renders in the ddlLeft and
		// ddlRight tables. The added lines have the value of whichever table is
		// on the right.
		wantLeft  string
		wantRight string
	}{
		{
			name:        "datetime_integer",
			ddlLeft:     `CREATE TABLE t (id INTEGER PRIMARY KEY, ts DATETIME)`,
			ddlRight:    `CREATE TABLE t (id INTEGER PRIMARY KEY, ts INTEGER)`,
			insertLeft:  `INSERT INTO t VALUES (1, '2024-01-01 12:00:00')`,
			insertRight: `INSERT INTO t VALUES (1, 1704110400)`,
			wantLeft:    "2024-01-01T12:00:00Z",
			wantRight:   "1704110400",
		},
		{
			name:        "text_datetime",
			ddlLeft:     `CREATE TABLE t (id INTEGER PRIMARY KEY, ts TEXT)`,
			ddlRight:    `CREATE TABLE t (id INTEGER PRIMARY KEY, ts DATETIME)`,
			insertLeft:  `INSERT INTO t VALUES (1, 'not a date')`,
			insertRight: `INSERT INTO t VALUES (1, '2024-01-01 12:00:00')`,
			wantLeft:    "not a date",
			wantRight:   "2024-01-01T12:00:00Z",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, fm := range diffDataFormats {
				t.Run(fm, func(t *testing.T) {
					for _, reverse := range []bool{false, true} {
						t.Run("reverse="+strconv.FormatBool(reverse), func(t *testing.T) {
							ddlLeft, ddlRight := tc.ddlLeft, tc.ddlRight
							insertLeft, insertRight := tc.insertLeft, tc.insertRight
							wantRight := tc.wantRight
							if reverse {
								ddlLeft, ddlRight = ddlRight, ddlLeft
								insertLeft, insertRight = insertRight, insertLeft
								wantRight = tc.wantLeft
							}
							got, err := runSQLiteDiff(t, ddlLeft, ddlRight, insertLeft, insertRight,
								"--unified", "0", "--format", fm,
							)
							require.Error(t, err, "the diff must report the change in ts")
							require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
							var added []string
							for _, line := range diffDataLines(got) {
								if strings.HasPrefix(line, "+") {
									added = append(added, line)
								}
							}
							require.Contains(t, strings.Join(added, "\n"), wantRight)
						})
					}
				})
			}
		})
	}
}

// TestDiff_Data_MarkdownLineEndings verifies that the markdown format shows a
// value with a lone carriage return as differing from the same value with a
// newline (see #1751). A "\r\n" and a "\n" both render as "<br/>", so the
// diff still reports that change, but as the hunk of a change that renders the
// same: the table, header included, removed and added, identical.
func TestDiff_Data_MarkdownLineEndings(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`
	insert := func(sep string) string {
		return `INSERT INTO t VALUES (1, 'a' || ` + sep + ` || 'b')`
	}

	testCases := []struct {
		name        string
		left, right string
		want        []string
	}{
		{"cr_vs_lf", "char(13)", "char(10)", []string{"-| 1 | a&#13;b |", "+| 1 | a<br/>b |"}},
		{
			"crlf_vs_lf", "char(13, 10)", "char(10)",
			[]string{
				"-| id | v |", "-| --- | --- |", "-| 1 | a<br/>b |",
				"+| id | v |", "+| --- | --- |", "+| 1 | a<br/>b |",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runSQLiteDiff(t, ddl, ddl, insert(tc.left), insert(tc.right),
				"--unified", "0", "--format", "markdown",
			)
			require.Error(t, err, "the diff must report the change in v")
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
			require.Equal(t, tc.want, diffDataLines(got))
		})
	}
}

// TestDiff_Data_HiddenChangeXML verifies that a changed record that renders
// the same as its counterpart is reported, though it differs in an integer
// value. The xml format gives the columns "n-a", "n a" and "n.a" the same
// element name, and leaves out a NULL value, so the records (1, 2, NULL) and
// (NULL, 1, 2) render alike. The next record has a visible change, so the
// hunk's text diff isn't empty.
func TestDiff_Data_HiddenChangeXML(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, "n-a" INTEGER, "n a" INTEGER, ` +
		`"n.a" INTEGER, name TEXT)`
	got, err := runSQLiteDiff(t, ddl, ddl,
		`INSERT INTO t VALUES (1, 1, 2, NULL, 'a'), (2, 0, 0, 0, 'b')`,
		`INSERT INTO t VALUES (1, NULL, 1, 2, 'a'), (2, 0, 0, 0, 'B')`,
		"--unified", "0", "--format", "xml",
	)
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
	lines := diffDataLines(got)
	require.Contains(t, lines, "-    <id>1</id>", "record 1 must be printed as removed")
	require.Contains(t, lines, "+    <id>1</id>", "record 1 must be printed as added")
	require.Contains(t, lines, "+    <name>B</name>")
}

// TestDiff_Data_PKQuotedNameFallsBack verifies that a key column whose name
// contains `"` or `\` falls back to positional alignment. The SLQ order_by
// that sorts the rows can't carry such a name to the SQL renderer intact, and
// SQLite treats the mangled, unknown identifier as a string literal, so the
// rows arrived unsorted and the diff reported rows that are in both tables as
// added and removed: here "+1,x", "+2,x" and "-1,x", where only "+2,x" is
// right. SQLite also permits an empty column name, whose selector `.""` SLQ
// rejects outright, so the diff aborted with exit code 2.
func TestDiff_Data_PKQuotedNameFallsBack(t *testing.T) {
	for _, colName := range []string{`"a""b"`, `"a\b"`, `""`} {
		t.Run(colName, func(t *testing.T) {
			ddl := `CREATE TABLE t (` + colName + ` INT NOT NULL PRIMARY KEY, val TEXT)`
			got, err := runSQLiteDiff(t, ddl, ddl,
				`INSERT INTO t VALUES (3,'x'), (1,'x')`,
				`INSERT INTO t VALUES (1,'x'), (2,'x'), (3,'x')`,
				"--unified", "0", "--stop", "0", "--format", "csv",
			)
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted")
			require.Contains(t, got, "rows aligned by position")
		})
	}
}

// TestDiff_Data_PKAlignColumnOrder verifies that two tables with the same
// composite primary key, but with the key columns in a different table column
// order, are matched by key. Key columns are matched by name, so neither the
// table column order nor the order in which the key's columns are declared
// matters.
func TestDiff_Data_PKAlignColumnOrder(t *testing.T) {
	testCases := []struct {
		name, ddlLeft, ddlRight string
	}{
		{
			name:     "column_order",
			ddlLeft:  `CREATE TABLE t (a INT NOT NULL, b INT NOT NULL, val TEXT, PRIMARY KEY (a, b))`,
			ddlRight: `CREATE TABLE t (b INT NOT NULL, a INT NOT NULL, val TEXT, PRIMARY KEY (a, b))`,
		},
		{
			name:     "declared_order",
			ddlLeft:  `CREATE TABLE t (a INT NOT NULL, b INT NOT NULL, val TEXT, PRIMARY KEY (a, b))`,
			ddlRight: `CREATE TABLE t (a INT NOT NULL, b INT NOT NULL, val TEXT, PRIMARY KEY (b, a))`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runSQLiteDiff(t, tc.ddlLeft, tc.ddlRight,
				`INSERT INTO t (a, b, val) VALUES (1, 1, 'x'), (3, 3, 'x')`,
				`INSERT INTO t (a, b, val) VALUES (1, 1, 'x'), (2, 2, 'x'), (3, 3, 'x')`,
				"--unified", "0", "--stop", "0",
			)
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err))
			require.NotContains(t, got, "rows aligned by position")
			lines := diffDataLines(got)
			require.Len(t, lines, 1, "only the inserted key is reported")
			require.True(t, strings.HasPrefix(lines[0], "+"), lines[0])
		})
	}
}

// TestDiff_Data_PKAlignAllDrivers verifies that key-aware alignment works for
// each SQL driver, not only SQLite. Each driver's actor table is diffed
// against a SQLite copy of sakila with 5 scattered actors deleted. Key-aware
// merging needs both sides to report a matching, non-nullable integer primary
// key, so this catches a driver that misreports its key metadata (for example,
// reporting actor_id as nullable) and thereby silently falls back to
// positional alignment, which cascades.
//
// Two drivers currently fall back, for reasons unrelated to the driver's
// nullability reporting, and are pinned here so that a change in either
// direction is noticed:
//
//   - ClickHouse doesn't report its sort key as a primary key.
//   - Oracle reports the key column as ACTOR_ID, which doesn't match SQLite's
//     actor_id; key-aware merging requires identical key column names.
func TestDiff_Data_PKAlignAllDrivers(t *testing.T) {
	const wantRemoved = 5
	wantFallback := map[string]bool{sakila.CH: true, sakila.Ora: true}

	for _, handle := range sakila.SQLAll() {
		t.Run(tu.Name(handle), func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)

			rightPath := filepath.Join(tu.TempDir(t), "right.db")
			require.NoError(t, ioz.CopyFile(rightPath, proj.Abs(sakila.PathSL3), true))
			srcRight := source.Source{
				Handle:   "@test_right",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+rightPath),
			}
			th.ExecSQL(&srcRight, "DELETE FROM actor WHERE actor_id IN (2, 4, 6, 8, 10)")

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src, srcRight)
			err := tr.Exec(
				"diff", "--data", "--unified", "0", "--stop", "0",
				src.Handle+"."+sakila.TblActor,
				srcRight.Handle+"."+sakila.TblActor,
			)
			require.Error(t, err, "diff must report differences (exit code 1)")
			require.Equal(t, 1, errz.ExitCode(err))

			got := tr.Out.String()
			fellBack := strings.Contains(got, "rows aligned by position")
			if wantFallback[handle] {
				require.True(t, fellBack, "expected positional fallback for %s", handle)
				// The SQLite side isn't sorted, so the note must keep the same
				// rows in a different order, even though a ClickHouse side is
				// sorted (sq#1598).
				require.Contains(t, got, "or the same rows in a different order show as changes")
				return
			}

			require.False(t, fellBack, "%s must use key-aware alignment; got:\n%s", handle, got)
			var added, removed int
			for _, line := range strings.Split(got, "\n") {
				switch {
				case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
				case strings.HasPrefix(line, "+"):
					added++
				case strings.HasPrefix(line, "-"):
					removed++
				}
			}
			require.Equal(t, wantRemoved, removed, "one removed line per deleted actor")
			require.Zero(t, added)
		})
	}
}

// TestDiff_Data_StableRead_ClickHouse verifies that a data diff of two keyless
// ClickHouse tables that hold the same rows reports no differences when the
// tables store the rows in a different part layout (sq#1598). The left table
// holds its rows in one part, and the right table holds the even rows and the
// odd rows in separate parts. A plain read returns the rows in part order (and
// in parallel, in a different order each time), so the positional diff must
// read both sides in the same order: the sorting key positions the two tables
// share, then the other columns.
func TestDiff_Data_StableRead_ClickHouse(t *testing.T) {
	const rows = 20000

	testCases := []struct {
		name string
		// left and right are the ORDER BY clauses of the two tables. v sorts
		// in a different order from id: "10" sorts before "2".
		left, right string
		// cols are more column definitions, after id and v.
		cols string
		// alter, if set, is run on both tables after the rows are inserted,
		// as ALTER TABLE <table> <alter>.
		alter string
	}{
		{name: "no_sorting_key", left: "tuple()", right: "tuple()"},
		{name: "same_sorting_key", left: "(v, id)", right: "(v, id)"},
		{name: "shared_start", left: "(v, id)", right: "v"},
		{name: "different_sorting_keys", left: "id", right: "v"},
		{name: "one_sorting_key", left: "v", right: "tuple()"},
		{name: "expr_in_sorting_key", left: "(v, -id)", right: "(v, -id)"},
		{
			// SELECT * returns none of these columns, and an EPHEMERAL column,
			// which isn't stored, can't be ordered by.
			name:  "columns_not_returned",
			left:  "tuple()",
			right: "tuple()",
			cols:  ", e UInt8 EPHEMERAL, m String MATERIALIZED upper(v), al UInt64 ALIAS id * 2",
		},
		{
			// v holds strings such as "5", which toDate can't parse. SELECT *
			// doesn't evaluate the ALIAS column, but ORDER BY would.
			name:  "alias_column_that_fails",
			left:  "tuple()",
			right: "tuple()",
			cols:  ", d Date ALIAS toDate(v)",
		},
		{
			// A MATERIALIZED column that ALTER TABLE adds isn't stored in the
			// parts written before, so reading it computes toDate(v) for every
			// row, which fails. SELECT * doesn't read it.
			name:  "materialized_column_added_later",
			left:  "tuple()",
			right: "tuple()",
			alter: "ADD COLUMN d Date MATERIALIZED toDate(v)",
		},
		{
			name:  "desc_sorting_key",
			left:  "v DESC SETTINGS allow_experimental_reverse_key = 1",
			right: "v DESC SETTINGS allow_experimental_reverse_key = 1",
		},
	}

	th := testh.New(t)
	src := th.Source(sakila.CH)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			left := stringz.UniqTableName("sq1598_left")
			right := stringz.UniqTableName("sq1598_right")
			for tbl, orderBy := range map[string]string{left: tc.left, right: tc.right} {
				th.ExecSQL(src, "CREATE TABLE `"+tbl+"` (id UInt32, v String"+tc.cols+
					") ENGINE = MergeTree ORDER BY "+orderBy)
				t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
			}

			insert := "INSERT INTO `%s` (id, v) SELECT number, toString(number %% 1000) FROM numbers(%d)"
			th.ExecSQL(src, fmt.Sprintf(insert, left, rows))
			th.ExecSQL(src, fmt.Sprintf(insert+" WHERE number %% 2 = 0", right, rows))
			th.ExecSQL(src, fmt.Sprintf(insert+" WHERE number %% 2 = 1", right, rows))
			if tc.alter != "" {
				for _, tbl := range []string{left, right} {
					th.ExecSQL(src, "ALTER TABLE `"+tbl+"` "+tc.alter)
				}
			}

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err := tr.Exec("diff", "--data", "--stop", "0", src.Handle+"."+left, src.Handle+"."+right)
			require.NoError(t, err, "identical tables must not differ; got:\n%s", tr.Out.String())
		})
	}
}

// TestDiff_Data_StopCancelsQueryAllDrivers verifies, on each SQL engine in the
// test matrix, that a diff stopped by --stop while a query is still running
// reports the stop and exits 1. The payment table has 16,049 rows, more than
// the record buffer holds, so its query is still running when the diff stops
// at the second row, and the stop cancels it. With --stop, a query error
// doesn't cancel the diff, and once the collation stops it reads no more query
// results, so this is an end-to-end check of the stop on each engine, rather
// than of how the canceled query's error is handled. See #1602.
func TestDiff_Data_StopCancelsQueryAllDrivers(t *testing.T) {
	for _, handle := range sakila.SQLAll() {
		t.Run(tu.Name(handle), func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err := tr.Exec(
				"diff", "--data", "--unified", "0", "--stop", "1",
				src.Handle+"."+sakila.TblPayment,
				src.Handle+"."+sakila.TblActor,
			)
			require.Error(t, err, "diff must report differences (exit code 1)")
			require.Equal(t, 1, errz.ExitCode(err), "got: %v", err)
			require.Contains(t, tr.Out.String(), "stopped after 1 difference; more exist")
		})
	}
}

// TestDiff_Data_StableRead_ClickHouse_SortFails verifies that a data diff of
// two keyless ClickHouse tables fails if ClickHouse rejects the ORDER BY of the
// stable read, rather than reading the tables unordered, which could pair
// unrelated rows (sq#1598). Here the source's max_rows_to_sort setting is below
// the tables' row count.
func TestDiff_Data_StableRead_ClickHouse_SortFails(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH)
	left := stringz.UniqTableName("sq1598_left")
	right := stringz.UniqTableName("sq1598_right")
	for _, tbl := range []string{left, right} {
		th.ExecSQL(src, "CREATE TABLE `"+tbl+"` (id UInt32, v String) ENGINE = MergeTree ORDER BY tuple()")
		t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
		th.ExecSQL(src, "INSERT INTO `"+tbl+"` SELECT number, toString(number) FROM numbers(1000)")
	}

	limited := withDSNParams(src, "@sq1598_sort_limit", "max_rows_to_sort=10")

	tr := testrun.New(th.Context, t, nil).Hush().Add(*limited)
	err := tr.Exec("diff", "--data", limited.Handle+"."+left, limited.Handle+"."+right)
	require.Error(t, err)
	require.ErrorContains(t, err, "in sorted order")
}

// TestDiff_Data_StableRead_ClickHouse_Note verifies the positional note that
// ends a diff of two keyless ClickHouse tables that differ (sq#1598). If both
// tables are sorted by every column, the same rows in a different order line
// up, and the note leaves them out. If a column is left out of the sort, as v
// is when its type differs between the tables, rows that differ only in that
// column can come out in a different order, so the note includes them.
func TestDiff_Data_StableRead_ClickHouse_Note(t *testing.T) {
	const (
		noteSorted = "rows sorted, then aligned by position, " +
			"so an insert, a delete, or a changed value that moves a row shows as changes"
		noteUnsorted = "rows aligned by position, " +
			"so an insert, a delete, or the same rows in a different order show as changes"
	)

	testCases := []struct {
		name string
		// rightCols are the column definitions of the right table. The left
		// table's are "id UInt32, v String".
		rightCols        string
		want, wantAbsent string
	}{
		{name: "sorted_by_every_column", rightCols: "id UInt32, v String", want: noteSorted, wantAbsent: noteUnsorted},
		{
			name:       "column_left_out",
			rightCols:  "id UInt32, v Enum8('d' = 1, 'c' = 2, 'b' = 3, 'a' = 4)",
			want:       noteUnsorted,
			wantAbsent: noteSorted,
		},
	}

	th := testh.New(t)
	src := th.Source(sakila.CH)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			left := stringz.UniqTableName("sq1598_left")
			right := stringz.UniqTableName("sq1598_right")
			for tbl, cols := range map[string]string{left: "id UInt32, v String", right: tc.rightCols} {
				th.ExecSQL(src, "CREATE TABLE `"+tbl+"` ("+cols+") ENGINE = MergeTree ORDER BY tuple()")
				t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
			}
			// The same rows, in a different order, each insert its own part,
			// and the right table has one more row.
			for _, row := range []string{"(3,'c')", "(1,'a')", "(2,'b')"} {
				th.ExecSQL(src, "INSERT INTO `"+left+"` VALUES "+row)
			}
			for _, row := range []string{"(1,'a')", "(2,'b')", "(3,'c')", "(4,'d')"} {
				th.ExecSQL(src, "INSERT INTO `"+right+"` VALUES "+row)
			}

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err := tr.Exec("diff", "--data", src.Handle+"."+left, src.Handle+"."+right)
			got := tr.Out.String()
			t.Log("diff output:\n" + got)
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err))
			require.Contains(t, got, "+4  d")
			require.Contains(t, got, tc.want)
			require.NotContains(t, got, tc.wantAbsent)
		})
	}
}

// TestDiff_Data_StableRead_ClickHouse_TypesDiffer verifies that a data diff of
// two keyless ClickHouse tables that hold the same rows reports no differences
// when a column has a different type, or a different name, in each table
// (sq#1598).
//
// In the enum cases, ClickHouse sorts the Enum8 column by its numbers, but
// sorts the String column by its text, so the diff leaves the column out of
// both orders. It orders by the other column, and then by each table's stored
// order:
//
//   - In enum_ties and tied_rows, rows tie on that other column, and both
//     tables store them in the same order. Ordered by the Enum8 column too,
//     tied rows would come out in a different order in the two tables. Left
//     to ClickHouse's sort, they also would: its sort of a String column
//     doesn't keep tied rows in order, but its sort of a LowCardinality
//     column does.
//   - In enum_only_column, there's no other column, so both tables are read
//     in their stored order alone. The left table stores each row in its own
//     part, and the name of its tenth part sorts as text before that of its
//     second.
//   - In renamed_and_retyped, the column also has a different name in each
//     table.
//
// In the nullable, low_cardinality, int_widths, date_widths,
// datetime_precisions and decimal_precisions cases, both types sort the same
// values in the same order, so the diff still orders by the column: the rows
// tie on the other column, and would otherwise come back in each table's
// stored order, which differs.
//
// In fixed_string_only_column, the diff doesn't know that the types sort
// alike. A Log table has no stored order to read it in, and the diff has no
// other column to order by, so it orders by the column.
//
// In swapped_names and the hidden_column cases, the columns to compare have
// different names, and a column of one table has the name of a column of the
// other that it isn't compared with. The diff compares the columns by
// position, so it orders by them by position too.
func TestDiff_Data_StableRead_ClickHouse_TypesDiffer(t *testing.T) {
	const (
		// reversedParts inserts each row on its own, as its own part, into
		// the left table in the order of rows, and into the right table in
		// the reverse order.
		reversedParts = iota
		// onePart inserts the rows into each table in one INSERT, so that
		// both tables store them in the order of rows, in one part.
		onePart
		// partsAndOnePart inserts each row on its own, as its own part, into
		// the left table, and all the rows in one INSERT into the right
		// table, so that both tables store them in the order of rows.
		partsAndOnePart
	)

	// tiedRows are 100 rows of a level and a status. Many rows share a level,
	// and the statuses of those rows are in no particular order.
	tiedRows := make([]string, 100)
	for i := range tiedRows {
		level := []string{"info", "warn", "error"}[(i*7+i/5)%3]
		status := []string{"a", "b", "c"}[(i*i+i/3)%3]
		tiedRows[i] = fmt.Sprintf("('%s', '%s')", level, status)
	}

	testCases := []struct {
		name string
		// left and right are the column definitions of the two tables.
		left, right string
		// engine is the ENGINE clause of both tables.
		engine string
		// rows are the rows of both tables.
		rows []string
		// insert is how the rows are inserted: reversedParts, onePart or
		// partsAndOnePart.
		insert int
	}{
		{
			name:   "enum_no_sorting_key",
			left:   "v Enum8('b' = 1, 'a' = 2), id UInt32",
			right:  "v String, id UInt32",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"('a', 1)", "('b', 2)"},
		},
		{
			name:   "enum_in_sorting_key",
			left:   "v Enum8('b' = 1, 'a' = 2), id UInt32",
			right:  "v String, id UInt32",
			engine: "MergeTree ORDER BY (v, id)",
			rows:   []string{"('a', 1)", "('b', 2)"},
		},
		{
			name:   "enum_ties",
			left:   "id UInt32, v Enum8('b' = 1, 'a' = 2)",
			right:  "id UInt32, v String",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"(1, 'a')", "(1, 'b')", "(2, 'a')", "(2, 'b')"},
			insert: onePart,
		},
		{
			name:   "tied_rows",
			left:   "level LowCardinality(String), status Enum8('b' = 1, 'a' = 2, 'c' = 3)",
			right:  "level Nullable(String), status Nullable(String)",
			engine: "MergeTree ORDER BY tuple()",
			rows:   tiedRows,
			insert: onePart,
		},
		{
			name:   "enum_only_column",
			left:   "v Enum8('b' = 1, 'a' = 2, 'c' = 3)",
			right:  "v String",
			engine: "MergeTree ORDER BY tuple()",
			rows: []string{
				"('a')", "('b')", "('c')", "('c')", "('b')", "('a')",
				"('b')", "('a')", "('c')", "('a')", "('c')", "('b')",
			},
			insert: partsAndOnePart,
		},
		{
			name:   "renamed_and_retyped",
			left:   "status Enum8('b' = 1, 'a' = 2), id UInt32",
			right:  "state String, id UInt32",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"('a', 1)", "('b', 1)", "('a', 2)", "('b', 2)"},
			insert: onePart,
		},
		{
			name:   "nullable",
			left:   "v String, id UInt32",
			right:  "v Nullable(String), id UInt32",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"('a', 1)", "('b', 1)", "('c', 1)"},
		},
		{
			name:   "low_cardinality",
			left:   "v String, id UInt32",
			right:  "v LowCardinality(String), id UInt32",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"('a', 1)", "('b', 1)", "('c', 1)"},
		},
		{
			name:   "int_widths_in_sorting_key",
			left:   "v String, id UInt32",
			right:  "v String, id UInt64",
			engine: "MergeTree ORDER BY id",
			rows:   []string{"('x', 1)", "('x', 2)", "('x', 3)"},
		},
		{
			name:   "date_widths",
			left:   "v Date, id UInt32",
			right:  "v Date32, id UInt32",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"('2024-01-01', 1)", "('2024-01-02', 1)", "('2024-01-03', 1)"},
		},
		{
			name:   "datetime_precisions",
			left:   "v DateTime('UTC'), id UInt32",
			right:  "v DateTime64(3, 'UTC'), id UInt32",
			engine: "MergeTree ORDER BY tuple()",
			rows: []string{
				"('2024-01-01 00:00:00', 1)", "('2024-01-01 00:00:01', 1)", "('2024-01-02 00:00:00', 1)",
			},
		},
		{
			name:   "decimal_precisions",
			left:   "v Decimal(9, 2), id UInt32",
			right:  "v Decimal(18, 4), id UInt32",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"(1.5, 1)", "(2.25, 1)", "(10, 1)"},
		},
		{
			name:   "fixed_string_only_column",
			left:   "v String",
			right:  "v FixedString(1)",
			engine: "Log",
			rows:   []string{"('a')", "('b')", "('c')", "('d')", "('e')"},
		},
		{
			name:   "swapped_names",
			left:   "a String, b UInt8",
			right:  "b String, a UInt8",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"('x', 2)", "('y', 1)"},
		},
		{
			// SELECT * returns neither ALIAS column.
			name:   "hidden_column_shares_name",
			left:   "a UInt8, id UInt8, b String ALIAS 'unused'",
			right:  "b UInt8, id UInt8, a UInt16 ALIAS 0",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"(2, 1)", "(1, 2)"},
		},
		{
			// The right table's hidden a is of a type that can't be ordered
			// by.
			name:   "hidden_unsortable_column_shares_name",
			left:   "a String",
			right:  "b String, a Variant(String, UInt8) ALIAS b",
			engine: "MergeTree ORDER BY tuple()",
			rows:   []string{"('e')", "('d')", "('c')", "('b')", "('a')"},
		},
	}

	th := testh.New(t)
	src := th.Source(sakila.CH)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			left := stringz.UniqTableName("sq1598_left")
			right := stringz.UniqTableName("sq1598_right")
			for tbl, cols := range map[string]string{left: tc.left, right: tc.right} {
				th.ExecSQL(src, "CREATE TABLE `"+tbl+"` ("+cols+") ENGINE = "+tc.engine)
				t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
			}

			allRows := strings.Join(tc.rows, ", ")
			switch tc.insert {
			case onePart:
				th.ExecSQL(src, "INSERT INTO `"+left+"` VALUES "+allRows)
				th.ExecSQL(src, "INSERT INTO `"+right+"` VALUES "+allRows)
			case partsAndOnePart:
				for _, row := range tc.rows {
					th.ExecSQL(src, "INSERT INTO `"+left+"` VALUES "+row)
				}
				th.ExecSQL(src, "INSERT INTO `"+right+"` VALUES "+allRows)
			case reversedParts:
				for i, row := range tc.rows {
					th.ExecSQL(src, "INSERT INTO `"+left+"` VALUES "+row)
					th.ExecSQL(src, "INSERT INTO `"+right+"` VALUES "+tc.rows[len(tc.rows)-1-i])
				}
			}

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err := tr.Exec("diff", "--data", "--stop", "0", src.Handle+"."+left, src.Handle+"."+right)
			require.NoError(t, err, "tables with the same rows must not differ; got:\n%s", tr.Out.String())
		})
	}
}

// TestDiff_Data_StableRead_ClickHouse_MetadataFails verifies that a side of a
// diff of keyless ClickHouse tables fails when its table's metadata, which
// gives the order of its sorted read, can't be fetched, instead of reading the
// table unordered, which could pair unrelated rows (sq#1598). The limited
// source's max_query_size rejects the metadata query, but not a plain read. A
// table with no rows, or one that doesn't exist, needs no order, so its diff
// goes on. Each case runs with the default --stop, and with --stop 0, which
// reads all the data.
func TestDiff_Data_StableRead_ClickHouse_MetadataFails(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH)
	left := stringz.UniqTableName("sq1598_left")
	right := stringz.UniqTableName("sq1598_right")
	empty1 := stringz.UniqTableName("sq1598_empty1")
	empty2 := stringz.UniqTableName("sq1598_empty2")
	missing := stringz.UniqTableName("sq1598_missing")
	for _, tbl := range []string{left, right, empty1, empty2} {
		th.ExecSQL(src, "CREATE TABLE `"+tbl+"` (id UInt32, v String) ENGINE = MergeTree ORDER BY tuple()")
		t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	}
	// The same rows, each insert its own part, in the opposite order.
	rows := []string{"(1,'a')", "(2,'b')", "(3,'c')", "(4,'d')"}
	for i := range rows {
		th.ExecSQL(src, "INSERT INTO `"+left+"` VALUES "+rows[i])
		th.ExecSQL(src, "INSERT INTO `"+right+"` VALUES "+rows[len(rows)-1-i])
	}

	// Reading the failing view fails before its first row.
	failing := stringz.UniqTableName("sq1598_failing")
	th.ExecSQL(src, "CREATE VIEW `"+failing+"` AS SELECT id, v, "+
		"throwIf(id > 0, 'sq1598 read fails') AS t FROM `"+left+"`")
	t.Cleanup(func() { th.ExecSQL(src, "DROP VIEW IF EXISTS `"+failing+"`") })

	limited := withDSNParams(src, "@sq1598_query_size", "max_query_size=100")

	// The skipping source also skips the first row of every query's result,
	// so that a table with one row reads as having none, if the side's
	// check for rows doesn't run the side's read itself.
	skipping := limited.Clone()
	skipping.Handle = "@sq1598_offset"
	skipping.Location = skipping.Location.WithText(skipping.Location.Reveal() + "&offset=1")

	testCases := []struct {
		name        string
		left, right string
		// wantErr is in the error, or empty if the diff must not fail.
		wantErr string
		// wantErrToo is also in the error, if not empty.
		wantErrToo string
		// wantExit is the exit code if the diff doesn't fail with an error.
		wantExit int
		// wantOut is in the output.
		wantOut string
	}{
		{
			// Both sides fail at once, so the error can name either one.
			name:    "both_fail",
			left:    limited.Handle + "." + left,
			right:   limited.Handle + "." + right,
			wantErr: " in sorted order: fetch table metadata",
		},
		{
			// The error names the side whose metadata couldn't be fetched.
			name:    "right_fails",
			left:    src.Handle + "." + left,
			right:   limited.Handle + "." + right,
			wantErr: "read " + limited.Handle + "." + right + " in sorted order: fetch table metadata",
		},
		{
			// The plain read of each table returns three of its four rows.
			name:    "offset_setting",
			left:    skipping.Handle + "." + left,
			right:   skipping.Handle + "." + right,
			wantErr: " in sorted order: fetch table metadata",
		},
		{
			// The error of a read that fails before its first row comes
			// with the metadata error, which names the side.
			name:       "read_fails",
			left:       limited.Handle + "." + failing,
			right:      src.Handle + "." + right,
			wantErr:    "read " + limited.Handle + "." + failing + " in sorted order: fetch table metadata",
			wantErrToo: "sq1598 read fails",
		},
		{
			name:  "no_rows",
			left:  limited.Handle + "." + empty1,
			right: limited.Handle + "." + empty2,
		},
		{
			// A missing table has no metadata, and needs no order, and the
			// other side is still sorted: its rows are stored in descending
			// order, one part each. The default --stop shows only the first
			// three.
			name:     "missing_table",
			left:     src.Handle + "." + right,
			right:    src.Handle + "." + missing,
			wantExit: 1,
			wantOut:  "-1  a\n-2  b\n-3  c\n",
		},
	}

	for _, tc := range testCases {
		for _, stopArgs := range [][]string{nil, {"--stop", "0"}} {
			name := tc.name + "/stop_default"
			if stopArgs != nil {
				name = tc.name + "/stop_0"
			}
			t.Run(name, func(t *testing.T) {
				tr := testrun.New(th.Context, t, nil).Hush().Add(*src, *limited, *skipping)
				args := append(append([]string{"diff", "--data"}, stopArgs...), tc.left, tc.right)
				err := tr.Exec(args...)
				got := tr.Out.String()
				t.Log("diff output:\n" + got)

				switch {
				case tc.wantErr != "":
					require.Error(t, err)
					require.Equal(t, 2, errz.ExitCode(err))
					require.ErrorContains(t, err, tc.wantErr)
					require.ErrorContains(t, err, tc.wantErrToo)
				case tc.wantExit == 0:
					require.NoError(t, err)
				default:
					require.Error(t, err)
					require.Equal(t, tc.wantExit, errz.ExitCode(err))
				}
				require.Contains(t, got, tc.wantOut)
			})
		}
	}
}

// TestDiff_Data_StableRead_ClickHouse_Materialized verifies that the stable
// read of two keyless ClickHouse tables with a MATERIALIZED column pairs the
// same rows (sq#1598). SELECT * doesn't return such a column by default, so the
// diff doesn't compare it, unless the source sets
// asterisk_include_materialized_columns. The same goes for an ALIAS column and
// asterisk_include_alias_columns.
func TestDiff_Data_StableRead_ClickHouse_Materialized(t *testing.T) {
	testCases := []struct {
		name string
		// cols are more column definitions, after id UInt32 and m UInt32
		// MATERIALIZED id.
		cols string
		// orderBy is the ORDER BY clause of both tables.
		orderBy string
		// left and right are the (id, m) rows inserted into each table, with
		// m set explicitly.
		left, right string
		// dsnParams are appended to the source location.
		dsnParams string
	}{
		{
			// m is in the sorting key, but isn't compared, and the two tables
			// hold different m values for the same id. Ordered by m first, the
			// two sides would come back in a different order.
			name:    "sorting_key",
			orderBy: "m",
			left:    "(1, 1), (2, 2)",
			right:   "(1, 2), (2, 1)",
		},
		{
			// The source setting makes SELECT * return m, so the diff compares
			// it, and the read must order by it too: the rows tie on id.
			name:      "asterisk_include_materialized_columns",
			orderBy:   "tuple()",
			left:      "(1, 2), (1, 1)",
			right:     "(1, 1), (1, 2)",
			dsnParams: "asterisk_include_materialized_columns=1",
		},
		{
			// The source setting makes SELECT * return a, computed from m,
			// which it doesn't return. The two tables hold different m values
			// for the same (id, a) rows, so the read must order by a, before
			// m: ordered by m first, the rows would come back in a different
			// order on each side.
			name:      "asterisk_include_alias_columns",
			cols:      ", a UInt32 ALIAS m % 2",
			orderBy:   "tuple()",
			left:      "(1, 2), (1, 3)",
			right:     "(1, 2), (1, 1)",
			dsnParams: "asterisk_include_alias_columns=1",
		},
	}

	th := testh.New(t)
	src := th.Source(sakila.CH)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			left := stringz.UniqTableName("sq1598_left")
			right := stringz.UniqTableName("sq1598_right")
			for tbl, rows := range map[string]string{left: tc.left, right: tc.right} {
				th.ExecSQL(src, "CREATE TABLE `"+tbl+"` (id UInt32, m UInt32 MATERIALIZED id"+tc.cols+")"+
					" ENGINE = MergeTree ORDER BY "+tc.orderBy)
				t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
				th.ExecSQL(src, "INSERT INTO `"+tbl+"` (id, m) SETTINGS insert_allow_materialized_columns = 1"+
					" VALUES "+rows)
			}

			diffSrc := src
			if tc.dsnParams != "" {
				diffSrc = withDSNParams(src, "@sq1598_dsn_params", tc.dsnParams)
			}

			tr := testrun.New(th.Context, t, nil).Hush().Add(*diffSrc)
			err := tr.Exec("diff", "--data", "--stop", "0", diffSrc.Handle+"."+left, diffSrc.Handle+"."+right)
			require.NoError(t, err, "identical tables must not differ; got:\n%s", tr.Out.String())
		})
	}
}

// withDSNParams returns a copy of src, with the handle handle, whose location
// also has the query parameters params, such as "max_rows_to_sort=10".
func withDSNParams(src *source.Source, handle, params string) *source.Source {
	src = src.Clone()
	src.Handle = handle
	sep := "?"
	if strings.Contains(src.Location.Reveal(), "?") {
		sep = "&"
	}
	src.Location = src.Location.WithText(src.Location.Reveal() + sep + params)
	return src
}

// TestDiff_Data_StableRead_ClickHouse_ResultColumnOrder verifies that the
// stable reads of two keyless ClickHouse tables are ordered by the columns
// that each read returns, in the order it returns them, which isn't always
// the order in which the table declares them (sq#1598). With
// asterisk_include_alias_columns set on the source, SELECT * returns an ALIAS
// column after the table's ordinary columns, wherever the table declares it.
// The left table declares its ALIAS column a first, but its read returns
// (b, a), as the right table's does. So the diff compares each table's b with
// the other's, and both reads must be ordered by b, then a. Ordered by its
// first declared column, a, the left table's rows would come back in the
// opposite order from the right table's.
func TestDiff_Data_StableRead_ClickHouse_ResultColumnOrder(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH)
	diffSrc := withDSNParams(src, "@sq1598_dsn_params", "asterisk_include_alias_columns=1")

	// Each case is the ORDER BY clause of both tables.
	for _, orderBy := range []string{"b", "tuple()"} {
		t.Run(orderBy, func(t *testing.T) {
			left := stringz.UniqTableName("sq1598_left")
			right := stringz.UniqTableName("sq1598_right")
			th.ExecSQL(src, "CREATE TABLE `"+left+"` (a UInt8 ALIAS 3 - b, b UInt8)"+
				" ENGINE = MergeTree ORDER BY "+orderBy)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(left)) })
			th.ExecSQL(src, "CREATE TABLE `"+right+"` (b UInt8, a UInt8)"+
				" ENGINE = MergeTree ORDER BY "+orderBy)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(right)) })
			th.ExecSQL(src, "INSERT INTO `"+left+"` (b) VALUES (1), (2)")
			th.ExecSQL(src, "INSERT INTO `"+right+"` VALUES (1, 2), (2, 1)")

			tr := testrun.New(th.Context, t, nil).Hush().Add(*diffSrc)
			err := tr.Exec("diff", "--data", "--stop", "0", diffSrc.Handle+"."+left, diffSrc.Handle+"."+right)
			require.NoError(t, err, "identical tables must not differ; got:\n%s", tr.Out.String())
		})
	}
}

// TestDiff_Data_StableRead_ClickHouse_ResultColumnsFail verifies that a data
// diff fails, naming the side, if it can't get the columns that the sorted
// read of a ClickHouse table returns, which give the read its order, instead
// of reading the table unordered (sq#1598). The view has metadata, but can't
// be read, even for no rows: the column v of its underlying table was dropped
// after the view was created.
func TestDiff_Data_StableRead_ClickHouse_ResultColumnsFail(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.CH)
	base := stringz.UniqTableName("sq1598_base")
	broken := stringz.UniqTableName("sq1598_broken")
	right := stringz.UniqTableName("sq1598_right")
	for _, tbl := range []string{base, right} {
		th.ExecSQL(src, "CREATE TABLE `"+tbl+"` (id UInt32, v String) ENGINE = MergeTree ORDER BY tuple()")
		t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
		th.ExecSQL(src, "INSERT INTO `"+tbl+"` VALUES (1, 'a'), (2, 'b')")
	}
	th.ExecSQL(src, "CREATE VIEW `"+broken+"` AS SELECT id, v FROM `"+base+"`")
	t.Cleanup(func() { th.ExecSQL(src, "DROP VIEW IF EXISTS `"+broken+"`") })
	th.ExecSQL(src, "ALTER TABLE `"+base+"` DROP COLUMN v")

	for _, stopArgs := range [][]string{nil, {"--stop", "0"}} {
		name := "stop_default"
		if stopArgs != nil {
			name = "stop_0"
		}
		t.Run(name, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			args := append(append([]string{"diff", "--data"}, stopArgs...),
				src.Handle+"."+broken, src.Handle+"."+right)
			err := tr.Exec(args...)
			require.Error(t, err)
			require.Equal(t, 2, errz.ExitCode(err))
			require.ErrorContains(t, err, "read "+src.Handle+"."+broken+" in sorted order: get result columns")
			// ClickHouse's own error says what failed: UNKNOWN_IDENTIFIER.
			require.ErrorContains(t, err, "code: 47")
		})
	}
}

// TestDiff_Data_StableRead_Postgres verifies that a data diff of two identical
// keyless Postgres tables reports no differences after an earlier scan of the
// left table stopped partway (sq#1598). With synchronize_seqscans on (the
// default), a scan of a table larger than a quarter of shared_buffers can start
// where the earlier scan stopped, so the diff must read with the setting off.
func TestDiff_Data_StableRead_Postgres(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	left := stringz.UniqTableName("sq1598_left")
	right := stringz.UniqTableName("sq1598_right")

	th.ExecSQL(src, `CREATE TABLE "`+left+`" AS
SELECT g AS id, repeat('x', 100) || g AS v FROM generate_series(1, 400000) g`)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(left)) })
	th.ExecSQL(src, `CREATE TABLE "`+right+`" AS SELECT * FROM "`+left+`"`)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(right)) })

	// The table must exceed the synchronized scan threshold.
	var tblBytes, thresholdBytes int64
	require.NoError(t, th.OpenDB(src).QueryRowContext(th.Context, `SELECT pg_relation_size($1),
(SELECT setting::bigint FROM pg_settings WHERE name = 'shared_buffers') * 8192 / 4`, left).
		Scan(&tblBytes, &thresholdBytes))
	if tblBytes <= thresholdBytes {
		t.Skipf("table size %d bytes doesn't exceed the synchronized scan threshold of %d bytes",
			tblBytes, thresholdBytes)
	}

	// Stop a scan of the left table partway. A later scan of the table with
	// synchronize_seqscans on starts near where this one stopped.
	th.ExecSQL(src, `SELECT * FROM "`+left+`" LIMIT 50000`)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	err := tr.Exec("diff", "--data", src.Handle+"."+left, src.Handle+"."+right)
	require.NoError(t, err, "identical tables must not differ; got:\n%s", tr.Out.String())
}

// TestDiff_Data_StableRead_Postgres_LockingView verifies that the stable read
// of a Postgres view that locks rows (SELECT ... FOR SHARE) succeeds. The read
// runs in a transaction, which must not be read-only: Postgres rejects a
// row lock in a read-only transaction (sq#1598).
func TestDiff_Data_StableRead_Postgres_LockingView(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	tbl := stringz.UniqTableName("sq1598_tbl")
	view := stringz.UniqTableName("sq1598_view")

	th.ExecSQL(src, `CREATE TABLE "`+tbl+`" (id integer, v text)`)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	th.ExecSQL(src, `INSERT INTO "`+tbl+`" VALUES (1,'a'),(2,'b')`)
	th.ExecSQL(src, `CREATE VIEW "`+view+`" AS SELECT * FROM "`+tbl+`" FOR SHARE`)
	t.Cleanup(func() { th.ExecSQL(src, `DROP VIEW IF EXISTS "`+view+`"`) })

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	err := tr.Exec("diff", "--data", src.Handle+"."+view, src.Handle+"."+view)
	require.NoError(t, err, "got:\n%s", tr.Out.String())
}

// pgLockingDiffTimeout is the deadline for a same-source keyless Postgres diff
// of views that lock rows. Concurrent FOR UPDATE reads of the same rows wait
// on each other until the transaction ends, so a hang fails the test instead
// of blocking the suite (sq#1772).
const pgLockingDiffTimeout = 20 * time.Second

// execDiffDataTimeout runs sq diff --data with a deadline, and fails the test
// if the command does not return before it.
func execDiffDataTimeout(t *testing.T, ctx context.Context, srcs []*source.Source, args ...string,
) (out string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, pgLockingDiffTimeout)
	t.Cleanup(cancel)

	tr := testrun.New(ctx, t, nil).Hush()
	for _, src := range srcs {
		tr.Add(*src)
	}
	err = tr.Exec(append([]string{"diff", "--data"}, args...)...)
	require.NoError(t, ctx.Err(), "diff --data did not finish before the deadline")
	return tr.Out.String(), err
}

// TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate verifies that a
// self-diff of a keyless Postgres view that locks rows FOR UPDATE finishes.
// Each keyless read holds its transaction until the query ends, so two
// concurrent FOR UPDATE reads of the same rows wait on each other (sq#1772).
func TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	tbl := stringz.UniqTableName("sq1772_tbl")
	view := stringz.UniqTableName("sq1772_view")

	th.ExecSQL(src, `CREATE TABLE "`+tbl+`" (id integer, v text)`)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	th.ExecSQL(src, `INSERT INTO "`+tbl+`" VALUES (1,'a'),(2,'b')`)
	th.ExecSQL(src, `CREATE VIEW "`+view+`" AS SELECT * FROM "`+tbl+`" FOR UPDATE`)
	t.Cleanup(func() { th.ExecSQL(src, `DROP VIEW IF EXISTS "`+view+`"`) })

	_, err := execDiffDataTimeout(t, th.Context, []*source.Source{src},
		src.Handle+"."+view, src.Handle+"."+view)
	require.NoError(t, err)
}

// TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate_ManyRows is
// ForUpdate with more rows than the default record buffer, so a concurrent
// read that filled the buffer would stop sending and keep its locks.
func TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate_ManyRows(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	tbl := stringz.UniqTableName("sq1772_many")
	view := stringz.UniqTableName("sq1772_many_view")

	th.ExecSQL(src, `CREATE TABLE "`+tbl+`" (id integer, v text)`)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	th.ExecSQL(src, `INSERT INTO "`+tbl+`" SELECT g, 'v' FROM generate_series(1, 1500) g`)
	th.ExecSQL(src, `CREATE VIEW "`+view+`" AS SELECT * FROM "`+tbl+`" FOR UPDATE`)
	t.Cleanup(func() { th.ExecSQL(src, `DROP VIEW IF EXISTS "`+view+`"`) })

	_, err := execDiffDataTimeout(t, th.Context, []*source.Source{src},
		src.Handle+"."+view, src.Handle+"."+view)
	require.NoError(t, err)
}

// TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate_TwoViews verifies
// that two FOR UPDATE views over the same table finish a data diff.
func TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate_TwoViews(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	tbl := stringz.UniqTableName("sq1772_two")
	left := stringz.UniqTableName("sq1772_left")
	right := stringz.UniqTableName("sq1772_right")

	th.ExecSQL(src, `CREATE TABLE "`+tbl+`" (id integer, v text)`)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	th.ExecSQL(src, `INSERT INTO "`+tbl+`" SELECT g, 'v' FROM generate_series(1, 1500) g`)
	th.ExecSQL(src, `CREATE VIEW "`+left+`" AS SELECT * FROM "`+tbl+`" FOR UPDATE`)
	t.Cleanup(func() { th.ExecSQL(src, `DROP VIEW IF EXISTS "`+left+`"`) })
	th.ExecSQL(src, `CREATE VIEW "`+right+`" AS SELECT * FROM "`+tbl+`" FOR UPDATE`)
	t.Cleanup(func() { th.ExecSQL(src, `DROP VIEW IF EXISTS "`+right+`"`) })

	_, err := execDiffDataTimeout(t, th.Context, []*source.Source{src},
		src.Handle+"."+left, src.Handle+"."+right)
	require.NoError(t, err)
}

// TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate_Stop verifies that
// --stop 1 still finishes when more than the record buffer of rows remains:
// the first side is read to the end so its locks are released, and the replay
// of that buffer must observe the stop.
func TestDiff_Data_StableRead_Postgres_LockingView_ForUpdate_Stop(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	tbl := stringz.UniqTableName("sq1772_stop")
	left := stringz.UniqTableName("sq1772_stop_left")
	right := stringz.UniqTableName("sq1772_stop_right")

	th.ExecSQL(src, `CREATE TABLE "`+tbl+`" (id integer, v text)`)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	th.ExecSQL(src, `INSERT INTO "`+tbl+`" SELECT g, 'v' FROM generate_series(1, 1500) g`)
	th.ExecSQL(src, `CREATE VIEW "`+left+`" AS SELECT id, v FROM "`+tbl+`" FOR UPDATE`)
	t.Cleanup(func() { th.ExecSQL(src, `DROP VIEW IF EXISTS "`+left+`"`) })
	th.ExecSQL(src, `CREATE VIEW "`+right+`" AS SELECT id, v || 'x' FROM "`+tbl+`" FOR UPDATE`)
	t.Cleanup(func() { th.ExecSQL(src, `DROP VIEW IF EXISTS "`+right+`"`) })

	out, err := execDiffDataTimeout(t, th.Context, []*source.Source{src},
		"--stop", "1", "--unified", "0", src.Handle+"."+left, src.Handle+"."+right)
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err))
	require.Contains(t, out, "stopped after 1")
}

// TestDiff_Data_StableRead_Postgres_KeylessAndHandles verifies that a keyless
// Postgres data diff of two tables, and a keyless diff of the same tables on
// two handles of that database, still succeed. Those reads stay concurrent.
func TestDiff_Data_StableRead_Postgres_KeylessAndHandles(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	left := stringz.UniqTableName("sq1772_keyless_left")
	right := stringz.UniqTableName("sq1772_keyless_right")
	for _, tbl := range []string{left, right} {
		th.ExecSQL(src, `CREATE TABLE "`+tbl+`" (id integer, v text)`)
		t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
		th.ExecSQL(src, `INSERT INTO "`+tbl+`" VALUES (1,'a'),(2,'b')`)
	}

	_, err := execDiffDataTimeout(t, th.Context, []*source.Source{src},
		src.Handle+"."+left, src.Handle+"."+right)
	require.NoError(t, err)

	src2 := *src
	src2.Handle = "@sakila_pg2"
	_, err = execDiffDataTimeout(t, th.Context, []*source.Source{src, &src2},
		src.Handle+"."+left, src2.Handle+"."+right)
	require.NoError(t, err)
}

// TestDiff_Data_StableRead_Postgres_Note verifies that a diff of two keyless
// Postgres tables that differ ends with the positional note that includes the
// same rows in a different order: a Postgres read is stable, but not sorted,
// so those rows don't line up (sq#1598).
func TestDiff_Data_StableRead_Postgres_Note(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	left := stringz.UniqTableName("sq1598_left")
	right := stringz.UniqTableName("sq1598_right")
	for _, tbl := range []string{left, right} {
		th.ExecSQL(src, `CREATE TABLE "`+tbl+`" (id integer, v text)`)
		t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	}
	th.ExecSQL(src, `INSERT INTO "`+left+`" VALUES (1,'a'),(2,'b'),(3,'c')`)
	th.ExecSQL(src, `INSERT INTO "`+right+`" VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d')`)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	err := tr.Exec("diff", "--data", src.Handle+"."+left, src.Handle+"."+right)
	got := tr.Out.String()
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err))
	require.Contains(t, got, "+4  d")
	require.Contains(t, got, "or the same rows in a different order show as changes")
}

// TestDiff_Data_StopTrailer verifies that the --stop trailer appears only when
// a difference beyond the stop limit actually exists. Previously the trailer
// was printed whenever the diff stopped reading with rows left over, even if
// every remaining row was identical, which claimed truncation that hadn't
// happened. Both alignment paths own their own stop logic, so both are
// covered: key-aware (integer primary key) and positional (no primary key).
//
// Each table pair has exactly 3 differences, the last of which is followed by
// identical rows, so the diff stops with rows unread when --stop is 3.
func TestDiff_Data_StopTrailer(t *testing.T) {
	const trailer = "stopped after"

	testCases := []struct {
		name       string
		ddl        string
		left       string
		right      string
		stop       int
		unified    int
		wantDiffs  int // data lines (+ or -) expected in the output
		wantMarker bool

		// wantUnchecked expects the trailer for a look-ahead that reached its
		// cap without finding a further difference, instead of "more exist".
		wantUnchecked bool
	}{
		{
			name:  "key_exact",
			ddl:   `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
			left:  `INSERT INTO t VALUES (1,'a'),(3,'c'),(4,'d'),(6,'f'),(7,'g'),(9,'i'),(10,'j')`,
			right: `INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g'),(8,'h'),(9,'i'),(10,'j')`,
			stop:  3, wantDiffs: 3, wantMarker: false,
		},
		{
			name:  "key_more",
			ddl:   `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
			left:  `INSERT INTO t VALUES (1,'a'),(3,'c'),(4,'d'),(6,'f'),(7,'g'),(9,'i'),(10,'j')`,
			right: `INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g'),(8,'h'),(9,'i'),(10,'j')`,
			stop:  2, wantDiffs: 2, wantMarker: true,
		},
		{
			name:  "positional_exact",
			ddl:   `CREATE TABLE t (id INTEGER, name TEXT)`,
			left:  `INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g'),(8,'h'),(9,'i'),(10,'j')`,
			right: `INSERT INTO t VALUES (1,'a'),(2,'B'),(3,'c'),(4,'d'),(5,'E'),(6,'f'),(7,'g'),(8,'H'),(9,'i'),(10,'j')`,
			stop:  3, wantDiffs: 6, wantMarker: false,
		},
		{
			name:  "positional_more",
			ddl:   `CREATE TABLE t (id INTEGER, name TEXT)`,
			left:  `INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g'),(8,'h'),(9,'i'),(10,'j')`,
			right: `INSERT INTO t VALUES (1,'a'),(2,'B'),(3,'c'),(4,'d'),(5,'E'),(6,'f'),(7,'g'),(8,'H'),(9,'i'),(10,'j')`,
			stop:  2, wantDiffs: 4, wantMarker: true,
		},
		// With a nonzero context, a difference right after the last one shown
		// must not be emitted as if it were a context line: it's a truncated
		// difference, so the output stops before it, with the trailer.
		{
			name:  "key_adjacent_context",
			ddl:   `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
			left:  `INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e')`,
			right: `INSERT INTO t VALUES (1,'a'),(2,'B'),(3,'C'),(4,'d'),(5,'e')`,
			stop:  1, unified: 1, wantDiffs: 2, wantMarker: true,
		},
		{
			name:  "positional_adjacent_context",
			ddl:   `CREATE TABLE t (id INTEGER, name TEXT)`,
			left:  `INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e')`,
			right: `INSERT INTO t VALUES (1,'a'),(2,'B'),(3,'C'),(4,'D'),(5,'e')`,
			stop:  1, unified: 1, wantDiffs: 2, wantMarker: true,
		},
		// The look-ahead reads at most 1,000 rows past the last shown difference.
		// Here the next difference is 1,198 rows further on, so the diff stops
		// without finding it, and says the rest wasn't compared.
		{
			name:  "key_lookahead_cap",
			ddl:   `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
			left:  bigInsert(nil),
			right: bigInsert(map[int]string{1: "X", 1200: "X"}),
			stop:  1, wantDiffs: 2, wantMarker: true, wantUnchecked: true,
		},
		{
			name:  "key_lookahead_found",
			ddl:   `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
			left:  bigInsert(nil),
			right: bigInsert(map[int]string{1: "X", 500: "X"}),
			stop:  1, wantDiffs: 2, wantMarker: true,
		},
		{
			name:  "positional_lookahead_cap",
			ddl:   `CREATE TABLE t (id INTEGER, name TEXT)`,
			left:  bigInsert(nil),
			right: bigInsert(map[int]string{1: "X", 1200: "X"}),
			stop:  1, wantDiffs: 2, wantMarker: true, wantUnchecked: true,
		},
		{
			name:  "key_exact_context",
			ddl:   `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
			left:  `INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e')`,
			right: `INSERT INTO t VALUES (1,'a'),(2,'B'),(3,'c'),(4,'d'),(5,'e')`,
			stop:  1, unified: 1, wantDiffs: 2, wantMarker: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			srcLeft := source.Source{
				Handle:   "@test_left",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "left.db")),
			}
			srcRight := source.Source{
				Handle:   "@test_right",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "right.db")),
			}
			th.ExecSQL(&srcLeft, tc.ddl)
			th.ExecSQL(&srcRight, tc.ddl)
			th.ExecSQL(&srcLeft, tc.left)
			th.ExecSQL(&srcRight, tc.right)

			tr := testrun.New(th.Context, t, nil).Hush().Add(srcLeft, srcRight)
			err := tr.Exec(
				"diff", "--data", "--unified", strconv.Itoa(tc.unified), "--stop", strconv.Itoa(tc.stop),
				srcLeft.Handle+".t", srcRight.Handle+".t",
			)
			require.Error(t, err, "diff must report differences (exit code 1)")
			require.Equal(t, 1, errz.ExitCode(err))

			got := tr.Out.String()
			t.Log("diff output:\n" + got)

			var diffLines int
			for _, line := range strings.Split(got, "\n") {
				switch {
				case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
				case strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-"):
					diffLines++
				}
			}
			require.Equal(t, tc.wantDiffs, diffLines)

			if tc.wantMarker {
				noun := "differences"
				if tc.stop == 1 {
					noun = "difference"
				}
				want := fmt.Sprintf("stopped after %d %s; more exist", tc.stop, noun)
				if tc.wantUnchecked {
					want = fmt.Sprintf("stopped after %d %s; remaining rows not compared", tc.stop, noun)
				}
				require.Contains(t, got, want)
				require.Equal(t, 1, strings.Count(got, trailer))
			} else {
				require.NotContains(t, got, trailer,
					"no difference beyond the stop limit exists, so nothing was truncated")
			}
		})
	}
}

// bigInsert returns an INSERT statement for table t(id, name) with ids 1 to
// 1200, each named "v", except that the ids in changed get the given name.
func bigInsert(changed map[int]string) string {
	var sb strings.Builder
	sb.WriteString("INSERT INTO t VALUES ")
	for id := 1; id <= 1200; id++ {
		if id > 1 {
			sb.WriteString(",")
		}
		name := "v"
		if v, ok := changed[id]; ok {
			name = v
		}
		fmt.Fprintf(&sb, "(%d,'%s')", id, name)
	}
	return sb.String()
}

// TestDiff_Data_MissingTable verifies that a data diff where a table exists on
// only one side completes, treating the missing table as empty: the existing
// side's rows are reported as removed (or added). Previously the query for the
// missing table returned without signaling end-of-data, so the diff blocked
// forever. That affected table-level diffs naming a missing table, and
// source-level diffs whenever the two sources' table sets differ, since
// source-level --data diffs the union of both sides' table names.
//
// Each case runs under a timeout so that a regression fails fast rather than
// hanging the test run.
func TestDiff_Data_MissingTable(t *testing.T) {
	const (
		sharedDDL  = `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`
		onlyDDL    = `CREATE TABLE only_one (id INTEGER PRIMARY KEY, v TEXT)`
		onlyInsert = `INSERT INTO only_one VALUES (1,'only1'),(2,'only2'),(3,'only3')`
	)

	testCases := []struct {
		name      string
		onlyLeft  bool // only_one exists in left (true) or right (false)
		args      func(left, right string) []string
		wantPrefx string // "-" when the rows are only in left, "+" when only in right
	}{
		{
			name:     "table_right_missing",
			onlyLeft: true,
			args: func(left, right string) []string {
				return []string{left + ".only_one", right + ".only_one"}
			},
			wantPrefx: "-",
		},
		{
			name:     "table_left_missing",
			onlyLeft: false,
			args: func(left, right string) []string {
				return []string{left + ".only_one", right + ".only_one"}
			},
			wantPrefx: "+",
		},
		{
			name:     "source_extra_table",
			onlyLeft: true,
			args: func(left, right string) []string {
				return []string{left, right}
			},
			wantPrefx: "-",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			srcLeft := source.Source{
				Handle:   "@test_left",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "left.db")),
			}
			srcRight := source.Source{
				Handle:   "@test_right",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "right.db")),
			}
			th.ExecSQL(&srcLeft, sharedDDL)
			th.ExecSQL(&srcRight, sharedDDL)
			th.ExecSQL(&srcLeft, `INSERT INTO t VALUES (1,'a'),(2,'b')`)
			th.ExecSQL(&srcRight, `INSERT INTO t VALUES (1,'a'),(2,'b')`)
			onlySrc := &srcRight
			if tc.onlyLeft {
				onlySrc = &srcLeft
			}
			th.ExecSQL(onlySrc, onlyDDL)
			th.ExecSQL(onlySrc, onlyInsert)

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(srcLeft, srcRight)
			args := append([]string{"diff", "--data", "--stop", "0"}, tc.args(srcLeft.Handle, srcRight.Handle)...)
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")

			got := tr.Out.String()
			t.Log("diff output:\n" + got)

			require.Error(t, err, "diff must report differences (exit code 1)")
			require.Equal(t, 1, errz.ExitCode(err))
			for _, v := range []string{"only1", "only2", "only3"} {
				requireHasDiffLine(t, got, tc.wantPrefx, v, "row of the one-sided table")
			}
			// With one side empty, nothing can cascade, so the positional
			// fallback note would be noise.
			require.NotContains(t, got, "rows aligned by position")
		})
	}
}

// TestDiff_Data_HunkHeaderCounts verifies the unified-diff hunk headers that
// the formats with one line per row emit, against the exact headers GNU diff
// produces for the same line sequences. The expected values were generated with
// "diff -U<n>" over files with one line per row. In these formats, the line
// numbers are row numbers, so the headers don't also give the rows. For the
// other formats, see TestDiff_Data_HunkHeaderRows.
//
// With key-aligned diffs, an ADDED pair (Rec1()==nil) contributes zero lines to
// the left side and one to the right; a REMOVED pair is the inverse. The header
// must carry per-side counts, and a zero-count range must use the GNU form, in
// which the start is the line before the (empty) range: inserting after left
// line 1 is "-1,0", and an empty side is "0,0". Tools such as patch(1) place
// the change using that start, so an off-by-one there misplaces the row.
//
// The cases whose sides have different row counts each produce a single hunk.
// With multiple hunks, the left start line then drifts (a known limitation,
// tracked in #1390), so exact headers aren't asserted for that shape.
func TestDiff_Data_HunkHeaderCounts(t *testing.T) {
	const tbl = "items"

	testCases := []struct {
		name        string
		unified     int
		leftInsert  string
		rightInsert string
		want        []string
	}{
		{
			name:        "pure_insertion",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(3,'c')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			want:        []string{"@@ -1,0 +2 @@"},
		},
		{
			name:        "pure_deletion",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(3,'c')`,
			want:        []string{"@@ -2 +1,0 @@"},
		},
		{
			name:        "insert_at_top",
			leftInsert:  `INSERT INTO "items" VALUES (2,'b'),(3,'c')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			want:        []string{"@@ -0,0 +1 @@"},
		},
		{
			name:       "right_empty",
			leftInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'b')`,
			want:       []string{"@@ -1,2 +0,0 @@"},
		},
		{
			name:        "changed",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'B'),(3,'c')`,
			want:        []string{"@@ -2 +2 @@"},
		},
		{
			name:        "separate_changes",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'A'),(2,'b'),(3,'C'),(4,'d'),(5,'E'),(6,'f'),(7,'g')`,
			want:        []string{"@@ -1 +1 @@", "@@ -3 +3 @@", "@@ -5 +5 @@"},
		},
		{
			// A changed row and an added row in one hunk, with context.
			name:        "mixed_with_context",
			unified:     1,
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(4,'d')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'B'),(3,'c'),(4,'d')`,
			want:        []string{"@@ -1,3 +1,4 @@"},
		},
	}

	for _, format := range []string{"text", "csv", "tsv", "jsonl"} {
		t.Run(format, func(t *testing.T) {
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					got := runDiffHunkHeader(t, format, tbl, tc.unified, tc.leftInsert, tc.rightInsert)
					require.Equal(t, tc.want, parseHunkHeaders(got))
				})
			}
		})
	}
}

// TestDiff_Data_HunkHeaderRows verifies the hunk headers of the formats that
// don't print one line per row. The numbers count lines, as in any unified
// diff, and the text after them gives the table rows that the hunk shows. See
// issue #1855.
func TestDiff_Data_HunkHeaderRows(t *testing.T) {
	const sevenRows = `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g')`

	testCases := []struct {
		name        string
		format      string
		unified     int
		leftInsert  string
		rightInsert string
		want        []string
	}{
		{
			name:        "separate_changes",
			format:      "json",
			leftInsert:  sevenRows,
			rightInsert: `INSERT INTO "items" VALUES (1,'A'),(2,'b'),(3,'C'),(4,'d'),(5,'E'),(6,'f'),(7,'g')`,
			want:        []string{"@@ -4 +4 @@ row 1", "@@ -6 +6 @@ row 3", "@@ -8 +8 @@ row 5"},
		},
		{
			name:        "separate_changes",
			format:      "yaml",
			leftInsert:  sevenRows,
			rightInsert: `INSERT INTO "items" VALUES (1,'A'),(2,'b'),(3,'C'),(4,'d'),(5,'E'),(6,'f'),(7,'g')`,
			want:        []string{"@@ -2 +2 @@ row 1", "@@ -4 +4 @@ row 3", "@@ -6 +6 @@ row 5"},
		},
		{
			name:        "separate_changes",
			format:      "markdown",
			leftInsert:  sevenRows,
			rightInsert: `INSERT INTO "items" VALUES (1,'A'),(2,'b'),(3,'C'),(4,'d'),(5,'E'),(6,'f'),(7,'g')`,
			want:        []string{"@@ -3 +3 @@ row 1", "@@ -5 +5 @@ row 3", "@@ -7 +7 @@ row 5"},
		},
		{
			// Adjacent changed rows are one group of rows, but the unchanged
			// lines between the changes split it into two text hunks. Each has
			// a header with its own row.
			name:        "adjacent_changes",
			format:      "json",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'B'),(3,'C')`,
			want:        []string{"@@ -5 +5 @@ row 2", "@@ -8 +8 @@ row 3"},
		},
		{
			// The context has the end of row 1 and the start of row 3.
			name:        "context",
			format:      "json",
			unified:     3,
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'B'),(3,'c')`,
			want:        []string{"@@ -5,7 +5,7 @@ rows 1-3"},
		},
		{
			name:        "added_at_end",
			format:      "yaml",
			unified:     1,
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d')`,
			want:        []string{"@@ -3 +3,5 @@ rows 2 left, 2-4 right"},
		},
		{
			// With no context, the group of rows has no left row, so the hunk
			// has the whole of the right side's document.
			name:        "added_at_end_no_context",
			format:      "markdown",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			want:        []string{"@@ -2,0 +3,3 @@ row 3 right"},
		},
		{
			// The rows after a removed row have different numbers.
			name:        "removed_then_changed",
			format:      "markdown",
			leftInsert:  sevenRows,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(3,'c'),(4,'d'),(5,'e'),(6,'F'),(7,'g')`,
			want:        []string{"@@ -2,3 +1,0 @@ row 2 left", "@@ -8 +8 @@ row 6 left, 5 right"},
		},
		{
			// XML leaves out a NULL value, so only the left side has a line in
			// the hunk, but row 2 is in both tables.
			name:        "value_to_null",
			format:      "xml",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'),(3,'c')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,NULL),(3,'c')`,
			want:        []string{"@@ -6 +6 @@ row 2"},
		},
		{
			// The value of row 2 has another line.
			name:        "line_added_to_value",
			format:      "yaml",
			leftInsert:  `INSERT INTO "items" VALUES (1,'a'),(2,'b'||char(10)||'c'),(3,'d')`,
			rightInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'b'||char(10)||'c'||char(10)||'d'),(3,'d')`,
			want:        []string{"@@ -6 +6 @@ row 2"},
		},
		{
			name:       "right_empty",
			format:     "html",
			leftInsert: `INSERT INTO "items" VALUES (1,'a'),(2,'b')`,
			want:       []string{"@@ -1,32 +0,0 @@ rows 1-2 left"},
		},
		{
			name:        "left_empty",
			format:      "xml",
			rightInsert: `INSERT INTO "items" VALUES (1,'a')`,
			want:        []string{"@@ -0,0 +1,7 @@ row 1 right"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name+"/"+tc.format, func(t *testing.T) {
			got := runDiffHunkHeader(t, tc.format, "items", tc.unified, tc.leftInsert, tc.rightInsert)
			require.Equal(t, tc.want, parseHunkHeaders(got))
		})
	}
}

// TestDiff_Data_HunkHeaderRows_compactXML verifies that the "<records>" line
// isn't counted as part of row 1. If it were, a first row that's only in one
// table would look like a row in both, with a line changed.
func TestDiff_Data_HunkHeaderRows_compactXML(t *testing.T) {
	// Without a primary key, all the rows are in one group.
	const (
		ddl      = `CREATE TABLE t (id INTEGER, name TEXT)`
		twoRows  = `INSERT INTO t VALUES (1, 'a'), (2, 'b')`
		firstRow = `INSERT INTO t VALUES (9, 'x'), (1, 'a'), (2, 'b')`
	)

	testCases := []struct {
		name, left, right, want string
	}{
		{name: "added", left: twoRows, right: firstRow, want: "@@ -3 +3 @@ row 1 right"},
		{name: "removed", left: firstRow, right: twoRows, want: "@@ -3 +3 @@ row 1 left"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runSQLiteDiffOpts(t, map[string]any{"compact": true}, ddl, ddl, tc.left, tc.right,
				"--unified", "0", "--format", "xml")
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)
			require.Equal(t, []string{tc.want}, parseHunkHeaders(got))
		})
	}
}

// TestDiff_Data_ApplyPatch verifies that the diff of two tables, applied to the
// left table's output in the same format, gives the right table's output. So
// each hunk header must have the right line counts, and there must be one
// wherever the diff skips lines. See issue #1855.
//
// The diffs have the default number of context lines. With none, they don't
// all apply: see "Known limitations" in README.md. Formats text, csv and tsv
// aren't tested, because text pads its columns to fit the rows of each hunk,
// and the diff leaves out the header row of csv and tsv.
func TestDiff_Data_ApplyPatch(t *testing.T) {
	const (
		ddl    = `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT, city TEXT, note TEXT)`
		numRow = 20
	)
	formats := []string{"json", "yaml", "markdown", "html", "xml", "jsonl", "jsona"}

	// insert returns the statement that inserts rows 1 to last, except those
	// in omit, with a different name for those in change.
	insert := func(last int, omit, change []int) string {
		var vals []string
		for id := 1; id <= last; id++ {
			if slices.Contains(omit, id) {
				continue
			}
			name := fmt.Sprintf("name%d", id)
			if slices.Contains(change, id) {
				name = strings.ToUpper(name)
			}
			vals = append(vals, fmt.Sprintf("(%d, '%s', 'city%d', 'line%d\n@@ -1 +1 @@')", id, name, id, id))
		}
		return "INSERT INTO t VALUES " + strings.Join(vals, ", ")
	}

	testCases := []struct {
		name        string
		insertRight string
	}{
		{name: "changed_middle", insertRight: insert(numRow, nil, []int{10})},
		{name: "changed_nearby", insertRight: insert(numRow, nil, []int{9, 11})},
		{name: "changed_first", insertRight: insert(numRow, nil, []int{1})},
		{name: "changed_last", insertRight: insert(numRow, nil, []int{numRow})},
		{name: "added_at_end", insertRight: insert(numRow+2, nil, nil)},
		{name: "removed", insertRight: insert(numRow, []int{7}, nil)},
		{name: "removed_and_changed", insertRight: insert(numRow+1, []int{3, 15}, []int{5, 14, 18})},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)
			newSrc := func(name, insertStmt string) source.Source {
				src := source.Source{
					Handle:   "@test_" + name,
					Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, name+".db")),
				}
				th.ExecSQL(&src, ddl)
				th.ExecSQL(&src, insertStmt)
				return src
			}
			left := newSrc("left", insert(numRow, nil, nil))
			right := newSrc("right", tc.insertRight)
			output := func(t *testing.T, args ...string) (string, error) {
				t.Helper()
				tr := testrun.New(th.Context, t, nil).Hush().Add(left, right)
				err := tr.Exec(args...)
				return tr.Out.String(), err
			}

			for _, format := range formats {
				t.Run(format, func(t *testing.T) {
					before, err := output(t, "--format", format, left.Handle+".t")
					require.NoError(t, err)
					want, err := output(t, "--format", format, right.Handle+".t")
					require.NoError(t, err)

					patch, err := output(t, "diff", "--data", "--stop", "0", "--format", format,
						left.Handle+".t", right.Handle+".t")
					require.Error(t, err)
					require.Equal(t, 1, errz.ExitCode(err), "exit 2 means the diff aborted: %v", err)

					require.Equal(t, want, applyPatch(t, before, patch), "diff:\n%s", patch)
				})
			}
		})
	}
}

var hunkHeaderRegexp = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+\d+(?:,(\d+))? @@`)

// applyPatch applies a unified diff to text, and returns the result. It works
// as patch(1) does: it reads as many lines of each hunk as the hunk's header
// says, and replaces the hunk's old lines where it finds them, as close as
// possible to the header's start line, but after the previous hunk. (The start
// lines in sq's diffs aren't exact.) It fails the test if the header's counts
// don't match the lines that follow, or if text doesn't have the old lines.
func applyPatch(t *testing.T, text, patch string) string {
	t.Helper()

	count := func(s string) int {
		if s == "" {
			return 1 // The count is omitted if it's one.
		}
		n, err := strconv.Atoi(s)
		require.NoError(t, err)
		return n
	}

	src := strings.SplitAfter(text, "\n")
	lines := strings.SplitAfter(strings.TrimSuffix(patch, "\n"), "\n")
	require.Greater(t, len(lines), 2)
	require.True(t, strings.HasPrefix(lines[0], "--- "), lines[0])
	require.True(t, strings.HasPrefix(lines[1], "+++ "), lines[1])
	lines[len(lines)-1] += "\n"
	lines = lines[2:]

	var (
		out   strings.Builder
		pos   int // The index in src of the first line that isn't in out yet.
		drift int // How far the previous hunk was from its start line.
	)
	for len(lines) > 0 {
		header := lines[0]
		lines = lines[1:]
		m := hunkHeaderRegexp.FindStringSubmatch(header)
		require.NotNil(t, m, "expected a hunk header, but got: %s", header)

		var oldLines, newLines []string
		for count1, count2 := count(m[2]), count(m[3]); len(oldLines) < count1 || len(newLines) < count2; {
			require.NotEmpty(t, lines, "hunk is shorter than its header says: %s", header)
			line := lines[0]
			lines = lines[1:]
			switch line[0] {
			case ' ':
				oldLines = append(oldLines, line[1:])
				newLines = append(newLines, line[1:])
			case '-':
				oldLines = append(oldLines, line[1:])
			case '+':
				newLines = append(newLines, line[1:])
			default:
				require.Fail(t, "hunk is shorter than its header says", "header: %sline: %s", header, line)
			}
		}

		start, err := strconv.Atoi(m[1])
		require.NoError(t, err)
		want, at := start-1+drift, -1
		for i := pos; i+len(oldLines) <= len(src); i++ {
			if slices.Equal(src[i:i+len(oldLines)], oldLines) && (at < 0 || abs(i-want) < abs(at-want)) {
				at = i
			}
		}
		require.GreaterOrEqual(t, at, 0, "hunk doesn't match the text: %s", header)
		drift = at - (start - 1)

		out.WriteString(strings.Join(src[pos:at], ""))
		out.WriteString(strings.Join(newLines, ""))
		pos = at + len(oldLines)
	}
	out.WriteString(strings.Join(src[pos:], ""))
	return out.String()
}

func abs(n int) int {
	return max(n, -n)
}

// runDiffHunkHeader creates two SQLite databases with the given table and
// insert statements (an empty statement leaves that side's table empty), runs
// sq diff --data --unified <unified>, and returns the raw diff output. The
// table is created with an INTEGER PRIMARY KEY so the PK-aware alignment path
// is exercised.
func runDiffHunkHeader(t *testing.T, format, tbl string, unified int, leftInsert, rightInsert string) string {
	t.Helper()
	th := testh.New(t)

	leftPath := filepath.Join(tu.TempDir(t), "left_hdr.db")
	rightPath := filepath.Join(tu.TempDir(t), "right_hdr.db")

	srcLeft := source.Source{
		Handle:   "@test_left",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+leftPath),
	}
	srcRight := source.Source{
		Handle:   "@test_right",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+rightPath),
	}

	ddl := fmt.Sprintf(`CREATE TABLE "%s" ("id" INTEGER PRIMARY KEY, "val" TEXT)`, tbl)
	th.ExecSQL(&srcLeft, ddl)
	th.ExecSQL(&srcRight, ddl)
	if leftInsert != "" {
		th.ExecSQL(&srcLeft, leftInsert)
	}
	if rightInsert != "" {
		th.ExecSQL(&srcRight, rightInsert)
	}

	tr := testrun.New(th.Context, t, nil).Hush().Add(srcLeft, srcRight)
	args := []string{"diff", "--data", "--unified", strconv.Itoa(unified), "--stop", "0"}
	if format != "text" {
		args = append(args, "-f", format)
	}
	args = append(args, srcLeft.Handle+"."+tbl, srcRight.Handle+"."+tbl)

	err := tr.Exec(args...)
	require.Error(t, err, "diff must report differences (exit code 1)")
	require.Equal(t, 1, errz.ExitCode(err), "sq diff exits 1 when differences exist")

	got := tr.Out.String()
	t.Log("diff output:\n" + got)
	return got
}

// parseHunkHeaders returns all "@@ ... @@" hunk header lines from a unified
// diff output.
func parseHunkHeaders(output string) []string {
	var headers []string
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "@@") {
			headers = append(headers, line)
		}
	}
	return headers
}

// TestDiff_Data_QuotedTableNames verifies that diff --data finds tables whose
// names contain characters that must be escaped in a SLQ quoted selector:
// `\` and `"`. Each source also holds a decoy table, "path<newline>ame", with
// identical rows on both sides. If the diff's SLQ query left the backslash in
// `path\name` unescaped, the SLQ parser would decode `\n` to a newline and
// diff the decoy instead, reporting no differences. See issue #1487.
func TestDiff_Data_QuotedTableNames(t *testing.T) {
	const (
		tblBackslash = `path\name`
		tblQuote     = `a"b`
		tblDecoy     = "path\name"
	)

	// Create dir before th: cleanups run in reverse order, so dir is removed
	// only after th has closed the DB files in it. Windows can't delete a
	// file that is still open.
	dir := tu.TempDir(t)
	th := testh.New(t)

	newSrc := func(handle string, val int) source.Source {
		src := source.Source{
			Handle:   handle,
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
		}
		db := th.OpenDB(&src)
		for _, stmt := range []string{
			"CREATE TABLE " + stringz.DoubleQuote(tblBackslash) + " (v INTEGER)",
			"CREATE TABLE " + stringz.DoubleQuote(tblQuote) + " (v INTEGER)",
			"CREATE TABLE " + stringz.DoubleQuote(tblDecoy) + " (v INTEGER)",
			fmt.Sprintf("INSERT INTO %s VALUES (%d)", stringz.DoubleQuote(tblBackslash), val),
			fmt.Sprintf("INSERT INTO %s VALUES (%d)", stringz.DoubleQuote(tblQuote), val+1),
			"INSERT INTO " + stringz.DoubleQuote(tblDecoy) + " VALUES (0)",
		} {
			_, err := db.ExecContext(th.Context, stmt)
			require.NoError(t, err, stmt)
		}
		return src
	}

	srcA := newSrc("@quoted_a", 10)
	srcB := newSrc("@quoted_b", 20)

	tr := testrun.New(th.Context, t, nil).Hush().Add(srcA, srcB)
	err := tr.Exec("diff", "--data", srcA.Handle, srcB.Handle)
	require.Error(t, err)
	require.Equal(t, 1, errz.ExitCode(err), "should be exit code 1 on differences")

	out := tr.OutString()
	require.Contains(t, out, "-10\n+20", "table %q not diffed", tblBackslash)
	require.Contains(t, out, "-11\n+21", "table %q not diffed", tblQuote)
}

// TestDiff_Source_UnreadableView verifies that a SQLite view whose underlying
// table was dropped can be compared using its available metadata (#2482), but
// that a data diff still reports the failed query rather than treating the
// view as empty (#1498 and #1563).
func TestDiff_Source_UnreadableView(t *testing.T) {
	testCases := []struct {
		name     string
		flags    []string
		wantExit int
	}{
		{name: "data", flags: []string{"--data"}, wantExit: 2},
		{name: "schema", flags: []string{"--schema"}},
		{name: "overview", flags: []string{"--overview"}, wantExit: 1},
		{name: "default", wantExit: 1},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string) source.Source {
				src := source.Source{
					Handle: handle,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				for _, stmt := range []string{
					"CREATE TABLE gone (v INTEGER)",
					"CREATE VIEW broken AS SELECT * FROM gone",
					"DROP TABLE gone",
				} {
					th.ExecSQL(&src, stmt)
				}
				return src
			}

			srcA := newSrc("@listed_a")
			srcB := newSrc("@listed_b")

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(srcA, srcB)
			args := append([]string{"diff"}, tc.flags...)
			args = append(args, srcA.Handle, srcB.Handle)
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			if tc.wantExit == 0 {
				require.NoError(t, err)
				require.Empty(t, tr.OutString())
			} else {
				require.Error(t, err)
				require.Equal(t, tc.wantExit, errz.ExitCode(err), "%v", err)
				require.False(t, errz.IsErrContext(err), "want the cause, not a context error: %v", err)
				if tc.wantExit == 2 {
					require.ErrorContains(t, err, "broken")
				} else {
					// The source handles and locations differ; this isn't a read error.
					require.Contains(t, tr.OutString(), "@listed_a")
					require.Contains(t, tr.OutString(), "@listed_b")
				}
			}
			if tc.wantExit != 2 {
				// Comparing a source to itself never fails on the unreadable view.
				self := testrun.New(ctx, t, nil).Hush().Add(srcA)
				selfArgs := append([]string{"diff"}, tc.flags...)
				require.NoError(t, self.Exec(append(selfArgs, srcA.Handle, srcA.Handle)...))
				require.Empty(t, self.OutString())
			}
		})
	}
}

// TestDiff_Table_MissingBothSides verifies that a table diff naming a table
// that exists in neither source reports an error (exit 2). Previously each
// side was treated as an empty table, so the diff compared nothing, reported
// no differences, and exited 0. A table that exists on only one side is still
// diffed as all removed or all added: see TestDiff_Data_MissingTable. See
// #1498.
func TestDiff_Table_MissingBothSides(t *testing.T) {
	testCases := []struct {
		name  string
		flags []string
	}{
		{name: "default"},
		{name: "schema", flags: []string{"--schema"}},
		{name: "data", flags: []string{"--data"}},
		{name: "all", flags: []string{"--all"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string) source.Source {
				src := source.Source{
					Handle: handle,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				th.ExecSQL(&src, "CREATE TABLE t (v INTEGER)")
				return src
			}

			srcA := newSrc("@missing_a")
			srcB := newSrc("@missing_b")

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(srcA, srcB)
			args := append([]string{"diff"}, tc.flags...)
			args = append(args, srcA.Handle+".nope", srcB.Handle+".nope")
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Error(t, err, "table missing from both sources must not pass as no differences")
			require.Equal(t, 2, errz.ExitCode(err), "should be exit code 2 on error")
			require.Contains(t, err.Error(), "@missing_a.nope")
			require.Contains(t, err.Error(), "@missing_b.nope")
		})
	}
}

// TestDiff_Table_MissingOneSide_AllDrivers verifies, on every SQL driver,
// that a table diff of a table and one that doesn't exist treats the missing
// table as empty: the default diff (schema and row counts) reports
// differences, with exit code 1, rather than failing. On DuckDB, SQL Server,
// ClickHouse and Oracle, reading the metadata of the missing table used to
// fail with an error that diff didn't recognize as not found. See #1568.
func TestDiff_Table_MissingOneSide_AllDrivers(t *testing.T) {
	for _, h := range sakila.SQLAll() {
		t.Run(h, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(h)

			ctx, cancel := context.WithTimeout(th.Context, time.Minute)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(*src)
			err := tr.Exec("diff", src.Handle+"."+sakila.TblActor, src.Handle+".does_not_exist")
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Error(t, err, "diff must report differences")
			require.Equal(t, 1, errz.ExitCode(err), "want differences (exit 1), got: %v", err)
		})
	}
}

// TestDiff_Source_TableMissingOneSide verifies that a source diff, whose
// default includes each table's schema, treats a table that exists in only
// one source as empty, and reports differences (exit 1). The overview of the
// sources differs anyway, so the test also checks that the table's own diff
// is in the output.
func TestDiff_Source_TableMissingOneSide(t *testing.T) {
	testCases := []struct {
		name, src1, src2 string
		tbl              string // the table that exists only in src1
	}{
		{name: "sqlite", src1: "@blobdb", src2: "@emptydb", tbl: "blobs"},
		{name: "duckdb", src1: "@blobdb_duck", src2: "@emptydb_duck", tbl: "blobs"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src1, src2 := th.Source(tc.src1), th.Source(tc.src2)

			ctx, cancel := context.WithTimeout(th.Context, time.Minute)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(*src1, *src2)
			err := tr.Exec("diff", src1.Handle, src2.Handle)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Error(t, err, "diff must report differences")
			require.Equal(t, 1, errz.ExitCode(err), "want differences (exit 1), got: %v", err)
			require.Contains(t, tr.OutString(), "--- "+src1.Handle+"."+tc.tbl+"\n")
		})
	}
}

// TestDiff_Source_DamagedVTab verifies that a SQLite virtual table that opens,
// but fails when its rows are read, and a view of that table, fail a source diff
// only if it compares rows or row counts. See #2482.
func TestDiff_Source_DamagedVTab(t *testing.T) {
	th := testh.New(t)
	src := source.Source{
		Handle:   "@damaged",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "damaged.db")),
	}
	for _, stmt := range []string{
		"CREATE TABLE post (body TEXT)",
		"CREATE VIRTUAL TABLE post_fts USING fts5(body, content='post')",
		"CREATE VIEW a_post AS SELECT body FROM post_fts",
		"DROP TABLE post",
	} {
		th.ExecSQL(&src, stmt)
	}

	testCases := []struct {
		flag    string
		wantErr string
	}{
		{flag: ""},
		{flag: "--schema"},
		{flag: "--overview"},
		{flag: "--counts", wantErr: "row count is unknown for 2 tables: @damaged.a_post, @damaged.post_fts"},
		{flag: "--data", wantErr: "no such table: main.post"},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.flag), func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(src)
			args := []string{"diff", src.Handle, src.Handle}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			err := tr.Exec(args...)
			if tc.wantErr == "" {
				require.NoError(t, err)
				require.Empty(t, tr.OutString())
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
			require.Equal(t, 2, errz.ExitCode(err))
		})
	}
}

// TestDiff_Table_QueryableWithoutMeta verifies that a table data diff runs the
// data queries even when neither side has table metadata, as long as the
// relation can be queried. SQLite's sqlite_schema has no catalog entry of its
// own, so its table metadata is absent, but it can be queried. A check that
// the table exists in either source must not stop that diff.
func TestDiff_Table_QueryableWithoutMeta(t *testing.T) {
	testCases := []struct {
		name  string
		flags []string
	}{
		{name: "data", flags: []string{"--data"}},
		{name: "all", flags: []string{"--all"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle, tbl string) source.Source {
				src := source.Source{
					Handle: handle,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				th.ExecSQL(&src, "CREATE TABLE "+tbl+" (v INTEGER)")
				return src
			}

			srcA := newSrc("@nometa_a", "apple")
			srcB := newSrc("@nometa_b", "banana")

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(srcA, srcB)
			args := append([]string{"diff"}, tc.flags...)
			args = append(args, srcA.Handle+".sqlite_schema", srcB.Handle+".sqlite_schema")
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "should be exit code 1 on differences")

			got := tr.OutString()
			requireHasDiffLine(t, got, "-", "apple", "left catalog row")
			requireHasDiffLine(t, got, "+", "banana", "right catalog row")
		})
	}
}

// TestDiff_Table_UnreadableView verifies that a data diff reports an error
// when a listed view's data query fails, rather than treating it as empty.
// Schema comparisons use the view's known metadata and error (#2482). A row
// count diff reports an error, because the view's count is unknown, not zero.
// The other table exists but is empty.
//
// The view is named "Broken", and is also diffed as "broken" and "BROKEN":
// SQLite resolves names case-insensitively, so each spelling names the same
// listed view. See #1498 and #1563.
func TestDiff_Table_UnreadableView(t *testing.T) {
	testCases := []struct {
		name     string
		view     string
		reversed bool     // the view is the right operand
		flags    []string // nil means --data
		wantExit int
	}{
		{name: "exact", view: "Broken", wantExit: 2},
		{name: "lower", view: "broken", wantExit: 2},
		{name: "upper", view: "BROKEN", wantExit: 2},
		{name: "lower_reversed", view: "broken", reversed: true, wantExit: 2},
		{name: "lower_all", view: "broken", flags: []string{"--all"}, wantExit: 2},
		{name: "default", view: "broken", flags: []string{}, wantExit: 1},
		{name: "schema", view: "broken", flags: []string{"--schema"}, wantExit: 1},
		{name: "schema_reversed", view: "broken", reversed: true, flags: []string{"--schema"}, wantExit: 1},
		{name: "counts", view: "broken", flags: []string{"--counts"}, wantExit: 2},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string, stmts ...string) source.Source {
				src := source.Source{
					Handle: handle,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				for _, stmt := range stmts {
					th.ExecSQL(&src, stmt)
				}
				return src
			}

			srcA := newSrc("@listed_tbl_a",
				"CREATE TABLE gone (v INTEGER)",
				"CREATE VIEW Broken AS SELECT * FROM gone",
				"DROP TABLE gone",
			)
			srcB := newSrc("@listed_tbl_b", "CREATE TABLE empty (v INTEGER)")

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			viewArg, emptyArg := srcA.Handle+"."+tc.view, srcB.Handle+".empty"
			flags := tc.flags
			if flags == nil {
				flags = []string{"--data"}
			}
			args := append([]string{"diff"}, flags...)
			if tc.reversed {
				args = append(args, emptyArg, viewArg)
			} else {
				args = append(args, viewArg, emptyArg)
			}

			tr := testrun.New(ctx, t, nil).Hush().Add(srcA, srcB)
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Error(t, err)
			require.Equal(t, tc.wantExit, errz.ExitCode(err))
			switch {
			case tc.name == "counts":
				require.ErrorContains(t, err, "row count is unknown for table @listed_tbl_a.Broken")
			case tc.wantExit == 2:
				require.ErrorContains(t, err, viewArg)
			default:
				require.Contains(t, tr.OutString(), "no such table: main.gone")
				require.Contains(t, tr.OutString(), "view_definition:")
			}
		})
	}
}

// TestDiff_Table_BothUnreadableViews verifies that two identical unreadable
// views compare equal in metadata-only modes (#2482), but still fail a data
// diff rather than being treated as absent (#1563). They also fail a row count
// diff, because neither count is known.
func TestDiff_Table_BothUnreadableViews(t *testing.T) {
	testCases := []struct {
		name    string
		flags   []string
		wantErr string
	}{
		{name: "default"},
		{name: "schema", flags: []string{"--schema"}},
		{name: "counts", flags: []string{"--counts"}, wantErr: "row count is unknown for 2 tables"},
		{name: "data", flags: []string{"--data"}, wantErr: "matches a table in source metadata"},
		{name: "all", flags: []string{"--all"}, wantErr: "matches a table in source metadata"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string) source.Source {
				src := source.Source{
					Handle: handle,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				for _, stmt := range []string{
					"CREATE TABLE gone (v INTEGER)",
					"CREATE VIEW broken AS SELECT * FROM gone",
					"DROP TABLE gone",
				} {
					th.ExecSQL(&src, stmt)
				}
				return src
			}

			srcA := newSrc("@nometa_listed_a")
			srcB := newSrc("@nometa_listed_b")

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(srcA, srcB)
			args := append([]string{"diff"}, tc.flags...)
			args = append(args, srcA.Handle+".broken", srcB.Handle+".broken")
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Equal(t, 2, errz.ExitCode(err), "should be exit code 2 on error: %v", err)
				require.NotContains(t, err.Error(), "not found in either source")
			} else {
				require.NoError(t, err)
				require.Empty(t, tr.OutString())
			}
		})
	}
}

// TestDiff_Table_CaseMismatchExactEngine verifies that, on an engine that
// resolves a quoted table name exactly, a table diff naming a table that
// differs from a listed table only in case treats it as missing. Postgres has
// "actor", but no "ACTOR", so diffing ACTOR against actor shows actor as all
// added (exit 1), rather than reporting ACTOR as a listed table that can't be
// read (exit 2). See #1563.
func TestDiff_Table_CaseMismatchExactEngine(t *testing.T) {
	tu.SkipShort(t, true)

	testCases := []struct {
		name  string
		flags []string
	}{
		{name: "default"},
		{name: "schema", flags: []string{"--schema"}},
		{name: "data", flags: []string{"--data"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Pg)

			ctx, cancel := context.WithTimeout(th.Context, 60*time.Second)
			defer cancel()

			tr := testrun.New(ctx, t, nil).Hush().Add(*src)
			args := append([]string{"diff"}, tc.flags...)
			args = append(args, src.Handle+".ACTOR", src.Handle+"."+sakila.TblActor)
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "should be exit code 1 on differences: %v", err)
			require.NotEmpty(t, tr.OutString())
		})
	}
}

// TestDiff_Table_MetaErrorNotCanceled verifies that a table diff whose table
// metadata can't be read reports that error, rather than only "canceled". A
// CSV source's table must be named "data", so reading the metadata of "DATA"
// fails. The two sides' metadata is fetched in parallel, and that failure
// canceled the other side's fetch, which the metadata cache then kept: the
// diff's error combined the CSV error with the cancellation, and the CLI
// printed only "canceled". See #1563.
func TestDiff_Table_MetaErrorNotCanceled(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)

	csvPath := filepath.Join(dir, "x.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("a,b\n1,2\n"), 0o600))
	src := source.Source{Handle: "@meta_err_csv", Location: location.Parse(drivertype.CSV, csvPath)}

	ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
	defer cancel()

	tr := testrun.New(ctx, t, nil).Hush().Add(src)
	err := tr.Exec("diff", "--schema", src.Handle+".DATA", src.Handle+".data")
	require.NoError(t, ctx.Err(), "diff must complete, not block")
	require.Error(t, err)
	require.Equal(t, 2, errz.ExitCode(err), "should be exit code 2 on error: %v", err)
	require.False(t, errz.IsErrContext(err), "want the cause, not a context error: %v", err)
	require.Contains(t, err.Error(), "DATA")
}

// TestDiff_Table_ListedMatchIsASCIIOnly verifies that, when a table diff checks
// whether a named table is listed by its source, names are matched ignoring
// case for ASCII letters only. SQLite folds only ASCII case, so a table named
// with U+212A KELVIN SIGN is distinct from "K", although Unicode case folding
// equates them. Here the left source has only the Kelvin table, so "K" on the
// left is absent, and is diffed as empty: the right table's row is reported as
// added (exit 1), rather than "K" being treated as listed and failing (exit 2).
func TestDiff_Table_ListedMatchIsASCIIOnly(t *testing.T) {
	const kelvin = "K"

	testCases := []struct {
		name     string
		reversed bool
		flags    []string // defaults to --data
		wantPrfx string
	}{
		{name: "data", wantPrfx: "+"},
		{name: "reversed", reversed: true, wantPrfx: "-"},
		{name: "all", flags: []string{"--all"}, wantPrfx: "+"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string, stmts ...string) source.Source {
				src := source.Source{
					Handle: handle,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				for _, stmt := range stmts {
					th.ExecSQL(&src, stmt)
				}
				return src
			}

			srcA := newSrc("@kelvin_a",
				"CREATE TABLE "+stringz.DoubleQuote(kelvin)+" (v INTEGER)",
				"INSERT INTO "+stringz.DoubleQuote(kelvin)+" VALUES (2)",
			)
			srcB := newSrc("@kelvin_b",
				"CREATE TABLE K (v INTEGER)",
				"INSERT INTO K VALUES (1)",
			)

			ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
			defer cancel()

			flags := tc.flags
			if flags == nil {
				flags = []string{"--data"}
			}
			args := append([]string{"diff"}, flags...)
			if tc.reversed {
				args = append(args, srcB.Handle+".K", srcA.Handle+".K")
			} else {
				args = append(args, srcA.Handle+".K", srcB.Handle+".K")
			}

			tr := testrun.New(ctx, t, nil).Hush().Add(srcA, srcB)
			err := tr.Exec(args...)
			require.NoError(t, ctx.Err(), "diff must complete, not block")
			require.Error(t, err)
			require.Equal(t, 1, errz.ExitCode(err), "should be exit code 1 on differences: %v", err)
			requireHasDiffLine(t, tr.OutString(), tc.wantPrfx, "1", "row of the one-sided table")
		})
	}
}

// TestDiff_Data_SqlitePrefixedTable verifies that a source diff compares a
// SQLite table whose name starts with "sqlite" plus one more character, such
// as "sqlite1data". The SQLite driver's table listing filtered internal tables
// with NOT LIKE 'sqlite_%', in which "_" matches any character, so such a table
// was never listed: the diff skipped it and reported no differences. See #1534.
func TestDiff_Data_SqlitePrefixedTable(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)

	newSrc := func(handle string, val int) source.Source {
		src := source.Source{
			Handle:   handle,
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
		}
		th.ExecSQL(&src, "CREATE TABLE sqlite1data (v INTEGER)")
		th.ExecSQL(&src, fmt.Sprintf("INSERT INTO sqlite1data VALUES (%d)", val))
		return src
	}

	srcA := newSrc("@prefix_a", 1)
	srcB := newSrc("@prefix_b", 2)

	ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
	defer cancel()

	tr := testrun.New(ctx, t, nil).Hush().Add(srcA, srcB)
	err := tr.Exec("diff", "--data", srcA.Handle, srcB.Handle)
	require.NoError(t, ctx.Err(), "diff must complete, not block")
	require.Error(t, err, "sqlite1data differs, so diff must report differences")
	require.Equal(t, 1, errz.ExitCode(err), "should be exit code 1 on differences")

	got := tr.OutString()
	require.Contains(t, got, srcA.Handle+".sqlite1data")
	requireHasDiffLine(t, got, "-", "1", "left row of sqlite1data")
	requireHasDiffLine(t, got, "+", "2", "right row of sqlite1data")
}
