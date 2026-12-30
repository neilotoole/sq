package bigquery

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/google/uuid"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver"
)

// atomicStatements are the types of the single statements that, if they fail,
// change nothing. SCRIPT and CALL aren't here, since they run other statements,
// nor are DROP_SCHEMA and UNDROP_SCHEMA, which can affect many tables. If a
// statement's type is known but isn't here, a failure may leave changes behind.
var atomicStatements = []string{
	"INSERT", "UPDATE", "DELETE", "MERGE", "TRUNCATE_TABLE",

	"CREATE_TABLE", "CREATE_TABLE_AS_SELECT", "CREATE_EXTERNAL_TABLE", "CREATE_SNAPSHOT_TABLE",
	"CREATE_VIEW", "CREATE_MATERIALIZED_VIEW", "CREATE_SCHEMA", "CREATE_MODEL",
	"CREATE_FUNCTION", "CREATE_TABLE_FUNCTION", "CREATE_PROCEDURE",
	"CREATE_SEARCH_INDEX", "CREATE_VECTOR_INDEX", "CREATE_ROW_ACCESS_POLICY",

	"ALTER_TABLE", "ALTER_VIEW", "ALTER_MATERIALIZED_VIEW", "ALTER_SCHEMA", "ALTER_MODEL",

	"DROP_TABLE", "DROP_EXTERNAL_TABLE", "DROP_SNAPSHOT_TABLE",
	"DROP_VIEW", "DROP_MATERIALIZED_VIEW", "DROP_MODEL",
	"DROP_FUNCTION", "DROP_TABLE_FUNCTION", "DROP_PROCEDURE",
	"DROP_SEARCH_INDEX", "DROP_VECTOR_INDEX",
}

// newJobID returns a unique job ID.
func newJobID() string { return "sq_" + uuid.NewString() }

// runJob starts a job, waits for it, and returns its final status. The start
// func must submit the job with jobID, which must be unique, so that the job
// can be found if the response is lost. It must do so with the context that
// it's given, which counts the attempts.
//
// Any error is an outcomeError, whose class says whether the job wrote
// anything. The class is ExecErrRejected, meaning that nothing was written,
// only if the job itself finished with an error, and was a load, a copy, a
// single atomic statement or a query that never ran, or if the only attempt to
// submit it was refused and the job doesn't exist. It's ExecErrLocal if nothing
// was submitted. If start knows better, it can return an outcomeError of its
// own. The returned status is nil if the job's final state isn't known.
//
// If ctx is done, the job is canceled, but that may be too late. The job's
// final state decides, so runJob can succeed even so.
func (w waits) runJob(ctx context.Context, c *bigquery.Client, jobID string,
	start func(context.Context) (*bigquery.Job, error),
) (*bigquery.JobStatus, error) {
	_, st, err := w.runJobHandle(ctx, c, jobID, c.Location, start)
	return st, err
}

// runWrite is waits.runJob, for a job that isn't part of a script. If the user
// interrupts sq, it asks for the time to find out what became of the job.
func (c *connector) runWrite(ctx context.Context, w waits, jobID string,
	start func(context.Context) (*bigquery.Job, error),
) (*bigquery.JobStatus, error) {
	release := c.shutdown.Hold(msgConfirmWrite)
	defer release()
	return w.runJob(ctx, c.client, jobID, start)
}

// runJobHandle is runJob, but it also returns the job, unless it couldn't be submitted. The
// location is where the job runs, or empty if BigQuery decides that.
func (w waits) runJobHandle(ctx context.Context, c *bigquery.Client, jobID, location string,
	start func(context.Context) (*bigquery.Job, error),
) (*bigquery.Job, *bigquery.JobStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, newOutcomeError(driver.ExecErrLocal, err)
	}
	finalCtx, cancel := w.withFinalState(ctx)
	defer cancel()

	tries := &attempts{}
	job, err := start(tries.trace(ctx))
	if err != nil {
		if errz.Has[*outcomeError](err) {
			return nil, nil, errz.Err(err)
		}
		submitErr := err
		refused := isRefusal(submitErr) && tries.single()
		if job, err = w.findSubmitted(finalCtx, c, jobID, location, refused); err != nil {
			// Without a location, a lookup finds only jobs in the US and EU, so
			// "not found" proves nothing.
			if refused && location != "" && httpCode(err) == http.StatusNotFound {
				return nil, nil, newOutcomeError(driver.ExecErrRejected, submitErr)
			}
			return nil, nil, unconfirmed(ctx, jobID, submitErr)
		}
	}
	st, err := w.awaitJob(ctx, finalCtx, job)
	return job, st, err
}

// withFinalState returns a context that outlasts ctx by w.afterCancel, or else by
// w.finalState. It's for finding out what became of a job after ctx is done.
func (w waits) withFinalState(ctx context.Context) (context.Context, context.CancelFunc) {
	limit := cmp.Or(w.afterCancel, w.finalState)
	finalCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-finalCtx.Done():
		case <-time.After(limit):
			cancel()
		}
	})
	return finalCtx, func() {
		stop()
		cancel()
	}
}

// isRefusal returns true if err, from an attempt to submit a job, means that
// BigQuery refused that attempt. A 409 means that the job exists, and a 408
// that the server gave up waiting, so neither is a refusal.
func isRefusal(err error) bool {
	code := httpCode(err)
	return code/100 == 4 && code != http.StatusConflict && code != http.StatusRequestTimeout
}

// attempts counts the attempts to submit a job. The client, and net/http, can
// send a request again without saying so, and an attempt that seemed to fail
// may have started the job.
type attempts struct {
	// hosts counts the requests to each host. A login may need a request too,
	// to another host.
	hosts map[string]int

	// chunks counts the requests for each byte range of a big upload, whose
	// parts are separate requests. The last one starts the job.
	chunks map[string]int

	mu sync.Mutex
}

// trace returns a context that counts the requests that are sent with it.
func (a *attempts) trace(ctx context.Context) context.Context {
	a.hosts, a.chunks = map[string]int{}, map[string]int{}
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaderField: func(key string, vals []string) {
			a.mu.Lock()
			defer a.mu.Unlock()
			switch strings.ToLower(key) {
			case "host", ":authority": // HTTP/1 and HTTP/2.
				a.hosts[strings.Join(vals, ",")]++
			case "content-range":
				a.chunks[strings.Join(vals, ",")]++
			}
		},
	})
}

// single returns true if there was exactly one attempt. When in doubt, such as
// after a second login request, it returns false.
func (a *attempts) single() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	counts := a.hosts
	if len(a.chunks) > 0 {
		counts = a.chunks
	}
	for _, n := range counts {
		if n != 1 {
			return false
		}
	}
	return len(counts) > 0
}

// findSubmitted returns the job with jobID, whose submission failed. The job
// can exist even so: the response may have been lost, or the client may have
// submitted the job twice. If refused is true, the job isn't expected to
// exist, so it's looked for only once. Otherwise, it may take a moment to be
// visible. If location is empty, that of c is used.
func (w waits) findSubmitted(ctx context.Context, c *bigquery.Client, jobID, location string, refused bool,
) (*bigquery.Job, error) {
	ctx, cancel := context.WithTimeout(ctx, w.finalState)
	defer cancel()
	for {
		job, err := c.JobFromIDLocation(ctx, jobID, cmp.Or(location, c.Location))
		if err == nil {
			return job, nil
		}
		notFound := httpCode(err) == http.StatusNotFound
		if refused || (isPermanent(err) && !notFound) || !sleep(ctx, w.pause) {
			return nil, errz.Err(err)
		}
	}
}

// unconfirmed returns the outcomeError for the job with jobID, whose final
// state isn't known because of err, and logs a warning. If ctx is done, the
// returned error is the context's.
func unconfirmed(ctx context.Context, jobID string, err error) error {
	lg.FromContext(ctx).Warn("Can't tell what became of BigQuery job, which may still be running",
		logJobID, jobID, lga.Err, errw(err))
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return newOutcomeError(driver.ExecErrUnconfirmed, err)
}

// awaitJob waits for job, and returns its final status or an outcomeError. If
// ctx is done, it cancels the job, and waits until finalCtx is done.
func (w waits) awaitJob(ctx, finalCtx context.Context, job *bigquery.Job) (*bigquery.JobStatus, error) {
	st, err := w.pollStatus(ctx, job)
	if err != nil && ctx.Err() != nil {
		if cancelErr := job.Cancel(finalCtx); cancelErr != nil {
			lg.FromContext(ctx).Warn("Failed to cancel BigQuery job", logJobID, job.ID(), lga.Err, errw(cancelErr))
		}
		st, err = w.pollStatus(finalCtx, job)
	}
	if err != nil {
		return nil, unconfirmed(ctx, job.ID(), err)
	}
	return finalStatus(ctx, job, st)
}

// pollStatus waits until job is done, and returns its status, which says
// whether the job failed. It returns an error if ctx is done first, or if the
// status can't be read.
//
// It doesn't use Job.Wait, which asks for the query's results. If the job
// failed, so does that request, and for some of the reasons that a job can
// fail, the client would try again until ctx is done.
func (w waits) pollStatus(ctx context.Context, job *bigquery.Job) (*bigquery.JobStatus, error) {
	for pause := w.pause; ; pause = min(pause*3/2, w.maxPause) {
		st, err := w.readStatus(ctx, job)
		if err == nil && !st.Done() && w.longPoll != nil {
			w.longPoll(ctx, job)
			st, err = w.readStatus(ctx, job)
		}
		if err != nil || st.Done() {
			return st, err
		}
		if !sleep(ctx, pause) {
			return nil, errz.Wrap(ctx.Err(), "the job is still running")
		}
	}
}

// readStatus returns job's status. If it can't be read, readStatus tries again
// for at most w.retry.
func (w waits) readStatus(ctx context.Context, job *bigquery.Job) (*bigquery.JobStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, w.retry)
	defer cancel()
	for {
		st, err := job.Status(ctx)
		if err == nil {
			return st, nil
		}
		if isPermanent(err) || !sleep(ctx, w.pause) {
			return nil, errz.Err(err)
		}
	}
}

// finalStatus returns st, the status of job, which is done, or, if the job
// failed, st and an outcomeError.
func finalStatus(ctx context.Context, job *bigquery.Job, st *bigquery.JobStatus) (*bigquery.JobStatus, error) {
	if st.Err() == nil {
		return st, nil
	}

	class := driver.ExecErrUnconfirmed
	if wroteNothing(job, st) {
		class = driver.ExecErrRejected
	}

	err := jobError(st)
	if ctx.Err() != nil && (err.Reason == reasonStopped || class == driver.ExecErrUnconfirmed) {
		lg.FromContext(ctx).Debug("BigQuery job failed after it was canceled", logJobID, job.ID(), lga.Err, err)
		return st, newOutcomeError(class, ctx.Err())
	}
	return st, newOutcomeError(class, err)
}

// wroteNothing returns true if job, which failed with the final status st, is
// known to have changed nothing.
func wroteNothing(job *bigquery.Job, st *bigquery.JobStatus) bool {
	cfg, err := job.Config()
	switch cfg.(type) {
	case *bigquery.LoadConfig, *bigquery.CopyConfig:
		return true
	}
	if st.Statistics == nil || st.Statistics.NumChildJobs != 0 {
		return false
	}

	if stats := queryStats(st); stats != nil && stats.StatementType != "" {
		return slices.Contains(atomicStatements, stats.StatementType)
	}
	// BigQuery gives a type to any query that it starts to run. If there's none,
	// it refused the query first, such as for a syntax error or a missing table.
	// An error from Config means that the client can't parse the parameters, so
	// that's a query too.
	_, isQuery := cfg.(*bigquery.QueryConfig)
	return isQuery || err != nil
}

// generalLoadErr is in the text of a load's errors that say only that rows were
// bad. The top-level error is one of them.
const generalLoadErr = "too many errors, giving up"

// jobError returns the most useful error of a failed job: the first one that
// has a location, or else the top-level error. If that's one of a load's general
// errors, jobError returns the first one that isn't, such as that for a NULL in
// a NOT NULL column, which has no location.
func jobError(st *bigquery.JobStatus) *bigquery.Error {
	var top *bigquery.Error
	if !errors.As(st.Err(), &top) {
		top = &bigquery.Error{Message: st.Err().Error()}
	}
	if top.Location != "" {
		return top
	}
	for _, e := range st.Errors {
		if e != nil && e.Location != "" {
			return e
		}
	}
	if strings.Contains(top.Message, generalLoadErr) {
		for _, e := range st.Errors {
			if e != nil && !strings.Contains(e.Message, generalLoadErr) {
				return e
			}
		}
	}
	return top
}

// affectedRows returns the number of rows that a job's DML statement changed.
// It's zero for any other statement.
func affectedRows(st *bigquery.JobStatus) int64 {
	if stats := queryStats(st); stats != nil {
		return stats.NumDMLAffectedRows
	}
	return 0
}

// queryStats returns the statistics of a query job, or nil.
func queryStats(st *bigquery.JobStatus) *bigquery.QueryStatistics {
	if st.Statistics == nil {
		return nil
	}
	stats, _ := st.Statistics.Details.(*bigquery.QueryStatistics)
	return stats
}
