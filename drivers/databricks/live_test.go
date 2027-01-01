package databricks_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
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

// The live tests run sq commands end to end against the Databricks Sakila
// catalog. They need envar SQ_TEST_SRC__SAKILA_DBX. They use the catalog
// that dbxfixture.Ensure returns, which is the pinned catalog if the
// envar's location names one.

// newLiveRun returns a testrun.TestRun with source @sakila_dbx, which points
// at the Databricks Sakila catalog and schema returned by dbxfixture.Ensure.
func newLiveRun(t *testing.T) *testrun.TestRun {
	t.Helper()
	tr, _ := newLiveRunCatalog(t)
	return tr
}

// newLiveRunCatalog is newLiveRun, also returning the catalog.
func newLiveRunCatalog(t *testing.T) (*testrun.TestRun, string) {
	t.Helper()
	return newLiveRunCtx(t, testContext(t))
}

// newLiveRunCtx is newLiveRunCatalog, with the run's context ctx, whose
// logger the run uses.
func newLiveRunCtx(t *testing.T, ctx context.Context) (*testrun.TestRun, string) {
	t.Helper()
	return newLiveRunParams(t, ctx, nil)
}

// newLiveRunParams is newLiveRunCtx, with params added to the location's
// query.
func newLiveRunParams(t *testing.T, ctx context.Context, params url.Values) (*testrun.TestRun, string) {
	t.Helper()
	tu.SkipShort(t, true)
	_, skip, err := dbxfixture.LoadConfig()
	require.NoError(t, err)
	if skip != "" {
		t.Skip(skip)
	}

	catalog, schema, err := dbxfixture.Ensure(ctx)
	require.NoError(t, dbxfixture.Redact(err))

	u, err := url.Parse(os.Getenv(dbxfixture.EnvVar))
	require.NoError(t, dbxfixture.Redact(err))
	q := u.Query()
	q.Set("catalog", catalog)
	q.Set("schema", schema)
	for k, vals := range params {
		q[k] = vals
	}
	u.RawQuery = q.Encode()

	src := source.Source{
		Handle: sakila.DBX, Location: location.Parse(drivertype.Databricks, u.String()),
	}
	return testrun.New(ctx, t, nil).Add(src), catalog
}

func TestLive_Ping(t *testing.T) {
	tr := newLiveRun(t)
	require.NoError(t, tr.Exec("ping", sakila.DBX))
}

// execJSON runs the sq command args with --json, and decodes the output
// rows, with numbers as json.Number.
func execJSON(t *testing.T, tr *testrun.TestRun, args ...string) []map[string]any {
	t.Helper()
	require.NoError(t, tr.Exec(append(args, "--json")...))
	dec := json.NewDecoder(tr.Out)
	dec.UseNumber()
	var rows []map[string]any
	require.NoError(t, dec.Decode(&rows))
	return rows
}

func TestLive_QueryActor(t *testing.T) {
	tr := newLiveRun(t)
	rows := execJSON(t, tr, sakila.DBX+".actor")
	require.Len(t, rows, sakila.TblActorCount)
	require.Equal(t, json.Number("1"), rows[0]["actor_id"])
	require.Equal(t, "PENELOPE", rows[0]["first_name"])
	require.Equal(t, "GUINESS", rows[0]["last_name"])
	require.NotEmpty(t, rows[0]["last_update"])
}

// TestLive_CatalogOverride checks that an override switches from the configured
// catalog to the Sakila fixture. Catalog-only selectors use the connection's
// default schema, and the explicit schema case reads actor from sakila.
// See https://github.com/neilotoole/sq/issues/1840.
func TestLive_CatalogOverride(t *testing.T) {
	// Only the fixture catalog needs to be accessible. Without the catalog
	// override, the query would open the system catalog or fail to connect.
	from := url.Values{"catalog": {"system"}, "schema": {"information_schema"}}

	t.Run("slq_catalog_only", func(t *testing.T) {
		tr, catalog := newLiveRunParams(t, testContext(t), from)
		err := tr.Hush().Exec("--src.schema", catalog+".", "--render-sql", "--monochrome", ".actor")
		require.NoError(t, dbxfixture.Redact(err))
		require.Equal(t, "SELECT * FROM `actor`", tr.OutString())

		err = tr.Reset().Exec("--src.schema", catalog+".", "--csv", "-H", "catalog(), schema()")
		require.NoError(t, dbxfixture.Redact(err))
		require.Equal(t, [][]string{{catalog, "default"}}, tr.BindCSV())
	})

	t.Run("slq_catalog_and_schema", func(t *testing.T) {
		tr, catalog := newLiveRunParams(t, testContext(t), from)
		err := tr.Hush().Exec("--src.schema", catalog+"."+dbxfixture.Schema, "--csv", "-H", ".actor | count")
		require.NoError(t, dbxfixture.Redact(err))
		require.Equal(t, strconv.Itoa(sakila.TblActorCount), tr.OutString())
	})

	t.Run("native_sql_catalog_only", func(t *testing.T) {
		tr, catalog := newLiveRunParams(t, testContext(t), from)
		err := tr.Hush().Exec("sql", "--src.schema", catalog+".", "--csv", "-H",
			"SELECT current_catalog(), current_schema()")
		require.NoError(t, dbxfixture.Redact(err))
		require.Equal(t, [][]string{{catalog, "default"}}, tr.BindCSV())
	})
}

// TestLive_CatalogOverrideTableReads checks that an unqualified SLQ selector
// reads the same-named view in the catalog and schema given by --src.schema.
// The views return different markers, so the wrong schema fails the comparison,
// and a missing catalog switch fails because the starting catalog has no such
// view. See https://github.com/neilotoole/sq/issues/1844.
func TestLive_CatalogOverrideTableReads(t *testing.T) {
	th, grip, db := scratchGrip(t)
	catalog := th.DBXCatalog()
	scratchSchema := grip.Source().Schema
	viewName := stringz.UniqTableName("catalog_marker")

	// Registered after scratchGrip, so each drop runs before the grip closes
	// and before the scratch schema is dropped. The default-schema view is
	// outside that schema, so the schema drop would not remove it.
	createMarkerView := func(schema string, marker int) {
		t.Helper()
		fq := stringz.BacktickQuote(catalog) + "." + stringz.BacktickQuote(schema) + "." +
			stringz.BacktickQuote(viewName)
		// CREATE may commit even if its response is lost.
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(th.Context), time.Minute)
			defer cancel()
			_, dropErr := db.ExecContext(ctx, "DROP VIEW IF EXISTS "+fq)
			require.NoError(t, dbxfixture.Redact(dropErr))
		})
		_, err := db.ExecContext(th.Context, "CREATE VIEW "+fq+" AS SELECT "+strconv.Itoa(marker)+" AS marker")
		require.NoError(t, dbxfixture.Redact(err))
	}
	createMarkerView("default", 1840)
	createMarkerView(scratchSchema, 1844)

	// Same starting point as TestLive_CatalogOverride: system.information_schema.
	from := url.Values{"catalog": {"system"}, "schema": {"information_schema"}}
	selector := "." + viewName
	for _, tc := range []struct {
		name     string
		override string
		want     [][]string
	}{
		{name: "catalog_only", override: catalog + ".", want: [][]string{{"1840"}}},
		{
			name:     "catalog_and_schema",
			override: catalog + "." + scratchSchema,
			want:     [][]string{{"1844"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := newLiveRunParams(t, testContext(t), from)
			err := tr.Hush().Exec("--src.schema", tc.override, "--csv", "-H", selector)
			require.NoError(t, dbxfixture.Redact(err))
			require.Equal(t, tc.want, tr.BindCSV())
		})
	}
}

// TestLive_QueryNulls checks that NULL values scan: address.address2 has
// NULLs.
func TestLive_QueryNulls(t *testing.T) {
	tr := newLiveRun(t)
	rows := execJSON(t, tr, sakila.DBX+".address")
	require.Len(t, rows, sakila.TblAddressCount)
	var gotNull bool
	for _, row := range rows {
		v, ok := row["address2"]
		require.True(t, ok)
		if v == nil {
			gotNull = true
			break
		}
	}
	require.True(t, gotNull, "expected a NULL address2")
}

// TestLive_QueryDecimal checks that DECIMAL values, which the driver returns
// as strings, come through as decimals.
func TestLive_QueryDecimal(t *testing.T) {
	tr := newLiveRun(t)
	rows := execJSON(t, tr, "--format.decimal=number", sakila.DBX+".film | where(.film_id == 1) | .rental_rate")
	require.Len(t, rows, 1)
	require.Equal(t, json.Number("0.99"), rows[0]["rental_rate"],
		"a decimal renders as a JSON number with --format.decimal=number")
}

func TestLive_QueryAvg(t *testing.T) {
	testCases := []struct {
		name  string
		query string
		want  map[string]any
	}{
		{
			name:  "decimal",
			query: ".payment | avg(.amount):mean, sum(.amount):total",
			want:  map[string]any{"mean": json.Number("4.200667"), "total": "67416.51"},
		},
		{
			name:  "forwarded_alias",
			query: ".payment | avg(.amount):mean, sum(.amount):total | .[0:1] | .total, .mean:average",
			want:  map[string]any{"total": "67416.51", "average": json.Number("4.200667")},
		},
		{
			name:  "parenthesized",
			query: ".payment | (avg(.amount)):mean",
			want:  map[string]any{"mean": json.Number("4.200667")},
		},
		{
			name:  "parenthesized_forwarded",
			query: ".payment | ((avg(.amount))):mean | .[0:1] | ((.mean)):average",
			want:  map[string]any{"average": json.Number("4.200667")},
		},
		{
			name:  "empty",
			query: ".payment | where(.payment_id < 0) | avg(.amount):mean",
			want:  map[string]any{"mean": nil},
		},
		{
			name:  "expression",
			query: ".payment | avg(.amount) + 1:mean_plus_one",
			want:  map[string]any{"mean_plus_one": "5.200667"},
		},
		{
			name:  "day_time_interval",
			query: ".actor | where(.actor_id <= 2) | avg(_make_dt_interval(.actor_id)):mean",
			want:  map[string]any{"mean": "1 12:00:00.000000000"},
		},
		{
			name:  "large_day_time_interval",
			query: ".actor | where(.actor_id == 1) | avg(_make_dt_interval(200000, 0, 0, 0.000001)):mean | unique",
			want:  map[string]any{"mean": "200000 00:00:00.000001000"},
		},
		{
			name:  "year_month_interval",
			query: ".actor | where(.actor_id <= 2) | avg(_make_ym_interval(.actor_id)):mean",
			want:  map[string]any{"mean": "1-6"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rows := execJSON(t, newLiveRun(t), sakila.DBX+tc.query)
			require.Equal(t, []map[string]any{tc.want}, rows)
		})
	}
}

func TestLive_QueryAvgDistinct(t *testing.T) {
	// These two DECIMAL averages are distinct before rounding to DOUBLE.
	const grouped = ".actor | where(.actor_id <= 2) | group_by(.actor_id) | avg(9007199254740991.0 + .actor_id):mean"
	t.Run("direct", func(t *testing.T) {
		rows := execJSON(t, newLiveRun(t), sakila.DBX+grouped+" | unique")
		require.Equal(t, []map[string]any{{"mean": json.Number("9007199254740992")}}, rows)
	})
	t.Run("forwarded_count", func(t *testing.T) {
		rows := execJSON(t, newLiveRun(t), sakila.DBX+grouped+" | .[0:2] | ((.mean)):average | unique | count:n")
		require.Equal(t, []map[string]any{{"n": json.Number("1")}}, rows)
	})
}

func TestLive_QueryAvgProprietary(t *testing.T) {
	rows := execJSON(t, newLiveRun(t), sakila.DBX+".payment | _avg(.amount):mean")
	require.Equal(t, []map[string]any{{"mean": "4.200667"}}, rows)
}

func TestLive_QueryAvgNative(t *testing.T) {
	const query = "SELECT avg(amount) AS mean, typeof(avg(amount)) AS mean_type FROM payment"
	rows := execJSON(t, newLiveRun(t), "sql", "--src="+sakila.DBX, query)
	require.Equal(t, []map[string]any{{"mean": "4.200667", "mean_type": "decimal(9,6)"}}, rows)
}

func TestLive_InspectSource(t *testing.T) {
	tr, catalog := newLiveRunCatalog(t)
	require.NoError(t, tr.Exec("inspect", sakila.DBX, "--json"))

	var md metadata.Source
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &md))
	require.Equal(t, sakila.DBX, md.Handle)
	require.Equal(t, drivertype.Databricks, md.Driver)
	require.NotEmpty(t, md.DBVersion)
	require.Equal(t, "Databricks "+md.DBVersion, md.DBProduct)
	require.True(t, strings.HasPrefix(md.DBSemver, "v"), md.DBSemver)
	require.Equal(t, catalog, md.Catalog)
	require.Equal(t, dbxfixture.Schema, md.Schema)
	require.NotEmpty(t, md.User)
	// Every package in a "go test" invocation shares the run catalog, and
	// other tests create scratch tables in it, so the table count is a lower
	// bound, and each Sakila table must be present.
	require.GreaterOrEqual(t, md.TableCount, int64(len(wantRowCounts)))
	require.Equal(t, int64(7), md.ViewCount)

	gotSakila := map[string]bool{}
	gotFKs := map[string]string{}
	for _, tbl := range md.Tables {
		if tbl.TableType == sqlz.TableTypeView {
			require.NotEmpty(t, tbl.Columns, tbl.Name)
			require.Equal(t, int64(-1), tbl.RowCount, "a view's row count is unknown: %s", tbl.Name)
			continue
		}
		wantCount, ok := wantRowCounts[tbl.Name]
		if !ok {
			continue // A scratch table.
		}
		gotSakila[tbl.Name] = true
		require.NotEmpty(t, tbl.Columns, tbl.Name)
		require.Equal(t, sqlz.TableTypeTable, tbl.TableType, tbl.Name)
		require.Equal(t, int64(wantCount), tbl.RowCount, tbl.Name)
		require.Empty(t, tbl.CheckConstraints, "source inspect omits checks: %s", tbl.Name)
		if tbl.Name == sakila.TblActor {
			require.Len(t, tbl.Columns, 4)
		}
		if tbl.FK == nil {
			continue
		}
		for _, fk := range tbl.FK.Outgoing {
			gotFKs[fk.Name] = fk.Table + "(" + strings.Join(fk.Columns, ",") + ")->" +
				fk.RefTable + "(" + strings.Join(fk.RefColumns, ",") + ")"
		}
	}
	for name := range wantRowCounts {
		require.True(t, gotSakila[name], "table %s missing", name)
	}
	require.Equal(t, wantFKs, gotFKs)

	// LinkForeignKeys derives the incoming FKs.
	language := md.Table("language")
	require.NotNil(t, language)
	require.NotNil(t, language.FK)
	require.Len(t, language.FK.Incoming, 2)
}

func TestLive_InspectActor(t *testing.T) {
	tr := newLiveRun(t)
	require.NoError(t, tr.Exec("inspect", sakila.DBX+".actor", "--json"))

	var tbl metadata.Table
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &tbl))
	require.Equal(t, sakila.TblActor, tbl.Name)
	require.Equal(t, sqlz.TableTypeTable, tbl.TableType)
	require.Equal(t, int64(sakila.TblActorCount), tbl.RowCount)
	require.Len(t, tbl.Columns, 4)

	wantNames := []string{"actor_id", "first_name", "last_name", "last_update"}
	for i, col := range tbl.Columns {
		require.Equal(t, wantNames[i], col.Name)
		require.Equal(t, int64(i+1), col.Position)
	}

	id := tbl.Columns[0]
	require.True(t, id.PrimaryKey)
	require.Equal(t, kind.Int, id.Kind)
	require.Equal(t, "int", id.ColumnType)
	require.False(t, id.Nullable)

	require.Equal(t, "varchar(45)", tbl.Columns[1].ColumnType)
	require.Equal(t, kind.Text, tbl.Columns[1].Kind)
	require.Equal(t, kind.Datetime, tbl.Columns[3].Kind)
}

// TestLive_StringLiteralEscapes checks that an SLQ string literal holding a
// single quote and a backslash reaches Databricks as the same string.
func TestLive_StringLiteralEscapes(t *testing.T) {
	tr := newLiveRun(t)
	rows := execJSON(t, tr, sakila.DBX+`.actor | .[0:1] | "O'B\\x":v`)
	require.Len(t, rows, 1)
	require.Equal(t, `O'B\x`, rows[0]["v"])
}

// TestLive_EmptyAndDrained checks that an empty result set, and a result set
// read to its end, return no error: the driver's io.EOF reaches database/sql
// unwrapped.
func TestLive_EmptyAndDrained(t *testing.T) {
	tr := newLiveRun(t)
	rows := execJSON(t, tr, "sql", "--src", sakila.DBX, "SELECT * FROM actor WHERE 1=0")
	require.Empty(t, rows)

	tr = newLiveRun(t)
	rows = execJSON(t, tr, sakila.DBX+".actor | .[0:200]")
	require.Len(t, rows, 200)
}

// TestLive_ErrorNoSecret checks that a failing query's error, and the log
// output of the run, don't contain the access token. The query names a
// missing table, which maps to driver.NotExistError.
func TestLive_ErrorNoSecret(t *testing.T) {
	logBuf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := lg.NewContext(testContext(t), log)
	tr, _ := newLiveRunCtx(t, ctx)

	err := tr.Exec("sql", "--src", sakila.DBX, "SELECT * FROM sq_no_such_table")
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", dbxfixture.Redact(err))
	for name, s := range map[string]string{
		"error": err.Error(), "error with stack": fmt.Sprintf("%+v", err),
		"stderr": tr.ErrOut.String(), "log": logBuf.String(),
	} {
		require.False(t, strings.Contains(s, "dapi"), "%s contains a token", name)
	}
	require.NotEmpty(t, logBuf.String())
}

// TestLive_DateTimezones checks that DATE values read back as their dates
// whatever the location's timezone, including Africa/Cairo, where local
// midnight of 2010-04-30 doesn't exist. These run on the driver's Arrow path,
// its default.
func TestLive_DateTimezones(t *testing.T) {
	for _, tz := range []string{"UTC", "America/Los_Angeles", "Asia/Tokyo", "Africa/Cairo"} {
		t.Run(strings.ReplaceAll(tz, "/", "_"), func(t *testing.T) {
			tr, _ := newLiveRunParams(t, testContext(t), url.Values{"timezone": {tz}})
			rows := execJSON(t, tr, "sql", "--src", sakila.DBX, "SELECT DATE'2006-02-15' AS d1, DATE'2010-04-30' AS d2")
			require.Len(t, rows, 1)
			require.Equal(t, "2006-02-15", rows[0]["d1"])
			require.Equal(t, "2010-04-30", rows[0]["d2"])
		})
	}
}

// TestLive_SQLSet checks that a SET statement, which returns a result set
// of its own, runs through sq sql without error.
func TestLive_SQLSet(t *testing.T) {
	tr := newLiveRun(t)
	testh.New(t).DBXWritable()
	require.NoError(t, dbxfixture.Redact(tr.Exec("sql", "--src", sakila.DBX, "SET ansi_mode = true")))
}

// TestLive_SQLValues checks that a VALUES statement returns its rows.
func TestLive_SQLValues(t *testing.T) {
	tr := newLiveRun(t)
	testh.New(t).DBXWritable()
	rows := execJSON(t, tr, "sql", "--src", sakila.DBX, "VALUES (1), (2)")
	require.Len(t, rows, 2)
}

// TestLive_SQLCTEInsert checks that an INSERT after a CTE runs in exec
// mode, and reports the affected row count.
func TestLive_SQLCTEInsert(t *testing.T) {
	th, grip, db := scratchGrip(t)
	tbl := stringz.UniqTableName("cte_ins")
	_, err := db.ExecContext(th.Context, "CREATE TABLE "+stringz.BacktickQuote(tbl)+" (x INT)")
	require.NoError(t, dbxfixture.Redact(err))
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, "DROP TABLE IF EXISTS "+stringz.BacktickQuote(tbl))
	})

	src := grip.Source()
	tr := testrun.New(th.Context, t, nil).Add(*src)
	stmt := "WITH a AS (SELECT 1 AS x) INSERT INTO " + stringz.BacktickQuote(tbl) + " SELECT x FROM a"
	require.NoError(t, dbxfixture.Redact(tr.Exec("sql", "--src", src.Handle, stmt)))
	require.Equal(t, "1 row affected\n", tr.Out.String())
}

// TestLive_DestColumns checks the destination metadata of a table created
// just before: each column's full type, kind, DECIMAL precision and scale,
// and nullability. The table name is matched case-insensitively. A STRING
// column with a collation is text, on the write and read sides. A managed
// table is reported as Delta, and an Iceberg table isn't.
func TestLive_DestColumns(t *testing.T) {
	th, grip, db := scratchGrip(t)
	const create = "CREATE TABLE dest (c_tinyint TINYINT, c_smallint SMALLINT, c_int INT NOT NULL, " +
		"c_bigint BIGINT, c_float FLOAT, c_double DOUBLE, c_dec DECIMAL(5,2), c_bool BOOLEAN, " +
		"c_str STRING, c_vc VARCHAR(10), c_char CHAR(3), c_bin BINARY, c_date DATE, c_ts TIMESTAMP, " +
		"c_ntz TIMESTAMP_NTZ, c_coll STRING COLLATE UTF8_LCASE) PARTITIONED BY (c_str)"
	_, err := db.ExecContext(th.Context, create)
	require.NoError(t, dbxfixture.Redact(err))

	cols, delta, err := databricks.DestColumns(th.Context, db, "DEST")
	require.NoError(t, dbxfixture.Redact(err))
	require.True(t, delta, "a managed table is a Delta table")

	col := func(name, fullType string, knd kind.Kind) databricks.DestCol {
		return databricks.DestCol{Name: name, FullType: fullType, Kind: knd, Nullable: true, HasNullable: true}
	}
	dec := col("c_dec", "decimal(5,2)", kind.Decimal)
	dec.Precision, dec.Scale = 5, 2
	notNull := col("c_int", "int", kind.Int)
	notNull.Nullable = false

	want := []databricks.DestCol{
		col("c_tinyint", "tinyint", kind.Int),
		col("c_smallint", "smallint", kind.Int),
		notNull,
		col("c_bigint", "bigint", kind.Int),
		col("c_float", "float", kind.Float),
		col("c_double", "double", kind.Float),
		dec,
		col("c_bool", "boolean", kind.Bool),
		col("c_str", "string", kind.Text),
		col("c_vc", "varchar(10)", kind.Text),
		col("c_char", "char(3)", kind.Text),
		col("c_bin", "binary", kind.Bytes),
		col("c_date", "date", kind.Date),
		col("c_ts", "timestamp", kind.Datetime),
		col("c_ntz", "timestamp_ntz", kind.Datetime),
		col("c_coll", "string collate UTF8_LCASE", kind.Text),
	}
	require.Equal(t, want, cols)

	tbl, err := grip.TableMetadata(th.Context, "dest", driver.MetadataOpts{})
	require.NoError(t, dbxfixture.Redact(err))
	coll := tbl.Column("c_coll")
	require.NotNil(t, coll)
	require.Equal(t, kind.Text, coll.Kind)
	require.Equal(t, "string", coll.BaseType)
	require.Equal(t, "string collate UTF8_LCASE", coll.ColumnType)

	// An Iceberg table isn't Delta.
	_, err = db.ExecContext(th.Context, "CREATE TABLE ice (c INT) USING ICEBERG")
	require.NoError(t, dbxfixture.Redact(err))
	_, delta, err = databricks.DestColumns(th.Context, db, "ice")
	require.NoError(t, dbxfixture.Redact(err))
	require.False(t, delta, "an Iceberg table isn't a Delta table")
}

// TestLive_PrepareInsertStmt checks that values written through
// PrepareInsertStmt's bind plan read back unchanged, that NULLs are
// written, and that a DECIMAL value that doesn't fit fails before
// submission, writing nothing.
func TestLive_PrepareInsertStmt(t *testing.T) {
	th, grip, db := scratchGrip(t)
	_, err := db.ExecContext(th.Context, "CREATE TABLE w (id INT NOT NULL, d DECIMAL(5,2), b BINARY, "+
		"ntz TIMESTAMP_NTZ, ts TIMESTAMP, dt DATE, tod TIME, tod3 TIME(3), s STRING)")
	require.NoError(t, dbxfixture.Redact(err))

	tokyo, err := time.LoadLocation("Asia/Tokyo")
	require.NoError(t, err)
	tm := time.Date(2024, 3, 5, 1, 2, 3, 123456000, tokyo)
	// .123789 truncates to .123 and rounds to .124.
	tm3 := time.Date(2024, 3, 5, 1, 2, 3, 123789000, tokyo)

	drvr := grip.SQLDriver()
	colNames := []string{"ID", "d", "b", "ntz", "ts", "dt", "tod", "tod3", "s"}
	execer, err := drvr.PrepareInsertStmt(th.Context, db, "w", colNames, 2)
	require.NoError(t, dbxfixture.Redact(err))
	t.Cleanup(func() { require.NoError(t, execer.Close()) })

	row1 := []any{int64(1), decimal.RequireFromString("123.45"), []byte{0, 0xff}, tm, tm, tm, tm, tm3, []byte("héllo")}
	row2 := []any{int64(2), "", nil, nil, nil, "", nil, nil, nil}
	require.NoError(t, execer.Munge(row1))
	require.NoError(t, execer.Munge(row2))
	_, err = execer.Exec(th.Context, append(row1, row2...)...)
	require.NoError(t, dbxfixture.Redact(err))

	rows, err := db.QueryContext(th.Context, "SELECT id, CAST(d AS STRING), hex(b), CAST(ntz AS STRING), ts, "+
		"CAST(dt AS STRING), CAST(tod AS STRING), CAST(tod3 AS STRING), s FROM w ORDER BY id")
	require.NoError(t, dbxfixture.Redact(err))
	type result struct {
		id                       int64
		d, b, ntz, dt, tod, tod3 sql.NullString
		ts                       sql.NullTime
		s                        sql.NullString
	}
	var got []result
	for rows.Next() {
		var r result
		require.NoError(t, rows.Scan(&r.id, &r.d, &r.b, &r.ntz, &r.ts, &r.dt, &r.tod, &r.tod3, &r.s))
		got = append(got, r)
	}
	require.NoError(t, dbxfixture.Redact(rows.Err()))
	require.NoError(t, rows.Close())

	require.Len(t, got, 2)
	require.Equal(t, "123.45", got[0].d.String)
	require.Equal(t, "00FF", got[0].b.String)
	require.Equal(t, "2024-03-05 01:02:03.123456", got[0].ntz.String, "NTZ keeps Tokyo's wall clock")
	require.True(t, got[0].ts.Valid)
	require.True(t, tm.Equal(got[0].ts.Time), "TIMESTAMP keeps the instant")
	require.Equal(t, "2024-03-05", got[0].dt.String, "DATE keeps Tokyo's date")
	require.Equal(t, "01:02:03.123456", got[0].tod.String, "TIME keeps Tokyo's time of day")
	require.Equal(t, "01:02:03.123", got[0].tod3.String, "TIME(3) truncates to milliseconds")
	require.Equal(t, "héllo", got[0].s.String)
	require.Equal(t, result{id: 2}, got[1], "every other value of row 2 is NULL")

	// A DECIMAL that doesn't fit fails before submission.
	execer1, err := drvr.PrepareInsertStmt(th.Context, db, "w", []string{"id", "d"}, 1)
	require.NoError(t, dbxfixture.Redact(err))
	t.Cleanup(func() { require.NoError(t, execer1.Close()) })
	_, err = execer1.Exec(th.Context, int64(3), decimal.RequireFromString("1234.5"))
	require.Error(t, err)
	require.NotContains(t, err.Error(), "1234")
	classify := drvr.(driver.ExecErrClassifierProvider).ExecErrClassifier()
	require.Equal(t, driver.ExecErrLocal, classify(err, true))

	// A NOT NULL violation is the server's rejection.
	_, err = execer1.Exec(th.Context, nil, nil)
	require.Error(t, err)
	require.Equal(t, driver.ExecErrRejected, classify(err, true))

	var count int64
	require.NoError(t, db.QueryRowContext(th.Context, "SELECT count(*) FROM w").Scan(&count))
	require.Equal(t, int64(2), count)

	// A complex destination column is refused when the statement is prepared.
	_, err = db.ExecContext(th.Context, "CREATE TABLE cx (id INT, arr ARRAY<INT>)")
	require.NoError(t, dbxfixture.Redact(err))
	_, err = drvr.PrepareInsertStmt(th.Context, db, "cx", []string{"id", "arr"}, 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "arr")
	require.Contains(t, err.Error(), "ARRAY")

	// So is a geospatial destination column.
	_, err = db.ExecContext(th.Context, "CREATE TABLE geo (id INT, g GEOMETRY(4326), gg GEOGRAPHY(4326))")
	require.NoError(t, dbxfixture.Redact(err))
	for _, c := range []struct{ col, typ string }{{"g", "GEOMETRY"}, {"gg", "GEOGRAPHY"}} {
		_, err = drvr.PrepareInsertStmt(th.Context, db, "geo", []string{"id", c.col}, 1)
		require.Error(t, err, c.col)
		require.Contains(t, err.Error(), "column {"+c.col+"} of type {"+c.typ+"}")
	}
}
