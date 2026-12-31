package clickhouse

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestScript_Classify(t *testing.T) {
	for stmt, want := range map[string]driver.StmtClass{
		"SELECT 1":                                           {Query: true},
		"FROM t SELECT a":                                    {Query: true},
		"(SELECT 1)":                                         {Query: true},
		"WITH 1 AS x SELECT x":                               {Query: true},
		"SELECT into, outfile FROM t":                        {Query: true},
		"WITH 1 AS update SELECT update":                     {Query: true},
		"WITH a AS (SELECT 1) (SELECT * FROM a)":             {Query: true},
		"EXECUTE AS bob SELECT 1":                            {Query: true},
		"EXECUTE AS bob":                                     {},
		"EXPLAIN SELECT 1":                                   {Query: true},
		"SHOW TABLES":                                        {Query: true},
		"DESC t":                                             {Query: true},
		"EXISTS TABLE t":                                     {Query: true},
		"CHECK TABLE t":                                      {Query: true},
		"BACKUP TABLE t TO Null":                             {Query: true},
		"RESTORE TABLE t FROM Disk('a')":                     {Query: true},
		"KILL QUERY WHERE 1":                                 {},
		"OPTIMIZE TABLE t":                                   {},
		"ALTER TABLE t DELETE WHERE 1":                       {},
		"SET a = 1":                                          {},
		"SYSTEM FLUSH LOGS":                                  {},
		"INSERT INTO t VALUES (1)":                           {ChangesRows: true},
		"INSERT INTO t SELECT returning FROM t":              {ChangesRows: true},
		"WITH 1 AS x INSERT INTO t SELECT x":                 {ChangesRows: true},
		"INSERT INTO t RETURNING (SELECT 1) VALUES (1)":      {Query: true, ChangesRows: true},
		"INSERT INTO t FORMAT CSV 1,\"SELECT 1 INTO OUTFILE": {ChangesRows: true},
		"SELECT into outfile FROM (SELECT 1 AS into)":        {Query: true},
		"WITH 1 AS into SELECT into outfile":                 {Query: true},
		"EXPLAIN AST INSERT INTO outfile SELECT 1":           {Query: true},
		"EXPLAIN AST SELECT 1 INTO OUTFILE 'a.csv'":          {Query: true}, // It doesn't run the query.
	} {
		s, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.ClickHouse()).Next()
		require.NoError(t, err, stmt)
		got, err := (&script{}).classify(s)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}

	for _, stmt := range []string{
		"SELECT 1 INTO /* a */ outfile 'a.csv'",
		"SELECT 1 INTO OUTFILE $$a.csv$$ TRUNCATE",
		"SELECT 1 INTO OUTFILE ‘a.csv’",
		"SHOW TABLES INTO OUTFILE 'a.csv'",
	} {
		s, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.ClickHouse()).Next()
		require.NoError(t, err, stmt)
		_, err = (&script{}).classify(s)
		require.EqualError(t, err, "INTO OUTFILE is not supported", stmt)
		require.True(t, sqlsplit.IsClientDataError(err), stmt)
	}
}

func TestExecModeFor(t *testing.T) {
	for stmt, want := range map[string]dialect.ExecMode{
		"SELECT 1":                    dialect.ExecModeQuery,
		"// a\n# b\n(SELECT 1); -- c": dialect.ExecModeQuery,
		"check table t":               dialect.ExecModeQuery,
		"WITH a -> replace(a, 'b', 'c') AS d SELECT d('b')": dialect.ExecModeQuery,
		"EXECUTE AS bob SELECT 1":                           dialect.ExecModeQuery,
		"WITH 1 AS values INSERT INTO t SELECT values":      dialect.ExecModeExec,
		"EXISTS t":                               dialect.ExecModeQuery,
		"SELECT 1; SELECT 2":                     dialect.ExecModeQuery,
		"SELECT 'a":                              dialect.ExecModeQuery,
		"WITH 1 AS x INSERT INTO t SELECT x":     dialect.ExecModeExec,
		"INSERT INTO t FORMAT CSV 1,2":           dialect.ExecModeExec,
		"INSERT INTO t FROM INFILE 'a'":          dialect.ExecModeExec,
		"INSERT INTO t VALUES ('CHECK TABLE a')": dialect.ExecModeExec,
		"DROP TABLE t":                           dialect.ExecModeExec,
	} {
		got, err := execModeFor(stmt)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}

	for _, stmt := range []string{"", "-- a", ";"} {
		_, err := execModeFor(stmt)
		require.Error(t, err, stmt)
	}
}
