package sqlsplit_test

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesPostgres in package postgres.
func TestSplitter_Postgres(t *testing.T) {
	const last = "SELECT 9;" // Follows each statement in the test cases.

	for _, stmt := range []string{
		`SELECT 'a;''b', "c;""d";`,
		"SELECT 1 ` 2;", // An operator.
		"SELECT ARRAY[1, 2][1];",
		`SELECT 'a\';`,
		`SELECT E'it\'s;', e'\\', E'a''b;', E'\\\';';`,
		`SELECT U&'a\';`,
		`SELECT xe'a\';`,
		"SELECT\u00a0E'a\\';", // A no-break space is part of a name.
		"SELECT $$it's;$$;",
		"SELECT $x$a;$$b$y$;$x$;",
		"SELECT $1, $2;",
		"SELECT a$b, a$$;",
		"SELECT /* a; /* b; */ c; */ 1;",
		"SELECT 1 -- a;\r + 2;",
		"SELECT 1*/* ; */2;",

		// Strings that continue on another line.
		"SELECT E'a'\n'\\';';",
		"SELECT E'a' -- ;\n\t\v-- '\n '\\';' \r '\\';';",
		"SELECT 'a'\n'\\';",
		"SELECT E'a' '\\';",
		"SELECT E'a', \n '\\';",
		"SELECT E'a' /* \n */ '\\';",
		"SELECT E'a' \n /**/ '\\';",

		"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1; $$;",
		"CREATE FUNCTION f() RETURNS int RETURN CASE WHEN true THEN 1 END;",
		"CREATE FUNCTION f(\"begin\" int) RETURNS int BEGIN ATOMIC SELECT 1; SELECT 2; END;",
		"create or replace procedure p() begin atomic insert into t values (1); end;",
		"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC END;",
		"CREATE FUNCTION f() RETURNS int BEGIN /* ; */ ATOMIC " +
			"SELECT CASE WHEN true THEN CASE 1 WHEN 1 THEN 2 END END; SELECT (CASE WHEN true THEN 1 END); END;",
		"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1 AS end; SELECT x.end, x.case FROM x; END;",
		"CREATE RULE r AS ON INSERT TO t DO (SELECT (1); SELECT 2; );",
		"CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO NOTHING;",
		"CREATE TABLE begin (atomic int);",
		"BEGIN;",

		`COPY t TO STDOUT;`,
		`COPY t FROM 'stdin';`,
		`COPY (SELECT 1 FROM stdin) TO '/x';`,
		`COPY stdin FROM '/x';`,
		`SELECT 1 FROM stdin;`,
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\v"+last, sqlsplit.Postgres())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Nil(t, stmts[0].CopyData)
			require.Equal(t, last, stmts[1].Text)
		})
	}

	for input, want := range map[string]string{
		"SELECT $$a;":        "unterminated quote",
		"SELECT E'a'\n'\\';": "unterminated quote",
		"SELECT /* /* */ 1;": "unterminated comment",
		"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1; SELECT 2;": "unterminated CREATE FUNCTION",
		"CREATE PROCEDURE f() BEGIN ATOMIC SELECT CASE 1; END;":            "unterminated CREATE PROCEDURE",
		"CREATE RULE r AS ON INSERT TO t DO (SELECT 1; SELECT 2;":          "unterminated CREATE RULE",
		`\connect sakila`:              `client command "\connect" is not supported`,
		`\.`:                           `client command "\." is not supported`,
		`\`:                            `client command "\" is not supported`,
		"\\restrict a \\\\ SELECT 1;":  `client command "\restrict" is not supported`,
		"\\restricted a\n":             `client command "\restricted" is not supported`,
		"COPY t FROM STDIN; SELECT 1;": "text between a COPY statement and its data",
		"COPY t FROM STDIN; /* a\n */": "text between a COPY statement and its data",
	} {
		t.Run(input, func(t *testing.T) {
			_, _, err := splitBothRules(t, input, sqlsplit.Postgres())
			require.EqualError(t, err, want)
			require.Equal(t, strings.HasPrefix(input, "COPY "), sqlsplit.IsClientDataError(err))
		})
	}
}

func TestSplitter_Postgres_restrict(t *testing.T) {
	const input = "-- Dump\n\n\\restrict aB1\n\nSELECT 1;\r\n\\unrestrict aB1\r\nSELECT 2;\n\\unrestrict aB1"
	stmts, _, err := splitBothRules(t, input, sqlsplit.Postgres())
	require.NoError(t, err)
	require.Equal(t, []sqlsplit.Stmt{
		{Lead: "\n", Text: "SELECT 1;", Verb: "SELECT", Line: 5, Ordinal: 1},
		{Text: "SELECT 2;", Verb: "SELECT", Line: 7, Ordinal: 2},
	}, stmts)
}

func TestCopyData(t *testing.T) {
	long := strings.Repeat("x;'", 100_000) + "\n"
	testCases := []struct {
		name   string
		script string // Ends with the data. An end marker and "SELECT 9;" follow.
		text   string
		data   string
	}{
		{"lower_case", "copy t from stdin;\n1\n2\n", "copy t from stdin;", "1\n2\n"},
		{"empty", "COPY t FROM STDIN;\n", "COPY t FROM STDIN;", ""},
		{
			"like_sql", "COPY s.t (a, b) FROM stdin WITH (FORMAT csv);\n';--/*\n\\.x\n \\.\n\\N\n\\\\.\n",
			"COPY s.t (a, b) FROM stdin WITH (FORMAT csv);", "';--/*\n\\.x\n \\.\n\\N\n\\\\.\n",
		},
		{"crlf", "COPY t FROM STDIN;\r\n1\r\n\\.\rx\r\n", "COPY t FROM STDIN;", "1\r\n\\.\rx\r\n"},
		{"comment", "COPY t FROM STDIN; -- a;\n1\n", "COPY t FROM STDIN;", "1\n"},
		{"block_comment", "COPY t FROM STDIN; /* a; /* b */ */ -- c\n1\n", "COPY t FROM STDIN;", "1\n"},
		{"stdout", "COPY t FROM STDOUT;\n1\n", "COPY t FROM STDOUT;", "1\n"},
		{"long_line", "COPY t FROM STDIN;\n" + long + long, "COPY t FROM STDIN;", long + long},
		{"not_utf8", "COPY t FROM STDIN;\n\xff\x00\n", "COPY t FROM STDIN;", "\xff\x00\n"},
	}
	for _, tc := range testCases {
		for _, end := range []string{"\\.\n", "\\.\r\n"} {
			script := "SELECT 0;\n" + tc.script + end + "SELECT 9;"
			for name, r := range map[string]io.Reader{
				"normal": strings.NewReader(script),
				"slow":   iotest.OneByteReader(strings.NewReader(script)),
			} {
				t.Run(tc.name+"_"+name, func(t *testing.T) {
					sp := sqlsplit.New(r, sqlsplit.Postgres())
					_, err := sp.Next()
					require.NoError(t, err)

					stmt, err := sp.Next()
					require.NoError(t, err)
					require.Equal(t, tc.text, stmt.Text)
					require.Equal(t, 2, stmt.Line)
					start, _, _ := strings.Cut(tc.script, "\n")
					require.Equal(t, int64(len("SELECT 0;\n"+start+"\n")), sp.Offset())
					require.NotNil(t, stmt.CopyData)
					data, err := io.ReadAll(stmt.CopyData)
					require.NoError(t, err)
					require.NoError(t, stmt.CopyData.Err())
					require.Equal(t, tc.data, string(data))
					require.Equal(t, int64(len(script)-len("SELECT 9;")), sp.Offset())

					stmt, err = sp.Next()
					require.NoError(t, err)
					require.Equal(t, "SELECT 9;", stmt.Text)
					require.Nil(t, stmt.CopyData)
					require.Equal(t, strings.Count(script, "\n")+1, stmt.Line)
				})
			}
		}
	}

	t.Run("not_read", func(t *testing.T) {
		stmts, _, err := splitRules(strings.NewReader("COPY t FROM STDIN;\nSELECT 1;\n\\.\nSELECT 9;"), sqlsplit.Postgres())
		require.NoError(t, err)
		require.Len(t, stmts, 2)
		require.Equal(t, 4, stmts[1].Line)
	})

	t.Run("no_newline_at_end", func(t *testing.T) {
		stmts, _, err := splitRules(strings.NewReader("COPY t FROM STDIN;\n1\n\\."), sqlsplit.Postgres())
		require.NoError(t, err)
		require.Len(t, stmts, 1)
	})

	for _, script := range []string{
		"\nCOPY t FROM STDIN", "\nCOPY t FROM STDIN;", "\nCOPY t FROM STDIN;\n1\n", "\nCOPY t FROM STDIN;\n1\\.",
		"\nCOPY t FROM STDIN;\n\\.x", "\nCOPY t FROM STDIN;\n\\",
	} {
		t.Run("unterminated", func(t *testing.T) {
			stmts, failed, err := splitRules(strings.NewReader(script), sqlsplit.Postgres())
			require.EqualError(t, err, "unterminated COPY data")
			require.True(t, sqlsplit.IsClientDataError(err))
			require.Equal(t, sqlsplit.Stmt{Line: 2, Ordinal: 1}, failed)

			// The reader of the data gets the error too.
			require.Len(t, stmts, 1)
			_, err = stmts[0].CopyData.Read(make([]byte, 1))
			require.EqualError(t, err, "unterminated COPY data")
			require.EqualError(t, stmts[0].CopyData.Err(), "unterminated COPY data")
		})
	}

	t.Run("read_error", func(t *testing.T) {
		r := io.MultiReader(strings.NewReader("COPY t FROM STDIN;\n1\n"), iotest.ErrReader(io.ErrClosedPipe))
		_, _, err := splitRules(r, sqlsplit.Postgres())
		require.ErrorIs(t, err, io.ErrClosedPipe)
	})
}
