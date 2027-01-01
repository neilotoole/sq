package libsq_test

import (
	"context"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

const infoSchema = "information_schema"

func TestFuncClassByDriver(t *testing.T) {
	th := testh.New(t)
	for _, tc := range []struct {
		typ       drivertype.Type
		aggregate string
	}{
		{drivertype.SQLite, "group_concat"},
		{drivertype.Rqlite, "group_concat"},
		{drivertype.Pg, "string_agg"},
		{drivertype.DuckDB, "list"},
		{drivertype.MySQL, "group_concat"},
		{drivertype.ClickHouse, "uniq"},
		{drivertype.MSSQL, "count_big"},
		{drivertype.Oracle, "listagg"},
		{drivertype.Databricks, "collect_list"},
		{drivertype.BigQuery, "approx_top_count"},
	} {
		t.Run(string(tc.typ), func(t *testing.T) {
			drvr, err := th.Registry().SQLDriverFor(tc.typ)
			require.NoError(t, err)
			classify := drvr.Dialect().ClassifyFunc
			require.NotNil(t, classify)
			require.Equal(t, ast.FuncAggregate, classify(tc.aggregate, 1))
			require.Equal(t, ast.FuncWindow, classify("rank", 0))
			require.Equal(t, ast.FuncScalar, classify("unlisted_func", 1))
			want := ast.FuncWindow
			if tc.typ == drivertype.Databricks || tc.typ == drivertype.ClickHouse {
				want = ast.FuncAggregate
			}
			require.Equal(t, want, classify("first_value", 1))
			require.Equal(t, want, classify("last_value", 1))
		})
	}
}

func TestQueryFuncClassScratch(t *testing.T) {
	th := testh.New(t)
	coll := th.NewCollection(sakila.SL3, sakila.Duck)
	// The join DB is DuckDB, although both sources aren't. Its max(x, n) is an
	// aggregate.
	opens := 0
	scratch := testh.ScratchEngine{
		ScratchEngine: duckdb.ScratchEngine{},
		NewSourceFn: func(ctx context.Context, fpath string) (*source.Source, func() error, error) {
			opens++
			return duckdb.ScratchEngine{}.NewSource(ctx, fpath)
		},
	}
	grips := driver.NewGrips(th.Registry(), th.Files(), nil, driver.ScratchEngines{Join: scratch})
	t.Cleanup(func() { require.NoError(t, grips.Close()) })
	qc := &libsq.QueryContext{Collection: coll, Grips: grips}
	q := sakila.SL3 + ".actor | join(" + sakila.Duck + ".film_actor, .actor_id) | .[0:3] | _max(.film_id, 2)"
	res, err := libsq.SLQ2SQL(th.Context, qc, q)
	require.NoError(t, err)
	require.Contains(t, res.SQL, "FROM (SELECT")
	require.Equal(t, 1, opens)
}

func TestQueryFuncClassUnavailableActiveDriver(t *testing.T) {
	th := testh.New(t)
	coll := &source.Collection{}
	require.NoError(t, coll.Add(&source.Source{
		Handle: "@missing", Location: location.Parse("missing", "missing://db"),
	}))
	_, err := coll.SetActive("@missing", false)
	require.NoError(t, err)
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
	sink, err := th.QuerySLQWithContext("_abs(-1)", qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.EqualValues(t, 1, sink.Recs[0][0])
}

func TestQueryFuncClassValidation(t *testing.T) {
	th := testh.New(t)
	coll := th.NewCollection(sakila.CSVActor)
	// Register SQL dialects but leave out the CSV driver. Any attempt to
	// read the input before reporting a planning error will fail.
	reg := driver.NewRegistry(th.Log())
	for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
		reg.AddProvider(typ, th.Registry().ProviderFor(typ))
	}
	grips := driver.NewGrips(reg, th.Files(), nil, driver.ScratchEngines{})
	t.Cleanup(func() { require.NoError(t, grips.Close()) })
	qc := &libsq.QueryContext{Collection: coll, Grips: grips}
	for _, suffix := range []string{
		"where(.actor_id > 1) | where(_abs(.actor_id) < 4)",
		".[0:3] | where(.actor_id > 1) | where(_abs(.actor_id) < 4)",
		"where(.actor_id > 1) | where(.actor_id < 4) | _total(.actor_id)",
		".[0:3] | where(.actor_id > 1) | where(.actor_id < 4) | _total(.actor_id)",
		"group_by(.actor_id) | where(.actor_id > 1) | where(.actor_id < 4) | _abs(.actor_id)",
		"unique | where(.actor_id > 1) | where(.actor_id < 5) | where(.actor_id > 2) | _abs(.actor_id)",
		".[0:3] | order_by(.actor_id) | where(.actor_id > 1) | where(.actor_id < 4) | _abs(.actor_id)",
		".[0:3] | _abs(.actor_id):n | where(.n > 1) | where(.n < 4)",
		".[0:3] | _total(.actor_id):n | where(.n > 1) | where(.n < 4)",
		".[0:3] | where(.actor_id > 1) | _abs(.actor_id):n | where(1 == 1)",
	} {
		_, err := libsq.SLQ2SQL(th.Context, qc, sakila.CSVActor+".data | "+suffix)
		require.ErrorContains(t, err, "only one WHERE clause is supported, but found 2", suffix)
	}
	_, err := libsq.SLQ2SQL(th.Context, qc, sakila.CSVActor+".data | _abs(.actor_id) | having(.actor_id > 1)")
	require.ErrorContains(t, err, "{having(.actor_id>1)} isn't directly after group_by()")

	_, err = libsq.SLQ2SQL(th.Context, qc, sakila.CSVActor+
		".data | .[0:3] | join(.data:other, .actor_id) | _abs(.actor_id)")
	require.ErrorContains(t, err, "column {.actor_id} doesn't name its table")

	_, err = libsq.SLQ2SQL(th.Context, qc, sakila.CSVActor+".data | .first_name, .actor_id | "+
		"unique | order_by(.actor_id) | _lower(.first_name):name | unique | .[0:3]")
	require.ErrorContains(t, err, "can't reach the row range")

	// A range puts the filters in separate SELECTs.
	qc.Grips = th.Grips()
	q := sakila.CSVActor + ".data | where(.actor_id > 1) | order_by(.actor_id) | .[0:3] | where(_abs(.actor_id) < 4)"
	sink, err := th.QuerySLQWithContext(q, qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 2)

	// As a scalar, _total would leave both filters in the same SELECT.
	// SQLite's aggregate puts the second filter in an outer SELECT.
	q = sakila.CSVActor + ".data | order_by(.actor_id) | .[0:3] | where(.actor_id > 1) | " +
		"_total(.actor_id):n | where(1 == 1)"
	sink, err = th.QuerySLQWithContext(q, qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.EqualValues(t, 5, sink.Recs[0][0])

	// A bare unique can absorb the first filter.
	q = sakila.CSVActor + ".data | unique | where(.actor_id > 1) | where(.actor_id < 4) | _abs(.actor_id)"
	sink, err = th.QuerySLQWithContext(q, qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 2)

	// Grouping moves the range after the aggregate. The first filter can
	// then move before unique, so both filters have a SELECT of their own.
	q = sakila.CSVActor + ".data | unique | group_by(.actor_id) | .[0:3] | " +
		"where(.actor_id > 1) | where(.actor_id < 4) | .actor_id, sum(.actor_id), _abs(1)"
	sink, err = th.QuerySLQWithContext(q, qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 2)
}

func TestQueryFuncClassCachedSQL(t *testing.T) {
	th := testh.New(t, testh.OptReadOnly())
	coll := th.NewCollection(sakila.Duck)
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
	_, err := libsq.SLQ2SQL(th.Context, qc, sakila.Duck+".actor | count")
	require.NoError(t, err)

	// Replacing the source leaves the DuckDB grip cached under its handle.
	// DuckDB aggregates max(x, n), while SQLite compares two scalars.
	replacement := th.Source(sakila.SL3).Clone()
	replacement.Handle = sakila.Duck
	require.NoError(t, coll.Remove(sakila.Duck))
	require.NoError(t, coll.Add(replacement))
	q := sakila.Duck + `.actor | order_by(.actor_id) | .[0:3] | _array_to_string(_max(.actor_id, 2), ","):ids`
	sink, err := th.QuerySLQWithContext(q, qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Equal(t, "3,2", sink.Recs[0][0])
}

func TestQueryFuncClassCachedDocument(t *testing.T) {
	th := testh.New(t)
	coll := th.NewCollection(sakila.CSVActor)
	reg := driver.NewRegistry(th.Log())
	reg.AddProvider(drivertype.SQLite, th.Registry().ProviderFor(drivertype.SQLite))
	reg.AddProvider(drivertype.DuckDB, th.Registry().ProviderFor(drivertype.DuckDB))
	grips := driver.NewGrips(reg, th.Files(), nil,
		driver.ScratchEngines{Ingest: sqlite3.ScratchEngine{}, Join: duckdb.ScratchEngine{}})
	t.Cleanup(func() { require.NoError(t, grips.Close()) })
	reg.AddProvider(drivertype.CSV, &csv.Provider{Log: th.Log(), Ingester: grips, Files: th.Files()})
	qc := &libsq.QueryContext{Collection: coll, Grips: grips}

	// The CSV is ingested into SQLite, where total is an aggregate, although
	// queries that no single source can execute run on DuckDB.
	_, err := th.QuerySLQWithContext(sakila.CSVActor+".data | count", qc)
	require.NoError(t, err)
	fresh, err := grips.OpenEphemeral(th.Context)
	require.NoError(t, err)
	require.Equal(t, drivertype.DuckDB, fresh.SQLDriver().Dialect().Type)
	q := sakila.CSVActor + ".data | order_by(.actor_id) | .[0:2] | _total(.actor_id)"
	sink, err := th.QuerySLQWithContext(q, qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.EqualValues(t, 3, sink.Recs[0][0])
}

// A newly recognized aggregate keeps the database's existing GROUP BY
// alias resolution. Portable aggregate keys still name the input column.
func TestQueryFuncClassGroupKey(t *testing.T) {
	th := testh.New(t, testh.OptReadOnly())
	qc := &libsq.QueryContext{Collection: th.NewCollection(sakila.SL3), Grips: th.Grips()}
	for _, tc := range []struct {
		fn  string
		key string
	}{
		{"_total", `"n"`},
		{"sum", `"payment"."n"`},
	} {
		q := sakila.SL3 + ".payment | " + tc.fn + "(.amount):n | group_by(.n)"
		res, err := libsq.SLQ2SQL(th.Context, qc, q)
		require.NoError(t, err, q)
		require.True(t, strings.HasSuffix(res.SQL, "GROUP BY "+tc.key), res.SQL)
	}
}

// The same spelling can mean different things on different engines.
// Render only: SLQ passes native calls through without adding an OVER clause.
func TestQueryFuncClass(t *testing.T) {
	th := testh.New(t, testh.OptReadOnly())
	coll := th.NewCollection(sakila.SL3, sakila.Duck)
	_, err := coll.SetActive(sakila.SL3, false)
	require.NoError(t, err)
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}

	for _, tc := range []struct {
		source   string
		expr     string
		subquery bool
	}{
		{".actor", "_list(.actor_id)", false},
		{sakila.Duck + ".actor", "_list(.actor_id)", true},
		{sakila.Duck + " | .actor", "_list(.actor_id)", true},
		{".actor", "_unlisted_func(.actor_id)", false},
		{".actor", "_LAG(.actor_id)", true},
		{".actor", "rownum()", false},
		{sakila.Duck + ".actor | join(" + sakila.SL3 + ".film_actor, .actor_id)", "_total(.film_id)", true},
	} {
		q := tc.source + " | .[0:3] | " + tc.expr
		res, err := libsq.SLQ2SQL(th.Context, qc, q)
		require.NoError(t, err, q)
		require.Equal(t, tc.subquery, strings.Contains(res.SQL, "FROM (SELECT"), "%s: %s", q, res.SQL)
	}
}

// TestQuery_func tests miscellaneous functions that aren't
// tested elsewhere.
//
//nolint:exhaustive
func TestQuery_func(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "max",
			in:      `@sakila | .actor | max(.actor_id)`,
			wantSQL: `SELECT max("actor_id") AS "max(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT max(`actor_id`) AS `max(.actor_id)` FROM `actor`",
				drivertype.ClickHouse: "SELECT max(`actor_id`) AS `max(.actor_id)` FROM `actor`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "max(.actor_id)"),
				assertSinkColInt(0, 200),
			},
		},
		{
			name:    "min",
			in:      `@sakila | .actor | min(.actor_id)`,
			wantSQL: `SELECT min("actor_id") AS "min(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.MySQL:      "SELECT min(`actor_id`) AS `min(.actor_id)` FROM `actor`",
				drivertype.ClickHouse: "SELECT min(`actor_id`) AS `min(.actor_id)` FROM `actor`",
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "min(.actor_id)"),
				assertSinkColInt(0, 1),
			},
		},
		{
			name:    "avg",
			in:      `@sakila | .actor | avg(.actor_id)`,
			wantSQL: `SELECT avg("actor_id") AS "avg(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.Pg:         `SELECT CAST(avg("actor_id") AS DOUBLE PRECISION) AS "avg(.actor_id)" FROM "actor"`,
				drivertype.MySQL:      "SELECT CAST(avg(`actor_id`) AS DOUBLE) AS `avg(.actor_id)` FROM `actor`",
				drivertype.MSSQL:      `SELECT avg(CAST("actor_id" AS FLOAT)) AS "avg(.actor_id)" FROM "actor"`,
				drivertype.ClickHouse: "SELECT avg(`actor_id`) AS `avg(.actor_id)` FROM `actor`",
				drivertype.Databricks: "SELECT coalesce(avg(`actor_id`), avg(`actor_id`) * CAST(NULL AS DOUBLE)) " +
					"AS `avg(.actor_id)` FROM `actor`",
				drivertype.BigQuery: "SELECT CAST(avg(`actor_id`) AS FLOAT64) AS `ǃǃavgǃ28ǃ2eactor_idǃ29` " +
					"FROM `actor` AS `sq_tbl_actor`",
				drivertype.Oracle: `SELECT CAST(avg("ACTOR_ID") AS BINARY_DOUBLE) AS "AVG(.ACTOR_ID)" FROM "ACTOR"`,
			},
			// mysql's override above is only correct on MySQL >= 8.0.17; below
			// that, avg() renders as "(avg(...) + 0e0)" (see render.go). Skip
			// the exact-SQL assertion on old MySQL rather than assert stale SQL.
			mysqlAvgVersionSQL: true,
			wantRecCount:       1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "avg(.actor_id)"),
				assertSinkColKind(0, kind.Float),
				assertSinkColFloat(0, 100.5, map[drivertype.Type]float64{
					// BigQuery averages in floating point, even over integers,
					// so the row order changes the last digits.
					drivertype.BigQuery: 1e-9,
				}),
			},
		},
		{
			// avg() over a decimal column is a float on every driver (#594).
			// Databricks widens the DECIMAL result in its projection (#1934).
			// Drivers compute the average at different precisions.
			name:    "avg_decimal",
			in:      `@sakila | .payment | avg(.amount)`,
			wantSQL: `SELECT avg("amount") AS "avg(.amount)" FROM "payment"`,
			override: driverMap{
				drivertype.Pg:         `SELECT CAST(avg("amount") AS DOUBLE PRECISION) AS "avg(.amount)" FROM "payment"`,
				drivertype.MySQL:      "SELECT CAST(avg(`amount`) AS DOUBLE) AS `avg(.amount)` FROM `payment`",
				drivertype.MSSQL:      `SELECT avg(CAST("amount" AS FLOAT)) AS "avg(.amount)" FROM "payment"`,
				drivertype.ClickHouse: "SELECT avg(`amount`) AS `avg(.amount)` FROM `payment`",
				drivertype.Databricks: "SELECT coalesce(avg(`amount`), avg(`amount`) * CAST(NULL AS DOUBLE)) " +
					"AS `avg(.amount)` FROM `payment`",
				drivertype.BigQuery: "SELECT CAST(avg(`amount`) AS FLOAT64) AS `ǃǃavgǃ28ǃ2eamountǃ29` " +
					"FROM `payment` AS `sq_tbl_payment`",
				drivertype.Oracle: `SELECT CAST(avg("AMOUNT") AS BINARY_DOUBLE) AS "AVG(.AMOUNT)" FROM "PAYMENT"`,
			},
			mysqlAvgVersionSQL: true,
			wantRecCount:       1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "avg(.amount)"),
				assertSinkColKind(0, kind.Float),
			},
		},
		{
			// sum() over an integer column. Harmonized to decimal across all
			// drivers (issue #839): an exact integer sum is surfaced as a
			// decimal, not as int64/float64. The default sum("actor_id") form
			// covers SQLite (kind pinned at the driver layer) and DuckDB (native
			// decimal); the others cast to a decimal type.
			name:    "sum",
			in:      `@sakila | .actor | sum(.actor_id)`,
			wantSQL: `SELECT sum("actor_id") AS "sum(.actor_id)" FROM "actor"`,
			override: driverMap{
				drivertype.Pg:         `SELECT CAST(sum("actor_id") AS NUMERIC) AS "sum(.actor_id)" FROM "actor"`,
				drivertype.MySQL:      "SELECT CAST(sum(`actor_id`) AS DECIMAL(65, 30)) AS `sum(.actor_id)` FROM `actor`",
				drivertype.MSSQL:      `SELECT sum(CAST("actor_id" AS DECIMAL(38, 6))) AS "sum(.actor_id)" FROM "actor"`,
				drivertype.ClickHouse: "SELECT CAST(sum(`actor_id`) AS Nullable(Decimal(38, 6))) AS `sum(.actor_id)` FROM `actor`",
				drivertype.Databricks: "SELECT CAST(sum(`actor_id`) AS DECIMAL(38, 6)) AS `sum(.actor_id)` FROM `actor`",
				drivertype.BigQuery: "SELECT CAST(sum(`actor_id`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2eactor_idǃ29` " +
					"FROM `actor` AS `sq_tbl_actor`",
				drivertype.Oracle: `SELECT CAST(sum("ACTOR_ID") AS NUMBER(38, 6)) AS "SUM(.ACTOR_ID)" FROM "ACTOR"`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "sum(.actor_id)"),
				assertSinkColDecimal(0, "20100", nil),
			},
		},
		{
			// sum() over a decimal column. Harmonized to decimal across all
			// drivers (issue #839). SQLite (and rqlite) compute the sum in
			// floating point internally, so they surface a drifted value
			// (67416.51000000001); the type choice unifies the kind but cannot
			// correct a value the engine already computed in float.
			name:    "sum_decimal",
			in:      `@sakila | .payment | sum(.amount)`,
			wantSQL: `SELECT sum("amount") AS "sum(.amount)" FROM "payment"`,
			override: driverMap{
				drivertype.Pg:         `SELECT CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment"`,
				drivertype.MySQL:      "SELECT CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment`",
				drivertype.MSSQL:      `SELECT sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment"`,
				drivertype.ClickHouse: "SELECT CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment`",
				drivertype.Databricks: "SELECT CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment`",
				drivertype.BigQuery: "SELECT CAST(sum(`amount`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2eamountǃ29` " +
					"FROM `payment` AS `sq_tbl_payment`",
				drivertype.Oracle: `SELECT CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT"`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "sum(.amount)"),
				assertSinkColDecimal(0, "67416.51", driverMap{
					// SQLite (and so rqlite) computes the sum in float; the
					// value drifts.
					drivertype.SQLite: "67416.51000000001",
				}),
			},
		},
		{
			// sum() over an empty result set must still surface as kind.Decimal
			// and not crash on the forced-decimal SQLite/rqlite scan path (where
			// the NULL scans into *decimal.NullDecimal) or on ClickHouse (whose
			// non-nullable Decimal cast is wrapped in Nullable for this reason).
			// The value is not asserted: most drivers return NULL for an empty
			// sum, but ClickHouse returns 0. See issue #839.
			name:         "sum_null",
			in:           `@sakila | .payment | where(.payment_id < 0) | sum(.amount)`,
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColKind(0, kind.Decimal),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

func TestQuery_func_schema(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:         "sqlserver-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT SCHEMA_NAME() AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "dbo"),
			},
		},
		{
			// SQL Server doesn't support changing the schema on a per-connection
			// basis. So the override is rendered in the query. See #1744.
			name: "sqlserver-alt",
			in:   `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = infoSchema
			},
			wantSQL:      `SELECT COALESCE(SCHEMA_NAME(SCHEMA_ID(N'information_schema')), N'information_schema') AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				// The catalog's spelling, not the override's.
				assertSinkColValue(0, "INFORMATION_SCHEMA"),
			},
		},
		{
			// There's no such schema, so the result is the override as given.
			name: "sqlserver-alt-missing",
			in:   `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = "no'schema"
			},
			wantSQL:      `SELECT COALESCE(SCHEMA_NAME(SCHEMA_ID(N'no''schema')), N'no''schema') AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColValue(0, "no'schema")},
		},
		{
			name: "sqlserver-alt-table",
			in:   `@sakila | .SCHEMATA | schema() | .[0:1]`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = "INFORMATION_SCHEMA"
			},
			wantSQL: `SELECT COALESCE(SCHEMA_NAME(SCHEMA_ID(N'INFORMATION_SCHEMA')), N'INFORMATION_SCHEMA') AS "schema()" ` +
				`FROM "INFORMATION_SCHEMA"."SCHEMATA" ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColValue(0, "INFORMATION_SCHEMA")},
		},
		{
			name:         "postgres-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT current_schema() AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "public"),
			},
		},
		{
			name: "postgres-alt",
			in:   `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = infoSchema
			},
			wantSQL:      `SELECT current_schema() AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, infoSchema),
			},
		},
		{
			name:         "mysql-default",
			in:           `@sakila | schema()`,
			wantSQL:      "SELECT DATABASE() AS `schema()`",
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name: "mysql-alt",
			in:   `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = infoSchema
			},
			wantSQL:      "SELECT DATABASE() AS `schema()`",
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, infoSchema),
			},
		},
		{
			name:         "sqlite-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT (SELECT name FROM pragma_database_list ORDER BY seq limit 1) AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.SQLite},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "main"),
			},
		},
		{
			name:         "rqlite-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT (SELECT 'main') AS "schema()"`,
			onlyFor:      []drivertype.Type{drivertype.Rqlite},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "main"),
			},
		},
		{
			name:         "clickhouse-default",
			in:           `@sakila | schema()`,
			wantSQL:      "SELECT currentDatabase() AS `schema()`",
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name: "clickhouse-alt",
			in:   `@sakila | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = infoSchema
			},
			wantSQL:      "SELECT currentDatabase() AS `schema()`",
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColValue(0, infoSchema)},
		},
		{
			name: "oracle-alt",
			in:   `@sakila | .DUAL | schema()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Schema = "sys"
			},
			wantSQL:      `SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') AS "schema()" FROM "SYS"."DUAL"`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkColValue(0, "SYS")},
		},
		{
			name:         "oracle-default",
			in:           `@sakila | schema()`,
			wantSQL:      `SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') AS "schema()" FROM DUAL`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "schema()"),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

func TestQuery_func_catalog(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:         "sqlserver-default",
			in:           `@sakila | catalog()`,
			wantSQL:      `SELECT DB_NAME() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name: "sqlserver-alt",
			in:   `@sakila | catalog()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Catalog = "model"
			},
			wantSQL:      `SELECT DB_NAME() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.MSSQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "model"),
			},
		},
		{
			name:         "postgres-default",
			in:           `@sakila | catalog()`,
			wantSQL:      `SELECT current_database() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name: "postgres-alt",
			in:   `@sakila | catalog()`,
			beforeRun: func(_ queryTestCase, _ *testh.Helper, qc *libsq.QueryContext) {
				qc.Collection.Active().Catalog = "postgres"
			},
			wantSQL:      `SELECT current_database() AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.Pg},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "postgres"),
			},
		},
		{
			name:         "mysql",
			in:           `@sakila | catalog()`,
			wantSQL:      "SELECT COALESCE((SELECT CATALOG_NAME FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = DATABASE() LIMIT 1), 'def') AS `catalog()`", //nolint:lll
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "def"),
			},
		},
		{
			name: "sqlite",
			in:   `@sakila | catalog()`,
			// SQLite doesn't support catalogs, so we (somewhat arbitrarily)
			// return the string "default". This behavior may change
			// upon feedback.
			wantSQL:      `SELECT (SELECT 'default') AS "catalog()"`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "default"),
			},
		},
		{
			name:         "clickhouse",
			in:           `@sakila | catalog()`,
			wantSQL:      "SELECT currentDatabase() AS `catalog()`",
			onlyFor:      []drivertype.Type{drivertype.ClickHouse},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "sakila"),
			},
		},
		{
			name:         "oracle",
			in:           `@sakila | catalog()`,
			wantSQL:      `SELECT SYS_CONTEXT('USERENV', 'DB_NAME') AS "catalog()" FROM DUAL`,
			onlyFor:      []drivertype.Type{drivertype.Oracle},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "catalog()"),
				assertSinkColValue(0, "SAKILA"),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

//nolint:lll,exhaustive
func TestQuery_func_rownum(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:            "join_predicate",
			in:              `@sakila | .actor | join(.film_actor, .actor.actor_id == rownum()) | .actor.actor_id`,
			onlyFor:         []drivertype.Type{drivertype.MySQL},
			wantErrContains: "rownum() cannot be used in a join predicate",
		},
		{
			name:            "join_predicate_after_subquery",
			in:              `@sakila | .actor | .actor_id | order_by(.actor_id) | .[0:5] | join(.film_actor, .actor.actor_id == rownum()) | .actor.actor_id`,
			onlyFor:         []drivertype.Type{drivertype.MySQL},
			wantErrContains: "rownum() cannot be used in a join predicate",
		},
		{
			name:    "plain",
			in:      `@sakila | .actor | rownum()`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY 1)) AS "rownum()" FROM "actor"`,
			override: driverMap{
				drivertype.MSSQL: `SELECT (row_number() OVER (ORDER BY (SELECT NULL))) AS "rownum()" FROM "actor"`,
				// We don't test the MySQL override because it uses a randomly generated variable value. E.g.
				//  SELECT (@row_number_dw5ch2ss:=@row_number_dw5ch2ss + 1) AS `rownum()` FROM `actor`
				drivertype.MySQL:      ``,
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY 1)) AS `rownum()` FROM `actor`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "rownum()"),
				assertSinkCellValue(0, 0, int64(1)),
				assertSinkCellValue(199, 0, int64(200)),
			},
		},
		{
			name:    "plus_1",
			in:      `@sakila | .actor | rownum() + 1`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY 1))+1 AS "rownum()+1" FROM "actor"`,
			override: driverMap{
				drivertype.MSSQL:      `SELECT (row_number() OVER (ORDER BY (SELECT NULL)))+1 AS "rownum()+1" FROM "actor"`,
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY 1))+1 AS `rownum()+1` FROM `actor`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "rownum()+1"),
				// rownum() as a direct result column is pinned to int (see the
				// "plain" case, which asserts int64). Here rownum() is inside an
				// arithmetic expression, which the pin does not reach, so on Oracle
				// the result surfaces as decimal; assertSinkCellInt accounts for that.
				assertSinkCellInt(0, 0, 2),
				assertSinkCellInt(199, 0, 201),
			},
		},
		{
			name:    "minus_1_alias",
			in:      `@sakila | .actor | (rownum()-1):zero_index`,
			wantSQL: `SELECT ((row_number() OVER (ORDER BY 1))-1) AS "zero_index" FROM "actor"`,
			override: driverMap{
				drivertype.MSSQL:      `SELECT ((row_number() OVER (ORDER BY (SELECT NULL)))-1) AS "zero_index" FROM "actor"`,
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT ((row_number() OVER (ORDER BY 1))-1) AS `zero_index` FROM `actor`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "zero_index"),
				assertSinkCellInt(0, 0, 0),
				assertSinkCellInt(199, 0, 199),
			},
		},
		{
			name:    "column_orderby",
			in:      `@sakila | .actor | rownum(), .actor_id | order_by(.actor_id)`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY "actor_id")) AS "rownum()", "actor_id" FROM "actor" ORDER BY "actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY `actor_id`)) AS `rownum()`, `actor_id` FROM `actor` ORDER BY `actor_id`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "rownum()"),
				assertSinkCellValue(0, 0, int64(1)),
				assertSinkCellValue(199, 0, int64(200)),
			},
		},
		{
			// The order_by names the alias of a result column. A window
			// doesn't see the result columns' aliases, so it sorts on the
			// column that the alias selects. MySQL's rownum() is a session
			// variable, which doesn't follow the query's order: see #1652.
			name:    "alias_orderby",
			in:      `@sakila | .actor | .actor_id:id, rownum():rn | order_by(.id-) | .[0:3]`,
			wantSQL: `SELECT "actor_id" AS "id", (row_number() OVER (ORDER BY "actor_id" DESC)) AS "rn" FROM "actor" ORDER BY "id" DESC LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.ClickHouse: "SELECT `actor_id` AS `id`, (row_number() OVER (ORDER BY `actor_id` DESC)) AS `rn` FROM `actor` ORDER BY `id` DESC LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "actor_id" AS "id", (row_number() OVER (ORDER BY "actor_id" DESC)) AS "rn" FROM "actor" ORDER BY "id" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "ACTOR_ID" AS "ID", (row_number() OVER (ORDER BY "ACTOR_ID" DESC)) AS "RN" FROM "ACTOR" ORDER BY "ID" DESC OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "200"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "198"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// The order_by names a constant alone. A window leaves a constant
			// out, since an integer there is a column's position, and falls
			// back to its default ordering.
			name:    "constant_alias_orderby",
			in:      `@sakila | .actor | 1:g, rownum():rn | order_by(.g) | .[0:3]`,
			wantSQL: `SELECT 1 AS "g", (row_number() OVER (ORDER BY 1)) AS "rn" FROM "actor" ORDER BY "g" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT 1 AS `g`, (row_number() OVER (ORDER BY 1)) AS `rn` FROM `actor` ORDER BY `g` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1 AS "g", (row_number() OVER (ORDER BY (SELECT NULL))) AS "rn" FROM "actor" ORDER BY "g" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1 AS "G", (row_number() OVER (ORDER BY 1)) AS "RN" FROM "ACTOR" ORDER BY "G" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "1"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// As above, for the alias of a computed column: the window sorts
			// on its expression. See #1653.
			name:    "computed_alias_orderby",
			in:      `@sakila | .actor | 1000-.actor_id:k, rownum():rn | order_by(.k) | .[0:3]`,
			wantSQL: `SELECT 1000-"actor_id" AS "k", (row_number() OVER (ORDER BY (1000-"actor_id"))) AS "rn" FROM "actor" ORDER BY "k" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.ClickHouse: "SELECT 1000-`actor_id` AS `k`, (row_number() OVER (ORDER BY (1000-`actor_id`))) AS `rn` FROM `actor` ORDER BY `k` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT 1000-"actor_id" AS "k", (row_number() OVER (ORDER BY (1000-"actor_id"))) AS "rn" FROM "actor" ORDER BY "k" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT 1000-"ACTOR_ID" AS "K", (row_number() OVER (ORDER BY (1000-"ACTOR_ID"))) AS "RN" FROM "ACTOR" ORDER BY "K" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "800"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "802"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			// As above, with the order_by before the projection.
			name: "computed_alias_orderby_before",
			in:   `@sakila | .actor | order_by(.k) | 1000-.actor_id:k, rownum():rn | .[0:3]`,
			onlyFor: []drivertype.Type{
				drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Pg,
				drivertype.MSSQL, drivertype.ClickHouse, drivertype.Oracle,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "800"), assertSinkCellString(0, 1, "1"),
				assertSinkCellString(2, 0, "802"), assertSinkCellString(2, 1, "3"),
			},
		},
		{
			name:    "double_invocation",
			in:      `@sakila | .actor | rownum():index1, .actor_id, rownum():index2 | order_by(.actor_id)`,
			wantSQL: `SELECT (row_number() OVER (ORDER BY "actor_id")) AS "index1", "actor_id", (row_number() OVER (ORDER BY "actor_id")) AS "index2" FROM "actor" ORDER BY "actor_id"`,
			override: driverMap{
				drivertype.MySQL:      "",
				drivertype.ClickHouse: "SELECT (row_number() OVER (ORDER BY `actor_id`)) AS `index1`, `actor_id`, (row_number() OVER (ORDER BY `actor_id`)) AS `index2` FROM `actor` ORDER BY `actor_id`",
			},
			wantRecCount: 200,
			sinkFns: []SinkTestFunc{
				assertSinkColName(0, "index1"),
				assertSinkColName(2, "index2"),
				assertSinkCellValue(0, 0, int64(1)),
				assertSinkCellValue(0, 2, int64(1)),
				assertSinkCellValue(199, 0, int64(200)),
				assertSinkCellValue(199, 2, int64(200)),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
