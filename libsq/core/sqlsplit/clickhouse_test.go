package sqlsplit_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesClickHouse in package clickhouse.
func TestSplitter_ClickHouse(t *testing.T) {
	const last = "SELECT 9;" // Follows each statement in the test cases.

	for _, stmt := range []string{
		`SELECT 'a;''b', "c;""d", ` + "`e;``f`;",
		`SELECT 'it\'s;', "a\";", '\\', ` + "`a\\`;`;",
		"SELECT ‘a;'\\’, “b;\"”;",
		"SELECT‘a;b’;",
		"SELECT 5−$$a;b$$;", // Not part of a name, so the string starts.
		"SELECT $$it's;$$, $x$a;$$b$x$, $1a$;$1a$;",
		"SELECT 1 AS a$b$;",
		"SELECT 1 -- it's;\r;\n;",
		"SELECT 5--1;\n;",
		"SELECT 1 # it's;\n;",
		"SELECT 1 #! it's;\n;",
		"SELECT 1 #x;", // Not a comment.
		"SELECT 1 // it's;\n;",
		"SELECT 1 /* a; /* b; */ c; */;",
		"SELECT 1 / 2;",
		"INSERT INTO t VALUES (1, 'a;b'),\n\n(2, 'c\\';');",
		"INSERT INTO t FORMAT Values (1, 'a;b');",
		"insert into format format values (1);",
		"INSERT INTO db.values VALUES (1);",
		"INSERT INTO t (format, values) SETTINGS a = 1 VALUES (1, 2);",
		"INSERT INTO TABLE FUNCTION values('a Int8') VALUES (1);",
		"INSERT INTO t SELECT 1 FORMAT CSV;",
		"INSERT INTO t (SELECT 1) FORMAT CSV;",
		"INSERT INTO t WITH 1 AS x SELECT x FORMAT CSV;",
		"INSERT INTO t FROM u SELECT a FORMAT CSV;",
		"INSERT INTO t SELECT * FROM values('a Int8', 1);",
		"INSERT INTO t SELECT input FROM u;",
		"SELECT * FROM t FORMAT CSV;",
		"SELECT * FROM t FORMAT CSV SETTINGS a = 1;",
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\u3000\v"+last, sqlsplit.ClickHouse())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Equal(t, last, stmts[1].Text)
		})
	}

	for input, want := range map[string]string{
		`SELECT 'a\';`:                               "unterminated quote",
		"SELECT `a\\`;":                              "unterminated quote",
		"SELECT ‘a;":                                 "unterminated quote",
		"SELECT ‘a'”;":                               "unterminated quote",
		"SELECT 1 /* /* */;":                         "unterminated comment",
		"INSERT INTO t FORMAT CSV":                   "INSERT has no data",
		"INSERT INTO t FORMAT CSV\n":                 "INSERT has no data",
		"INSERT INTO t FORMAT CSV ; SELECT 1;":       "INSERT has no data",
		"INSERT INTO t FORMAT Values;":               "INSERT has no data",
		"INSERT INTO t VALUES":                       "INSERT has no data",
		"INSERT INTO t VALUES -- a\n; SELECT 1;":     "INSERT has no data",
		"INSERT INTO t FROM INFILE 'a' FORMAT CSV":   "INSERT ... FROM INFILE is not supported",
		"INSERT INTO t SELECT a FROM input('a Int')": "INSERT with input() is not supported",
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.ClickHouse())
			require.EqualError(t, err, want)
			require.Empty(t, stmts)
		})
	}
}

// TestSplitter_ClickHouse_InsertData verifies where the data of an INSERT in
// another format than SQL ends, and that the lines in it are counted.
func TestSplitter_ClickHouse_InsertData(t *testing.T) {
	for _, stmt := range []string{
		"INSERT INTO t FORMAT CSV 1,a",
		"INSERT INTO t FORMAT CSV\n1,\"a;\n2,it's; -- b",
		"INSERT INTO t FORMAT CSV\r\n1,a\r\n\r\n2,b", // As in ClickHouse's client.
		"INSERT INTO t FORMAT CSV\n;a",
		"INSERT INTO t FORMAT CSV\n\n1,a",
		"INSERT INTO t (a, b) SETTINGS c = 1 FORMAT /* d */ JSONEachRow {\"a\": 1}\n{\"a\": 2};",
		"INSERT INTO t RETURNING (SELECT 1) FORMAT TSV\t1\ta",
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\n\n\nSELECT 1;", sqlsplit.ClickHouse())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Equal(t, "INSERT", stmts[0].Verb)
			require.Equal(t, "SELECT 1;", stmts[1].Text)
			require.Equal(t, 4+strings.Count(stmt, "\n"), stmts[1].Line)

			stmts, _, err = splitBothRules(t, stmt+"\n", sqlsplit.ClickHouse())
			require.NoError(t, err)
			require.Len(t, stmts, 1)
			require.Equal(t, stmt+"\n", stmts[0].Text)
		})
	}
}

func TestSplitter_ClickHouse_Returning(t *testing.T) {
	for stmt, want := range map[string]bool{
		"INSERT INTO t RETURNING (SELECT a FROM t) VALUES (1)":  true,
		"INSERT INTO t (a) RETURNING (SELECT 1) FORMAT CSV 1":   true,
		"INSERT INTO t RETURNING (SELECT 1) SELECT 1 FORMAT x;": true,
		"INSERT INTO t SELECT a, returning FROM u":              false,
		"INSERT INTO returning (returning) VALUES (1)":          false,
		"SELECT a returning FROM t":                             false,
	} {
		stmts, _, err := splitBothRules(t, stmt, sqlsplit.ClickHouse())
		require.NoError(t, err, stmt)
		require.Len(t, stmts, 1, stmt)
		require.Equal(t, want, stmts[0].Returning, stmt)
	}
}
