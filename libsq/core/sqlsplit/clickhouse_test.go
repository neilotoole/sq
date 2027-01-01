package sqlsplit_test

import (
	"io"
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
		"INSERT INTO input (a) SELECT 1;",
		"INSERT INTO t FROM u FORMAT CSV;",
		"INSERT INTO t ((SELECT 1)) FORMAT CSV;",
		"INSERT INTO t (FROM u SELECT a) FORMAT CSV;",
		"INSERT INTO t (SELECT .5) FORMAT CSV;",
		"INSERT INTO t RETURNING (SELECT 1) (SELECT 1) FORMAT CSV;",
		"WITH 1 AS insert INSERT INTO t SELECT insert FORMAT CSV;",
		"WITH input (a) AS (SELECT 1) INSERT INTO t SELECT a FROM input;",
		"INSERT INTO t WITH input (a) AS (SELECT 1) SELECT a FROM input;",
		"INSERT INTO t WITH b AS (SELECT 1), input(a) AS (SELECT 1) SELECT a FROM input;",
		"INSERT INTO t WITH RECURSIVE input (a) AS (SELECT 1) SELECT a FROM input;",
		"WITH input($a) AS (SELECT 1) INSERT INTO t SELECT $a FROM input;",
		"INSERT INTO t WITH b AS (WITH c AS (SELECT 1) SELECT 1), input(a) AS (SELECT 1) SELECT a FROM input;",
		"INSERT INTO t SELECT a FROM (WITH input(a) AS (SELECT 1) SELECT a FROM input);",
		"INSERT INTO TABLE input (a) SELECT 1;",
		"INSERT INTO d.input (a) SELECT 1;",
		"WITH 1 AS insert SELECT insert FORMAT CSV;",
		"EXECUTE AS bob INSERT INTO t VALUES (1);",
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
		`SELECT 'a\';`:                                     "unterminated quote",
		"SELECT `a\\`;":                                    "unterminated quote",
		"SELECT ‘a;":                                       "unterminated quote",
		"SELECT ‘a'”;":                                     "unterminated quote",
		"SELECT 1 /* /* */;":                               "unterminated comment",
		"INSERT INTO t FORMAT CSV":                         "INSERT has no data",
		"INSERT INTO t FORMAT CSV\n":                       "INSERT has no data",
		"INSERT INTO t FORMAT CSV ; SELECT 1;":             "INSERT has no data",
		"INSERT INTO t FORMAT Values;":                     "INSERT has no data",
		"INSERT INTO t VALUES":                             "INSERT has no data",
		"INSERT INTO t VALUES -- a\n; SELECT 1;":           "INSERT has no data",
		"INSERT INTO t FROM INFILE 'a' FORMAT CSV":         "INSERT ... FROM INFILE is not supported",
		"INSERT INTO t SELECT a FROM input('a Int')":       "INSERT with input() is not supported",
		"INSERT INTO t SELECT a FROM “input”('a I')":       "INSERT with input() is not supported",
		"INSERT INTO t FROM input(b) SELECT a":             "INSERT with input() is not supported",
		"INSERT INTO t SELECT a FROM u, input('a I')":      "INSERT with input() is not supported",
		"INSERT INTO t SELECT a FROM u JOIN input(b)":      "INSERT with input() is not supported",
		"INSERT INTO t SELECT a FROM loop(input($$a I$$))": "INSERT with input() is not supported",
		"INSERT INTO t SELECT a FROM loop(input(‘a I’))":   "INSERT with input() is not supported",
		"WITH a AS (SELECT * FROM loop(input('a I'))) INSERT INTO t SELECT * FROM a": "INSERT with input() is not supported",
		"INSERT INTO t SELECT a FROM loop(input(concat('a', ' I')))":                 "INSERT with input() is not supported",
		"INSERT INTO t SELECT a FROM u, input(concat('a', ' I'))":                    "INSERT with input() is not supported",
		"INSERT INTO t WITH b AS (SELECT 1) SELECT a FROM u, input(b)":               "INSERT with input() is not supported",
		"WITH b AS (SELECT 1) INSERT INTO t FROM u, input(b) SELECT a":               "INSERT with input() is not supported",
		"INSERT INTO t WITH b AS (SELECT a FROM u, input(b)) SELECT a FROM b":        "INSERT with input() is not supported",
		"INSERT INTO t FORMAT CSV\n\n\nSELECT 1;":                                    "INSERT has no data",
		"INSERT INTO t FORMAT CSV\r":                                                 "INSERT has no data",
		"INSERT INTO t FORMAT CSV \r\n\n\nSELECT 1;":                                 "INSERT has no data",
		"WITH a AS (SELECT * FROM `input` /* b */ ('a I')) INSERT INTO t SELECT * FROM a": "INSERT with " +
			"input() is not supported",
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.ClickHouse())
			require.EqualError(t, err, want)
			require.Equal(t, strings.HasPrefix(want, "INSERT "), sqlsplit.IsClientDataError(err))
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
		"INSERT INTO db.table FORMAT CSV 1,;a",
		"INSERT INTO table.table FORMAT CSV 1,;a",
		"INSERT INTO TABLE table FORMAT CSV 1,;a",
		"INSERT INTO into FORMAT CSV 1,;a",
		"INSERT INTO db.function (a) FORMAT CSV 1,;a",
		"INSERT INTO insert FORMAT CSV 1,;a",
		"INSERT INTO {format:Identifier}.{values:Identifier} FORMAT CSV 1,;a",
		"INSERT INTO FUNCTION remote('a', select) FORMAT CSV 1,;a",
		"INSERT INTO t (select, with) FORMAT CSV 1,;a",
		"INSERT INTO t (with) FORMAT CSV 1,;a",
		"INSERT INTO t (select.a, b) FORMAT CSV 1,;a",
		"INSERT INTO t (from, select) SETTINGS a = 1, format = 2 FORMAT CSV 1,;a",
		"INSERT INTO t FORMAT \"CSV\" 1,;a",
		"INSERT INTO t FORMAT `CSV`1,;a",
		"INSERT INTO t FORMAT “CSV” 1,;a",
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

// TestSplitter_ClickHouse_Verb verifies that a name in a WITH clause isn't taken for
// the verb.
func TestSplitter_ClickHouse_Verb(t *testing.T) {
	for stmt, want := range map[string]string{
		"WITH 1 AS a SELECT a":                                             "SELECT",
		"WITH 1 AS a FROM t SELECT a":                                      "SELECT",
		"WITH 1 AS update SELECT update":                                   "SELECT",
		"WITH 1 AS insert SELECT insert":                                   "SELECT",
		"WITH x -> replace(x, 'a', 'b') AS f SELECT f('a')":                "SELECT",
		"WITH 1 AS a SELECT a insert INTO OUTFILE 'b'":                     "SELECT",
		"WITH 1 AS select SELECT select":                                   "SELECT",
		"WITH a AS (SELECT 1) (SELECT * FROM a)":                           "WITH",
		"WITH 1 AS values INSERT INTO t SELECT values":                     "INSERT",
		"WITH 1 AS select INSERT INTO t SELECT select":                     "INSERT",
		"WITH 1 AS insert INSERT INTO t SELECT insert":                     "INSERT",
		"WITH quantile(0.5)(1) AS a INSERT INTO t SELECT a":                "INSERT",
		"WITH a AS (SELECT 1) INSERT INTO t SELECT * FROM a":               "INSERT",
		"WITH a.select AS b INSERT INTO t SELECT b":                        "INSERT",
		"WITH a.select AS b SELECT b":                                      "SELECT",
		"WITH 1 AS select, 1 + select AS b INSERT INTO t SELECT b":         "INSERT",
		"WITH 1 AS select, NOT select AS b INSERT INTO t SELECT b":         "INSERT",
		"WITH 1 AS select, 1 + select AS b SELECT b":                       "SELECT",
		"WITH 1 AS a INSERT INTO outfile SELECT a":                         "INSERT",
		"WITH a.select AS b INSERT INTO outfile SELECT b":                  "INSERT",
		"WITH 1 AS select, 1 + select AS b INSERT INTO outfile SELECT b":   "INSERT",
		"WITH 1 AS select, 1 + select AS b INSERT INTO outfile.t SELECT b": "INSERT",
		"WITH 1 AS a SELECT a insert INTO OUTFILE $$b$$ FORMAT CSV":        "SELECT",
		"EXECUTE AS bob":                "EXECUTE",
		"EXECUTE AS as SELECT 1":        "SELECT",
		"EXECUTE AS `bob`@`%` SELECT 1": "SELECT",
		"EXECUTE AS bob@localhost WITH 1 AS a INSERT INTO t SELECT a": "INSERT",
		"EXECUTE AS bob (SELECT 1)":                                   "",
		"EXECUTE AS bob DROP TABLE t":                                 "DROP",
	} {
		stmts, _, err := splitBothRules(t, stmt, sqlsplit.ClickHouse())
		require.NoError(t, err, stmt)
		require.Len(t, stmts, 1, stmt)
		require.Equal(t, want, stmts[0].Verb, stmt)
		got, err := sqlsplit.Verb(stmt, sqlsplit.ClickHouse())
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
}

// TestVerb verifies that Verb finds the first statement, and doesn't read what comes
// after the verb. Here, that would be an error.
func TestVerb(t *testing.T) {
	const noEnd = " 'no ending"
	for stmt, want := range map[string]string{
		"INSERT INTO t FORMAT CSV" + noEnd:                                "INSERT",
		"insert into t format csv" + noEnd:                                "INSERT",
		"SELECT" + noEnd:                                                  "SELECT",
		"/* a */ ;; -- b\n SELECT" + noEnd:                                "SELECT",
		"(SELECT 1)" + noEnd:                                              "",
		"EXECUTE AS a INSERT INTO t FORMAT CSV" + noEnd:                   "INSERT",
		"WITH 1 AS a INSERT INTO t FORMAT CSV" + noEnd:                    "INSERT",
		"WITH a.select AS b INSERT INTO t FORMAT CSV" + noEnd:             "INSERT",
		"WITH 1 AS select, 1 + select AS b INSERT INTO t x" + noEnd:       "INSERT",
		"WITH 1 AS select, 1 + select AS b INSERT INTO outfile x" + noEnd: "INSERT",
		"WITH 1 AS a; INSERT INTO t":                                      "WITH",
		"SELECT 1; INSERT INTO t":                                         "SELECT",
	} {
		got, err := sqlsplit.Verb(stmt, sqlsplit.ClickHouse())
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}

	for _, stmt := range []string{"", " ", ";", "/* a */ ; -- b"} {
		_, err := sqlsplit.Verb(stmt, sqlsplit.ClickHouse())
		require.ErrorIs(t, err, io.EOF, stmt)
	}
	_, err := sqlsplit.Verb("/* no ending", sqlsplit.ClickHouse())
	require.Error(t, err)
	require.NotErrorIs(t, err, io.EOF)
}
