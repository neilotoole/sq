package bigquery

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/driver"
)

// panicTransport is an http.RoundTripper that panics once it has the response to
// a request for route.
type panicTransport struct {
	route string
}

func (rt panicTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	route, _ := routeOf(r)
	resp, err := http.DefaultTransport.RoundTrip(r)
	if route == rt.route {
		if err == nil {
			_ = resp.Body.Close()
		}
		panic("bug")
	}
	return resp, err
}

// panicBar is a progress.Bar whose Incr panics on call number at.
type panicBar struct {
	progress.Bar
	n, at int
}

func (b *panicBar) Incr(int) {
	if b.n++; b.n == b.at {
		panic("bug")
	}
}

// TestLoad_ClientPanics verifies that a panic in Google's client is reported as an
// error, and that the rows are unconfirmed if they were all uploaded.
func TestLoad_ClientPanics(t *testing.T) {
	const rows = 5
	for _, route := range []string{routeUpload, routeGet} {
		t.Run(route, func(t *testing.T) {
			t.Cleanup(http.DefaultTransport.(*http.Transport).CloseIdleConnections)
			f := newLoadFake(t, col("id", "INTEGER"))
			f.handle(routeUpload, acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
				return respOK(loadJob(u.job.JobReference.JobId, "RUNNING"))
			}))
			// If the driver looked for the job after the panic, it would find it.
			f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE")) })

			c := newConnector(billedConfig(), option.WithEndpoint(f.srv.URL),
				option.WithHTTPClient(&http.Client{Transport: panicTransport{route: route}}))
			c.waits = f.waits
			db := sql.OpenDB(c)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			conn, err := db.Conn(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })

			bi, err := newTestDriver(nil).NewBatchInsert(t.Context(), "Insert", conn, conn, testSource(), "t",
				[]string{"id"})
			require.NoError(t, err)
			require.NoError(t, sendRows(bi, rows, intRow))
			close(bi.RecordCh)
			err = waitInsert(t, bi)
			require.ErrorContains(t, err, "panic: bug")
			require.True(t, errz.Has[*errz.PanicError](err))
			requireCounts(t, bi, 0, rows)
		})
	}
}

// TestLoad_FeederPanics verifies that if the goroutine that uploads the rows
// panics, the upload doesn't end, so BigQuery loads none of them.
func TestLoad_FeederPanics(t *testing.T) {
	f := newLoadFake(t, col("id", "INTEGER"))
	f.handle(routeUpload, acceptUploads(f, noUploadEnded(t)))
	_, c := openFake(t, f, billedConfig())
	ld := newTestLoader(t.Context(), t, c)
	ld.pbar = &panicBar{Bar: ld.pbar, at: 3}

	recCh := make(chan []any, 5)
	for i := range 5 {
		recCh <- intRow(i)
	}
	close(recCh)
	_, err := ld.run(t.Context(), recCh)
	require.ErrorContains(t, err, "upload rows: panic: bug")
	require.True(t, errz.Has[*errz.PanicError](err))
	require.Equal(t, driver.ExecErrLocal, classifyExecErr(err, true))
}

// TestLoad_SubmitPanics verifies that if the client panics before it reads the
// rows, the goroutine that uploads them stops, even if there are more to come.
func TestLoad_SubmitPanics(t *testing.T) {
	f := newLoadFake(t, col("id", "INTEGER")) // Checks that no goroutine is left.
	_, c := openFake(t, f, billedConfig())
	ld := newTestLoader(t.Context(), t, c)
	ld.tbl = nil

	recCh := make(chan []any, 1)
	recCh <- intRow(1)
	_, err := ld.run(t.Context(), recCh)
	require.ErrorContains(t, err, "submit load job: panic: ")
	require.Equal(t, driver.ExecErrLocal, classifyExecErr(err, true))
}

// newTestLoader returns a loader for the column "id" of the table "t".
func newTestLoader(ctx context.Context, t *testing.T, c *connector) *loader {
	t.Helper()
	db := sql.OpenDB(c)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	var ld *loader
	require.NoError(t, withConnector(ctx, db, func(c *connector) (err error) {
		ld, err = newLoader(ctx, c, "t", []string{"id"})
		return err
	}))
	ld.pbar = progress.FromContext(ctx).NewUnitCounter("Insert", "rec")
	return ld
}
