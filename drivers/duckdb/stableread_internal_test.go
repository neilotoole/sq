package duckdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDialect_StableRead verifies that the DuckDB dialect orders a stable
// read by the table's columns, with rowid as a table's stored order and none
// for a view (sq#1804).
func TestDialect_StableRead(t *testing.T) {
	sr := (&driveri{}).Dialect().StableRead
	require.True(t, sr.OrderByColumns)
	require.Nil(t, sr.Unsortable)
	require.NotNil(t, sr.StoredOrder)
	require.Equal(t, []string{"rowid"}, sr.StoredOrder("TABLE"))
	require.Nil(t, sr.StoredOrder("VIEW"))
}
