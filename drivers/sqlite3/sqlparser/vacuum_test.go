package sqlparser_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
)

func TestIsVacuumStmt(t *testing.T) {
	for _, input := range []string{
		"VACUUM", "vacuum;", "VaCuUm main",
		"VACUUM INTO 'a;b.db'", "-- lead\n/* comment */ VACUUM; -- tail",
	} {
		t.Run(input, func(t *testing.T) {
			require.True(t, sqlparser.IsVacuumStmt(input))
		})
	}
	for _, input := range []string{
		"", "-- VACUUM", "SELECT 'VACUUM'", "VACUUMED", "VACUUM main extra",
		"EXPLAIN VACUUM", "VACUUM; INSERT INTO t VALUES (1)",
		"INSERT INTO t VALUES (1); VACUUM", "VACUUM; VACUUM",
	} {
		t.Run(input, func(t *testing.T) {
			require.False(t, sqlparser.IsVacuumStmt(input))
		})
	}
}
