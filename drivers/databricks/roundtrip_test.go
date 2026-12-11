package databricks_test

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/duckdb/duckdb-go/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// The round-trip tests write to Databricks through sq commands, mostly
// "--insert", and check what arrives. Each runs in a scratch schema of the
// run catalog (see scratchGrip), and skips unless @sakila_dbx points at a
// run catalog.

// rtHandle is the handle of the scratch schema's source in the round-trip
// tests' runs.
const rtHandle = "@dbx_rt"

// rtScratch returns a test helper, a source for a scratch schema of the run
// catalog with handle rtHandle, and a DB on that schema.
func rtScratch(t *testing.T) (*testh.Helper, *source.Source, sqlz.DB) {
	t.Helper()
	th, grip, db := scratchGrip(t)
	src := grip.Source().Clone()
	src.Handle = rtHandle
	return th, src, db
}

// withLocationParam returns a clone of src whose location's query has
// param k set to v. The location is never logged.
func withLocationParam(t *testing.T, src *source.Source, k, v string) *source.Source {
	t.Helper()
	u, err := url.Parse(src.Location)
	require.NoError(t, dbxfixture.Redact(err))
	q := u.Query()
	q.Set(k, v)
	u.RawQuery = q.Encode()
	src = src.Clone()
	src.Location = u.String()
	return src
}

// rtExec runs the sq command args with srcs, and returns its error with the
// token redacted.
func rtExec(t *testing.T, ctx context.Context, args []string, srcs ...source.Source) (*testrun.TestRun, error) {
	t.Helper()
	tr := testrun.New(ctx, t, nil).Add(srcs...)
	err := tr.Exec(args...)
	return tr, dbxfixture.Redact(err)
}

// scalarRow is a row of TestRoundTrip_InsertScalars' source, and what
// should read back from Databricks.
type scalarRow struct {
	ts     time.Time // Instant.
	ntz    time.Time // Wall clock, in UTC.
	date   time.Time // Date, at UTC midnight.
	str    string
	dec    string
	bin    []byte
	bigint int64
	dbl    float64
	id     int64
	i32    int32
	b      bool
}

// newScalarRow returns row i of TestRoundTrip_InsertScalars' source. Rows 0
// and 1 hold edge values.
func newScalarRow(i int) scalarRow {
	r := scalarRow{
		id:     int64(i),
		bigint: int64(i)*1_000_000_007 - 500_000_000_000,
		i32:    int32(i*37 - 20000),
		dbl:    float64(i)/7 - 50.125,
		dec:    fmt.Sprintf("%d.%02d", i*12345, i%100),
		b:      i%2 == 0,
		str:    fmt.Sprintf("row %d: héllo 'q' \"d\" \\ 日本", i),
		bin:    []byte{byte(i), 0x00, 0xff, byte(i >> 8)},
		date:   time.Date(2024, 3, 5, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i),
		// UTC evening, so Tokyo's date is the next day.
		ts:  time.Date(2024, 3, 5, 20, 30, 0, 123456000, time.UTC).Add(time.Duration(i) * (7*time.Hour + time.Microsecond)),
		ntz: time.Date(2024, 3, 5, 23, 59, 59, 999999000, time.UTC).Add(time.Duration(i) * (5*time.Hour + time.Microsecond)),
	}
	switch i {
	case 0:
		r.bigint, r.i32, r.dbl = math.MaxInt64, math.MaxInt32, math.MaxFloat64
		r.dec, r.str, r.bin = "99999999.99", "", []byte{}
		r.date = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
		r.ts = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
		r.ntz = time.Date(1900, 1, 1, 0, 0, 0, 1000, time.UTC)
	case 1:
		r.bigint, r.i32, r.dbl = math.MinInt64, math.MinInt32, -math.SmallestNonzeroFloat64
		r.dec = "-99999999.99"
		r.date = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
		r.ts = time.Unix(0, 0).UTC()
		r.ntz = time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC)
	}
	return r
}

// newScalarSource creates a DuckDB database with table src, holding n rows
// from newScalarRow, and returns its source. Column c_ts_str holds the same
// instant as c_ts, for a STRING destination.
func newScalarSource(t *testing.T, ctx context.Context, n int) source.Source {
	t.Helper()
	path := filepath.Join(tu.TempDir(t), "scalars.duckdb")
	db, err := sql.Open("duckdb", path)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	_, err = db.ExecContext(ctx, `CREATE TABLE src (id BIGINT, c_bigint BIGINT, c_int INTEGER, c_double DOUBLE,
c_dec DECIMAL(10,2), c_bool BOOLEAN, c_str VARCHAR, c_bin BLOB, c_date DATE, c_ts TIMESTAMPTZ,
c_ntz TIMESTAMP, c_ts_str TIMESTAMPTZ)`)
	require.NoError(t, err)

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO src VALUES (?, ?, ?, ?, CAST(? AS DECIMAL(10,2)), ?, ?, ?, ?,
?, ?, ?)`)
	require.NoError(t, err)
	for i := range n {
		r := newScalarRow(i)
		_, err = stmt.ExecContext(ctx, r.id, r.bigint, r.i32, r.dbl, r.dec, r.b, r.str, r.bin, r.date, r.ts, r.ntz, r.ts)
		require.NoError(t, err, "row %d", i)
	}
	require.NoError(t, stmt.Close())
	require.NoError(t, tx.Commit())

	return source.Source{Handle: "@duck_rt", Type: drivertype.DuckDB, Location: "duckdb://" + path}
}

// scalarDDL returns the statement that creates TestRoundTrip_InsertScalars'
// destination table tbl: one column per Databricks scalar type, plus STRING
// column c_ts_str.
func scalarDDL(tbl string) string {
	return "CREATE TABLE " + tbl + ` (id BIGINT, c_bigint BIGINT, c_int INT, c_double DOUBLE,
c_dec DECIMAL(10,2), c_bool BOOLEAN, c_str STRING, c_bin BINARY, c_date DATE, c_ts TIMESTAMP,
c_ntz TIMESTAMP_NTZ, c_ts_str STRING)`
}

// TestRoundTrip_InsertScalars checks that --insert from a DuckDB source
// into a Databricks table with a column of each scalar type writes each
// value unchanged, whatever the Databricks session's time zone: NTZ by its
// wall clock, TIMESTAMP by its instant and DATE by its date. Its 1,003 rows
// end in a short final batch. A time.Time written to a STRING column lands
// as the server renders it in the session time zone.
func TestRoundTrip_InsertScalars(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context

	// Twelve columns, so a batch holds 833 rows, and the last of the
	// 1,003 rows go in a short batch.
	const numRows = 1003
	batchRows := th.SQLDriverFor(src).Dialect().MaxBatchValues / 12
	require.Less(t, batchRows, numRows)
	require.NotZero(t, numRows%batchRows)
	duck := newScalarSource(t, ctx, numRows)
	want := make([]scalarRow, numRows)
	for i := range want {
		want[i] = newScalarRow(i)
	}

	for _, tz := range []string{"UTC", "Asia/Tokyo"} {
		t.Run(strings.ReplaceAll(tz, "/", "_"), func(t *testing.T) {
			loc, err := time.LoadLocation(tz)
			require.NoError(t, err)
			tbl := "scalars_" + strings.ToLower(strings.ReplaceAll(tz, "/", "_"))
			execAll(t, ctx, db, scalarDDL(tbl))

			dest := withLocationParam(t, src, "timezone", tz)
			tr, err := rtExec(t, ctx, []string{"slq", "--insert=" + dest.Handle + "." + tbl, duck.Handle + ".src"},
				*dest, duck)
			require.NoError(t, err)
			require.Equal(t, fmt.Sprintf("%d rows inserted into %s.%s\n", numRows, dest.Handle, tbl), tr.Out.String())

			rows, err := db.QueryContext(ctx, `SELECT id, c_bigint, c_int, c_double, CAST(c_dec AS STRING), c_bool,
c_str, hex(c_bin), CAST(c_date AS STRING), unix_micros(c_ts),
date_format(c_ntz, 'yyyy-MM-dd HH:mm:ss.SSSSSS'), c_ts_str FROM `+tbl+` ORDER BY id`)
			require.NoError(t, dbxfixture.Redact(err))
			defer func() { _ = rows.Close() }()

			var n int
			for rows.Next() {
				var (
					id, bigint, i32, tsMicros    int64
					dbl                          float64
					dec, str, bin, date, ntz, ts string
					b                            bool
				)
				require.NoError(t, rows.Scan(&id, &bigint, &i32, &dbl, &dec, &b, &str, &bin, &date, &tsMicros, &ntz, &ts))
				require.Equal(t, int64(n), id)
				w := want[n]
				require.Equal(t, w.bigint, bigint, "row %d", n)
				require.Equal(t, int64(w.i32), i32, "row %d", n)
				require.Equal(t, w.dbl, dbl, "row %d", n)
				require.Equal(t, w.dec, dec, "row %d", n)
				require.Equal(t, w.b, b, "row %d", n)
				require.Equal(t, w.str, str, "row %d", n)
				require.Equal(t, fmt.Sprintf("%X", w.bin), bin, "row %d", n)
				require.Equal(t, w.date.Format(time.DateOnly), date, "row %d: DATE by calendar date", n)
				require.Equal(t, w.ts.UnixMicro(), tsMicros, "row %d: TIMESTAMP by instant", n)
				require.Equal(t, w.ntz.Format("2006-01-02 15:04:05.000000"), ntz, "row %d: NTZ by wall clock", n)
				// The server renders the bound instant in the session
				// time zone.
				require.Equal(t, w.ts.In(loc).Format("2006-01-02 15:04:05.999999"), ts,
					"row %d: a time.Time in a STRING column", n)
				if n == 2 {
					t.Logf("c_ts %s lands in STRING column c_ts_str as %q", w.ts.Format(time.RFC3339Nano), ts)
				}
				n++
			}
			require.NoError(t, dbxfixture.Redact(rows.Err()))
			require.Equal(t, numRows, n)
		})
	}
}

// TestRoundTrip_DecimalOverflow checks that --insert of a value that
// doesn't fit DECIMAL(5,2) fails before submission, naming the column but
// not the value, and writes nothing.
func TestRoundTrip_DecimalOverflow(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context
	execAll(t, ctx, db, "CREATE TABLE dec_ovf (id INT, d DECIMAL(5,2))")

	_, err := rtExec(t, ctx, []string{
		"sql", "--src", src.Handle, "--insert=" + src.Handle + ".dec_ovf",
		"SELECT 1 AS id, CAST(1.5 AS DECIMAL(10,2)) AS d UNION ALL SELECT 2, CAST(1234.56 AS DECIMAL(10,2))",
	}, *src)
	require.Error(t, err)
	msg := err.Error()
	require.Contains(t, msg, "insert into dec_ovf: 0 rows written: ")
	require.Contains(t, msg, "column {d} of type {DECIMAL(5,2)}: value doesn't fit")
	require.NotContains(t, msg, "unconfirmed", "a local failure: nothing was submitted")
	require.NotContains(t, msg, "1234")
	require.Zero(t, countRows(t, ctx, db, "dec_ovf"))
}

// TestRoundTrip_EmptyBinary checks that --insert of an empty string into a
// BINARY column writes empty bytes, not NULL, while an empty string into an
// INT column is still NULL.
func TestRoundTrip_EmptyBinary(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context
	execAll(t, ctx, db, "CREATE TABLE eb (id INT, b BINARY, i INT)")

	_, err := rtExec(t, ctx, []string{
		"sql", "--src", src.Handle, "--insert=" + src.Handle + ".eb", "SELECT 1 AS id, '' AS b, '' AS i",
	}, *src)
	require.NoError(t, err)

	var bNull, iNull bool
	var bLen int64
	err = db.QueryRowContext(ctx, "SELECT b IS NULL, coalesce(length(b), -1), i IS NULL FROM eb").
		Scan(&bNull, &bLen, &iNull)
	require.NoError(t, dbxfixture.Redact(err))
	require.False(t, bNull, "an empty string is empty bytes in a BINARY column")
	require.Zero(t, bLen)
	require.True(t, iNull, "an empty string is NULL in an INT column")
}

// TestRoundTrip_ComplexRefused checks that --insert into an ARRAY<INT>
// column fails before submission, naming the column and its type.
func TestRoundTrip_ComplexRefused(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context
	execAll(t, ctx, db, "CREATE TABLE cx (id INT, arr ARRAY<INT>)")

	_, err := rtExec(t, ctx, []string{
		"sql", "--src", src.Handle, "--insert=" + src.Handle + ".cx", "SELECT 1 AS id, array(1, 2) AS arr",
	}, *src)
	require.Error(t, err)
	msg := err.Error()
	require.Contains(t, msg, "insert into cx: 0 rows written: ")
	require.Contains(t, msg, "column {arr} of type {ARRAY}")
	require.NotContains(t, msg, "unconfirmed", "a local failure: nothing was submitted")
	require.Zero(t, countRows(t, ctx, db, "cx"))
}

// TestRoundTrip_ComplexToString checks that complex values read from
// Databricks, written by --insert to STRING columns, arrive as JSON text.
func TestRoundTrip_ComplexToString(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context
	execAll(t, ctx, db, "CREATE TABLE cs (id INT, arr STRING, m STRING, st STRING)")

	_, err := rtExec(t, ctx, []string{
		"sql", "--src", src.Handle, "--insert=" + src.Handle + ".cs",
		`SELECT 1 AS id, array(1, 2, 3) AS arr, map('a', 1, 'b', 2) AS m, named_struct('x', 1, 'y', 'b"q') AS st`,
	}, *src)
	require.NoError(t, err)

	var arr, m, st string
	require.NoError(t, dbxfixture.Redact(db.QueryRowContext(ctx, "SELECT arr, m, st FROM cs").Scan(&arr, &m, &st)))
	t.Logf("arr=%s m=%s st=%s", arr, m, st)
	require.JSONEq(t, `[1,2,3]`, arr)
	require.JSONEq(t, `{"a":1,"b":2}`, m)
	require.JSONEq(t, `{"x":1,"y":"b\"q"}`, st)
}

// TestRoundTrip_Nulls checks that a Databricks-to-Databricks --insert of
// NULLs into each nullable column of each scalar type keeps them NULL, and
// that a NULL into a NOT NULL column fails with the server's error, which
// names the column.
func TestRoundTrip_Nulls(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context
	cols := "c_bigint BIGINT, c_int INT, c_double DOUBLE, c_dec DECIMAL(10,2), c_bool BOOLEAN, c_str STRING, " +
		"c_bin BINARY, c_date DATE, c_ts TIMESTAMP, c_ntz TIMESTAMP_NTZ"
	execAll(t, ctx, db,
		"CREATE TABLE nsrc (id INT, "+cols+")",
		"INSERT INTO nsrc (id) VALUES (1), (2)",
		"CREATE TABLE ndst (id INT, "+cols+")",
		"CREATE TABLE nn (id INT, v STRING NOT NULL)",
	)

	_, err := rtExec(t, ctx, []string{"slq", "--insert=" + src.Handle + ".ndst", src.Handle + ".nsrc"}, *src)
	require.NoError(t, err)
	var total, nulls int64
	err = db.QueryRowContext(ctx, `SELECT count(*), count_if(
c_bigint IS NULL AND c_int IS NULL AND c_double IS NULL AND c_dec IS NULL AND c_bool IS NULL AND
c_str IS NULL AND c_bin IS NULL AND c_date IS NULL AND c_ts IS NULL AND c_ntz IS NULL) FROM ndst`).Scan(&total, &nulls)
	require.NoError(t, dbxfixture.Redact(err))
	require.Equal(t, int64(2), total)
	require.Equal(t, int64(2), nulls, "every value is NULL")

	_, err = rtExec(t, ctx, []string{
		"sql", "--src", src.Handle, "--insert=" + src.Handle + ".nn", "SELECT 1 AS id, CAST(NULL AS STRING) AS v",
	}, *src)
	require.Error(t, err)
	msg := err.Error()
	require.Contains(t, msg, "insert into nn: 0 rows written: ")
	require.Contains(t, msg, "NOT_NULL")
	require.Contains(t, msg, "column: v")
	require.Zero(t, countRows(t, ctx, db, "nn"))
}

// TestRoundTrip_RejectedBatch checks that when the server rejects the
// second batch of an --insert, here for a NOT NULL violation, the error
// says the first batch's rows were written, and the table holds exactly
// those rows: the confirmed-rejection case of D5.
func TestRoundTrip_RejectedBatch(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context
	execAll(t, ctx, db, "CREATE TABLE rb (id BIGINT, v STRING NOT NULL)")

	// Two columns, so a batch holds 5,000 rows. Rows from id 5,000 have a
	// NULL v, so the second batch is rejected.
	batchRows := th.SQLDriverFor(src).Dialect().MaxBatchValues / 2
	require.Equal(t, 5000, batchRows)
	_, err := rtExec(t, ctx, []string{
		"sql", "--src", src.Handle, "--insert=" + src.Handle + ".rb",
		"SELECT id, CASE WHEN id < 5000 THEN 'x' END AS v FROM range(6000) ORDER BY id",
	}, *src)
	require.Error(t, err)
	msg := err.Error()
	require.Contains(t, msg, "insert into rb: 5000 rows written: ")
	require.NotContains(t, msg, "unconfirmed", "the server rejected the batch")
	require.Contains(t, msg, "column: v")

	// The kept rows are exactly the first batch's: ids 0 to 4999.
	var n, minID, maxID int64
	require.NoError(t, dbxfixture.Redact(db.QueryRowContext(ctx,
		"SELECT count(*), min(id), max(id) FROM rb").Scan(&n, &minID, &maxID)))
	require.Equal(t, []int64{5000, 0, 4999}, []int64{n, minID, maxID})
}

// TestRoundTrip_AutoCreate checks that --insert into a table that doesn't
// exist creates it with the D15 type of each column's kind, and writes
// every row.
func TestRoundTrip_AutoCreate(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context

	_, err := rtExec(t, ctx, []string{
		"sql", "--src", src.Handle, "--insert=" + src.Handle + ".auto",
		`SELECT id AS c_int, CAST(id AS STRING) AS c_text, id / 3 AS c_float, CAST(id AS DECIMAL(10,2)) AS c_dec,
id % 2 = 0 AS c_bool, TIMESTAMP_NTZ'2024-03-05 01:02:03' AS c_datetime, DATE'2024-03-05' AS c_date,
unhex('00ff') AS c_bytes FROM range(1003)`,
	}, *src)
	require.NoError(t, err)
	require.Equal(t, int64(1003), countRows(t, ctx, db, "auto"))

	cols, _, err := databricks.DestColumns(ctx, db, "auto")
	require.NoError(t, dbxfixture.Redact(err))
	got := map[string]string{}
	for _, col := range cols {
		got[col.Name] = col.FullType
	}
	require.Equal(t, map[string]string{
		"c_int":      "bigint",
		"c_text":     "string",
		"c_float":    "double",
		"c_dec":      "decimal(38,9)",
		"c_bool":     "boolean",
		"c_datetime": "timestamp_ntz",
		"c_date":     "date",
		"c_bytes":    "binary",
	}, got)
}

// TestRoundTrip_TblCommands checks "sq tbl copy", "sq tbl truncate" and
// "sq tbl drop" on a source whose location is an envar placeholder, as
// stored in the config.
func TestRoundTrip_TblCommands(t *testing.T) {
	th, src, db := rtScratch(t)
	ctx := th.Context
	execAll(t, ctx, db,
		"CREATE TABLE tc (id INT, name STRING)",
		"INSERT INTO tc VALUES (1, 'a'), (2, 'b'), (3, NULL)",
	)

	const envar = "SQ_TEST_DBX_RT_LOCATION"
	t.Setenv(envar, src.Location)
	phSrc := src.Clone()
	phSrc.Location = "${env:" + envar + "}"
	// The clone of the grip's source is marked resolved, as a stored
	// placeholder location isn't.
	phSrc.SecretsResolved = false

	tr := testrun.New(ctx, t, nil).Add(*phSrc)
	require.NoError(t, dbxfixture.Redact(tr.Exec("tbl", "copy", rtHandle+".tc", rtHandle+".tc2")))
	require.Equal(t, "Copied table: "+rtHandle+".tc --> "+rtHandle+".tc2 (3 rows copied)\n", tr.Out.String())
	rows, err := db.QueryContext(ctx, "SELECT id, name FROM tc2 ORDER BY id")
	require.NoError(t, dbxfixture.Redact(err))
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var id int32
		var name sql.NullString
		require.NoError(t, dbxfixture.Redact(rows.Scan(&id, &name)))
		if !name.Valid {
			name.String = "NULL"
		}
		got = append(got, fmt.Sprintf("%d:%s", id, name.String))
	}
	require.NoError(t, dbxfixture.Redact(rows.Err()))
	require.Equal(t, []string{"1:a", "2:b", "3:NULL"}, got)

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, dbxfixture.Redact(tr.Exec("tbl", "truncate", rtHandle+".tc2")))
	require.Equal(t, "Truncated "+rtHandle+".tc2\n", tr.Out.String())
	require.Zero(t, countRows(t, ctx, db, "tc2"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, dbxfixture.Redact(tr.Exec("tbl", "drop", rtHandle+".tc2")))
	require.Equal(t, "Dropped table "+rtHandle+".tc2\n", tr.Out.String())
	ok, err := th.SQLDriverFor(src).TableExists(ctx, db, "tc2")
	require.NoError(t, dbxfixture.Redact(err))
	require.False(t, ok)
	require.Equal(t, int64(3), countRows(t, ctx, db, "tc"), "the copy's source is unchanged")
}
