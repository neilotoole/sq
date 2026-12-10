package databricks_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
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

	src := source.Source{Handle: sakila.DBX, Type: drivertype.Databricks, Location: u.String()}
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

func TestLive_InspectSource(t *testing.T) {
	tr, catalog := newLiveRunCatalog(t)
	require.NoError(t, tr.Exec("inspect", sakila.DBX, "--json"))

	var md metadata.Source
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &md))
	require.Equal(t, sakila.DBX, md.Handle)
	require.Equal(t, drivertype.Databricks, md.Driver)
	require.Equal(t, "Databricks SQL", md.DBProduct)
	require.NotEmpty(t, md.DBVersion)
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

// TestLive_InsertIntoReadOnly checks that sq refuses to insert into a
// Databricks source, which is read-only, with an unsupported error. This
// test runs on the pinned catalog too, so the destination name is unique:
// if the read-only check ever regressed, the insert couldn't append to a
// table that already exists there.
func TestLive_InsertIntoReadOnly(t *testing.T) {
	tr := newLiveRun(t)
	dest := stringz.UniqTableName("actor_copy")
	err := tr.Exec(sakila.DBX+".actor", "--insert", sakila.DBX+"."+dest)
	require.Error(t, err)
	require.True(t, errors.Is(err, errors.ErrUnsupported), "got: %v", dbxfixture.Redact(err))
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
