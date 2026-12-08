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
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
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
					Handle:   handle,
					Type:     drivertype.SQLite,
					Location: "sqlite3://" + filepath.Join(dir, strings.TrimPrefix(handle, "@")+".db"),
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
// stream before it returns the error, so the collation sees the end of the
// data, and the diff completes. Here the rows read before the failure match,
// so the diff would report no differences, and no error, for data it never
// compared. That's a race, so the diff is repeated.
func TestExecTableDiff_LateQueryErrorReported(t *testing.T) {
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
	left := newSrc("@late_a", "CREATE TABLE v (x INTEGER)", "INSERT INTO v VALUES (1)")
	// The view's second row overflows, so its query fails after the first row,
	// which matches the left side's only row.
	right := newSrc("@late_b",
		"CREATE TABLE t (v INTEGER)",
		"INSERT INTO t VALUES (1), (2)",
		"CREATE VIEW v AS SELECT CASE WHEN v = 2 THEN abs(-9223372036854775807 - 1) ELSE v END AS x FROM t",
	)

	ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
	defer cancel()

	ru := th.Run()
	require.NoError(t, cli.FinishRunInit(ctx, ru))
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

	for i := range 2500 {
		hasDiffs, err := diff.ExecTableDiff(ctx, cfg, left, "v", right, "v")
		require.Error(t, err, "attempt %d: the query error was lost; hasDiffs=%t", i, hasDiffs)
		require.ErrorContains(t, err, "integer overflow", "attempt %d", i)
	}
}
