package dialect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestDialect_NeverReturnsRows(t *testing.T) {
	std := dialect.Dialect{ExecModeFor: dialect.DefaultExecModeFor}
	tsql := dialect.Dialect{
		ExecModeFor: dialect.DefaultExecModeFor,
		RowKeywords: []string{"SELECT", "OUTPUT"},
	}

	testCases := []struct {
		name string
		sql  string
		d    dialect.Dialect
		want bool
	}{
		{name: "delete", d: std, sql: "DELETE FROM t", want: true},
		{name: "lower_case", d: std, sql: "delete from t", want: true},
		{name: "trailing_semicolon", d: std, sql: "DELETE FROM t ; \n", want: true},
		{name: "trailing_comment", d: std, sql: "DELETE FROM t; -- done; really", want: true},
		{name: "leading_comments", d: std, sql: "-- a; b\n/* c; d */ DELETE FROM t", want: true},
		{name: "insert_values", d: std, sql: "INSERT INTO t VALUES (1)", want: true},
		{name: "insert_select", d: std, sql: "INSERT INTO t SELECT * FROM u", want: true},
		{name: "update", d: std, sql: "UPDATE t SET a = 1", want: true},
		{name: "create_table", d: std, sql: "CREATE TABLE t (id INTEGER)", want: true},
		{name: "drop_table", d: std, sql: "DROP TABLE t", want: true},
		{name: "alter_table", d: std, sql: "ALTER TABLE t ADD COLUMN b INTEGER", want: true},
		{name: "truncate", d: std, sql: "TRUNCATE TABLE t", want: true},

		// A semicolon or keyword in a string or a quoted name doesn't count.
		{name: "semicolon_in_string", d: std, sql: "DELETE FROM t WHERE a = 'x; y'", want: true},
		{name: "escaped_quote", d: std, sql: "DELETE FROM t WHERE a = 'it''s; y'", want: true},
		{name: "backslash_quote", d: std, sql: `DELETE FROM t WHERE a = 'it\'s'`, want: true},
		{name: "keyword_in_string", d: std, sql: "DELETE FROM t WHERE a = 'returning'", want: true},
		{name: "keyword_in_quoted_name", d: std, sql: `UPDATE t SET "returning" = 1`, want: true},
		{name: "keyword_in_longer_name", d: std, sql: "UPDATE t SET not_returning = 1", want: true},

		{name: "select", d: std, sql: "SELECT 1", want: false},
		{name: "paren_select", d: std, sql: "(SELECT 1)", want: false},
		{name: "with_delete", d: std, sql: "WITH x AS (SELECT 1) DELETE FROM t", want: false},
		{name: "returning", d: std, sql: "DELETE FROM t RETURNING id", want: false},
		{name: "returning_newline", d: std, sql: "delete from t\nreturning*", want: false},
		{name: "second_statement", d: std, sql: "CREATE TEMP TABLE x AS SELECT 1; SELECT * FROM x", want: false},
		{name: "backslash_quote_then_select", d: std, sql: `DELETE FROM t WHERE a = 'it\'s'; SELECT 1`, want: false},
		{name: "summarize", d: std, sql: "SUMMARIZE t", want: false},
		{name: "pivot", d: std, sql: "PIVOT t ON id USING count(*)", want: false},
		{name: "set", d: std, sql: "SET a = 1", want: false},
		{name: "declare", d: std, sql: "DECLARE @n INT = 1 SELECT @n", want: false},
		{name: "unknown", d: std, sql: "FROBNICATE t", want: false},
		{name: "empty", d: std, sql: "", want: false},
		{name: "only_comment", d: std, sql: "-- x", want: false},

		{name: "tsql/delete", d: tsql, sql: "DELETE FROM t", want: true},
		{name: "tsql/subquery", d: tsql, sql: "DELETE FROM t WHERE id IN (SELECT id FROM u)", want: true},
		{name: "tsql/output", d: tsql, sql: "DELETE FROM t OUTPUT deleted.id", want: false},
		{name: "tsql/no_separator", d: tsql, sql: "CREATE TABLE #t (id INT) SELECT id FROM #t", want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.d.NeverReturnsRows(tc.sql))
		})
	}
}

// TestDialect_NeverReturnsRows_ExecModeFor verifies that the driver's own
// classification is honored. For example, Cassandra returns a row for a write
// with an IF condition.
func TestDialect_NeverReturnsRows_ExecModeFor(t *testing.T) {
	d := dialect.Dialect{ExecModeFor: func(string) (dialect.ExecMode, error) {
		return dialect.ExecModeQuery, nil
	}}
	require.False(t, d.NeverReturnsRows("INSERT INTO t (id) VALUES (1) IF NOT EXISTS"))
}
