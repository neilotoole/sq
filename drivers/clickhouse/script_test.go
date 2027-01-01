package clickhouse_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	rand "math/rand/v2"
	"strconv"
	"strings"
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
	"github.com/neilotoole/sq/testh/tu"
)

// scriptTest runs scripts in a new database.
type scriptTest struct {
	th     *testh.Helper
	grip   driver.Grip
	schema string
	sinks  []*testh.RecordSink
}

func newScriptTest(t *testing.T) *scriptTest {
	t.Helper()
	th, _, _, grip, db := testh.NewWith(t, sakila.CH)
	st := &scriptTest{th: th, grip: grip, schema: stringz.UniqSuffix("test_script")}
	_, err := db.ExecContext(th.Context, "CREATE DATABASE "+st.schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.ExecContext(context.WithoutCancel(th.Context), "DROP DATABASE "+st.schema)
		require.NoError(t, err)
	})
	return st
}

// exec runs script in the test's database, and collects the results in st.sinks.
// The statement that selects the database is the script's first, and is on its
// first line.
func (st *scriptTest) exec(ctx context.Context, script string) (libsq.ScriptResult, error) {
	return libsq.ExecScript(ctx, st.grip, strings.NewReader("USE "+st.schema+"; "+script), libsq.ScriptOpts{
		Name: "s.sql",
		NewRecordWriter: func(int) (libsq.RecordWriter, error) {
			sink := &testh.RecordSink{}
			st.sinks = append(st.sinks, sink)
			return output.NewRecordWriterAdapter(ctx, sink), nil
		},
	})
}

// rowCount returns the number of rows in table t.
func (st *scriptTest) rowCount(t *testing.T) (n uint64) {
	t.Helper()
	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(st.th.Context, "SELECT count() FROM "+st.schema+".t").Scan(&n))
	return n
}

func TestExecScript(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	const create = "CREATE TABLE t(a Int32, b String) ENGINE = MergeTree ORDER BY a;\n"
	// Larger than the server's max_query_size, which is 256 KiB.
	longText := strings.Repeat("a;b\\\\c", 60_000)

	testCases := []struct {
		name        string
		script      string
		wantStmts   int
		wantRows    uint64   // The number of rows that t has after the script.
		wantResults []string // The first value of each result.
	}{
		{"insert", "INSERT INTO t VALUES (1, 'it\\'s;'), (2, 'b');", 3, 2, nil},
		{"insert_long", "INSERT INTO t VALUES (1, '" + longText + "'); SELECT count() FROM t;", 4, 1, []string{"1"}},
		{"insert_csv", "INSERT INTO t FORMAT CSV\n1,\"a;\"\n2,b\n\nSELECT b FROM t ORDER BY a;", 4, 2, []string{"a;"}},
		{"insert_csv_long", "INSERT INTO t FORMAT CSV\n" + strings.Repeat("1,abcdefgh\n", 50_000), 3, 50_000, nil},
		{
			"insert_json", "INSERT INTO t FORMAT JSONEachRow {\"a\": 1, \"b\": \"x;\"}\n{\"a\": 2, \"b\": \"y\"};\n\n" +
				"SELECT b FROM t;",
			4, 2,
			[]string{"x;"},
		},
		{
			"with_names", "WITH x -> replace(x, 'a', 'b') AS f SELECT f('a'); WITH 1 AS update SELECT update;\n" +
				"WITH 7 AS values INSERT INTO t SELECT values, 'a';",
			5, 1,
			[]string{"b", "1"},
		},
		{"with_insert", "INSERT INTO t WITH 7 AS n SELECT n, 'a'; SELECT a FROM t;", 4, 1, []string{"7"}},
		{
			"session", "SET max_threads = 3; CREATE TEMPORARY TABLE u AS SELECT 5 AS a;\n" +
				"SELECT a FROM u; SELECT getSetting('max_threads') = 3 ? 'yes' : 'no';", 6, 0, []string{"5", "yes"},
		},
		{
			"queries", "SELECT 'a'; (SELECT 'b'); FROM t SELECT a; EXISTS TABLE t; SHOW TABLES; SELECT 'c' FORMAT CSV;", 8, 0,
			[]string{"a", "b", "", "1", "t", "c"},
		},
		{"no_rows_returned", "OPTIMIZE TABLE t; TRUNCATE TABLE t; ALTER TABLE t ADD COLUMN c Int8;", 5, 0, nil},
		{"comments", "#! a;\n# b;\n// c;\nSELECT ‘d;’ /* /* e; */ */;", 3, 0, []string{"d;"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.NoError(t, err)
			require.Equal(t, tc.wantStmts, got.Stmts)
			require.Equal(t, len(tc.wantResults), got.Results)
			require.Equal(t, dialect.RowsAffectedUnsupported, got.Affected)
			require.Equal(t, tc.wantRows, st.rowCount(t))

			var results []string
			for _, sink := range st.sinks {
				var first string
				if len(sink.Recs) > 0 {
					first = fmt.Sprint(sink.Recs[0][0])
				}
				results = append(results, first)
			}
			require.Equal(t, tc.wantResults, results)
		})
	}
}

func TestExecScript_Error(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	const create = "CREATE TABLE t(a Int32) ENGINE = MergeTree ORDER BY a;\n"
	testCases := []struct {
		name        string
		script      string
		want        string // The start of the error.
		wantRows    uint64 // The number of rows that t has after the script.
		wantResults int
	}{
		{
			"stmt", "INSERT INTO t VALUES (1);\nINSERT INTO nope VALUES (1);",
			"s.sql:3: statement 4 failed (3 completed): code: 60, message: Table ", 1, 0,
		},
		{
			"query", "SELECT 1;\n\nSELECT nope;",
			"s.sql:4: statement 4 failed (3 completed): code: 47, message: Unknown ", 0, 1,
		},
		{
			"data", "INSERT INTO t FORMAT CSV 1\nx\n",
			"s.sql:2: statement 3 failed (2 completed): code: 117, message: Expected end of line", 0, 0,
		},
		{
			// The line after the data.
			"after_data", "INSERT INTO t FORMAT CSV\n1\n2\n\nnope;",
			"s.sql:6: statement 4 failed (3 completed): code: 62, message: Syntax error", 2, 0,
		},
		{"not_a_statement", "(nope);", "s.sql:2: statement 3 failed (2 completed): code: 62, message: Syntax error", 0, 0},
		{
			"blank_data", "INSERT INTO t FORMAT CSV\n\n\nSELECT 1;",
			"s.sql:2: statement 3 failed (2 completed): INSERT has no data", 0, 0,
		},
		{
			"input", "WITH q AS (SELECT * FROM input('a Int32')) INSERT INTO t SELECT * FROM q;",
			"s.sql:2: statement 3 failed (2 completed): INSERT with input() is not supported", 0, 0,
		},
		{"no_data", "INSERT INTO t VALUES;", "s.sql:2: statement 3 failed (2 completed): INSERT has no data", 0, 0},
		{
			"outfile", "SELECT 1 INTO OUTFILE 'a.csv';",
			"s.sql:2: statement 3 failed (2 completed): INTO OUTFILE is not supported", 0, 0,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			got, err := st.exec(st.th.Context, create+tc.script)
			require.Error(t, err)
			require.True(t, strings.HasPrefix(err.Error(), tc.want), "got: %s", err)
			require.Equal(t, tc.wantRows, st.rowCount(t))
			require.Equal(t, tc.wantResults, got.Results)
			require.Len(t, st.sinks, tc.wantResults)
		})
	}
}

// TestExecScript_Cancel verifies that a statement that's running ends promptly
// when the script is canceled.
func TestExecScript_Cancel(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	const slowQuery = "SELECT sleepEachRow(1) AS a FROM numbers(20) " +
		"SETTINGS max_block_size = 1, function_sleep_max_microseconds_per_block = 0;"
	for name, script := range map[string]string{
		"query": slowQuery,
		"exec":  "CREATE TABLE t ENGINE = Memory AS " + slowQuery,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			ctx, cancel := context.WithCancel(st.th.Context)
			time.AfterFunc(2*time.Second, cancel)
			start := time.Now()
			_, err := st.exec(ctx, script)
			require.ErrorIs(t, err, context.Canceled)
			require.Less(t, time.Since(start), 10*time.Second)
		})
	}
}

// TestDialect_ExecModeFor verifies that a statement such as CHECK TABLE is a query
// outside of a script too, and that its rows can be read.
func TestDialect_ExecModeFor(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th, src, drvr, _, _ := testh.NewWith(t, sakila.CH)
	for _, stmt := range []string{"CHECK TABLE actor", "EXISTS TABLE actor", "// a\n(SELECT 1)"} {
		mode, err := drvr.Dialect().ExecModeFor(stmt)
		require.NoError(t, err)
		require.Equal(t, dialect.ExecModeQuery, mode, stmt)
		sink, err := th.QuerySQL(src, nil, stmt)
		require.NoError(t, err)
		require.NotEmpty(t, sink.Recs, stmt)
	}
}

// TestExecScript_RandomInserts runs scripts of random INSERT statements, most of
// which have data in another format than SQL. The data has text that looks like SQL,
// and many names are keywords. It verifies that each row is as written.
func TestExecScript_RandomInserts(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()
	st := newScriptTest(t)

	tables := []string{"t", "table", "into", "function", "insert", "format", "values", "select", "settings", "from"}
	columns := []string{"select", "with", "from", "format", "values", "input"}
	texts := []string{
		"a;b", "; DROP TABLE t;", "it's", "-- a", "/* a", "$$", "`", "“", "FORMAT CSV", "INSERT INTO t VALUES (1", "# a",
		"é;", "SELECT 1;", ") SELECT", `a"b`,
	}
	gaps := []string{" ", "\n", "\t", " /* ; */ ", " -- ;'\n"}
	rnd := rand.New(rand.NewPCG(430, 6))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }
	sqlText := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `\'`) + "'" }

	var script strings.Builder
	for _, tbl := range tables {
		fmt.Fprintf(&script, "CREATE TABLE `%s` (id Int32, `%s` String) ENGINE = Memory;\n", tbl,
			strings.Join(columns, "` String, `"))
	}
	const numStmts = 400
	want := make([]string, numStmts)
	for i := range numStmts {
		// Without its database, the name of a table can't be one of these.
		tbl := pick(tables)
		if rnd.IntN(2) == 0 || tbl == "table" || tbl == "function" {
			tbl = st.schema + "." + tbl
		}
		col := pick(columns)
		names := []string{col, "id"}
		if rnd.IntN(2) == 0 {
			names = []string{"id", col}
		}
		text := pick(texts) + pick(texts)
		want[i] = fmt.Sprintf("%d %s %s", i, col, text)
		row := func(id, text string) string {
			if names[0] == "id" {
				return id + ", " + text
			}
			return text + ", " + id
		}
		id := strconv.Itoa(i)

		format := rnd.IntN(6)
		if format < 4 && rnd.IntN(3) == 0 {
			// Not with other data, because the server then looks for comments in it.
			script.WriteString("WITH 1 AS " + pick([]string{"values", "select", "insert", "update"}) + pick(gaps))
		}
		script.WriteString("INSERT" + pick(gaps) + "INTO" + pick(gaps) + pick([]string{"", "TABLE "}) + tbl +
			pick([]string{"", pick(gaps)}) + "(" + names[0] + pick(gaps) + "," + names[1] + ")" + pick(gaps))
		if rnd.IntN(4) == 0 {
			script.WriteString("SETTINGS max_threads = 1, log_comment = 'FORMAT CSV'" + pick(gaps))
		}
		switch format {
		case 0:
			script.WriteString("VALUES (" + row(id, sqlText(text)) + ");\n")
		case 1:
			script.WriteString("SELECT " + row(id, sqlText(text)) + ";\n")
		case 2, 3:
			script.WriteString("FORMAT Values (" + row(id, sqlText(text)) + ");\n")
		case 4:
			script.WriteString("FORMAT " + pick([]string{"CSV", `"CSV"`, "`CSV`"}) + pick([]string{" ", "\n", "\r\n"}) +
				strings.ReplaceAll(row(id, `"`+strings.ReplaceAll(text, `"`, `""`)+`"`), ", ", ",") + "\n\n")
		default:
			script.WriteString("FORMAT TSV\n" + strings.ReplaceAll(row(id, text), ", ", "\t") + "\n\n")
		}
	}

	res, err := st.exec(st.th.Context, script.String())
	require.NoError(t, err)
	require.Equal(t, 1+len(tables)+numStmts, res.Stmts)

	db, err := st.grip.DB(st.th.Context)
	require.NoError(t, err)
	var selects []string
	for _, tbl := range tables {
		for _, col := range columns {
			selects = append(selects, fmt.Sprintf("SELECT id, '%s' AS col, `%s` AS val FROM %s.`%s`", col, col, st.schema, tbl))
		}
	}
	rows, err := db.QueryContext(st.th.Context,
		"SELECT id, col, val FROM ("+strings.Join(selects, " UNION ALL ")+") WHERE val != '' ORDER BY id")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var got []string
	for rows.Next() {
		var id int32
		var col, val string
		require.NoError(t, rows.Scan(&id, &col, &val))
		got = append(got, fmt.Sprintf("%d %s %s", id, col, val))
	}
	require.NoError(t, rows.Err())
	require.Equal(t, want, got)
}

// TestSplitter_MatchesClickHouse makes random statements, and joins those that
// ClickHouse can parse into scripts. It verifies that the splitter returns the same
// statements.
func TestSplitter_MatchesClickHouse(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th, _, _, _, db := testh.NewWith(t, sakila.CH)

	// Any of the noise can make the statement invalid, or put what follows it in
	// quotes or in a comment. The rest is always valid. The noise has no "$$" or
	// "$a$": without a second one, that's a name in ClickHouse, but the splitter
	// returns an error, because a script could have the second one further on.
	noise := []string{
		"$", "'", `\`, `\'`, `"`, `\"`, "`", "\\`", "[", "]", "(", ")", "--", "#", "# ", "#!", "//", "/*", "*/", "/", "*",
		"‘", "’", "“", "”", "−", ";", "e", "\r", "\n", "é",
	}
	values := []string{
		"1", "'a;b'", `'a\';'`, `"a\";"`, "';'';'", `";"";"`, `'\\'`, `"'"`, `'"'`, "'--'", "'/*'", "'*/'", "'#'", "'//'",
		"‘a;'’", "‘\\’", "1 AS “a;\"”", "1 AS `a;b`", "1 AS `a``;`", "1 AS `a\\`;`", "1 AS a$b$", "5−1", "5−$$a;b$$",
		"$$a;$b$$", "$x$;$$;$x$", "$1a$;b$1a$", "1--;\n+1", "1//;\n+1", "1# ;\n+1", "(1)", "[1, 2][1]", "4/2", "1 ? 2 : 3",
	}
	gaps := []string{
		" ", "\n", "\r", "\f", "\v", "\u00a0", "\u200d", "\u3000", " -- a;\n", " -- ';\r;\n", " --;\n", " # ;'\n", "#! ;\n",
		"//;'\n", "/* a; /* b; */ ' */", "/**/", "/***/",
	}
	ends := []string{";", ";", ";\n", ";;", "; -- a;\n", ";/* ; */", "; # ;\n", ";//;\n"}
	rnd := rand.New(rand.NewPCG(430, 4))
	pick := func(from []string) string { return from[rnd.IntN(len(from))] }

	const numStmts = 3000
	stmts := make([]string, numStmts)
	encoded := make([]string, numStmts)
	for i := range stmts {
		var sb strings.Builder
		sb.WriteString("SELECT" + pick(gaps) + pick(values))
		for range rnd.IntN(4) {
			if rnd.IntN(4) == 0 {
				sb.WriteString(pick(noise))
			}
			sb.WriteString(pick(gaps) + "," + pick(gaps) + pick(values))
		}
		stmts[i] = sb.String()
		encoded[i] = "'" + base64.StdEncoding.EncodeToString([]byte(stmts[i])) + "'"
	}

	rows, err := db.QueryContext(th.Context, "SELECT formatQueryOrNull(base64Decode(s)) IS NOT NULL FROM "+
		"(SELECT arrayJoin(["+strings.Join(encoded, ",")+"]) AS s) SETTINGS max_query_size = 10000000, max_threads = 1")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var valid []string
	for i := 0; rows.Next(); i++ {
		var ok bool
		require.NoError(t, rows.Scan(&ok))
		if ok {
			valid = append(valid, stmts[i])
		}
	}
	require.NoError(t, rows.Err())
	t.Logf("%d of %d statements are valid", len(valid), numStmts)
	require.Greater(t, len(valid), numStmts/2)

	for want := valid; len(want) > 0; {
		n := min(len(want), 1+rnd.IntN(4))
		var script strings.Builder
		for _, stmt := range want[:n] {
			script.WriteString(stmt + "\n" + pick(ends))
		}
		sp := sqlsplit.New(strings.NewReader(script.String()), sqlsplit.ClickHouse())
		for _, stmt := range want[:n] {
			got, err := sp.Next()
			require.NoError(t, err, "%q", script.String())
			require.Equal(t, stmt+"\n;", got.Text, "%q", script.String())
		}
		_, err := sp.Next()
		require.True(t, errors.Is(err, io.EOF), "%q", script.String())
		want = want[n:]
	}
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
		{"CREATE TABLE tbl(a Int32) ENGINE = MergeTree ORDER BY a", -1, nil},
		{"INSERT INTO tbl VALUES (1), (2)", -1, nil},
		{"INSERT INTO tbl FORMAT CSV\n3\n4\n", -1, nil},
		{"(SELECT a FROM tbl)", -1, []int{4}},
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
}
