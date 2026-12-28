package sqlsplit_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesCassandra in package cassandra.
func TestSplitter_Cassandra(t *testing.T) {
	const last = "SELECT 9;" // Follows each statement in the test cases.

	for _, stmt := range []string{
		`SELECT 'a;''b', "c;""d";`,
		`SELECT 'a\', "b\";`, // A backslash isn't an escape.
		"SELECT $$it's;$$, $$a$b;$$, $$$;$$;",
		"CREATE FUNCTION f() CALLED ON NULL INPUT RETURNS int LANGUAGE java AS$$int a = 1; return a;$$;",
		"CREATE FUNCTION f() CALLED ON NULL INPUT RETURNS text LANGUAGE java AS 'return \"a;\";';",
		"SELECT 1 -- it's;\r;", // A carriage return ends the comment.
		"SELECT 1 -- it's;\n;",
		"SELECT 1 // it's;\r;",
		"SELECT 5--1;\n;",
		"SELECT 1 /* a; /* b; */;",
		"SELECT 1 / 2;",
		"BEGIN BATCH INSERT INTO t (a) VALUES (1); UPDATE t SET b = 'APPLY BATCH;' WHERE a = 1; APPLY BATCH;",
		"begin unlogged batch using timestamp 1 insert into t (a) values (1) apply /* ; */ batch;",
		"BEGIN COUNTER BATCH UPDATE t SET c = c + 1 WHERE a = 1; APPLY BATCH;",
		"BEGIN BATCH INSERT INTO t (\"APPLY\", batch) VALUES (1, 2); APPLY BATCH;",
		"BEGIN TRANSACTION;",
		"UPDATE t SET batch = 1 WHERE a = 1;",
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\n"+last, sqlsplit.Cassandra())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Equal(t, last, stmts[1].Text)
		})
	}

	for input, want := range map[string]string{
		"SELECT 'a\\'';":              "unterminated quote",
		"SELECT $$a;":                 "unterminated quote",
		"SELECT $$a$;":                "unterminated quote",
		"SELECT 1 /* a;":              "unterminated comment",
		"BEGIN BATCH INSERT INTO t;":  "unterminated BEGIN BATCH",
		"BEGIN BATCH DELETE; APPLY;":  "unterminated BEGIN BATCH",
		"BEGIN BATCH; 'APPLY' BATCH;": "unterminated BEGIN BATCH",
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.Cassandra())
			require.EqualError(t, err, want)
			require.Empty(t, stmts)
		})
	}
}
