package cassandra_test

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/cassandra"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// noScan returns src without its option that allows full table scans.
func noScan(src *source.Source) *source.Source {
	src = src.Clone()
	src.Options = options.Options{}
	return src
}

// TestPlan checks the CQL that executes a query, or that reads the tables of
// one that the scratch database executes, and which queries are refused by
// default because they read a whole table.
func TestPlan(t *testing.T) {
	t.Parallel()
	const refused = "refused"

	th := testh.New(t)
	allowScan := th.Source(sakila.Cass)
	events := createTable(t, th, allowScan, `(dev text, "Day" date, ts timestamp, seq int, v int, tag text, `+
		`price decimal, f double, n int STATIC, PRIMARY KEY ((dev, "Day"), ts, seq)) `+
		`WITH CLUSTERING ORDER BY (ts DESC, seq ASC)`)
	th.ExecSQL(allowScan, "CREATE INDEX ON "+events+" (tag)")
	labels := createTable(t, th, allowScan, "(name text PRIMARY KEY)")
	tblNames := strings.NewReplacer(".ev", "."+events, ".lb", "."+labels)
	shortNames := strings.NewReplacer(events, "ev", labels, "lb")
	pinned := `.ev | where(.dev == "a" && .Day == "2024-05-01"`
	const wherePinned = ` FROM "ev" WHERE "dev" = 'a' AND "Day" = '2024-05-01'`

	testCases := []struct {
		name string
		in   string

		// want is the CQL. If it's refused, wantScan is the CQL that executes
		// if full scans are allowed.
		want     string
		wantScan string

		// staged is true if the scratch database executes the query.
		staged bool
	}{
		{name: "table", in: `.actor`, want: `SELECT * FROM "actor"`},
		{
			name: "cols", in: `.actor | .first_name:fn, .actor_id`,
			want: `SELECT "first_name" AS "fn", "actor_id" FROM "actor"`,
		},
		{
			name: "repeated-cols", in: `.actor | .actor_id, .actor_id`,
			want: `SELECT "actor_id", "actor_id" FROM "actor"`,
		},
		{name: "limit", in: `.actor | .[0:10]`, want: `SELECT * FROM "actor" LIMIT 10`},
		{
			name: "offset", in: `.actor | .[10:20]`,
			want: `SELECT * FROM "actor" LIMIT 20 /* sq skips the first 10 rows */`,
		},
		{
			// The offset plus the limit is more than an int.
			name: "offset-max", in: `.actor | .[99999999999999999999]`,
			want: refused, wantScan: `SELECT * FROM "actor"`, staged: true,
		},
		{
			name: "offset-max-staged", in: `.actor | .[99999999999999999999] | count`,
			want: refused, wantScan: `SELECT (int)1 AS "1" FROM "actor"`, staged: true,
		},
		{
			name: "no-rows-backwards", in: `.actor | .[5:2]`,
			want: `SELECT * FROM "actor" /* sq returns the columns, and no rows */`,
		},
		{
			name: "no-rows", in: `.actor | .[0:0]`,
			want: `SELECT * FROM "actor" /* sq returns the columns, and no rows */`,
		},
		{
			name: "no-rows-sorted", in: `.actor | order_by(.last_name) | .[5:5]`,
			want: `SELECT * FROM "actor" /* sq returns the columns, and no rows */`,
		},
		{
			name: "no-rows-filtered", in: `.actor | where(.first_name == "TOM") | .[0:0]`,
			want: `SELECT * FROM "actor" /* sq returns the columns, and no rows */`,
		},
		{
			name: "no-rows-unique", in: `.actor | .first_name | unique | .[0:0]`,
			want: `SELECT "first_name" FROM "actor" /* sq returns the columns, and no rows */`,
		},
		{
			name: "no-rows-count", in: `.actor | count | .[0:0]`,
			want: `SELECT (int)1 AS "1" FROM "actor" /* sq returns the columns, and no rows */`, staged: true,
		},
		{
			name: "no-rows-join", in: `.actor | join(.film_actor, .actor_id) | .[0:0]`,
			want: `SELECT * FROM "actor" /* sq returns the columns, and no rows */` + "\n" +
				`SELECT * FROM "film_actor" /* sq returns the columns, and no rows */`,
			staged: true,
		},
		{name: "sort-table", in: `.actor | order_by(.last_name)`, want: `SELECT * FROM "actor"`, staged: true},
		{
			name: "sort-table-limit", in: `.actor | order_by(.last_name) | .[0:3]`,
			want: refused, wantScan: `SELECT * FROM "actor"`, staged: true,
		},

		{name: "key", in: `.actor | where(.actor_id == 1)`, want: `SELECT * FROM "actor" WHERE "actor_id" = 1`},
		{
			name: "keys", in: `.actor | where(.actor_id == 1 || 2 == .actor_id)`,
			want: `SELECT * FROM "actor" WHERE "actor_id" IN (1, 2)`,
		},
		{
			name: "key-or-invalid-value", in: `.actor | where(.actor_id == 1 || .actor_id == 1.5)`,
			want: refused, wantScan: `SELECT * FROM "actor"`, staged: true,
		},
		{
			name: "key-or-empty", in: `.lb | where(.name == "" || .name == "a")`,
			want: `SELECT * FROM "lb" WHERE "name" IN ('a')`,
		},
		{name: "partition", in: pinned + `)`, want: `SELECT *` + wherePinned},
		{
			name: "half-a-partition-key", in: `.ev | where(.dev == "a")`,
			want: refused, wantScan: `SELECT * FROM "ev" WHERE "dev" = 'a' ALLOW FILTERING`,
		},
		{
			name: "clustering-range", in: pinned + ` && .ts >= "2024-05-01T10:00:00Z" && .ts < "2024-05-01T11:00:00Z")`,
			want: `SELECT *` + wherePinned + ` AND "ts" >= '2024-05-01T10:00:00.000Z' AND "ts" < '2024-05-01T11:00:00.000Z'`,
		},
		{
			// The server filters the rows of one partition.
			name: "filter-in-partition", in: pinned + ` && .v > 5) | .[0:3]`,
			want: `SELECT *` + wherePinned + ` AND "v" > 5 LIMIT 3 ALLOW FILTERING`,
		},
		{name: "index", in: `.ev | where(.tag == "x")`, want: `SELECT * FROM "ev" WHERE "tag" = 'x'`},
		{
			name: "index-and-filter", in: `.ev | where(.v < 3 && .tag == "x")`,
			want: `SELECT * FROM "ev" WHERE "tag" = 'x' AND "v" < 3 ALLOW FILTERING`,
		},
		{
			name: "not-indexed", in: `.actor | where(.first_name == "TOM")`,
			want: refused, wantScan: `SELECT * FROM "actor" WHERE "first_name" = 'TOM' ALLOW FILTERING`,
		},
		{
			// A limit doesn't bound the rows that are read to find matches.
			name: "not-indexed-limit", in: `.actor | where(.first_name == "TOM") | .[0:1]`,
			want: refused, wantScan: `SELECT * FROM "actor" WHERE "first_name" = 'TOM' LIMIT 1 ALLOW FILTERING`,
		},

		{
			name: "clustering-order", in: pinned + `) | order_by(.ts, .seq-) | .[0:5]`,
			want: `SELECT *` + wherePinned + ` ORDER BY "ts", "seq" DESC LIMIT 5`,
		},
		{
			// Cassandra can only reverse the order of the whole key.
			name: "other-order", in: pinned + `) | order_by(.ts, .seq) | .[0:5]`,
			want: `SELECT *` + wherePinned, staged: true,
		},
		{
			name: "order-by-alias-of-another-column", in: pinned + `) | .v:ts, .ts:v | order_by(.ts)`,
			want: `SELECT "ts", "v"` + wherePinned, staged: true,
		},

		{
			// Cassandra can't combine the filters.
			name: "index-and-keys", in: `.ev | where(.tag == "x" && (.dev == "a" || .dev == "b"))`,
			want: `SELECT * FROM "ev" WHERE "tag" = 'x'`, staged: true,
		},
		{
			// Cassandra can compare the digits, in which 1.5 isn't 1.50.
			name: "decimal-equality", in: pinned + ` && .price == 1.5)`,
			want: `SELECT *` + wherePinned + ` AND "price" >= 1.5 AND "price" <= 1.5 ALLOW FILTERING`,
		},
		{
			name: "decimal-range", in: pinned + ` && .price > 1.5)`,
			want: `SELECT *` + wherePinned + ` AND "price" > 1.5 ALLOW FILTERING`,
		},

		// Cassandra compares these values differently, so it can't filter on them.
		{name: "float-zero", in: pinned + ` && .f >= 0)`, want: `SELECT *` + wherePinned, staged: true},
		{name: "null", in: pinned + ` && .v == null)`, want: `SELECT *` + wherePinned, staged: true},
		{
			name: "microseconds", in: pinned + ` && .ts > "2024-05-01T10:00:00.000001Z")`,
			want: `SELECT *` + wherePinned, staged: true,
		},

		{name: "count-partition", in: pinned + `) | count`, want: `SELECT count(*) AS "count"` + wherePinned},
		{name: "count-table", in: `.actor | count`, want: `SELECT count(*) AS "count" FROM "actor"`},
		{name: "count-table-alias", in: `.actor | count:n`, want: `SELECT count(*) AS "n" FROM "actor"`},
		{
			name: "count-not-indexed", in: `.actor | where(.first_name == "TOM") | count`,
			want: refused, wantScan: `SELECT count(*) AS "count" FROM "actor" WHERE "first_name" = 'TOM' ALLOW FILTERING`,
		},
		{
			// CQL has no OR.
			name: "count-or", in: `.actor | where(.first_name == "TOM" || .last_name == "CAGE") | count`,
			want: refused, wantScan: `SELECT "first_name", "last_name" FROM "actor"`, staged: true,
		},
		{
			name: "count-offset", in: `.actor | .[5:] | count`,
			want: refused, wantScan: `SELECT (int)1 AS "1" FROM "actor"`, staged: true,
		},
		{
			name: "count-join", in: `.actor | join(.film_actor, .actor_id) | count`,
			want: refused, wantScan: "SELECT \"actor_id\" FROM \"actor\"\nSELECT \"actor_id\" FROM \"film_actor\"", staged: true,
		},
		{
			name: "count-unique", in: `.actor | .first_name | unique | count`,
			want: refused, wantScan: `SELECT "first_name" FROM "actor"`, staged: true,
		},
		{
			name: "max-table", in: `.actor | max(.actor_id)`,
			want: refused, wantScan: `SELECT "actor_id" FROM "actor"`, staged: true,
		},
		{
			name: "count-limit", in: `.actor | count | .[0:1]`,
			want: refused, wantScan: `SELECT (int)1 AS "1" FROM "actor"`, staged: true,
		},
		{name: "sum", in: pinned + `) | sum(.v)`, want: `SELECT "v"` + wherePinned, staged: true},
		{
			name: "unique-partition-keys", in: `.ev | .dev, .Day | unique`,
			want: refused, wantScan: `SELECT DISTINCT "dev", "Day" FROM "ev"`,
		},
		{
			name: "unique", in: `.actor | .first_name | unique`,
			want: refused, wantScan: `SELECT "first_name" FROM "actor"`, staged: true,
		},
		{
			name: "join", in: `.actor | join(.film_actor, .actor_id)`,
			want: refused, wantScan: "SELECT * FROM \"actor\"\nSELECT * FROM \"film_actor\"", staged: true,
		},
		{
			name: "join-keys",
			in: `.actor:a | join(.film_actor:fa, .actor_id) | where(.a.actor_id == 1 && .fa.actor_id == 1) ` +
				`| .a.last_name, .fa.film_id`,
			want: `SELECT "actor_id", "last_name" FROM "actor" WHERE "actor_id" = 1` + "\n" +
				`SELECT "actor_id", "film_id" FROM "film_actor" WHERE "actor_id" = 1`,
			staged: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, scan := range []bool{false, true} {
				th := testh.New(t)
				src := allowScan
				want := tc.want
				if !scan {
					src = noScan(allowScan)
				} else if want == refused {
					want = tc.wantScan
				}
				coll := &source.Collection{}
				require.NoError(t, coll.Add(src.Clone()))
				qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}

				in := src.Handle + tblNames.Replace(tc.in)
				res, err := libsq.SLQ2SQL(th.Context, qc, in)
				if want == refused {
					require.ErrorIs(t, err, errors.ErrUnsupported)
					unavailable, ok := errz.As[*driver.FeatureUnavailableError](err)
					require.True(t, ok)
					require.Equal(t, driver.ReasonDisabled, unavailable.Reason)
					require.Contains(t, unavailable.HumanError(), ": disabled by option "+cassandra.OptAllowFullScan.Key()+"\n")
					continue
				}
				require.NoError(t, err)

				got := res.SQL
				require.Equal(t, tc.staged, res.Target != src.Handle, "target: %s", res.Target)
				if tc.staged {
					reads := lo.Map(res.Reads, func(read libsq.RenderedRead, _ int) string { return read.SQL })
					got = strings.Join(reads, "\n")
				}
				require.Equal(t, want, shortNames.Replace(got))

				if scan == (tc.want == refused) {
					// The server accepts what's planned.
					_, err = th.QuerySLQWithContext(in, qc)
					require.NoError(t, err)
				}
			}
		})
	}
}

// TestFilter checks that a filter matches the same rows whether Cassandra or the
// scratch database evaluates it, though each represents some values
// differently.
func TestFilter(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, `(p int, id int, ts timestamp, d date, tm time, f float, db double, dc decimal, `+
		`b boolean, u uuid, ip inet, bl blob, t text, n bigint, PRIMARY KEY (p, id))`)
	if th.DBSemverAtLeast(src.Handle, "v5.0.0") {
		// The index finds "ABC" for "abc".
		th.ExecSQL(src, "CREATE CUSTOM INDEX ON "+tbl+
			" (t) USING 'StorageAttachedIndex' WITH OPTIONS = {'case_sensitive': 'false'}")
	}
	for _, vals := range []string{
		`1, '2024-05-01T10:00:00.500Z', '2024-05-01', '10:00:00', 1.1, 9007199254740992, 1.50, true, ` +
			`8f3e9c2a-0000-4000-8000-0000000000ab, '2001:db8::1', 0x616263, 'abc', 9007199254740993`,
		`2, '2024-05-01T10:00:00Z', '2024-05-02', '10:00:00.000000001', 2, 1000000000000000128, 1.6, false, ` +
			`00000000-0000-4000-8000-000000000000, '10.0.0.1', 0x, 'ABC', 9007199254740992`,
		`3, null, null, null, null, null, 9007199254740993, null, null, null, null, '5', null`,
		`4, null, null, null, null, null, 9007199254740992, null, null, null, null, '-0', null`,
	} {
		th.ExecSQL(src, "INSERT INTO "+tbl+" (p, id, ts, d, tm, f, db, dc, b, u, ip, bl, t, n) VALUES (1, "+vals+")")
	}

	testCases := map[string][]int64{
		`.ts == "2024-05-01 10:00:00.5"`:               {1},
		`.ts == "2024-05-01T12:00:00.500+02:00"`:       {1},
		`.ts != "2024-05-01T10:00:00.500Z"`:            {2},
		`.ts < "2024-05-01T10:00:00.5Z"`:               {2},
		`.ts < "2024-05-01T10:00:00.0001Z"`:            {2},
		`.d == "2024-05-01"`:                           {1},
		`.d < "2024-05-01T12:00:00Z"`:                  {1},
		`.tm == "10:00"`:                               {1},
		`.tm > "10:00"`:                                {2},
		`.f == 1.1`:                                    {1},
		`.f == 1.10000001`:                             {},
		`.f < 1.10000001`:                              {1},
		`.db == 9007199254740993`:                      {},
		`.db < 9007199254740993`:                       {1},
		`.db == 1000000000000000100`:                   {},
		`.db == 1000000000000000128`:                   {2},
		`.f == "0x1p1"`:                                {},
		`.db == "Infinity"`:                            {},
		`.dc == 1.5`:                                   {1},
		`.dc == 9007199254740993.0`:                    {3},
		`.b == true`:                                   {1},
		`.b == "true"`:                                 {1},
		`.t == true`:                                   {},
		`.u == "8F3E9C2A-0000-4000-8000-0000000000AB"`: {1},
		`.u == "8f3e9c2a0000400080000000000000ab"`:     {1},
		`.u < "8f3e9c2a-0000-4000-8000-0000000000ab"`:  {2},
		`.ip == "2001:0DB8::1"`:                        {1},
		`.ip > "10.0.0.1"`:                             {1},
		`.bl == "abc"`:                                 {1},
		`.t == "abc"`:                                  {1},
		`.t == 5`:                                      {3},
		`.t == -0`:                                     {},
		`.t == "hé"`:                                   {},
		`.id == "\u00a02"`:                             {},
		`.id > "\u22120"`:                              {},
		`.n == 9007199254740993`:                       {1},
		`.n == 9007199254740993.0`:                     {1},
		`(.b == false || .b == 1.0)`:                   {1, 2},
		`(.id == 1 || .id == 2.0000000000000001)`:      {1, 2},
	}
	for filter, want := range testCases {
		t.Run(filter, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			for _, where := range []string{
				".p == 1 && " + filter,
				".p == 1 && (" + filter + " || .id == 99)", // Not a filter that CQL has.
			} {
				sink, err := th.QuerySLQ(src.Handle+"."+tbl+" | where("+where+") | .id | order_by(.id)", nil)
				require.NoError(t, err)
				got := lo.Map(sink.Recs, func(rec record.Record, _ int) int64 { return rec[0].(int64) })
				require.Equal(t, want, got, where)
			}
		})
	}
}

// TestScratch_inexact checks that a query fails if SQLite, the scratch database,
// would change a value.
func TestScratch_inexact(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, "(id int PRIMARY KEY, f double, dc decimal)")
	th.ExecSQL(src, "INSERT INTO "+tbl+" (id, f, dc) VALUES (1, NaN, 12345678901234567890.123)")

	for col, val := range map[string]string{"f": "NaN", "dc": "12345678901234567890.123"} {
		_, err := th.QuerySLQ(src.Handle+"."+tbl+" | .id + 1, ."+col, nil)
		require.ErrorContains(t, err, "column {"+col+"}: the scratch database (sqlite3) can't hold "+val)
	}
	_, err := th.QuerySLQ(src.Handle+"."+tbl+" | .id + 1", nil)
	require.NoError(t, err, "the query doesn't read the values")

	_, err = th.QuerySLQ(src.Handle+"."+tbl+" | where(.dc == 1.23456789012345678 || .id == 2)", nil)
	require.ErrorContains(t, err,
		"column {dc}: the scratch database (sqlite3) can't exactly hold the value to compare it with")
	require.NotContains(t, err.Error(), "1.23456789012345678")
}

// TestInsert_lastRowWins checks that when rows with the same primary key are
// inserted at once, the last one is kept, as if they were inserted in turn.
func TestInsert_lastRowWins(t *testing.T) {
	t.Parallel()
	const numRows, numKeys = 5000, 7

	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, "(id int PRIMARY KEY, n int, l list<int>)")

	origin := createSQLite(t, th, "CREATE TABLE t (id INTEGER, n INTEGER, l TEXT)",
		`WITH RECURSIVE c(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM c WHERE i < 4999)
INSERT INTO t SELECT i % 7, i, '[' || i || ']' FROM c`)
	require.NoError(t, testrun.New(th.Context, t, nil).Add(*origin, *src).
		Exec(origin.Handle+".t", "--insert", src.Handle+"."+tbl))

	sink, err := th.QuerySQL(src, nil, "SELECT id, n, l FROM "+tbl)
	require.NoError(t, err)
	require.Len(t, sink.Recs, numKeys)
	for _, rec := range sink.Recs {
		n := rec[1].(int64)
		require.GreaterOrEqual(t, n, int64(numRows-numKeys), "key %d", rec[0])
		require.Equal(t, fmt.Sprintf("[%d]", n), rec[2])
	}
}

// TestInsert_errors checks what a failed insert reports.
func TestInsert_errors(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	testCases := []struct {
		name    string
		row     string // The row after (1, 1).
		ddl     string // Empty for a table that doesn't exist.
		wantErr string
	}{
		{name: "null-key", row: "NULL, 2", ddl: "(id int PRIMARY KEY, n int)", wantErr: "null"},
		{
			name: "wrong-type", row: "2, 'abc'", ddl: "(id int PRIMARY KEY, n int)",
			wantErr: "column {n}: can't convert {abc} to int",
		},
		{
			name: "counter-table", row: "2, 2", ddl: "(id int PRIMARY KEY, n counter)",
			wantErr: "not allowed on counter tables",
		},
		{name: "no-table", row: "2, 2", wantErr: "creating table"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dest := "no_such_table"
			if tc.ddl != "" {
				dest = createTable(t, th, src, tc.ddl)
			}
			origin := createSQLite(t, th, "CREATE TABLE t (id, n)", "INSERT INTO t VALUES (1, 1), ("+tc.row+")")
			err := testrun.New(th.Context, t, nil).Add(*origin, *src).Hush().
				Exec(origin.Handle+".t", "--insert", src.Handle+"."+dest)
			require.ErrorContains(t, err, tc.wantErr)

			if tc.ddl == "" {
				require.ErrorIs(t, err, errors.ErrUnsupported)
				return
			}
			// Whether the first row is written depends on when the second one
			// fails, but the error always tells.
			partial, ok := errz.As[*libsq.PartialWriteError](err)
			require.True(t, ok, "got: %v", err)
			sink, err := th.QuerySQL(src, nil, "SELECT id FROM "+dest)
			require.NoError(t, err)
			require.Len(t, sink.Recs, int(partial.Written))
			require.Zero(t, partial.Unconfirmed)
			require.False(t, partial.MayHaveCreated)
		})
	}
}

// createSQLite returns a new SQLite source, on which it executes stmts.
func createSQLite(t *testing.T, th *testh.Helper, stmts ...string) *source.Source {
	t.Helper()
	src := &source.Source{
		Handle:   "@" + stringz.UniqSuffix("origin"),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "origin.db"))),
	}
	for _, stmt := range stmts {
		th.ExecSQL(src, stmt)
	}
	return src
}

// TestOpen_errors checks the errors for a location that's wrong.
func TestOpen_errors(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	loc, err := url.Parse(th.Source(sakila.Cass).Location.Reveal())
	require.NoError(t, err)

	badKeyspace, badPass := *loc, *loc
	badKeyspace.Path = "/no_such_keyspace"
	badPass.User = url.UserPassword(loc.User.Username(), "wr0ng")
	for _, tc := range []struct {
		loc     url.URL
		wantErr string
	}{
		{loc: badKeyspace, wantErr: "keyspace {no_such_keyspace} does not exist"},
		{loc: badPass, wantErr: "incorrect"},
	} {
		_, err = th.Grips().Open(th.Context, &source.Source{
			Handle:   "@bad_" + stringz.Uniq8(),
			Location: location.Parse(drivertype.Cassandra, tc.loc.String()),
		}, driver.ModeReadOnly)
		require.ErrorContains(t, err, tc.wantErr)
		require.NotContains(t, err.Error(), "wr0ng")
	}
}

func TestTableMetadata(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, `("Room" text, shard int, ts timestamp, seq int, zone text STATIC, body text, `+
		`tags set<text>, PRIMARY KEY (("Room", shard), ts, seq)) `+
		`WITH CLUSTERING ORDER BY (ts DESC, seq ASC) AND comment = 'Chat messages'`)
	th.ExecSQL(src, "CREATE INDEX "+tbl+"_body ON "+tbl+" (body)")
	th.ExecSQL(src, "CREATE INDEX "+tbl+"_tags ON "+tbl+" (values(tags))")

	md, err := th.TableMetadata(src, tbl)
	require.NoError(t, err)
	require.Equal(t, "sakila."+tbl, md.FQName)
	require.Equal(t, "Chat messages", md.Comment)
	require.Equal(t, int64(-1), md.RowCount)
	require.Equal(t, &metadata.Layout{
		SortOrder: []*metadata.SortKeyPart{
			{KeyPart: metadata.KeyPart{Column: "ts"}, Direction: metadata.SortDesc},
			{KeyPart: metadata.KeyPart{Column: "seq"}, Direction: metadata.SortAsc},
		},
		Partitioning: &metadata.Partitioning{
			Method: metadata.PartitionValue,
			Keys:   []*metadata.KeyPart{{Column: "Room"}, {Column: "shard"}},
		},
	}, md.Layout)
	require.Equal(t, []*metadata.Index{
		{Name: tbl + "_body", Table: tbl, Columns: []string{"body"}, Type: "legacy_local_table"},
		{Name: tbl + "_tags", Table: tbl, Columns: []string{"tags"}, Type: "legacy_local_table"},
	}, md.Indexes)

	// The columns are in the order in which SELECT * returns them.
	sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+tbl)
	require.NoError(t, err)
	require.Equal(t, sink.RecMeta.Names(), lo.Map(md.Columns, func(col *metadata.Column, _ int) string {
		// The table has a static column, so a clustering column can be NULL.
		require.Equal(t, !slices.Contains([]string{"Room", "shard"}, col.Name), col.Nullable, col.Name)
		return col.Name
	}))
}

// TestDiff_staticOnly checks that a diff works on a table with a partition that
// has only static values. Its clustering column is NULL.
func TestDiff_staticOnly(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, "(p int, c int, s text STATIC, v text, PRIMARY KEY (p, c))")
	th.ExecSQL(src, "INSERT INTO "+tbl+" (p, c, v) VALUES (1, 1, 'a')")
	th.ExecSQL(src, "INSERT INTO "+tbl+" (p, s) VALUES (2, 'only')")

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("diff", "--data", src.Handle+"."+tbl, src.Handle+"."+tbl))
}

// TestUnique_equalKeys checks that unique returns one of several partition keys
// that are equal in SLQ, though Cassandra distinguishes them.
func TestUnique_equalKeys(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	for typ, vals := range map[string][]string{
		"decimal": {"1.5", "1.50"},
		"double":  {"0.0", "-0.0"},
		"float":   {"0.0", "-0.0"},
	} {
		tbl := createTable(t, th, src, "(k "+typ+" PRIMARY KEY)")
		for _, val := range vals {
			th.ExecSQL(src, "INSERT INTO "+tbl+" (k) VALUES ("+val+")")
		}
		for _, suffix := range []string{"", " | .[0:5]", " | order_by(.k)"} {
			sink, err := th.QuerySLQ(src.Handle+"."+tbl+" | .k | unique"+suffix, nil)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1, "%s%s", typ, suffix)
		}
	}
}

// TestAggregate checks that the min or max of a column has the column's kind,
// and that it compares with the value of an --arg.
func TestAggregate(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, "(id int PRIMARY KEY, ts timestamp, d date, tm time, b boolean, n int, "+
		"f float, db double, dc decimal, t text, u uuid)")
	th.ExecSQL(src, "INSERT INTO "+tbl+" (id, ts, d, tm, b, n, f, db, dc, t, u) VALUES (1, '2024-05-01T10:00:00.5Z', "+
		"'2024-05-01', '10:00:00', true, 7, 1.1, 2.5, 1.5, 'a', 8f3e9c2a-0000-4000-8000-0000000000ab)")
	th.ExecSQL(src, "INSERT INTO "+tbl+" (id, db) VALUES (2, Infinity)")

	for _, tc := range []struct {
		col  string
		kind kind.Kind
		arg  string
	}{
		{col: "ts", kind: kind.Datetime, arg: "2024-05-01T10:00:00.5Z"},
		{col: "d", kind: kind.Date, arg: "2024-05-01"},
		{col: "tm", kind: kind.Time, arg: "10:00"},
		{col: "b", kind: kind.Bool, arg: "true"},
		{col: "n", kind: kind.Int, arg: "7"},
		{col: "f", kind: kind.Float, arg: "1.10"},
		{col: "db", kind: kind.Float, arg: "2.5"},
		{col: "dc", kind: kind.Decimal, arg: "1.50"},
		{col: "t", kind: kind.Text, arg: "a"},
		{col: "u", kind: kind.UUID, arg: "8F3E9C2A-0000-4000-8000-0000000000AB"},
	} {
		direct, err := th.QuerySLQ(src.Handle+"."+tbl+" | where(.id == 1) | ."+tc.col, nil)
		require.NoError(t, err, tc.col)
		for _, query := range []string{
			"max(." + tc.col + ")",
			".id, max(." + tc.col + "):m | .[0:5] | max(.m)",
			"max(." + tc.col + "):m, .id | group_by(.id) | having(.m == $x)",
		} {
			sink, err := th.QuerySLQ(src.Handle+"."+tbl+" | where(.id == 1) | "+query, map[string]any{"x": tc.arg})
			require.NoError(t, err, query)
			require.Len(t, sink.Recs, 1, query)
			require.Equal(t, tc.kind, sink.RecMeta[0].Kind(), query)
			require.Equal(t, direct.Recs[0][0], sink.Recs[0][0], query)
		}
	}

	sink, err := th.QuerySLQ(src.Handle+"."+tbl+" | .id, max(.db):m | group_by(.id) | having(.m == $x)",
		map[string]any{"x": "Infinity"})
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Equal(t, int64(2), sink.Recs[0][0])
}

// TestNativeTypeName checks user-defined types with the names that typeName
// returns for other types.
func TestNativeTypeName(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)

	// The names are fixed, so the types need a keyspace of their own.
	keyspace := stringz.UniqTableName("cass_test")
	th.ExecSQL(src, "CREATE KEYSPACE "+keyspace+
		" WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}")
	t.Cleanup(func() { th.ExecSQL(src, "DROP KEYSPACE "+keyspace) })
	th.ExecSQL(src, "CREATE TYPE "+keyspace+`."counter" (x int)`)
	th.ExecSQL(src, "CREATE TYPE "+keyspace+`."custom" (x int)`)
	th.ExecSQL(src, "CREATE TABLE "+keyspace+`.t (id int PRIMARY KEY, a "counter", b int, c "custom")`)
	th.ExecSQL(src, "INSERT INTO "+keyspace+".t (id, a, b, c) VALUES (1, {x: 2}, 3, {x: 4})")
	src = src.Clone()
	src.Schema = keyspace

	md, err := th.TableMetadata(src, "t")
	require.NoError(t, err)
	require.Equal(t, `"counter"`, md.Column("a").ColumnType)
	require.Equal(t, kind.Text, md.Column("a").Kind)
	require.Equal(t, kind.Int, md.Column("b").Kind)
	require.Equal(t, `"custom"`, md.Column("c").ColumnType)
	require.Equal(t, kind.Text, md.Column("c").Kind)

	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	sink, err := th.QuerySLQWithContext(src.Handle+`.t | where(.a == "{\"x\":2}") | .c`,
		&libsq.QueryContext{Collection: coll, Grips: th.Grips()})
	require.NoError(t, err)
	require.Equal(t, `{"x":4}`, sink.Recs[0][0])
}

// TestVirtualKeyspace checks a keyspace whose tables aren't in system_schema.
func TestVirtualKeyspace(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := noScan(th.Source(sakila.Cass))
	src.Schema = "system_views"

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.NotNil(t, md.Table("settings"))

	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	sink, err := th.QuerySLQWithContext(src.Handle+`.settings | where(.name == "cluster_name") | .value`,
		&libsq.QueryContext{Collection: coll, Grips: th.Grips()})
	require.NoError(t, err)
	require.Equal(t, md.Catalog, sink.Recs[0][0])
}

// TestAlterTable checks that a query uses the current columns of a table that
// has changed since an earlier query on the same connection.
func TestAlterTable(t *testing.T) {
	t.Parallel()
	for _, query := range []string{
		"",
		" | .[0:0]",
		" | order_by(.id)",
		" | where(.id == 1)",
	} {
		t.Run("query"+query, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(sakila.Cass)
			tbl := createTable(t, th, src, "(id int PRIMARY KEY, a text)")
			requireCols := func(want ...string) {
				t.Helper()
				sink, err := th.QuerySLQ(src.Handle+"."+tbl+query, nil)
				require.NoError(t, err)
				require.Equal(t, want, sink.RecMeta.Names())
			}

			requireCols("id", "a")
			th.ExecSQL(src, "ALTER TABLE "+tbl+" ADD b int")
			requireCols("id", "a", "b")
			_, err := th.QuerySLQ(src.Handle+"."+tbl+" | where(.id == 1) | .b", nil)
			require.NoError(t, err)
			th.ExecSQL(src, "ALTER TABLE "+tbl+" DROP a")
			requireCols("id", "b")
			_, err = th.QuerySLQ(src.Handle+"."+tbl+" | where(.id == 1) | .a", nil)
			require.Error(t, err)
		})
	}
}

// TestNoRows_unorderedFilter checks that a query that needs none of a table's
// rows doesn't fail because of a filter that the scratch database can't
// evaluate.
func TestNoRows_unorderedFilter(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, "(id int, tu timeuuid, v int, PRIMARY KEY (id, tu))")
	in := src.Handle + "." + tbl + ` | where(.id == 1 && .tu > "50554d6e-29bb-11e5-b345-feff819cdc9f")`

	for suffix, wantRecs := range map[string]int{
		" | .[0:0] | count":   1,
		" | count | .[0:0]":   0,
		" | sum(.v) | .[0:0]": 0,
	} {
		sink, err := th.QuerySLQ(in+suffix, nil)
		require.NoError(t, err, suffix)
		require.Len(t, sink.Recs, wantRecs, suffix)
	}
}

// TestDropIndex checks that a query that relied on an index is refused once the
// index is gone, though the same connection planned it before.
func TestDropIndex(t *testing.T) {
	t.Parallel()
	for name, where := range map[string]string{
		"index":            `.tag == "x"`,
		"index-and-filter": `.tag == "x" && .v == 1`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := noScan(th.Source(sakila.Cass))
			tbl := createTable(t, th, src, "(id int PRIMARY KEY, tag text, v int)")
			th.ExecSQL(src, "CREATE INDEX "+tbl+"_tag ON "+tbl+" (tag)")
			coll := &source.Collection{}
			require.NoError(t, coll.Add(src))
			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			query := src.Handle + "." + tbl + " | where(" + where + ")"

			_, err := th.QuerySLQWithContext(query, qc)
			require.NoError(t, err)
			th.ExecSQL(src, "DROP INDEX "+tbl+"_tag")
			_, err = th.QuerySLQWithContext(query, qc)
			require.ErrorIs(t, err, errors.ErrUnsupported)
		})
	}
}

// TestMaterializedView checks that a materialized view is inspected as a view,
// with its definition, and that a query can read it.
func TestMaterializedView(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	sink, err := th.QuerySQL(src, nil,
		"SELECT value FROM system_views.settings WHERE name = 'materialized_views_enabled'")
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	tu.SkipIf(t, sink.Recs[0][0] != "true", "the server has materialized_views_enabled: false")

	// The counts are of a whole keyspace, so the view needs one of its own.
	keyspace := stringz.UniqTableName("cass_test")
	th.ExecSQL(src, "CREATE KEYSPACE "+keyspace+
		" WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}")
	t.Cleanup(func() { th.ExecSQL(src, "DROP KEYSPACE "+keyspace) })
	th.ExecSQL(src, "CREATE TABLE "+keyspace+".person (id int PRIMARY KEY, name text)")
	th.ExecSQL(src, "CREATE MATERIALIZED VIEW "+keyspace+".person_by_name AS SELECT * FROM "+keyspace+".person "+
		"WHERE name IS NOT NULL AND id IS NOT NULL PRIMARY KEY (name, id)")
	src = noScan(src)
	src.Schema = keyspace

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, int64(1), srcMeta.TableCount)
	require.Equal(t, int64(1), srcMeta.ViewCount)
	require.Equal(t, []string{"person", "person_by_name"}, srcMeta.TableNames())
	require.Empty(t, srcMeta.Table("person").ViewDefinition)

	tblMeta, err := th.TableMetadata(src, "person_by_name")
	require.NoError(t, err)
	for _, md := range []*metadata.Table{tblMeta, srcMeta.Table("person_by_name")} {
		require.Equal(t, sqlz.TableTypeMaterializedView, md.TableType)
		require.Equal(t, "MATERIALIZED VIEW", md.DBTableType)
		require.Equal(t, int64(-1), md.RowCount)
		require.Contains(t, md.ViewDefinition, "CREATE MATERIALIZED VIEW "+keyspace+".person_by_name AS")
		require.Contains(t, md.ViewDefinition, "PRIMARY KEY (name, id)")
		require.Equal(t, []*metadata.KeyPart{{Column: "name"}}, md.Layout.Partitioning.Keys)
	}

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	for _, tc := range []struct {
		tables, views bool
		want          []string
	}{
		{tables: true, want: []string{"person"}},
		{views: true, want: []string{"person_by_name"}},
		{tables: true, views: true, want: []string{"person", "person_by_name"}},
	} {
		got, err := grip.SQLDriver().ListTableNames(th.Context, db, "", tc.tables, tc.views)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}

	// The view's partition key isn't the table's.
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	res, err := libsq.SLQ2SQL(th.Context, &libsq.QueryContext{Collection: coll, Grips: th.Grips()},
		src.Handle+`.person_by_name | where(.name == "a")`)
	require.NoError(t, err)
	require.Equal(t, `SELECT * FROM "`+keyspace+`"."person_by_name" WHERE "name" = 'a'`, res.SQL)
}

// TestRefuse checks that the error for a query that reads a whole table blames
// order_by only if the query would run without it.
func TestRefuse(t *testing.T) {
	t.Parallel()
	src := noScan(testh.New(t).Source(sakila.Cass))
	orderBy := regexp.MustCompile(` \| order_by\([^)]*\)`)
	const (
		sorts = "The query has to read every row of actor to sort them, but doesn't return every row. " +
			"Cassandra sorts only the rows of a partition, and the query has no usable filter on " +
			"the partition key (actor_id) or an indexed column."
		filters = "The query has to read every row of actor, but doesn't return every row. " +
			"It has no usable filter on the partition key (actor_id) or an indexed column."
	)
	for _, tc := range []struct {
		in   string
		want string
	}{
		{in: `.actor | order_by(.actor_id) | .[0:3]`, want: sorts},
		{in: `.actor | order_by(.last_name-) | .[2:3]`, want: sorts},
		{in: `.actor | .actor_id | unique | order_by(.actor_id) | .[0:3]`, want: sorts},
		{in: `.actor | order_by(.actor_id) | .[2:]`, want: filters},
		{in: `.actor | .last_name | unique | order_by(.last_name) | .[0:3]`, want: filters},
		{in: `.actor | where(.first_name == "TOM") | order_by(.actor_id) | .[0:3]`, want: filters},
		{in: `.actor | where(.first_name == "TOM")`, want: filters},
	} {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			coll := &source.Collection{}
			require.NoError(t, coll.Add(src.Clone()))
			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			_, err := libsq.SLQ2SQL(th.Context, qc, src.Handle+orderBy.ReplaceAllString(tc.in, ""))
			require.Equal(t, tc.want == sorts, err == nil, "without order_by: %v", err)
			_, err = libsq.SLQ2SQL(th.Context, qc, src.Handle+tc.in)
			unavailable, ok := errz.As[*driver.FeatureUnavailableError](err)
			require.True(t, ok, "error: %v", err)
			_, got, _ := strings.Cut(unavailable.HumanError(), "\n")
			require.Equal(t, tc.want, got)
		})
	}
}

// TestRetry checks how often a statement is sent if the server gives up on it. An
// aggregate of a whole table isn't sent again, because it would start from the
// beginning.
func TestRetry(t *testing.T) {
	t.Parallel()
	loc := testh.New(t).Source(sakila.Cass).Location.Reveal()
	const once, always = 1, 6
	for _, tc := range []struct {
		query string
		want  int
	}{
		{query: "SELECT count(*) FROM actor", want: once},
		{query: `SELECT count(*) AS "n" FROM actor WHERE first_name = 'TOM' ALLOW FILTERING`, want: once},
		{query: "SELECT max(actor_id) FROM actor", want: once},
		{query: "SELECT count(*) FROM actor WHERE actor_id = 1", want: always},
		{query: "SELECT actor_id, max(film_id) FROM film_actor GROUP BY actor_id", want: always},
		{query: `SELECT actor_id AS "count" FROM actor`, want: always},
	} {
		for _, code := range []int{cassandra.ErrCodeReadTimeout, cassandra.ErrCodeOverloaded} {
			t.Run(tu.Name(tc.query, code), func(t *testing.T) {
				t.Parallel()
				db, attempts := cassandra.OpenFailing(t, loc, code)
				rows, err := db.QueryContext(t.Context(), tc.query)
				if rows != nil {
					require.NoError(t, errors.Join(rows.Err(), rows.Close()))
				}
				require.ErrorContains(t, err, "failed by the test")
				require.Equal(t, tc.want, int(attempts.Load()))
			})
		}
	}
}
