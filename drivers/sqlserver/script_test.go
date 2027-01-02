package sqlserver_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// scriptTest runs scripts in a new database. It's only for tests that check what a
// script has changed. The others use temporary tables.
type scriptTest struct {
	th    *testh.Helper
	grip  driver.Grip
	db    *sql.DB
	name  string // The database's name.
	sinks []*testh.RecordSink
}

func newScriptTest(t *testing.T) *scriptTest {
	t.Helper()
	th, _, _, grip, db := testh.NewWith(t, sakila.MS)
	st := &scriptTest{th: th, grip: grip, db: db, name: stringz.UniqSuffix("test_script")}
	_, err := db.ExecContext(th.Context, "CREATE DATABASE "+st.name)
	require.NoError(t, err)
	t.Cleanup(func() {
		// The server may not have noticed yet that a script's connection is closed.
		_, err := db.ExecContext(context.WithoutCancel(th.Context),
			fmt.Sprintf("ALTER DATABASE %[1]s SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE %[1]s", st.name))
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

// exec runs script in the test's database, which then has only the empty table t.
// The script starts on its third line.
func (st *scriptTest) exec(t *testing.T, script string) (libsq.ScriptResult, error) {
	t.Helper()
	_, err := st.db.ExecContext(st.th.Context,
		fmt.Sprintf("DROP TABLE IF EXISTS %[1]s..t; CREATE TABLE %[1]s..t (a INT)", st.name))
	require.NoError(t, err)
	st.sinks = nil
	return libsq.ExecScript(st.th.Context, st.grip, strings.NewReader("USE "+st.name+"\nGO\n"+script), st.opts())
}

// rowCount returns the number of rows in t.
func (st *scriptTest) rowCount(t *testing.T) (n int64) {
	t.Helper()
	require.NoError(t, st.db.QueryRowContext(st.th.Context, "SELECT count(*) FROM "+st.name+"..t").Scan(&n))
	return n
}

// recCounts returns the number of records in each result.
func (st *scriptTest) recCounts() []int {
	var counts []int
	for _, sink := range st.sinks {
		counts = append(counts, len(sink.Recs))
	}
	return counts
}

func TestExecScript(t *testing.T) {
	th, _, _, grip, _ := testh.NewWith(t, sakila.MS)

	// Each script starts with the empty table #t.
	const create = "CREATE TABLE #t (a INT); "
	testCases := []struct {
		name    string
		script  string
		want    libsq.ScriptResult
		results []int // The number of records in each result.
	}{
		{
			"one_batch", "INSERT INTO #t VALUES (1), (2); SELECT * FROM #t\nSELECT 7 AS b; UPDATE #t SET a = 3;",
			libsq.ScriptResult{Stmts: 1, Results: 2, Affected: 4},
			[]int{2, 1},
		},
		{
			"batches", "\nGO\nINSERT INTO #t VALUES (1), (2)\nGO\nSELECT * FROM #t\ngo\nDELETE FROM #t WHERE a = 1\nGO\n",
			libsq.ScriptResult{Stmts: 4, Results: 1, Affected: 3},
			[]int{2},
		},
		{
			"count", "\nGO\nINSERT INTO #t VALUES (1)\nGO 3\nSELECT * FROM #t\nGO 2\nDELETE FROM #t\nGO 0",
			libsq.ScriptResult{Stmts: 6, Results: 2, Affected: 3},
			[]int{3, 3},
		},
		{
			"no_result", "DECLARE @a INT; SET @a = 1; SELECT @a = 2; PRINT 'a'; IF @a = 3 SELECT 1 AS b; " +
				"EXEC('SELECT 1 AS a INTO #u')",
			libsq.ScriptResult{Stmts: 1, Affected: 1}, // The server returns the same count as for an INSERT.
			nil,
		},
		{
			"empty_results", "SELECT a FROM #t; SELECT a FROM #t; INSERT INTO #t VALUES (1)",
			libsq.ScriptResult{Stmts: 1, Results: 2, Affected: 1},
			[]int{0, 0},
		},
		{
			"output_first", "\nGO\n-- a\nINSERT INTO #t OUTPUT inserted.a VALUES (1), (2); SELECT a FROM #t",
			libsq.ScriptResult{Stmts: 2, Results: 2, Affected: 2},
			[]int{2, 2},
		},
		{
			// The server doesn't say that these rows were changed.
			"output_later", "SELECT 1 AS b; INSERT INTO #t OUTPUT inserted.a VALUES (1), (2)",
			libsq.ScriptResult{Stmts: 1, Results: 2},
			[]int{1, 2},
		},
		{
			// The first INSERT has nothing to do with the OUTPUT.
			"output_second", "\nGO\nINSERT INTO #t VALUES (1), (2)\nINSERT INTO #t OUTPUT inserted.a VALUES (3)",
			libsq.ScriptResult{Stmts: 2, Results: 1, Affected: 2},
			[]int{1},
		},
		{
			// go-mssqldb would take a batch such as RETURN for the name of a procedure.
			"one_word", "\nGO\nWHILE 1 = 1\nBREAK\nGO\nRETURN",
			libsq.ScriptResult{Stmts: 3},
			nil,
		},
		{
			// The FETCH that has no row has a result too.
			"fetch", "DECLARE c CURSOR FOR SELECT TOP 1 1 AS a, 2 AS b FROM sys.objects; OPEN c; FETCH c; FETCH NEXT FROM c",
			libsq.ScriptResult{Stmts: 1, Results: 2},
			[]int{1, 0},
		},
		{
			"merge", "\nGO\nMERGE #t USING (VALUES (1), (2)) v (b) ON a = b " +
				"WHEN NOT MATCHED THEN INSERT VALUES (b) OUTPUT $action;",
			libsq.ScriptResult{Stmts: 2, Results: 1, Affected: 2},
			[]int{2},
		},
		{
			"nocount", "SET NOCOUNT ON; INSERT INTO #t VALUES (1); SELECT a FROM #t",
			libsq.ScriptResult{Stmts: 1, Results: 1},
			[]int{1},
		},
		{
			// It has more messages than go-mssqldb's queue has room for.
			"procedure", "\nGO\n-- It's a comment\nCREATE PROCEDURE #p AS\nBEGIN\n  DECLARE @i INT = 0;\n  SELECT 1 AS a;\n" +
				"  WHILE @i < 200 BEGIN PRINT @i; INSERT INTO #t VALUES (@i); SET @i += 1; END;\n" +
				"  SELECT a FROM #t;\n  RETURN 5;\nEND\nGO\nEXEC #p\nGO\n#p",
			libsq.ScriptResult{Stmts: 4, Results: 4, Affected: 400},
			[]int{1, 200, 1, 400},
		},
		{
			"many_rows", "SELECT TOP 5000 1 AS a FROM sys.all_columns; PRINT 'b'; SELECT TOP 3000 1 AS b FROM sys.all_columns",
			libsq.ScriptResult{Stmts: 1, Results: 2},
			[]int{5000, 3000},
		},
		{
			// Errors that a batch handles, and messages that aren't errors.
			"handled_error", "BEGIN TRY SELECT 1/0 AS a END TRY BEGIN CATCH SELECT ERROR_NUMBER() AS b END CATCH\n" +
				"RAISERROR('low', 10, 1); SELECT 2 AS c",
			libsq.ScriptResult{Stmts: 1, Results: 3},
			[]int{0, 1, 1},
		},
		{
			"transactions", "\nGO\nBEGIN TRAN\nGO\nINSERT INTO #t VALUES (1)\nGO\nSAVE TRAN s\nGO\nINSERT INTO #t VALUES (2)\n" +
				"ROLLBACK TRAN s\nGO\nCOMMIT\nGO\nBEGIN TRAN; BEGIN TRAN; DELETE FROM #t\nGO\nROLLBACK\nGO\nSELECT a FROM #t",
			libsq.ScriptResult{Stmts: 9, Results: 1, Affected: 3},
			[]int{1},
		},
		{
			"implicit_transactions", "\nGO\nSET IMPLICIT_TRANSACTIONS ON\nGO\nINSERT INTO #t VALUES (1)\nGO\nROLLBACK\nGO\n" +
				"INSERT INTO #t VALUES (2), (3)\nGO\nCOMMIT\nGO\nSELECT 5 AS a",
			libsq.ScriptResult{Stmts: 7, Results: 1, Affected: 3},
			[]int{1},
		},
		{
			// A SET, a USE and a temporary table last for the rest of the script.
			"session", "\nGO\nUSE tempdb\nGO\nSET DATEFIRST 3\nGO\nSELECT a FROM #t\nSELECT 1 AS a WHERE DB_NAME() = 'tempdb' " +
				"AND @@DATEFIRST = 3 AND @@OPTIONS & 256 = 256", // QUOTED_IDENTIFIER
			libsq.ScriptResult{Stmts: 4, Results: 2},
			[]int{0, 1},
		},
		{
			// With NOCOUNT, the server doesn't say how many rows a statement changed.
			"uncounted", "\nGO\nSET NOCOUNT ON\nGO\nINSERT INTO #t VALUES (1)\nGO\nEXEC('DELETE FROM #t')",
			libsq.ScriptResult{Stmts: 4, Affected: dialect.RowsAffectedUnsupported},
			nil,
		},
		{
			// Despite their first word, these can't change rows.
			"not_changes", "\nGO\nUPDATE STATISTICS #t\nGO\nEXECUTE AS USER = 'dbo'\nGO\nREVERT",
			libsq.ScriptResult{Stmts: 4},
			nil,
		},
		{
			"partly_counted", "\nGO\nINSERT INTO #t VALUES (1)\nGO\nEXEC('SET NOCOUNT ON; DELETE FROM #t')",
			libsq.ScriptResult{Stmts: 3, Affected: 1},
			nil,
		},
		{
			"counted_zero", "\nGO\nUPDATE #t SET a = 2 WHERE a = 1\nGO\nEXEC('DELETE FROM #t')",
			libsq.ScriptResult{Stmts: 3},
			nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := &scriptTest{th: th, grip: grip}
			got, err := libsq.ExecScript(th.Context, grip, strings.NewReader(create+tc.script), st.opts())
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.results, st.recCounts())
		})
	}
}

func TestExecScript_Error(t *testing.T) {
	st := newScriptTest(t)

	const openTx = "s.sql: transaction not committed"
	var manyErrs strings.Builder
	manyErrs.WriteString("s.sql:3: statement 2 failed (1 completed): ERROR 50000: ")
	for range 10 {
		manyErrs.WriteString("mssql: x (50000)\n")
	}
	manyErrs.WriteString("and 5 more errors")

	testCases := []struct {
		name        string
		script      string // Starts on line 3.
		want        string
		wantRows    int64 // The number of rows that t has after the script.
		wantResults []int
	}{
		{
			// The rest of the batch runs, but not the next batch.
			"first_stmt", "SELECT 1/0 AS a\nINSERT INTO t VALUES (1)\nSELECT 2 AS b\nGO\nINSERT INTO t VALUES (2)",
			"s.sql:3: statement 2 failed (1 completed): ERROR 8134: mssql: Divide by zero error encountered. (8134)",
			1,
			[]int{0, 1},
		},
		{
			"after_result", "SELECT 1 AS a\nGO\nSELECT 2 AS b\nINSERT INTO t VALUES (1)\n\nRAISERROR('it''s bad', 16, 1)\n" +
				"INSERT INTO t VALUES (2)",
			"s.sql:8: statement 3 failed (2 completed): ERROR 50000: mssql: it's bad (50000)", 2,
			[]int{1, 1},
		},
		{
			// It ends the batch, unlike RAISERROR.
			"throw", "INSERT INTO t VALUES (1);\nTHROW 50001, 'bad', 1;\nINSERT INTO t VALUES (2)",
			"s.sql:4: statement 2 failed (1 completed): ERROR 50001: mssql: bad (50001)", 1, nil,
		},
		{
			"in_rows", "SELECT 10 / a AS b FROM (VALUES (2), (1), (0), (5)) v (a)\nSELECT 1 AS c",
			"s.sql:3: statement 2 failed (1 completed): ERROR 8134: mssql: Divide by zero error encountered. (8134)", 0,
			[]int{2, 1},
		},
		{
			"two_errors", "RAISERROR('a', 11, 1)\nINSERT INTO t VALUES (1)\nRAISERROR('b', 12, 1)",
			"s.sql:3: statement 2 failed (1 completed): ERROR 50000: mssql: a (50000)\nmssql: b (50000)", 1, nil,
		},
		{
			"many_errors", "DECLARE @i INT = 0 WHILE @i < 15 BEGIN RAISERROR('x', 11, 1) SET @i += 1 END", manyErrs.String(),
			0, nil,
		},
		{
			// Nothing of the batch runs.
			"syntax", "INSERT INTO t VALUES (1)\n/* a\n*/\nSELEC 2",
			"s.sql:6: statement 2 failed (1 completed): ERROR 102: mssql: Incorrect syntax near 'SELEC'. (102)", 0, nil,
		},
		{
			"procedure", "CREATE PROCEDURE #p AS\nBEGIN\n  SELECT 1 AS a;\n  RAISERROR('bad', 16, 1);\nEND\nGO\n\n" +
				"INSERT INTO t VALUES (1)\nEXEC #p",
			// The line in the script isn't known, so it's that of the batch.
			"s.sql:10: statement 3 failed (2 completed): ERROR 50000: mssql: bad (50000) in #p, line 4", 1,
			[]int{1},
		},
		{
			"exec_string", "INSERT INTO t VALUES (1)\nEXEC('\n\nSELECT 1/0 AS a')",
			// The server says line 3, which is that of the string.
			"s.sql:3: statement 2 failed (1 completed): ERROR 8134: mssql: Divide by zero error encountered. (8134)", 1,
			[]int{0},
		},
		{
			"create_procedure", "-- a\nCREATE OR ALTER PROCEDURE dbo.[a b] AS\nSELECT 1 AS a;\nSELEC 2;",
			"s.sql:6: statement 2 failed (1 completed): ERROR 102: mssql: Incorrect syntax near 'SELEC'. (102) " +
				"in a b, line 4", 0,
			nil,
		},
		{
			"create_function", "CREATE FUNCTION f() RETURNS INT AS\nBEGIN\n  RETURN 1 +\nEND",
			"s.sql:6: statement 2 failed (1 completed): ERROR 156: mssql: Incorrect syntax near the keyword 'END'. (156) " +
				"in f, line 4", 0,
			nil,
		},
		{
			"create_trigger", "CREATE TRIGGER r ON t AFTER INSERT AS\n\nSELECT nope FROM t",
			"s.sql:5: statement 2 failed (1 completed): ERROR 207: mssql: Invalid column name 'nope'. (207) in r, line 3", 0,
			nil,
		},
		{
			"create_view", "CREATE VIEW v AS\nSELECT nope\nFROM t",
			"s.sql:4: statement 2 failed (1 completed): ERROR 207: mssql: Invalid column name 'nope'. (207) in v, line 2", 0,
			nil,
		},
		{"noexec_open_tx", "BEGIN TRAN\nGO\nINSERT INTO t VALUES (1)\nGO\nSET NOEXEC ON\nGO\nCOMMIT", openTx, 0, nil},
		{
			"showplan_open_tx", "BEGIN TRAN\nINSERT INTO t VALUES (1)\nGO\nSET SHOWPLAN_TEXT ON\nGO\nCOMMIT", openTx, 0,
			[]int{1},
		},
		{
			// Without the error, QUIT would be the name of the column.
			"quit", "INSERT INTO t VALUES (1)\nGO\nSELECT 1\nQUIT\nGO\nINSERT INTO t VALUES (2)",
			`s.sql:6: statement 3 failed (2 completed): client command "QUIT" is not supported`, 1, nil,
		},
		{
			"in_tx", "BEGIN TRAN\nGO\nINSERT INTO t VALUES (1)\nGO\nSELECT * FROM nope",
			"s.sql:7: statement 4 failed (3 completed): mssql: Invalid object name 'nope'. (208)", 0, nil,
		},
		{"open_tx", "BEGIN TRAN; INSERT INTO t VALUES (1)", openTx, 0, nil},
		{"open_nested_tx", "BEGIN TRAN\nGO 2\nINSERT INTO t VALUES (1)\nGO\nCOMMIT", openTx, 0, nil},
		{"open_implicit_tx", "SET IMPLICIT_TRANSACTIONS ON\nGO\nINSERT INTO t VALUES (1)", openTx, 0, nil},
		{
			"xact_abort", "SET XACT_ABORT ON\nBEGIN TRAN\nINSERT INTO t VALUES (1)\nSELECT 1/0 AS a\nCOMMIT",
			"s.sql:6: statement 2 failed (1 completed): ERROR 8134: mssql: Divide by zero error encountered. (8134)", 0,
			[]int{0},
		},
		{
			// The batch handles its error, but the transaction can't be committed.
			"doomed_tx", "SET XACT_ABORT ON\nBEGIN TRAN\nINSERT INTO t VALUES (1)\nGO\n" +
				"BEGIN TRY RAISERROR('a', 16, 1) END TRY BEGIN CATCH SELECT XACT_STATE() AS x END CATCH\nGO\nSELECT 1 AS a",
			"s.sql:7: statement 3 failed (2 completed): ERROR 3998: mssql: Uncommittable transaction is detected at the " +
				"end of the batch. The transaction is rolled back. (3998)", 0,
			[]int{1},
		},
		{
			"client_command", "INSERT INTO t VALUES (1)\nGO\nINSERT INTO t VALUES (2)\n:setvar a 1",
			`s.sql:6: statement 3 failed (2 completed): client command ":setvar" is not supported`, 1, nil,
		},
		{
			"invalid_go", "INSERT INTO t VALUES (1)\nGO x", `s.sql:4: statement 2 failed (1 completed): invalid GO line: "GO x"`,
			0, nil,
		},
		{
			"not_utf8", "INSERT INTO t VALUES (1)\nGO\n-- \ufffd\nSELECT 1 AS a\nSELECT 'caf\xe9' AS b",
			"s.sql:7: statement 3 failed (2 completed): input is not UTF-8 SQL text", 1, nil,
		},
		{
			"unterminated", "INSERT INTO t VALUES (1)\nGO\nSELECT 'a\nGO",
			"s.sql:5: statement 3 failed (2 completed): unterminated quote", 1, nil,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := st.exec(t, tc.script)
			require.EqualError(t, err, tc.want)
			require.Equal(t, tc.wantRows, st.rowCount(t))
			require.Equal(t, tc.wantResults, st.recCounts())
			require.Equal(t, len(tc.wantResults), got.Results)
		})
	}
}

// TestExecScript_LostConnection verifies that a script fails if its connection ends,
// and that its transaction is then undone.
func TestExecScript_LostConnection(t *testing.T) {
	st := newScriptTest(t)

	// RAISERROR with a severity of 20 or more ends the connection.
	_, err := st.exec(t, "BEGIN TRAN\nINSERT INTO t VALUES (1)\nGO\n"+
		"SELECT 1 AS a\nRAISERROR('fatal', 20, 1) WITH LOG\nGO\nCOMMIT")
	require.ErrorContains(t, err, "s.sql:7: statement 3 failed (2 completed): ERROR 50000: mssql: fatal (50000)\n")
	require.Equal(t, []int{1}, st.recCounts())
	require.Equal(t, int64(0), st.rowCount(t))

	// Here, another connection ends it.
	time.AfterFunc(3*time.Second, func() {
		_, _ = st.db.ExecContext(st.th.Context, "DECLARE @s VARCHAR(20) = (SELECT 'KILL ' + CAST(session_id AS VARCHAR) "+
			"FROM sys.dm_exec_requests WHERE wait_type = 'WAITFOR' AND database_id = DB_ID('"+st.name+"')); EXEC(@s)")
	})
	_, err = st.exec(t, "BEGIN TRAN\nINSERT INTO t VALUES (1)\nGO\n"+
		"RAISERROR('first', 11, 1)\nWAITFOR DELAY '00:00:20'\nGO\nCOMMIT")
	require.ErrorContains(t, err, "s.sql:6: statement 3 failed (2 completed): ERROR 50000: mssql: first (50000)\n")
	require.Equal(t, int64(0), st.rowCount(t))
}

// TestExecScript_NoExecSettings verifies that a script can end with a setting with
// which the server doesn't answer queries. TestExecScript_Error has scripts that also
// leave a transaction open.
func TestExecScript_NoExecSettings(t *testing.T) {
	th, _, _, grip, _ := testh.NewWith(t, sakila.MS)
	for _, settings := range [][]string{
		{"NOEXEC"},
		{"PARSEONLY"},
		{"FMTONLY"},
		{"SHOWPLAN_ALL"},
		{"SHOWPLAN_TEXT"},
		{"SHOWPLAN_XML"},
		{"STATISTICS PROFILE"},
		{"STATISTICS XML"},
		{"SHOWPLAN_XML", "NOEXEC", "FMTONLY", "PARSEONLY"},
	} {
		t.Run(strings.Join(settings, "_"), func(t *testing.T) {
			for begin, want := range map[string]string{
				"BEGIN TRAN\nCOMMIT": "",
				"BEGIN TRAN":         "s.sql: transaction not committed",
			} {
				st := &scriptTest{th: th, grip: grip}
				res, err := libsq.ExecScript(th.Context, grip,
					strings.NewReader(begin+"\nGO\nSET "+strings.Join(settings, " ON\nGO\nSET ")+" ON"), st.opts())
				if want == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, want)
				}
				require.Equal(t, 1+len(settings), res.Stmts)
			}
		})
	}
}

// TestExecScript_TriggerResult verifies that the rows that a trigger returns don't
// count as affected.
func TestExecScript_TriggerResult(t *testing.T) {
	st := newScriptTest(t)

	const trigger = "CREATE TRIGGER r ON t AFTER INSERT, UPDATE AS " +
		"SELECT 1 AS a UNION ALL SELECT 2 UNION ALL SELECT 3\nGO\n"
	for script, want := range map[string]int64{
		"INSERT INTO t VALUES (1), (2)": 2,
		"DECLARE @a TABLE (a INT)\nGO\nCREATE TABLE #u (a INT)\nGO\n" +
			"INSERT INTO t OUTPUT inserted.a INTO #u VALUES (1), (2)": 2,
		"INSERT INTO t VALUES (1), (2)\nGO\nUPDATE t SET a = 3 WHERE a = 1": 3,
	} {
		res, err := st.exec(t, trigger+script)
		require.NoError(t, err)
		require.Equal(t, want, res.Affected, script)
		for _, n := range st.recCounts() {
			require.Equal(t, 3, n)
		}
	}
}

// TestExecScript_FetchColumns verifies that the results of a FETCH don't have the
// column that the server adds for the client.
func TestExecScript_FetchColumns(t *testing.T) {
	th, _, _, grip, _ := testh.NewWith(t, sakila.MS)
	st := &scriptTest{th: th, grip: grip}
	_, err := libsq.ExecScript(th.Context, grip, strings.NewReader(
		"DECLARE c SCROLL CURSOR FOR SELECT 'x' AS a, 2 AS ROWSTAT; OPEN c; FETCH c; FETCH LAST FROM c\nGO\n"+
			"SELECT 'x' AS a, 2 AS ROWSTAT ORDER BY a OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY",
	), st.opts())
	require.NoError(t, err)
	require.Len(t, st.sinks, 3)
	for _, sink := range st.sinks {
		require.Equal(t, []string{"a", "ROWSTAT"}, sink.RecMeta.MungedNames())
		require.Equal(t, record.Record{"x", int64(2)}, sink.Recs[0])
	}
}

// TestExecScript_NoSessionLeak verifies that what a script sets for its session
// doesn't affect other queries.
func TestExecScript_NoSessionLeak(t *testing.T) {
	st := newScriptTest(t)

	const state = "SELECT CONCAT(DB_NAME(), ' ', @@DATEFIRST, ' ', @@OPTIONS, ' ', @@TRANCOUNT, ' ', " +
		"OBJECT_ID('tempdb..#x'))"
	getState := func() (s string) {
		require.NoError(t, st.db.QueryRowContext(st.th.Context, state).Scan(&s))
		return s
	}
	want := getState()
	for range 3 {
		_, err := st.exec(t, "SET DATEFIRST 3; SET NOCOUNT ON; SET IMPLICIT_TRANSACTIONS ON; SET XACT_ABORT ON\nGO\n"+
			"CREATE TABLE #x (a INT); INSERT INTO t VALUES (1)")
		require.EqualError(t, err, "s.sql: transaction not committed")
		require.Equal(t, want, getState())
	}
}

// TestExecScript_BatchAsWritten verifies that the server gets a batch with its
// comments, which it stores with a procedure.
func TestExecScript_BatchAsWritten(t *testing.T) {
	st := newScriptTest(t)

	const proc = "\r\n-- It's the header.\r\n/* b */ CREATE PROCEDURE p AS\r\n  SELECT 'a;\nGO\n' AS a -- c\r\n\n-- d\n"
	_, err := st.exec(t, proc+"GO -- e\nEXEC p")
	require.NoError(t, err)
	require.Equal(t, []int{1}, st.recCounts())

	var got string
	require.NoError(t, st.db.QueryRowContext(st.th.Context,
		"SELECT definition FROM "+st.name+".sys.sql_modules").Scan(&got))
	require.Equal(t, proc, got)
}

// failingRecordSink is an output.RecordWriter that can't write records.
type failingRecordSink struct{ testh.RecordSink }

func (*failingRecordSink) WriteRecords(context.Context, []record.Record) error {
	return errors.New("disk full")
}

// TestExecScript_WriterError verifies that a script ends promptly if a result can't
// be written, and that a transaction in the script then undoes its changes.
func TestExecScript_WriterError(t *testing.T) {
	st := newScriptTest(t)

	opts := st.opts()
	opts.NewRecordWriter = func(int) (libsq.RecordWriter, error) {
		return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
	}
	start := time.Now()
	_, err := libsq.ExecScript(st.th.Context, st.grip, strings.NewReader("USE "+st.name+"\nGO\n"+
		"CREATE TABLE t (a INT)\nGO\nBEGIN TRAN\nINSERT INTO t VALUES (1)\nGO\n"+
		"SELECT TOP 9000 1 AS a FROM sys.all_columns; WAITFOR DELAY '00:00:20'"), opts)
	require.ErrorContains(t, err, "disk full")
	require.Less(t, time.Since(start), 15*time.Second)
	require.Equal(t, int64(0), st.rowCount(t))
}

// TestExecScript_Cancel verifies that a script can be canceled while the server is
// at work on a batch.
func TestExecScript_Cancel(t *testing.T) {
	st := newScriptTest(t)

	for name, script := range map[string]string{
		"no_result":    "WAITFOR DELAY '00:00:20'",
		"after_result": "SELECT 1 AS a; WAITFOR DELAY '00:00:20'",
		"after_error":  "RAISERROR('a', 11, 1); WAITFOR DELAY '00:00:20'",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			time.AfterFunc(2*time.Second, cancel)
			start := time.Now()
			_, err := libsq.ExecScript(ctx, st.grip, strings.NewReader("BEGIN TRAN\nGO\n"+script), st.opts())
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, "s.sql:3: statement 2 interrupted (1 completed): context canceled")
			require.Less(t, time.Since(start), 15*time.Second)
		})
	}
}

// batchResults is what the server returns for a batch in which each query returns
// one record.
type batchResults struct {
	vals []string // The values of all the records.
	goes int      // The number of columns that are named GO.
}

func queryBatch(ctx context.Context, db *sql.DB, batch string) (res batchResults, err error) {
	rows, err := db.QueryContext(ctx, batch)
	if err != nil {
		return res, err
	}
	defer func() { _ = rows.Close() }()
	for {
		cols, err := rows.Columns()
		if err != nil {
			return res, err
		}
		for _, col := range cols {
			if strings.EqualFold(col, "GO") {
				res.goes++
			}
		}
		for rows.Next() {
			vals := make([]string, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err = rows.Scan(ptrs...); err != nil {
				return res, err
			}
			res.vals = append(res.vals, vals...)
		}
		if !rows.NextResultSet() {
			return res, rows.Err()
		}
	}
}

// TestSplitter_MatchesSQLServer verifies that the splitter reads quotes and comments
// as the server does. GO means nothing to the server, so it takes the one in
// "SELECT 1\nGO\nSELECT 2" as the name of the column. That's how this knows which of
// a script's GO lines are SQL, instead of part of a string, name or comment.
func TestSplitter_MatchesSQLServer(t *testing.T) {
	th, _, _, _, db := testh.NewWith(t, sakila.MS)

	// Any of the noise can make the script invalid, or put what follows it in quotes
	// or in a comment. The rest is always valid.
	noise := []string{
		"'", `"`, "[", "]", "''", `""`, "]]", "--", "-", "/*", "*/", "/", "*", `\`, `\'`, ";", "\r", "\n", "(", ")", "$", "#",
		"@", "N", "`",
	}
	values := []string{
		"1", "'a'", "'a\nGO\n'", "'a''\nGO\n'", `'\'`, "'--'", "'/*'", "'*/'", "'[\"'", "N'\nGO\n'", "''", "''''",
		"1 AS [a\nGO\n]",
		"1 AS [a]]\nGO\n]", "1 AS [--]", "1 AS ['\"]", "1 AS [a\"\nGO\n]", "1 AS \"a\nGO\n\"", "1 AS \"a\"\"\nGO\n\"",
		"1 AS \"'\"",
		"1 AS \"]\nGO\n\"", "1--\n", "1 - -1", "(1)", "1 AS a$b", "1 AS a#", "2/1", "2*1", "0x", "$1",
	}
	gaps := []string{
		" ", "\n", "\r\n", "\t", "\v", "\f", "\u00a0", "\u3000", " -- a\n", " -- '\n", " -- /*\n", " -- a\r", "/* a */",
		"/*\nGO\n*/",
		"/* ' */", "/* -- */", "/* /* */\nGO\n*/", "/**/", "/***/", "/*/ */", "/* \" [ */",
	}
	goLines := []string{
		"\nGO\n", "\nGO\n", "\ngo\r\n", "\n  Go\t\n", "\nGO -- '\n", "\n\u00a0GO\u00a0\n", "\n/* ' */ GO\n", "\n/*\n*/GO\n",
	}
	seps := []string{"\n", ";", " ", ";;\n", " -- GO\n"}
	rnd := rand.New(rand.NewPCG(430, 5))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }
	randomScript := func() string {
		var sb strings.Builder
		for range 1 + rnd.IntN(4) {
			sb.WriteString(pick(gaps) + "SELECT" + pick(gaps) + pick(values))
			for range rnd.IntN(3) {
				sb.WriteString(pick(gaps))
				if rnd.IntN(4) == 0 {
					sb.WriteString(pick(noise) + pick(gaps))
				}
				sb.WriteString("," + pick(gaps) + pick(values))
			}
			sb.WriteString(pick(gaps))
			if rnd.IntN(3) == 0 {
				sb.WriteString(pick(seps))
			} else {
				sb.WriteString(", 9" + pick(goLines))
			}
		}
		return sb.String()
	}

	var valid, multi int
	for range 1000 {
		script := randomScript()
		want, err := queryBatch(th.Context, db, script)
		if err != nil || len(want.vals) == 0 {
			continue
		}
		valid++
		if want.goes > 1 {
			multi++
		}

		sp := sqlsplit.New(strings.NewReader(script), sqlsplit.SQLServer())
		var got batchResults
		var batches int
		for ; ; batches++ {
			batch, err := sp.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err, "%q", script)
			res, err := queryBatch(th.Context, db, batch.Text)
			require.NoError(t, err, "%q in %q", batch.Text, script)
			require.Zero(t, res.goes, "%q in %q", batch.Text, script)
			got.vals = append(got.vals, res.vals...)
		}
		require.Equal(t, want.vals, got.vals, "%q", script)
		require.GreaterOrEqual(t, batches, want.goes, "%q", script)
		require.LessOrEqual(t, batches, want.goes+1, "%q", script)
	}
	t.Logf("%d valid scripts, %d with several GO lines", valid, multi)
	require.Greater(t, valid, 200)
	require.Greater(t, multi, 100)
}

// TestExecStmt tests statements that run by themselves, and not in a script.
func TestExecStmt(t *testing.T) {
	tu.SkipShort(t, true)
	st := newScriptTest(t)
	for _, tc := range []struct {
		stmt     string
		affected int64
		wantRecs []int // The number of records in each result.
	}{
		{"CREATE TABLE tbl(a INT)", 0, nil},
		{"INSERT INTO tbl VALUES (1), (2)", 2, nil},
		{"SELECT 1 AS x; SELECT 2 AS y", 0, []int{1, 1}},
		{"INSERT INTO tbl VALUES (3); SELECT a FROM tbl", 1, []int{3}},
		{"DELETE FROM tbl OUTPUT deleted.a WHERE a = 3", 1, []int{1}},
		{"(SELECT 1 AS x)", 0, []int{1}},
		{"RETURN", 0, nil},
		{"EXEC('INSERT INTO tbl VALUES (3)')", 1, nil},
		{"EXEC('SET NOCOUNT ON; INSERT INTO tbl VALUES (3)')", dialect.RowsAffectedUnsupported, nil},
		{"UPDATE tbl SET a = 4 WHERE a = 99", 0, nil},
		{"WITH [statistics] AS (SELECT a FROM tbl) UPDATE [statistics] SET a = 1 WHERE a = 1", 1, nil},
		{"SELECT a INTO tbl2 FROM tbl", 4, nil},
		{"TRUNCATE TABLE tbl2", dialect.RowsAffectedUnsupported, nil},
	} {
		got, sinks, err := st.th.ExecStmt(st.grip, strings.ReplaceAll(tc.stmt, "tbl", st.name+".dbo.t"))
		require.NoError(t, err, tc.stmt)
		require.Equal(t, libsq.StmtResult{Results: len(tc.wantRecs), Affected: tc.affected}, got, tc.stmt)
		var recs []int
		for _, sink := range sinks {
			recs = append(recs, len(sink.Recs))
		}
		require.Equal(t, tc.wantRecs, recs, tc.stmt)
	}
	require.Equal(t, int64(4), st.rowCount(t))
}
