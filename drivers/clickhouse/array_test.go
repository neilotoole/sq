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
		// want is the expected value. If empty, the driver can't read the
		// element type, and the query must fail.
		want string
	}{
		{"Array(String)", "['a', 'b']", "a,b"},
		{"Array(LowCardinality(String))", "['a', 'b']", "a,b"},
		{"Array(Int32)", "[1, 2]", "1,2"},
		{"Array(Float32)", "[1.5, 2]", "1.5,2"},
		// String literals, because ClickHouse parses a bare number literal
		// this large as Float64, and loses precision.
		{
			"Array(Int128)", "['-1', '170141183460469231731687303715884105727']",
			"-1,170141183460469231731687303715884105727",
		},
		{
			"Array(UInt256)",
			"['0', '115792089237316195423570985008687907853269984665640564039457584007913129639935']",
			"0,115792089237316195423570985008687907853269984665640564039457584007913129639935",
		},
		// A nullable wide integer scans as []*big.Int, the same as a
		// non-nullable one. The column type decides, so it fails whether or
		// not the array holds a NULL.
		{"Array(Nullable(Int128))", "[1, NULL]", ""},
		{"Array(Nullable(Int128))", "[1]", ""},
		{"Array(Nullable(Int128))", "[]", ""},
		{"Array(Enum8('a' = 1, 'b' = 2))", "['a', 'b']", "a,b"},
		{"Array(Array(UInt8))", "[[1, 2]]", ""},
		{"Array(Tuple(UInt8, String))", "[(1, 'a')]", ""},
		{"Array(Map(String, UInt8))", "[map('a', 1)]", ""},
		{"Array(Nullable(String))", "['a', NULL]", ""},
		{"Array(Nullable(Int32))", "[1, NULL]", ""},
		{"Array(Dynamic)", "['a']", ""},
		{"Array(Variant(Int64, String))", "['a']", ""},
		{"Array(Decimal(10, 2))", "[1.5]", ""},
		{"Array(Date)", "['2026-01-02']", ""},
		{"Array(DateTime)", "['2026-01-02 03:04:05']", ""},
		{"Array(UUID)", "['8c1dc9d0-3e2c-4c4f-9c0a-2f1d0c6d7a10']", ""},
		{"Array(IPv4)", "['127.0.0.1']", ""},
	}

	th := testh.New(t)
	src := th.Source(sakila.CH)

	for _, tc := range testCases {
		t.Run(tc.colType, func(t *testing.T) {
			query := "SELECT CAST(" + tc.expr + " AS " + tc.colType + ") AS a"

			sink, err := th.QuerySQL(src, nil, query)
			if tc.want == "" {
				// The error must come from the driver, not from libsq
				// recovering a panic in the driver, which would start
				// "query against".
				require.Error(t, err)
				require.True(t, strings.HasPrefix(err.Error(), `column "a": unsupported type `+tc.colType+" ("),
					"unexpected error: %v", err)
				return
			}

			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
			require.Equal(t, tc.want, sink.Recs[0][0])
		})
	}
}
