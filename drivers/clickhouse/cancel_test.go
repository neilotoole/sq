package clickhouse_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
)

// TestCancel verifies that the server stops a statement that's canceled, and that the error says
// if the statement may have saved something.
func TestCancel(t *testing.T) {
	// slow returns a row every 0.1 seconds, in blocks of 3 rows, for longer than the test waits.
	const slow = "SELECT number AS a FROM numbers(1000) WHERE sleepEachRow(0.1) = 0\n" +
		"SETTINGS max_block_size = 3, max_threads = 1, " +
		"min_insert_block_size_rows = 1, min_insert_block_size_bytes = 1"

	exec := func(ctx context.Context, st *scriptTest, query string) error {
		_, err := libsq.ExecSQL(ctx, st.grip, nil, query)
		return err
	}
	testCases := []struct {
		run   func(ctx context.Context, st *scriptTest, query string) error
		name  string
		query func(schema string) string

		// table is the table that the statement writes to, if any.
		table string

		// wantRows is true if some of the rows are in the table afterwards.
		wantRows    bool
		wantUnknown bool
	}{
		{
			name: "insert", run: exec, table: "t", wantRows: true, wantUnknown: true,
			query: func(schema string) string { return "INSERT INTO " + schema + ".t " + slow },
		},
		{
			// The table is left with some of its rows on ClickHouse 25.8, but not on 26.12.
			name: "create_table_as", run: exec, table: "u", wantUnknown: true,
			query: func(schema string) string {
				return "CREATE TABLE " + schema + ".u ENGINE = MergeTree ORDER BY a AS " + slow
			},
		},
		{
			name: "select",
			run: func(ctx context.Context, st *scriptTest, query string) error {
				recw := output.NewRecordWriterAdapter(ctx, &testh.RecordSink{})
				return libsq.QuerySQL(ctx, st.grip, nil, recw, nil, query)
			},
			query: func(schema string) string { return "/* " + schema + " */ " + slow },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			_, err := st.exec(st.th.Context, "CREATE TABLE t (a UInt64) ENGINE = MergeTree ORDER BY a")
			require.NoError(t, err)
			db, err := st.grip.DB(st.th.Context)
			require.NoError(t, err)
			isRunning := func() bool {
				var n uint64
				require.NoError(t, db.QueryRowContext(st.th.Context,
					"SELECT count() FROM system.processes WHERE query_id != queryID() AND position(query, ?) > 0",
					st.schema).Scan(&n))
				return n > 0
			}
			// rowCount returns 0 if the table doesn't exist.
			rowCount := func() (n uint64) {
				require.NoError(t, db.QueryRowContext(st.th.Context,
					"SELECT sum(rows) FROM system.parts WHERE active AND database = ? AND table = ?",
					st.schema, tc.table).Scan(&n))
				return n
			}
			waitFor := func(what string, cond func() bool) {
				t.Helper()
				for deadline := time.Now().Add(20 * time.Second); !cond(); {
					require.True(t, time.Now().Before(deadline), what)
					time.Sleep(20 * time.Millisecond)
				}
			}

			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			errCh := make(chan error, 1)
			go func() { errCh <- tc.run(ctx, st, tc.query(st.schema)) }()
			waitFor("statement didn't start", func() bool {
				return isRunning() && (!tc.wantRows || rowCount() > 0)
			})

			cancel()
			select {
			case err = <-errCh:
			case <-time.After(20 * time.Second):
				require.Fail(t, "statement not canceled")
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			waitFor("statement didn't stop", func() bool { return !isRunning() })

			rows := rowCount()
			require.Less(t, rows, uint64(1000))
			if tc.wantRows {
				require.NotZero(t, rows)
			}
		})
	}
}
