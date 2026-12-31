package libsq_test

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// oracleDoubleQuotedRE matches Postgres-style "identifier" segments in expected SQL.
// Oracle's dialect enquotes by uppercasing the identifier; oracleSQL applies the same
// transform so shared wantSQL strings can be reused for Oracle golden tests.
var oracleDoubleQuotedRE = regexp.MustCompile(`"([^"]*)"`)

// oracleTableAliasASRE matches `FROM|JOIN <tbl> AS <alias>` where the table
// reference (optionally schema-qualified) and alias are double-quoted. Oracle
// rejects the AS keyword between a table reference and its alias; oracleSQL
// strips it so shared wantSQL strings stay reusable.
var oracleTableAliasASRE = regexp.MustCompile(
	`((?:FROM|JOIN)\s+(?:"[^"]+"\.)?"[^"]+")\s+AS(\s+"[^"]+")`,
)

// oracleSQL returns s with every double-quoted identifier uppercased inside the
// quotes (matching drivers/oracle.enquoteOracle) and the AS keyword removed
// from table-alias positions (matching render.Renderer.OmitTableAliasAS).
func oracleSQL(s string) string {
	s = oracleDoubleQuotedRE.ReplaceAllStringFunc(s, func(m string) string {
		inner := m[1 : len(m)-1]
		return stringz.DoubleQuote(strings.ToUpper(inner))
	})
	return oracleTableAliasASRE.ReplaceAllString(s, "$1$2")
}

func TestOracleSQL(t *testing.T) {
	t.Parallel()
	assert.Equal(
		t,
		`SELECT "ACTOR_ID" FROM "ACTOR" WHERE "FIRST_NAME" = 'x'`,
		oracleSQL(`SELECT "actor_id" FROM "actor" WHERE "first_name" = 'x'`),
	)
}

// databricksSQL returns s, an expected SQL string in the default dialect,
// with each double-quoted identifier requoted in backticks, as
// drivers/databricks enquotes identifiers. A doubled double quote inside an
// identifier is unescaped, and a backtick doubled (see
// stringz.BacktickQuote). Single-quoted string literals are copied as they
// are. The result is Databricks' expectation derived from the default
// wantSQL, not from MySQL's: where Databricks renders more than the quote
// character differently, a test case has its own Databricks override.
func databricksSQL(s string) string {
	return requoteSQL(s, stringz.BacktickQuote, stringz.SingleQuote)
}

// requoteSQL returns s, SQL in the default dialect, with each double-quoted
// identifier replaced by the result of ident, and each single-quoted string
// literal by the result of literal. Both get the text without its quotes, and
// with doubled quotes unescaped.
func requoteSQL(s string, ident, literal func(string) string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		quote := s[i]
		if quote != '\'' && quote != '"' {
			sb.WriteByte(quote)
			continue
		}

		var text strings.Builder
		for i++; i < len(s); i++ {
			if s[i] == quote {
				if i+1 >= len(s) || s[i+1] != quote {
					break
				}
				i++ // A doubled quote is an escaped quote.
			}
			text.WriteByte(s[i])
		}
		if quote == '"' {
			sb.WriteString(ident(text.String()))
		} else {
			sb.WriteString(literal(text.String()))
		}
	}
	return sb.String()
}

func TestDatabricksSQL(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		in, want string
	}{
		{in: ``, want: ``},
		{
			in:   `SELECT "actor_id" FROM "actor" WHERE "first_name" = 'x'`,
			want: "SELECT `actor_id` FROM `actor` WHERE `first_name` = 'x'",
		},
		{in: `SELECT "a""b", "c` + "`" + `d"`, want: "SELECT `a\"b`, `c``d`"},
		{in: `SELECT 'say "hi"' AS "x"`, want: "SELECT 'say \"hi\"' AS `x`"},
		{in: `SELECT 'it''s "x"' AS "y"`, want: "SELECT 'it''s \"x\"' AS `y`"},
		{in: `SELECT * FROM "s"."t"`, want: "SELECT * FROM `s`.`t`"},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, databricksSQL(tc.in))
		})
	}
}

// bigQueryIllegalRE matches a character that BigQuery rejects in an alias.
var bigQueryIllegalRE = regexp.MustCompile(`[^\pL\pM\pN\p{Pd}\p{Pc} #%&'+/:<=>|]`)

// bigQueryTableRE matches the parts of a SQL string in the default dialect that
// name a table or a subquery: a FROM or JOIN of a table, with any alias; the
// alias of a subquery; and the table of a qualified column.
var bigQueryTableRE = regexp.MustCompile(
	`((?:FROM|JOIN) (?:"[^"]+"\.)*)"([^"]+)"(?: AS "([^"]+)")?|\) "([^"]+)"|"([^"]+)"\.`,
)

// bigQueryAliases returns s, a SQL string in the default dialect, with the alias
// that drivers/bigquery gives every table and subquery.
func bigQueryAliases(s string) string {
	return bigQueryTableRE.ReplaceAllStringFunc(s, func(match string) string {
		m := bigQueryTableRE.FindStringSubmatch(match)
		from, tbl, alias, subquery, qualifier := m[1], m[2], m[3], m[4], m[5]
		switch {
		case subquery != "":
			return `) "sq_tbl_` + subquery + `"`
		case qualifier != "":
			return `"sq_tbl_` + qualifier + `".`
		case alias == "":
			alias = tbl
		}
		return from + `"` + tbl + `" AS "sq_tbl_` + alias + `"`
	})
}

// bigQuerySQL returns s, an expected SQL string in the default dialect, as
// drivers/bigquery renders it. Every table and subquery has an alias that starts
// with "sq_tbl_": see bigQueryAliases. Identifiers are in backticks. One with a
// character that BigQuery rejects, such as the alias "sum(.amount)", is
// encoded: it starts with "ǃǃ", and each byte of such a character becomes "ǃ"
// and two hex digits. String literals have backslash escapes. Where BigQuery
// renders more than that differently, a test case has its own override.
func bigQuerySQL(s string) string {
	ident := func(name string) string {
		if bigQueryIllegalRE.MatchString(name) {
			name = "ǃǃ" + bigQueryIllegalRE.ReplaceAllStringFunc(name, func(char string) string {
				var sb strings.Builder
				for _, b := range []byte(char) {
					fmt.Fprintf(&sb, "ǃ%02x", b)
				}
				return sb.String()
			})
		}
		return "`" + name + "`"
	}
	literal := func(text string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`, "\n", `\n`).Replace(text) + "'"
	}
	return requoteSQL(bigQueryAliases(s), ident, literal)
}

func TestBigQuerySQL(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		in, want string
	}{
		{in: ``, want: ``},
		{
			in:   `SELECT "actor_id" FROM "s"."actor" WHERE "first_name" = 'x'`,
			want: "SELECT `actor_id` FROM `s`.`actor` AS `sq_tbl_actor` WHERE `first_name` = 'x'",
		},
		{
			in: `SELECT "a"."x", "b".* FROM "t" AS "a" INNER JOIN "b" ON "a"."id" = "b"."id"`,
			want: "SELECT `sq_tbl_a`.`x`, `sq_tbl_b`.* FROM `t` AS `sq_tbl_a` INNER JOIN `b` AS `sq_tbl_b` " +
				"ON `sq_tbl_a`.`id` = `sq_tbl_b`.`id`",
		},
		{
			in:   `SELECT * FROM (SELECT * FROM "t") "t" ORDER BY "t"."x"`,
			want: "SELECT * FROM (SELECT * FROM `t` AS `sq_tbl_t`) `sq_tbl_t` ORDER BY `sq_tbl_t`.`x`",
		},
		{in: `SELECT "a b", "x+1"`, want: "SELECT `a b`, `x+1`"},
		{in: `SELECT sum("x") AS "sum(.x)"`, want: "SELECT sum(`x`) AS `ǃǃsumǃ28ǃ2exǃ29`"},
		{in: `SELECT 1 AS "a""€"`, want: "SELECT 1 AS `ǃǃaǃ22ǃe2ǃ82ǃac`"},
		{in: `SELECT 'say "hi"' AS "x"`, want: "SELECT 'say \"hi\"' AS `x`"},
		{in: `SELECT 'it''s "x"', ''`, want: `SELECT 'it\'s "x"', ''`},
		{in: "SELECT 'C:\\a\nb'", want: `SELECT 'C:\\a\nb'`},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, bigQuerySQL(tc.in))
		})
	}
}

// driverMap is a map of drivertype.Type to a string.
// It is used to specify a string for a specific driver.
type driverMap map[drivertype.Type]string

// get returns m's string for driver type typ. If m has none for typ, but typ
// inherits another type's test expectations (see inheritedDriverType), it
// returns m's string for that type, if any.
func (m driverMap) get(typ drivertype.Type) (string, bool) {
	if v, ok := m[typ]; ok {
		return v, true
	}
	if parent, ok := inheritedDriverType[typ]; ok {
		v, ok := m[parent]
		return v, ok
	}
	return "", false
}

// TestDriverMapGet verifies that rqlite inherits a driverMap's SQLite entry,
// unless the map has an rqlite entry, and that no other type inherits it.
//
//nolint:exhaustive
func TestDriverMapGet(t *testing.T) {
	m := driverMap{drivertype.SQLite: "sl3", drivertype.Pg: "pg"}
	got, ok := m.get(drivertype.Rqlite)
	require.True(t, ok)
	require.Equal(t, "sl3", got)

	_, ok = m.get(drivertype.DuckDB)
	require.False(t, ok)

	m[drivertype.Rqlite] = "rq"
	got, ok = m.get(drivertype.Rqlite)
	require.True(t, ok)
	require.Equal(t, "rq", got)

	_, ok = driverMap{drivertype.Pg: "pg"}.get(drivertype.Rqlite)
	require.False(t, ok)
}

// TestRunsFor verifies that a test case with no onlyFor runs on every type,
// and that one with onlyFor runs only on the types it lists: rqlite doesn't
// inherit SQLite's entry.
func TestRunsFor(t *testing.T) {
	require.True(t, runsFor(nil, drivertype.Rqlite))
	require.True(t, runsFor([]drivertype.Type{drivertype.Rqlite}, drivertype.Rqlite))
	require.True(t, runsFor([]drivertype.Type{drivertype.SQLite, drivertype.Rqlite}, drivertype.SQLite))
	require.False(t, runsFor([]drivertype.Type{drivertype.SQLite}, drivertype.Rqlite))
	require.False(t, runsFor([]drivertype.Type{drivertype.Rqlite}, drivertype.SQLite))
	require.False(t, runsFor([]drivertype.Type{drivertype.Pg}, drivertype.Rqlite))
}

// inheritedDriverType maps a driver type to the type whose test expectations
// it inherits: a test case's override or per-driver sink value for the parent
// type also applies to the child, unless the case has an entry for the child
// itself. rqlite runs SQLite, and renders SLQ as the sqlite3 driver does (see
// drivers/rqlite/render.go), so it inherits SQLite's. A test case's onlyFor
// isn't inherited: see runsFor.
var inheritedDriverType = map[drivertype.Type]drivertype.Type{ //nolint:exhaustive // only types that inherit
	drivertype.Rqlite: drivertype.SQLite,

	// The scratch database, which is SQLite, executes what CQL can't.
	drivertype.Cassandra: drivertype.SQLite,
}

// runsFor reports whether a test case whose onlyFor field is onlyFor runs on
// driver type typ: onlyFor is empty, or lists typ. Unlike expected values,
// onlyFor isn't inherited (see inheritedDriverType): rqlite's SQLite build
// differs from sq's, lacking the math functions, for example, so a
// SQLite-only test case doesn't necessarily hold on rqlite. A case that does
// lists both.
func runsFor(onlyFor []drivertype.Type, typ drivertype.Type) bool {
	return len(onlyFor) == 0 || slices.Contains(onlyFor, typ)
}

// queryTestCase is used to test libsq's rendering of SLQ into SQL.
// It is probably the most important test struct in the codebase.
type queryTestCase struct {
	// name is the test name
	name string

	// skip indicates the test should be skipped. Useful for test cases
	// that we want to implement in the future.
	skip bool

	// in is the SLQ input. The "@sakila" handle is replaced
	// with the source's actual handle before an individual
	// test cases is executed.
	in string

	// args contains args for the "--args a b" mechanism. Typically empty.
	args map[string]any

	// wantErr indicates that an error is expected
	wantErr bool

	// wantErrContains, when non-empty, requires that the returned error
	// message contains this substring. Implies wantErr=true.
	wantErrContains string

	// wantSQL is the desired SQL. If empty, the returned SQL is
	// not tested (but is still executed).
	wantSQL string

	// beforeRun is called just before the query is executed. It's an
	// opportunity to modify the query context before execution.
	beforeRun func(tc queryTestCase, th *testh.Helper, qc *libsq.QueryContext)

	// override allows an alternative "wantSQL" for a specific driver type.
	// For example, MySQL uses backtick as the quote char, so it needs
	// a separate wantSQL string. rqlite uses the SQLite entry, unless it
	// has its own: see inheritedDriverType.
	override driverMap

	// mysqlAvgVersionSQL indicates that the mysql entry in wantSQL/override
	// renders avg() using CAST(... AS DOUBLE), which MySQL only supports on
	// >= 8.0.17 (see drivers/mysql/render.go). Below that version, avg()
	// renders as "(avg(...) + 0e0)" instead; that alternate rendering is
	// unit-tested in drivers/mysql, so here we just skip the exact-SQL
	// assertion (query execution still runs).
	mysqlAvgVersionSQL bool

	// onlyFor indicates that this test should only run on sources of
	// the specified types. When empty, the test is executed on all types.
	// Unlike override, a SQLite entry doesn't apply to rqlite: see runsFor.
	onlyFor []drivertype.Type

	// minDBVersion maps a driver type to the oldest server version, as a
	// canonical semver such as "v16.0.0", that can execute the query. On an
	// older server the rendered SQL is still checked. Execution is skipped
	// unless wantErrBelowMinVersion is set. MariaDB reports its own version.
	minDBVersion map[drivertype.Type]string

	// wantErrBelowMinVersion checks a version-specific feature error
	// on servers older than minDBVersion.
	wantErrBelowMinVersion func(*testing.T, *driver.FeatureUnavailableError)

	// skipExec indicates that the resulting query should not be executed.
	// Some SLQ inputs we wantSQL to test don't actually have corresponding
	// data in the Sakila datasets.
	skipExec bool

	// wantRecCount is the number of expected records from actually executing
	// the query. This is N/A if skipExec is true.
	wantRecCount int

	// joinEngineDiff says why the query's rows differ if DuckDB, and not SQLite,
	// executes a join. If it's empty, they must be the same: see
	// checkJoinEngines.
	joinEngineDiff string

	// sinkTest, if non-nil, is executed against the sink returned
	// from the query execution.
	sinkFns []SinkTestFunc

	// repeatReplace, when non-empty, instructs the test runner to repeat
	// the test, replacing in the input string all occurrences of the first
	// slice element with each subsequent element. For example, given:
	//
	//  in: ".actor | join(.address, .address_id):
	//  repeatReplace: []string{"join", "inner_join"}
	//
	// The test will run once using "join" (the original query) and then another
	// time with ".actor | inner_join(.address, .address_id)".
	//
	// Thus the field must be empty, or have at least two elements.
	repeatReplace []string
}

// checkQueryResult checks the rows or the expected error on an older server.
func checkQueryResult(t *testing.T, th *testh.Helper, qc *libsq.QueryContext, tc queryTestCase,
	src *source.Source, in string,
) {
	t.Helper()
	minVer, ok := tc.minDBVersion[src.Type()]
	older := ok && !th.DBSemverAtLeast(src.Handle, minVer)
	if older && tc.wantErrBelowMinVersion == nil {
		t.Skipf("Skipping execution: %s needs server version %s or later", src.Type(), minVer)
	}

	sink, err := th.QuerySLQWithContext(in, qc)
	if older {
		var fe *driver.FeatureUnavailableError
		require.ErrorAs(t, err, &fe)
		require.Equal(t, driver.ReasonVersion, fe.Reason)
		require.Equal(t, src.Handle, fe.Handle)
		require.Equal(t, src.Type(), fe.Driver)
		require.Equal(t, minVer, fe.MinDBSemver)
		tc.wantErrBelowMinVersion(t, fe)
		return
	}
	require.NoError(t, err)
	sink.SrcType = src.Type()
	require.Equal(t, tc.wantRecCount, len(sink.Recs))

	for _, fn := range tc.sinkFns {
		fn(t, sink)
	}
	checkJoinEngines(t, qc, tc, src, in, sink)
}

// checkJoinEngines checks that a query that executes on a join DB has the same
// rows on DuckDB as in sink, its result on SQLite. It ignores the order of the
// rows, because rows that sort alike can be in any order. It does nothing for a
// query that its source executes.
func checkJoinEngines(t *testing.T, qc *libsq.QueryContext, tc queryTestCase,
	src *source.Source, in string, sink *testh.RecordSink,
) {
	t.Helper()
	if src.Type() != drivertype.Cassandra && len(testh.ExtractHandlesFromQuery(t, in, true)) < 2 {
		return
	}
	if tc.joinEngineDiff != "" {
		t.Logf("Not compared with DuckDB as the join engine: %s", tc.joinEngineDiff)
		return
	}

	th := testh.New(t, testh.OptJoinEngine(duckdb.ScratchEngine{}))
	duckQC := &libsq.QueryContext{Collection: qc.Collection, Grips: th.Grips(), Args: qc.Args}
	if tc.beforeRun != nil {
		tc.beforeRun(tc, th, duckQC)
	}
	got, err := th.QuerySLQWithContext(in, duckQC)
	require.NoError(t, err, "DuckDB as the join engine")

	// The name of a result column such as count(.first_name) is the database's.
	// SQLite's has the quotes that the SQL has.
	names := func(sink *testh.RecordSink) string {
		return strings.ReplaceAll(strings.Join(sink.RecMeta.MungedNames(), "|"), `"`, "")
	}
	rows := func(sink *testh.RecordSink) []string {
		rows := make([]string, len(sink.Recs))
		for i, rec := range sink.Recs {
			for _, val := range rec {
				rows[i] += comparableText(val) + "|"
			}
		}
		slices.Sort(rows)
		return rows
	}
	if len(sink.Recs) > 0 {
		require.Equal(t, names(sink), names(got), "DuckDB as the join engine")
	}
	require.Equal(t, rows(sink), rows(got), "DuckDB as the join engine")
}

// comparableText returns val, a value of a record, as text that's the same for
// each form that the join engines return an equal value in. A number is rounded,
// because SQLite adds decimals as floats.
func comparableText(val any) string {
	number := func(f float64) string { return "number " + strconv.FormatFloat(f+0, 'g', 12, 64) }
	switch val := val.(type) {
	case int64:
		return number(float64(val))
	case float64:
		return number(val)
	case decimal.Decimal:
		return number(val.InexactFloat64())
	case time.Time:
		if val.Year() <= 1 {
			return "text " + val.Format("15:04:05.999999999") // DuckDB's TIME. SQLite has text.
		}
		return "time " + val.UTC().Format(time.RFC3339Nano)
	case string:
		return "text " + val
	default:
		return fmt.Sprintf("%T %v", val, val)
	}
}

// SinkTestFunc is a function that tests a sink.
type SinkTestFunc func(t testing.TB, sink *testh.RecordSink)

// execQueryTestCase is called by test functions to execute
// a queryTestCase.
//
// It runs the test case in parallel with others, because a test case against a
// hosted engine such as Databricks spends most of its time on network round
// trips. Call it at most once per t, from a subtest of a parallel test. A test
// case must not write to its source, or to state that other test cases use.
func execQueryTestCase(t *testing.T, tc queryTestCase) { //nolint:thelper
	if tc.skip {
		t.Skip()
	}
	t.Helper()
	t.Parallel()

	switch len(tc.repeatReplace) {
	case 0:
		doExecQueryTestCase(t, tc)
		return
	case 1:
		t.Fatalf("queryTestCase.repeatReplace must be empty or have at least two elements")
		return
	default:
	}

	subTests := make([]queryTestCase, len(tc.repeatReplace))
	for i := range tc.repeatReplace {
		subTests[i] = tc
		subTests[i].name = tu.Name(tc.repeatReplace[i])
		if i == 0 {
			// No need for replacement on first item, it's the original.
			continue
		}

		subTests[i].in = strings.ReplaceAll(
			subTests[i].in,
			tc.repeatReplace[0],
			tc.repeatReplace[i],
		)
	}

	for _, st := range subTests {
		t.Run(st.name, func(t *testing.T) {
			doExecQueryTestCase(t, st)
		})
	}
}

// doExecQueryTestCase is called by execQueryTestCase to
// execute a queryTestCase. This function should not be called
// directly by test functions. The query is executed for each
// of the sources in sakila.SQLAll, rqlite included. To do so, the first
// occurrence of the string "@sakila." is replaced with the
// actual handle of each source. E.g:
//
//	"@sakila | .actor"  -->  "@sakila_pg | .actor"
func doExecQueryTestCase(t *testing.T, tc queryTestCase) {
	t.Helper()

	// Query test cases don't write to their sources (see execQueryTestCase).
	th := testh.New(t, testh.OptReadOnly())
	var handles []string
	for _, handle := range sakila.SQLAll() {
		if reason := th.SourceSkipReason(handle); reason != "" {
			t.Logf("Skipping source %s because %s", handle, reason)
		} else {
			handles = append(handles, handle)
		}
	}

	coll := th.NewCollection(handles...)
	for _, src := range coll.Sources() {
		if !runsFor(tc.onlyFor, src.Type()) {
			continue
		}

		t.Run(string(src.Type()), func(t *testing.T) {
			t.Helper()
			if src.Type() == drivertype.Cassandra {
				skipCassandraCase(t, tc)
			}

			in := strings.Replace(tc.in, "@sakila", src.Handle, 1)
			for _, handle := range testh.ExtractHandlesFromQuery(t, tc.in, false) {
				if reason := testh.New(t).SourceSkipReason(handle); reason != "" {
					t.Skipf("Skipping because %s", reason)
					return
				}
			}

			t.Logf("QUERY:\n\n%s\n\n", in)
			want := tc.wantSQL
			if overrideWant, ok := tc.override.get(src.Type()); ok {
				want = overrideWant
			} else if want != "" && len(testh.ExtractHandlesFromQuery(t, tc.in, false)) <= 1 {
				// Multi-source queries execute on the scratch database
				// (SQLite by default), not the source's dialect, so the
				// Oracle, Databricks and BigQuery transforms don't apply.
				switch src.Type() { //nolint:exhaustive // only types with a transform
				case drivertype.Oracle:
					want = oracleSQL(want)
				case drivertype.Databricks:
					want = databricksSQL(want)
				case drivertype.BigQuery:
					want = bigQuerySQL(want)
				}
			}

			_, err := coll.SetActive(src.Handle, false)
			require.NoError(t, err)

			th := testh.New(t)

			if tc.mysqlAvgVersionSQL && src.Type() == drivertype.MySQL &&
				!th.DBSemverAtLeast(src.Handle, "v8.0.17") {
				want = "" // avg renders (avg(...) + 0e0) below 8.0.17; render is unit-tested elsewhere.
			}

			qc := &libsq.QueryContext{
				Collection: coll,
				Grips:      th.Grips(),
				Args:       tc.args,
			}

			if tc.beforeRun != nil {
				tc.beforeRun(tc, th, qc)
			}

			// Rendering may add setup and cleanup statements to its context.
			renderQC := *qc
			gotRes, gotErr := libsq.SLQ2SQL(th.Context, &renderQC, in)
			if tc.wantErr || tc.wantErrContains != "" {
				require.Error(t, gotErr)
				if tc.wantErrContains != "" {
					require.ErrorContains(t, gotErr, tc.wantErrContains)
				}
				t.Logf("ERROR: %v", gotErr)
				return
			}

			require.NoError(t, gotErr)
			t.Logf("SQL:\n\n%s\n\n", gotRes.SQL)

			// A query on Cassandra renders as CQL, or as the scratch database's SQL
			// for the part that CQL can't do: see TestTableReadPlanner, and
			// TestPlan in drivers/cassandra.
			if want != "" && src.Type() != drivertype.Cassandra {
				require.Equal(t, want, gotRes.SQL)
			}

			if tc.skipExec {
				return
			}

			checkQueryResult(t, th, qc, tc, src, in)
		})
	}
}

// skipCassandraCase skips a test case that can't run on Cassandra. Planning a
// query there looks up its tables and columns, so the case fails if they don't
// exist, though it only checks the SQL. And the dataset has no views.
func skipCassandraCase(t *testing.T, tc queryTestCase) {
	t.Helper()
	tu.SkipIf(t, tc.skipExec, "Cassandra: the query's tables or columns may not exist")
	for _, view := range sakila.AllViews() {
		tu.SkipIf(t, strings.Contains(tc.in, "."+view), "Cassandra: no view %s", view)
	}
}

// assertSinkCellValue returns a SinkTestFunc that asserts that
// the cell at rowi, coli matches val.
func assertSinkCellValue(rowi, coli int, val any) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		assert.Equal(tb, val, sink.Recs[rowi][coli], "record[%d:%d] (%s)", rowi, coli, sink.RecMeta[coli].Name())
	}
}

// oracleInt returns the value an integer-valued result carries for src type:
// int64(n) for every driver except Oracle, where computed integer expressions
// (literals, arithmetic, max/min, native count) surface as decimal.Decimal.
// Oracle reports such results as a bare NUMBER with no integer scale, which sq
// classifies as kind.Decimal to avoid a fractional-value scan crash (issue
// #844); SLQ count()/rownum() are pinned back to int, but other computed
// integers are not. Operand-aware typing that would keep them integer is tracked
// in #838.
func oracleInt(srcType drivertype.Type, n int64) any {
	if srcType == drivertype.Oracle {
		return decimal.NewFromInt(n)
	}
	return n
}

// assertSinkColInt asserts that column coli of every record is the integer n,
// accounting for Oracle surfacing computed integers as decimal (see oracleInt).
func assertSinkColInt(coli int, n int64) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		want := oracleInt(sink.SrcType, n)
		for rowi, rec := range sink.Recs {
			assert.Equal(tb, want, rec[coli], "record[%d:%d] (%s)", rowi, coli, sink.RecMeta[coli].Name())
		}
	}
}

// assertSinkCellInt asserts that cell (rowi, coli) is the integer n, accounting
// for Oracle surfacing computed integers as decimal (see oracleInt).
//
//nolint:unparam // coli is kept for parity with the assertSinkCell/Col family.
func assertSinkCellInt(rowi, coli int, n int64) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		want := oracleInt(sink.SrcType, n)
		assert.Equal(tb, want, sink.Recs[rowi][coli], "record[%d:%d] (%s)", rowi, coli, sink.RecMeta[coli].Name())
	}
}

// assertSinkColValue returns a SinkTestFunc that asserts that
// the column with index coli of each record matches val.
func assertSinkColValue(coli int, val any) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		for rowi, rec := range sink.Recs {
			assert.Equal(tb, val, rec[coli], "record[%d:%d] (%s)", rowi, coli, sink.RecMeta[coli].Name())
		}
	}
}

// assertSinkColFloat returns a SinkTestFunc that asserts that each value of the
// column with index coli is the float64 want. The value must be exact, other
// than for a driver listed in deltas, whose value can differ from want by that
// much.
func assertSinkColFloat(coli int, want float64, deltas map[drivertype.Type]float64) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		for rowi, rec := range sink.Recs {
			require.IsType(tb, want, rec[coli])
			require.InDelta(tb, want, rec[coli], deltas[sink.SrcType], "record[%d:%d] (%s)",
				rowi, coli, sink.RecMeta[coli].Name())
		}
	}
}

// assertSinkColDecimal returns a SinkTestFunc that asserts that column coli has
// kind.Decimal and that each record's value in that column formats to want.
// Asserting the formatted value (rather than a specific Go type) keeps the check
// independent of the scale a backend's cast produced; drivers surface a decimal
// record value as a decimal.Decimal, and a pre-formatted string is also accepted
// defensively. A driver listed in perDriver uses its override value instead of
// want, covering backends like SQLite/rqlite that compute decimal sums in
// floating point and so surface a drifted value. rqlite uses the SQLite entry,
// unless it has its own: see inheritedDriverType. See issue #839.
//
//nolint:unparam // coli is kept for parity with the assertSinkCol family.
func assertSinkColDecimal(coli int, want string, perDriver driverMap) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		w := want
		if override, ok := perDriver.get(sink.SrcType); ok {
			w = override
		}
		require.Equal(tb, kind.Decimal, sink.RecMeta[coli].Kind(),
			"column %d (%s) kind", coli, sink.RecMeta[coli].Name())
		for rowi, rec := range sink.Recs {
			var got string
			switch v := rec[coli].(type) {
			case decimal.Decimal:
				got = stringz.FormatDecimal(v)
			case string:
				got = v
			default:
				require.Fail(tb, "unexpected decimal representation",
					"record[%d:%d] (%s): want decimal.Decimal or string, got %T",
					rowi, coli, sink.RecMeta[coli].Name(), rec[coli])
			}
			require.Equal(tb, w, got, "record[%d:%d] (%s)",
				rowi, coli, sink.RecMeta[coli].Name())
		}
	}
}

// assertSinkColKind returns a SinkTestFunc that asserts that the column with
// index coli has kind k, independent of any row values (so it also works when
// the column is all-NULL, e.g. a sum() over an empty result set).
func assertSinkColKind(coli int, k kind.Kind) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		require.Equal(tb, k, sink.RecMeta[coli].Kind(),
			"column %d (%s) kind", coli, sink.RecMeta[coli].Name())
	}
}

// assertSinkColValue returns a SinkTestFunc that asserts that
// the name of column with index coli matches name.
func assertSinkColName(coli int, name string) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		got := sink.RecMeta[coli].Name()
		// Oracle uppercases quoted identifiers (table names, column names,
		// and AS aliases — see enquoteOracle), so column-name assertions
		// against Oracle compare case-insensitively. Test inputs and
		// expected names stay in their natural lowercase form for
		// consistency with other drivers.
		if sink.SrcType == drivertype.Oracle {
			if !strings.EqualFold(name, got) {
				assert.Equal(tb, name, got, "column %d", coli)
			}
			return
		}
		assert.Equal(tb, name, got, "column %d", coli)
	}
}

// assertSinkColMungedNames returns a SinkTestFunc that matches col names.
func assertSinkColMungedNames(names ...string) SinkTestFunc {
	return func(tb testing.TB, sink *testh.RecordSink) {
		tb.Helper()
		gotNames := sink.RecMeta.MungedNames()
		// Oracle uppercases quoted identifiers (table names, column names,
		// and AS aliases — see enquoteOracle), so column-name assertions
		// against Oracle compare case-insensitively. Test inputs and
		// expected names stay in their natural lowercase form for
		// consistency with other drivers.
		if sink.SrcType == drivertype.Oracle && len(names) == len(gotNames) {
			match := true
			for i := range names {
				if !strings.EqualFold(names[i], gotNames[i]) {
					match = false
					break
				}
			}
			if match {
				return
			}
		}
		if sink.SrcType == drivertype.Cassandra {
			// SELECT * returns the columns that aren't in the primary key in
			// alphabetical order.
			assert.ElementsMatch(tb, names, gotNames)
			return
		}
		assert.Equal(tb, names, gotNames)
	}
}
