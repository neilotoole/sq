package libsq_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDBWriter_Dates verifies that a date that a source returns as midnight in
// another time zone is stored as the same day, in a datetime column as well as in
// a date column. A time is converted to UTC, even if it's at midnight.
func TestDBWriter_Dates(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  func(th *testh.Helper) *source.Source
	}{
		{name: "duckdb", src: func(th *testh.Helper) *source.Source {
			return th.Add(&source.Source{Handle: "@dates", Location: location.Parse(drivertype.DuckDB,
				"duckdb://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "dates.duckdb")))})
		}},
		{name: "postgres", src: func(th *testh.Helper) *source.Source { return th.Source(sakila.Pg) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := tc.src(th)
			grip := th.Open(src)
			db := th.OpenDB(src)

			tblName := stringz.UniqTableName("dates")
			_, err := db.ExecContext(th.Context, `CREATE TABLE "`+tblName+
				`" (id INT, date_in_ts TIMESTAMP, date_in_date DATE, time_in_ts TIMESTAMP)`)
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

			ctx, cancel := context.WithCancel(th.Context)
			defer cancel()
			w := libsq.NewDBWriter("test", grip, tblName, 1)
			recCh, _, err := w.Open(ctx, cancel, testh.NewRecordMeta(
				[]string{"id", "date_in_ts", "date_in_date", "time_in_ts"},
				[]kind.Kind{kind.Int, kind.Date, kind.Date, kind.Datetime},
			))
			require.NoError(t, err)

			beirut, err := time.LoadLocation("Asia/Beirut")
			require.NoError(t, err)
			tokyo, newYork := time.FixedZone("", 9*60*60), time.FixedZone("", -4*60*60)
			for i, tm := range []time.Time{
				time.Date(2024, 7, 15, 0, 0, 0, 0, tokyo),
				time.Date(2024, 7, 15, 0, 0, 0, 0, newYork),
				time.Date(2024, 7, 15, 0, 0, 0, 0, time.UTC),
				time.Date(2024, 7, 15, 22, 34, 56, 0, newYork), // SQLite can return this for a DATE.
				time.Date(2010, 3, 28, 0, 0, 0, 0, beirut),     // This day starts at 01:00.
			} {
				recCh <- record.Record{int64(i), tm, tm, tm}
			}
			recCh <- record.Record{int64(5), nil, nil, nil}
			close(recCh)
			_, err = w.Wait()
			require.NoError(t, err)

			rows, err := db.QueryContext(th.Context,
				`SELECT date_in_ts, date_in_date, time_in_ts FROM "`+tblName+`" ORDER BY id`)
			require.NoError(t, err)
			defer rows.Close()
			var got [][3]string
			for rows.Next() {
				var vals [3]sql.NullTime
				require.NoError(t, rows.Scan(&vals[0], &vals[1], &vals[2]))
				var row [3]string
				for j, v := range vals {
					if v.Valid {
						row[j] = v.Time.Format(time.DateTime)
					}
				}
				got = append(got, row)
			}
			require.NoError(t, rows.Err())
			require.Equal(t, [][3]string{
				{"2024-07-15 00:00:00", "2024-07-15 00:00:00", "2024-07-14 15:00:00"},
				{"2024-07-15 00:00:00", "2024-07-15 00:00:00", "2024-07-15 04:00:00"},
				{"2024-07-15 00:00:00", "2024-07-15 00:00:00", "2024-07-15 00:00:00"},
				{"2024-07-16 02:34:56", "2024-07-15 00:00:00", "2024-07-16 02:34:56"},
				{"2010-03-28 00:00:00", "2010-03-28 00:00:00", "2010-03-27 22:00:00"},
				{},
			}, got)
		})
	}
}
