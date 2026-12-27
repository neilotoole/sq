package driver_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestDefaultStmtClass(t *testing.T) {
	var (
		exec      = driver.StmtClass{}
		query     = driver.StmtClass{Query: true}
		changes   = driver.StmtClass{ChangesRows: true}
		returning = driver.StmtClass{Query: true, ChangesRows: true}
	)
	for stmt, want := range map[string]driver.StmtClass{
		"CREATE TABLE t AS SELECT 1":           exec,
		"BEGIN":                                exec,
		"SET x = 1":                            exec,
		"nope":                                 exec,
		"SELECT 1":                             query,
		"(SELECT 1)":                           query,
		"values (1)":                           query,
		"EXPLAIN DELETE FROM t":                query,
		"PRAGMA x = 1":                         query,
		"CALL p()":                             query,
		"EXECUTE p":                            query,
		"WITH x AS (SELECT 1) SELECT * FROM x": query,
		"insert into t values (1)":             changes,
		"INSERT INTO t VALUES ('RETURNING')":   changes,
		"MERGE INTO t USING u ON a = b WHEN MATCHED THEN DELETE": changes,
		"TRUNCATE t":                                                   changes,
		"WITH x AS (SELECT 1) DELETE FROM t":                           changes,
		"DELETE FROM t RETURNING a":                                    returning,
		"WITH x AS (SELECT 1) UPDATE t SET a = 1 RETURNING a":          returning,
		"WITH x AS (DELETE FROM t RETURNING a) SELECT a FROM x":        query,
		"WITH x AS (DELETE FROM t RETURNING a) INSERT INTO t SELECT 1": changes,
		"WITH x AS (SELECT 1) (SELECT * FROM x) LIMIT 1":               query,
		"WITH x AS (SELECT 1) nope":                                    query,
	} {
		s, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.Postgres()).Next()
		require.NoError(t, err, stmt)
		require.Equal(t, want, driver.DefaultStmtClass(s, dialect.DefaultExecModeFor), stmt)
	}
}

func TestQueryMayChangeRows(t *testing.T) {
	for stmt, want := range map[string]bool{
		"WITH x AS (DELETE FROM t RETURNING a) SELECT a FROM x":         true,
		"(WITH x AS (INSERT INTO t VALUES (1)) SELECT 1)":               true,
		"EXPLAIN (ANALYZE) MERGE INTO t USING u ON true":                true,
		"EXPLAIN ANALYZE EXECUTE p":                                     true,
		"execute p(1)":                                                  true,
		"SELECT 1":                                                      false,
		"CALL p('x', \"update\")":                                       false,
		"CALL p(update)":                                                false,
		"WITH x AS (SELECT 'DELETE' AS a) SELECT a FROM x -- or UPDATE": false,
	} {
		rules := sqlsplit.Postgres()
		s, err := sqlsplit.New(strings.NewReader(stmt), rules).Next()
		require.NoError(t, err, stmt)
		got, err := driver.QueryMayChangeRows(s, rules)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
}
