package duckdb_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// newBatchFunc returns a BatchInsert for cols of tbl. Arg db is the conn passed to
// batchFuncs, or a tx on it.
type newBatchFunc func(ctx context.Context, db sqlz.DB, tbl string, cols []string) (
	*driver.BatchInsert, error)

// batchFuncs returns, for conn, the driver's own NewBatchInsert, and one that uses INSERT.
func batchFuncs(conn *sql.Conn, drvr driver.SQLDriver, src *source.Source) (own, insert newBatchFunc) {
	own = func(ctx context.Context, db sqlz.DB, tbl string, cols []string) (
		*driver.BatchInsert, error,
	) {
		return drvr.NewBatchInsert(ctx, "test", conn, db, src, tbl, cols)
	}
	insert = func(ctx context.Context, db sqlz.DB, tbl string, cols []string) (
		*driver.BatchInsert, error,
	) {
		return driver.DefaultNewBatchInsert(ctx, "test", drvr, db, tbl, cols)
	}
	return own, insert
}

// openBatchTestConn returns a connection to a new DuckDB source.
func openBatchTestConn(tb testing.TB, th *testh.Helper, src *source.Source) (*sql.Conn, driver.SQLDriver) {
	tb.Helper()
	grip := th.Open(src)
	pool, err := grip.DB(th.Context)
	require.NoError(tb, err)
	conn, err := pool.Conn(th.Context)
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = conn.Close() })
	return conn, grip.SQLDriver()
}

// insertRecs writes numRecs records from recFn, and returns the count of rows
// written.
func insertRecs(ctx context.Context, fn newBatchFunc, db sqlz.DB, tbl string, cols []string,
	numRecs int, recFn func(i int) []any,
) (int64, error) {
	bi, err := fn(ctx, db, tbl, cols)
	if err != nil {
		return 0, err
	}
	for i := range numRecs {
		rec := recFn(i)
		if err = bi.Munge(rec); err != nil {
			close(bi.RecordCh)
			return 0, errz.Combine(err, <-bi.ErrCh)
		}
		select {
		case err = <-bi.ErrCh:
			return bi.Written(), err
		case bi.RecordCh <- rec:
		}
	}
	close(bi.RecordCh)
	err = <-bi.ErrCh
	return bi.Written(), err
}

// beginTx begins a transaction on conn. It's rolled back when the test ends, if
// it's still open: otherwise closing conn would block after a failed assertion.
func beginTx(tb testing.TB, conn *sql.Conn) *sql.Tx {
	tb.Helper()
	tx, err := conn.BeginTx(context.Background(), nil)
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func mustExec(tb testing.TB, db sqlz.DB, query string) {
	tb.Helper()
	_, err := db.ExecContext(context.Background(), query)
	require.NoError(tb, err, query)
}

func queryText(tb testing.TB, db sqlz.DB, query string) string {
	tb.Helper()
	var s sql.NullString
	require.NoError(tb, db.QueryRowContext(context.Background(), query).Scan(&s), query)
	if !s.Valid {
		return "NULL"
	}
	return s.String
}

// logBuf captures debug logs, which say if the Appender isn't used.
func logBuf(ctx context.Context) (context.Context, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return lg.NewContext(ctx, log), buf
}

const noAppenderMsg = "Not using DuckDB Appender"

// TestBatchInsert_SameAsInsert inserts many kinds of value into columns of many
// types, and checks that the outcome is the same as with INSERT: either the same
// stored value, or an error from both.
func TestBatchInsert_SameAsInsert(t *testing.T) {
	t.Parallel()

	colTypes := []string{
		"BOOLEAN", "TINYINT", "SMALLINT", "INTEGER", "BIGINT", "HUGEINT", "UTINYINT", "USMALLINT", "UINTEGER",
		"UBIGINT", "UHUGEINT", "FLOAT", "DOUBLE", "DECIMAL(1,1)", "DECIMAL(4,1)", "DECIMAL(9,2)", "DECIMAL(18,3)",
		"DECIMAL(38,9)", "DECIMAL(38,0)", "VARCHAR", "BLOB", "DATE", "TIME", "TIMETZ", "TIMESTAMP", "TIMESTAMP_S",
		"TIMESTAMP_MS", "TIMESTAMP_NS", "TIMESTAMPTZ", "UUID", "JSON", "INTERVAL", "BIT", "INTEGER[]", "ENUM('a', '1')",
		"STRUCT(a INTEGER)",
	}

	east := time.FixedZone("east", 5*3600+1800)
	west := time.FixedZone("west", -8*3600)
	vals := []any{
		nil, true, false,
		int64(0), int64(1), int64(-1), int64(127), int64(128), int64(-129), int64(255), int64(256), int64(65536),
		int64(1 << 31), int64(1 << 32), int64(16777217), int64(math.MaxInt64), int64(math.MinInt64),
		0.0, math.Copysign(0, -1), 1.0, 1.5, 2.5, -1.25, 0.1, 1e10, 1e39, -1e300, 1e-50, 3.4028235e38,
		3.40282357e38, math.NaN(), math.Inf(1), math.Inf(-1),
		decimal.Zero, decimal.RequireFromString("1"), decimal.RequireFromString("1.50"),
		decimal.RequireFromString("-1.05"), decimal.RequireFromString("2.5"), decimal.RequireFromString("1e3"),
		decimal.RequireFromString("300"), decimal.RequireFromString("999.95"), decimal.RequireFromString("0.0000000005"),
		decimal.RequireFromString("18446744073709551615"), decimal.RequireFromString("18446744073709551616"),
		decimal.RequireFromString("170141183460469231731687303715884105727"),
		decimal.RequireFromString("170141183460469231731687303715884105728"),
		decimal.RequireFromString("-170141183460469231731687303715884105728"), decimal.RequireFromString("1e200"),
		"-1.05", "0.0", "-0", "007.50", "1.50000000000", "999.95", "300", "1.0000000005", "+1.5", ".5", "5.", "1e2", "1_0",
		" 1.5", "1.5 ", "1,5", "--1", "-", "1.2.3", "١", "99999999999999999999999999999.999999999",
		"100000000000000000000000000000", "99999999999999999999999999999999999999",
		"-.5", "+.5", "-5.", "+5.", ".", "-.", "+", "+-1", ".-5", "+007.", "0.9", "9e-1", "00.0100", "1.\u0665", "\u22121.5",
		"1." + strings.Repeat("0", 5000), strings.Repeat("0", 5000) + "1",
		"TRUE", "True", "T", "false", "False", "f", "F", "0", "yes", "no", "Y", "n", "on", "off", "fal\u017fe", " true",
		"", " ", "a", "1", "-1", "1.5", "true", "t", "NaN", "héllo\x00x", "\\xAA", "\xff\xfe", `{"a": 1}`, `{bad`,
		"[1, 2]", "2024-02-29", "2023-02-29", "0000-01-01", "0001-01-01", "9999-12-31", "2024-2-9", "2024/02/09",
		"12:34:56", "12:34:56.1", "12:34:56.123456", "12:34:56.1234567", "12:34:56,5", "1:02:03", "24:00:00", "23:59:60",
		"12:34:56.", "12:34", "12:34:56+02", "2024-02-29 12:34:56", "2024-02-29T12:34:56Z", "2024-02-29T23:34:56-08:00",
		"3 days", "0101",
		"8d9ea52a-0e0b-4b5b-9d3f-6f8e1f9b7c11", "8D9EA52A-0E0B-4B5B-9D3F-6F8E1F9B7C11",
		"8d9ea52a0e0b4b5b9d3f6f8e1f9b7c11", "{8d9ea52a-0e0b-4b5b-9d3f-6f8e1f9b7c11}",
		[]byte(nil),
		[]byte{},
		[]byte("abc"),
		[]byte{0, 0xff, '\\', 'x'},
		time.Date(2024, 2, 29, 12, 34, 56, 123456789, time.UTC),
		time.Date(2024, 2, 29, 23, 34, 56, 999999999, west),
		time.Date(2024, 3, 1, 1, 0, 0, 0, east),
		time.Date(1969, 12, 31, 23, 59, 59, 500000500, time.UTC),
		time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(1500, 1, 1, 0, 0, 0, 1000, time.UTC),
		time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC),
		time.Date(300000, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	for _, colType := range colTypes {
		t.Run(colType, func(t *testing.T) {
			t.Parallel()
			db, th, src := newImplTestDB(t)
			mustExec(t, db, fmt.Sprintf("CREATE TABLE a (v %s); CREATE TABLE b (v %s)", colType, colType))
			conn, drvr := openBatchTestConn(t, th, src)
			own, insert := batchFuncs(conn, drvr, src)

			outcome := func(fn newBatchFunc, tbl string, v any) string {
				mustExec(t, conn, "DELETE FROM "+tbl)
				n, err := insertRecs(th.Context, fn, conn, tbl, []string{"v"}, 1,
					func(int) []any { return []any{v} })
				if err != nil {
					return "error"
				}
				require.Equal(t, int64(1), n)
				return queryText(t, conn, "SELECT v::VARCHAR FROM "+tbl)
			}
			for _, v := range vals {
				if tm, ok := v.(time.Time); ok && tm.Year() > 9999 &&
					(colType == "TIMESTAMP_S" || colType == "TIMESTAMP_MS") {
					continue // DuckDB stores it, but can't cast it to text.
				}
				want := outcome(insert, "b", v)
				got := outcome(own, "a", v)
				require.Equal(t, want, got, "value: %T %#v", v, v)
			}
		})
	}
}

// TestBatchInsert_SqKinds inserts several chunks into a table with the column
// types that sq creates.
func TestBatchInsert_SqKinds(t *testing.T) {
	db, th, src := newImplTestDB(t)
	mustExec(t, db, `CREATE TABLE t (i BIGINT, f DOUBLE, d DECIMAL(38,9), s VARCHAR, b BOOLEAN, y BLOB,
		dt DATE, tm TIME, ts TIMESTAMP, u UUID)`)
	conn, drvr := openBatchTestConn(t, th, src)
	own, _ := batchFuncs(conn, drvr, src)
	cols := []string{"i", "f", "d", "s", "b", "y", "dt", "tm", "ts", "u"}

	ctx, buf := logBuf(th.Context)
	const numRows = 5000 // More than two chunks.
	now := time.Date(2024, 2, 29, 12, 34, 56, 0, time.UTC)
	n, err := insertRecs(ctx, own, conn, "t", cols, numRows, func(i int) []any {
		if i%3 == 0 {
			return make([]any, len(cols))
		}
		return []any{
			int64(i), float64(i) / 2, decimal.New(int64(i), -2), strconv.Itoa(i), i%2 == 0,
			[]byte{byte(i)},
			now, "12:34:56", now, "8d9ea52a-0e0b-4b5b-9d3f-6f8e1f9b7c11",
		}
	})
	require.NoError(t, err)
	require.Equal(t, int64(numRows), n)
	require.NotContains(t, buf.String(), noAppenderMsg)

	// The sum of 0 to 4999, less the multiples of 3, is 8,331,667.
	require.Equal(t, "5000 3333 8331667 8331667.0 83316.670000000", queryText(t, conn,
		`SELECT concat_ws(' ', count(*), count(u), sum(i), sum(f) * 2, sum(d)) FROM t`))
}

// TestBatchInsert_IngestedText inserts decimals and bools as the text that
// ingest passes, and checks that the Appender writes them. Otherwise the insert
// still works, but slowly.
func TestBatchInsert_IngestedText(t *testing.T) {
	db, th, src := newImplTestDB(t)
	mustExec(t, db, "CREATE TABLE t (d DECIMAL(38,9), b BOOLEAN)")
	conn, drvr := openBatchTestConn(t, th, src)
	own, _ := batchFuncs(conn, drvr, src)

	recs := [][2]string{
		{"1.25", "true"},
		{"-1.25", "false"},
		{".5", "TRUE"},
		{"5.", "f"},
		{"+1.5", "1"},
		{"007.50", "0"},
		{"1." + strings.Repeat("0", 5000), "T"},
	}
	const repeat = 1000 // More than one chunk.
	ctx, buf := logBuf(th.Context)
	n, err := insertRecs(ctx, own, conn, "t", []string{"d", "b"}, repeat*len(recs), func(i int) []any {
		rec := recs[i%len(recs)]
		return []any{rec[0], rec[1]}
	})
	require.NoError(t, err)
	require.Equal(t, int64(repeat*len(recs)), n)
	require.NotContains(t, buf.String(), noAppenderMsg)
	require.Equal(t, "7000 15500.000000000 4000", queryText(t, conn,
		"SELECT concat_ws(' ', count(*), sum(d), count(*) FILTER (b)) FROM t"))
}

// TestBatchInsert_MixedChunks inserts some values that need INSERT, and checks
// that every row is there, in order.
func TestBatchInsert_MixedChunks(t *testing.T) {
	db, th, src := newImplTestDB(t)
	mustExec(t, db, "CREATE TABLE t (id BIGINT, v DATE)")
	conn, drvr := openBatchTestConn(t, th, src)
	own, _ := batchFuncs(conn, drvr, src)

	ctx, buf := logBuf(th.Context)
	const numRows = 9000
	n, err := insertRecs(ctx, own, conn, "t", []string{"id", "v"}, numRows, func(i int) []any {
		if i == 3000 || i == 8999 {
			return []any{int64(i), "2024/02/29"} // DuckDB accepts this, but the Appender doesn't.
		}
		return []any{int64(i), "2024-02-29"}
	})
	require.NoError(t, err)
	require.Equal(t, int64(numRows), n)
	require.Equal(t, 1, strings.Count(buf.String(), noAppenderMsg))
	require.Equal(t, "9000 9000 9000", queryText(t, conn, `SELECT concat_ws(' ', count(*),
		count(*) FILTER (v = DATE '2024-02-29'), count(*) FILTER (id = rowid)) FROM t`))
}

// TestBatchInsert_ExistingTable inserts into tables that sq didn't create.
func TestBatchInsert_ExistingTable(t *testing.T) {
	testCases := []struct {
		name       string
		ddl        string
		tbl        string
		cols       []string
		want       string
		wantQuery  string
		noAppender bool
	}{
		{
			name:      "defaults_and_column_order",
			ddl:       "CREATE TABLE t (id INTEGER DEFAULT (40 + 2), s VARCHAR DEFAULT 'x', n INTEGER)",
			cols:      []string{"n"},
			wantQuery: "SELECT concat_ws(' ', id, s, n) FROM t",
			want:      "42 x 7",
		},
		{
			name:      "generated_column",
			ddl:       "CREATE TABLE t (g INTEGER GENERATED ALWAYS AS (n * 2), n INTEGER)",
			cols:      []string{"n"},
			wantQuery: "SELECT concat_ws(' ', g, n) FROM t",
			want:      "14 7",
		},
		{
			name:      "column_name_case",
			ddl:       "CREATE TABLE t (id INTEGER, N INTEGER)",
			cols:      []string{"n"},
			wantQuery: "SELECT n FROM t",
			want:      "7",
		},
		{
			name:      "quoted_names",
			ddl:       `CREATE TABLE "a.b ""c" ("x.y ""z" INTEGER)`,
			tbl:       `a.b "c`,
			cols:      []string{`x.y "z`},
			wantQuery: `SELECT "x.y ""z" FROM "a.b ""c"`,
			want:      "7",
		},
		{
			name:      "schema_in_search_path",
			ddl:       "CREATE TABLE t (n VARCHAR); CREATE SCHEMA alt; CREATE TABLE alt.t (n INTEGER); USE alt",
			cols:      []string{"n"},
			wantQuery: "SELECT concat_ws(' ', (SELECT n FROM alt.t), (SELECT count(*) FROM main.t))",
			want:      "7 0",
		},
		{
			name:      "temp_table_shadows",
			ddl:       "CREATE TABLE t (n INTEGER); CREATE TEMP TABLE t (n INTEGER)",
			cols:      []string{"n"},
			wantQuery: "SELECT concat_ws(' ', (SELECT n FROM temp.t), (SELECT count(*) FROM impl_test.main.t))",
			want:      "7 0",
		},
		{
			name:       "unsupported_column_type",
			ddl:        "CREATE TABLE t (n ENUM('7'))",
			cols:       []string{"n"},
			wantQuery:  "SELECT n::VARCHAR FROM t",
			want:       "7",
			noAppender: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, th, src := newImplTestDB(t)
			conn, drvr := openBatchTestConn(t, th, src)
			mustExec(t, conn, tc.ddl)
			tbl := tc.tbl
			if tbl == "" {
				tbl = "t"
			}
			var v any = int64(7)
			if tc.noAppender {
				v = "7"
			}

			// Check first that INSERT gives the wanted result.
			own, insert := batchFuncs(conn, drvr, src)
			for _, fn := range []newBatchFunc{insert, own} {
				ctx, buf := logBuf(th.Context)
				tx := beginTx(t, conn)
				n, err := insertRecs(ctx, fn, tx, tbl, tc.cols, 1, func(int) []any { return []any{v} })
				require.NoError(t, err)
				require.Equal(t, int64(1), n)
				require.Equal(t, tc.want, queryText(t, tx, tc.wantQuery))
				require.NoError(t, tx.Rollback())
				require.NotContains(t, buf.String(), "create appender")
				if !tc.noAppender {
					require.NotContains(t, buf.String(), noAppenderMsg)
				}
			}
		})
	}
}

// TestBatchInsert_Tx checks that the rows are part of the caller's transaction.
func TestBatchInsert_Tx(t *testing.T) {
	db, th, src := newImplTestDB(t)
	mustExec(t, db, "CREATE TABLE t (n INTEGER)")
	conn, drvr := openBatchTestConn(t, th, src)
	own, _ := batchFuncs(conn, drvr, src)

	for _, commit := range []bool{false, true} {
		tx := beginTx(t, conn)
		_, err := insertRecs(th.Context, own, tx, "t", []string{"n"}, 3000,
			func(i int) []any { return []any{int64(i)} })
		require.NoError(t, err)
		require.Equal(t, "3000", queryText(t, tx, "SELECT count(*) FROM t"))
		if !commit {
			require.NoError(t, tx.Rollback())
			require.Equal(t, "0", queryText(t, conn, "SELECT count(*) FROM t"))
			continue
		}
		require.NoError(t, tx.Commit())
		require.Equal(t, "3000", queryText(t, conn, "SELECT count(*) FROM t"))
	}
}

// TestBatchInsert_AlterBetween changes a column's type between two inserts in the
// same transaction, as ingest does when it finds a value of another kind.
func TestBatchInsert_AlterBetween(t *testing.T) {
	db, th, src := newImplTestDB(t)
	mustExec(t, db, "CREATE TABLE t (n BIGINT)")
	conn, drvr := openBatchTestConn(t, th, src)
	own, _ := batchFuncs(conn, drvr, src)

	tx := beginTx(t, conn)
	_, err := insertRecs(th.Context, own, tx, "t", []string{"n"}, 3000,
		func(int) []any { return []any{int64(1)} })
	require.NoError(t, err)
	mustExec(t, tx, "ALTER TABLE t ALTER COLUMN n TYPE VARCHAR")
	_, err = insertRecs(th.Context, own, tx, "t", []string{"n"}, 3000,
		func(int) []any { return []any{"a"} })
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.Equal(t, "1:3000 a:3000", queryText(t, conn,
		"SELECT string_agg(n || ':' || c, ' ' ORDER BY n) FROM (SELECT n, count(*) AS c FROM t GROUP BY n)"))
}

// TestBatchInsert_Constraint checks that a constraint violation is reported as
// INSERT reports it, that a rollback leaves no rows, and that the connection is
// still usable.
func TestBatchInsert_Constraint(t *testing.T) {
	for _, tc := range []struct {
		name, ddl, want string
		bad             any
	}{
		{"primary_key", "CREATE TABLE t (n INTEGER PRIMARY KEY)", "duplicate key", int64(1)},
		{"not_null", "CREATE TABLE t (n INTEGER NOT NULL)", "NOT NULL constraint failed", nil},
		{"check", "CREATE TABLE t (n INTEGER CHECK (n >= 0))", "CHECK constraint failed", int64(-1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, th, src := newImplTestDB(t)
			mustExec(t, db, tc.ddl)
			conn, drvr := openBatchTestConn(t, th, src)
			own, insert := batchFuncs(conn, drvr, src)
			for _, fn := range []newBatchFunc{insert, own} {
				tx := beginTx(t, conn)
				_, err := insertRecs(th.Context, fn, tx, "t", []string{"n"}, 5000, func(i int) []any {
					if i == 4500 {
						return []any{tc.bad}
					}
					return []any{int64(i)}
				})
				require.ErrorContains(t, err, tc.want)
				require.NoError(t, tx.Rollback())
				require.Equal(t, "0", queryText(t, conn, "SELECT count(*) FROM t"))
			}
		})
	}
}

// TestBatchInsert_Cancel checks that canceling ctx stops the insert, and that
// the rows still buffered aren't written.
func TestBatchInsert_Cancel(t *testing.T) {
	db, th, src := newImplTestDB(t)
	mustExec(t, db, "CREATE TABLE t (n INTEGER)")
	conn, drvr := openBatchTestConn(t, th, src)

	ctx, cancel := context.WithCancel(th.Context)
	defer cancel()
	tx := beginTx(t, conn)
	bi, err := drvr.NewBatchInsert(ctx, "test", conn, tx, src, "t", []string{"n"})
	require.NoError(t, err)
	for i := range 100 {
		bi.RecordCh <- []any{int64(i)}
	}
	cancel()
	require.ErrorIs(t, <-bi.ErrCh, context.Canceled)
	_, ok := <-bi.ErrCh
	require.False(t, ok)
	require.Equal(t, int64(0), bi.Written())
	require.Equal(t, "0", queryText(t, tx, "SELECT count(*) FROM t"))
	require.NoError(t, tx.Rollback())
}

// BenchmarkBatchInsert compares the driver's NewBatchInsert to INSERT.
func BenchmarkBatchInsert(b *testing.B) {
	const numRows = 20000
	th := testh.New(b)
	src := &source.Source{
		Handle:   "@bench",
		Type:     drivertype.DuckDB,
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+tu.TempDir(b)+"/b.duckdb"),
	}
	th.Add(src)
	conn, drvr := openBatchTestConn(b, th, src)
	mustExec(b, conn, "CREATE TABLE t (id BIGINT, d DECIMAL(38,9), s VARCHAR, ts TIMESTAMP)")
	now := time.Now()
	own, insert := batchFuncs(conn, drvr, src)

	for _, bc := range []struct {
		name  string
		fn    newBatchFunc
		nulls bool
		odd   bool
	}{
		{"insert", insert, false, false},
		{"own", own, false, false},
		{"insert_nulls", insert, true, false},
		{"own_nulls", own, true, false},
		{"insert_unconvertible", insert, false, true},
		{"own_unconvertible", own, false, true},
	} {
		b.Run(bc.name, func(b *testing.B) {
			for range b.N {
				_, err := insertRecs(th.Context, bc.fn, conn, "t", []string{"id", "d", "s", "ts"}, numRows,
					func(i int) []any {
						rec := []any{int64(i), decimal.New(int64(i), -2), "hello", now}
						if bc.nulls && i%2 == 0 {
							rec[1] = nil
						}
						if bc.odd {
							rec[0] = float64(i)
						}
						return rec
					})
				require.NoError(b, err)
			}
		})
	}
}
