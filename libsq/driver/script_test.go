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

// scriptDriver is a SQL driver that can run scripts.
type scriptDriver struct {
	driver.SQLDriver
	rules *sqlsplit.Rules
}

// ScriptSupport implements driver.Scripter.
func (d scriptDriver) ScriptSupport() driver.ScriptSupport {
	return driver.ScriptSupport{Rules: d.rules}
}

// detectorDriver is a driver.QueryWriteDetector, for which only "write" may write.
type detectorDriver struct {
	scriptDriver
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (detectorDriver) QueryMayWrite(query string, started bool) bool {
	return started && query == "write"
}

func TestMayWrite(t *testing.T) {
	sqlite, duck, oracle, dbx := sqlsplit.SQLite(), sqlsplit.DuckDB(), sqlsplit.Oracle(), sqlsplit.Databricks()
	for _, tc := range []struct {
		rules *sqlsplit.Rules
		query string
		want  bool
	}{
		{sqlite, "", false},
		{sqlite, "-- a", false},
		{sqlite, "SELECT 1", false},
		{sqlite, "/* DELETE */ SELECT 'INSERT', \"update\", replace(a, 'b', 'c') FROM t;", false},
		{sqlite, "VALUES (1)", false},
		{sqlite, "WITH x AS (SELECT 1 AS a) SELECT a FROM x", false},
		{sqlite, "SELECT 1; SELECT 2", false},
		{sqlite, "EXPLAIN DELETE FROM t", false},
		{sqlite, "PRAGMA table_info(t)", false},
		{sqlite, "PRAGMA journal_mode = WAL", true},
		{sqlite, "INSERT INTO t VALUES (1) RETURNING a", true},
		{sqlite, "WITH x AS (SELECT 1 AS a) INSERT INTO t SELECT a FROM x RETURNING a", true},
		{sqlite, "SELECT 1; DELETE FROM t RETURNING a", true},
		{sqlite, "SELECT 1; SELECT 2 /* open", true},
		{duck, "FROM t", false},
		{duck, "(SELECT 1)", false},
		{duck, "SELECT * REPLACE (1 AS a) FROM t", false},
		{duck, "SUMMARIZE t", false},
		{duck, "EXPLAIN ANALYZE INSERT INTO t VALUES (1)", true},
		{duck, "CALL f()", true},
		{duck, "EXECUTE p", true},
		{duck, "COPY t TO 'a.csv' (RETURN_FILES)", true},
		{oracle, "WITH x AS (SELECT 1 AS a FROM dual) SELECT a FROM x", false},
		{oracle, "BEGIN p; END;", true},
		{oracle, "DECLARE a INT; BEGIN p(a); END;", true},
		{oracle, "<<a>> BEGIN p; END;", true},
		{dbx, "SHOW TABLES", false},
		{dbx, "DESCRIBE t", false},
		{dbx, "SET a", false},
		{dbx, "MERGE INTO t USING u ON t.a = u.a WHEN MATCHED THEN DELETE", true},
		{dbx, "OPTIMIZE t", true},
		// Only the verb is read, so the open quote doesn't matter.
		{duck, "; /* a */ INSERT INTO t VALUES ('", true},
		{oracle, "/\nBEGIN p; END;\n/", true},
	} {
		require.Equal(t, tc.want, driver.MayWrite(scriptDriver{rules: tc.rules}, tc.query), tc.query)
	}

	// The driver's own answer takes precedence.
	d := detectorDriver{scriptDriver{rules: sqlite}}
	require.True(t, driver.MayWrite(d, "write"))
	require.False(t, driver.MayWrite(d, "DELETE FROM t"))

	require.True(t, driver.MayWrite(struct{ driver.SQLDriver }{}, "SELECT 1"), "it can't be split")
}
