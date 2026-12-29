package cassandra_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	rand "math/rand/v2"
	"strings"
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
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

// scriptTest runs scripts in a new keyspace.
type scriptTest struct {
	th       *testh.Helper
	grip     driver.Grip
	keyspace string
	sinks    []*testh.RecordSink
}

const withReplication = " WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}"

func newScriptTest(t *testing.T) *scriptTest {
	t.Helper()
	th, _, _, grip, db := testh.NewWith(t, sakila.Cass)
	st := &scriptTest{th: th, grip: grip, keyspace: strings.ToLower(stringz.UniqSuffix("test_script"))}
	_, err := db.ExecContext(th.Context, "CREATE KEYSPACE "+st.keyspace+withReplication)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.ExecContext(context.WithoutCancel(th.Context), "DROP KEYSPACE "+st.keyspace)
		require.NoError(t, err)
	})
	return st
}

// exec runs script in the test's keyspace, and collects the results in st.sinks.
// The statement that selects the keyspace is the script's first, and is on its
// first line.
func (st *scriptTest) exec(ctx context.Context, script string) (libsq.ScriptResult, error) {
	return libsq.ExecScript(ctx, st.grip, strings.NewReader("USE "+st.keyspace+"; "+script), libsq.ScriptOpts{
		Name: "s.cql",
		NewRecordWriter: func(int) (libsq.RecordWriter, error) {
			sink := &testh.RecordSink{}
			st.sinks = append(st.sinks, sink)
			return output.NewRecordWriterAdapter(ctx, sink), nil
		},
	})
}

func (st *scriptTest) rowCount(t *testing.T, tbl string) (n int64) {
	t.Helper()
	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(st.th.Context, "SELECT count(*) FROM "+st.keyspace+"."+tbl).Scan(&n))
	return n
}

func TestExecScript(t *testing.T) {
	t.Parallel()

	const create = "CREATE TABLE t (a int PRIMARY KEY, b text);\n"
	testCases := []struct {
		name        string
		script      string
		wantStmts   int
		wantRows    int64    // The number of rows that t has after the script.
		wantResults []string // The first value of each result.
	}{
		{"insert", "INSERT INTO t (a, b) VALUES (1, 'it''s;'); INSERT INTO t (a, b) VALUES (2, $$it's;$$)", 4, 2, nil},
		{
			"batch", "BEGIN BATCH\nINSERT INTO t (a) VALUES (1);\nINSERT INTO t (a) VALUES (2)\n" +
				"DELETE FROM t WHERE a = 1; APPLY BATCH;\nSELECT a FROM t;",
			4, 1,
			[]string{"2"},
		},
		{
			// These return whether they were applied.
			"conditional", "INSERT INTO t (a) VALUES (1) IF NOT EXISTS; INSERT INTO t (a) VALUES (1) IF NOT EXISTS;\n" +
				"BEGIN BATCH UPDATE t SET b = 'x' WHERE a = 1 IF b = null; APPLY BATCH;",
			5, 1,
			[]string{"true", "false", "true"},
		},
		{
			// The library keeps prepared statements, by their text.
			"same_text", "INSERT INTO t (a) VALUES (1); SELECT * FROM t; ALTER TABLE t ADD aa int; SELECT * FROM t;\n" +
				"DROP TABLE t; CREATE TABLE t (z text, a int PRIMARY KEY); INSERT INTO t (a) VALUES (1); SELECT * FROM t;",
			10, 1,
			[]string{"1", "1", "1"},
		},
		{"describe", "DESCRIBE TABLES; DESC TABLE t;", 4, 0, nil},
		{
			"use_system", "USE system; SELECT key FROM local; use \"system\"; SELECT key FROM local;", 6, 0,
			[]string{"local", "local"},
		},
		{"comments", "-- a;\n// b';\n/* c; /* d; */ SELECT count(*) /* e */ FROM t; -- f", 3, 0, []string{"0"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.NoError(t, err)
			require.Equal(t, tc.wantStmts, got.Stmts)
			require.Equal(t, dialect.RowsAffectedUnsupported, got.Affected)
			require.Equal(t, tc.wantRows, st.rowCount(t, "t"))
			if tc.name == "describe" {
				require.Equal(t, 2, got.Results)
				require.Equal(t, "t", st.sinks[0].Recs[0][2])
				require.Contains(t, st.sinks[1].Recs[0][3], "CREATE TABLE")
				return
			}

			var results []string
			for _, sink := range st.sinks {
				var first string
				if len(sink.Recs) > 0 {
					first = fmt.Sprint(sink.Recs[0][0])
				}
				results = append(results, first)
			}
			require.Equal(t, tc.wantResults, results)
			require.Equal(t, len(tc.wantResults), got.Results)
		})
	}
}

// TestExecScript_CreateKeyspace verifies that a script can create a keyspace, use
// it at once, and drop it while it's in use.
func TestExecScript_CreateKeyspace(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	const tmpl = "DROP KEYSPACE IF EXISTS %[1]s; CREATE KEYSPACE %[1]s" + withReplication + "; USE %[1]s;\n" +
		"CREATE TABLE t (a int PRIMARY KEY); INSERT INTO t (a) VALUES (%[2]d); SELECT a FROM t;\n"
	other := `"` + stringz.UniqSuffix("Test_Script") + `"` // The case matters.

	var script strings.Builder
	for i := range 2 {
		fmt.Fprintf(&script, tmpl, other, i)
	}
	script.WriteString("DROP KEYSPACE " + other + ";")
	got, err := st.exec(st.th.Context, script.String())
	require.NoError(t, err)
	require.Equal(t, 14, got.Stmts)
	require.Len(t, st.sinks, 2)
	for i, sink := range st.sinks {
		require.Len(t, sink.Recs, 1)
		require.Equal(t, int64(i), sink.Recs[0][0])
	}
}

// TestUse verifies that USE applies only to the connection that it runs on, and
// only until that goes back to the pool.
func TestUse(t *testing.T) {
	t.Parallel()
	th, _, drvr, _, db := testh.NewWith(t, sakila.Cass)
	db.SetMaxOpenConns(2)

	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	_, err = conn.ExecContext(th.Context, "/* a */ USE \"system\" ;")
	require.NoError(t, err)
	keyspace, err := drvr.CurrentSchema(th.Context, conn)
	require.NoError(t, err)
	require.Equal(t, "system", keyspace)
	keyspace, err = drvr.CurrentSchema(th.Context, db)
	require.NoError(t, err)
	require.Equal(t, "sakila", keyspace)

	// It's valid, but returns no rows.
	//nolint:sqlclosecheck,rowserrcheck // There are no rows.
	_, err = conn.QueryContext(th.Context, "USE system")
	require.EqualError(t, err, "cassandra: USE is not a query")

	// If the statement fails, the keyspace is still the same.
	_, err = conn.ExecContext(th.Context, "USE nope")
	require.EqualError(t, err, "keyspace {nope} does not exist")
	var key string
	require.NoError(t, conn.QueryRowContext(th.Context, "SELECT key FROM local").Scan(&key))
	require.NoError(t, conn.Close())

	db.SetMaxOpenConns(1)
	for range 2 {
		keyspace, err = drvr.CurrentSchema(th.Context, db)
		require.NoError(t, err)
		require.Equal(t, "sakila", keyspace)
		var count int
		require.NoError(t, db.QueryRowContext(th.Context, queryCountActors).Scan(&count))
		require.Equal(t, sakila.TblActorCount, count)
	}
}

func TestExecScript_Error(t *testing.T) {
	t.Parallel()

	const create = "CREATE TABLE t (a int PRIMARY KEY);\n"
	testCases := []struct {
		name        string
		script      string
		want        string // The start of the error.
		wantRows    int64  // The number of rows that t has after the script.
		wantResults int
	}{
		{
			"stmt", "INSERT INTO t (a) VALUES (1);\nINSERT INTO nope (a) VALUES (1);\nINSERT INTO t (a) VALUES (2);",
			"s.cql:3: statement 4 failed (3 completed): table nope does not exist", 1, 0,
		},
		{
			"query", "SELECT * FROM t;\n\n\nSELECT nope FROM t;",
			"s.cql:5: statement 4 failed (3 completed): Undefined column name nope", 0, 1,
		},
		{
			// None of it is applied.
			"batch", "BEGIN BATCH INSERT INTO t (a) VALUES (1);\nINSERT INTO t (nope) VALUES (1); APPLY BATCH;",
			"s.cql:2: statement 3 failed (2 completed): Undefined column name nope", 0, 0,
		},
		{
			"unterminated_batch", "SELECT * FROM t;\nBEGIN BATCH INSERT INTO t (a) VALUES (1);\nSELECT * FROM t;",
			"s.cql:3: statement 4 failed (3 completed): unterminated BEGIN BATCH", 0, 1,
		},
		{"use", "USE nope;", "s.cql:2: statement 3 failed (2 completed): keyspace {nope} does not exist", 0, 0},
		{"use_invalid", "USE a b;", "s.cql:2: statement 3 failed (2 completed): cassandra: invalid USE statement", 0, 0},
		{
			"param", "INSERT INTO t (a) VALUES (?);",
			"s.cql:2: statement 3 failed (2 completed): gocql: expected 1 values send got 0", 0, 0,
		},
		{
			// A command for cqlsh.
			"cqlsh", "CONSISTENCY QUORUM\nINSERT INTO t (a) VALUES (1);",
			"s.cql:2: statement 3 failed (2 completed): line 1:0 no viable alternative at input 'CONSISTENCY'", 0, 0,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.Error(t, err)
			require.True(t, strings.HasPrefix(err.Error(), tc.want), "got: %s", err)
			require.Equal(t, tc.wantRows, st.rowCount(t, "t"))
			require.Equal(t, tc.wantResults, got.Results)
			require.Len(t, st.sinks, tc.wantResults)
		})
	}
}

// TestExecScript_Cancel verifies that a script ends promptly when it's canceled.
func TestExecScript_Cancel(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	ctx, cancel := context.WithCancel(st.th.Context)
	defer cancel()

	const cancelAt = 100
	var numStmts int
	var start time.Time
	script := "CREATE TABLE " + st.keyspace + ".t (a int PRIMARY KEY);\n" +
		strings.Repeat("INSERT INTO "+st.keyspace+".t (a) VALUES (1);\n", 1_000_000)
	got, err := libsq.ExecScript(ctx, st.grip, strings.NewReader(script), libsq.ScriptOpts{
		Name: "s.cql",
		CheckStmt: func(string) error {
			if numStmts++; numStmts == cancelAt {
				// Probably while a later statement runs, and not between two.
				start = time.Now()
				time.AfterFunc(20*time.Millisecond, cancel)
			}
			return nil
		},
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), 10*time.Second)
	require.GreaterOrEqual(t, got.Stmts, cancelAt-1)
}

// TestSplitter_MatchesCassandra makes random statements, and joins those that
// Cassandra can parse into scripts. It verifies that the splitter returns the same
// statements.
func TestSplitter_MatchesCassandra(t *testing.T) {
	t.Parallel()

	th, _, _, _, db := testh.NewWith(t, sakila.Cass)

	// Any of the noise can make the statement invalid, or put what follows it in
	// quotes or in a comment. The rest is always valid.
	noise := []string{
		"$", "$$", "'", `\`, `\'`, `"`, `\"`, "`", "[", "]", "(", ")", "--", "#", "//", "/*", "*/", "/", "*", ";", "E",
		"\r", "\n", "é", "APPLY BATCH", "BEGIN BATCH",
	}
	values := []string{
		"1", "'a;b'", "'a''b;'", `'\'`, `'";'`, "'--'", "'/*'", "'*/'", "'//'", "'$$'", "$$a;b$$", "$$'$$", "$$\"$$",
		"$$a$b;$$", "$$$;$$", "$$--$$", "$$/*$$", `(int)1 AS "a;b"`, `(int)1 AS "a"";"`, `(int)1 AS "\"`, `(int)1 AS "$$"`,
		"(int)5--1;\n+1", "(int)5//1;\r+1", "(int)4/2", "f('a;')", "f($$;$$)", "{'a;': 1}", "[';']", "0xab", "1.5e3",
	}
	gaps := []string{
		" ", "\n", "\r", "\t", " -- a;\n", " -- ';\r", " --;\n", " // ;'\n", "--\n", "//$$;\n", "/* a; /* ; ' */", "/**/",
		"/***/", "/*/;*/",
	}
	ends := []string{";", ";", ";\n", ";;", "; -- a;\n", ";/* ; */", "; // ;\r", ";//$$;\n"}
	rnd := rand.New(rand.NewPCG(430, 5))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }
	list := func() string {
		var sb strings.Builder
		for i := range 1 + rnd.IntN(3) {
			if i > 0 {
				sb.WriteString(pick(gaps) + ",")
			}
			if rnd.IntN(6) == 0 {
				sb.WriteString(pick(noise))
			}
			sb.WriteString(pick(gaps) + pick(values))
		}
		return sb.String()
	}
	newStmt := func() string {
		if rnd.IntN(3) > 0 {
			return "SELECT" + list() + "\nFROM" + pick(gaps) + "t"
		}
		var sb strings.Builder
		sb.WriteString("BEGIN" + pick(gaps) + pick([]string{"", "UNLOGGED ", "counter\n"}) + "BATCH")
		for range 1 + rnd.IntN(3) {
			sb.WriteString(pick(gaps) + "DELETE FROM t WHERE a IN(" + pick([]string{"1", "'a;'", "$$;$$", "'APPLY BATCH;'"}) +
				")" + pick(gaps) + pick([]string{"", ";"}))
		}
		return sb.String() + pick(gaps) + "APPLY" + pick(gaps) + "BATCH"
	}

	// isValid returns true if the server can parse stmt. It doesn't matter what else
	// is wrong with it.
	isValid := func(stmt string) bool {
		prepared, err := db.PrepareContext(th.Context, stmt)
		if err == nil {
			require.NoError(t, prepared.Close())
			return true
		}
		reqErr, ok := errors.AsType[gocql.RequestError](err)
		require.True(t, ok, "%q: %v", stmt, err)
		return reqErr.Code() != gocql.ErrCodeSyntax
	}

	const numStmts = 3000
	var valid []string
	for range numStmts {
		if stmt := newStmt() + "\n;"; isValid(stmt) {
			valid = append(valid, stmt)
		}
	}
	t.Logf("%d of %d statements are valid", len(valid), numStmts)
	require.Greater(t, len(valid), numStmts/2)

	for want := valid; len(want) > 0; {
		n := min(len(want), 1+rnd.IntN(4))
		var script strings.Builder
		for _, stmt := range want[:n] {
			script.WriteString(strings.TrimSuffix(stmt, ";") + pick(ends))
		}
		sp := sqlsplit.New(strings.NewReader(script.String()), sqlsplit.Cassandra())
		for _, stmt := range want[:n] {
			got, err := sp.Next()
			require.NoError(t, err, "%q", script.String())
			require.Equal(t, stmt, got.Text, "%q", script.String())
		}
		_, err := sp.Next()
		require.ErrorIs(t, err, io.EOF, "%q", script.String())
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
		{"CREATE TABLE tbl(a INT PRIMARY KEY)", -1, nil},
		{"INSERT INTO tbl(a) VALUES (1);", -1, nil},
		{"SELECT a FROM tbl", -1, []int{1}},
	} {
		got, sinks, err := st.th.ExecStmt(st.grip, strings.ReplaceAll(tc.stmt, "tbl", st.keyspace+".t"))
		require.NoError(t, err, tc.stmt)
		require.Equal(t, libsq.StmtResult{Results: len(tc.wantRecs), Affected: tc.affected}, got, tc.stmt)
		var recs []int
		for _, sink := range sinks {
			recs = append(recs, len(sink.Recs))
		}
		require.Equal(t, tc.wantRecs, recs, tc.stmt)
	}
}
