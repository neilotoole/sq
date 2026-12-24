package oracle_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestZonelessTimes verifies that DATE and TIMESTAMP values, which have no time
// zone, are read as UTC, keeping their clock time, while the types with a zone
// keep their instant. It also verifies that a value read from Oracle keeps its
// clock time when it's written back. The sakiladb server runs on UTC, so the
// America/New_York case stands in for a server in another zone: go-ora applies
// the SERVER LOCATION zone exactly as it does the zone it detects.
// See: https://github.com/neilotoole/sq/issues/2253
func TestZonelessTimes(t *testing.T) {
	tu.SkipShort(t, true)

	newYork, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	testCases := []struct {
		name  string
		param string
		zone  *time.Location
	}{
		{name: "default", zone: time.UTC},
		{name: "user_zone", param: "SERVER+LOCATION=America/New_York", zone: newYork},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Ora).Clone()
			if tc.param != "" {
				src.Handle += "_" + tc.name
				sep := "?"
				if strings.Contains(src.Location, "?") {
					sep = "&"
				}
				src.Location += sep + tc.param
			}
			db := th.OpenDB(src)

			var date, ts, tstz, tsltz time.Time
			require.NoError(t, db.QueryRowContext(th.Context, `SELECT
  TO_DATE('2024-01-01 22:00:00', 'YYYY-MM-DD HH24:MI:SS'),
  TIMESTAMP '2024-07-01 22:00:00.123456',
  TIMESTAMP '2024-01-01 22:00:00 -05:00',
  CAST(TIMESTAMP '2024-01-01 22:00:00 -05:00' AS TIMESTAMP WITH LOCAL TIME ZONE)
FROM DUAL`).Scan(&date, &ts, &tstz, &tsltz))

			const layout = time.RFC3339Nano
			instant := time.Date(2024, 1, 2, 3, 0, 0, 0, time.UTC)
			require.Equal(t, time.Date(2024, 1, 1, 22, 0, 0, 0, tc.zone).Format(layout), date.Format(layout))
			require.Equal(t, time.Date(2024, 7, 1, 22, 0, 0, 123456000, tc.zone).Format(layout), ts.Format(layout))
			require.True(t, instant.Equal(tstz), "got %s", tstz)
			require.True(t, instant.Equal(tsltz), "got %s", tsltz)

			// Bind the values as an insert into DATE and TIMESTAMP columns would.
			var gotDate, gotTS string
			require.NoError(t, db.QueryRowContext(th.Context, `SELECT
  TO_CHAR(CAST(:1 AS DATE), 'YYYY-MM-DD HH24:MI:SS'),
  TO_CHAR(CAST(:2 AS TIMESTAMP), 'YYYY-MM-DD HH24:MI:SS.FF6')
FROM DUAL`, date, ts).Scan(&gotDate, &gotTS))
			require.Equal(t, "2024-01-01 22:00:00", gotDate)
			require.Equal(t, "2024-07-01 22:00:00.123456", gotTS)
		})
	}
}
