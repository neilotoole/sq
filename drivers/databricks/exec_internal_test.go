package databricks

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestExecModeFor(t *testing.T) {
	q, e := dialect.ExecModeQuery, dialect.ExecModeExec
	testCases := []struct {
		sql  string
		want dialect.ExecMode
	}{
		{"SELECT 1", q},
		{"select 1", q},
		{"  \n\tSELECT 1", q},
		{"-- c\nSELECT 1", q},
		{"/* c */ SHOW TABLES", q},
		{"/* a */ -- b\n /* c */ select 1", q},
		{"SET x = 1", q},
		{"set ansi_mode = true", q},
		{"DESCRIBE actor", q},
		{"EXPLAIN SELECT 1", q},
		{"OPTIMIZE t", q},
		{"VACUUM t", q},
		{"COPY INTO t FROM 'p'", q},
		{"copy into t from 'p'", q},
		{"RESTORE t TO VERSION AS OF 1", q},
		{"FSCK REPAIR TABLE t DRY RUN", q},
		{"fsck repair table t dry run", q},
		{"VALUES (1), (2)", q},
		{"FROM actor |> WHERE actor_id = 1", q},
		{"TABLE actor", q},
		{"CALL p()", q},
		{"(SELECT 1) UNION (SELECT 2)", q},
		{"WITH a AS (SELECT 1) (SELECT * FROM a)", q},
		{"WITH a AS (SELECT 1) SELECT * FROM a", q},
		{"WITH a AS (SELECT 1), b AS (SELECT 2) SELECT * FROM a, b", q},
		{"WITH RECURSIVE a(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM a WHERE n < 3) SELECT * FROM a", q},
		{"WITH a AS (SELECT ')' AS p) SELECT * FROM a", q},
		{"WITH a AS (SELECT 1 /* ) */) SELECT * FROM a", q},
		{"EXECUTE IMMEDIATE 'SELECT 1'", q},
		{"EXECUTE IMMEDIATE v", q},
		{"EXECUTE IMMEDIATE 'SELECT 1' || ' + 1'", q},
		// Block comments nest.
		{"/* outer /* inner */ text */ SHOW TABLES", q},
		{"/* a /* b */ INSERT INTO t VALUES (1) */ SELECT 1", q},
		{"/* a /* b /* c */ */ INSERT INTO t VALUES (1) */ SELECT 1", q},
		{"WITH a AS (SELECT 1 /* ( /* ) */ ( */) SELECT * FROM a", q},
		// Backslash escapes in an EXECUTE IMMEDIATE literal are decoded.
		{`EXECUTE IMMEDIATE '\nSELECT 1'`, q},
		{`EXECUTE IMMEDIATE '\tSHOW TABLES'`, q},
		{`EXECUTE IMMEDIATE '\r\nSELECT 1'`, q},
		{`EXECUTE IMMEDIATE ' SELECT 1'`, q},
		{`EXECUTE IMMEDIATE '\U00000009SELECT 1'`, q},
		{`EXECUTE IMMEDIATE '\012SELECT 1'`, q},
		{`EXECUTE IMMEDIATE "\nSELECT 1"`, q},
		{`EXECUTE IMMEDIATE 'SELECT \'x\''`, q},
		{`EXECUTE IMMEDIATE '/* a /* b */ INSERT INTO t VALUES (1) */ SELECT 1'`, q},

		// A block returns the rows of its last query.
		{"BEGIN SELECT 1; END", q},
		{"BEGIN ATOMIC INSERT INTO t VALUES (1); SELECT 1; END", q},
		{"BEGIN (SELECT 1); END", q},
		{"BEGIN\u00a0SELECT 1; END", q},
		{"BEGIN work: BEGIN SELECT 1; END; END", q},
		{"BEGIN IF a THEN SELECT 1; END IF; END", q},
		{"BEGIN IF a THEN SET b = 1; ELSE VALUES (1); END IF; END", q},
		{"BEGIN DECLARE EXIT HANDLER FOR NOT FOUND SELECT 1; SET a = 1; END", q},
		{"BEGIN WITH a AS (SELECT 1) SELECT * FROM a; END", q},
		{"BEGIN CALL p(); END", q},
		{"BEGIN EXECUTE IMMEDIATE a; END", q},
		{"SELECT\u00a01", q},
		{"EXECUTE\u00a0IMMEDIATE\u3000'SELECT 1'", q},
		{"EXECUTE IMMEDIATE 'SEL' \"ECT\" -- a\n r' 1'", q},
		// In a raw string, a backslash isn't an escape.
		{`WITH a AS (SELECT r'\' AS b) SELECT * FROM a`, q},
		{`EXECUTE IMMEDIATE R"SELECT '\n'"`, q},
		{`EXECUTE IMMEDIATE r'SELECT 1' || 'a'`, q},
		// What ends a "--" comment.
		{"-- a \\\nINSERT INTO t VALUES (1)\nSELECT 1", q},
		{"-- a\rSELECT 1", q},

		{"BEGIN TRANSACTION", e},
		{"BEGIN ATOMIC INSERT INTO t VALUES (1); END", e},
		{"BEGIN DECLARE a INT; SET a = (SELECT 1); INSERT INTO t SELECT a; DELETE FROM t; END", e},
		{"BEGIN IF a THEN UPDATE t SET a = CASE WHEN b THEN 1 ELSE 2 END; END IF; END", e},
		{"BEGIN WITH a AS (SELECT 1) INSERT INTO t SELECT * FROM a; END", e},
		{"BEGIN EXECUTE IMMEDIATE 'DELETE FROM t'; END", e},
		{"BEGIN CREATE TABLE a AS SELECT 1; END", e},
		{"EXECUTE IMMEDIATE 'INSERT' ' INTO t VALUES (1)'", e},
		{"begin /* a */ work;", e},
		{"BEGIN", e},
		{"COMMIT", e},
		{"DECLARE a INT", e},
		{"USE a", e},
		{`WITH a AS (SELECT r'\' AS b) INSERT INTO t SELECT * FROM a`, e},
		{`EXECUTE IMMEDIATE r'INSERT INTO t VALUES (1)'`, e},
		{"-- a \\\r\nINSERT INTO t VALUES (1)", e},
		{"INSERT INTO t VALUES (1)", e},
		{"insert into t values (1)", e},
		{"UPDATE t SET x = 1", e},
		{"DELETE FROM t", e},
		{"MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE", e},
		{"WITH a AS (SELECT 1) INSERT INTO t SELECT * FROM a", e},
		{"WITH a(x) AS (SELECT 1), b AS (SELECT 2) INSERT INTO t SELECT * FROM a", e},
		{"/* c */ WITH a AS (SELECT 1) -- x\n INSERT INTO t SELECT * FROM a", e},
		{"CREATE TABLE t (x INT)", e},
		{"DROP TABLE t", e},
		{"FSCK REPAIR TABLE t", e},
		{"EXECUTE IMMEDIATE 'INSERT INTO t VALUES (1)'", e},
		{"EXECUTE IMMEDIATE 'EXECUTE IMMEDIATE ''INSERT INTO t VALUES (1)'''", e},
		{"/* outer /* inner */ text */ INSERT INTO t VALUES (1)", e},
		{"/* a /* b */ SELECT 1 */ INSERT INTO t VALUES (1)", e},
		{`EXECUTE IMMEDIATE '\nINSERT INTO t VALUES (1)'`, e},
		{`EXECUTE IMMEDIATE '\nEXECUTE IMMEDIATE \'\nINSERT INTO t VALUES (1)\''`, e},
	}
	for _, tc := range testCases {
		t.Run(tc.sql, func(t *testing.T) {
			got, err := execModeFor(tc.sql)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestExecModeFor_Errors(t *testing.T) {
	for _, sql := range []string{"", "  ", "-- only a comment", "/* only */"} {
		_, err := execModeFor(sql)
		require.Error(t, err, "sql: %q", sql)
	}
}

func TestDialect_ExecModeFor(t *testing.T) {
	got, err := (&driveri{}).Dialect().ExecModeFor("SET x = 1")
	require.NoError(t, err)
	require.Equal(t, dialect.ExecModeQuery, got)
}
