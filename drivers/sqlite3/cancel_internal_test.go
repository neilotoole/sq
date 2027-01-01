package sqlite3

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQueryMayWrite(t *testing.T) {
	d := &driveri{}
	for query, want := range map[string]bool{
		"":                    false,
		"-- a":                false,
		"SELECT 1; SELECT 2;": false,
		"/* DELETE */ SELECT 'INSERT', \"update\", replace(a, 'b', 'c') FROM t": false,
		"VALUES (1)": false,
		"WITH x AS (SELECT 1 AS a) SELECT a FROM x": false,
		"EXPLAIN DELETE FROM t":                     false,
		"PRAGMA journal_mode":                       false,
		"PRAGMA table_info(t)":                      false,
		"pragma main.index_list('t')":               false,

		"PRAGMA user_version":         false,
		"PRAGMA busy_timeout = 5000":  false,
		"PRAGMA database_list = main": false,
		"PRAGMA foreign_keys(ON)":     false,
		"PRAGMA table_info = t":       false,
		"PRAGMA":                      false,

		"PRAGMA optimize":                      true,
		"PRAGMA main.\"optimize\";":            true,
		"PRAGMA application_id = 1":            true,
		"PRAGMA wal_checkpoint":                true,
		"PRAGMA journal_mode = WAL":            true,
		"PRAGMA journal_mode(WAL)":             true,
		"PRAGMA main.user_version(5)":          true,
		"INSERT INTO t VALUES (1) RETURNING a": true,
		"REPLACE INTO t VALUES (1)":            true,
		"WITH x AS (SELECT 1 AS a) INSERT INTO t SELECT a FROM x RETURNING a": true,
		"SELECT 1; DELETE FROM t RETURNING a":                                 true,
		"SELECT 1 /* open":                                                    true,
		// Only the verb is read, so the open quote doesn't matter.
		"; /* a */ INSERT INTO t VALUES ('": true,
	} {
		require.Equal(t, want, d.QueryMayWrite(query, true), query)
		require.False(t, d.QueryMayWrite(query, false), query)
	}
}
