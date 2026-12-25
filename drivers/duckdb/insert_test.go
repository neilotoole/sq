package duckdb_test

import (
	"testing"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/record"
)

// TestBatchInsert_Decimal inserts decimals into DECIMAL columns and columns
// of other types, and compares the stored values to those from a direct cast
// of the same text.
func TestBatchInsert_Decimal(t *testing.T) {
	db, th, src := newImplTestDB(t)
	_, err := db.ExecContext(th.Context, `CREATE TABLE t (
		id INTEGER, d DECIMAL(38,9), small DECIMAL(5,2), big HUGEINT, dbl DOUBLE, txt VARCHAR)`)
	require.NoError(t, err)

	grip := th.Open(src)
	drvr := grip.SQLDriver()
	pool, err := grip.DB(th.Context)
	require.NoError(t, err)
	conn, err := pool.Conn(th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	cols := []string{"id", "d", "small", "big", "dbl", "txt"}
	bi, err := drvr.NewBatchInsert(th.Context, "test", conn, conn, src, "t", cols)
	require.NoError(t, err)

	// "1.0000000005" and "1.255" have too many fractional digits for their
	// columns, so DuckDB rounds them. They share a statement with values that
	// need no rounding.
	rows := [][]string{
		{"1.25", "1.25"},
		{"-0.000000001", "-999.99"},
		{"1.0000000005", "1.255"},
		{"-1.0000000005", "-1.255"},
		{"99999999999999999999999999999.999999999", "999.99"},
		{"0", "0"},
	}
	for i, row := range rows {
		d := decimal.RequireFromString(row[0])
		small := decimal.RequireFromString(row[1])
		rec := record.Record{int64(i), d, small, decimal.NewFromInt(int64(i)), small, d}
		require.NoError(t, bi.Munge(rec))
		if i == 0 {
			require.IsType(t, duckdbdriver.Decimal{}, rec[1])
			require.IsType(t, duckdbdriver.Decimal{}, rec[2])
			require.IsType(t, decimal.Decimal{}, rec[3])
			require.IsType(t, decimal.Decimal{}, rec[4])
			require.IsType(t, decimal.Decimal{}, rec[5])
		}
		bi.RecordCh <- rec
	}
	nullRec := record.Record{int64(len(rows)), nil, nil, nil, nil, nil}
	require.NoError(t, bi.Munge(nullRec))
	bi.RecordCh <- nullRec
	close(bi.RecordCh)
	require.NoError(t, <-bi.ErrCh)
	require.Equal(t, int64(len(rows)+1), bi.Written())

	for i, row := range rows {
		var ok bool
		err = conn.QueryRowContext(th.Context, `SELECT d = CAST(CAST(? AS VARCHAR) AS DECIMAL(38,9))
			AND small = CAST(CAST(? AS VARCHAR) AS DECIMAL(5,2))
			AND big = ? AND dbl = CAST(CAST(? AS VARCHAR) AS DOUBLE) AND txt = ?
			FROM t WHERE id = ?`,
			row[0], row[1], i, row[1], decimal.RequireFromString(row[0]).String(), i).Scan(&ok)
		require.NoError(t, err)
		require.True(t, ok, "row %d: %v", i, row)
	}

	var nulls int
	require.NoError(t, conn.QueryRowContext(th.Context,
		"SELECT count(*) FROM t WHERE d IS NULL AND small IS NULL").Scan(&nulls))
	require.Equal(t, 1, nulls)
}

// TestBatchInsert_Decimal_OutOfRange checks that a decimal that doesn't fit
// its column fails the insert.
func TestBatchInsert_Decimal_OutOfRange(t *testing.T) {
	db, th, src := newImplTestDB(t)
	_, err := db.ExecContext(th.Context, "CREATE TABLE t (small DECIMAL(5,2))")
	require.NoError(t, err)

	grip := th.Open(src)
	pool, err := grip.DB(th.Context)
	require.NoError(t, err)
	conn, err := pool.Conn(th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	bi, err := grip.SQLDriver().NewBatchInsert(th.Context, "test", conn, conn, src, "t", []string{"small"})
	require.NoError(t, err)
	rec := record.Record{decimal.RequireFromString("1000")}
	require.NoError(t, bi.Munge(rec))
	bi.RecordCh <- rec
	close(bi.RecordCh)
	err = <-bi.ErrCh
	require.ErrorContains(t, err, "DECIMAL(5,2)")
}
