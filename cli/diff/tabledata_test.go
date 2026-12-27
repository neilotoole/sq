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
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// failingHunkWriter is a [diff.RecordHunkWriter] whose WriteHunk fails. It
// waits first, so that the collation can fill the record pair buffer.
type failingHunkWriter struct{}

func (failingHunkWriter) WriteHunk(_ context.Context, hunk *diffdoc.Hunk, _, _ record.Meta, _ []record.Pair) {
	time.Sleep(100 * time.Millisecond)
	hunk.Seal(nil, errz.New("hunk write failed"))
}

// TestExecTableDiff_HunkWriteFailureDoesNotHang verifies that when writing the
// diff fails, the table data diff returns the error, rather than hanging. The
// diff stops reading record pairs when it fails, so the collation, blocked
// sending to a full buffer, must observe the cancellation: the differ waits for
// it before returning. Both the positional and the key-aware collation are
// covered.
func TestExecTableDiff_HunkWriteFailureDoesNotHang(t *testing.T) {
	testCases := []struct {
		name string
		ddl  string
	}{
		{name: "positional", ddl: "CREATE TABLE rows (id INTEGER, v INTEGER)"},
		{name: "keyed", ddl: "CREATE TABLE rows (id INTEGER PRIMARY KEY, v INTEGER)"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			// Each table has 5,000 rows, and every row differs, which is more
			// pairs than the buffer holds.
			newSrc := func(handle string, shift int) *source.Source {
				src := &source.Source{
					Handle: handle,
					Type:   drivertype.SQLite,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				th.ExecSQL(src, tc.ddl)
				th.ExecSQL(src, `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i < 5000)
INSERT INTO rows SELECT i, i + ? FROM seq`, shift)
				return src
			}
			left, right := newSrc("@hunk_a", 0), newSrc("@hunk_b", 1)

			ctx, cancel := context.WithTimeout(th.Context, 10*time.Second)
			defer cancel()
			ctx = options.NewContext(ctx, options.Options{tuning.OptRecBufSize.Key(): 1024})

			ru := th.Run()
			require.NoError(t, cli.FinishRunInit(ctx, ru))
			require.NoError(t, ru.Config.Collection.Add(left))
			require.NoError(t, ru.Config.Collection.Add(right))
			ru.Out = &bytes.Buffer{}

			cfg := &diff.Config{
				Run:              ru,
				Modes:            &diff.Modes{Data: true},
				HunkMaxSize:      1,
				RecordHunkWriter: failingHunkWriter{},
				Colors:           diffdoc.NewColors(),
				Concurrency:      1,
			}

			// The hang this guards against ignores ctx, so the diff runs on a
			// goroutine: the test fails at the deadline, rather than blocking
			// until the test binary times out.
			errCh := make(chan error, 1)
			go func() {
				_, err := diff.ExecTableDiff(ctx, cfg, left, "rows", right, "rows")
				errCh <- err
			}()

			select {
			case <-time.After(15 * time.Second):
				t.Fatal("diff didn't return")
			case err := <-errCh:
				require.NoError(t, ctx.Err(), "diff must return, not block")
				require.ErrorContains(t, err, "hunk write failed")
			}
		})
	}
}

// TestExecTableDiff_LateQueryErrorReported verifies that a data query that
// fails after its last row is reported. The query engine closes the record
// stream before it returns the error, so a collation that took the close for
// the end of the data would complete the diff. Here the rows read before the
// failure match, so the diff would report no differences, and no error, for
// data it never compared. That was a race, so the diff is repeated. With
// --stop 0 the query cancels the diff itself; with the default --stop 3 the
// collation must find the error, when it reads past the right side's last
// record. See #1586 and #1602.
func TestExecTableDiff_LateQueryErrorReported(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)

	newSrc := func(handle string, stmts ...string) *source.Source {
		src := &source.Source{
			Handle:   handle,
			Type:     drivertype.SQLite,
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
		}
		for _, stmt := range stmts {
			th.ExecSQL(src, stmt)
		}
		return src
	}
	left := newSrc("@late_a", "CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES (1)")
	// The view's second row overflows, so its query fails after the first row,
	// which matches the left side's only row.
	right := newSrc("@late_b",
		"CREATE TABLE t (v INTEGER)",
		"INSERT INTO t VALUES (1), (2)",
		"CREATE VIEW v AS SELECT CASE WHEN v = 2 THEN abs(-9223372036854775807 - 1) ELSE v END AS x FROM t",
	)

	ru := th.Run()
	require.NoError(t, cli.FinishRunInit(th.Context, ru))
	require.NoError(t, ru.Config.Collection.Add(left))
	require.NoError(t, ru.Config.Collection.Add(right))
	ru.Out = &bytes.Buffer{}

	pr := output.NewPrinting()
	cfg := &diff.Config{
		Run:         ru,
		Modes:       &diff.Modes{Data: true},
		Lines:       3,
		Printing:    pr,
		Colors:      diffdoc.NewColors(),
		Concurrency: 1,
	}
	cfg.RecordHunkWriter = diff.NewRecordHunkWriterAdapter(pr, tablew.NewRecordWriter, cfg.Lines)

	for _, stop := range []int{0, 3} {
		cfg.StopAfter = stop
		// Each --stop value gets its own deadline: under the race detector,
		// 2500 diffs take several seconds.
		ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
		for i := range 2500 {
			hasDiffs, err := diff.ExecTableDiff(ctx, cfg, left, "v", right, "v")
			require.NoError(t, ctx.Err(), "--stop %d, attempt %d: deadline", stop, i)
			require.Error(t, err, "--stop %d, attempt %d: the query error was lost; hasDiffs=%t", stop, i, hasDiffs)
			require.ErrorContains(t, err, "integer overflow", "--stop %d, attempt %d", stop, i)
		}
		cancel()
	}
}

// TestExecTableDiff_StopQueryError verifies that --stop doesn't turn a data
// query error into a stopped diff, and doesn't report a query error that
// happens after the diff stopped. The query engine closes the record stream
// before it returns a query error, so the collation could mistake a failed
// read for the end of the data, and find a difference that isn't there. And
// whether an error after the stop was reported depended on whether the query
// got to it before the diff stopped. Both were races, so each diff is
// repeated. Both the positional and the key-aware collation are covered: the
// right side's x column overflows on one row, in a view (which has no primary
// key) or a generated column. And the diff must report a query that fails on
// its first row, before it returns any results, with either collation, and on
// either side for the key-aware one. See #1602.
func TestExecTableDiff_StopQueryError(t *testing.T) {
	// overflow is a SQLite expression that fails with an integer overflow.
	const overflow = "abs(-9223372036854775807 - 1)"

	testCases := []struct {
		name  string
		left  []string
		right []string
		// wantErr is the query error the diff must report, if the query fails
		// before the diff can stop. If it's empty, the diff stops before the
		// row that fails, and must report that more differences exist.
		wantErr string
	}{
		{
			// The first row differs, which reaches the limit. The second row
			// fails, so the diff can't know whether more differences exist.
			name: "positional/fails_before_stop",
			left: []string{"CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES (1), (3)"},
			right: []string{
				"CREATE TABLE t (id INTEGER)",
				"INSERT INTO t VALUES (1), (2)",
				"CREATE VIEW v AS SELECT CASE WHEN id = 2 THEN " + overflow + " ELSE 2 END AS x FROM t",
			},
			wantErr: "integer overflow",
		},
		{
			// The first two rows differ, so the diff stops at the second, before
			// the third row, which fails.
			name: "positional/fails_after_stop",
			left: []string{"CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES (1), (3), (5)"},
			right: []string{
				"CREATE TABLE t (id INTEGER)",
				"INSERT INTO t VALUES (1), (2), (3)",
				"CREATE VIEW v AS SELECT CASE WHEN id = 3 THEN " + overflow + " ELSE id * 2 END AS x FROM t",
			},
		},
		{
			// The right query's first row fails to scan, so the query fails
			// before it returns any results.
			name:    "positional/fails_first_row",
			left:    []string{"CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES (1), (2)"},
			right:   []string{"CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES ('bad'), (2)"},
			wantErr: `"bad"`,
		},
		{
			name: "keyed/fails_before_stop",
			left: []string{
				"CREATE TABLE v (id INTEGER PRIMARY KEY, x INTEGER)",
				"INSERT INTO v VALUES (1, 1), (2, 3)",
			},
			right: []string{
				// SQLite computes a generated column on insert, so it's added
				// after the rows.
				"CREATE TABLE v (id INTEGER PRIMARY KEY)",
				"INSERT INTO v (id) VALUES (1), (2)",
				"ALTER TABLE v ADD COLUMN x INTEGER GENERATED ALWAYS AS (CASE WHEN id = 2 THEN " +
					overflow + " ELSE 2 END) VIRTUAL",
			},
			wantErr: "integer overflow",
		},
		{
			// Left rows 1 and 2 are removed, so the key merge stops at row 2,
			// before it reads right row 4, which fails. Aligned by position,
			// the diff would read right row 4 at the second pair, before it
			// could stop, and report the error: so this case also shows that
			// the diff aligns by key.
			name: "keyed/fails_after_stop",
			left: []string{
				"CREATE TABLE v (id INTEGER PRIMARY KEY, x INTEGER)",
				"INSERT INTO v VALUES (1, 1), (2, 2), (3, 3)",
			},
			right: []string{
				// SQLite computes a generated column on insert, so it's added
				// after the rows.
				"CREATE TABLE v (id INTEGER PRIMARY KEY)",
				"INSERT INTO v (id) VALUES (3), (4)",
				"ALTER TABLE v ADD COLUMN x INTEGER GENERATED ALWAYS AS (CASE WHEN id = 4 THEN " +
					overflow + " ELSE id END) VIRTUAL",
			},
		},
		{
			// The right query's first row fails to scan, so the query fails
			// before it returns any results.
			name: "keyed/fails_first_row",
			left: []string{
				"CREATE TABLE v (id INTEGER PRIMARY KEY, x INTEGER)",
				"INSERT INTO v VALUES (1, 1), (2, 2)",
			},
			right: []string{
				"CREATE TABLE v (id INTEGER PRIMARY KEY, x INTEGER)",
				"INSERT INTO v VALUES (1, 'bad'), (2, 2)",
			},
			wantErr: `"bad"`,
		},
		{
			name: "keyed/left_fails_first_row",
			left: []string{
				"CREATE TABLE v (id INTEGER PRIMARY KEY, x INTEGER)",
				"INSERT INTO v VALUES (1, 'bad'), (2, 2)",
			},
			right: []string{
				"CREATE TABLE v (id INTEGER PRIMARY KEY, x INTEGER)",
				"INSERT INTO v VALUES (1, 1), (2, 2)",
			},
			wantErr: `"bad"`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			th := testh.New(t)

			newSrc := func(handle string, stmts []string) *source.Source {
				src := &source.Source{
					Handle: handle,
					Type:   drivertype.SQLite,
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
				}
				for _, stmt := range stmts {
					th.ExecSQL(src, stmt)
				}
				return src
			}
			left, right := newSrc("@stop_a", tc.left), newSrc("@stop_b", tc.right)

			ctx, cancel := context.WithTimeout(th.Context, 60*time.Second)
			defer cancel()

			ru := th.Run()
			require.NoError(t, cli.FinishRunInit(ctx, ru))
			require.NoError(t, ru.Config.Collection.Add(left))
			require.NoError(t, ru.Config.Collection.Add(right))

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

			keyed, err := diff.UsesKeyMerge(ctx, ru,
				source.Table{Handle: left.Handle, Name: "v"}, source.Table{Handle: right.Handle, Name: "v"})
			require.NoError(t, err)
			require.Equal(t, strings.HasPrefix(tc.name, "keyed/"), keyed, "collation path")

			for i := range 1000 {
				out := &bytes.Buffer{}
				ru.Out = out
				hasDiffs, err := diff.ExecTableDiff(ctx, cfg, left, "v", right, "v")
				if tc.wantErr != "" {
					require.Error(t, err, "attempt %d: the query error was lost; output:\n%s", i, out)
					require.ErrorContains(t, err, tc.wantErr, "attempt %d", i)
					continue
				}
				require.NoError(t, err, "attempt %d", i)
				require.True(t, hasDiffs, "attempt %d", i)
				require.Contains(t, out.String(), "stopped after 1 difference; more exist", "attempt %d", i)
			}
		})
	}
}

// blockedHunkWriter is a [diff.RecordHunkWriter] whose WriteHunk blocks until
// ctx is done, as a write to a pipe that nothing reads would, and then fails
// with ctx's cause.
type blockedHunkWriter struct{}

func (blockedHunkWriter) WriteHunk(ctx context.Context, hunk *diffdoc.Hunk, _, _ record.Meta, _ []record.Pair) {
	<-ctx.Done()
	hunk.Seal(nil, context.Cause(ctx))
}

// TestExecTableDiff_NoStopQueryErrorWhileHunkWriterBlocked verifies that with
// --stop 0, a data query error is reported at once, even while the diff's
// hunk writer is blocked. The record buffer holds one record, so the
// collation is blocked handing a pair to the exec goroutine, itself blocked in
// the hunk writer, when the right query fails, on its fifth row. Every error
// is certain to be reported with --stop 0, so the query cancels the diff
// itself. See #1602.
func TestExecTableDiff_NoStopQueryErrorWhileHunkWriterBlocked(t *testing.T) {
	dir := tu.TempDir(t)
	th := testh.New(t)

	newSrc := func(handle string, stmts ...string) *source.Source {
		src := &source.Source{
			Handle:   handle,
			Type:     drivertype.SQLite,
			Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db")),
		}
		for _, stmt := range stmts {
			th.ExecSQL(src, stmt)
		}
		return src
	}
	left := newSrc("@blocked_a", "CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES (11), (12), (13), (14), (15), (16)")
	right := newSrc("@blocked_b",
		"CREATE TABLE t (v INTEGER)",
		"INSERT INTO t VALUES (1), (2), (3), (4), (5), (6)",
		"CREATE VIEW v AS SELECT CASE WHEN v = 5 THEN abs(-9223372036854775807 - 1) ELSE v END AS x FROM t",
	)

	ctx, cancel := context.WithTimeout(th.Context, 10*time.Second)
	defer cancel()
	ctx = options.NewContext(ctx, options.Options{tuning.OptRecBufSize.Key(): 1})

	ru := th.Run()
	require.NoError(t, cli.FinishRunInit(ctx, ru))
	require.NoError(t, ru.Config.Collection.Add(left))
	require.NoError(t, ru.Config.Collection.Add(right))
	ru.Out = &bytes.Buffer{}

	cfg := &diff.Config{
		Run:              ru,
		Modes:            &diff.Modes{Data: true},
		HunkMaxSize:      1,
		RecordHunkWriter: blockedHunkWriter{},
		Colors:           diffdoc.NewColors(),
		Concurrency:      1,
	}

	start := time.Now()
	_, err := diff.ExecTableDiff(ctx, cfg, left, "v", right, "v")
	require.NoError(t, ctx.Err(), "diff must complete, not wait for the blocked hunk writer")
	require.Less(t, time.Since(start), 5*time.Second)
	require.ErrorContains(t, err, "integer overflow")
}

// TestResultColumns verifies that resultColumns returns the names of the
// columns that a read of a table returns, in the order it returns them,
// whether or not the table has rows. It also verifies the error that
// sortedColumns returns when the names can't be had: it names the table, and
// isn't a not-found error, even when the table wasn't found, so that the
// failure of a side that has rows can't be taken for that of a table that
// doesn't exist (sq#1598).
func TestResultColumns(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@result_cols",
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "result_cols.db")),
	}
	th.ExecSQL(src, "CREATE TABLE no_rows (b INTEGER, a TEXT)")
	th.ExecSQL(src, "CREATE TABLE has_rows (b INTEGER, a TEXT, c REAL)")
	th.ExecSQL(src, "INSERT INTO has_rows VALUES (1, 'x', 1.5), (2, 'y', 2.5)")
	th.ExecSQL(src, "CREATE VIEW other_order AS SELECT c, b FROM has_rows")

	ru := th.Run()
	require.NoError(t, cli.FinishRunInit(th.Context, ru))
	require.NoError(t, ru.Config.Collection.Add(src))

	for name, want := range map[string][]string{
		"no_rows":     {"b", "a"},
		"has_rows":    {"b", "a", "c"},
		"other_order": {"c", "b"},
	} {
		td := source.Table{Handle: src.Handle, Name: name}
		got, err := diff.ResultColumns(th.Context, run.NewQueryContext(ru, nil), td)
		require.NoError(t, err, name)
		require.Equal(t, want, got, name)

		got, err = diff.SortedColumns(th.Context, run.NewQueryContext(ru, nil), td)
		require.NoError(t, err, name)
		require.Equal(t, want, got, name)
	}

	missing := source.Table{Handle: src.Handle, Name: "missing"}
	_, err := diff.ResultColumns(th.Context, run.NewQueryContext(ru, nil), missing)
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)

	got, err := diff.SortedColumns(th.Context, run.NewQueryContext(ru, nil), missing)
	require.Nil(t, got)
	require.ErrorContains(t, err, "read @result_cols.missing in sorted order: get result columns: ")
	require.ErrorContains(t, err, "no such table")
	require.False(t, errz.Has[*driver.NotExistError](err), "the error must not be a not-found error")
}
