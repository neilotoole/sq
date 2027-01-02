package postgres_test

import (
	"context"
	"errors"
	"io"
	rand "math/rand/v2"
	"strings"
	"testing"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

// scriptTest runs scripts in a new schema.
type scriptTest struct {
	th     *testh.Helper
	grip   driver.Grip
	schema string
	sinks  []*testh.RecordSink
}

func newScriptTest(t *testing.T) *scriptTest {
	t.Helper()
	th, _, _, grip, db := testh.NewWith(t, sakila.Pg)
	st := &scriptTest{th: th, grip: grip, schema: stringz.UniqSuffix("test_script")}
	_, err := db.ExecContext(th.Context, "CREATE SCHEMA "+st.schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.ExecContext(context.WithoutCancel(th.Context), "DROP SCHEMA "+st.schema+" CASCADE")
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

// exec runs script in the test's schema. The statement that selects the schema
// is the script's first, and is on its first line.
func (st *scriptTest) exec(script string) (libsq.ScriptResult, error) {
	return libsq.ExecScript(st.th.Context, st.grip,
		strings.NewReader("SET search_path TO "+st.schema+"; "+script), st.opts())
}

// rowCount returns the number of rows in table t.
func (st *scriptTest) rowCount(t *testing.T) (n int64) {
	t.Helper()
	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(st.th.Context, "SELECT count(*) FROM "+st.schema+".t").Scan(&n))
	return n
}

func TestExecScript(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	testCases := []struct {
		name    string
		minVer  string // Lowest version of Postgres, if not empty.
		script  string
		want    libsq.ScriptResult // Without the SET statement of scriptTest.exec.
		results []int              // The number of records in each result.
	}{
		{
			"results", "",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (1),(2); TABLE t; (SELECT 7); VALUES (1),(2),(3); " +
				"SHOW search_path; SELECT a FROM t WHERE false; EXPLAIN SELECT 1;",
			libsq.ScriptResult{Stmts: 8, Results: 6, Affected: 2},
			[]int{2, 1, 3, 1, 0, 1},
		},
		{
			"no_result", "",
			"DO $$ BEGIN PERFORM 1; END $$; SELECT 1 AS a INTO t; CREATE TABLE u AS SELECT 1; ANALYZE t; VACUUM t;",
			libsq.ScriptResult{Stmts: 5, Affected: 2},
			nil,
		},
		{
			// The columns of the query change, but its text doesn't.
			"alter_between_queries", "",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (1); SELECT * FROM t; ALTER TABLE t ADD b INT; " +
				"SELECT * FROM t; " +
				"ALTER TABLE t ALTER a TYPE text; SELECT * FROM t; INSERT INTO t VALUES ('x') RETURNING *; " +
				"ALTER TABLE t DROP b; INSERT INTO t VALUES ('x') RETURNING *;",
			libsq.ScriptResult{Stmts: 10, Results: 5, Affected: 3},
			[]int{1, 1, 1, 1, 1},
		},
		{
			"prepared", "",
			"CREATE TABLE t(a INT); PREPARE i AS INSERT INTO t VALUES ($1); PREPARE q AS SELECT a FROM t; " +
				"EXECUTE i(5); EXECUTE q;",
			libsq.ScriptResult{Stmts: 5, Results: 1, Affected: dialect.RowsAffectedUnsupported},
			[]int{1},
		},
		{
			"cursor", "",
			"BEGIN; DECLARE c CURSOR FOR SELECT generate_series(1, 5); FETCH 2 FROM c; MOVE 1 FROM c; " +
				"FETCH ALL FROM c; CLOSE c; COMMIT;",
			libsq.ScriptResult{Stmts: 7, Results: 2},
			[]int{2, 2},
		},
		{
			"procedure", "v14.0.0",
			"CREATE PROCEDURE p() LANGUAGE plpgsql AS $$ BEGIN COMMIT; END; $$; CALL p(); " +
				"CREATE PROCEDURE q(OUT x int) LANGUAGE plpgsql AS $$ BEGIN x := 3; END; $$; CALL q(NULL);",
			libsq.ScriptResult{Stmts: 4, Results: 1, Affected: dialect.RowsAffectedUnsupported},
			[]int{1},
		},
		{
			"begin_atomic", "v14.0.0",
			"CREATE TABLE t(a INT); " +
				"CREATE PROCEDURE p() BEGIN ATOMIC INSERT INTO t VALUES (1); " +
				"INSERT INTO t SELECT CASE WHEN true THEN 2 END; END; " +
				"CREATE OR REPLACE FUNCTION f() RETURNS bigint BEGIN ATOMIC SELECT 1; SELECT count(*) FROM t; " +
				"END; CALL p(); TABLE t; SELECT f();",
			libsq.ScriptResult{Stmts: 6, Results: 2, Affected: dialect.RowsAffectedUnsupported},
			[]int{2, 1},
		},
		{
			"rule", "",
			"CREATE TABLE t(a INT); CREATE TABLE u(a INT); CREATE RULE r AS ON DELETE TO t DO ALSO " +
				"(INSERT INTO u VALUES (1); INSERT INTO u VALUES (2)); INSERT INTO t VALUES (1); DELETE FROM t; TABLE u;",
			libsq.ScriptResult{Stmts: 6, Results: 1, Affected: 2},
			[]int{2},
		},
		{
			"returning", "",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (5), (6) RETURNING a; DELETE FROM t WHERE a = 5 RETURNING a;",
			libsq.ScriptResult{Stmts: 3, Results: 2, Affected: 3},
			[]int{2, 1},
		},
		{
			"returning_after_name", "",
			"CREATE TABLE t(a INT, \"from\" INT); INSERT INTO t VALUES (1, 5); UPDATE t SET a = a + 1. RETURNING a; " +
				"DELETE FROM t WHERE 5 = t.from RETURNING a;",
			libsq.ScriptResult{Stmts: 4, Results: 2, Affected: 3},
			[]int{1, 1},
		},
		{
			// As in psql, only the rows of the main statement count.
			"with", "",
			"CREATE TABLE t(a INT); WITH x AS (INSERT INTO t VALUES (1), (2) RETURNING a) SELECT a FROM x; " +
				"WITH x AS (DELETE FROM t WHERE a = 1 RETURNING a) INSERT INTO t SELECT a FROM x; TABLE t;",
			libsq.ScriptResult{Stmts: 4, Results: 2, Affected: 1},
			[]int{2, 2},
		},
		{
			"merge_and_truncate", "v15.0.0",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (1); MERGE INTO t USING (VALUES (1), (2)) u(a) ON t.a = u.a " +
				"WHEN NOT MATCHED THEN INSERT VALUES (u.a); TRUNCATE t;",
			libsq.ScriptResult{Stmts: 4, Affected: 2},
			nil,
		},
		{
			"rollback", "",
			"CREATE TABLE t(a INT); BEGIN; INSERT INTO t VALUES (1); SAVEPOINT s; INSERT INTO t VALUES (2); " +
				"ROLLBACK WORK TO SAVEPOINT s; RELEASE s; END; START TRANSACTION; INSERT INTO t VALUES (3); ABORT; TABLE t;",
			libsq.ScriptResult{Stmts: 12, Results: 1, Affected: 3},
			[]int{1},
		},
		{
			"returning_in_tx", "",
			"CREATE TABLE t(a INT); BEGIN; INSERT INTO t VALUES (1) RETURNING a; " +
				"WITH x AS (INSERT INTO t VALUES (2) RETURNING a) SELECT a FROM x; ROLLBACK; TABLE t;",
			libsq.ScriptResult{Stmts: 6, Results: 3, Affected: 1},
			[]int{1, 1, 0},
		},
		{
			"chain", "v12.0.0",
			"CREATE TABLE t(a INT); BEGIN; INSERT INTO t VALUES (1); COMMIT AND CHAIN; INSERT INTO t VALUES (2), (3); " +
				"ROLLBACK AND CHAIN; INSERT INTO t VALUES (4); ROLLBACK AND NO CHAIN; INSERT INTO t VALUES (5); TABLE t;",
			libsq.ScriptResult{Stmts: 10, Results: 1, Affected: 5},
			[]int{2},
		},
		{
			"with_query", "",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (1), (2); " +
				"WITH x AS (SELECT a FROM t) (SELECT a FROM x) ORDER BY a; " +
				"WITH x AS (SELECT a FROM t) (SELECT a FROM x) UNION ALL SELECT 3; " +
				"PREPARE i AS INSERT INTO t VALUES (4) RETURNING a; EXECUTE i; " +
				"INSERT INTO t SELECT 1 AS returning; TABLE t;",
			libsq.ScriptResult{Stmts: 8, Results: 4, Affected: 3},
			[]int{2, 3, 1, 4},
		},
		{
			"with_search", "v14.0.0",
			"WITH RECURSIVE x(a) AS (SELECT 1 UNION ALL SELECT a + 1 FROM x WHERE a < 3) " +
				"SEARCH DEPTH FIRST BY a SET o SELECT a FROM x ORDER BY o; " +
				"WITH RECURSIVE x(a) AS (SELECT 1 UNION ALL SELECT a % 3 + 1 FROM x) " +
				"CYCLE a SET c USING p SELECT a FROM x WHERE NOT c;",
			libsq.ScriptResult{Stmts: 2, Results: 2},
			[]int{3, 3},
		},
		{
			"copy", "",
			"CREATE TABLE t(a INT, b TEXT);\nCOPY t FROM stdin;\n1\tx;\n2\t\\N\n\\.\n\n" +
				"COPY t (b, a) FROM STDIN WITH (FORMAT csv);\n\"';--\n\",3\n\\.\nBEGIN; " +
				"COPY t FROM STDIN;\n4\t4\n\\.\nROLLBACK; TABLE t;" +
				"COPY t FROM STDIN;\n\\.\n",
			libsq.ScriptResult{Stmts: 8, Results: 1, Affected: 4},
			[]int{3},
		},
		{
			"create_as", "",
			"CREATE TABLE t AS SELECT 1 AS a UNION SELECT 2; SELECT a INTO u FROM t; DROP TABLE t; DROP TABLE u;",
			libsq.ScriptResult{Stmts: 4, Affected: 4},
			nil,
		},
		{
			"uncounted", "v11.0.0",
			"CREATE TABLE t(a INT); CREATE PROCEDURE p() LANGUAGE sql AS 'INSERT INTO t VALUES (1), (2)'; CALL p(); CALL p();",
			libsq.ScriptResult{Stmts: 4, Affected: dialect.RowsAffectedUnsupported},
			nil,
		},
		{
			"truncate", "",
			"CREATE TABLE t AS SELECT 1 AS a WHERE false; TRUNCATE t;",
			libsq.ScriptResult{Stmts: 2, Affected: dialect.RowsAffectedUnsupported},
			nil,
		},
		{
			// A cursor and a transaction change nothing. They aren't blocks.
			"semicolon_in_quotes", "",
			"BEGIN /* a; b */; DECLARE c CURSOR FOR SELECT ';'; CLOSE c; COMMIT;",
			libsq.ScriptResult{Stmts: 4},
			nil,
		},
		{
			// The sum is of what Postgres reports, and the block isn't in it.
			"partly_counted", "",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (1); DO $$ BEGIN INSERT INTO t VALUES (1), (2); END $$;",
			libsq.ScriptResult{Stmts: 3, Affected: 1},
			nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			if tc.minVer != "" && !st.th.DBSemverAtLeast(sakila.Pg, tc.minVer) {
				t.Skipf("requires Postgres %s", tc.minVer)
			}
			got, err := st.exec(tc.script)
			require.NoError(t, err)
			tc.want.Stmts++
			require.Equal(t, tc.want, got)
			require.Len(t, st.sinks, len(tc.results))
			for i, sink := range st.sinks {
				require.Len(t, sink.Recs, tc.results[i], "result %d", i+1)
			}
		})
	}
}

// TestExecScript_Dump runs a script like those that pg_dump writes.
func TestExecScript_Dump(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	st := newScriptTest(t)
	_, err := st.exec(strings.ReplaceAll(`
--
-- PostgreSQL database dump
--

\restrict Xq1gWPrdf

SET statement_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);

CREATE FUNCTION s.last_updated() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.b = 'it''s ' || NEW.a;
    RETURN NEW;
END $$;

CREATE TABLE s.t (
    a integer NOT NULL,
    b text
);

CREATE SEQUENCE s.t_a_seq START WITH 1;
ALTER TABLE ONLY s.t ALTER COLUMN a SET DEFAULT nextval('s.t_a_seq'::regclass);

COPY s.t (a, b) FROM stdin;
1	caf`+"\u00e9"+`; -- not a comment
2	'two\nlines
\.


SELECT pg_catalog.setval('s.t_a_seq', 2, true);

ALTER TABLE ONLY s.t
    ADD CONSTRAINT t_pkey PRIMARY KEY (a);
CREATE TRIGGER last_updated BEFORE INSERT ON s.t FOR EACH ROW EXECUTE PROCEDURE s.last_updated();
INSERT INTO s.t (b) VALUES ('x');
SELECT a, b FROM s.t ORDER BY a;

--
-- PostgreSQL database dump complete
--

\unrestrict Xq1gWPrdf
`, "s.", st.schema+"."))
	require.NoError(t, err)
	require.Len(t, st.sinks, 3)
	require.Equal(t, []record.Record{
		{int64(1), "caf\u00e9; -- not a comment"},
		{int64(2), "'two\nlines"},
		{int64(3), "it's 3"},
	}, st.sinks[2].Recs)
}

func TestExecScript_Error(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	const create = "CREATE TABLE t(a INT);\n"
	testCases := []struct {
		name     string
		script   string
		want     string // The end of the error.
		wantRows int64  // The number of rows that t has after the script.
	}{
		{
			"stmt", "INSERT INTO t VALUES (1);\nINSERT INTO nope VALUES (1);",
			`s.sql:3: statement 4 failed (3 completed): ERROR: relation "nope" does not exist (SQLSTATE 42P01)`, 1,
		},
		{
			"in_tx", "BEGIN; INSERT INTO t VALUES (1);\nnope;",
			`s.sql:3: statement 5 failed (4 completed): ERROR: syntax error at or near "nope" (SQLSTATE 42601)`, 0,
		},
		{
			"not_a_statement", "(nope);",
			`s.sql:2: statement 3 failed (2 completed): ERROR: syntax error at or near "nope" (SQLSTATE 42601)`, 0,
		},
		{"open_tx", "BEGIN; INSERT INTO t VALUES (1);", "s.sql: transaction not committed", 0},
		{
			"open_chained_tx", "BEGIN; INSERT INTO t VALUES (1); COMMIT; BEGIN; ROLLBACK WORK; " +
				"START TRANSACTION; INSERT INTO t VALUES (1);",
			"s.sql: transaction not committed", 1,
		},
		{
			"copy_bad_data", "\nCOPY t FROM STDIN;\n1\nx\n\\.\nINSERT INTO t VALUES (1);",
			`s.sql:3: statement 3 failed (2 completed): ERROR: invalid input syntax for integer: "x" (SQLSTATE 22P02)`, 0,
		},
		{
			"copy_unterminated", "COPY t FROM STDIN;\n1\n",
			`s.sql:2: statement 3 failed (2 completed): unterminated COPY data`, 0,
		},
		{
			"copy_no_table", "COPY nope FROM STDIN;\n1\n\\.\n",
			`s.sql:2: statement 3 failed (2 completed): ERROR: relation "nope" does not exist (SQLSTATE 42P01)`, 0,
		},
		{
			"copy_to_stdout", "INSERT INTO t VALUES (1); COPY (SELECT a FROM t) TO STDOUT;",
			`s.sql:2: statement 4 failed (3 completed): COPY ... TO STDOUT is not supported`, 1,
		},
		{
			"client_command", "\\connect sakila\nSELECT 1;",
			`s.sql:2: statement 3 failed (2 completed): client command "\connect" is not supported`, 0,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			_, err := st.exec(create + tc.script)
			require.Error(t, err)
			// Before Postgres 12, the type is "integer".
			got := strings.ReplaceAll(err.Error(), "for type integer", "for integer")
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.wantRows, st.rowCount(t))
		})
	}
}

// failingRecordSink is an output.RecordWriter that can't write records.
type failingRecordSink struct{ testh.RecordSink }

func (*failingRecordSink) WriteRecords(context.Context, []record.Record) error {
	return errors.New("disk full")
}

// TestExecScript_WriterError verifies that if a statement's rows can't be written,
// a transaction in the script undoes its changes.
func TestExecScript_WriterError(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for name, stmt := range map[string]string{
		"returning": "INSERT INTO t SELECT generate_series(1, 20000) RETURNING a",
		"with":      "WITH x AS (INSERT INTO t SELECT generate_series(1, 20000) RETURNING a) SELECT a FROM x",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			opts := st.opts()
			opts.NewRecordWriter = func(int) (libsq.RecordWriter, error) {
				return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
			}
			_, err := libsq.ExecScript(st.th.Context, st.grip,
				strings.NewReader("SET search_path TO "+st.schema+"; CREATE TABLE t(a INT); BEGIN; "+stmt+"; COMMIT;"), opts)
			require.ErrorContains(t, err, "disk full")
			require.Equal(t, int64(0), st.rowCount(t))
		})
	}
}

// TestExecScript_CancelCopy verifies that a script can be canceled while it
// waits for the data of a COPY.
func TestExecScript_CancelCopy(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	st := newScriptTest(t)
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	ctx, cancel := context.WithCancel(st.th.Context)
	defer cancel()
	go func() {
		_, _ = io.WriteString(pw, "CREATE TABLE "+st.schema+".t(a INT); COPY "+st.schema+".t FROM STDIN;\n1\n")
		_, _ = io.WriteString(pw, "2\n") // Returns once the first row has been read.
		cancel()
	}()
	_, err := libsq.ExecScript(ctx, st.grip, pr, st.opts())
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, int64(0), st.rowCount(t))
}

// TestSplitter_MatchesPostgres splits scripts made of random pieces, and
// verifies that Postgres finds as many statements in each. The scripts have
// only SELECT statements without tables.
func TestSplitter_MatchesPostgres(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th, _, _, _, db := testh.NewWith(t, sakila.Pg)
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	// Any of the noise can make the script invalid, or put what follows it in
	// quotes or in a comment. The rest is always valid.
	noise := []string{
		"$", "$$", "$x$", "'", "E'", `\`, `\'`, `"`, "`", "[", "]", "(", ")", "--", "/*", "*/", "/", "*",
		";", "e", "\r", "\n",
	}
	values := []string{
		"1", "'a;b'", `'a\'`, "';'';'", `E'a\';'`, `e'\\'`, `E';''\';'`, "$$a;b$$", "$x$a;$$;$x$",
		"$$'$$", `1 AS "a;b"`, `1 AS "a"";"`, "'--'", "'/*'", "$$*/$$", "$$--$$", "(ARRAY[1, 2])[1]", "(1)",
		"E'a'\n'\\';'", "E'a' -- ';\n '\\';' \r '\\''", "'a'\n'\\'", "'a' -- ;\n';'", "1 AS a$$", `U&'\0041;'`,
	}
	gaps := []string{
		" ", "\n", "\r", "\f", " -- a;\n", " -- ';\r", "/* a; /* b */ ; */", "/* ' */", "/*/ ; */",
		"/**/", " -- $$\n",
	}
	ends := []string{
		";", ";", ";", ";;", " ; ;", "; -- a;\n", ";/* ; */;",
	}
	rnd := rand.New(rand.NewPCG(430, 2))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }
	randomScript := func() string {
		var sb strings.Builder
		for range 1 + rnd.IntN(4) {
			sb.WriteString(pick(gaps) + "SELECT" + pick(gaps) + pick(values))
			for range rnd.IntN(3) {
				if rnd.IntN(4) == 0 {
					sb.WriteString(pick(noise))
				}
				sb.WriteString(pick(gaps) + "," + pick(gaps) + pick(values))
			}
			sb.WriteString(pick(gaps) + pick(ends))
		}
		return sb.String()
	}

	require.NoError(t, conn.Raw(func(driverConn any) error {
		pgConn := driverConn.(interface{ Conn() *pgx.Conn }).Conn().PgConn()
		var valid, multi int
		for range 500 {
			script := randomScript()
			want, err := countStmts(th.Context, pgConn, script)
			if err != nil || want == 0 {
				continue
			}
			valid++
			if want > 1 {
				multi++
			}

			sp := sqlsplit.New(strings.NewReader(script), sqlsplit.Postgres())
			var got int
			for ; ; got++ {
				stmt, err := sp.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err, "%q", script)
				count, err := countStmts(th.Context, pgConn, stmt.Text)
				require.NoError(t, err, "%q in %q", stmt.Text, script)
				require.Equal(t, 1, count, "%q in %q", stmt.Text, script)
			}
			require.Equal(t, want, got, "%q", script)
		}
		t.Logf("%d valid scripts, %d with several statements", valid, multi)
		require.Greater(t, valid, 200)
		require.Greater(t, multi, 100)
		return nil
	}))
}

// countStmts runs script, and returns how many statements the server found in
// it.
func countStmts(ctx context.Context, conn *pgconn.PgConn, script string) (int, error) {
	results, err := conn.Exec(ctx, script).ReadAll()
	return len(results), err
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
		{"INSERT INTO tbl VALUES (3) RETURNING a", 1, []int{1}},
		{"DELETE FROM tbl WHERE a = 3 RETURNING a", 1, []int{1}},
		{"(SELECT a FROM tbl)", 0, []int{2}},
		{"/*+ SeqScan(t) */ SELECT a FROM tbl;", 0, []int{2}},
		{"CREATE TABLE tbl2 AS SELECT a FROM tbl", 2, nil},
		{"SELECT INTO tbl3 FROM tbl", 2, nil},
		{"SELECT a AS \"into\" INTO tbl4 FROM tbl", 2, nil},
		{"SELECT a AS \"into\" FROM tbl", 0, []int{2}},
		{"COPY tbl FROM STDIN;\n7\n8\n\\.\n", 2, nil},
		{"DO $$ BEGIN INSERT INTO tbl VALUES (1); END $$", dialect.RowsAffectedUnsupported, nil},
		{"BEGIN", 0, nil},
		{"TRUNCATE tbl2", dialect.RowsAffectedUnsupported, nil},
		{"WITH x AS (SELECT a FROM tbl) SELECT a INTO tbl5 FROM x", dialect.RowsAffectedUnsupported, nil},
		{"WITH x AS (SELECT a FROM tbl) SELECT a FROM x WHERE a = 7", 0, []int{1}},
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
	require.Equal(t, int64(5), st.rowCount(t))
}

// TestExecScript_NoImplicitTx verifies that each statement commits by itself. If the
// statements were sent together, Postgres would undo the first.
func TestExecScript_NoImplicitTx(t *testing.T) {
	tu.SkipShort(t, true)
	st := newScriptTest(t)
	_, err := st.exec("CREATE TABLE t(a INT); INSERT INTO t VALUES (1); INSERT INTO nope VALUES (2)")
	require.ErrorContains(t, err, "statement 4 failed (3 completed)")
	require.Equal(t, int64(1), st.rowCount(t))
}
