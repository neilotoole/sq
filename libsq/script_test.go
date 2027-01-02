package libsq_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// scriptTest runs scripts against a new database file.
type scriptTest struct {
	th    *testh.Helper
	src   *source.Source
	grip  driver.Grip
	sinks []*testh.RecordSink
}

func newScriptTest(t *testing.T) *scriptTest {
	t.Helper()
	return newScriptTestFor(t, drivertype.SQLite)
}

// newScriptTestFor is like newScriptTest, for a file of driver typ.
func newScriptTestFor(t *testing.T, typ drivertype.Type) *scriptTest {
	t.Helper()
	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle: "@script",
		Location: location.Parse(typ,
			typ.String()+"://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "script.db"))),
	})
	return &scriptTest{th: th, src: src, grip: th.Open(src)}
}

// opts returns options that collect the results in st.sinks.
func (st *scriptTest) opts() libsq.ScriptOpts {
	return libsq.ScriptOpts{
		Name: "s.sql",
		NewRecordWriter: func(n int) (libsq.RecordWriter, error) {
			sink := &testh.RecordSink{}
			st.sinks = append(st.sinks, sink)
			if n != len(st.sinks) {
				return nil, errors.New("wrong result number")
			}
			return output.NewRecordWriterAdapter(st.th.Context, sink), nil
		},
	}
}

func (st *scriptTest) exec(script string) (libsq.ScriptResult, error) {
	return libsq.ExecScript(st.th.Context, st.grip, strings.NewReader(script), st.opts())
}

// rowCount returns the number of rows in table t. Unlike testh.Helper.RowCount, it
// doesn't open the source again, which fails for DuckDB on Windows.
func (st *scriptTest) rowCount(t *testing.T) (n int64) {
	t.Helper()
	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(st.th.Context, "SELECT count(*) FROM t").Scan(&n))
	return n
}

func TestExecScript_Result(t *testing.T) {
	testCases := []struct {
		name   string
		script string
		want   libsq.ScriptResult
		recs   [][]record.Record // The records of each result.
	}{
		{
			"results",
			"CREATE TABLE t(a); INSERT INTO t VALUES (1),(2); SELECT a FROM t ORDER BY a; SELECT 7 AS b;",
			libsq.ScriptResult{Stmts: 4, Results: 2, Affected: 2},
			[][]record.Record{{{int64(1)}, {int64(2)}}, {{int64(7)}}},
		},
		{
			// SQLite reports the last count again for statements such as COMMIT.
			"stale_counts",
			"CREATE TABLE t(a); BEGIN; INSERT INTO t VALUES (1),(2); CREATE TABLE u(a); COMMIT;",
			libsq.ScriptResult{Stmts: 5, Affected: 2},
			nil,
		},
		{
			"returning",
			"CREATE TABLE t(a); INSERT INTO t VALUES (5) RETURNING a;",
			libsq.ScriptResult{Stmts: 2, Results: 1, Affected: 1},
			[][]record.Record{{{int64(5)}}},
		},
		{
			"returning_after_number",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (5); UPDATE t SET a = a + 1. RETURNING a;",
			libsq.ScriptResult{Stmts: 3, Results: 1, Affected: 2},
			[][]record.Record{{{int64(6)}}},
		},
		{
			"with",
			"CREATE TABLE t(a); WITH x AS (SELECT 1 AS a) INSERT INTO t SELECT a FROM x; " +
				"WITH x AS (SELECT 2 AS a) INSERT INTO t SELECT a FROM x RETURNING a;",
			libsq.ScriptResult{Stmts: 3, Results: 1, Affected: 2},
			[][]record.Record{{{int64(2)}}},
		},
		{
			"with_query",
			"CREATE TABLE q(a); WITH x AS (SELECT 1 AS a) SELECT a FROM x;",
			libsq.ScriptResult{Stmts: 2, Results: 1},
			[][]record.Record{{{int64(1)}}},
		},
		{
			// A backslash isn't an escape in SQLite.
			"backslash_in_insert",
			`CREATE TABLE t(a,b); INSERT INTO t VALUES ('C:\','x; RETURNING y'); SELECT count(*) FROM t;`,
			libsq.ScriptResult{Stmts: 3, Results: 1, Affected: 1},
			[][]record.Record{{{int64(1)}}},
		},
		{
			"pragma",
			"PRAGMA foreign_keys=OFF; PRAGMA foreign_keys(1); PRAGMA shrink_memory; PRAGMA journal_mode=DELETE;",
			libsq.ScriptResult{Stmts: 4, Results: 1},
			[][]record.Record{{{"delete"}}},
		},
		{
			"empty_result",
			"CREATE TABLE t(a); SELECT a FROM t;",
			libsq.ScriptResult{Stmts: 2, Results: 1},
			[][]record.Record{nil},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			got, err := st.exec(tc.script)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Len(t, st.sinks, len(tc.recs))
			for i, sink := range st.sinks {
				require.Equal(t, tc.recs[i], sink.Recs)
			}
		})
	}
}

// TestExecScript_Session verifies that the script runs on one connection, which
// isn't used again.
func TestExecScript_Session(t *testing.T) {
	st := newScriptTest(t)
	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	db.SetMaxIdleConns(-1) // Otherwise the pool would usually reuse one connection.

	_, err = st.exec("CREATE TEMP TABLE x(a); INSERT INTO x VALUES (1); SELECT * FROM x;")
	require.NoError(t, err)
	require.Len(t, st.sinks, 1)
	require.Len(t, st.sinks[0].Recs, 1)

	db.SetMaxIdleConns(2)
	_, err = st.exec("CREATE TEMP TABLE y(a);")
	require.NoError(t, err)
	_, err = db.ExecContext(st.th.Context, "SELECT * FROM y")
	require.ErrorContains(t, err, "no such table", "the connection should not go back to the pool")
}

func TestExecScript_Error(t *testing.T) {
	testCases := []struct {
		name      string
		script    string
		want      string
		wantStmts int
	}{
		{
			"exec", "CREATE TABLE t(a);\nINSERT INTO nope VALUES ('secret');",
			"s.sql:2: statement 2 failed (1 completed): no such table: nope", 1,
		},
		{
			"query", "SELECT 1;\n\nSELECT * FROM nope;",
			"s.sql:3: statement 2 failed (1 completed): no such table: nope", 1,
		},
		{
			"syntax", "SELECT 1; CREATE TRIGER x;",
			`s.sql:1: statement 2 failed (1 completed): near "TRIGER": syntax error`, 1,
		},
		{
			"not_a_word", "'abc';",
			`s.sql:1: statement 1 failed (0 completed): near "'abc'": syntax error`, 0,
		},
		{
			"split", "CREATE TABLE t(a);\nSELECT 'x",
			"s.sql:2: statement 2 failed (1 completed): unterminated quote", 1,
		},
		{
			"dot_command", ".mode csv\nSELECT 1;",
			`s.sql:1: statement 1 failed (0 completed): client command ".mode" is not supported`, 0,
		},
		{"empty", "-- nothing", "s.sql: no SQL statements", 0},
		{
			"open_tx", "CREATE TABLE t(a); BEGIN; INSERT INTO t VALUES (1);",
			"s.sql: transaction not committed", 3,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			got, err := st.exec(tc.script)
			require.EqualError(t, err, tc.want)
			require.Equal(t, tc.wantStmts, got.Stmts)
		})
	}
}

// TestExecScript_FailInTx verifies that a failure in the script's transaction
// rolls it back, and doesn't leave the database locked.
func TestExecScript_FailInTx(t *testing.T) {
	st := newScriptTest(t)
	_, err := st.exec("CREATE TABLE t(a);\nBEGIN;\nINSERT INTO t VALUES (1);\nINSERT INTO nope VALUES (1);\nCOMMIT;")
	require.EqualError(t, err, "s.sql:4: statement 4 failed (3 completed): no such table: nope")

	require.Equal(t, int64(0), st.th.RowCount(st.src, "t"))
	// Another connection could write only once the script's is closed.
	db, err := sql.Open("sqlite3", strings.TrimPrefix(st.src.Location.Reveal(), "sqlite3://")+"?_busy_timeout=10")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.ExecContext(st.th.Context, "INSERT INTO t VALUES (2)")
	require.NoError(t, err)
}

func TestExecScript_CheckStmt(t *testing.T) {
	st := newScriptTest(t)
	opts := st.opts()
	opts.CheckStmt = func(stmt string) error {
		if strings.HasPrefix(stmt, "DROP") {
			return errors.New("no drops")
		}
		return nil
	}
	got, err := libsq.ExecScript(st.th.Context, st.grip,
		strings.NewReader("CREATE TABLE t(a); DROP TABLE t;"), opts)
	require.EqualError(t, err, "s.sql:1: statement 2 failed (1 completed): no drops")
	require.Equal(t, 1, got.Stmts)
	require.Equal(t, int64(0), st.th.RowCount(st.src, "t"), "t should still exist")
}

// TestExecScript_NewRecordWriterError verifies that the script stops if it
// can't get a writer for a result.
func TestExecScript_NewRecordWriterError(t *testing.T) {
	st := newScriptTest(t)
	opts := st.opts()
	newWriter := opts.NewRecordWriter
	opts.NewRecordWriter = func(n int) (libsq.RecordWriter, error) {
		if n > 1 {
			return nil, errors.New("only one")
		}
		return newWriter(n)
	}
	got, err := libsq.ExecScript(st.th.Context, st.grip,
		strings.NewReader("SELECT 1; SELECT 2; SELECT 3;"), opts)
	require.EqualError(t, err, "s.sql:1: statement 2 failed (1 completed): only one")
	require.Equal(t, 1, got.Results)
}

type failingRecordSink struct{ testh.RecordSink }

func (*failingRecordSink) WriteRecords(context.Context, []record.Record) error {
	return errors.New("disk full")
}

// TestExecScript_WriterError verifies that the script stops if a writer fails,
// although the query itself succeeds.
func TestExecScript_WriterError(t *testing.T) {
	st := newScriptTest(t)
	opts := st.opts()
	opts.NewRecordWriter = func(int) (libsq.RecordWriter, error) {
		return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
	}
	got, err := libsq.ExecScript(st.th.Context, st.grip,
		strings.NewReader("SELECT 1; CREATE TABLE t(a);"), opts)
	require.EqualError(t, err, "s.sql:1: statement 1 failed (0 completed): disk full")
	require.Equal(t, 0, got.Stmts)
}

// TestExecScript_ReturningWriterError verifies that if the rows of a statement
// that changes data can't be written, a transaction in the script undoes its
// changes.
func TestExecScript_ReturningWriterError(t *testing.T) {
	// With many rows, the writer fails before the last one is read.
	const manyRows = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 20000) " +
		"INSERT INTO t SELECT i FROM n RETURNING a;"

	for name, script := range map[string]string{
		"few_rows":  "BEGIN; INSERT INTO t VALUES (7), (8) RETURNING a; COMMIT;",
		"many_rows": "BEGIN; " + manyRows + " COMMIT;",
		"savepoint": "SAVEPOINT x; INSERT INTO t VALUES (7) RETURNING a; RELEASE x;",
	} {
		t.Run(name, func(t *testing.T) {
			st := newScriptTest(t)
			opts := st.opts()
			opts.NewRecordWriter = func(int) (libsq.RecordWriter, error) {
				return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
			}
			_, err := libsq.ExecScript(st.th.Context, st.grip,
				strings.NewReader("CREATE TABLE t(a); INSERT INTO t VALUES (1); "+script), opts)
			require.ErrorContains(t, err, "disk full")
			require.Equal(t, int64(1), st.th.RowCount(st.src, "t"))
		})
	}
}

// TestExecScript_SendsOnlyScript verifies that ExecScript sends the statements of
// the script as written, and nothing else until the last one has completed. See
// the guideline for driver.Scripter in docs/DRIVERS.md.
func TestExecScript_SendsOnlyScript(t *testing.T) {
	const txOpen = "(TxOpen)"
	stmts := []string{
		"CREATE TABLE t(a INT, b INT);",
		"INSERT INTO t VALUES (1, 2),\n  (3, 4) -- It's; a comment.\n  RETURNING a;",
		"WITH x AS (SELECT 1 AS a) UPDATE t SET b = 7 WHERE a IN (SELECT a FROM x) RETURNING b;",
		"SELECT * FROM t;",
		"EXPLAIN DELETE FROM t;",
		"BEGIN;",
		"DELETE FROM t WHERE a = 1 RETURNING a;",
		"ROLLBACK;",
		"delete /* all */ from t;",
	}
	for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
		for _, tc := range []struct {
			name  string
			want  []string
			fails bool
		}{
			{"completes", append(slices.Clone(stmts), txOpen), false},
			// The writer of the first RETURNING clause fails.
			{"writer_error", stmts[:2], true},
		} {
			t.Run(typ.String()+"/"+tc.name, func(t *testing.T) {
				st := newScriptTestFor(t, typ)
				db, err := st.grip.DB(st.th.Context)
				require.NoError(t, err)
				rec := &recordingConnector{db: db}
				recDB := sql.OpenDB(rec)
				t.Cleanup(func() { require.NoError(t, recDB.Close()) })

				opts := st.opts()
				if tc.fails {
					opts.NewRecordWriter = func(int) (libsq.RecordWriter, error) {
						return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
					}
				}
				grip := supportGrip{dbGrip{Grip: st.grip, db: recDB}, func(support *driver.ScriptSupport) {
					support.TxOpen = func(context.Context, *sql.Conn) (bool, error) {
						rec.add(txOpen)
						return false, nil
					}
				}}
				_, err = libsq.ExecScript(st.th.Context, grip, strings.NewReader(strings.Join(stmts, "\n")), opts)
				if tc.fails {
					require.ErrorContains(t, err, "disk full")
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, tc.want, rec.sent)
			})
		}
	}
}

// recordingConnector is a sqldriver.Connector that opens connections of db's
// driver, and records everything that's sent on them. It's for one connection at
// a time.
type recordingConnector struct {
	db   *sql.DB
	mu   sync.Mutex
	sent []string
}

func (c *recordingConnector) add(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, s)
}

// Connect implements sqldriver.Connector. The connection is one of db's, which
// gets it back once it's closed.
func (c *recordingConnector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	conn, err := c.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	rc := &recordingConn{rec: c, sqlConn: conn}
	return rc, conn.Raw(func(impl any) error {
		rc.recordedConn = impl.(recordedConn)
		return nil
	})
}

// Driver implements sqldriver.Connector.
func (c *recordingConnector) Driver() sqldriver.Driver { return c.db.Driver() }

// recordedConn has the methods through which database/sql sends anything.
type recordedConn interface {
	sqldriver.Conn
	sqldriver.ConnBeginTx
	sqldriver.ConnPrepareContext
	sqldriver.ExecerContext
	sqldriver.QueryerContext
}

type recordingConn struct {
	recordedConn
	rec     *recordingConnector
	sqlConn *sql.Conn
}

func (c *recordingConn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Result, error,
) {
	c.rec.add(query)
	return c.recordedConn.ExecContext(ctx, query, args)
}

func (c *recordingConn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (
	sqldriver.Rows, error,
) {
	c.rec.add(query)
	return c.recordedConn.QueryContext(ctx, query, args)
}

func (c *recordingConn) PrepareContext(ctx context.Context, query string) (sqldriver.Stmt, error) {
	c.rec.add("(prepare) " + query)
	return c.recordedConn.PrepareContext(ctx, query)
}

func (c *recordingConn) BeginTx(ctx context.Context, opts sqldriver.TxOptions) (sqldriver.Tx, error) {
	c.rec.add("(begin)")
	return c.recordedConn.BeginTx(ctx, opts)
}

func (c *recordingConn) Close() error { return c.sqlConn.Close() }

// TestExecScript_ReturningCommitError verifies that a statement fails if its
// changes can't be committed, although it has returned its rows.
func TestExecScript_ReturningCommitError(t *testing.T) {
	st := newScriptTest(t)
	got, err := st.exec("PRAGMA foreign_keys=ON; CREATE TABLE p(id INTEGER PRIMARY KEY);\n" +
		"CREATE TABLE c(p REFERENCES p(id) DEFERRABLE INITIALLY DEFERRED);\n" +
		"INSERT INTO c VALUES (1) RETURNING p;")
	require.EqualError(t, err, "s.sql:3: statement 4 failed (3 completed): FOREIGN KEY constraint failed")
	require.Equal(t, int64(0), got.Affected)
	require.Equal(t, int64(0), st.th.RowCount(st.src, "c"))
}

// TestExecScript_Tx verifies that a statement that changes data and returns rows
// is part of the script's transaction, if there is one. Rows count as affected even
// if the script then rolls them back.
func TestExecScript_Tx(t *testing.T) {
	const ins, ret = "INSERT INTO t VALUES (1); ", "INSERT INTO t VALUES (1), (2) RETURNING a; "

	testCases := []struct {
		name         string
		script       string
		wantAffected int64
		wantRows     int64
		notDuckDB    bool // DuckDB has no savepoints.
	}{
		{"no_tx", ret + ins, 3, 3, false},
		{"rollback", ins + "BEGIN; " + ret + ins + ret + "ROLLBACK;", 6, 1, false},
		{"rollback_first", "BEGIN; " + ret + "ROLLBACK; " + ret, 4, 2, false},
		{"commit", "BEGIN; " + ret + ins + "COMMIT; " + ret, 5, 5, false},
		{"commit_as_end", "BEGIN; " + ins + "END; " + ret + "BEGIN; " + ret + "ROLLBACK;", 5, 3, false},
		{"semicolon_in_comment", "BEGIN /* ; */ TRANSACTION; ROLLBACK;", 0, 0, false},
		{"savepoint", "SAVEPOINT x; " + ret + "ROLLBACK TO x; " + ret + "RELEASE x; " + ins, 5, 3, true},
		{"savepoint_in_tx", "BEGIN; SAVEPOINT x; " + ret + "RELEASE x; " + ret + "ROLLBACK;", 4, 0, true},
	}
	for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
		for _, tc := range testCases {
			if tc.notDuckDB && typ == drivertype.DuckDB {
				continue
			}
			t.Run(typ.String()+"/"+tc.name, func(t *testing.T) {
				st := newScriptTestFor(t, typ)
				got, err := st.exec("CREATE TABLE t(a INT); " + tc.script)
				require.NoError(t, err)
				require.Equal(t, tc.wantAffected, got.Affected)
				require.Equal(t, tc.wantRows, st.rowCount(t))
			})
		}
	}
}

// TestExecScript_DuckDB has the cases that differ from SQLite.
func TestExecScript_DuckDB(t *testing.T) {
	csv := filepath.ToSlash(filepath.Join(tu.TempDir(t), "t.csv"))

	testCases := []struct {
		name    string
		script  string
		want    libsq.ScriptResult
		results []int // The number of records in each result.
	}{
		{
			"results",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (1),(2); FROM t; (SELECT 7); SUMMARIZE t; PIVOT t ON a USING count(*);",
			libsq.ScriptResult{Stmts: 6, Results: 4, Affected: 2},
			[]int{2, 1, 1, 1},
		},
		{
			"empty_result",
			"CREATE TABLE t(a INT); FROM t; SELECT true AS Success WHERE false;",
			libsq.ScriptResult{Stmts: 3, Results: 2},
			[]int{0, 0},
		},
		{
			"no_result",
			"PRAGMA threads=2; PRAGMA enable_object_cache; CALL enable_logging(); SET threads=2; LOAD json; PRAGMA version;",
			libsq.ScriptResult{Stmts: 6, Results: 1, Affected: dialect.RowsAffectedUnsupported},
			[]int{1},
		},
		{
			"prepared",
			"CREATE TABLE t(a INT); PREPARE i AS INSERT INTO t VALUES ($1); PREPARE q AS FROM t; EXECUTE i(5); EXECUTE q;",
			libsq.ScriptResult{Stmts: 5, Results: 1, Affected: 1},
			[]int{1},
		},
		{
			// The names of the columns are those that DuckDB uses when there's no result.
			"prepared_count",
			"CREATE TABLE t(a INT); PREPARE Q AS SELECT 5 AS Count; EXECUTE q; PREPARE \"r\" AS SELECT 5 AS \"Success\"; " +
				"EXECUTE r; PREPARE i AS INSERT INTO t VALUES ($1) RETURNING a AS Count; EXECUTE i(5); " +
				"PREPARE i AS INSERT INTO t VALUES ($1); EXECUTE i(6); " +
				"WITH x AS (FROM t) (SELECT a FROM x) ORDER BY a;",
			libsq.ScriptResult{Stmts: 10, Results: 4, Affected: 2},
			[]int{1, 1, 1, 2},
		},
		{
			"copy_return",
			"COPY (SELECT 1) TO '" + csv + ".3' (RETURN_FILES); COPY (SELECT 1) TO '" + csv + ".4' (FORMAT csv); " +
				"COPY (SELECT 1) TO '" + csv + ".5' (RETURN_FILES false); " +
				"COPY (SELECT 1 AS return_files) TO '" + csv + ".6'; " +
				"COPY (SELECT 1) TO '" + csv + ".7' (FORMAT parquet, RETURN_STATS); " +
				"COPY (SELECT 1) TO '" + csv + ".8' (FORMAT parquet, RETURN_FILES false, RETURN_STATS); " +
				"COPY (SELECT 1 AS return_files) TO '" + csv + ".9' (FORMAT parquet, RETURN_STATS); " +
				"COPY (SELECT 1 AS return_stats) TO '" + csv + ".10' (\"return_files\" true);",
			libsq.ScriptResult{Stmts: 8, Results: 2},
			[]int{1, 1},
		},
		{
			// Without the real function, there would seem to be a transaction.
			"tx_id_macro",
			"CREATE TABLE t(a INT); CREATE MACRO current_transaction_id() AS 1; FROM t;",
			libsq.ScriptResult{Stmts: 3, Results: 1},
			[]int{0},
		},
		{
			"call_macro",
			"CREATE MACRO m() AS TABLE SELECT count(*) AS \"Count\" FROM range(3); CALL m(); CALL enable_logging();",
			libsq.ScriptResult{Stmts: 3, Results: 1, Affected: dialect.RowsAffectedUnsupported},
			[]int{1},
		},
		{
			"session",
			"CREATE TEMP TABLE t(a INT); SET VARIABLE x = 3; INSERT INTO t VALUES (getvariable('x')); FROM t WHERE a = 3;",
			libsq.ScriptResult{Stmts: 4, Results: 1, Affected: 1},
			[]int{1},
		},
		{
			"returning",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (5), (6) RETURNING a; DELETE FROM t WHERE a = 5 RETURNING a;",
			libsq.ScriptResult{Stmts: 3, Results: 2, Affected: 3},
			[]int{2, 1},
		},
		{
			"returning_after_name",
			"CREATE TABLE t(a INT, \"from\" INT); INSERT INTO t VALUES (1, 5); UPDATE t SET a = a + 1. RETURNING a; " +
				"DELETE FROM t WHERE 5 = t.from RETURNING a;",
			libsq.ScriptResult{Stmts: 4, Results: 2, Affected: 3},
			[]int{1, 1},
		},
		{
			"merge",
			"CREATE TABLE t(a INT); INSERT INTO t VALUES (1); " +
				"MERGE INTO t USING (VALUES (1), (2)) u(a) ON t.a = u.a WHEN NOT MATCHED THEN INSERT; " +
				"MERGE INTO t USING (VALUES (1)) u(a) ON t.a = u.a WHEN MATCHED THEN DELETE RETURNING t.a;",
			libsq.ScriptResult{Stmts: 4, Results: 1, Affected: 3},
			[]int{1},
		},
		{
			"merge_short",
			"CREATE TABLE t(a INT, b INT); INSERT INTO t VALUES (1, 1); " +
				"MERGE INTO t USING (SELECT 1 AS a, 2 AS b) u USING (a) WHEN MATCHED THEN UPDATE RETURNING *; " +
				"MERGE INTO t USING (SELECT 3 AS a, 2 AS b) u USING (a) WHEN NOT MATCHED THEN INSERT RETURNING *;",
			libsq.ScriptResult{Stmts: 4, Results: 2, Affected: 3},
			[]int{1, 1},
		},
		{
			// A COPY to a file reports a count too, but it isn't of changed rows.
			"copy_and_truncate",
			"CREATE TABLE t AS FROM range(3); COPY t TO '" + csv + "'; COPY (SELECT 1 FROM t) TO '" + csv + ".2'; " +
				"COPY t(range) FROM '" + csv + "'; TRUNCATE t;",
			libsq.ScriptResult{Stmts: 5, Affected: 12},
			nil,
		},
		{
			"rollback",
			"CREATE TABLE t(a INT); START TRANSACTION; INSERT INTO t VALUES (1); ROLLBACK; " +
				"BEGIN; INSERT INTO t VALUES (1); ABORT; BEGIN; INSERT INTO t VALUES (1), (2) RETURNING a; COMMIT; FROM t;",
			libsq.ScriptResult{Stmts: 11, Results: 2, Affected: 4},
			[]int{2, 2},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTestFor(t, drivertype.DuckDB)
			got, err := st.exec(tc.script)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Len(t, st.sinks, len(tc.results))
			for i, sink := range st.sinks {
				require.Len(t, sink.Recs, tc.results[i], "result %d", i+1)
			}
		})
	}

	for name, script := range map[string]string{
		"begin":            "CREATE TABLE t(a INT); BEGIN; INSERT INTO t VALUES (1);",
		"start":            "CREATE TABLE t(a INT); START TRANSACTION; SELECT 1;",
		"after_other_tx":   "CREATE TABLE t(a INT); BEGIN; COMMIT; BEGIN;",
		"other_catalog_tx": "CREATE TABLE t(a INT); ATTACH ':memory:' AS m; USE m; BEGIN; CREATE TABLE u(a INT);",
	} {
		t.Run("open_tx_"+name, func(t *testing.T) {
			st := newScriptTestFor(t, drivertype.DuckDB)
			_, err := st.exec(script)
			require.EqualError(t, err, "s.sql: transaction not committed")
			require.Equal(t, int64(0), st.rowCount(t))
		})
	}

	t.Run("fail_in_tx", func(t *testing.T) {
		st := newScriptTestFor(t, drivertype.DuckDB)
		_, err := st.exec("CREATE TABLE t(a INT);\nBEGIN;\nINSERT INTO t VALUES (1);\nINSERT INTO nope VALUES (1);")
		require.ErrorContains(t, err, "s.sql:4: statement 4 failed (3 completed): ")
		require.ErrorContains(t, err, "nope")
		require.Equal(t, int64(0), st.rowCount(t))
	})

	for name, stmt := range map[string]string{
		"returning": "BEGIN; INSERT INTO t FROM range(20000) RETURNING a; COMMIT;",
		"execute":   "PREPARE i AS INSERT INTO t FROM range(20000) RETURNING a; BEGIN; EXECUTE i; COMMIT;",
	} {
		t.Run("writer_error_"+name, func(t *testing.T) {
			st := newScriptTestFor(t, drivertype.DuckDB)
			opts := st.opts()
			opts.NewRecordWriter = func(int) (libsq.RecordWriter, error) {
				return output.NewRecordWriterAdapter(st.th.Context, &failingRecordSink{}), nil
			}
			_, err := libsq.ExecScript(st.th.Context, st.grip, strings.NewReader("CREATE TABLE t(a INT); "+stmt), opts)
			require.ErrorContains(t, err, "disk full")
			require.Equal(t, int64(0), st.rowCount(t))
		})
	}
}

// TestExecScript_CancelBetweenStmts cancels after the first statement.
func TestExecScript_CancelBetweenStmts(t *testing.T) {
	st := newScriptTest(t)
	ctx, cancel := context.WithCancel(st.th.Context)
	defer cancel()
	opts := st.opts()
	opts.CheckStmt = func(stmt string) error {
		if strings.HasPrefix(stmt, "INSERT") {
			cancel()
		}
		return nil
	}
	got, err := libsq.ExecScript(ctx, st.grip,
		strings.NewReader("CREATE TABLE t(a); INSERT INTO t VALUES (1);"), opts)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, got.Stmts)
	var scriptErr *libsq.ScriptError
	require.ErrorAs(t, err, &scriptErr)
	require.Equal(t, "s.sql:1: statement 2 interrupted (1 completed)", scriptErr.Report())
}

// TestExecScript_CancelAtEnd verifies that a script canceled while it waits for
// more input doesn't succeed if the input then ends. The error doesn't say that a
// second statement failed, because there's none.
func TestExecScript_CancelAtEnd(t *testing.T) {
	for name, readErr := range map[string]error{"eof": io.EOF, "read_error": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			st := newScriptTest(t)
			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			r := io.MultiReader(strings.NewReader("CREATE TABLE t(a);\n"), readerFunc(func([]byte) (int, error) {
				cancel()
				return 0, readErr
			}))
			got, err := libsq.ExecScript(ctx, st.grip, r, st.opts())
			require.ErrorIs(t, err, context.Canceled)
			require.EqualError(t, err, "s.sql: 1 statement completed: context canceled")
			require.Equal(t, 1, got.Stmts)
		})
	}
}

// TestExecScript_CancelTxOpen cancels once all statements have run, while
// DuckDB is asked whether there's a transaction.
func TestExecScript_CancelTxOpen(t *testing.T) {
	st := newScriptTestFor(t, drivertype.DuckDB)
	ctx, cancel := context.WithCancel(st.th.Context)
	defer cancel()
	realTxOpen := st.grip.SQLDriver().(driver.Scripter).ScriptSupport().TxOpen
	grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
		support.TxOpen = func(ctx context.Context, conn *sql.Conn) (bool, error) {
			cancel()
			return realTxOpen(ctx, conn)
		}
	}}
	got, err := libsq.ExecScript(ctx, grip,
		strings.NewReader("CREATE TABLE t(a INT); INSERT INTO t VALUES (1);"), st.opts())
	require.ErrorIs(t, err, context.Canceled)
	require.EqualError(t, err, "s.sql: 2 statements completed: context canceled")
	require.Equal(t, 2, got.Stmts)
	require.Equal(t, int64(1), st.rowCount(t))
}

// supportGrip is a driver.Grip whose driver.ScriptSupport is changed by edit.
type supportGrip struct {
	driver.Grip
	edit func(support *driver.ScriptSupport)
}

func (g supportGrip) SQLDriver() driver.SQLDriver {
	return supportDriver{SQLDriver: g.Grip.SQLDriver(), edit: g.edit}
}

type supportDriver struct {
	driver.SQLDriver
	edit func(support *driver.ScriptSupport)
}

func (d supportDriver) ScriptSupport() driver.ScriptSupport {
	support := d.SQLDriver.(driver.Scripter).ScriptSupport()
	d.edit(&support)
	return support
}

// TestExecScript_TxOpenError verifies that the error says how much of the script
// ran if it's not known whether it left a transaction open.
func TestExecScript_TxOpenError(t *testing.T) {
	st := newScriptTest(t)
	grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
		support.TxOpen = func(context.Context, *sql.Conn) (bool, error) { return false, errors.New("connection lost") }
	}}
	_, err := libsq.ExecScript(st.th.Context, grip, strings.NewReader("CREATE TABLE t(a); SELECT 1;"), st.opts())
	require.EqualError(t, err, "s.sql: 2 statements completed: connection lost")
}

// TestExecScript_StartCheck verifies that ScriptSupport.Start comes first, that
// the function that it returns runs last, with a connection and a context that
// still work, and that ScriptSupport.Check runs only after a script that has
// succeeded.
func TestExecScript_StartCheck(t *testing.T) {
	const create, insert = "CREATE TABLE t(a);", "INSERT INTO t VALUES (1);"
	for _, tc := range []struct {
		name     string
		script   string
		startErr error
		checkErr error
		wantErr  string
		want     []string
	}{
		{"ok", create + insert, nil, nil, "", []string{"start", "check 1", "end 1"}},
		{
			"check_error", create + insert, nil, errors.New("bad"), "s.sql: 2 statements completed: bad",
			[]string{"start", "check 1", "end 1"},
		},
		{"start_error", create, errors.New("bad"), nil, "bad", []string{"start"}},
		{"stmt_error", create + insert + "nope;", nil, nil, "syntax error", []string{"start", "end 1"}},
		{"tx_open", create + "BEGIN;" + insert, nil, nil, "transaction not committed", []string{"start", "end 1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			var got []string
			add := func(ctx context.Context, db sqlz.DB, event string) {
				var n int
				require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&n))
				got = append(got, fmt.Sprintf("%s %d", event, n))
			}
			grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
				support.Start = func(conn *sql.Conn) (func(context.Context), error) {
					got = append(got, "start")
					return func(ctx context.Context) {
						cancel()
						add(ctx, conn, "end")
					}, tc.startErr
				}
				support.Check = func(ctx context.Context, db sqlz.DB) error {
					add(ctx, db, "check")
					return tc.checkErr
				}
			}}
			_, err := libsq.ExecScript(ctx, grip, strings.NewReader(tc.script), st.opts())
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestExecSQL_Check verifies that ExecSQL calls ScriptSupport.Check for a statement
// that has completed, and only then.
func TestExecSQL_Check(t *testing.T) {
	const create = "CREATE TABLE t(a)"
	for _, tc := range []struct {
		name        string
		stmt        string
		classifyErr error
		wantErr     string
		wantChecks  int
	}{
		{"check", create, nil, "bad", 1},
		{"failed", "CREATE TABLE t(", nil, "incomplete input", 0},
		{"not_in_script", create, errors.New("not in a script"), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			var checks int
			grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
				support.Classify = func(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
					require.Equal(t, "CREATE", stmt.Verb)
					return driver.StmtClass{}, tc.classifyErr
				}
				support.Check = func(ctx context.Context, db sqlz.DB) error {
					checks++
					var n int
					require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&n))
					return errors.New("bad")
				}
			}}
			_, err := libsq.ExecSQL(st.th.Context, grip, nil, tc.stmt)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
			require.Equal(t, tc.wantChecks, checks)
		})
	}
}

type readerFunc func(p []byte) (int, error)

func (fn readerFunc) Read(p []byte) (int, error) { return fn(p) }

// TestExecScript_LeakedRows verifies that a panic that leaves rows locked fails
// the script, and that ExecScript doesn't then block closing the connection.
func TestExecScript_LeakedRows(t *testing.T) {
	st := newScriptTest(t)
	db := sql.OpenDB(panicRowsConnector{panicRow: 1, val: "scan bug", inScan: true})
	t.Cleanup(func() { _ = db.Close() })
	grip := dbGrip{Grip: st.grip, db: db}

	done := make(chan error, 1)
	go func() {
		_, err := libsq.ExecScript(st.th.Context, grip, strings.NewReader("SELECT 1;"), st.opts())
		done <- err
	}()
	select {
	case err := <-done:
		var leaked *libsq.RowsLeakedError
		require.ErrorAs(t, err, &leaked)
	case <-time.After(30 * time.Second):
		t.Fatal("ExecScript blocked")
	}
}

// noScriptGrip is a driver.Grip whose driver doesn't implement driver.Scripter.
type noScriptGrip struct{ driver.Grip }

func (g noScriptGrip) SQLDriver() driver.SQLDriver {
	return struct{ driver.SQLDriver }{g.Grip.SQLDriver()}
}

func TestExecScript_Unsupported(t *testing.T) {
	st := newScriptTest(t)
	_, err := libsq.ExecScript(st.th.Context, noScriptGrip{st.grip}, strings.NewReader("SELECT 1;"), st.opts())
	require.EqualError(t, err, "SQL scripts are not supported for sqlite3")
}

// TestExecScript_ReadError verifies that an error reading the script isn't taken
// for its end.
func TestExecScript_ReadError(t *testing.T) {
	st := newScriptTest(t)
	r := io.MultiReader(strings.NewReader("CREATE TABLE t(a);\nSELECT"),
		readerFunc(func([]byte) (int, error) { return 0, os.ErrPermission }))
	_, err := libsq.ExecScript(st.th.Context, st.grip, r, st.opts())
	require.ErrorIs(t, err, os.ErrPermission)
	require.EqualError(t, err, "s.sql:2: statement 2 failed (1 completed): permission denied")
}

// execStmt runs text, which has one statement, with libsq.ExecStmt.
func (st *scriptTest) execStmt(t *testing.T, grip driver.Grip, text string) (libsq.StmtResult, error) {
	t.Helper()
	rules := grip.SQLDriver().(driver.Scripter).ScriptSupport().Rules
	stmt, err := sqlsplit.New(strings.NewReader(text), rules).Next()
	require.NoError(t, err)
	return libsq.ExecStmt(st.th.Context, grip, stmt, st.opts().NewRecordWriter)
}

func TestExecStmt(t *testing.T) {
	for _, tc := range []struct {
		stmt     string
		wantErr  string
		wantRecs []int // The number of records in each result.
		affected int64
		wantRows int64 // The number of rows in the table afterward.
	}{
		{stmt: "SELECT a FROM t", wantRecs: []int{2}, wantRows: 2},
		{stmt: "SELECT a FROM t WHERE a > 5;", wantRecs: []int{0}, wantRows: 2},
		{stmt: "DELETE FROM t WHERE a = 1 RETURNING a", wantRecs: []int{1}, affected: 1, wantRows: 1},
		{stmt: "INSERT INTO t VALUES (3), (4)", affected: 2, wantRows: 4},
		{stmt: "PRAGMA foreign_keys=1", wantRows: 2},
		{stmt: "BEGIN", wantRows: 2},
		{stmt: "SELECT nope", wantErr: "SQL query against @script failed: SELECT nope: no such column: nope", wantRows: 2},
		{
			stmt:     "INSERT INTO nope VALUES (1)",
			wantErr:  "SQL stmt against @script failed: INSERT INTO nope VALUES (1): no such table: nope",
			wantRows: 2,
		},
	} {
		t.Run(tc.stmt, func(t *testing.T) {
			st := newScriptTest(t)
			_, err := st.exec("CREATE TABLE t(a); INSERT INTO t VALUES (1), (2);")
			require.NoError(t, err)
			got, err := st.execStmt(t, st.grip, tc.stmt)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
			require.Equal(t, libsq.StmtResult{Results: len(tc.wantRecs), Affected: tc.affected}, got)
			var recs []int
			for _, sink := range st.sinks {
				recs = append(recs, len(sink.Recs))
			}
			require.Equal(t, tc.wantRecs, recs)
			require.Equal(t, tc.wantRows, st.rowCount(t))
		})
	}
}

// TestExecStmt_SendsOnlyStmt verifies that ExecStmt sends the statement as written,
// with the comments before it, and that it doesn't call Start or TxOpen.
// TestExecStmt_Unknown verifies that if a statement could have changed rows, but there's
// no count of them, ExecStmt doesn't say that it's zero.
func TestExecStmt_Unknown(t *testing.T) {
	const unknown = dialect.RowsAffectedUnsupported
	for _, tc := range []struct {
		stmt  string // What Classify and ExecStmt go by.
		class driver.StmtClass
		want  int64
	}{
		{"SELECT 1 INTO x", driver.StmtClass{Query: true}, 0},
		{"CALL p()", driver.StmtClass{Query: true}, unknown},
		{"CALL p()", driver.StmtClass{}, unknown},
		{"EXECUTE p", driver.StmtClass{Query: true}, unknown},
		{"BEGIN p(); END;", driver.StmtClass{Query: true}, unknown},
		{"ALTER TABLE t REBUILD PARTITION p", driver.StmtClass{Query: true}, unknown},
		{"ALTER TABLE t ADD a INT", driver.StmtClass{}, 0},
		{"BEGIN;", driver.StmtClass{Query: true}, 0},
		{"BEGIN /* ; */;", driver.StmtClass{Query: true}, 0},
		{"DROP TABLE t", driver.StmtClass{Query: true}, 0},
		{"DELETE FROM t RETURNING a", driver.StmtClass{Query: true, ChangesRows: true}, 0},
	} {
		t.Run(tc.stmt, func(t *testing.T) {
			st := newScriptTest(t)
			grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
				support.Rules = sqlsplit.Oracle()
				if !strings.HasSuffix(tc.stmt, "END;") {
					support.Rules = sqlsplit.SQLite()
				}
				support.Classify = func(sqlsplit.Stmt) (driver.StmtClass, error) { return tc.class, nil }
			}}
			rules := grip.SQLDriver().(driver.Scripter).ScriptSupport().Rules
			stmt, err := sqlsplit.New(strings.NewReader(tc.stmt), rules).Next()
			require.NoError(t, err)
			// What runs is a PRAGMA without a result, with any semicolons in the same places.
			const pragma = "PRAGMA foreign_keys=1"
			stmt.Lead = ""
			switch tc.stmt {
			case "BEGIN p(); END;":
				stmt.Text = pragma + "; " + pragma + ";"
			case "BEGIN /* ; */;":
				stmt.Text = pragma + " /* ; */;"
			default:
				stmt.Text = pragma + " -- " + stmt.Text
			}
			got, err := libsq.ExecStmt(st.th.Context, grip, stmt, st.opts().NewRecordWriter)
			require.NoError(t, err)
			require.Equal(t, libsq.StmtResult{Affected: tc.want}, got)
		})
	}
}

// TestExecStmt_QueryAlone verifies that StmtClass.QueryAlone is for ExecStmt, and not
// for a script.
func TestExecStmt_QueryAlone(t *testing.T) {
	st := newScriptTest(t)
	grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
		support.Classify = func(sqlsplit.Stmt) (driver.StmtClass, error) {
			return driver.StmtClass{QueryAlone: true}, nil
		}
	}}
	got, err := st.execStmt(t, grip, "SELECT 1")
	require.NoError(t, err)
	require.Equal(t, 1, got.Results)
	res, err := libsq.ExecScript(st.th.Context, grip, strings.NewReader("SELECT 1"), st.opts())
	require.NoError(t, err)
	require.Zero(t, res.Results)
}

// TestExecStmt_ErrorText verifies that the error says "stmt" or "query" by what the
// dialect says, and not by how the statement runs.
func TestExecStmt_ErrorText(t *testing.T) {
	st := newScriptTest(t)
	grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
		support.Classify = func(sqlsplit.Stmt) (driver.StmtClass, error) { return driver.StmtClass{Query: true}, nil }
	}}
	_, err := st.execStmt(t, grip, "DROP TABLE nope")
	require.EqualError(t, err, "SQL stmt against @script failed: DROP TABLE nope: no such table: nope")
}

func TestExecStmt_SendsOnlyStmt(t *testing.T) {
	for _, stmt := range []string{"/*+ a */ SELECT 1;", "/*+ a */ CREATE TABLE t(a);"} {
		t.Run(stmt, func(t *testing.T) {
			st := newScriptTest(t)
			db, err := st.grip.DB(st.th.Context)
			require.NoError(t, err)
			rec := &recordingConnector{db: db}
			recDB := sql.OpenDB(rec)
			t.Cleanup(func() { require.NoError(t, recDB.Close()) })
			grip := supportGrip{dbGrip{Grip: st.grip, db: recDB}, func(support *driver.ScriptSupport) {
				support.Start = func(*sql.Conn) (func(context.Context), error) { return nil, errors.New("started") }
				support.TxOpen = func(context.Context, *sql.Conn) (bool, error) { return true, nil }
			}}
			_, err = st.execStmt(t, grip, stmt+" -- b")
			require.NoError(t, err)
			require.Equal(t, []string{stmt}, rec.sent)
		})
	}
}

// TestExecStmt_ClassifyError verifies that the error says that nothing has run, and
// whether the statement could run without ExecStmt.
func TestExecStmt_ClassifyError(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		want  bool // Whether it's an ErrStmtClass.
	}{
		{"not_in_script", errors.New("not in a script"), true},
		{"client_data", sqlsplit.NewClientDataError("COPY is not supported"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
				support.Classify = func(sqlsplit.Stmt) (driver.StmtClass, error) { return driver.StmtClass{}, tc.cause }
			}}
			_, err := st.execStmt(t, grip, "CREATE TABLE t(a)")
			require.ErrorIs(t, err, tc.cause)
			require.Equal(t, tc.want, errors.Is(err, libsq.ErrStmtClass))
			_, err = st.exec("CREATE TABLE t(a)")
			require.NoError(t, err, "the statement must not have run")
		})
	}
}

// TestExecStmt_QueryArgs verifies that ScriptSupport.QueryArgs is used only for a
// statement that needs it.
func TestExecStmt_QueryArgs(t *testing.T) {
	for _, needed := range []bool{false, true} {
		t.Run(strconv.FormatBool(needed), func(t *testing.T) {
			st := newScriptTest(t)
			var called bool
			grip := supportGrip{st.grip, func(support *driver.ScriptSupport) {
				support.Classify = func(sqlsplit.Stmt) (driver.StmtClass, error) {
					return driver.StmtClass{Query: true, QueryArgs: needed}, nil
				}
				support.QueryArgs = func(*sql.Conn) ([]any, error) {
					called = true
					return nil, nil
				}
			}}
			_, err := st.execStmt(t, grip, "SELECT 1")
			require.NoError(t, err)
			require.Equal(t, needed, called)
		})
	}
}
