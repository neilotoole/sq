package duckdb

import (
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// TestSQLSpaceLen_MatchesDuckDB verifies that sq and DuckDB agree on which
// characters are a space, and so on where a statement starts.
func TestSQLSpaceLen_MatchesDuckDB(t *testing.T) {
	t.Parallel()

	conn, closeConn, err := openParserConn()
	require.NoError(t, err)
	defer closeConn()

	check := func(r rune) {
		s := string(r)
		// This is valid only if r is a space.
		count, _ := conn.countStatements("SELECT 1;" + s + "SELECT 2")
		require.Equal(t, count == 2, sqlSpaceLen(s) == utf8.RuneLen(r), "%U", r)
	}
	for r := rune(1); r <= 0x3100; r++ {
		if r != ';' {
			check(r)
		}
	}
	check('\ufeff')
}
