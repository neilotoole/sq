package duckdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQueryMayWrite(t *testing.T) {
	d := &driveri{}
	for query, want := range map[string]bool{
		"":                                    false,
		"-- a":                                false,
		"SELECT 1; SELECT 2;":                 false,
		"FROM t":                              false,
		"(SELECT 1)":                          false,
		"SUMMARIZE t":                         false,
		"SELECT * REPLACE (1 AS a) FROM t":    false,
		"SELECT 'INSERT INTO', \"update\"":    false,
		"SELECT update, abs(update) FROM t":   false,
		"SELECT delete, insert FROM t":        false,
		"SELECT delete FROM t":                false,
		"SELECT copy, truncate FROM t":        false,
		"SELECT (update IS NULL) FROM t":      false,
		"SELECT CAST(copy AS VARCHAR) FROM t": false,
		"SELECT count(*) update FROM t":       false,
		"SELECT count(*) delete FROM t":       false,
		"WITH x AS (SELECT 1 AS a) SELECT (update IS NULL) FROM t": false,
		"WITH x AS (SELECT 1 AS a) SELECT a FROM x":                false,
		"EXPLAIN INSERT INTO t VALUES (1)":                         false,
		"EXPLAIN ANALYZE SELECT 1":                                 false,
		"EXPLAIN (ANALYZE, FORMAT json) SELECT 1":                  false,
		"EXPLAIN (FORMAT json) DELETE FROM t":                      false,
		"PRAGMA table_info('t')":                                   false,
		"PRAGMA version":                                           false,

		"INSERT INTO t VALUES (1) RETURNING a":                                              true,
		"SELECT 1; DELETE FROM t RETURNING a":                                               true,
		"WITH x AS (SELECT 1 AS a) INSERT INTO t SELECT a FROM x RETURNING a":               true,
		"WITH x AS (SELECT 1) UPDATE t SET a = 2 RETURNING a":                               true,
		"WITH x AS (INSERT INTO t VALUES (1) RETURNING a) SELECT a FROM x":                  true,
		"WITH x AS (INSERT OR REPLACE INTO t VALUES (1) RETURNING a) FROM x":                true,
		"WITH x AS MATERIALIZED (DELETE FROM t RETURNING a) SELECT a FROM x":                true,
		"WITH x AS (UPDATE \"t\" SET a = 2 RETURNING a) SELECT a FROM x":                    true,
		"WITH x AS (MERGE INTO t USING u ON t.a = u.a WHEN MATCHED THEN DELETE) 1":          true,
		"EXPLAIN ANALYZE INSERT INTO t VALUES (1)":                                          true,
		"EXPLAIN ANALYSE INSERT INTO t VALUES (1)":                                          true,
		"EXPLAIN (ANALYZE, FORMAT json) INSERT INTO t VALUES (1)":                           true,
		"EXPLAIN ANALYZE WITH x AS (DELETE FROM t RETURNING a) SELECT a FROM x":             true,
		"PRAGMA create_fts_index('t', 'a', 'b')":                                            true,
		"WITH x AS (TRUNCATE t) FROM x":                                                     true,
		"WITH x AS (COPY t TO 'a.csv') FROM x":                                              true,
		"WITH x AS (COPY (SELECT 1) TO 'a.csv') FROM x":                                     true,
		"WITH x AS (SELECT 1), y(a) AS NOT MATERIALIZED (DELETE FROM t RETURNING a) FROM y": true,
		"SELECT (WITH x AS (DELETE FROM t RETURNING a) SELECT a FROM x)":                    true,
		"CALL f()":                           true,
		"EXECUTE p":                          true,
		"COPY t TO 'a.csv' (RETURN_FILES)":   true,
		"; /* a */ INSERT INTO t VALUES (1)": true,
	} {
		require.Equal(t, want, d.QueryMayWrite(query, true), query)
		require.False(t, d.QueryMayWrite(query, false), query)
	}
}
