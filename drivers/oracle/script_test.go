package oracle_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	rand "math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// scriptTest runs scripts whose objects have names that start with tbl.
type scriptTest struct {
	th    *testh.Helper
	grip  driver.Grip
	db    *sql.DB
	tbl   string // The name that replaces tbl.
	sinks []*testh.RecordSink

	// onQuery, if non-nil, is called before each statement that can return rows.
	onQuery func()
}

func newScriptTest(t *testing.T) *scriptTest {
	t.Helper()
	th, _, _, grip, db := testh.NewWith(t, sakila.Ora)
	st := &scriptTest{th: th, grip: grip, db: db, tbl: strings.ToUpper(stringz.UniqTableName("script"))}
	t.Cleanup(func() {
		_, err := db.ExecContext(context.WithoutCancel(th.Context), `BEGIN
  FOR o IN (SELECT object_type, object_name FROM user_objects WHERE object_name LIKE '`+st.tbl+`%'
      AND object_type IN ('TABLE', 'VIEW', 'PROCEDURE', 'FUNCTION', 'PACKAGE', 'TYPE') ORDER BY object_type) LOOP
    EXECUTE IMMEDIATE 'DROP ' || o.object_type || ' ' || o.object_name;
  END LOOP;
END;`)
		require.NoError(t, err)
	})
	return st
}

// exec runs script, and collects the results in st.sinks.
func (st *scriptTest) exec(ctx context.Context, script string) (libsq.ScriptResult, error) {
	script = strings.ReplaceAll(script, "tbl", st.tbl)
	return libsq.ExecScript(ctx, st.grip, strings.NewReader(script), libsq.ScriptOpts{
		Name: "s.sql",
		NewRecordWriter: func(int) (libsq.RecordWriter, error) {
			if st.onQuery != nil {
				st.onQuery()
			}
			sink := &testh.RecordSink{}
			st.sinks = append(st.sinks, sink)
			return output.NewRecordWriterAdapter(ctx, sink), nil
		},
	})
}

func (st *scriptTest) rowCount(t *testing.T) (n int) {
	t.Helper()
	require.NoError(t, st.db.QueryRowContext(st.th.Context, "SELECT count(*) FROM "+st.tbl).Scan(&n))
	return n
}

func TestExecScript(t *testing.T) {
	t.Parallel()

	const create = "CREATE TABLE tbl(a NUMBER(9) PRIMARY KEY, b VARCHAR2(4000));\n"
	const insert = "INSERT INTO tbl SELECT 1, 'x;' FROM dual UNION ALL SELECT 2, 'y' FROM dual;\n"
	const query = "SELECT b FROM tbl ORDER BY a;\n"
	testCases := []struct {
		name         string
		script       string
		wantStmts    int
		wantAffected int64
		wantRows     int      // The number of rows that tbl has after the script.
		wantResults  []string // The rows of each result.
	}{
		{"commit", insert + query + "COMMIT;", 4, 2, 2, []string{"[[x;] [y]]"}},
		{"rollback", insert + "ROLLBACK;\n" + query, 4, 2, 0, []string{"[]"}},
		{
			"savepoint", insert + "SAVEPOINT a;\nDELETE FROM tbl;\nROLLBACK TO a;\n" + query + "COMMIT;", 7, 4, 2,
			[]string{"[[x;] [y]]"},
		},
		{"ddl_commits", insert + "COMMENT ON TABLE tbl IS 'a;'; ROLLBACK;", 4, 2, 2, nil},
		{
			"affected", insert + "UPDATE tbl SET b = 'z' WHERE a = 9; UPDATE tbl SET b = 'z';\n" +
				"MERGE INTO tbl t USING (SELECT 2 AS a FROM dual UNION ALL SELECT 3 FROM dual) s ON (t.a = s.a)\n" +
				"WHEN MATCHED THEN UPDATE SET b = 'm' WHEN NOT MATCHED THEN INSERT (a) VALUES (s.a);\n" +
				"BEGIN DELETE FROM tbl WHERE a = 1; END;\n/\nCOMMIT; TRUNCATE TABLE tbl;",
			8, 6, 0, nil,
		},
		{
			"queries", "SELECT q'[it's;]' AS a FROM dual; (SELECT 2 AS a FROM dual)\n/\n" +
				"WITH q AS (SELECT 3 AS a FROM dual) SELECT a FROM q;\n" +
				"WITH FUNCTION f RETURN NUMBER IS BEGIN DELETE FROM tbl; RETURN 4; END; SELECT 4 AS a FROM dual\n/",
			5, 0, 0,
			[]string{"[[it's;]]", "[[2]]", "[[3]]", "[[4]]"},
		},
		{
			"no_params", "SELECT 'a&b:c' AS a FROM dual; INSERT INTO tbl VALUES (1, ':x &y ?'); COMMIT;", 4, 1, 1,
			[]string{"[[a&b:c]]"},
		},
		{
			"trigger", "CREATE TRIGGER tbl_tr BEFORE INSERT ON tbl FOR EACH ROW\nBEGIN\n  -- a;\n\n" +
				"  :new.b := :new.b || CASE :new.a WHEN 1 THEN ';' END;\nEND;\n/\n" + insert + query + "COMMIT;",
			5, 2, 2,
			[]string{"[[x;;] [y]]"},
		},
		{
			"plsql", "CREATE PACKAGE tbl_pkg AS\n  FUNCTION f(n NUMBER) RETURN NUMBER;\nEND;\n/\n" +
				"CREATE OR REPLACE PACKAGE BODY tbl_pkg AS\n  FUNCTION f(n NUMBER) RETURN NUMBER IS\n" +
				"  BEGIN\n    RETURN n\n      / 2;\n  END;\nEND;\n/\nCREATE TYPE tbl_t AS OBJECT (a NUMBER)\n/\n" +
				"SELECT tbl_pkg.f(4) AS a FROM dual;\n<<lbl>>\nBEGIN\n  INSERT INTO tbl VALUES (1, 'a');\n  COMMIT;\nEND;",
			6, dialect.RowsAffectedUnsupported, 1,
			[]string{"[[2]]"},
		},
		{
			"implicit_results", "DECLARE\n  c SYS_REFCURSOR;\nBEGIN\n  OPEN c FOR SELECT 1 AS a FROM dual;\n" +
				"  DBMS_SQL.RETURN_RESULT(c);\n  OPEN c FOR SELECT 'x' AS b, 2 AS c FROM dual;\n" +
				"  DBMS_SQL.RETURN_RESULT(c);\nEND;\n/\nBEGIN NULL; END;\n/",
			3, dialect.RowsAffectedUnsupported, 0,
			[]string{"[[1]]", "[[x 2]]"},
		},
		{
			// A session setting applies to the statements after it.
			"session", "ALTER SESSION SET NLS_DATE_FORMAT = 'YYYY;MM;DD';\n" +
				"SELECT TO_CHAR(DATE '2026-01-02') AS a FROM dual;",
			3, 0, 0,
			[]string{"[[2026;01;02]]"},
		},
		{
			// Then every query starts a transaction, even one of sq's own.
			"serializable", "ALTER SESSION SET ISOLATION_LEVEL = SERIALIZABLE;\nCREATE PROCEDURE tbl_p AS\n" +
				"BEGIN\n  NULL;\nEND;\n/\n" + insert + query + "COMMIT;",
			6, 2, 2,
			[]string{"[[x;] [y]]"},
		},
		{
			"read_only", "SET TRANSACTION READ ONLY; SELECT 1 AS a FROM dual; COMMIT;", 4, 0, 0,
			[]string{"[[1]]"},
		},
		{
			// The body still has an error.
			"compiled_specification", "CREATE PACKAGE tbl_k AS\n  PROCEDURE p;\nEND;\n/\nBEGIN\n" +
				"  EXECUTE IMMEDIATE 'CREATE PACKAGE BODY tbl_k AS nope; END;';\nEXCEPTION WHEN OTHERS THEN NULL;\nEND;\n/\n" +
				"ALTER PACKAGE tbl_k COMPILE SPECIFICATION;\nALTER PACKAGE tbl_k COMPILE DEBUG SPECIFICATION;",
			5, dialect.RowsAffectedUnsupported, 0, nil,
		},
		{
			// It has errors at first, but not at the end.
			"compiled_later", "CREATE PROCEDURE tbl_p AS\nBEGIN\n  tbl_p2;\nEND;\n/\n" +
				"CREATE PROCEDURE tbl_p2 AS\nBEGIN\n  NULL;\nEND;\n/\nALTER PROCEDURE tbl_p COMPILE;",
			4, 0, 0, nil,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.NoError(t, err)
			require.Equal(t, tc.wantStmts, got.Stmts)
			require.Equal(t, tc.wantAffected, got.Affected)
			require.Equal(t, tc.wantRows, st.rowCount(t))

			var results []string
			for _, sink := range st.sinks {
				rows := make([][]any, len(sink.Recs))
				for i, rec := range sink.Recs {
					rows[i] = rec
				}
				results = append(results, fmt.Sprint(rows))
			}
			require.Equal(t, tc.wantResults, results)
			require.Equal(t, len(tc.wantResults), got.Results)

			// What the script did to its session doesn't affect others.
			var date string
			require.NoError(t, st.db.QueryRowContext(st.th.Context,
				"SELECT TO_CHAR(DATE '2026-01-02') FROM dual").Scan(&date))
			require.NotContains(t, date, ";")
		})
	}
}

func TestExecScript_Error(t *testing.T) {
	t.Parallel()

	const create = "CREATE TABLE tbl(a NUMBER(9) PRIMARY KEY);\n"
	const insert = "INSERT INTO tbl VALUES (1);\n"
	const notCommitted = "s.sql: transaction not committed"
	testCases := []struct {
		name        string
		script      string
		want        string // The start of the error.
		wantErr     string // More of the error.
		wantRows    int    // The number of rows that tbl has after the script.
		wantResults int
	}{
		{"not_committed", insert, notCommitted, "", 0, 0},
		{"not_committed_block", "BEGIN INSERT INTO tbl VALUES (1); END;\n/\n", notCommitted, "", 0, 0},
		{"not_committed_savepoint", "COMMIT; SAVEPOINT a;", notCommitted, "", 0, 0},
		{
			"not_committed_serializable", "ALTER SESSION SET ISOLATION_LEVEL = SERIALIZABLE;\n" + insert,
			notCommitted, "", 0, 0,
		},
		{"not_committed_read_only", "SET TRANSACTION READ ONLY;", notCommitted, "", 0, 0},
		{"not_committed_partly", insert + "COMMIT; INSERT INTO tbl VALUES (2);", notCommitted, "", 1, 0},
		{
			"stmt", insert + "COMMIT;\nINSERT INTO tbl VALUES (2);\n/* a;\n*/ INSERT INTO tbl\nVALUES (1);\nDROP TABLE tbl;",
			"s.sql:6: statement 5 failed (4 completed): ", "ORA-00001", 1, 0,
		},
		{
			"query", "SELECT 1 FROM dual;\n\nSELECT nope FROM tbl;",
			"s.sql:4: statement 3 failed (2 completed): ", "ORA-00904", 0, 1,
		},
		{
			// Oracle's error has a line too, which is that in the block.
			"block", insert + "DECLARE\n  n NUMBER;\nBEGIN\n  n := 1 / 0;\nEND;\n/\n",
			"s.sql:3: statement 3 failed (2 completed): ", "at line 4", 0, 0,
		},
		{"param", "INSERT INTO tbl VALUES (:a);", "s.sql:2: statement 2 failed (1 completed): ", "ORA-01008", 0, 0},
		{
			"run_again", insert + "/\nCOMMIT;",
			`s.sql:3: statement 3 failed (2 completed): "/" would run the previous statement again`, "", 0, 0,
		},
		{
			"sqlplus", insert + "SET ECHO OFF\nCOMMIT;",
			`s.sql:3: statement 3 failed (2 completed): client command "SET ECHO" is not supported`, "", 0, 0,
		},
		{
			"compile_procedure", "CREATE PROCEDURE tbl_p AS\nBEGIN\n  nope;\nEND;\n/\n" + insert + "COMMIT;",
			"s.sql: 4 statements completed: procedure tbl_P has compilation errors: line 3: PLS-00201: ", "NOPE", 1, 0,
		},
		{
			"compile_body", "CREATE PACKAGE tbl_k AS\n  a NUMBER;\nEND;\n/\n" +
				"CREATE PACKAGE BODY tbl_k AS\n  b nope;\nEND;\n/\nCREATE OR REPLACE FUNCTION tbl_f RETURN nope AS BEGIN\n",
			"s.sql: 4 statements completed: package body tbl_K has compilation errors: line 2: PLS-00201: ", "NOPE", 0, 0,
		},
		{
			"compile_later_body", "CREATE PACKAGE tbl_k AS\n  a NUMBER;\nEND;\n/\nBEGIN\n" +
				"  EXECUTE IMMEDIATE 'CREATE PACKAGE BODY tbl_k AS nope; END;';\nEXCEPTION WHEN OTHERS THEN NULL;\nEND;\n/\n" +
				"ALTER PACKAGE tbl_k COMPILE;",
			"s.sql: 4 statements completed: package body tbl_K has compilation errors: ", "PLS-", 0, 0,
		},
		{
			"compile_trigger", "CREATE TRIGGER tbl_t BEFORE INSERT ON tbl FOR EACH ROW BEGIN :new.b := 1; END;",
			"s.sql: 2 statements completed: trigger tbl_T has compilation errors: line 1: PLS-00049: ", "NEW.B", 0, 0,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.Error(t, err)
			want := strings.ReplaceAll(tc.want, "tbl", st.tbl)
			require.True(t, strings.HasPrefix(err.Error(), want), "got: %s", err)
			require.ErrorContains(t, err, tc.wantErr)
			require.Equal(t, tc.wantRows, st.rowCount(t))
			require.Equal(t, tc.wantResults, got.Results)
		})
	}
}

// TestExecSQL_CompileErrors verifies that a statement without a script fails if it
// compiles something that has errors.
func TestExecSQL_CompileErrors(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	for _, tc := range []struct{ stmt, wantErr string }{
		{"CREATE PROCEDURE tbl_p AS\nBEGIN\n  nope;\nEND;", "procedure tbl_P has compilation errors: line 3: PLS-00201: "},
		{"ALTER PROCEDURE tbl_p COMPILE", "procedure tbl_P has compilation errors: line 3: PLS-00201: "},
		// Only the errors of what the statement compiles matter.
		{"CREATE TABLE tbl(a NUMBER)", ""},
		{"CREATE FUNCTION tbl_f RETURN NUMBER AS BEGIN RETURN 1; END;", ""},
		{"CREATE OR REPLACE PROCEDURE tbl_p AS BEGIN NULL; END;", ""},
		{"ALTER PROCEDURE tbl_p COMPILE", ""},
	} {
		_, err := libsq.ExecSQL(st.th.Context, st.grip, nil, strings.ReplaceAll(tc.stmt, "tbl", st.tbl))
		if tc.wantErr == "" {
			require.NoError(t, err, tc.stmt)
			continue
		}
		want := strings.ReplaceAll(tc.wantErr, "tbl", st.tbl)
		require.Error(t, err, tc.stmt)
		require.True(t, strings.HasPrefix(err.Error(), want), "got: %s", err)
	}
}

// TestExecScript_Cancel verifies that sq stops waiting for a statement promptly
// when the script is canceled, and that what it didn't commit is rolled back.
func TestExecScript_Cancel(t *testing.T) {
	t.Parallel()

	const slowQuery = "SELECT count(*) AS n FROM all_objects a, all_objects b, all_objects c;"
	for name, script := range map[string]string{
		"query": slowQuery,
		"exec":  "INSERT INTO tbl " + slowQuery,
		"block": "BEGIN\n  LOOP NULL; END LOOP;\nEND;",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			_, err := st.exec(st.th.Context, "CREATE TABLE tbl(a NUMBER);")
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			var start time.Time
			st.onQuery = sync.OnceFunc(func() {
				start = time.Now()
				time.AfterFunc(time.Second, cancel)
			})
			// The SELECT starts the timer, once sq has connected.
			_, err = st.exec(ctx, "INSERT INTO tbl VALUES (1);\nSELECT 1 AS a FROM dual;\n"+script)
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, "s.sql:3: statement 3 interrupted (2 completed)")
			require.Less(t, time.Since(start), 10*time.Second)
			require.Zero(t, st.rowCount(t))
		})
	}
}

// TestSplitter_MatchesOracle makes random statements, and joins those that Oracle
// can run into scripts. It verifies that the splitter returns the same statements.
func TestSplitter_MatchesOracle(t *testing.T) {
	t.Parallel()

	th, _, _, _, db := testh.NewWith(t, sakila.Ora)

	// Any of the noise can make the statement invalid, or put what follows it in
	// quotes or in a comment. The rest is always valid.
	noise := []string{
		"'", `\`, `\'`, `"`, "`", "[", "]", "(", ")", "-", "--", "#", "/*", "*/", "/", "*", "$", "$$", "q'", "nq'[", "q'!",
		"@", "?", "x", "n", "\r", "\n", "é", "\u00a0", "\u3000", "\v", ";", "!'", "]'",
	}
	values := []string{
		"1", "'a;b'", "';'';'", `'a\'`, `'"'`, "'--'", "'/*'", "'*/'", "N'a;'", `1 AS "a;b"`, `1 AS "a'b"`, "1 AS é",
		"1 AS a$b#", "5-1", "1--;\n+1", "1/*;*/+1", "(1)", "(SELECT ';' FROM dual)", "4/2", "4\n/2", "4/\n2", "1.5e3",
		"q'[it's;]'", "Q'{a}'};}'", "q'<';>'", "q'(;'))'", "nq'!it's;!'", "Nq'é;'é'", "q'a;'a'", "q''';''", "q'\";'\"'",
		"q'-;-'", "1 AS q", "1 AS nq", "CASE 1 WHEN 1 THEN ';' END", "DATE '2026-01-02'", "'a' || ';'", "'a\n\n;b'",
	}
	gaps := []string{
		" ", "\n", "\n\n", "\r", "\f", "\t", "\v", "\u3000", " -- a;\n", " -- ';\r;\n", " --;\u2028'\n", "/* a; ' */",
		"/**/", "/***/", "/* /* ; */", "/*+ a; */",
	}
	ends := []string{
		";", ";", ";\n", ";;", "; -- a;\n", ";/* ; */", "; ;\n",
		"\n/\n", "\n / \t\r\n", "\n\n/\n;", "-- a;\n/\n",
	}
	rnd := rand.New(rand.NewPCG(430, 6))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }

	const numStmts = 2000
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	var valid []string
	for range numStmts {
		var sb strings.Builder
		sb.WriteString("SELECT" + pick(gaps) + pick(values))
		for range rnd.IntN(4) {
			if rnd.IntN(4) == 0 {
				sb.WriteString(pick(noise))
			}
			sb.WriteString(pick(gaps) + "," + pick(gaps) + pick(values))
		}
		sb.WriteString("\nFROM dual")
		stmt := sb.String()

		// If the end is in quotes or in a comment, the statement isn't valid.
		rows, err := conn.QueryContext(th.Context, stmt)
		if err != nil {
			continue
		}
		require.NoError(t, rows.Close())
		valid = append(valid, stmt)
	}
	t.Logf("%d of %d statements are valid", len(valid), numStmts)
	require.Greater(t, len(valid), numStmts/2)

	for want := valid; len(want) > 0; {
		n := min(len(want), 1+rnd.IntN(4))
		var script strings.Builder
		for _, stmt := range want[:n] {
			script.WriteString(stmt + pick(ends))
		}
		sp := sqlsplit.New(strings.NewReader(script.String()), sqlsplit.Oracle())
		for _, stmt := range want[:n] {
			got, err := sp.Next()
			require.NoError(t, err, "%q", script.String())
			require.Equal(t, stmt, got.Text, "%q", script.String())
		}
		_, err := sp.Next()
		require.True(t, errors.Is(err, io.EOF), "%q", script.String())
		want = want[n:]
	}
}

// TestExecStmt tests statements that run by themselves, and not in a script.
func TestExecStmt(t *testing.T) {
	st := newScriptTest(t)
	for _, tc := range []struct {
		stmt     string
		affected int64
		wantRecs []int // The number of records in each result.
	}{
		{"CREATE TABLE tbl(a NUMBER(9))", 0, nil},
		{"INSERT INTO tbl VALUES (1)", 1, nil},
		{"SELECT a FROM tbl;", 0, []int{1}},
		{"(SELECT 1 AS x FROM dual)", 0, []int{1}},
		{"<<a>> BEGIN NULL; END;", dialect.RowsAffectedUnsupported, nil},
	} {
		got, sinks, err := st.th.ExecStmt(st.grip, strings.ReplaceAll(tc.stmt, "tbl", st.tbl))
		require.NoError(t, err, tc.stmt)
		require.Equal(t, libsq.StmtResult{Results: len(tc.wantRecs), Affected: tc.affected}, got, tc.stmt)
		var recs []int
		for _, sink := range sinks {
			recs = append(recs, len(sink.Recs))
		}
		require.Equal(t, tc.wantRecs, recs, tc.stmt)
	}
	// It has been committed, because this uses another connection.
	require.Equal(t, 1, st.rowCount(t))
}
