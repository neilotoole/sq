package sqlsplit_test

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesOracle in package oracle.
func TestSplitter_Oracle(t *testing.T) {
	const last = "SELECT 9 FROM dual" // Follows each statement in the test cases.

	testCases := []struct {
		end   string // What ends each of stmts.
		stmts []string
	}{
		{";", []string{
			`SELECT 'a;''b', "c;d" FROM dual`,
			`SELECT 'a\', "b\" FROM dual`, // A backslash isn't an escape.
			"SELECT q'[it's;]', Q'{'};}', q'<a;'>', q'(');)', nq'!it's;!', NQ'é';é', q'a';a', q''';'' FROM dual",
			"SELECT N'a;', n'b;', enq FROM dual",
			"SELECT q FROM t",
			"SELECT 1 -- it's;\r;\u2028;\n FROM dual", // Only a newline ends the comment.
			"SELECT 1 /* a; /* b; */ FROM dual",
			"SELECT /*+ FULL(t) */ a#, b$ FROM t#",
			"SELECT 4\n/ 2 FROM dual",
			"SELECT 4 /\n2 FROM dual",
			"SELECT 4 /*;\n/\n*/ FROM dual",
			"SELECT 1\n\n\nFROM dual", // SQL*Plus drops a statement with a blank line.
			"SELECT begin, declare FROM t",
			"WITH function AS (SELECT 1 FROM dual) SELECT * FROM function",
			"WITH procedure(a) AS (SELECT 1 FROM dual) SELECT * FROM procedure",
			"SET ROLE NONE",
			"set transaction READ ONLY",
			"SET CONSTRAINTS ALL DEFERRED",
			"CREATE TABLE function (type NUMBER)",
			"CREATE OR REPLACE VIEW v AS SELECT 1 AS a FROM dual",
			"CREATE MLE ENV e",
			"ALTER TYPE t COMPILE",
			"COMMENT ON TABLE t IS ';'",
			"DESCRIPTION",
			"(SELECT 1 FROM dual)",
		}},
		{"\n/\n", []string{
			"SELECT 'a' FROM dual",
			"BEGIN\n  NULL;\n\n  x := 4 / 2; -- a;\nEND;",
			"DECLARE\n  s VARCHAR2(9) := q'[';\n/\n]';\nBEGIN NULL; END;",
			"<<lbl>> BEGIN NULL; END;",
			"CREATE PROCEDURE p AS BEGIN NULL; END;",
			"create or replace editionable package body p as end;",
			"CREATE OR REPLACE NONEDITIONABLE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW BEGIN :new.a := 1; END;",
			"CREATE FUNCTION IF NOT EXISTS f RETURN NUMBER IS BEGIN RETURN 1; END;",
			"CREATE TYPE t AS OBJECT (a NUMBER)",
			"CREATE LIBRARY l AS 'l.so';",
			"CREATE OR REPLACE AND COMPILE JAVA SOURCE NAMED a AS\npublic class A {\n  // it's; /* \"\n  char c = '\"';\n}",
			"CREATE FUNCTION f(a VARCHAR2) RETURN VARCHAR2 AS MLE LANGUAGE JAVASCRIPT\n{{\n  return 'a' + \"'\"; // it's;\n}};",
			"CREATE FUNCTION mle(language NUMBER) RETURN NUMBER AS BEGIN RETURN mle(';\n/\n'); END;",
			"CREATE MLE MODULE m LANGUAGE JAVASCRIPT AS\nexport const a = `it's;`; // /*",
			"WITH FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END; SELECT f FROM dual",
			"INSERT INTO t WITH PROCEDURE p IS BEGIN NULL; END; SELECT 1 FROM dual",
			"CREATE VIEW v AS (WITH FUNCTION as_ RETURN NUMBER IS BEGIN RETURN 1; END; SELECT as_ FROM dual)",
		}},
		{" ;\n", []string{"SELECT 1 FROM dual"}},
		{"\r\n / \t\r\n", []string{"SELECT 1 FROM dual", "BEGIN NULL; END;"}},
		{" -- a;\n/* b; */\n/\n", []string{"SELECT 1 FROM dual", "BEGIN NULL; END;"}},
	}
	for _, tc := range testCases {
		for _, stmt := range tc.stmts {
			t.Run(stmt+tc.end, func(t *testing.T) {
				stmts, _, err := splitBothRules(t, stmt+tc.end+last, sqlsplit.Oracle())
				require.NoError(t, err)
				require.Len(t, stmts, 2)
				require.Equal(t, stmt, stmts[0].Text)
				require.Equal(t, last, stmts[1].Text)
			})
		}
	}
}

// TestSplitter_Oracle_LongLine verifies that the time to split a line doesn't grow
// with the square of its length. If it did, this would take many minutes.
func TestSplitter_Oracle_LongLine(t *testing.T) {
	block := "BEGIN\n  " + strings.Repeat("x := 4/2; ", 400_000) + "\nEND;"
	r := &deadlineReader{r: strings.NewReader(block + "\n/\nSELECT 1 FROM dual"), end: time.Now().Add(time.Minute)}
	stmts, _, err := splitRules(r, sqlsplit.Oracle())
	require.NoError(t, err)
	require.Len(t, stmts, 2)
	require.True(t, block == stmts[0].Text)
}

// deadlineReader reads from r, and fails once it's later than end.
type deadlineReader struct {
	r   io.Reader
	end time.Time
}

// Read implements io.Reader.
func (r *deadlineReader) Read(p []byte) (n int, err error) {
	if time.Now().After(r.end) {
		return 0, errors.New("too slow")
	}
	return r.r.Read(p)
}

func TestSplitter_Oracle_LongSpace(t *testing.T) {
	const ahead = 64*1024 - 1 // What the Splitter can look ahead, other than the "/".
	for _, n := range []int{ahead - 1, ahead, ahead + 1, 3 * ahead} {
		// It's a division.
		stmt := "SELECT 4\n/" + strings.Repeat(" ", n) + "2 FROM dual"
		stmts, _, err := splitBothRules(t, stmt+"\n/\n", sqlsplit.Oracle())
		require.NoError(t, err)
		require.Len(t, stmts, 1, n)
		require.True(t, stmt == stmts[0].Text)
	}

	stmts, _, err := splitBothRules(t, "BEGIN NULL; END;\n/"+strings.Repeat(" ", ahead-1)+"\nSELECT 1 FROM dual;",
		sqlsplit.Oracle())
	require.NoError(t, err)
	require.Len(t, stmts, 2)

	// The end of the script ends the line too, but an error doesn't.
	stmts, _, err = splitRules(iotest.TimeoutReader(iotest.OneByteReader(strings.NewReader("/ "))), sqlsplit.Oracle())
	require.ErrorIs(t, err, iotest.ErrTimeout)
	require.Empty(t, stmts)
}

func TestSplitter_Oracle_End(t *testing.T) {
	// The end of the script ends any statement. So does a "/" without a newline.
	for _, stmt := range []string{
		"SELECT 1 FROM dual", "BEGIN\n  NULL;\nEND;", "CREATE TYPE t AS OBJECT (a NUMBER)",
		"CREATE JAVA SOURCE NAMED a AS class A { char c = '\"'; }",
	} {
		for _, end := range []string{"", "\n", "\n/", "\n/ "} {
			stmts, _, err := splitBothRules(t, stmt+end, sqlsplit.Oracle())
			require.NoError(t, err)
			require.Len(t, stmts, 1)
			require.Equal(t, stmt, stmts[0].Text)
		}
	}
}

func TestSplitter_Oracle_Error(t *testing.T) {
	const again = `"/" would run the previous statement again, which is not supported`
	for _, tc := range []struct {
		input     string
		want      string
		wantStmts int
		wantLine  int
	}{
		{"SELECT 1 FROM dual;\n\n/\nSELECT 2 FROM dual;", again, 1, 3},
		{"BEGIN NULL; END;\n/\n-- a\n /", again, 1, 4},
		{"-- a\n/\nSELECT 1 FROM dual;", `"/" without a statement`, 0, 2},
		{"SELECT q'[a]", "unterminated quote", 0, 1},
		{"SELECT q'aa", "unterminated quote", 0, 1},
		{"SELECT nq'", "unterminated quote", 0, 1},
		{"BEGIN\n  x := 'a;\nEND;\n/\n", "unterminated quote", 0, 2},
		{"SELECT 1 /* a", "unterminated comment", 0, 1},
	} {
		t.Run(tc.input, func(t *testing.T) {
			stmts, failed, err := splitBothRules(t, tc.input, sqlsplit.Oracle())
			require.EqualError(t, err, tc.want)
			require.Len(t, stmts, tc.wantStmts)
			require.Equal(t, tc.wantLine, failed.Line)
		})
	}
}

func TestSplitter_Oracle_SQLPlusCommands(t *testing.T) {
	for cmd, want := range map[string]string{
		"SET DEFINE OFF":                  "SET DEFINE",
		"set  echo on;":                   "SET ECHO",
		"SET":                             "SET",
		"REM INSERTING into T":            "REM",
		"rem it's":                        "REM",
		"Remark a":                        "REMARK",
		"PROMPT Creating a table; or two": "PROMPT",
		"PRO":                             "PRO",
		"SPOOL a.log":                     "SPOOL",
		"@a.sql":                          "@",
		"@@a.sql":                         "@",
		"!ls":                             "!",
		"WHENEVER SQLERROR EXIT 1":        "WHENEVER",
		"exec p(1);":                      "EXEC",
		"EXECUTE p":                       "EXECUTE",
		"DEFINE a = 1":                    "DEFINE",
		"SHOW ERRORS":                     "SHOW",
		"sho err":                         "SHO",
		"VAR n NUMBER":                    "VAR",
		"DESC t":                          "DESC",
		"COLUMN a FORMAT a9":              "COLUMN",
		"CONNECT a/b":                     "CONNECT",
		"ACCEPT a":                        "ACCEPT",
		"EXIT":                            "EXIT",
		"quit;":                           "QUIT",
	} {
		t.Run(cmd, func(t *testing.T) {
			stmts, failed, err := splitBothRules(t, "SELECT 1 FROM dual;\n"+cmd+"\nSELECT 2 FROM dual;",
				sqlsplit.Oracle())
			require.EqualError(t, err, `client command "`+want+`" is not supported`)
			require.Len(t, stmts, 1)
			require.Equal(t, 2, failed.Line)
		})
	}

	// Within a statement, they're only words.
	for _, word := range []string{"SET", "REM", "PROMPT", "SHOW", "@", "EXIT"} {
		stmts, _, err := splitBothRules(t, "SELECT\n"+word+" FROM t;", sqlsplit.Oracle())
		require.NoError(t, err)
		require.Len(t, stmts, 1)
	}
}
