package postgres

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestClassifyStmt_SelectInto verifies that a SELECT is a query unless it creates a table.
func TestClassifyStmt_SelectInto(t *testing.T) {
	for text, isQuery := range map[string]bool{
		"SELECT a INTO t FROM u":                       false,
		"select into temp t from u":                    false,
		"SELECT t.a AS into, 1 INTO t FROM u":          false,
		"SELECT 1 AS into":                             true,
		"SELECT t.into FROM t":                         true,
		`SELECT "into" FROM t`:                         true,
		"SELECT 'into' /* into */":                     true,
		"WITH q AS (INSERT INTO t VALUES (1)) TABLE q": true,
		"SELECT xmlelement(name into, 'x')":            true,
		"SELECT xmlpi(name into) INTO t":               false,
	} {
		stmt, err := sqlsplit.New(strings.NewReader(text), sqlsplit.Postgres()).Next()
		require.NoError(t, err)
		got, err := classifyStmt(stmt)
		require.NoError(t, err)
		require.Equal(t, driver.StmtClass{Query: isQuery, ChangesRows: !isQuery}, got, text)
	}
}
