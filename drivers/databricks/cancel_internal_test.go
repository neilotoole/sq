package databricks

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQueryMayWrite(t *testing.T) {
	d := &driveri{}
	for query, want := range map[string]bool{
		"":                                     false,
		"SELECT 1":                             false,
		"(SELECT 1) UNION (SELECT 2)":          false,
		"-- a\nshow TABLES":                    false,
		"SET a = 1":                            false,
		"SET tag = 1":                          false,
		"SET":                                  false,
		"FROM t SELECT a":                      false,
		"FROM t |> SELECT insert":              false,
		"EXPLAIN INSERT INTO t SELECT 1":       false,
		"WITH x AS (SELECT 1) SELECT * FROM x": false,
		"WITH x AS (SELECT 1) FROM x":          false,

		"FROM u INSERT INTO t SELECT a":                              true,
		"FROM u INSERT WITH SCHEMA EVOLUTION INTO t SELECT a":        true,
		"FROM u INSERT OVERWRITE t SELECT a":                         true,
		"WITH x AS (SELECT 1 AS a) FROM x INSERT INTO t SELECT a":    true,
		"WITH x AS (SELECT 1 AS a) INSERT INTO t SELECT a FROM x":    true,
		"MERGE INTO t USING u ON t.a = u.a WHEN MATCHED THEN DELETE": true,
		"INSERT INTO t VALUES (1)":                                   true,
		"SET TAG ON TABLE t a = b":                                   true,
		"OPTIMIZE t":                                                 true,
		"CALL p()":                                                   true,
		"BEGIN DELETE FROM t; SELECT 1; END":                         true,
		"EXECUTE IMMEDIATE 'DELETE FROM t'":                          true,
	} {
		require.Equal(t, want, d.QueryMayWrite(query, true), query)
		require.False(t, d.QueryMayWrite(query, false), query)
	}
}
