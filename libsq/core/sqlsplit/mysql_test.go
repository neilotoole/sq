package sqlsplit_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesMySQL in package mysql.
func TestSplitter_MySQL(t *testing.T) {
	const last = "SELECT 9;" // Follows each statement in the test cases.

	for _, stmt := range []string{
		`SELECT 'a;''b', "c;""d", ` + "`e;``f`;",
		`SELECT 'it\'s;', "a\";", '\\', "\\";`,
		"SELECT `a\\`;", // Not an escape in a name.
		"SELECT 5--1;",
		"SELECT 1 -- a;\n;",
		"SELECT 1 --\ta;\n;",
		"SELECT 1 --\n;",
		"SELECT 1 -- a;\r'\n;",
		"SELECT 1 # it's;\n;",
		"SELECT 1 /* it's; */;",
		"SELECT 1 /*+ it's; */;",
		"SELECT 1 /* /* ; */;",
		"SELECT $$, a$$;",
		"/*!40101 SET a = 'x;*/y' */;",
		"/*!40101 SET a = 1; */;",
		"/*!50001 CREATE*/ /*!50017 DEFINER=`a`@`b`*/ /*!50001 VIEW v AS SELECT 1 */;",
		"/*M! SET a = 1 */;",
		"/*! SET a = 1 /* b; */ + 1 */;",
		"SELECT 1 /*!999999 it's; */;",
		"DELIMITERS;",
		"SELECT 1 AS DELIMITER ;",
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\v"+last, sqlsplit.MySQL())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Equal(t, last, stmts[1].Text)
		})
	}

	for input, want := range map[string]string{
		`SELECT 'a\';`:         "unterminated quote",
		"SELECT 1 /* a;":       "unterminated comment",
		"/*!40101 SET a = 1;":  "unterminated comment",
		"/*!":                  "unterminated comment",
		"DELIMITER\nSELECT 1;": "DELIMITER command without a delimiter",
		"DELIMITER":            "DELIMITER command without a delimiter",
		"DELIMITER ''":         "DELIMITER command without a delimiter",
		`DELIMITER \\`:         "DELIMITER command with a backslash in the delimiter",
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.MySQL())
			require.EqualError(t, err, want)
			require.Empty(t, stmts)
		})
	}
}

// TestSplitter_MySQL_errorLine verifies that the error for a comment that doesn't
// end has the line that it starts on.
func TestSplitter_MySQL_errorLine(t *testing.T) {
	for _, input := range []string{"/*!40101 SET a = 1;\n\n", "SELECT /*! 1\n+ 1\n;\n", "/* a\n\n"} {
		_, failed, err := splitBothRules(t, "SELECT 1;\n"+input, sqlsplit.MySQL())
		require.EqualError(t, err, "unterminated comment", input)
		require.Equal(t, 2, failed.Line, input)
	}
}

func TestSplitter_MySQL_delimiter(t *testing.T) {
	const (
		proc    = "CREATE PROCEDURE p()\nBEGIN\n  SELECT ';;'; -- ;;\n  SELECT 2;\nEND"
		trigger = "/*!50003 CREATE*/ /*!50003 TRIGGER t BEFORE INSERT ON a FOR EACH ROW BEGIN SET @x=1; END */"
	)
	testCases := []struct {
		name  string
		input string
		want  []string
	}{
		{
			"procedure",
			"SELECT 1;\nDELIMITER ;;\n" + proc + " ;;\nDELIMITER ;\nSELECT 3;",
			[]string{"SELECT 1;", proc, "SELECT 3;"},
		},
		{
			"mysqldump",
			"DELIMITER ;;\n" + trigger + ";;\nDELIMITER ;",
			[]string{trigger},
		},
		{"in_word", "delimiter $$\nSELECT 1 AS a$$SELECT 2$$", []string{"SELECT 1 AS a", "SELECT 2"}},
		{"in_quotes", "DELIMITER //\nSELECT '//', \"//\", `//` /* // */ -- //\n//", []string{"SELECT '//', \"//\", `//`"}},
		{"word", "DELIMITER GO\r\nSELECT 1\r\nGO\r\nSELECT 2\r\nGO\r\n", []string{"SELECT 1", "SELECT 2"}},
		{"quoted", "DELIMITER ';;' x\nSELECT 1;\n;;", []string{"SELECT 1;"}},
		{"ignores_rest", "DELIMITER // -- it's\nSELECT 1//", []string{"SELECT 1"}},
		{"empty_stmts", "DELIMITER //\n// //\nSELECT 1////", []string{"SELECT 1"}},
		{"no_final_delimiter", "DELIMITER //\nSELECT 1;\n", []string{"SELECT 1;"}},
		{"only_command", "DELIMITER //", nil},
		{"hash", "DELIMITER #\nSELECT 1#SELECT 2#", []string{"SELECT 1", "SELECT 2"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, tc.input, sqlsplit.MySQL())
			require.NoError(t, err)
			var got []string
			for _, stmt := range stmts {
				got = append(got, stmt.Text)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSplitter_MySQL_verb(t *testing.T) {
	for stmt, want := range map[string]string{
		"/*!40101 SET a = 1 */;":                            "SET",
		"/*!50003 CREATE*/ /*!50017 DEFINER=a*/ VIEW v;":    "CREATE",
		"/*M!100100 SELECT 1 */;":                           "SELECT",
		"/*!999999\\- x */ INSERT INTO t VALUES (1);":       "INSERT",
		"/* a */ # b\n SELECT /*!80000 1 */;":               "SELECT",
		"WITH x AS (SELECT 1) /*!80000 DELETE */ FROM t;":   "DELETE",
		"DELIMITER //\nREPLACE INTO t VALUES (1)//":         "REPLACE",
		"DELETE FROM t WHERE a = 1 /*!100000 RETURNING a*/": "DELETE",
		"WITH x AS (SELECT 1) (SELECT * FROM x) LIMIT 1;":   "SELECT",
		"SET STATEMENT max_statement_time=1 FOR SELECT 1;":  "SET",
	} {
		stmts, _, err := splitBothRules(t, stmt, sqlsplit.MySQL())
		require.NoError(t, err, stmt)
		require.Len(t, stmts, 1, stmt)
		require.Equal(t, want, stmts[0].Verb, stmt)
	}
}
