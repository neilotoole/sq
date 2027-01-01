package oracle_test

import (
	"database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestZonelessTimes verifies that DATE and TIMESTAMP values, which have no time
// zone, are read as UTC, keeping their clock time, while the types with a zone
// keep their instant. It also verifies that a value read from Oracle keeps its
// clock time when it's written back.
// See: https://github.com/neilotoole/sq/issues/2253
func TestZonelessTimes(t *testing.T) {
	tu.SkipShort(t, true)

	if zone := os.Getenv("SQ_TEST_ORACLE_SERVER_TZ"); zone != "" {
		th := testh.New(t)
		db := th.OpenDB(th.Source(sakila.Ora))
		var serverOffset, expectedOffset string
		require.NoError(t, db.QueryRowContext(th.Context, `SELECT
  TO_CHAR(SYSTIMESTAMP, 'TZH:TZM'),
  TO_CHAR(SYSTIMESTAMP AT TIME ZONE :1, 'TZH:TZM')
FROM DUAL`, zone).Scan(&serverOffset, &expectedOffset))
		require.Equal(t, expectedOffset, serverOffset, "SYSTIMESTAMP offset for %s", zone)
	}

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
				if strings.Contains(src.Location.Reveal(), "?") {
					sep = "&"
				}
				src.Location = src.Location.WithText(src.Location.Reveal() + sep + tc.param)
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

// TestOpen_DoesNotQueryServerZone verifies that go-ora doesn't look up the
// server's time zone when sq opens a source. If it did, it would apply that zone
// to DATE and TIMESTAMP values. The test reads go-ora's trace of its queries.
// See: https://github.com/neilotoole/sq/issues/2253
func TestOpen_DoesNotQueryServerZone(t *testing.T) {
	tu.SkipShort(t, true)

	const zoneQuery = "SELECT SYSTIMESTAMP FROM DUAL"

	testCases := []struct {
		name string
		// direct opens the location with go-ora instead of sq's driver.
		direct    bool
		wantQuery bool
	}{
		{name: "sq"},
		// go-ora asks the server if SERVER LOCATION isn't set. This case verifies
		// that the trace shows the query.
		{name: "go_ora", direct: true, wantQuery: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Ora).Clone()
			src.Handle += "_" + tc.name
			traceFile := filepath.Join(tu.TempDir(t), "trace.log")

			u, err := url.Parse(src.Location.Reveal())
			require.NoError(t, err)
			q := u.Query()
			q.Set("TRACE FILE", traceFile)
			u.RawQuery = q.Encode()
			src.Location = src.Location.WithText(u.String())

			var db *sql.DB
			var closer io.Closer
			if tc.direct {
				db, err = sql.Open("oracle", src.Location.Reveal())
				require.NoError(t, err)
				closer = db
			} else {
				grip, openErr := th.DriverFor(src).Open(th.Context, src, driver.ModeReadOnly)
				require.NoError(t, openErr)
				closer = grip
				db, err = grip.DB(th.Context)
			}
			if err == nil {
				var got int
				err = db.QueryRowContext(th.Context, "SELECT 2253 FROM DUAL").Scan(&got)
			}
			// Close before reading the trace, and before the temp dir is removed,
			// which fails on Windows while the file is open.
			require.NoError(t, closer.Close())
			require.NoError(t, err)

			trace, err := os.ReadFile(traceFile)
			require.NoError(t, err)
			require.Contains(t, string(trace), "SELECT 2253 FROM DUAL")
			require.Equal(t, tc.wantQuery, strings.Contains(string(trace), zoneQuery))
		})
	}
}
