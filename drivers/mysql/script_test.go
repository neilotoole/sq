package mysql_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	rand "math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// scriptTest runs scripts in a new database.
type scriptTest struct {
	th     *testh.Helper
	grip   driver.Grip
	schema string
	sinks  []*testh.RecordSink
}

func newScriptTest(t *testing.T, handle string) *scriptTest {
	t.Helper()
	th, _, _, grip, db := testh.NewWith(t, handle)
	st := &scriptTest{th: th, grip: grip, schema: stringz.UniqSuffix("test_script")}
	_, err := db.ExecContext(th.Context, "CREATE DATABASE "+st.schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.ExecContext(context.WithoutCancel(th.Context), "DROP DATABASE "+st.schema)
		require.NoError(t, err)
	})
	return st
}

// opts returns options that collect the results in st.sinks.
func (st *scriptTest) opts() libsq.ScriptOpts {
	return libsq.ScriptOpts{
		Name: "s.sql",
		NewRecordWriter: func(int) (libsq.RecordWriter, error) {
			sink := &testh.RecordSink{}
			st.sinks = append(st.sinks, sink)
			return output.NewRecordWriterAdapter(st.th.Context, sink), nil
		},
	}
}

// exec runs script in the test's database. The statement that selects the
// database is the script's first, and is on its first line.
func (st *scriptTest) exec(script string) (libsq.ScriptResult, error) {
	return libsq.ExecScript(st.th.Context, st.grip,
		strings.NewReader("USE "+st.schema+"; "+script), st.opts())
}

// sourceMetadata returns the metadata of the test's database.
func (st *scriptTest) sourceMetadata(t *testing.T) *metadata.Source {
	t.Helper()
	src := st.grip.Source().Clone()
	src.Handle += "_" + st.schema
	src.Schema = st.schema
	md, err := st.th.Open(src).SourceMetadata(st.th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)
	return md
}

func (st *scriptTest) rowCount(t *testing.T, tbl string) (n int64) {
	t.Helper()
	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(st.th.Context, "SELECT count(*) FROM "+st.schema+"."+tbl).Scan(&n))
	return n
}

func TestExecScript(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	// The table t has no rows at the start of each script.
	testCases := []struct {
		name    string
		handle  string // The only handle to test with, if not empty.
		minVer  string // Lowest version, if not empty.
		script  string
		want    libsq.ScriptResult // Without the statements of scriptTest.exec and create.
		results []int              // The number of records in each result.
	}{
		{
			"results", "", "",
			"INSERT INTO t VALUES (1),(2); SELECT * FROM t; (SELECT 7); SHOW TABLES; DESCRIBE t; HELP 'no such topic'; " +
				"SELECT a FROM t WHERE false; UPDATE t SET a = a + 1; REPLACE INTO t VALUES (9);",
			libsq.ScriptResult{Stmts: 9, Results: 6, Affected: 5},
			[]int{2, 1, 1, 1, 0, 0},
		},
		{
			"no_result", "", "",
			"SET @x = 1; DO sleep(0); CREATE TABLE u AS SELECT 1 AS a; TRUNCATE t; LOCK TABLES t WRITE; UNLOCK TABLES; " +
				"PREPARE s FROM 'DO 1'; EXECUTE s; DEALLOCATE PREPARE s; SELECT 1 INTO @x;",
			libsq.ScriptResult{Stmts: 10, Affected: 1},
			nil,
		},
		{
			"maintenance", "", "",
			"INSERT INTO t VALUES (1); CHECK TABLE t; CHECKSUM TABLE t; ANALYZE TABLE t; /*!50000 CHECK TABLE t */;",
			libsq.ScriptResult{Stmts: 5, Results: 4, Affected: 1},
			[]int{1, 1, 1, 1},
		},
		{
			// The columns of the query change, but its text doesn't.
			"alter_between_queries", "", "",
			"INSERT INTO t VALUES (1); SELECT * FROM t; ALTER TABLE t ADD b INT; SELECT * FROM t; " +
				"ALTER TABLE t MODIFY a VARCHAR(9); SELECT * FROM t;",
			libsq.ScriptResult{Stmts: 6, Results: 3, Affected: 1},
			[]int{1, 1, 1},
		},
		{
			"prepared", "", "",
			"PREPARE i FROM 'INSERT INTO t VALUES (?)'; PREPARE q FROM 'SELECT a FROM t'; SET @a = 5; " +
				"EXECUTE i USING @a; EXECUTE q;",
			libsq.ScriptResult{Stmts: 5, Results: 1, Affected: dialect.RowsAffectedUnsupported},
			[]int{1},
		},
		{
			"procedure", "", "",
			"\nDELIMITER //\nCREATE PROCEDURE p()\nBEGIN\n  INSERT INTO t VALUES (1), (2);\n  SELECT a FROM t;\n" +
				"  SELECT a, ';' FROM t WHERE a = 7;\n  SELECT 3;\n  DELETE FROM t WHERE a = 1;\nEND//\n" +
				"CREATE PROCEDURE q() BEGIN DELETE FROM t; END //\nCALL p()//\nDELIMITER ;\n" +
				"CALL q(); SELECT count(*) FROM t;",
			libsq.ScriptResult{Stmts: 5, Results: 4, Affected: dialect.RowsAffectedUnsupported},
			[]int{2, 0, 1, 1},
		},
		{
			"trigger", "", "",
			"CREATE TABLE u(a INT);\nDELIMITER ;;\n/*!50003 CREATE*/ /*!50003 TRIGGER g AFTER INSERT ON t " +
				"FOR EACH ROW BEGIN INSERT INTO u VALUES (NEW.a); INSERT INTO u VALUES (0); END */;;\nDELIMITER ;\n" +
				"INSERT INTO t VALUES (1); SELECT * FROM u;",
			libsq.ScriptResult{Stmts: 4, Results: 1, Affected: 1},
			[]int{2},
		},
		{
			"version_comments", "", "",
			"/*!999999 it's; */; /*!40101 INSERT INTO t VALUES (1), (2) */; /*!40101 SELECT a FROM t */; " +
				"SELECT 1 /*!40101 + 1 */;",
			// The database ignores the first, so it's not a statement.
			libsq.ScriptResult{Stmts: 3, Results: 2, Affected: 2},
			[]int{2, 1},
		},
		{
			"mariadb_comments", sakila.Maria, "",
			"/*M!999999\\- enable the sandbox mode */\n INSERT INTO t VALUES (1); /*M!100000 SELECT a FROM t */;",
			libsq.ScriptResult{Stmts: 2, Results: 1, Affected: 1},
			[]int{1},
		},
		{
			"rollback", "", "",
			"START TRANSACTION; INSERT INTO t VALUES (1); SAVEPOINT s; INSERT INTO t VALUES (2); " +
				"ROLLBACK WORK TO SAVEPOINT S; RELEASE SAVEPOINT s; COMMIT; BEGIN; INSERT INTO t VALUES (3); ROLLBACK; " +
				"SELECT * FROM t;",
			libsq.ScriptResult{Stmts: 11, Results: 1, Affected: 3},
			[]int{1},
		},
		{
			"commit_release", "", "",
			"BEGIN; INSERT INTO t VALUES (1); COMMIT RELEASE;",
			libsq.ScriptResult{Stmts: 3, Affected: 1},
			nil,
		},
		{
			"savepoint_without_tx", "", "",
			"SAVEPOINT s; INSERT INTO t VALUES (1); ROLLBACK; SELECT * FROM t;",
			libsq.ScriptResult{Stmts: 4, Results: 1, Affected: 1},
			[]int{1},
		},
		{
			"chain", "", "",
			"BEGIN; INSERT INTO t VALUES (1); COMMIT AND CHAIN; INSERT INTO t VALUES (2), (3); " +
				"ROLLBACK AND CHAIN; INSERT INTO t VALUES (4); ROLLBACK AND NO CHAIN; INSERT INTO t VALUES (5); " +
				"SELECT * FROM t;",
			libsq.ScriptResult{Stmts: 9, Results: 1, Affected: 5},
			[]int{2},
		},
		{
			"implicit_commit", "", "",
			"BEGIN; INSERT INTO t VALUES (1); CREATE TABLE u(a INT); ROLLBACK; " +
				"BEGIN; INSERT INTO t VALUES (2); BEGIN; INSERT INTO t VALUES (3); ROLLBACK; " +
				"BEGIN; INSERT INTO t VALUES (4); CREATE TEMPORARY TABLE v(a INT); DROP TEMPORARY TABLE v; ROLLBACK; " +
				"SELECT * FROM t;",
			libsq.ScriptResult{Stmts: 15, Results: 1, Affected: 4},
			[]int{2},
		},
		{
			// The last COMMIT leaves no transaction open.
			"autocommit_off_at_end", "", "",
			"SET autocommit = 0; INSERT INTO t VALUES (1); COMMIT;",
			libsq.ScriptResult{Stmts: 3, Affected: 1},
			nil,
		},
		{
			"autocommit", "", "",
			"SET autocommit = 0; INSERT INTO t VALUES (1); ROLLBACK; INSERT INTO t VALUES (2); COMMIT; " +
				"INSERT INTO t VALUES (3); SET @@session.autocommit = 1; ROLLBACK; " +
				"BEGIN; INSERT INTO t VALUES (4); SET autocommit = ON; ROLLBACK; INSERT INTO t VALUES (5); ROLLBACK; " +
				"SELECT * FROM t;",
			libsq.ScriptResult{Stmts: 15, Results: 1, Affected: 5},
			[]int{3},
		},
		{
			"other_queries", "", "",
			"ALTER TABLE t PARTITION BY HASH (a) PARTITIONS 2; ALTER TABLE t CHECK PARTITION ALL; XA RECOVER; " +
				"CREATE TABLE u(a INT); INSERT INTO u VALUES (1), (2); HANDLER u OPEN; HANDLER u READ FIRST LIMIT 5; " +
				"HANDLER u CLOSE;",
			libsq.ScriptResult{Stmts: 8, Results: 3, Affected: 2},
			[]int{1, 0, 2},
		},
		{
			"mariadb_queries", sakila.Maria, "",
			"SET STATEMENT max_statement_time=60 FOR SELECT 1; " +
				"SET STATEMENT max_statement_time=60 FOR INSERT INTO t VALUES (1);\nDELIMITER //\n" +
				"BEGIN NOT ATOMIC UPDATE t SET a = 2; SELECT a FROM t; SELECT 2; END//",
			libsq.ScriptResult{Stmts: 3, Results: 3, Affected: 1},
			[]int{1, 1, 1},
		},
		{
			"with_query", "", "v10.2.0", // Also not before MySQL 8.
			"INSERT INTO t VALUES (1), (2); WITH x AS (SELECT a FROM t) (SELECT a FROM x) ORDER BY a; " +
				"WITH x AS (SELECT a FROM t) SELECT a FROM x FOR UPDATE;",
			libsq.ScriptResult{Stmts: 3, Results: 2, Affected: 2},
			[]int{2, 2},
		},
		{
			// It's a reserved word in MariaDB.
			"returning_as_name", sakila.My, "",
			"INSERT INTO t SELECT 1 AS returning; CREATE TABLE returning(a INT); INSERT INTO returning VALUES (1), (2);",
			libsq.ScriptResult{Stmts: 3, Affected: 3},
			nil,
		},
		{
			"returning", sakila.Maria, "v10.5.0",
			"INSERT INTO t VALUES (5), (6) RETURNING a; DELETE FROM t WHERE a = 5 RETURNING a; " +
				"SET autocommit = 0; INSERT INTO t VALUES (7) RETURNING a; ROLLBACK; REPLACE INTO t VALUES (8) RETURNING a; " +
				"SET autocommit = 1; SELECT * FROM t;",
			libsq.ScriptResult{Stmts: 8, Results: 5, Affected: 5},
			[]int{2, 1, 1, 1, 2},
		},
		{
			// The functions are about the script's own previous statement.
			"returning_row_count", sakila.Maria, "v10.5.0",
			"INSERT INTO t VALUES (5), (6), (7); SELECT a FROM t LIMIT 2; SELECT a FROM t WHERE a = FOUND_ROWS() + 3; " +
				"DELETE FROM t WHERE a > 5 RETURNING a; SELECT 1 FROM t WHERE ROW_COUNT() = -1;",
			libsq.ScriptResult{Stmts: 5, Results: 4, Affected: 5},
			[]int{2, 1, 2, 1},
		},
		{
			"returning_after_name", sakila.Maria, "v10.5.0",
			"CREATE TABLE u(a INT, `from` INT); INSERT INTO u VALUES (1, 5); DELETE FROM u WHERE 5 = u.from RETURNING a; " +
				"SET STATEMENT max_statement_time=SUBSTRING('60' FROM 1 FOR 2)+0 FOR INSERT INTO t VALUES (1);",
			libsq.ScriptResult{Stmts: 4, Results: 1, Affected: 3},
			[]int{1},
		},
		{
			"create_as", "", "",
			"CREATE TABLE u AS SELECT 1 AS a UNION SELECT 2;",
			libsq.ScriptResult{Stmts: 1, Affected: 2},
			nil,
		},
		{
			// MySQL reports how many rows it copied, but none changed.
			"create_index", "", "",
			"INSERT INTO t VALUES (1), (2); CREATE INDEX i ON t(a) ALGORITHM=COPY;",
			libsq.ScriptResult{Stmts: 2, Affected: 2},
			nil,
		},
		{
			"only_queries", "", "",
			"BEGIN /* a; b */; SELECT count(*) INTO @n FROM t; COMMIT;",
			libsq.ScriptResult{Stmts: 3},
			nil,
		},
		{
			"uncounted", "", "",
			"CREATE PROCEDURE p() INSERT INTO t VALUES (1), (2); CALL p(); CALL p();",
			libsq.ScriptResult{Stmts: 3, Affected: dialect.RowsAffectedUnsupported},
			nil,
		},
	}

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			for _, tc := range testCases {
				if tc.handle != "" && tc.handle != handle {
					continue
				}
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					st := newScriptTest(t, handle)
					if tc.minVer != "" && !st.th.DBSemverAtLeast(handle, tc.minVer) {
						t.Skipf("requires %s", tc.minVer)
					}
					got, err := st.exec("CREATE TABLE t(a INT); " + tc.script)
					require.NoError(t, err)
					tc.want.Stmts += 2
					require.Equal(t, tc.want, got)
					require.Len(t, st.sinks, len(tc.results))
					for i, sink := range st.sinks {
						require.Len(t, sink.Recs, tc.results[i], "result %d", i+1)
					}
				})
			}
		})
	}
}

// TestExecScript_Dump runs a script like those that mysqldump and mariadb-dump
// write.
func TestExecScript_Dump(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	const dump = `/*M!999999\- enable the sandbox mode */ 
-- MySQL dump 10.13  Distrib 9.7.4, for Linux (aarch64)
--
-- Host: localhost    Database: it's
-- ------------------------------------------------------

/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;
/*!50503 SET NAMES utf8mb4 */;
/*!40014 SET @OLD_UNIQUE_CHECKS=@@UNIQUE_CHECKS, UNIQUE_CHECKS=0 */;
/*!40101 SET @OLD_SQL_MODE=@@SQL_MODE, SQL_MODE='NO_AUTO_VALUE_ON_ZERO' */;

DROP TABLE IF EXISTS ` + "`t`" + `;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
CREATE TABLE ` + "`t`" + ` (
  ` + "`a`" + ` int NOT NULL AUTO_INCREMENT,
  ` + "`b`" + ` varchar(50) DEFAULT NULL COMMENT 'it''s; b',
  PRIMARY KEY (` + "`a`" + `)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

LOCK TABLES ` + "`t`" + ` WRITE;
/*!40000 ALTER TABLE ` + "`t`" + ` DISABLE KEYS */;
SET @OLD_AUTOCOMMIT=@@AUTOCOMMIT, @@AUTOCOMMIT=0;
INSERT INTO ` + "`t`" + ` VALUES (1,'it\'s; -- caf` + "\u00e9" + `'),(2,'two\nlines\\'),(3,NULL);
/*!40000 ALTER TABLE ` + "`t`" + ` ENABLE KEYS */;
UNLOCK TABLES;
COMMIT;
SET AUTOCOMMIT=@OLD_AUTOCOMMIT;
/*!50003 SET @saved_sql_mode       = @@sql_mode */ ;
DELIMITER ;;
/*!50003 CREATE*/ /*!50003 TRIGGER upd BEFORE INSERT ON t FOR EACH ROW BEGIN
  -- It's a comment;
  SET NEW.b = CONCAT('it\'s ', NEW.a);
END */;;
DELIMITER ;
/*!50003 SET sql_mode              = @saved_sql_mode */ ;
/*!50001 CREATE ALGORITHM=UNDEFINED */
/*!50013 DEFINER=CURRENT_USER SQL SECURITY DEFINER */
/*!50001 VIEW ` + "`v`" + ` AS select a, b from t */;
INSERT INTO t VALUES (4, '');
SELECT a, b FROM v ORDER BY a;
/*!40101 SET SQL_MODE=@OLD_SQL_MODE */;

-- Dump completed on 2026-12-27 15:21:56
`

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t, handle)
			got, err := st.exec(dump)
			require.NoError(t, err)
			require.Equal(t, int64(4), got.Affected)
			require.Len(t, st.sinks, 1)
			require.Equal(t, []record.Record{
				{int64(1), "it's; -- caf\u00e9"},
				{int64(2), "two\nlines\\"},
				{int64(3), nil},
				{int64(4), "it's 4"},
			}, st.sinks[0].Recs)
		})
	}
}

func TestExecScript_Error(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	const (
		create = "CREATE TABLE t(a INT);\n"
		openTx = "s.sql: transaction not committed"
	)
	testCases := []struct {
		name        string
		script      string
		want        string // The start of the error.
		wantRows    int64  // The number of rows that t has after the script.
		wantResults int
	}{
		{
			"stmt", "INSERT INTO t VALUES (1);\nINSERT INTO nope VALUES (1);",
			"s.sql:3: statement 4 failed (3 completed): Error 1146 (42S02): Table ", 1, 0,
		},
		{
			"in_tx", "BEGIN; INSERT INTO t VALUES (1);\nnope;",
			"s.sql:3: statement 5 failed (4 completed): Error 1064 (42000): You have an error in your SQL syntax", 0, 0,
		},
		{
			"not_a_statement", "(nope);",
			"s.sql:2: statement 3 failed (2 completed): Error 1064 (42000): You have an error in your SQL syntax", 0, 0,
		},
		{"open_tx", "BEGIN; INSERT INTO t VALUES (1);", openTx, 0, 0},
		{"open_tx_autocommit", "SET autocommit = 0; INSERT INTO t VALUES (1);", openTx, 0, 0},
		{
			// The server closes the connection, and rolls back.
			"lost_connection", "BEGIN; INSERT INTO t VALUES (1); KILL CONNECTION_ID();",
			"s.sql:2: statement 5 failed (4 completed): ", 0, 0,
		},
		{
			// The same, but sq only notices after the last statement.
			"completion_type", "SET completion_type = 2; BEGIN; INSERT INTO t VALUES (1); COMMIT;",
			"s.sql: 6 statements completed: ", 1, 0,
		},
		{"open_tx_query", "SET autocommit = 0; SELECT a FROM t;", openTx, 0, 1},
		{
			// The procedure's first result is written, and then it fails.
			"procedure", "\nDELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; SELECT a FROM nope; SELECT 3; END//\nCALL p()//",
			"s.sql:5: statement 4 failed (3 completed): Error 1146 (42S02): Table ", 0, 1,
		},
		{
			"no_delimiter", "CREATE PROCEDURE p() BEGIN SELECT 1; END;",
			"s.sql:2: statement 3 failed (2 completed): Error 1064 (42000): You have an error in your SQL syntax", 0, 0,
		},
		{
			"unterminated", "INSERT INTO t VALUES (1);\n\nINSERT INTO t VALUES ('a\\');",
			"s.sql:4: statement 4 failed (3 completed): unterminated quote", 1, 0,
		},
	}
	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					st := newScriptTest(t, handle)
					got, err := st.exec(create + tc.script)
					require.Error(t, err)
					require.True(t, strings.HasPrefix(err.Error(), tc.want), "got: %s", err)
					require.Equal(t, tc.wantRows, st.rowCount(t, "t"))
					require.Equal(t, tc.wantResults, got.Results)
					require.Len(t, st.sinks, tc.wantResults)
				})
			}
		})
	}
}

// failingRecordSink is an output.RecordWriter that can't write records.
type failingRecordSink struct{ testh.RecordSink }

func (*failingRecordSink) WriteRecords(context.Context, []record.Record) error {
	return errors.New("disk full")
}

// TestExecScript_WriterError verifies that a script ends if a result can't be
// written, and that a transaction in the script then undoes its changes.
func TestExecScript_WriterError(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			// The procedure's second result fails.
			const proc = "\nDELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; INSERT INTO t VALUES (1); END//\n" +
				"CALL p()//\nINSERT INTO t VALUES (2)//"
			testCases := map[string]struct {
				script string
				failAt int // The number of the result that can't be written.
			}{
				"procedure": {proc, 2},
			}
			if handle == sakila.Maria {
				testCases["returning"] = struct {
					script string
					failAt int
				}{
					"BEGIN; INSERT INTO t WITH RECURSIVE x AS (SELECT 1 AS a UNION ALL SELECT a + 1 FROM x WHERE a < 900) " +
						"SELECT x.a FROM x, x AS y WHERE y.a < 20 RETURNING a; COMMIT;", 1,
				}
			}
			for name, tc := range testCases {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					st := newScriptTest(t, handle)
					returning := name == "returning"
					if returning && !st.th.DBSemverAtLeast(handle, "v10.5.0") {
						t.Skip("requires MariaDB 10.5")
					}
					opts := st.opts()
					newSink := opts.NewRecordWriter
					opts.NewRecordWriter = func(n int) (libsq.RecordWriter, error) {
						if n == tc.failAt {
							return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
						}
						return newSink(n)
					}
					_, err := libsq.ExecScript(st.th.Context, st.grip,
						strings.NewReader("USE "+st.schema+"; CREATE TABLE t(a INT); "+tc.script), opts)
					require.ErrorContains(t, err, "disk full")
					if returning {
						require.Equal(t, int64(0), st.rowCount(t, "t"))
					}
				})
			}
		})
	}
}

// TestExecScript_WriterErrorIsPrompt verifies that sq doesn't wait for the rest of
// a procedure if one of its results can't be written.
func TestExecScript_WriterErrorIsPrompt(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t, handle)
			opts := st.opts()
			opts.NewRecordWriter = func(int) (libsq.RecordWriter, error) {
				return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
			}
			start := time.Now()
			_, err := libsq.ExecScript(st.th.Context, st.grip, strings.NewReader("USE "+st.schema+";\nDELIMITER //\n"+
				"CREATE PROCEDURE p() BEGIN SELECT 1; SELECT SLEEP(10); END//\nCALL p()//"), opts)
			require.ErrorContains(t, err, "disk full")
			require.Less(t, time.Since(start), 7*time.Second)
		})
	}
}

// TestExecScript_MariaDB_ReturningSession verifies that what a script sets for its
// session applies to a statement with a RETURNING clause, and is still in effect
// after it.
func TestExecScript_MariaDB_ReturningSession(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	const (
		ret      = "INSERT INTO t VALUES (1) RETURNING a; "
		readOnly = "Error 1792 (25006): Cannot execute statement in a READ ONLY transaction"
	)
	testCases := []struct {
		name     string
		script   string
		want     string
		wantRows int64
	}{
		{"read_only_tx", "SET TRANSACTION READ ONLY; " + ret, "statement 5 failed (4 completed): " + readOnly, 0},
		{
			"read_only_session", "SET SESSION TRANSACTION READ ONLY; " + ret,
			"statement 5 failed (4 completed): " + readOnly, 0,
		},
		{
			"locks", "SET completion_type = 1; LOCK TABLES t WRITE; " + ret + "SELECT a FROM u;",
			"statement 7 failed (6 completed): Error 1100 (HY000): Table 'u' was not locked with LOCK TABLES", 1,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t, sakila.Maria)
			if !st.th.DBSemverAtLeast(sakila.Maria, "v10.5.0") {
				t.Skip("requires MariaDB 10.5")
			}
			_, err := st.exec("CREATE TABLE t(a INT); CREATE TABLE u(a INT); " + tc.script)
			require.EqualError(t, err, "s.sql:1: "+tc.want)
			require.Equal(t, tc.wantRows, st.rowCount(t, "t"))
		})
	}
}

// TestDialect_ExecModeFor verifies that a statement such as CHECK TABLE is a
// query outside of a script too: that's how it reports a problem.
func TestDialect_ExecModeFor(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th, src, drvr, _, _ := testh.NewWith(t, handle)
			for _, stmt := range []string{"CHECK TABLE actor", "-- a\nchecksum table actor", "/*!40000 CHECK TABLE actor */"} {
				mode, err := drvr.Dialect().ExecModeFor(stmt)
				require.NoError(t, err)
				require.Equal(t, dialect.ExecModeQuery, mode, stmt)
				sink, err := th.QuerySQL(src, nil, stmt)
				require.NoError(t, err)
				require.Len(t, sink.Recs, 1, stmt)
			}
		})
	}
}

// TestSplitter_MatchesMySQL splits scripts made of random pieces, and verifies
// that the database finds as many statements in each. The scripts have only
// SELECT statements without tables.
func TestSplitter_MatchesMySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(handle).Clone()
			src.Handle += "_multi"
			src.Location = src.Location.WithText(src.Location.Reveal() + "?multiStatements=true")
			db := th.OpenDB(src)

			// Any of the noise can make the script invalid, or put what follows it in
			// quotes or in a comment. The rest is always valid.
			noise := []string{
				"$", "$$", "'", `\`, `\'`, `"`, `\"`, "`", "[", "]", "(", ")", "--", "-- ", "#", "/*", "*/", "/*!", "/", "*",
				";", "e", "\r", "\n",
			}
			values := []string{
				"1", "'a;b'", `'a\';'`, `"a\";"`, "';'';'", `";"";"`, `'\\'`, `"'"`, `'"'`, "'--'", "'/*'", "'*/'", "'#'",
				"1 AS `a;b`", "1 AS `a``;`", "1 AS `a\\`", "1--1", "1--;\n+1", "(1)", "/*! 1 */", "/*!40101 ';' */",
				"1 /*!999999 ; ' */", `N'a\';'`, "'a'\n'\\';'", "'a' -- ;\n';'", "1 AS a$$", "/*!40101 1 /* ; */ + 1 */",
			}
			gaps := []string{
				" ", "\n", "\r", "\f", "\v", " -- a;\n", " -- ';\r;\n", " --\t;\n", " --\n", " # ;'\n", "#\n", "/* a; /* b */",
				"/* ' */", "/**/", "/*+ ; */", " -- /*\n",
			}
			ends := []string{";", ";", ";\n", " ;", "; -- a;\n", ";/* ; */", "; # ;\n"}
			rnd := rand.New(rand.NewPCG(430, 3))
			pick := func(from []string) string { return from[rnd.IntN(len(from))] }
			randomScript := func() string {
				var sb strings.Builder
				for i, n := 0, 1+rnd.IntN(4); i < n; i++ {
					if i > 0 {
						sb.WriteString(pick(ends))
					}
					sb.WriteString(pick(gaps) + "SELECT" + pick(gaps) + pick(values))
					for range rnd.IntN(3) {
						if rnd.IntN(4) == 0 {
							sb.WriteString(pick(noise))
						}
						sb.WriteString(pick(gaps) + "," + pick(gaps) + pick(values))
					}
					sb.WriteString(pick(gaps))
				}
				return sb.String()
			}

			var valid, multi int
			for range 500 {
				script := randomScript()
				want, err := countResults(th.Context, db, script)
				if err != nil || want == 0 {
					continue
				}
				valid++
				if want > 1 {
					multi++
				}

				sp := sqlsplit.New(strings.NewReader(script), sqlsplit.MySQL())
				var got int
				for ; ; got++ {
					stmt, err := sp.Next()
					if errors.Is(err, io.EOF) {
						break
					}
					require.NoError(t, err, "%q", script)
					count, err := countResults(th.Context, db, strings.TrimSuffix(stmt.Text, ";"))
					require.NoError(t, err, "%q in %q", stmt.Text, script)
					require.Equal(t, 1, count, "%q in %q", stmt.Text, script)
				}
				require.Equal(t, want, got, "%q", script)
			}
			t.Logf("%d valid scripts, %d with several statements", valid, multi)
			require.Greater(t, valid, 200)
			require.Greater(t, multi, 100)
		})
	}
}

// countResults runs script, and returns how many results it has.
func countResults(ctx context.Context, db *sql.DB, script string) (int, error) {
	rows, err := db.QueryContext(ctx, script)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	n := 1
	for rows.NextResultSet() {
		n++
	}
	return n, rows.Err()
}

// TestExecStmt tests statements that run by themselves, and not in a script.
func TestExecStmt(t *testing.T) {
	tu.SkipShort(t, true)
	for _, handle := range []string{sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			st := newScriptTest(t, handle)
			for _, tc := range []struct {
				stmt     string
				affected int64
				wantRecs []int // The number of records in each result.
			}{
				{"CREATE TABLE tbl(a INT)", 0, nil},
				{"INSERT INTO tbl VALUES (1), (2)", 2, nil},
				{"CREATE TABLE tbl2 AS SELECT a FROM tbl", 2, nil},
				{"(SELECT a FROM tbl)", 0, []int{2}},
				{"CHECK TABLE tbl", 0, []int{1}},
				{"UPDATE tbl SET a = 5 WHERE a = 1", 1, nil},
			} {
				got, sinks, err := st.th.ExecStmt(st.grip, strings.ReplaceAll(tc.stmt, "tbl", st.schema+".t"))
				require.NoError(t, err, tc.stmt)
				require.Equal(t, libsq.StmtResult{Results: len(tc.wantRecs), Affected: tc.affected}, got, tc.stmt)
				var recs []int
				for _, sink := range sinks {
					recs = append(recs, len(sink.Recs))
				}
				require.Equal(t, tc.wantRecs, recs, tc.stmt)
			}

			// It's one statement, as with a DELIMITER command.
			db, err := st.grip.DB(st.th.Context)
			require.NoError(t, err)
			_, err = db.ExecContext(st.th.Context,
				"CREATE PROCEDURE "+st.schema+".p() BEGIN SELECT 1; SELECT 2 UNION SELECT 3; END")
			require.NoError(t, err)
			got, sinks, err := st.th.ExecStmt(st.grip, "CALL "+st.schema+".p()")
			require.NoError(t, err)
			require.Equal(t, 2, got.Results)
			require.Len(t, sinks[0].Recs, 1)
			require.Len(t, sinks[1].Recs, 2)

			if handle == sakila.Maria {
				got, sinks, err = st.th.ExecStmt(st.grip, "DELETE FROM "+st.schema+".t RETURNING a")
				require.NoError(t, err)
				require.Equal(t, libsq.StmtResult{Results: 1, Affected: 2}, got)
				require.Len(t, sinks[0].Recs, 2)
			}
		})
	}
}
