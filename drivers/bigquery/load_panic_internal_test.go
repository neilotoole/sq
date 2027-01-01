package bigquery

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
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
	ld := newTestLoader(t.Context(), t, c, "id")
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

// TestLoad_FeederPanicsAfterJobStarts is like TestLoad_FeederPanics, but BigQuery
// starts the job before it has the whole upload, which it shouldn't do. The insert
// must not succeed: only some of the rows were uploaded.
func TestLoad_FeederPanicsAfterJobStarts(t *testing.T) {
	f := newLoadFake(t, col("s", "STRING"))
	var jobID string
	f.handle(routeUpload, func(r *fakeReq) fakeResp {
		if r.Header.Get("Content-Range") == "" { // The first request has only the job.
			job := &bq.Job{}
			if err := json.Unmarshal(r.Body, job); err != nil {
				return fakeResp{code: http.StatusBadRequest}
			}
			jobID = job.JobReference.JobId
			return fakeResp{header: http.Header{"Location": {f.srv.URL + "/upload/projects/proj/jobs?upload_id=u"}}}
		}
		return respOK(loadJob(jobID, "DONE"))
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE")) })
	_, c := openFake(t, f, billedConfig())
	ld := newTestLoader(t.Context(), t, c, "s")
	ld.pbar = &panicBar{Bar: ld.pbar, at: 1}

	// The first row exactly fills a chunk, so the client sends the chunk without
	// waiting for more, and the feeder panics once it has written the row.
	line, err := ld.enc.append(nil, []any{""})
	require.NoError(t, err)
	recCh := make(chan []any, 2)
	recCh <- []any{strings.Repeat("x", googleapi.DefaultUploadChunkSize-len(line))}
	recCh <- []any{"b"}
	close(recCh)
	rows, err := ld.run(t.Context(), recCh)
	require.ErrorContains(t, err, "upload rows: panic: bug")
	require.True(t, errz.Has[*errz.PanicError](err))
	require.Equal(t, driver.ExecErrUnconfirmed, classifyExecErr(err, true))
	require.EqualValues(t, 1, rows)
}

// TestLoad_SubmitPanics verifies that if the client panics before it has read all
// the rows, the goroutine that uploads them stops, even if there are more to come.
func TestLoad_SubmitPanics(t *testing.T) {
	t.Cleanup(http.DefaultTransport.(*http.Transport).CloseIdleConnections)
	f := newLoadFake(t, col("s", "STRING")) // Checks that no goroutine is left.
	f.handle(routeUpload, func(*fakeReq) fakeResp { return fakeResp{} })
	c := newConnector(billedConfig(), option.WithEndpoint(f.srv.URL),
		option.WithHTTPClient(&http.Client{Transport: panicTransport{route: routeUpload}}))
	c.waits = f.waits
	ld := newTestLoader(t.Context(), t, c, "s")

	// The row is more than the client reads before its first request.
	recCh := make(chan []any, 1)
	recCh <- []any{strings.Repeat("x", googleapi.DefaultUploadChunkSize)}
	_, err := ld.run(t.Context(), recCh)
	require.ErrorContains(t, err, "submit load job: panic: bug")
	require.Equal(t, driver.ExecErrLocal, classifyExecErr(err, true))
}

// newTestLoader returns a loader for column col of the table "t".
func newTestLoader(ctx context.Context, t *testing.T, c *connector, col string) *loader {
	t.Helper()
	db := sql.OpenDB(c)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	var ld *loader
	require.NoError(t, withConnector(ctx, db, func(c *connector) (err error) {
		ld, err = newLoader(ctx, c, "t", []string{col})
		return err
	}))
	ld.pbar = progress.FromContext(ctx).NewUnitCounter("Insert", "rec")
	return ld
}
