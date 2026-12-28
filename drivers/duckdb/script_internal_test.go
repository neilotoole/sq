package duckdb

import (
	"errors"
	"io"
	rand "math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// TestSplitter_MatchesDuckDB splits scripts made of random pieces, and verifies
// that DuckDB finds as many statements in each.
func TestSplitter_MatchesDuckDB(t *testing.T) {
	t.Parallel()

	conn, closeConn, err := openParserConn()
	require.NoError(t, err)
	defer closeConn()

	// Any of the noise can make the script invalid, or put what follows it in
	// quotes or in a comment. The rest is always valid.
	noise := []string{
		"$", "$$", "$x$", "'", "E'", `\`, `\'`, `"`, "`", "[", "]", "(", ")", "--", "/*", "*/", "/", "*",
		";", "e", "\r", "\n",
	}
	values := []string{
		"1", "'a;b'", `'a\'`, "';'';'", `E'a\';'`, `e'\\'`, `E';''\';'`, "$$a;b$$", "$x$a;$$;$x$",
		"$$'$$", `"a;b"`, `"a"";"`, "`;`", "'--'", "'/*'", "$$*/$$", "$$--$$", "[1, 2][1]", "(1)",
	}
	gaps := []string{
		" ", "\n", "\r", "\v", " -- a;\n", " -- ';\r", "/* a; /* b */ ; */", "/* ' */", "/*/ ; */",
		"/**/", " -- $$\n",
	}
	ends := []string{
		";", ";", ";", ";;", " ; ;", "; -- a;\n", ";/* ; */;",
	}
	rnd := rand.New(rand.NewPCG(430, 1))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }
	randomScript := func() string {
		var sb strings.Builder
		for range 1 + rnd.IntN(4) {
			sb.WriteString(pick(gaps) + "SELECT" + pick(gaps) + pick(values))
			for range rnd.IntN(3) {
				if rnd.IntN(4) == 0 {
					sb.WriteString(pick(noise))
				}
				sb.WriteString(pick(gaps) + "," + pick(gaps) + pick(values))
			}
			sb.WriteString(pick(gaps) + pick(ends))
		}
		return sb.String()
	}
	var valid, multi int
	for range 2_000 {
		script := randomScript()
		want, _ := conn.countStatements(script)
		if want == 0 {
			continue // Invalid.
		}
		valid++
		if want > 1 {
			multi++
		}

		got := countSplit(t, conn, script)
		require.Equal(t, want, got, "%q", script)
	}

	// The random scripts have no Unicode spaces. DuckDB replaces those first, with
	// simpler rules for quotes, so that it can take one for part of a name, as in
	// "SELECT E'\\'$$e'\u00a0$$".
	for script, want := range map[string]int{
		"SELECT\u00a0E'a\\';b';SELECT 2":            2,
		"SELECT\u2003$$a;b$$;\ufeffSELECT\u30002;":  2,
		"SELECT '\u00a0;' -- a;\u00a0b;\n;SELECT 2": 2,
	} {
		count, _ := conn.countStatements(script)
		require.Equal(t, want, count, "%q", script)
		require.Equal(t, want, countSplit(t, conn, script), "%q", script)
	}
	t.Logf("%d valid scripts, %d with several statements", valid, multi)
	require.Greater(t, valid, 800)
	require.Greater(t, multi, 400)
}

// countSplit returns the number of statements that sqlsplit finds in script. It
// fails the test if DuckDB doesn't accept each one as a single statement.
func countSplit(t *testing.T, conn *parserConn, script string) int {
	t.Helper()
	sp := sqlsplit.New(strings.NewReader(script), sqlsplit.DuckDB())
	for n := 0; ; n++ {
		stmt, err := sp.Next()
		if errors.Is(err, io.EOF) {
			return n
		}
		require.NoError(t, err, "%q", script)
		count, _ := conn.countStatements(stmt.Text)
		require.Equal(t, 1, count, "%q in %q", stmt.Text, script)
	}
}

func TestExecModeFor(t *testing.T) {
	t.Parallel()
	for stmt, want := range map[string]dialect.ExecMode{
		"SELECT 1":                                  dialect.ExecModeQuery,
		"; /* a /* b */ c */ (SELECT 1)":            dialect.ExecModeQuery,
		"((SELECT 1) UNION SELECT 2)":               dialect.ExecModeQuery,
		"FROM t":                                    dialect.ExecModeQuery,
		"summarize t":                               dialect.ExecModeQuery,
		"PIVOT t ON a USING sum(b)":                 dialect.ExecModeQuery,
		"WITH x AS (SELECT 1) SELECT * FROM x":      dialect.ExecModeQuery,
		"WITH x AS (SELECT 1) INSERT INTO t FROM x": dialect.ExecModeExec,
		"INSERT INTO t SELECT 1":                    dialect.ExecModeExec,
		"CREATE TABLE t AS SELECT 1":                dialect.ExecModeExec,
		"COPY (SELECT 1) TO 'x.csv'":                dialect.ExecModeExec,
	} {
		got, err := execModeFor(stmt)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
	for _, stmt := range []string{"", " ", "-- a", ";"} {
		_, err := execModeFor(stmt)
		require.Error(t, err, stmt)
	}
}
