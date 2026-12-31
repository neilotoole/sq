package cassandra

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/shutdown"
)

func TestQueryMayWrite(t *testing.T) {
	t.Parallel()
	d := &driveri{}
	for query, want := range map[string]bool{
		"SELECT * FROM t":         false,
		"/* a */ select * FROM t": false,
		"LIST ROLES":              false,
		"DESCRIBE TABLES":         false,
		"USE system":              false,
		"":                        false,
		"INSERT INTO t (a) VALUES (1) IF NOT EXISTS":   true,
		"UPDATE t SET b = 1 WHERE a = 1 IF b = 2":      true,
		"BEGIN BATCH DELETE FROM t WHERE a = 1 IF ...": true,
		"CREATE TABLE t (a int PRIMARY KEY)":           true,
	} {
		require.Equal(t, want, d.QueryMayWrite(query, true), query)
		require.False(t, d.QueryMayWrite(query, false), query)
	}
}

// TestCancelLimits tests that there's time to report the outcome of a canceled write if the server
// doesn't answer: sq waits for it, and then for the session to close.
func TestCancelLimits(t *testing.T) {
	require.Less(t, defaultCancelLimit+closeTimeout, shutdown.HoldLimit)
}
