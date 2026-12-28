package bigquery

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestExecModeFor(t *testing.T) {
	testCases := []struct {
		sql  string
		want dialect.ExecMode
	}{
		{"UPDATE t SET a = 1 WHERE TRUE", dialect.ExecModeExec},
		{"CREATE TABLE t (a INT64)", dialect.ExecModeExec},
		{"insert into t values (1)", dialect.ExecModeExec},
		{"INSERT INTO t SELECT 1", dialect.ExecModeExec},
		{"MERGE t USING u ON FALSE WHEN NOT MATCHED THEN INSERT ROW", dialect.ExecModeExec},
		{"TRUNCATE TABLE t", dialect.ExecModeExec},
		{"insert: BEGIN SELECT 1; END", dialect.ExecModeQuery},
		{"`update`: LOOP SELECT 1; BREAK; END LOOP", dialect.ExecModeQuery},
		{"SELECT 1", dialect.ExecModeQuery},
		{"select 1", dialect.ExecModeQuery},
		{"WITH x AS (SELECT 1) SELECT * FROM x", dialect.ExecModeQuery},
		{"CALL p()", dialect.ExecModeQuery},
		{"FROM t |> SELECT a", dialect.ExecModeQuery},
		{"(SELECT 1) UNION ALL (SELECT 2)", dialect.ExecModeQuery},
		{"EXECUTE IMMEDIATE 'SELECT 1'", dialect.ExecModeQuery},
		{"GRAPH g MATCH (n) RETURN n.id", dialect.ExecModeQuery},

		// Several statements.
		{"BEGIN TRANSACTION; COMMIT TRANSACTION; SELECT 7", dialect.ExecModeQuery},
		{"INSERT INTO t VALUES (1); INSERT INTO t VALUES (2)", dialect.ExecModeQuery},
		{"DELETE FROM t WHERE a = '\\'';SELECT 1", dialect.ExecModeQuery},
		{"BEGIN SELECT 1; END", dialect.ExecModeQuery},

		// One statement.
		{"UPDATE t SET a = 1 WHERE TRUE;", dialect.ExecModeExec},
		{" ;; UPDATE t SET a = 1 WHERE TRUE ; ; \n", dialect.ExecModeExec},
		{"DROP TABLE t; -- done; SELECT 1", dialect.ExecModeExec},
		{"DROP TABLE t; # done; SELECT 1", dialect.ExecModeExec},
		{"DROP TABLE t; /* done;\n*/", dialect.ExecModeExec},
		{"-- a; b\n# c; d\r/* e; f */ DROP TABLE t", dialect.ExecModeExec},
		{"/* SELECT 1; */ SELECT 1; -- x", dialect.ExecModeQuery},
		{"UPDATE t SET a = 1 WHERE TRUE;\u00a0", dialect.ExecModeExec},
		{"\u2003UPDATE\u00a0t SET a = 1 WHERE TRUE\u3000;\u2028\u0085", dialect.ExecModeExec},
		{"\u00a0SELECT 1", dialect.ExecModeQuery},

		// A semicolon that isn't a separator.
		{"SELECT ';'", dialect.ExecModeQuery},
		{"DELETE FROM t WHERE a = 'x;y'", dialect.ExecModeExec},
		{`DELETE FROM t WHERE a = "x;y"`, dialect.ExecModeExec},
		{`DELETE FROM t WHERE a = 'x\';y'`, dialect.ExecModeExec},
		{`DELETE FROM t WHERE a = "x\";y"`, dialect.ExecModeExec},
		{`DELETE FROM t WHERE a = 'x\\' OR b = ';y'`, dialect.ExecModeExec},
		{"DELETE FROM t WHERE a = '''it's;\n''\\''';'''", dialect.ExecModeExec},
		{`DELETE FROM t WHERE a = """"x";""\""";"""`, dialect.ExecModeExec},
		{`DELETE FROM t WHERE a = r'\';' OR a = rb"\";"`, dialect.ExecModeExec},
		{`DELETE FROM t WHERE a = '' AND b = ';'`, dialect.ExecModeExec},
		{"DELETE FROM `a;b` WHERE TRUE", dialect.ExecModeExec},
		{"DELETE FROM `a\\`;b` WHERE TRUE", dialect.ExecModeExec},
		{"DELETE FROM t /* 'x; */ WHERE a = '/*;' AND b = '*/'", dialect.ExecModeExec},

		// Unterminated, which BigQuery rejects.
		{"DELETE FROM t WHERE a = 'x;", dialect.ExecModeExec},
		{"DELETE FROM t /* ; SELECT 1", dialect.ExecModeExec},
	}
	for _, tc := range testCases {
		t.Run(tc.sql, func(t *testing.T) {
			got, err := execModeFor(tc.sql)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	for _, sql := range []string{"", " \n", "-- x", "# x", "/* x */", ";", "; -- x", "\u00a0"} {
		t.Run("error_"+sql, func(t *testing.T) {
			_, err := execModeFor(sql)
			require.Error(t, err)
		})
	}
}

// TestNeverReturnsRows verifies what "sq sql --insert" refuses before it runs.
func TestNeverReturnsRows(t *testing.T) {
	d := (&driveri{}).Dialect()
	require.True(t, d.NeverReturnsRows("DELETE FROM t WHERE TRUE"))
	require.True(t, d.NeverReturnsRows("CREATE TABLE `p.d.t` (a INT64);"))
	require.False(t, d.NeverReturnsRows("CREATE TEMP TABLE x AS SELECT 1 AS a; SELECT a FROM x"))
	require.False(t, d.NeverReturnsRows("DECLARE n INT64 DEFAULT 2; SELECT n"))
}

func TestUsesParam(t *testing.T) {
	testCases := []struct {
		sql  string
		want bool
	}{
		{"SELECT @sq_dataset", true},
		{"SELECT a=@SQ_Dataset,1", true},
		{"SELECT @sq_dataset\u00a0AS a", true},
		{"SELECT @`sq_dataset`", true},
		{"SELECT @`SQ_Dataset`AS a", true},
		{"SELECT @`sq_datasets`", false},
		{"SELECT @@`sq_dataset`", false},
		{"SELECT '@`sq_dataset`'", false},
		{"SELECT @sq_datasets", false},
		{"SELECT @sq_dataset2, sq_dataset", false},
		{"SELECT @@sq_dataset", false},
		{"SELECT '@sq_dataset', \"@sq_dataset\", `@sq_dataset`", false},
		{"SELECT 1 -- @sq_dataset", false},
		{"SELECT 1 /* @sq_dataset */", false},
		{"SELECT 1 # x\n, @sq_dataset", true},
	}
	for _, tc := range testCases {
		t.Run(tc.sql, func(t *testing.T) {
			require.Equal(t, tc.want, usesParam(tc.sql, paramDataset))
		})
	}
}
