package rqlite_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/rqlite"
)

// TestContainsDML checks the statement scan that decides whether the
// server's rows-affected count is reported, or replaced with zero (gh1661).
func TestContainsDML(t *testing.T) {
	testCases := []struct {
		name string
		sql  string
		want bool
	}{
		// A single DML statement.
		{"insert", `INSERT INTO t VALUES (1), (2), (3)`, true},
		{"insert or replace", `INSERT OR REPLACE INTO t VALUES (1)`, true},
		{"replace", `REPLACE INTO t VALUES (1)`, true},
		{"update", `UPDATE t SET n = 1`, true},
		{"delete", `DELETE FROM t`, true},
		{"lowercase", `delete from t`, true},
		{"mixed case", `InSeRt INTO t VALUES (1)`, true},
		{"leading whitespace", "\n\t  UPDATE t SET n = 1", true},
		{"leading line comment", "-- why not\nDELETE FROM t", true},
		{"leading block comment", "/* why not */ DELETE FROM t", true},
		{"trailing semicolon", `DELETE FROM t;`, true},
		{"with insert", `WITH v(n) AS (VALUES (8), (9)) INSERT INTO t SELECT n FROM v`, true},
		{
			"with recursive delete",
			`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5) DELETE FROM t WHERE n IN c`,
			true,
		},
		{"with update", `WITH v(n) AS (SELECT 1) UPDATE t SET n = 0 WHERE n IN (SELECT n FROM v)`, true},
		{"with replace", `WITH v(n) AS (SELECT 1) REPLACE INTO t SELECT n FROM v`, true},
		{"with not materialized cte then update", `WITH a AS NOT MATERIALIZED (SELECT 1) UPDATE t SET n = 1`, true},
		{"with two ctes then insert", `WITH a AS (SELECT 1), b AS (SELECT 2) INSERT INTO t SELECT * FROM a`, true},
		{"with materialized cte then delete", `WITH a AS MATERIALIZED (SELECT 1) DELETE FROM t`, true},
		{
			"with nested with then insert",
			`WITH a AS (WITH b AS (SELECT 1) SELECT * FROM b) INSERT INTO t SELECT * FROM a`,
			true,
		},
		{"upsert", `INSERT INTO t VALUES (1) ON CONFLICT (n) DO UPDATE SET n = excluded.n`, true},
		{"returning", `DELETE FROM t WHERE n > 1 RETURNING n`, true},
		{"leading byte order mark", "\uFEFFINSERT INTO t VALUES (1)", true},
		{"crlf after line comment", "-- why not\r\nDELETE FROM t", true},

		// A single statement that isn't DML.
		{"create table", `CREATE TABLE t (n INTEGER)`, false},
		{"create table as select", `CREATE TABLE t2 AS SELECT * FROM t`, false},
		{"create index", `CREATE INDEX idx ON t (n)`, false},
		{"create view", `CREATE VIEW v AS SELECT 1`, false},
		{"create virtual table", `CREATE VIRTUAL TABLE ft USING fts5(body)`, false},
		{"drop table", `DROP TABLE t`, false},
		{"alter table", `ALTER TABLE t ADD COLUMN c TEXT`, false},
		{"pragma", `PRAGMA foreign_keys = ON`, false},
		{"vacuum", `VACUUM`, false},
		{"analyze", `ANALYZE`, false},
		{"reindex", `REINDEX t`, false},
		{"attach", `ATTACH DATABASE 'x.db' AS x`, false},
		{"begin", `BEGIN`, false},
		{"commit", `COMMIT`, false},
		{"savepoint", `SAVEPOINT s1`, false},
		{"release", `RELEASE s1`, false},
		{"select", `SELECT * FROM t`, false},
		{"with select", `WITH cte AS (SELECT 1) SELECT * FROM cte`, false},
		{"with select calling replace", `WITH x AS (SELECT 'a' AS s) SELECT replace(s, 'a', 'b') FROM x`, false},
		{"with cte calling replace", `WITH x AS (SELECT replace('a', 'a', 'b') AS s) SELECT s FROM x`, false},
		{"select calling replace", `SELECT replace('a', 'a', 'b')`, false},
		{"with values", `WITH x AS (SELECT 1) VALUES (1)`, false},
		{"with cte named replace", `WITH replace AS (SELECT 1 AS x) SELECT * FROM replace`, false},
		{
			"with recursive cte named replace",
			`WITH RECURSIVE replace(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM replace WHERE x < 3) SELECT x FROM replace`,
			false,
		},
		{"with second cte named replace", `WITH a AS (SELECT 1), replace AS (SELECT 2) SELECT * FROM replace`, false},
		{"explain insert", `EXPLAIN INSERT INTO t VALUES (1)`, false},
		{"explain query plan delete", `EXPLAIN QUERY PLAN DELETE FROM t`, false},
		{"explain with insert", `EXPLAIN WITH v(n) AS (SELECT 1) INSERT INTO t SELECT n FROM v`, false},
		{
			"explain create trigger",
			`EXPLAIN CREATE TRIGGER trg AFTER INSERT ON a BEGIN SELECT 1; INSERT INTO c VALUES (1); END`,
			false,
		},
		{
			"explain query plan create trigger",
			`EXPLAIN QUERY PLAN CREATE TRIGGER trg AFTER INSERT ON a BEGIN SELECT 1; DELETE FROM c; END`,
			false,
		},
		{"semicolon in virtual table arguments", `CREATE VIRTUAL TABLE b USING rtree(id, lo; INSERT, hi)`, false},
		{"identifier starting with a dml keyword", `CREATE TABLE insert_log (n INTEGER)`, false},
		{"dml keyword followed by digit", `CREATE TABLE delete1 (n INTEGER)`, false},

		// DML keywords that aren't statement keywords.
		{"insert in string literal", `SELECT 'x; INSERT INTO t VALUES (1)'`, false},
		{"escaped quote in string literal", `SELECT 'it''s; DELETE FROM t'`, false},
		{"insert in double-quoted identifier", `SELECT "a; insert" FROM t`, false},
		{"delete in backtick identifier", "SELECT `a; delete` FROM t", false},
		{"update in bracket identifier", `SELECT [a; update] FROM t`, false},
		{"insert in line comment", "-- INSERT INTO t VALUES (1);\nVACUUM", false},
		{"insert in block comment", "/* ; INSERT INTO t VALUES (1) */ ANALYZE", false},
		{"delete in trailing comment", "CREATE TABLE t (n INTEGER); -- DELETE FROM t", false},

		// Triggers: the statements in a trigger body belong to the CREATE
		// TRIGGER statement, which isn't DML.
		{"create trigger", `CREATE TRIGGER trg AFTER INSERT ON a BEGIN INSERT INTO c VALUES (new.n); END`, false},
		{
			"create trigger with semicolon",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN INSERT INTO c VALUES (new.n); END;`,
			false,
		},
		{
			"create temp trigger",
			`CREATE TEMP TRIGGER trg AFTER INSERT ON a BEGIN DELETE FROM c; UPDATE d SET n = 1; END`,
			false,
		},
		{
			"create temporary trigger if not exists",
			`CREATE TEMPORARY TRIGGER IF NOT EXISTS trg AFTER INSERT ON a BEGIN DELETE FROM c; END`,
			false,
		},
		{
			"create trigger with case",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN ` +
				`UPDATE a SET n = CASE WHEN new.n > 1 THEN 1 ELSE 0 END; INSERT INTO c VALUES (1); END`,
			false,
		},
		{
			"create trigger with nested case",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN ` +
				`UPDATE a SET n = CASE WHEN new.n > 1 THEN CASE new.n WHEN 2 THEN 2 END END; ` +
				`INSERT INTO c VALUES (1); END`,
			false,
		},
		{
			"create trigger with end column before semicolon",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN ` +
				`UPDATE b SET start = new.n WHERE start = end; INSERT INTO c VALUES (1); END`,
			false,
		},
		{
			"create trigger with qualified end column",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN DELETE FROM b WHERE n = new.end; INSERT INTO c VALUES (1); END`,
			false,
		},
		{
			"create trigger with case on end column",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN ` +
				`UPDATE b SET n = CASE end WHEN 1 THEN 2 END; INSERT INTO c VALUES (1); END`,
			false,
		},
		{
			"create trigger with comment before end",
			"CREATE TRIGGER trg AFTER INSERT ON a BEGIN DELETE FROM b; -- done\nEND; VACUUM",
			false,
		},
		{
			"create trigger with end column then insert",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN DELETE FROM b WHERE n = new.end; END; INSERT INTO a VALUES (1)`,
			true,
		},
		{
			"create trigger then insert",
			`CREATE TRIGGER trg AFTER INSERT ON a BEGIN INSERT INTO c VALUES (new.n); END; INSERT INTO a VALUES (1)`,
			true,
		},

		// Several statements.
		{
			"explain create temp trigger then insert",
			`EXPLAIN CREATE TEMP TRIGGER trg AFTER INSERT ON a BEGIN SELECT 1; DELETE FROM c; END; INSERT INTO a VALUES (1)`,
			true,
		},
		{
			"semicolon in virtual table arguments then delete",
			`CREATE VIRTUAL TABLE b USING rtree(id, lo; INSERT, hi); DELETE FROM b`,
			true,
		},
		{"create then insert", `CREATE TABLE b (n INTEGER); INSERT INTO b VALUES (1), (2), (3)`, true},
		{"drop then delete", `DROP TABLE b; DELETE FROM a WHERE n > 4`, true},
		{"pragma then delete", `PRAGMA foreign_keys = OFF; DELETE FROM t`, true},
		{"insert then create", `INSERT INTO a VALUES (7); CREATE TABLE c (n INTEGER)`, true},
		{"string with semicolon then insert", `SELECT ';'; INSERT INTO t VALUES (1)`, true},
		{"byte order mark after semicolon", "VACUUM;\uFEFFDELETE FROM t", true},
		{"two ddl statements", `CREATE TABLE e (n INTEGER); CREATE TABLE f (n INTEGER)`, false},
		{"ddl with semicolons only", `;; CREATE TABLE e (n INTEGER) ;;`, false},

		// Unicode whitespace outside a quoted name. SQLite reads it as part of
		// a word, so these fail in SQLite. But rqlite's SQLite driver
		// (go-sqlite3) trims it from the start of each statement after the
		// first. And before v10.10.0, rqlite rewrites a write that calls
		// random(), and its parser treats it as whitespace (before v10.6.0,
		// also inside a word). So each of these runs on some version of rqlite.
		{"no-break space at start", "\u00a0INSERT INTO t VALUES (random())", true},
		{"no-break space after line comment", "VACUUM; -- c\n\u00a0INSERT INTO t VALUES (random())", true},
		{"ideographic space after block comment", "SELECT 1;/**/\u3000DELETE FROM t WHERE n < random()", true},
		{"no-break space after with clause", "WITH c AS (SELECT 1)\u00a0INSERT INTO t SELECT random() FROM c", true},
		{
			"no-break space before trigger end",
			"CREATE TRIGGER trg AFTER INSERT ON a BEGIN DELETE FROM b; /*c*/\u00a0END; INSERT INTO a VALUES (random())",
			true,
		},
		{"no-break space between keywords", "INSERT\u00a0INTO t VALUES (random())", true},
		{"no-break space after keyword", "UPDATE\u00a0t SET n = random()", true},
		{"no-break space in with clause", "WITH c AS (SELECT 1) INSERT\u00a0INTO t SELECT random() FROM c", true},
		{"no-break space after semicolon", "REINDEX t;\u00a0INSERT INTO t VALUES (1)", true},
		{"newline and ideographic space after semicolon", "VACUUM;\n\u3000DELETE FROM t", true},
		// go-sqlite3 trims the no-break space, and SQLite skips the byte order
		// mark at the start of the statement.
		{"no-break space and byte order mark after semicolon", "REINDEX;\u00a0\uFEFFINSERT INTO t VALUES (1)", true},
		{
			"no-break space and two byte order marks after semicolon",
			"REINDEX;\u00a0\uFEFF\uFEFFINSERT INTO t VALUES (1)",
			true,
		},
		{
			"no-break space and byte order mark before create trigger",
			"REINDEX;\u00a0\uFEFFCREATE TRIGGER trg AFTER INSERT ON t BEGIN SELECT 1; INSERT INTO u VALUES (1); END",
			false,
		},
		// Valid in SQLite: the table name is t, a no-break space, and $p. The
		// whitespace mustn't change where SQLite's tokens start and end.
		{
			"no-break space before dollar in name",
			"CREATE TABLE t\u00a0$p(\")\"); INSERT INTO t\u00a0$p VALUES (1)",
			true,
		},
		{
			"name starting with no-break space and dollar",
			"CREATE TABLE \u00a0$p(\")\"); INSERT INTO \"\u00a0$p\" VALUES (1)",
			true,
		},

		// Degenerate input.
		{"empty", ``, false},
		{"whitespace only", "  \n\t ", false},
		{"comment only", "-- hi\n", false},
		{"unterminated line comment", `-- INSERT INTO t VALUES (1)`, false},
		{"unterminated block comment", `/* INSERT INTO t VALUES (1)`, false},
		{"unterminated string", `SELECT 'x; INSERT INTO t VALUES (1)`, false},

		// Bind parameters. SQLite reads a Tcl-style parameter's parenthesized
		// suffix, up to ")" or whitespace, as part of its name.
		{"bind parameters", `INSERT INTO t VALUES (:n, @m, #k, $a, $a::b, ?1, ?)`, true},
		{"dollar inside identifier", `CREATE TABLE a$b (n INTEGER); INSERT INTO a$b VALUES (1)`, true},
		{"comment in tcl parameter", `WITH c(n) AS (VALUES ($p(--x))) INSERT INTO t SELECT n FROM c`, true},
		{"semicolon in tcl parameter", `CREATE TABLE b (n INTEGER); SELECT $p(x;UPDATE)`, false},
		{
			"tcl parameter ends at first closing parenthesis",
			`WITH c(v) AS (VALUES ($key(a(b))) UPDATE t SET n = (SELECT v FROM c)`,
			true,
		},
		{"quote in tcl parameter", `SELECT $p(it's); INSERT INTO t VALUES (1)`, true},
		{"tcl parameter after double colon", `SELECT $a::b(x;DELETE)`, false},

		// SQLite stops reading the text at a NUL byte.
		{"insert after nul", "CREATE TABLE b (n INTEGER);\x00INSERT INTO t VALUES (3)", false},
		{"insert before nul", "INSERT INTO t VALUES (3);\x00", true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, rqlite.ContainsDML(tc.sql), "sql: %q", tc.sql)
		})
	}
}

// TestSQLTokens checks the tokens the DML scan reads, for input where they
// don't change the scan's result. The cases "tcl parameter ends at
// whitespace" and "tcl suffix needs a name" are invalid in SQLite; they
// check that the scan reads them as SQLite's tokenizer does.
func TestSQLTokens(t *testing.T) {
	testCases := []struct {
		name string
		sql  string
		want []string
	}{
		{"words and punctuation", "insert INTO t(a, b);", []string{"INSERT", "INTO", "T", "(", "A", ",", "B", ")", ";"}},
		{"dollar inside identifier", `a$b`, []string{"A$B"}},
		{"bind parameters", `:n @m #k $a ? ?12`, nil},
		{"numbered parameter before word", `?1END`, []string{"END"}},
		{"tcl parameter in parentheses", `($p(x))`, []string{"(", ")"}},
		{"tcl parameter after double colon", `$a::(x)`, nil},
		{"tcl parameter ends at whitespace", `$p(a b)`, []string{"B", ")"}},
		{"tcl suffix needs a name", `$(x)`, []string{"(", "X", ")"}},
		{"unicode whitespace inside word", "insert\u00a0into\u3000t", []string{"INSERT", "INTO", "T"}},
		{"other non-ascii inside word", "caf\u00e9\u00a0x", []string{"CAF\u00c9", "X"}},
		{"dollar after unicode whitespace in word", "t\u00a0$p(x)", []string{"T", "$P", "(", "X", ")"}},
		{"dollar after unicode whitespace at start", "\u00a0$p(x)", []string{"$P", "(", "X", ")"}},
		{"unicode whitespace only", "\u00a0\u3000", nil},
		{"byte order mark after unicode whitespace", "a\u00a0\uFEFFb\u00a0\uFEFF", []string{"A", "B"}},
		{"byte order marks after unicode whitespace", "a\u00a0\uFEFF\uFEFFb", []string{"A", "B"}},
		{"stops at nul", "a\x00b", []string{"A"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, rqlite.SQLTokens(tc.sql), "sql: %q", tc.sql)
		})
	}
}

// fakeResult is a driver.Result with fixed values, for testing noRowsResult
// without a server.
type fakeResult struct {
	lastInsertID int64
	rowsAffected int64
}

func (r fakeResult) LastInsertId() (int64, error) { return r.lastInsertID, nil }

func (r fakeResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// TestNoRowsResult verifies that noRowsResult reports zero rows affected,
// whatever the server returned, and passes LastInsertId through.
func TestNoRowsResult(t *testing.T) {
	res := rqlite.NoRowsResult{Result: fakeResult{lastInsertID: 42, rowsAffected: 6}}

	affected, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(0), affected)

	id, err := res.LastInsertId()
	require.NoError(t, err)
	require.Equal(t, int64(42), id)
}
