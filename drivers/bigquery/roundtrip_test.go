package bigquery_test

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// The round-trip tests write to the run dataset with sq commands, and check
// what arrives. They skip if there's no run dataset.

// sq runs the sq command args, with the run dataset's source and srcs. It
// returns the command's output.
func (l *liveDB) sq(srcs []source.Source, args ...string) (string, error) {
	l.t.Helper()
	tr := testrun.New(l.ctx, l.t, nil).Hush().Add(*l.grip.Source()).Add(srcs...)
	err := tr.Exec(args...)
	return tr.Out.String(), err
}

// query returns the records that query yields from src, and their metadata.
func (l *liveDB) query(src *source.Source, query string) ([]record.Record, record.Meta) {
	l.t.Helper()
	sink, err := l.th.QuerySQL(src, nil, query)
	require.NoError(l.t, err, query)
	return sink.Recs, sink.RecMeta
}

// newSQLite returns a source for a new SQLite database, and runs stmts on it.
func (l *liveDB) newSQLite(stmts ...string) *source.Source {
	l.t.Helper()
	path := filepath.Join(tu.TempDir(l.t), "roundtrip.db")
	require.NoError(l.t, os.WriteFile(path, nil, 0o600))
	src := &source.Source{
		Handle: "@rt_sl3", Type: drivertype.SQLite, Location: location.Parse(drivertype.SQLite, "sqlite3://"+path),
	}
	for _, stmt := range stmts {
		l.th.ExecSQL(src, stmt)
	}
	return src
}

// newCSV returns a source for a new CSV file, whose first line is a header.
func (l *liveDB) newCSV(lines ...string) source.Source {
	l.t.Helper()
	path := filepath.Join(tu.TempDir(l.t), "roundtrip.csv")
	require.NoError(l.t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	return source.Source{
		Handle:   "@rt_csv",
		Type:     drivertype.CSV,
		Location: location.Parse(drivertype.CSV, path),
		Options:  options.Options{driver.OptIngestHeader.Key(): true},
	}
}

// inserted returns what sq prints after inserting n rows into tbl.
func inserted(n int, tbl string) string {
	rows := "rows"
	if n == 1 {
		rows = "row"
	}
	return fmt.Sprintf("%d %s inserted into %s.%s\n", n, rows, sakila.BQ, tbl)
}

// TestRoundTrip_Scalars copies a table with a column of each scalar kind from
// SQLite to a new BigQuery table, and from there to a new SQLite table.
func TestRoundTrip_Scalars(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	sl := l.newSQLite("CREATE TABLE src (id INTEGER, c_int INTEGER, c_float REAL, c_dec DECIMAL, c_bool BOOLEAN, " +
		"c_text TEXT, c_bytes BLOB, c_date DATE, c_time TIME, c_datetime DATETIME)")

	rows := [][]any{
		{
			1, int64(math.MaxInt64), math.MaxFloat64, "99999999.99", true,
			"héllo 'q' \"d\" \\ `b`\n\t日本 🙂",
			[]byte{0x00, 0xff, 0x0a},
			"9999-12-31", "23:59:59",
			time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC),
		},
		{
			2, int64(math.MinInt64), -math.SmallestNonzeroFloat64, "-0.05", false,
			"",
			[]byte{},
			"0001-01-01", "00:00:00",
			time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			3, int64(0), 0.1, "0", false,
			"NULL", []byte("abc"), "2024-02-29", "03:04:05.123456", time.Date(2024, 2, 29, 20, 30, 0, 123456000, time.UTC),
		},
		{4, nil, nil, nil, nil, nil, nil, nil, nil, nil},
	}
	for _, row := range rows {
		l.th.ExecSQL(sl, "INSERT INTO src VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", row...)
	}

	tbl := l.newTable("scalars")
	out, err := l.sq([]source.Source{*sl}, sl.Handle+".src", "--insert="+sakila.BQ+"."+tbl)
	require.NoError(t, err)
	require.Equal(t, inserted(len(rows), tbl), out)

	const orderByID = " ORDER BY id"
	wantRecs, wantMeta := l.query(sl, "SELECT * FROM src"+orderByID)
	require.Equal(t, []kind.Kind{
		kind.Int, kind.Int, kind.Float, kind.Decimal, kind.Bool,
		kind.Text, kind.Bytes, kind.Date, kind.Time, kind.Datetime,
	}, wantMeta.Kinds())
	recs, meta := l.query(l.grip.Source(), "SELECT * FROM "+tbl+orderByID)
	require.Equal(t, wantMeta.Kinds(), meta.Kinds())
	require.Equal(t, wantMeta.MungedNames(), meta.MungedNames())
	const timeCol = 8
	for _, rec := range recs {
		// SQLite has the time of day as text, and BigQuery as a time.Time.
		if tm, ok := rec[timeCol].(time.Time); ok {
			rec[timeCol] = tm.Format("15:04:05.999999")
		}
	}
	requireSameRecs(t, wantRecs, recs)

	_, err = l.sq([]source.Source{*sl}, sakila.BQ+"."+tbl, "--insert="+sl.Handle+".back")
	require.NoError(t, err)
	recs, meta = l.query(sl, "SELECT * FROM back"+orderByID)
	require.Equal(t, wantMeta.Kinds(), meta.Kinds())
	require.Equal(t, wantMeta.MungedNames(), meta.MungedNames())
	for _, rec := range recs {
		// The SQLite driver writes any source's time.Time with its date and zone.
		if s, ok := rec[timeCol].(string); ok {
			rec[timeCol] = strings.TrimSuffix(strings.TrimPrefix(s, "0001-01-01 "), "+00:00")
		}
	}
	requireSameRecs(t, wantRecs, recs)
}

// TestRoundTrip_DatetimeOffset checks that a time with an offset is the same
// instant after a round trip through a DATETIME column, both in a table that sq
// creates and in an existing one.
func TestRoundTrip_DatetimeOffset(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	sl := l.newSQLite("CREATE TABLE src (id INTEGER, v DATETIME)", "INSERT INTO src VALUES "+
		"(1, '2024-01-02 08:30:00+09:00'), (2, '2024-01-01 22:30:00-05:00'), (3, '2024-01-01 12:00:00')")
	want := []string{"2024-01-01T23:30:00", "2024-01-02T03:30:00", "2024-01-01T12:00:00"}

	created, existing := l.newTable("offset"), l.newTable("offset_existing")
	l.exec("CREATE TABLE " + existing + " (id INT64, v DATETIME)")
	for _, tbl := range []string{created, existing} {
		_, err := l.sq([]source.Source{*sl}, sl.Handle+".src", "--insert="+sakila.BQ+"."+tbl)
		require.NoError(t, err)
		require.Equal(t, "DATETIME", l.metadata(tbl).Columns[1].ColumnType)

		srcRecs, _ := l.query(sl, "SELECT * FROM src ORDER BY id")
		recs, _ := l.query(l.grip.Source(), "SELECT id, v, CAST(FORMAT_DATETIME('%FT%T', v) AS STRING) FROM "+
			tbl+" ORDER BY id")
		require.Len(t, recs, len(want))
		for i, rec := range recs {
			require.Equal(t, want[i], rec[2])
			require.WithinDuration(t, srcRecs[i][1].(time.Time), rec[1].(time.Time), 0)
		}
	}
}

// requireSameRecs requires that got has the values of want. Decimals are equal
// whatever their trailing zeros.
func requireSameRecs(t *testing.T, want, got []record.Record) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		require.Len(t, got[i], len(want[i]))
		for j, val := range want[i] {
			if d, ok := val.(decimal.Decimal); ok {
				require.IsType(t, d, got[i][j], "row %d, column %d", i, j)
				require.True(t, d.Equal(got[i][j].(decimal.Decimal)), "row %d, column %d: %v != %v", i, j, d, got[i][j])
				continue
			}
			require.Equal(t, val, got[i][j], "row %d, column %d", i, j)
		}
	}
}

// TestRoundTrip_CSVHeaders checks that each value of a CSV file ends up in the
// column for its header, when the headers of two columns differ only in a
// character that BigQuery rejects.
func TestRoundTrip_CSVHeaders(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	tbl := l.newTable("headers")

	for i, lines := range [][]string{
		{"Price ($),Price (€),Qty", "1.25,2.5,10", "1.75,2.75,11"},
		{"Qty,Price (€),Price ($)", "20,4.5,3.25"},
		{"Price (€)", "6.5"},
	} {
		out, err := l.sq([]source.Source{l.newCSV(lines...)}, "@rt_csv.data", "--insert="+sakila.BQ+"."+tbl)
		require.NoError(t, err, "file %d", i+1)
		require.Equal(t, inserted(len(lines)-1, tbl), out)
	}

	names, comments := []string{}, []string{}
	for _, col := range l.metadata(tbl).Columns {
		names, comments = append(names, col.Name), append(comments, col.Comment)
	}
	require.Equal(t, []string{"Price ___", "Price ____1", "Qty"}, names)
	require.Equal(t, []string{"Price ($)", "Price (€)", ""}, comments)

	recs, _ := l.query(l.grip.Source(), "SELECT CAST(`Price ___` AS STRING), CAST(`Price ____1` AS STRING), Qty FROM "+
		tbl+" ORDER BY `Price ____1`")
	require.Equal(t, []record.Record{
		{"1.25", "2.5", int64(10)},
		{"1.75", "2.75", int64(11)},
		{"3.25", "4.5", int64(20)},
		{nil, "6.5", nil},
	}, recs)
}

// TestRoundTrip_NullInRequired checks that NULL isn't replaced with a zero
// value, or written, in a NOT NULL column.
func TestRoundTrip_NullInRequired(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	tbl := l.newTable("required")
	l.exec("CREATE TABLE " + tbl + " (id INT64, v STRING NOT NULL)")
	sl := l.newSQLite("CREATE TABLE src (id INTEGER, v TEXT)", "INSERT INTO src VALUES (1, 'a'), (2, NULL)")

	_, err := l.sq([]source.Source{*sl}, sl.Handle+".src", "--insert="+sakila.BQ+"."+tbl)
	require.ErrorContains(t, err, "insert into "+tbl+": 0 rows written: ")
	require.ErrorContains(t, err, "Only optional fields can be set to NULL. Field: v")
	require.Zero(t, l.count("FROM "+tbl))
}

// TestRoundTrip_Decimal checks that a decimal with 38 digits on each side of the
// point keeps them all, in a table that sq creates and in an existing one.
func TestRoundTrip_Decimal(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	const digits = "12345678901234567890123456789012345678"
	const val = digits + "." + digits
	src := l.grip.Source()

	created := l.newTable("decimal")
	_, err := l.sq(nil, "sql", "--src="+src.Handle, "--insert="+src.Handle+"."+created,
		"SELECT BIGNUMERIC '"+val+"' AS d UNION ALL SELECT BIGNUMERIC '-"+val+"'")
	require.NoError(t, err)

	existing := l.newTable("decimal_text")
	l.exec("CREATE TABLE " + existing + " (d BIGNUMERIC)")
	sl := l.newSQLite("CREATE TABLE src (d TEXT)", "INSERT INTO src VALUES ('"+val+"'), ('-"+val+"')")
	_, err = l.sq([]source.Source{*sl}, sl.Handle+".src", "--insert="+src.Handle+"."+existing)
	require.NoError(t, err)

	want := decimal.RequireFromString(val)
	for _, tbl := range []string{created, existing} {
		recs, meta := l.query(src, "SELECT * FROM "+tbl+" ORDER BY d")
		require.Equal(t, []kind.Kind{kind.Decimal}, meta.Kinds())
		requireSameRecs(t, []record.Record{{want.Neg()}, {want}}, recs)
		require.Equal(t, int64(1), l.count("FROM "+tbl+" WHERE CAST(d AS STRING) = '"+val+"'"))
	}
}

// TestRoundTrip_BadRow checks that if the last of many rows is rejected, no row
// is written, whether it's BigQuery or the driver that rejects it.
func TestRoundTrip_BadRow(t *testing.T) {
	t.Parallel()
	const numRows = 5000
	for _, tc := range []struct {
		name    string
		typ     string
		good    string
		bad     string
		wantErr string
	}{
		{"by_bigquery", "STRING(5)", "'short'", "'too long'", "STRING(5) has maximum length 5"},
		{"by_driver", "NUMERIC(5,2)", "'1.23'", "'1.234'", "row 5000: bigquery: column {v} of type NUMERIC(5,2)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := newLiveDB(t)
			tbl := l.newTable("bad_row")
			l.exec("CREATE TABLE " + tbl + " (id INT64, v " + tc.typ + ")")
			l.exec("INSERT INTO " + tbl + " (id) VALUES (-1), (-2)")
			sl := l.newSQLite("CREATE TABLE src (id INTEGER, v TEXT)", fmt.Sprintf(
				"WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM seq WHERE n < %d) "+
					"INSERT INTO src SELECT n, CASE WHEN n < %d THEN %s ELSE %s END FROM seq",
				numRows, numRows, tc.good, tc.bad,
			))

			_, err := l.sq([]source.Source{*sl}, "sql", "--src="+sl.Handle, "--insert="+sakila.BQ+"."+tbl,
				"SELECT * FROM src ORDER BY id")
			require.ErrorContains(t, err, "insert into "+tbl+": 0 rows written: ")
			require.ErrorContains(t, err, tc.wantErr)
			require.NotContains(t, err.Error(), "unconfirmed")
			require.Equal(t, int64(2), l.count("FROM "+tbl))
		})
	}
}

// TestRoundTrip_AggregateInsert checks that a new table can store a result
// column whose name BigQuery rejects.
func TestRoundTrip_AggregateInsert(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	tbl := l.newTable("aggregate")
	out, err := l.sq(nil, sakila.BQ+".payment | sum(.amount)", "--insert="+sakila.BQ+"."+tbl)
	require.NoError(t, err)
	require.Equal(t, inserted(1, tbl), out)

	cols := l.metadata(tbl).Columns
	require.Len(t, cols, 1)
	require.Equal(t, "sum__amount_", cols[0].Name)
	require.Equal(t, "sum(.amount)", cols[0].Comment)
	require.Equal(t, int64(1), l.count("FROM "+tbl+" WHERE sum__amount_ = (SELECT SUM(amount) FROM payment)"))
}
