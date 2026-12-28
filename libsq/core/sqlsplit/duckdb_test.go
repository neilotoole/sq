package sqlsplit_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesDuckDB in package duckdb.
func TestSplitter_DuckDB(t *testing.T) {
	const last = "SELECT 9;" // Follows each statement in the test cases.

	for _, stmt := range []string{
		`SELECT 'a;''b', "c;""d", ` + "`e;``f`;",
		"SELECT [1, 2][1];",
		`SELECT 'a\';`,
		`SELECT E'it\'s;', e'\\', E'a''b;', E'\\\';';`,
		`SELECT xe'a\';`,         // Not an E'' string, because E isn't the start of the word.
		"SELECT\u00a0E'a\\';b';", // But here it is.
		"SELECT $$it's;$$;",
		"SELECT $x$a;$$b$y$;$x$;",
		"SELECT $é$a;$é$;",
		"SELECT $1, $2;",
		"SELECT a$b, $1a$;",
		"SELECT /* a; /* b; */ c; */ 1;",
		"SELECT /*/ ; */ 1;",
		"SELECT 1 -- a;\r + 2;",
		"CREATE TRIGGER t AFTER INSERT ON a FOR EACH STATEMENT INSERT INTO b VALUES (1);",
		"BEGIN;",
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\u00a0\v"+last, sqlsplit.DuckDB())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Equal(t, last, stmts[1].Text)
		})
	}

	for input, want := range map[string]string{
		"SELECT $$a;":        "unterminated quote",
		"SELECT $x$a;$$":     "unterminated quote",
		`SELECT E'a\'`:       "unterminated quote",
		`SELECT E'a\`:        "unterminated quote",
		"SELECT E'a\\\x00'":  "NUL byte: input is not UTF-8 SQL text",
		"SELECT /* /* */ 1;": "unterminated comment",
		".mode csv":          `client command ".mode" is not supported`,
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.DuckDB())
			require.EqualError(t, err, want)
			require.Empty(t, stmts)
		})
	}

	t.Run("only_space", func(t *testing.T) {
		stmts, _, err := splitBothRules(t, "\u00a0;\u200b\ufeff\v", sqlsplit.DuckDB())
		require.NoError(t, err)
		require.Empty(t, stmts)
	})
}
