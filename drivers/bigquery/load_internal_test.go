package bigquery

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
)

// newLoadFake returns a fake server that has the table "t", with cols. The test
// fails if any goroutine is left at its end.
func newLoadFake(t *testing.T, cols ...*bq.TableFieldSchema) *fakeBQ {
	t.Helper()
	// This cleanup is the last to run, once the server and the DB are closed.
	existing := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, existing) })

	f := newFakeBQ(t)
	tbl := fakeTable("t", "TABLE")
	tbl.Schema = schemaOf(cols...)
	f.handleTables(tbl)
	return f
}

// newInsert returns a BatchInsert into names, columns of the table "t" of f.
func newInsert(ctx context.Context, t *testing.T, f *fakeBQ, names ...string) (*driver.BatchInsert, error) {
	t.Helper()
	db, _ := openFake(t, f, billedConfig())
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return newTestDriver(nil).NewBatchInsert(ctx, "Insert", conn, conn, testSource(), "t", names)
}

// sendRows sends n rows, as made by newRow, which gets the row's number from 1.
// It returns early, with the insert's error, if the insert ends.
func sendRows(bi *driver.BatchInsert, n int, newRow func(i int) []any) error {
	for i := 1; i <= n; i++ {
		rec := newRow(i)
		if err := bi.Munge(rec); err != nil {
			return err
		}
		select {
		case bi.RecordCh <- rec:
		case err := <-bi.ErrCh:
			return err
		}
	}
	return nil
}

// intRow returns a row for a column of type INT64.
func intRow(i int) []any { return []any{int64(i)} }

// bigRow returns a row for the column "s", of type STRING. It's encoded as a line
// of exactly 1 MiB, so that 16 rows fill the client's buffer.
func bigRow(int) []any { return []any{strings.Repeat("x", 1<<20-len(`{"s":""}`+"\n"))} }

// waitInsert returns the error of bi once it has ended.
func waitInsert(t *testing.T, bi *driver.BatchInsert) error {
	t.Helper()
	var first error
	timeout := time.After(10 * time.Second)
	for {
		select {
		case err, ok := <-bi.ErrCh:
			if !ok {
				return first
			}
			require.NoError(t, first, "expected at most one error")
			first = err
		case <-timeout:
			require.Fail(t, "the insert didn't end")
		}
	}
}

// requireCounts checks what bi reports once it has ended.
func requireCounts(t *testing.T, bi *driver.BatchInsert, written, unconfirmed int) {
	t.Helper()
	require.Equal(t, int64(written), bi.Written(), "written")
	require.Equal(t, int64(written), bi.Acknowledged(), "acknowledged")
	require.Equal(t, int64(unconfirmed), bi.Unconfirmed(), "unconfirmed")
}

// noUploadEnded is for acceptUploads if no upload may be completed.
func noUploadEnded(t *testing.T) func(*fakeReq, *fakeUpload) fakeResp {
	t.Helper()
	return func(*fakeReq, *fakeUpload) fakeResp {
		t.Error("an upload was completed")
		return fakeResp{code: http.StatusInternalServerError}
	}
}

func TestLoad_OneJob(t *testing.T) {
	for _, rows := range []int{3, 100_000} { // In one request, and in chunks.
		t.Run(strconv.Itoa(rows), func(t *testing.T) {
			f := newLoadFake(t, col("id", "INTEGER"), col("pad", "STRING"), col("unused", "STRING"))
			var uploads []*fakeUpload
			f.handle(routeUpload, acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
				uploads = append(uploads, u)
				return respOK(loadJob(u.job.JobReference.JobId, "PENDING"))
			}))
			f.handle(routeGet, func(r *fakeReq) fakeResp {
				if r.N < 3 {
					return respOK(loadJob(r.ID, "RUNNING"))
				}
				return respOK(loadJob(r.ID, "DONE"))
			})

			bi, err := newInsert(t.Context(), t, f, "PAD", "id")
			require.NoError(t, err)
			pad := strings.Repeat("x", 200)
			require.NoError(t, sendRows(bi, rows, func(i int) []any { return []any{pad, int64(i)} }))
			require.Zero(t, bi.Written())
			close(bi.RecordCh)
			require.NoError(t, waitInsert(t, bi))
			requireCounts(t, bi, rows, 0)

			require.Len(t, uploads, 1)
			lines := uploads[0].lines()
			require.Len(t, lines, rows)
			for _, i := range []int{1, rows} {
				require.JSONEq(t, fmt.Sprintf(`{"id":"%d","pad":%q}`, i, pad), lines[i-1])
			}
			job := uploads[0].job
			require.Equal(t, "bill", job.JobReference.ProjectId)
			require.Regexp(t, "^sq_", job.JobReference.JobId)
			require.Equal(t, &bq.JobConfigurationLoad{
				// WRITE_EMPTY would remove the table's primary and foreign keys.
				WriteDisposition:  "WRITE_APPEND",
				CreateDisposition: "CREATE_NEVER",
				SourceFormat:      "NEWLINE_DELIMITED_JSON",
				DestinationTable:  &bq.TableReference{ProjectId: "proj", DatasetId: "ds", TableId: "t"},
			}, job.Configuration.Load)
			require.Equal(t, rows > 3, len(f.requests(routeUpload)) > 1)
		})
	}
}

func TestLoad_NoRows(t *testing.T) {
	f := newLoadFake(t, col("id", "INTEGER"))
	bi, err := newInsert(t.Context(), t, f, "id")
	require.NoError(t, err)
	close(bi.RecordCh)
	require.NoError(t, waitInsert(t, bi))
	requireCounts(t, bi, 0, 0)
	require.Len(t, f.requests(), 2, "expected only datasets.get and tables.get")
}

func TestLoad_BadValue(t *testing.T) {
	const wantErr = "row 3: bigquery: column {c} of type NUMERIC(5,2): value {1.234} doesn't fit NUMERIC(5,2)"
	numeric := col("c", "NUMERIC")
	numeric.Precision, numeric.Scale = 5, 2

	for _, serverErr := range []bool{false, true} {
		t.Run(fmt.Sprintf("server_error=%t", serverErr), func(t *testing.T) {
			f := newLoadFake(t, numeric)
			f.handle(routeUpload, acceptUploads(f, noUploadEnded(t)))
			if serverErr {
				f.handle(routeUpload, func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "accessDenied", "no") })
			}

			bi, err := newInsert(t.Context(), t, f, "c")
			require.NoError(t, err)
			// The source goes on until it sees the error.
			err = sendRows(bi, 1_000_000, func(i int) []any {
				if i == 3 {
					return []any{"1.234"}
				}
				return []any{"1.23"}
			})
			require.EqualError(t, err, wantErr)
			require.NoError(t, waitInsert(t, bi))
			requireCounts(t, bi, 0, 0)
			require.Empty(t, f.requests(routeGet))
		})
	}
}

func TestLoad_JobRejected(t *testing.T) {
	// As BigQuery sends them, with the general errors first.
	const reading = "Error while reading data, error message: "
	const nullErr = reading + "JSON parsing error in row starting at position 11369: " +
		"Only optional fields can be set to NULL. Field: id; Value: NULL"
	general := []*bq.ErrorProto{
		{Reason: "invalid", Message: reading + "JSON table encountered too many errors, " +
			"giving up. Rows: 5; errors: 1. Please look into the errors[] collection for more details."},
		{Reason: "invalid", Message: reading + "JSON processing encountered too many errors, " +
			"giving up. Rows: 5; errors: 1; max bad: 0; error percent: 0"},
	}
	testCases := []struct {
		name  string
		cause []*bq.ErrorProto
		want  string
	}{
		{
			"location",
			[]*bq.ErrorProto{
				{Reason: "invalidQuery", Location: "query", Message: "Invalid NUMERIC value: 0.1234567891 Field: c"},
			},
			"bigquery: Invalid NUMERIC value: 0.1234567891 Field: c",
		},
		{"no_location", []*bq.ErrorProto{{Reason: "invalid", Message: nullErr}}, "bigquery: " + nullErr},
		{"general_only", nil, "bigquery: " + general[0].Message},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("c", "STRING"))
			f.handle(routeUpload, acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
				return respOK(loadJob(u.job.JobReference.JobId, "RUNNING"))
			}))
			f.handle(routeGet, func(r *fakeReq) fakeResp {
				return respOK(loadJob(r.ID, "DONE", append(slices.Clone(general), tc.cause...)...))
			})

			bi, err := newInsert(t.Context(), t, f, "c")
			require.NoError(t, err)
			require.NoError(t, sendRows(bi, 5, func(int) []any { return []any{"x"} }))
			close(bi.RecordCh)
			require.EqualError(t, waitInsert(t, bi), tc.want)
			requireCounts(t, bi, 0, 0)
		})
	}
}

func TestLoad_Cancel(t *testing.T) {
	const rows = 5
	stopped := &bq.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled"}
	notFound := func(*fakeReq) fakeResp { return respErr(http.StatusNotFound, "notFound", "Not found: Job") }

	// In each case, the context is canceled as soon as the upload is complete.
	testCases := []struct {
		name string

		// lost is true if the client doesn't get the response to the upload.
		lost bool

		get fakeHandler

		// givesUp is true if the driver looks for the job's state until the limit.
		givesUp bool

		wantWritten     int
		wantUnconfirmed int
	}{
		{name: "not_found", givesUp: true, lost: true, get: notFound, wantUnconfirmed: rows},
		{
			name: "stopped",
			get:  func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE", stopped)) },
		},
		{
			name: "succeeded", wantWritten: rows,
			get: func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE")) },
		},
		{
			name: "lost_and_stopped", lost: true,
			get: func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE", stopped)) },
		},
		{
			name: "lost_and_succeeded", lost: true, wantWritten: rows,
			get: func(r *fakeReq) fakeResp {
				if r.N < 3 {
					return notFound(r) // It isn't visible yet.
				}
				return respOK(loadJob(r.ID, "DONE"))
			},
		},
		{
			name: "still_running", givesUp: true, wantUnconfirmed: rows,
			get: func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "RUNNING")) },
		},
		{
			name: "unreadable", givesUp: true, wantUnconfirmed: rows,
			get: func(*fakeReq) fakeResp { return respErr(http.StatusServiceUnavailable, "backendError", "later") },
		},
		{
			name: "forbidden", wantUnconfirmed: rows, // That says nothing about the job.
			get: func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "accessDenied", "no") },
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("id", "INTEGER"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.handle(routeUpload, acceptUploads(f, func(r *fakeReq, u *fakeUpload) fakeResp {
				if tc.lost {
					cancel()
					<-r.Ctx.Done()
					return fakeResp{drop: true}
				}
				return respOK(loadJob(u.job.JobReference.JobId, "RUNNING"))
			}))
			f.handle(routeGet, func(r *fakeReq) fakeResp {
				if !tc.lost && r.N == 1 {
					cancel()
					<-r.Ctx.Done()
					return fakeResp{drop: true}
				}
				return tc.get(r)
			})
			if tc.givesUp {
				f.waits.finalState = shortWait
			}

			bi, err := newInsert(ctx, t, f, "id")
			require.NoError(t, err)
			require.NoError(t, sendRows(bi, rows, intRow))
			close(bi.RecordCh)
			err = waitInsert(t, bi)
			requireCounts(t, bi, tc.wantWritten, tc.wantUnconfirmed)
			if tc.wantWritten > 0 {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, context.Canceled)
			}
			if tc.name != "not_found" {
				require.Len(t, f.canceled(), 1)
			}
		})
	}
}

// TestLoad_CancelUpload cancels before the end of the records. The upload never
// ends, so nothing is written, whatever was sent.
func TestLoad_CancelUpload(t *testing.T) {
	const chunkRequest = 2 // The first request starts the upload.
	for _, tc := range []struct {
		name string
		at   int // The number of the request during which the context is canceled.
	}{
		{"at_start", 1},
		{"during_chunk", chunkRequest},
		{"during_later_chunk", chunkRequest + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("s", "STRING"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var canceledAt time.Time
			accept := acceptUploads(f, noUploadEnded(t))
			f.handle(routeUpload, func(r *fakeReq) fakeResp {
				if r.N == tc.at {
					canceledAt = time.Now()
					cancel()
					<-r.Ctx.Done()
					return fakeResp{drop: true}
				}
				return accept(r)
			})

			bi, err := newInsert(ctx, t, f, "s")
			require.NoError(t, err)
			// The source has more rows, as RecordCh is never closed.
			err = sendRows(bi, 1_000_000, bigRow)
			require.ErrorIs(t, err, context.Canceled)
			require.NoError(t, waitInsert(t, bi))
			require.Less(t, time.Since(canceledAt), time.Second)
			requireCounts(t, bi, 0, 0)
			require.Empty(t, f.requests(routeGet, routeCancel))
		})
	}
}

// TestLoad_CancelIdle cancels while the insert waits for the source.
func TestLoad_CancelIdle(t *testing.T) {
	for _, rows := range []int{0, 3} {
		t.Run(strconv.Itoa(rows), func(t *testing.T) {
			f := newLoadFake(t, col("id", "INTEGER"))
			f.handle(routeUpload, acceptUploads(f, noUploadEnded(t)))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			bi, err := newInsert(ctx, t, f, "id")
			require.NoError(t, err)
			require.NoError(t, sendRows(bi, rows, intRow))
			require.Eventually(t, func() bool { return len(bi.RecordCh) == 0 }, time.Second, time.Millisecond)

			start := time.Now()
			cancel()
			require.ErrorIs(t, waitInsert(t, bi), context.Canceled)
			require.Less(t, time.Since(start), time.Second)
			requireCounts(t, bi, 0, 0)
			require.Empty(t, f.requests(routeUpload, routeGet))
		})
	}
}

// TestLoad_UploadFails checks that if the upload fails before the end of the
// records, whoever sends them is released.
func TestLoad_UploadFails(t *testing.T) {
	refused := respErr(http.StatusForbidden, "accessDenied", "Access Denied: Table proj:ds.t")
	const accessErr = "bigquery: Access Denied: Table proj:ds.t"
	testCases := []struct {
		name    string
		at      int // The number of the request that fails.
		resp    fakeResp
		wantErr string
	}{
		{"refused", 1, refused, accessErr},
		{"no_response", 1, fakeResp{drop: true}, "bigquery: request failed: "},
		{"chunk_refused", 2, refused, accessErr},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("s", "STRING"))
			accept := acceptUploads(f, noUploadEnded(t))
			f.handle(routeUpload, func(r *fakeReq) fakeResp {
				if r.N == tc.at {
					return tc.resp
				}
				return accept(r)
			})

			bi, err := newInsert(t.Context(), t, f, "s")
			require.NoError(t, err)
			require.ErrorContains(t, sendRows(bi, 1_000_000, bigRow), tc.wantErr)
			require.NoError(t, waitInsert(t, bi))
			requireCounts(t, bi, 0, 0)
			require.Empty(t, f.requests(routeGet), "the job can't exist")
		})
	}

	t.Run("idle_source", func(t *testing.T) {
		// The upload fails while the source has no row to send. The rows fill the
		// client's buffer, and no more, so the feeder waits for the next one.
		f := newLoadFake(t, col("s", "STRING"))
		f.handle(routeUpload, func(*fakeReq) fakeResp { return refused })
		bi, err := newInsert(t.Context(), t, f, "s")
		require.NoError(t, err)
		require.NoError(t, sendRows(bi, 16, bigRow))
		require.EqualError(t, waitInsert(t, bi), accessErr)
		requireCounts(t, bi, 0, 0)
	})
}

// TestLoad_RateLimit verifies that if BigQuery refuses a load job for now, the rows are sent
// again, each of them once, and in order.
func TestLoad_RateLimit(t *testing.T) {
	const limitMsg = "Exceeded rate limits: too many api requests per user per method"
	limited := respErr(http.StatusForbidden, "rateLimitExceeded", limitMsg)
	jobLimited := &bq.ErrorProto{Reason: "rateLimitExceeded", Message: "too many table update operations"}
	numberedRow := func(i int) []any { // The line is a bit more than 1 MiB.
		return []any{fmt.Sprintf("%05d", i) + strings.Repeat("x", 1<<20)}
	}

	testCases := []struct {
		name string
		rows int
		// refuse returns true for each request of routeUpload that's refused.
		refuse func(r *fakeReq) bool
		// jobsLimited is the number of jobs that start, and then fail.
		jobsLimited int
		wantJobs    int
		wantErr     string
	}{
		{name: "one_request", rows: 3, refuse: func(r *fakeReq) bool { return r.N <= 2 }, wantJobs: 3},
		{name: "chunks", rows: 40, refuse: func(r *fakeReq) bool { return r.N <= 2 }, wantJobs: 3},
		{name: "one_full_chunk", rows: 16, refuse: func(r *fakeReq) bool { return r.N <= 2 }, wantJobs: 3},
		{name: "job", rows: 3, jobsLimited: 2, wantJobs: 3},
		{
			// By then, the start of the upload is no longer kept.
			name: "last_chunk", rows: 40, wantJobs: 1, wantErr: limitMsg,
			refuse: func(r *fakeReq) bool {
				_, total, err := parseContentRange(r.Header.Get("Content-Range"))
				return err == nil && total > 0
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("s", "STRING"))
			jobIDs := map[string]bool{}
			var uploads []*fakeUpload
			accept := acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
				uploads = append(uploads, u)
				return respOK(loadJob(u.job.JobReference.JobId, "RUNNING"))
			})
			f.handle(routeUpload, func(r *fakeReq) fakeResp {
				if r.Header.Get("Content-Range") == "" {
					jobIDs[uploadedID(t, r)] = true
				}
				if tc.refuse != nil && tc.refuse(r) {
					return limited
				}
				return accept(r)
			})
			f.handle(routeGet, func(r *fakeReq) fakeResp {
				switch {
				case len(uploads) == 0 || uploads[len(uploads)-1].job.JobReference.JobId != r.ID:
					return respErr(http.StatusNotFound, "notFound", "Not found: Job")
				case len(uploads) <= tc.jobsLimited:
					return respOK(loadJob(r.ID, "DONE", jobLimited))
				default:
					return respOK(loadJob(r.ID, "DONE"))
				}
			})

			bi, err := newInsert(t.Context(), t, f, "s")
			require.NoError(t, err)
			newRow := numberedRow
			if tc.name == "one_full_chunk" {
				newRow = bigRow
			}
			require.NoError(t, sendRows(bi, tc.rows, newRow))
			close(bi.RecordCh)
			err = waitInsert(t, bi)
			require.Len(t, jobIDs, tc.wantJobs)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				requireCounts(t, bi, 0, 0)
				return
			}
			require.NoError(t, err)
			requireCounts(t, bi, tc.rows, 0)
			lines := uploads[len(uploads)-1].lines()
			require.Len(t, lines, tc.rows)
			for i, line := range lines {
				want := fmt.Sprintf(`{"s":%q}`, newRow(i + 1)[0])
				require.True(t, want == line, "line %d is wrong", i+1) //nolint:testifylint // The diff would be huge.
			}
		})
	}

	t.Run("source_still_sending", func(t *testing.T) {
		// The job is refused while the source has rows left, but none that's ready.
		f := newLoadFake(t, col("s", "STRING"))
		var got *fakeUpload
		accept := acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
			got = u
			return respOK(loadJob(u.job.JobReference.JobId, "DONE"))
		})
		accepted := make(chan struct{})
		f.handle(routeUpload, func(r *fakeReq) fakeResp {
			if r.N <= 2 {
				return limited
			}
			if r.N == 3 {
				close(accepted)
			}
			return accept(r)
		})
		f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE")) })
		bi, err := newInsert(t.Context(), t, f, "s")
		require.NoError(t, err)
		require.NoError(t, sendRows(bi, 17, numberedRow))
		<-accepted
		require.NoError(t, sendRows(bi, 3, numberedRow))
		close(bi.RecordCh)
		require.NoError(t, waitInsert(t, bi))
		requireCounts(t, bi, 20, 0)
		require.Len(t, got.lines(), 20)
	})

	t.Run("gives_up", func(t *testing.T) {
		f := newLoadFake(t, col("id", "INTEGER"))
		f.waits.rateLimit = shortWait
		f.handle(routeUpload, func(*fakeReq) fakeResp { return limited })
		f.handle(routeGet, func(*fakeReq) fakeResp { return respErr(http.StatusNotFound, "notFound", "no") })
		bi, err := newInsert(t.Context(), t, f, "id")
		require.NoError(t, err)
		require.NoError(t, sendRows(bi, 3, intRow))
		close(bi.RecordCh)
		require.EqualError(t, waitInsert(t, bi), "bigquery: "+limitMsg)
		requireCounts(t, bi, 0, 0)
		require.Greater(t, len(f.requests(routeUpload)), 1)
	})

	t.Run("quota", func(t *testing.T) {
		// It lasts for the rest of the day.
		f := newLoadFake(t, col("id", "INTEGER"))
		f.handle(routeUpload, func(*fakeReq) fakeResp {
			return respErr(http.StatusForbidden, "quotaExceeded", "too many jobs today")
		})
		f.handle(routeGet, func(*fakeReq) fakeResp { return respErr(http.StatusNotFound, "notFound", "no") })
		bi, err := newInsert(t.Context(), t, f, "id")
		require.NoError(t, err)
		require.NoError(t, sendRows(bi, 3, intRow))
		close(bi.RecordCh)
		require.ErrorContains(t, waitInsert(t, bi), "too many jobs today")
		require.Len(t, f.requests(routeUpload), 1)
	})

	t.Run("canceled", func(t *testing.T) {
		f := newLoadFake(t, col("id", "INTEGER"))
		f.waits.pause, f.waits.maxPause = time.Minute, time.Minute
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f.handle(routeUpload, func(*fakeReq) fakeResp { return limited })
		f.handle(routeGet, func(*fakeReq) fakeResp {
			time.AfterFunc(30*time.Millisecond, cancel)
			return respErr(http.StatusNotFound, "notFound", "no")
		})
		bi, err := newInsert(ctx, t, f, "id")
		require.NoError(t, err)
		require.NoError(t, sendRows(bi, 3, intRow))
		close(bi.RecordCh)
		err = waitInsert(t, bi)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, errz.Has[*driver.CanceledWriteError](err))
		requireCounts(t, bi, 0, 0)
	})
}

// uploadedID returns the job ID in r, the first or only request of an upload.
func uploadedID(t *testing.T, r *fakeReq) string {
	t.Helper()
	if r.Query.Get("uploadType") == "multipart" {
		u, err := parseUpload(r)
		require.NoError(t, err)
		return u.job.JobReference.JobId
	}
	return insertedID(t, r)
}

// TestLoad_SubmitFails checks what's reported if the request that ends the
// upload fails.
func TestLoad_SubmitFails(t *testing.T) {
	const rows = 5
	notFound := func(*fakeReq) fakeResp { return respErr(http.StatusNotFound, "notFound", "Not found: Job") }
	testCases := []struct {
		name            string
		resp            fakeResp
		get             fakeHandler
		wantErr         string
		wantWritten     int
		wantUnconfirmed int
	}{
		{
			name: "refused", resp: respErr(http.StatusBadRequest, "invalid", "refused"), get: notFound,
			wantErr: "bigquery: refused",
		},
		{
			// The job may still be about to appear.
			name: "server_error", resp: respErr(http.StatusServiceUnavailable, "backendError", "later"), get: notFound,
			wantErr: "bigquery: later", wantUnconfirmed: rows,
		},
		{
			name: "started_even_so", resp: respErr(http.StatusServiceUnavailable, "backendError", "later"),
			get:         func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE")) },
			wantWritten: rows,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("id", "INTEGER"))
			f.handle(routeUpload, acceptUploads(f, func(*fakeReq, *fakeUpload) fakeResp { return tc.resp }))
			f.handle(routeGet, tc.get)
			if tc.wantUnconfirmed > 0 {
				f.waits.finalState = shortWait
			}
			bi, err := newInsert(t.Context(), t, f, "id")
			require.NoError(t, err)
			require.NoError(t, sendRows(bi, rows, intRow))
			close(bi.RecordCh)
			err = waitInsert(t, bi)
			requireCounts(t, bi, tc.wantWritten, tc.wantUnconfirmed)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tc.wantErr)
		})
	}
}

// TestLoad_ChunkRetried checks that the client can send a chunk again without
// writing its rows twice. The server fails once it has the chunk's bytes.
func TestLoad_ChunkRetried(t *testing.T) {
	const rows = 40 // 16 MiB, 16 MiB and 8 MiB.
	for _, tc := range []struct {
		name string
		last bool // The last chunk fails, which has started the job, or else an earlier one.
	}{
		{"earlier", false},
		{"last", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("s", "STRING"))
			unavailable := respErr(http.StatusServiceUnavailable, "backendError", "later")
			var submitted []string
			var data []byte
			accept := acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
				id := u.job.JobReference.JobId
				submitted, data = append(submitted, id), u.data
				if tc.last && len(submitted) == 1 {
					return unavailable
				}
				return respOK(loadJob(id, "RUNNING"))
			})
			f.handle(routeUpload, func(r *fakeReq) fakeResp {
				resp := accept(r)
				if !tc.last && r.N == 3 { // The second chunk.
					return unavailable
				}
				return resp
			})
			f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE")) })

			bi, err := newInsert(t.Context(), t, f, "s")
			require.NoError(t, err)
			require.NoError(t, sendRows(bi, rows, bigRow))
			close(bi.RecordCh)
			require.NoError(t, waitInsert(t, bi))
			requireCounts(t, bi, rows, 0)

			require.Len(t, f.requests(routeUpload), 5, "the start, three chunks and a retry")
			require.Len(t, data, rows<<20)
			require.Len(t, slices.Compact(submitted), 1, "a retry must be of the same job")
		})
	}
}

// TestLoad_ConnectionDropped checks what's reported if the connection drops once
// the server has a chunk's bytes. The client doesn't send the chunk again. If
// it's the last one, the server has started the job.
func TestLoad_ConnectionDropped(t *testing.T) {
	const rows = 40 // 16 MiB, 16 MiB and 8 MiB.
	for _, tc := range []struct {
		name        string
		at          int // The number of the request whose connection drops.
		wantErr     string
		wantWritten int
	}{
		{"second_chunk", 3, "bigquery: request failed: ", 0},
		{"last_chunk", 4, "", rows},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoadFake(t, col("s", "STRING"))
			// Atomic, because the dropped request has no response that would order the
			// server's write before the test's read.
			var started atomic.Bool
			accept := acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
				started.Store(true)
				return respOK(loadJob(u.job.JobReference.JobId, "RUNNING"))
			})
			f.handle(routeUpload, func(r *fakeReq) fakeResp {
				resp := accept(r)
				resp.drop = r.N == tc.at
				return resp
			})
			f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(loadJob(r.ID, "DONE")) })

			bi, err := newInsert(t.Context(), t, f, "s")
			require.NoError(t, err)
			if err = sendRows(bi, rows, bigRow); err == nil {
				close(bi.RecordCh)
				err = waitInsert(t, bi)
			}
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
			requireCounts(t, bi, tc.wantWritten, 0)
			require.Equal(t, tc.wantWritten > 0, started.Load(), "the report must agree with the server")
		})
	}
}

// TestLoad_CancelAtEnd cancels right after the end of the records, when the
// upload may or may not be complete. Whatever the timing, the report must agree
// with what the server accepted.
func TestLoad_CancelAtEnd(t *testing.T) {
	const rows = 5
	outcomes := map[string]int{}
	for i := range 30 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			var (
				mu       sync.Mutex
				accepted bool
			)
			f := newLoadFake(t, col("id", "INTEGER"))
			f.handle(routeUpload, acceptUploads(f, func(_ *fakeReq, u *fakeUpload) fakeResp {
				mu.Lock()
				defer mu.Unlock()
				accepted = true
				return respOK(loadJob(u.job.JobReference.JobId, "RUNNING"))
			}))
			f.handle(routeGet, func(r *fakeReq) fakeResp {
				mu.Lock()
				defer mu.Unlock()
				if !accepted {
					return respErr(http.StatusNotFound, "notFound", "Not found: Job")
				}
				return respOK(loadJob(r.ID, "DONE"))
			})
			f.waits.finalState = shortWait // If the upload is cut off, the driver looks for the job until the limit.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			bi, err := newInsert(ctx, t, f, "id")
			require.NoError(t, err)
			require.NoError(t, sendRows(bi, rows, intRow))

			close(bi.RecordCh)
			for start := time.Now(); time.Since(start) < time.Duration(i)*100*time.Microsecond; {
				runtime.Gosched() // A sleep would be too long.
			}
			cancel()
			err = waitInsert(t, bi)
			f.srv.Close() // Waits for any request that's in progress.

			mu.Lock()
			wasAccepted := accepted
			mu.Unlock()
			switch {
			case bi.Written() > 0:
				outcomes["written"]++
				require.NoError(t, err)
				require.True(t, wasAccepted)
				requireCounts(t, bi, rows, 0)
			case bi.Unconfirmed() > 0:
				outcomes["unconfirmed"]++
				require.ErrorIs(t, err, context.Canceled)
				requireCounts(t, bi, 0, rows)
			default:
				outcomes["nothing"]++
				require.ErrorIs(t, err, context.Canceled)
				require.False(t, wasAccepted, "the server accepted the upload")
				requireCounts(t, bi, 0, 0)
			}
		})
	}
	t.Logf("outcomes: %v", outcomes)
}

func TestLoad_RangeTable(t *testing.T) {
	f := newLoadFake(t, col("id", "INTEGER"), rangeCol("r", "DATE"))
	_, err := newInsert(t.Context(), t, f, "id") // Even though r isn't written.
	var fe *driver.FeatureUnavailableError
	require.ErrorAs(t, err, &fe)
	require.ErrorContains(t, err, "{r}")
	require.Empty(t, f.requests(routeUpload))
}

func TestLoad_BadDest(t *testing.T) {
	f := newLoadFake(t, col("id", "INTEGER"))
	_, err := newInsert(t.Context(), t, f, "id", "nope")
	require.EqualError(t, err, "bigquery: no column matches {nope}")

	f.handleTables()
	_, err = newInsert(t.Context(), t, f, "id")
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	require.Empty(t, f.requests(routeUpload))
}

func TestMungeFunc(t *testing.T) {
	cols := []*bigquery.FieldSchema{
		{Name: "i", Type: bigquery.IntegerFieldType, Required: true},
		{Name: "d", Type: bigquery.DateFieldType},
		{Name: "s", Type: bigquery.StringFieldType, MaxLength: 10},
		{Name: "b", Type: bigquery.BytesFieldType},
		{Name: "j", Type: bigquery.JSONFieldType},
		{Name: "g", Type: bigquery.GeographyFieldType},
		{Name: "a", Type: bigquery.StringFieldType, Repeated: true},
	}
	munge := mungeFunc("t", recordMetaOf(t.Context(), cols))

	rec := make(record.Record, len(cols))
	require.NoError(t, munge(rec))
	require.Equal(t, make(record.Record, len(cols)), rec, "nil stays nil, even in a NOT NULL column")

	rec = slices.Repeat(record.Record{""}, len(cols))
	require.NoError(t, munge(rec))
	require.Equal(t, record.Record{nil, nil, "", "", nil, nil, nil}, rec)

	rec = record.Record{int64(0), "2024-01-01", "x", []byte{}, "{}", "POINT(1 2)", "[]"}
	want := slices.Clone(rec)
	require.NoError(t, munge(rec))
	require.Equal(t, want, rec)

	require.EqualError(t, munge(record.Record{int64(1)}),
		"insert record has 1 vals but dest table t has 7 cols (i, d, s, b, j, g, a)")
}
