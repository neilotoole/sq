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
		{name: "comment_on", d: std, sql: "COMMENT ON TABLE t IS 'x'", want: true},
		{name: "rename", d: std, sql: "RENAME TABLE t TO u", want: true},
		{name: "grant", d: std, sql: "GRANT SELECT ON t TO u", want: true},
		{name: "revoke", d: std, sql: "REVOKE SELECT ON t FROM u", want: true},
		{name: "replace", d: std, sql: "REPLACE INTO t VALUES (1)", want: true},
		{
			name: "merge",
			d:    std,
			sql:  "MERGE INTO t USING u ON t.id = u.id WHEN MATCHED THEN DELETE",
			want: true,
		},
		{name: "two_deletes", d: std, sql: "DELETE FROM t WHERE id = 1; DELETE FROM u;", want: true},
		{name: "with_delete", d: std, sql: "WITH x AS (SELECT 1) DELETE FROM t", want: true},
		{name: "with_replace", d: std, sql: "WITH x AS (SELECT 1 AS n) REPLACE INTO t SELECT n FROM x", want: true},
		{
			name: "with_dml_cte_then_insert",
			d:    std,
			sql:  "WITH d AS (DELETE FROM t RETURNING *) INSERT INTO u SELECT * FROM d",
			want: true,
		},
		{name: "with_delete_then_delete", d: std, sql: "WITH x AS (SELECT 1) DELETE FROM t; DELETE FROM u", want: true},
		{name: "delete_then_with_delete", d: std, sql: "DELETE FROM t; WITH x AS (SELECT 1) DELETE FROM u", want: true},
		{name: "leading_semicolon", d: std, sql: "; DELETE FROM t", want: true},
		{name: "create_then_insert", d: std, sql: "CREATE TABLE t (id INTEGER); INSERT INTO t VALUES (1)", want: true},

		// A semicolon or keyword in a string or a quoted name doesn't count.
		{name: "semicolon_in_string", d: std, sql: "DELETE FROM t WHERE a = 'x; y'", want: true},
		{name: "escaped_quote", d: std, sql: "DELETE FROM t WHERE a = 'it''s; y'", want: true},
		{name: "backslash_quote", d: std, sql: `DELETE FROM t WHERE a = 'it\'s'`, want: true},
		{name: "keyword_in_string", d: std, sql: "DELETE FROM t WHERE a = 'returning'", want: true},
		{name: "keyword_in_quoted_name", d: std, sql: `UPDATE t SET "returning" = 1`, want: true},
		{name: "brackets", d: tsql, sql: "UPDATE t SET [a] = [b] WHERE id = 1", want: true},
		{name: "dollar_quote", d: std, sql: "UPDATE t SET a = $$it's; returning$$", want: true},
		{name: "dollar_tag", d: std, sql: "CREATE FUNCTION f() RETURNS int AS $x$ BEGIN RETURN 1; END $x$", want: true},
		{name: "keyword_in_longer_name", d: std, sql: "UPDATE t SET not_returning = 1", want: true},

		{name: "select", d: std, sql: "SELECT 1", want: false},
		{name: "paren_select", d: std, sql: "(SELECT 1)", want: false},
		{name: "with_select", d: std, sql: "WITH x AS (SELECT 1) SELECT * FROM x", want: false},
		{name: "with_delete_returning", d: std, sql: "WITH x AS (SELECT 1) DELETE FROM t RETURNING id", want: false},
		{name: "with_dml_cte", d: std, sql: "WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", want: false},
		{name: "with_delete_then_select", d: std, sql: "WITH x AS (SELECT 1) DELETE FROM t; SELECT 1", want: false},
		{name: "delete_then_with_select", d: std, sql: "DELETE FROM t; WITH x AS (SELECT 1) SELECT * FROM x;", want: false},
		{name: "with_unclosed_paren", d: std, sql: "WITH x AS (SELECT 1 DELETE FROM t", want: false},
		{name: "returning", d: std, sql: "DELETE FROM t RETURNING id", want: false},
		{name: "returning_newline", d: std, sql: "delete from t\nreturning*", want: false},
		{name: "second_statement", d: std, sql: "CREATE TEMP TABLE x AS SELECT 1; SELECT * FROM x", want: false},
		{name: "backslash_quote_then_select", d: std, sql: `DELETE FROM t WHERE a = 'it\'s'; SELECT 1`, want: false},
		{name: "second_paren_select", d: std, sql: "CREATE TEMP TABLE x AS SELECT 1; (SELECT * FROM x)", want: false},
		{name: "second_with_select", d: std, sql: "DELETE FROM t; WITH x AS (SELECT 1) SELECT * FROM x", want: false},
		{name: "unclosed_string", d: std, sql: "DELETE FROM t WHERE a = 'x; SELECT 1", want: false},
		{name: "unclosed_dollar_quote", d: std, sql: "DELETE FROM t WHERE a = $$x; SELECT 1", want: false},
		{name: "third_statement", d: std, sql: "DELETE FROM t; DELETE FROM u; SELECT 1", want: false},
		{name: "unbalanced_paren", d: std, sql: "UPDATE t SET a = $$:($$ RETURNING id", want: false},
		{name: "returning_after_subquery", d: std, sql: "DELETE FROM t WHERE id IN (SELECT 1) RETURNING id", want: false},

		// An apostrophe that doesn't start a string mustn't hide what follows.
		{name: "bracket_name", d: std, sql: "CREATE TEMP TABLE x AS SELECT 1 AS [it's]; SELECT [it's] FROM x", want: false},
		{name: "bracket_name_doubled", d: std, sql: "CREATE TABLE x ([a]]'s] INT); SELECT [a]]'s] FROM x", want: false},
		{name: "nested_array", d: std, sql: "CREATE TEMP TABLE x AS SELECT [[1]] AS a; SELECT a[1] FROM x", want: false},
		{
			name: "bracket_in_array_string",
			d:    std,
			sql:  "CREATE TEMP TABLE x AS SELECT ['a]'] AS a; SELECT 'b' FROM x",
			want: false,
		},
		{
			name: "dollar_quote_apostrophe",
			d:    std,
			sql:  "CREATE TEMP TABLE x AS SELECT $$it's$$ AS a; SELECT a, 'b' FROM x",
			want: false,
		},
		{name: "dollar_in_name", d: std, sql: "CREATE TABLE a$b$ (id INT); SELECT * FROM a$b$", want: false},
		{
			name: "backslash_quote_then_returning",
			d:    std,
			sql:  `INSERT INTO t VALUES ('O\'Brien') RETURNING id, 'x' AS y`,
			want: false,
		},
		{name: "backslash_at_string_end", d: std, sql: `DELETE FROM t WHERE a = 'c:\' RETURNING id, 'x' AS y`, want: false},

		{
			name: "array_and_backslash",
			d:    std,
			sql:  `CREATE TEMP TABLE x AS SELECT ['a]'] AS a, 'c:\' AS b; SELECT 'd' FROM x`,
			want: false,
		},

		{name: "summarize", d: std, sql: "SUMMARIZE t", want: false},
		{name: "pivot", d: std, sql: "PIVOT t ON id USING count(*)", want: false},
		{name: "set", d: std, sql: "SET a = 1", want: false},
		{name: "declare", d: std, sql: "DECLARE @n INT = 1 SELECT @n", want: false},
		{name: "unknown", d: std, sql: "FROBNICATE t", want: false},
		{name: "empty", d: std, sql: "", want: false},
		{name: "only_comment", d: std, sql: "-- x", want: false},

		{name: "tsql/delete", d: tsql, sql: "DELETE FROM t", want: true},
		{name: "tsql/subquery", d: tsql, sql: "DELETE FROM t WHERE id IN (SELECT id FROM u)", want: true},
		{name: "tsql/with_delete", d: tsql, sql: ";WITH [x] AS (SELECT 1 AS n) DELETE FROM x", want: true},
		{name: "tsql/with_output", d: tsql, sql: "WITH x AS (SELECT 1 AS n) DELETE FROM x OUTPUT deleted.n", want: false},
		{
			name: "tsql/with_no_separator",
			d:    tsql,
			sql:  "WITH x AS (SELECT 1 AS n) DELETE FROM x SELECT id FROM t",
			want: false,
		},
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
