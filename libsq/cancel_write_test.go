package libsq_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// cancelWriter is a libsq.RecordWriter that ignores its records. It calls cancel when the
// first one arrives, as if the user interrupted sq.
type cancelWriter struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Open implements libsq.RecordWriter.
func (w *cancelWriter) Open(context.Context, context.CancelFunc, record.Meta) (chan<- record.Record, <-chan error,
	error,
) {
	recCh := make(chan record.Record)
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		for range recCh {
			w.cancel()
		}
	}()
	return recCh, make(chan error), nil
}

// Wait implements libsq.RecordWriter.
func (w *cancelWriter) Wait() (int64, error) {
	<-w.done
	return 0, nil
}

// TestCancel_WriteReturnsRows verifies that if the user interrupts sq while it reads the
// rows of a write, the error says that the write may have been saved. SQLite and DuckDB
// have saved it by then.
func TestCancel_WriteReturnsRows(t *testing.T) {
	t.Parallel()
	const count = 50_000
	const numbers = "WITH RECURSIVE x(a) AS (SELECT 1 UNION ALL SELECT a + 1 FROM x WHERE a < 50000) "

	run := map[string]func(ctx context.Context, grip driver.Grip, query string, w libsq.RecordWriter) error{
		"QuerySQL": func(ctx context.Context, grip driver.Grip, query string, w libsq.RecordWriter) error {
			return libsq.QuerySQL(ctx, grip, nil, w, nil, query)
		},
		"QueryResults": func(ctx context.Context, grip driver.Grip, query string, w libsq.RecordWriter) error {
			_, err := libsq.QueryResults(ctx, grip, query, func(int) (libsq.RecordWriter, error) { return w, nil })
			return err
		},
		"ExecStmt": func(ctx context.Context, grip driver.Grip, query string, w libsq.RecordWriter) error {
			rules := grip.SQLDriver().(driver.Scripter).ScriptSupport().Rules
			stmt, err := sqlsplit.New(strings.NewReader(query), rules).Next()
			if err != nil {
				return err
			}
			_, err = libsq.ExecStmt(ctx, grip, stmt, func(int) (libsq.RecordWriter, error) { return w, nil })
			return err
		},
	}

	for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
		for name, fn := range run {
			t.Run(typ.String()+"/"+name, func(t *testing.T) {
				t.Parallel()
				th := testh.New(t)
				grip := th.Open(th.Add(&source.Source{
					Handle:   "@new",
					Location: location.Parse(typ, typ.String()+"://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "new.db"))),
				}))
				_, err := libsq.ExecSQL(th.Context, grip, nil, "CREATE TABLE t (a INT)")
				require.NoError(t, err)

				query := func(sql string) error {
					ctx, cancel := context.WithCancel(th.Context)
					defer cancel()
					return fn(ctx, grip, sql, &cancelWriter{cancel: cancel})
				}
				err = query(numbers + "SELECT a FROM x")
				require.ErrorIs(t, err, context.Canceled)
				require.False(t, errz.Has[*driver.CanceledWriteError](err), "it only reads")

				write := numbers + "INSERT INTO t SELECT a FROM x RETURNING a"
				if typ == drivertype.DuckDB && name != "QuerySQL" {
					// DuckDB also has this, which looks more like a query.
					write = "WITH x AS (INSERT INTO t SELECT range FROM range(50000) RETURNING a) SELECT a FROM x"
				}
				err = query(write)
				require.ErrorIs(t, err, context.Canceled)
				require.True(t, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
				db, err := grip.DB(th.Context)
				require.NoError(t, err)
				var got int
				require.NoError(t, db.QueryRowContext(th.Context, "SELECT COUNT(*) FROM t").Scan(&got))
				require.Equal(t, count, got)

				// It's canceled before it starts, so nothing is saved.
				ctx, cancel := context.WithCancel(th.Context)
				cancel()
				err = fn(ctx, grip, "DELETE FROM t RETURNING a", &cancelWriter{cancel: cancel})
				require.ErrorIs(t, err, context.Canceled)
				require.False(t, errz.Has[*driver.CanceledWriteError](err))
				require.NoError(t, db.QueryRowContext(th.Context, "SELECT COUNT(*) FROM t").Scan(&got))
				require.Equal(t, count, got)
			})
		}
	}
}
