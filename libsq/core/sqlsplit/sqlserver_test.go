package sqlsplit_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// batchTexts returns the text of each batch.
func batchTexts(stmts []sqlsplit.Stmt) []string {
	texts := make([]string, len(stmts))
	for i, stmt := range stmts {
		texts[i] = stmt.Text
	}
	return texts
}

// See also TestSplitter_MatchesSQLServer in package sqlserver.
func TestSplitter_SQLServer(t *testing.T) {
	const a, b = "SELECT 1\n", "SELECT 2\n"

	// Each of these ends a batch, as in sqlcmd. But that only knows spaces and tabs,
	// and not the other whitespace of Transact-SQL.
	for _, line := range []string{
		"GO", "go", "  Go  \t", "GO -- it's", "GO--c", "GO --", "GO 1", "GO\t01 ", "GO 1 -- c", "GO 1--c", "\u00a0GO",
		"\v\u3000GO\u00a0", "GO\r",
	} {
		t.Run(line, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, a+line+"\n"+b, sqlsplit.SQLServer())
			require.NoError(t, err)
			require.Equal(t, []string{a + line[:strings.IndexAny(line, "Gg")], b}, batchTexts(stmts))
			require.Equal(t, 3, stmts[1].Line)
			require.Equal(t, 3, stmts[1].TextLine)

			// At the end of the script.
			stmts, _, err = splitBothRules(t, a+strings.TrimSuffix(line, "\r"), sqlsplit.SQLServer())
			require.NoError(t, err)
			require.Len(t, stmts, 1)
		})
	}

	// None of these do.
	for _, line := range []string{
		"SELECT 1 GO", "GOTO a", "GO1", "GO_x", "GO\u00e9", "GO@x", "GO#x", "GO, 5", "GO.x", "[GO]", `"GO"`, "-- GO",
		"x GO 5", "; GO", "'\nGO\n'", "'a''\nGO\n'", "\"\nGO\n\"", "[\nGO\n]", "[a]]\nGO\n]",
		"/*\nGO\n*/", "/* /* */\nGO\n*/", "'a\n' GO", "/*\n*/ a GO",
		// These aren't commands of sqlcmd either.
		"RESET, 5", "ED INT", "QUIT;", "QUIT/* a */", "QUIT - 1", "[QUIT]", "AS QUIT", "ED1", "'\nQUIT\n'", "/*\nQUIT\n*/",
	} {
		t.Run(line, func(t *testing.T) {
			script := a + line + "\n" + b
			stmts, _, err := splitBothRules(t, script, sqlsplit.SQLServer())
			require.NoError(t, err)
			require.Equal(t, []string{script}, batchTexts(stmts))
		})
	}

	for input, want := range map[string]string{
		"SELECT 1\nGO x":                 `invalid GO line: "GO x"`,
		"SELECT 1\nGO;":                  `invalid GO line: "GO;"`,
		"SELECT 1\nGO 1; -- c\n":         `invalid GO line: "GO 1; -- c"`,
		"SELECT 1\nGO /* c */\r\n":       `invalid GO line: "GO /* c */"`,
		"SELECT 1\nGO/*c*/":              `invalid GO line: "GO/*c*/"`,
		"SELECT 1\nGO -1":                `invalid GO line: "GO -1"`,
		"SELECT 1\nGO +2":                `invalid GO line: "GO +2"`,
		"SELECT 1\nGO 2x":                `invalid GO line: "GO 2x"`,
		"SELECT 1\nGO 2 3":               `invalid GO line: "GO 2 3"`,
		"SELECT 1\nGO(1)":                `invalid GO line: "GO(1)"`,
		"SELECT 1\nGO[a]":                `invalid GO line: "GO[a]"`,
		"SELECT 1\ngo 99999999999":       `invalid GO line: "GO 99999999999"`,
		"SELECT 1\nGO SELECT 2":          `invalid GO line: "GO SELECT 2"`,
		"SELECT 1\n:setvar a 1":          `client command ":setvar" is not supported`,
		":r a.sql":                       `client command ":r" is not supported`,
		"SELECT 1\n  :On Error exit":     `client command ":On" is not supported`,
		"SELECT 1\n!!dir":                `client command "!!" is not supported`,
		"SELECT 1\n:!!dir":               `client command ":!!" is not supported`,
		"SELECT 1\nQUIT":                 `client command "QUIT" is not supported`,
		"SELECT 1\n  quit \t\r\nGO":      `client command "quit" is not supported`,
		"SELECT 1\n/* a */ RESET -- b\n": `client command "RESET" is not supported`,
		"ED\nSELECT 1":                   `client command "ED" is not supported`,
		"SELECT 'a":                      "unterminated quote",
		"SELECT 'a\nGO\nSELECT 1":        "unterminated quote",
		"SELECT [a\nGO":                  "unterminated quote",
		"SELECT 1 /* /* */\nGO":          "unterminated comment",
		"SELECT 1 /* a */ -- b\n/*\nGO":  "unterminated comment",
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.SQLServer())
			require.EqualError(t, err, want)
			require.Empty(t, stmts)
		})
	}
}

// TestSplitter_SQLServer_Batches verifies the fields of each batch.
func TestSplitter_SQLServer_Batches(t *testing.T) {
	type stmt = sqlsplit.Stmt

	testCases := []struct {
		name, script string
		want         []stmt // Without the ordinals.
	}{
		{"empty", "", nil},
		{"only_go", "GO\nGO 5\n-- a\nGO\n;;\nGO", nil},
		{"one_batch", "SELECT 1; SELECT 2;", []stmt{{Text: "SELECT 1; SELECT 2;", Verb: "SELECT", Line: 1, TextLine: 1}}},
		{
			"comments_kept", "\n-- a\nCREATE PROC p AS\n  SELECT 1 -- b\nGO\n/* c */\nEXEC p",
			[]stmt{
				{Text: "\n-- a\nCREATE PROC p AS\n  SELECT 1 -- b\n", Verb: "CREATE", Line: 3, TextLine: 1},
				{Text: "/* c */\nEXEC p", Verb: "EXEC", Line: 7, TextLine: 6},
			},
		},
		{
			"skipped", "GO\n-- a\nGO\n\nSELECT 1\nGO\n;\n",
			[]stmt{{Text: "\nSELECT 1\n", Verb: "SELECT", Line: 5, TextLine: 4}},
		},
		{
			"count", "SELECT 1\nGO 3\nSELECT 2\nGO 0\nSELECT 3\n",
			[]stmt{
				{Text: "SELECT 1\n", Verb: "SELECT", Line: 1, TextLine: 1},
				{Text: "SELECT 1\n", Verb: "SELECT", Line: 1, TextLine: 1},
				{Text: "SELECT 1\n", Verb: "SELECT", Line: 1, TextLine: 1},
				{Text: "SELECT 3\n", Verb: "SELECT", Line: 5, TextLine: 5},
			},
		},
		{
			"go_after_comment", "SELECT 1\n/* a */ GO\nSELECT 2\n/* b\n*/ GO",
			[]stmt{
				{Text: "SELECT 1\n/* a */ ", Verb: "SELECT", Line: 1, TextLine: 1},
				{Text: "SELECT 2\n/* b\n*/ ", Verb: "SELECT", Line: 3, TextLine: 3},
			},
		},
		{
			"byte_order_marks", bom + "SELECT 1\r\nGO\r\n" + bom + "SELECT 2",
			[]stmt{
				{Text: "SELECT 1\r\n", Verb: "SELECT", Line: 1, TextLine: 1},
				{Text: "SELECT 2", Verb: "SELECT", Line: 3, TextLine: 3},
			},
		},
		{
			"verbs", ";WITH a AS (SELECT 1 AS b) INSERT INTO t SELECT b FROM a; SELECT 1\nGO\n/* a */ update t SET a = 1",
			[]stmt{
				{
					Text: ";WITH a AS (SELECT 1 AS b) INSERT INTO t SELECT b FROM a; SELECT 1\n", Verb: "INSERT",
					Line: 1, TextLine: 1,
				},
				{Text: "/* a */ update t SET a = 1", Verb: "UPDATE", Line: 3, TextLine: 3},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, tc.script, sqlsplit.SQLServer())
			require.NoError(t, err)
			require.Len(t, stmts, len(tc.want))
			for i, want := range tc.want {
				want.Ordinal = i + 1
				require.Equal(t, want, stmts[i])
			}
		})
	}
}
