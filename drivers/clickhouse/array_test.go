package clickhouse_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestArrayElementTypes reads an Array(T) column for a range of element types.
// The driver converts some element types to a comma-separated string, and
// cannot read the others yet (gh545). For those, the driver must fail the
// query with an error that names the column and its type. It used to panic
// (gh1684).
//
// Each case selects a literal cast to the array type, so the test needs no
// table.
func TestArrayElementTypes(t *testing.T) {
	tu.SkipShort(t, true)

	// colType is spelled as ClickHouse reports it back, because the error
	// message carries the reported type name.
	testCases := []struct {
		colType string
		expr    string
		// want is the expected value, if wantErr is false.
		want string
		// wantErr is true if the driver can't read the element type, and
		// the query must fail.
		wantErr bool
		// wantScan, if set, is the Go type the error must report: the type
		// of the scanned value.
		wantScan string
	}{
		{"Array(String)", "['a', 'b']", "a,b", false, ""},
		{"Array(LowCardinality(String))", "['a', 'b']", "a,b", false, ""},
		{"Array(Int32)", "[1, 2]", "1,2", false, ""},
		{"Array(Float32)", "[1.5, 2]", "1.5,2", false, ""},
		{"Array(Enum8('a' = 1, 'b' = 2))", "['a', 'b']", "a,b", false, ""},
		// An enum label that looks like a Nullable type doesn't make the
		// element type nullable.
		{"Array(Enum8('x' = 1, 'Nullable(y)' = 2))", "['x']", "x", false, ""},
		{"Array(SimpleAggregateFunction(any, Enum8('x' = 1, 'Nullable(y)' = 2)))", "['x']", "x", false, ""},
		// String literals, because ClickHouse parses a bare number literal
		// this large as Float64, and loses precision.
		{
			"Array(Int128)", "['-1', '170141183460469231731687303715884105727']",
			"-1,170141183460469231731687303715884105727", false, "",
		},
		{
			"Array(UInt256)",
			"['0', '115792089237316195423570985008687907853269984665640564039457584007913129639935']",
			"0,115792089237316195423570985008687907853269984665640564039457584007913129639935", false, "",
		},
		{"Array(Int128)", "[]", "", false, ""},

		// A nullable wide integer scans as []*big.Int, the same as a
		// non-nullable one. The column type decides, so it fails whether or
		// not the array holds a NULL, and also when Nullable is wrapped.
		{"Array(Nullable(Int128))", "[1, NULL]", "", true, "[]*big.Int"},
		{"Array(Nullable(Int128))", "[1]", "", true, "[]*big.Int"},
		{"Array(Nullable(Int128))", "[]", "", true, "[]*big.Int"},
		{"Array(SimpleAggregateFunction(any, Nullable(Int128)))", "[1]", "", true, "[]*big.Int"},

		{"Array(Nothing)", "[]", "", true, ""},
		{"Array(Array(UInt8))", "[[1, 2]]", "", true, ""},
		{"Array(Tuple(UInt8, String))", "[(1, 'a')]", "", true, ""},
		{"Array(Map(String, UInt8))", "[map('a', 1)]", "", true, ""},
		{"Array(Nullable(String))", "['a', NULL]", "", true, ""},
		{"Array(Nullable(Int32))", "[1, NULL]", "", true, ""},
		{"Array(Dynamic)", "['a']", "", true, ""},
		{"Array(Variant(Int64, String))", "['a']", "", true, ""},
		{"Array(Decimal(10, 2))", "[1.5]", "", true, ""},
		{"Array(Date)", "['2026-01-02']", "", true, "[]time.Time"},
		{"Array(DateTime)", "['2026-01-02 03:04:05']", "", true, ""},
		{"Array(UUID)", "['8c1dc9d0-3e2c-4c4f-9c0a-2f1d0c6d7a10']", "", true, ""},
		{"Array(IPv4)", "['127.0.0.1']", "", true, ""},
	}

	th := testh.New(t)
	src := th.Source(sakila.CH)

	for _, tc := range testCases {
		t.Run(tc.colType, func(t *testing.T) {
			query := "SELECT CAST(" + tc.expr + " AS " + tc.colType + ") AS a"

			sink, err := th.QuerySQL(src, nil, query)
			if tc.wantErr {
				// The error must come from the driver, not from libsq
				// recovering a panic in the driver, which would have
				// "panic" before the column.
				require.Error(t, err)
				require.True(t, strings.HasPrefix(err.Error(),
					"query against "+src.Handle+`: column "a": unsupported type `+tc.colType+" ("),
					"unexpected error: %v", err)
				if tc.wantScan != "" {
					require.True(t, strings.HasSuffix(err.Error(), "(scanned as "+tc.wantScan+")"),
						"unexpected error: %v", err)
				}
				return
			}

			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
			require.Equal(t, tc.want, sink.Recs[0][0])
		})
	}

	// The error must name the column that failed, and the type check must use
	// that column's type, not the first or the last column's.
	t.Run("second_column", func(t *testing.T) {
		query := "SELECT CAST(['1'] AS Array(Int128)) AS a, CAST([1] AS Array(Nullable(Int128))) AS b, " +
			"CAST(['1'] AS Array(Int128)) AS c"
		_, err := th.QuerySQL(src, nil, query)
		require.Error(t, err)
		require.Equal(t, "query against "+src.Handle+
			`: column "b": unsupported type Array(Nullable(Int128)) (scanned as []*big.Int)`, err.Error())
	})
}

// TestRowsNextPanic reads column types that make clickhouse-go v2.52.0 panic
// in rows.Next, before sq's row conversion sees the row. libsq recovers, and
// the query fails with an error (gh1750). The connection must be released,
// and the source must still answer the next query.
//
// When clickhouse-go fixes these panics (ClickHouse/clickhouse-go#2210 and
// #2287), these cases fail. The array of tuples cases then fail with the
// driver's unsupported type error, and move to TestArrayElementTypes. sq
// can't read a Map column yet (gh1388), so the Map cases move to its tests.
func TestRowsNextPanic(t *testing.T) {
	tu.SkipShort(t, true)

	testCases := []struct {
		name  string
		query string
	}{
		{"Array(Tuple(Int128, Int128))", "SELECT CAST([(1, 2)] AS Array(Tuple(Int128, Int128))) AS a"},
		{
			"Array(Tuple(Tuple(UInt8, String), UInt8))",
			"SELECT CAST([((1, 'x'), 2)] AS Array(Tuple(Tuple(UInt8, String), UInt8))) AS a",
		},
		{"Array(Map(String, Int128))", "SELECT CAST([map('a', 1)] AS Array(Map(String, Int128))) AS a"},
		{"Map(String, Int128)", "SELECT CAST(map('a', 1) AS Map(String, Int128)) AS a"},
		// Many rows are still unread when row 1 panics, so closing the rows
		// must discard them before the connection can serve the next query.
		{
			"Map(String, Int128)/many_rows",
			"SELECT CAST(map('a', number) AS Map(String, Int128)) AS a FROM numbers(1000000)",
		},
	}

	th := testh.New(t)
	src := th.Source(sakila.CH)
	db, err := th.Open(src).DB(th.Context)
	require.NoError(t, err)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := th.QuerySQL(src, nil, tc.query)
			require.Error(t, err)
			require.Contains(t, err.Error(), "query against "+src.Handle+": read row: panic: ")
			require.Zero(t, db.Stats().InUse, "connection not released")

			sink, err := th.QuerySQL(src, nil, "SELECT 1 AS a")
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
		})
	}
}
