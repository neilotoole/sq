package duckdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDialect_StableRead verifies when, and how, the DuckDB dialect orders a
// stable read (sq#1804): only if one of the two tables is a view, by the
// tables' columns, with rowid as a table's stored order and none for a view.
func TestDialect_StableRead(t *testing.T) {
	sr := (&driveri{}).Dialect().StableRead
	require.True(t, sr.OrderByColumns)
	require.Nil(t, sr.Unsortable)

	require.False(t, sr.OrderPair("TABLE", "TABLE"))
	require.True(t, sr.OrderPair("VIEW", "TABLE"))
	require.True(t, sr.OrderPair("TABLE", "VIEW"))
	require.True(t, sr.OrderPair("VIEW", "VIEW"))

	require.Equal(t, []string{"rowid"}, sr.StoredOrder("TABLE"))
	require.Nil(t, sr.StoredOrder("VIEW"))

	require.Equal(t, "COLLATE C ASC NULLS LAST", sr.SortClause("VARCHAR"))
	for _, colType := range []string{"", "BIGINT", "VARCHAR[]", "ENUM('a', 'b')"} {
		require.Equal(t, "ASC NULLS LAST", sr.SortClause(colType), colType)
	}
}

// TestSortType verifies which DuckDB types are taken to sort alike.
func TestSortType(t *testing.T) {
	testCases := []struct {
		a, b  string
		alike bool
	}{
		{"INTEGER", "BIGINT", true},
		{"UTINYINT", "HUGEINT", true},
		{"FLOAT", "DOUBLE", true},
		{"DECIMAL(10,2)", "DECIMAL(18,4)", true},
		{"TIMESTAMP_S", "TIMESTAMP_NS", true},
		{"BIGINT", "VARCHAR", false},
		{"BIGINT", "DOUBLE", false},
		{"DECIMAL(10,2)", "DECIMAL(10,2)[]", false},
		{"TIMESTAMP", "TIMESTAMP WITH TIME ZONE", false},
		{"ENUM('a', 'b')", "ENUM('b', 'a')", false},
		{"ENUM('a', 'b')", "VARCHAR", false},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.alike, sortType(tc.a) == sortType(tc.b), "%s and %s", tc.a, tc.b)
	}
}
