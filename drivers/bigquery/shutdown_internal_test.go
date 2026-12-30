package bigquery

import (
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TestShutdown_WriteOutcome verifies that a canceled statement asks for time to find
// out what became of it, and that its error says so if that isn't known.
func TestShutdown_WriteOutcome(t *testing.T) {
	stopped := &bq.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled"}
	forbidden := func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "x", "no") }

	testCases := []struct {
		name string
		sql  string

		// final is the job's state after it's canceled. If nil, it can't be read.
		final *bq.Job

		wantAffected int64
		wantErr      bool
		wantUnknown  bool
	}{
		{
			name: "saved", sql: "INSERT INTO a VALUES (1)", final: queryJob("", "DONE", 3, nil),
			wantAffected: 3,
		},
		{
			name: "not_saved", sql: "INSERT INTO a VALUES (1)",
			final:   withType(queryJob("", "DONE", 0, stopped), "INSERT"),
			wantErr: true,
		},
		{name: "unknown", sql: "INSERT INTO a VALUES (1)", wantErr: true, wantUnknown: true},
		{
			// It can have dropped some of the tables.
			name: "stopped_partway", sql: "DROP SCHEMA a CASCADE",
			final:   withType(queryJob("", "DONE", 0, stopped), "DROP_SCHEMA"),
			wantErr: true, wantUnknown: true,
		},
		{
			name: "failed_partway", sql: "DROP SCHEMA a CASCADE",
			final: withType(queryJob("", "DONE", 0, &bq.ErrorProto{Reason: "x", Message: "failed"}),
				"DROP_SCHEMA"),
			wantErr: true, wantUnknown: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f, grace, grip := openShutdown(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			shown := make(chan string, 1)
			grace.SetNotify(func(msg string) { shown <- msg })

			f.handle(routeInsert, func(r *fakeReq) fakeResp {
				return respOK(queryJob(insertedID(t, r), "RUNNING", 0, nil))
			})
			f.handle(routeGet, func(r *fakeReq) fakeResp {
				if ctx.Err() == nil {
					cancel()
					go func() { _ = grace.Wait(nil) }() // As main does.
					<-r.Ctx.Done()
					return fakeResp{drop: true}
				}
				if tc.final == nil {
					return forbidden(r)
				}
				tc.final.JobReference = jobRef(r.ID)
				return respOK(tc.final)
			})
			f.handle(routeCancel, func(*fakeReq) fakeResp {
				// The message is shown only while the driver asks for time.
				require.Equal(t, msgConfirmWrite, <-shown)
				return respOK(&bq.JobCancelResponse{})
			})

			affected, err := libsq.ExecSQL(ctx, grip, nil, tc.sql)
			require.Equal(t, tc.wantAffected, affected)
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, context.Canceled)
			requireUnknown(t, tc.wantUnknown, err)
		})
	}
}

// TestShutdown_Query verifies that a canceled query asks for time to cancel its job,
// and that its error says so if it may have changed something.
func TestShutdown_Query(t *testing.T) {
	for sql, wantUnknown := range map[string]bool{
		"SELECT 1":                          false,
		"CALL ds.p()":                       true,
		"BEGIN INSERT INTO a SELECT 1; END": true,
	} {
		t.Run(sql, func(t *testing.T) {
			f, grace, grip := openShutdown(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			shown := make(chan string, 1)
			grace.SetNotify(func(msg string) { shown <- msg })

			f.handle(routeQuery, func(r *fakeReq) fakeResp {
				cancel()
				go func() { _ = grace.Wait(nil) }()
				<-r.Ctx.Done()
				return fakeResp{drop: true}
			})
			f.handle(routeList, func(*fakeReq) fakeResp {
				require.Equal(t, msgCancelQuery, <-shown)
				return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{listed("mine", "RUNNING", queryLabelOf(t, f))}})
			})

			err := libsq.QuerySQL(ctx, grip, nil, nil, nil, sql)
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, []string{"mine"}, f.canceled())
			requireUnknown(t, wantUnknown, err)
		})
	}
}

// TestShutdown_CancelWhileReading verifies that a query that may have changed something
// says so if it's canceled while its rows are being read.
func TestShutdown_CancelWhileReading(t *testing.T) {
	schema := schemaOf(col("a", "INTEGER"))
	querySQL := func(ctx context.Context, grip driver.Grip, sql string) error {
		return libsq.QuerySQL(ctx, grip, nil, &discardWriter{}, nil, sql)
	}
	queryResults := func(ctx context.Context, grip driver.Grip, sql string) error {
		_, err := libsq.QueryResults(ctx, grip, sql, func(int) (libsq.RecordWriter, error) {
			return &discardWriter{}, nil
		})
		return err
	}
	for _, tc := range []struct {
		name        string
		query       func(ctx context.Context, grip driver.Grip, sql string) error
		sql         string
		wantUnknown bool
	}{
		{"query_select", querySQL, "SELECT a FROM b", false},
		{"query_call", querySQL, "CALL ds.p()", true},
		{"results_select", queryResults, "SELECT a FROM b", false},
		{"results_call", queryResults, "CALL ds.p()", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, grip := openShutdown(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("mine", schema, "page2", rawRowOf("1")) })
			f.handle(routeResults, func(r *fakeReq) fakeResp {
				cancel()
				<-r.Ctx.Done()
				return fakeResp{drop: true}
			})

			err := tc.query(ctx, grip, tc.sql)
			require.ErrorIs(t, err, context.Canceled)
			requireUnknown(t, tc.wantUnknown, err)
		})
	}
}

// TestShutdown_Limits verifies that the driver gives up in time to report that it
// doesn't know the outcome.
func TestShutdown_Limits(t *testing.T) {
	const spare = 2 * time.Second
	require.LessOrEqual(t, defaultWaits.afterCancel, shutdown.HoldLimit-spare)
	require.LessOrEqual(t, defaultWaits.findQuery, shutdown.HoldLimit-spare)
}

func TestMayWrite(t *testing.T) {
	for sql, want := range map[string]bool{
		"":                   false,
		"SELECT 1":           false,
		"select 'x; INSERT'": false,
		"-- INSERT\nWITH a AS (SELECT 1) SELECT * FROM a;": false,
		"(SELECT 1)":                       false,
		"FROM a |> SELECT b":               false,
		"SELECT 1; SELECT 2;":              false,
		"DECLARE x INT64; SELECT x":        false,
		"SELECT 1; INSERT INTO a SELECT 1": true,
		"CALL p()":                         true,
		"BEGIN SELECT 1; END":              true,
		"EXECUTE IMMEDIATE 'x'":            true,
		"a: LOOP SELECT 1; END LOOP":       true,
		"INSERT INTO a SELECT 1":           true,
	} {
		require.Equal(t, want, mayWrite(sql), sql)
	}
}

// discardWriter is a libsq.RecordWriter that ignores its records.
type discardWriter struct{ done chan struct{} }

// Open implements libsq.RecordWriter.
func (w *discardWriter) Open(context.Context, context.CancelFunc, record.Meta) (chan<- record.Record, <-chan error,
	error,
) {
	recCh := make(chan record.Record)
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		for range recCh {
			continue
		}
	}()
	return recCh, make(chan error), nil
}

// Wait implements libsq.RecordWriter.
func (w *discardWriter) Wait() (int64, error) {
	<-w.done
	return 0, nil
}

// requireUnknown checks whether err says that the outcome of the write isn't known.
func requireUnknown(t *testing.T, want bool, err error) {
	t.Helper()
	var cwe *driver.CanceledWriteError
	if want {
		require.ErrorAs(t, err, &cwe)
		return
	}
	require.NotErrorAs(t, err, &cwe)
}

// openShutdown returns a source of the fake that it returns, opened with the driver's
// own limits. The grace is that of the driver.
func openShutdown(t *testing.T) (*fakeBQ, *shutdown.Grace, driver.Grip) {
	t.Helper()
	f, grace := newFakeBQ(t), shutdown.New()
	d := &driveri{log: slog.New(slog.DiscardHandler), clientOpts: f.clientOpts(), shutdown: grace}
	src := &source.Source{Handle: "@bq", Location: location.Parse(Type, "bigquery://proj/ds")}
	grip, err := d.Open(t.Context(), src, driver.ModeReadWrite)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })
	return f, grace, grip
}
