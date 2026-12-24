package bigquery

import (
	"context"
	"errors"
	"net/http"

	"cloud.google.com/go/bigquery"
	"github.com/google/uuid"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver"
)

// statementScript is the statement type of a job that runs several statements.
const statementScript = "SCRIPT"

// newJobID returns a unique job ID.
func newJobID() string { return "sq_" + uuid.NewString() }

// runJob starts a job, waits for it, and returns its final status. The start
// func must submit the job with jobID, which must be unique, so that the job
// can be found if the response is lost.
//
// Any error is an outcomeError, whose class says whether the job wrote
// anything. The class is ExecErrRejected, meaning that nothing was written,
// only if the job itself finished with an error, or if its submission was
// refused and the job doesn't exist. It's ExecErrLocal if nothing was
// submitted. If start knows better, it can return an outcomeError of its own.
// The returned status is nil if the job's final state isn't known.
//
// If ctx is done, the job is canceled, but that may be too late. The job's
// final state decides, so runJob can succeed even so.
func runJob(ctx context.Context, c *bigquery.Client, jobID string,
	start func(context.Context) (*bigquery.Job, error),
) (*bigquery.JobStatus, error) {
	return defaultWaits.runJob(ctx, c, jobID, start)
}

// runJob is the func runJob with the limits in w.
func (w waits) runJob(ctx context.Context, c *bigquery.Client, jobID string,
	start func(context.Context) (*bigquery.Job, error),
) (*bigquery.JobStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, newOutcomeError(driver.ExecErrLocal, err)
	}

	job, err := start(ctx)
	if err != nil {
		if errz.Has[*outcomeError](err) {
			return nil, errz.Err(err)
		}
		if job, err = w.findSubmitted(ctx, c, jobID, err); err != nil {
			return nil, err
		}
	}
	return w.awaitJob(ctx, job)
}

// findSubmitted returns the job with jobID, whose submission returned
// submitErr. The job can exist even so: the response may have been lost, or
// the client may have submitted the job twice. If the job isn't found, the
// error is submitErr, as an outcomeError.
func (w waits) findSubmitted(ctx context.Context, c *bigquery.Client, jobID string,
	submitErr error,
) (*bigquery.Job, error) {
	// A 409 means that the job exists, and a 408 that the server gave up
	// waiting, so neither is a refusal.
	code := httpCode(submitErr)
	refused := code/100 == 4 && code != http.StatusConflict && code != http.StatusRequestTimeout

	lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.finalState)
	defer cancel()
	for {
		job, err := c.JobFromID(lookupCtx, jobID)
		if err == nil {
			return job, nil
		}

		notFound := httpCode(err) == http.StatusNotFound
		if notFound && refused && c.Location != "" {
			return nil, newOutcomeError(driver.ExecErrRejected, submitErr)
		}
		// Without a location, a lookup finds only jobs in the US and EU, so
		// "not found" proves nothing. Otherwise, the job may not be visible
		// yet.
		if refused || (isPermanent(err) && !notFound) || !w.sleep(lookupCtx) {
			break
		}
	}
	return nil, unconfirmed(ctx, jobID, submitErr)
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
// ctx is done, it cancels the job, and waits for at most w.finalState.
func (w waits) awaitJob(ctx context.Context, job *bigquery.Job) (*bigquery.JobStatus, error) {
	for {
		st, err := job.Wait(ctx)
		if ctx.Err() == nil && (err != nil || !st.Done()) {
			// This can be the job's own error, or a failure to wait, which says
			// nothing about the job. Its status tells them apart.
			st, err = w.pollStatus(ctx, job)
		}

		canceled := ctx.Err() != nil && (err != nil || !st.Done())
		if canceled {
			st, err = w.cancelAndPoll(ctx, job)
		}

		switch {
		case err == nil && st.Done():
			return finalStatus(ctx, st)
		case canceled, err != nil:
			return nil, unconfirmed(ctx, job.ID(), err)
		}
	}
}

// cancelAndPoll cancels job, and returns its status when it's done, or the
// latest status after w.finalState. The caller's ctx is already done.
func (w waits) cancelAndPoll(ctx context.Context, job *bigquery.Job) (*bigquery.JobStatus, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.finalState)
	defer cancel()
	if err := job.Cancel(ctx); err != nil {
		lg.FromContext(ctx).Warn("Failed to cancel BigQuery job", logJobID, job.ID(), lga.Err, errw(err))
	}
	return w.pollStatus(ctx, job)
}

// pollStatus returns job's status when it's done. If the job isn't done after
// w.finalState, or when ctx is done, pollStatus returns the latest status that
// it could read, or an error if there's none.
func (w waits) pollStatus(ctx context.Context, job *bigquery.Job) (*bigquery.JobStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, w.finalState)
	defer cancel()

	var latest *bigquery.JobStatus
	for {
		st, err := job.Status(ctx)
		if err == nil {
			latest = st
		}
		if (err == nil && st.Done()) || isPermanent(err) || !w.sleep(ctx) {
			if latest != nil {
				return latest, nil
			}
			return nil, errz.Err(err)
		}
	}
}

// finalStatus returns st, the status of a job that's done, or, if the job
// failed, st and an outcomeError.
func finalStatus(ctx context.Context, st *bigquery.JobStatus) (*bigquery.JobStatus, error) {
	if st.Err() == nil {
		return st, nil
	}

	class := driver.ExecErrRejected
	if stats := queryStats(st); stats != nil && stats.StatementType == statementScript {
		// The statements before the one that failed took effect.
		class = driver.ExecErrUnconfirmed
	}

	err := jobError(st)
	if ctx.Err() != nil && err.Reason == reasonStopped {
		return st, newOutcomeError(class, ctx.Err())
	}
	return st, newOutcomeError(class, err)
}

// jobError returns the most useful error of a failed job: the first one that
// has a location, or else the top-level error. A load's top-level error is
// generic.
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
