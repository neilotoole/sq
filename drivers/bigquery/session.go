package bigquery

import (
	"context"
	sqldriver "database/sql/driver"
	"slices"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// propSessionID is the connection property that names the session of a statement.
const propSessionID = "session_id"

// These are in the text of errors that have no reason of their own.
const (
	// errTextDatasetProject means that the script has set @@dataset_project_id, and that the
	// statement was sent with a default dataset that's in another project.
	errTextDatasetProject = "must be equal to default_dataset's project ID"

	// errTextSessionBusy means that the session is still running another job.
	errTextSessionBusy = "Concurrent jobs in the same session are not allowed"

	// errTextSessionOver means that the session has ended.
	errTextSessionOver = "has expired and is no longer available"
)

// session is a [BigQuery session]. Without one, each statement is on its own. In a
// session, a variable, a temporary table or a transaction of one statement applies to
// the next ones. BigQuery ends a session once it hasn't been used for 24 hours.
//
// The methods aren't safe for concurrent use, and a session runs one statement at a
// time.
//
// [BigQuery session]: https://cloud.google.com/bigquery/docs/sessions-intro
type session struct {
	// id is empty until the first statement has created the session.
	id string

	// location is where the session is. Every statement must run there.
	location string

	// affected is the number of rows that the last statement changed.
	affected int64

	// inTx is true if a transaction was open when the last statement ran. It's also true
	// if the statement began one, or ended it.
	inTx bool

	// interrupted is true if the context of the last statement is done, so that the
	// statement may still be running.
	interrupted bool

	// ownProject is true if the script has set @@dataset_project_id. The connection
	// property of that name would override it.
	ownProject bool

	// noDataset is true if statements can't be sent with the source's dataset as the
	// default. See errTextDatasetProject.
	noDataset bool
}

// configure makes q, whose own connection properties are props, run in the session.
func (s *session) configure(q *bigquery.Query, props []*bigquery.ConnectionProperty) {
	if s.ownProject {
		props = nil // There's only propDatasetProject.
	}
	if s.noDataset {
		q.DefaultProjectID, q.DefaultDatasetID = "", ""
	}
	q.CreateSession, q.ConnectionProperties = s.id == "", props
	if s.id != "" {
		q.Location = s.location
		q.ConnectionProperties = append(slices.Clone(props), &bigquery.ConnectionProperty{Key: propSessionID, Value: s.id})
	}
}

// run runs q, and returns its job, which is done. The error is that of waits.runJob.
//
// If BigQuery refuses q before it has done anything, for a reason that may pass, run sends
// it again. That's so if a table's definition has changed too often in the last seconds.
// BigQuery itself does much the same for the statements of a block, which run doesn't send
// again, because some of them have already run.
func (s *session) run(ctx context.Context, c *connector, q *bigquery.Query) (*bigquery.Job, error) {
	props, start := q.ConnectionProperties, time.Now()
	for {
		job, st, err := s.runOnce(ctx, c, q, props)
		if err == nil {
			s.ownProject = s.ownProject || setsDatasetProject(q.Q)
			if st.Statistics != nil && st.Statistics.NumChildJobs > 0 {
				s.affected = c.childrenAffected(ctx, job)
			}
			return job, nil
		}

		if outcome, ok := errz.As[*outcomeError](err); !ok || outcome.Class != driver.ExecErrRejected {
			return job, err
		}
		switch reason, msg := queryErrInfo(err); {
		case !s.noDataset && strings.Contains(msg, errTextDatasetProject):
			s.noDataset = true
		case reason == reasonRateLimit && time.Since(start) < c.waits.rateLimit:
			lg.FromContext(ctx).Info("BigQuery refused the statement for now, so it's sent again",
				logJobID, q.JobID, lga.Err, err)
			if !sleep(ctx, c.waits.maxPause) {
				return job, newOutcomeError(driver.ExecErrRejected, ctx.Err())
			}
		default:
			return job, err
		}
	}
}

// runOnce sends q, whose own connection properties are props, waits for its job, and
// returns it with its final status. The status is nil if it isn't known. The error is that
// of waits.runJob.
//
// If ctx is done, runOnce doesn't wait long for the canceled job, which can take many
// seconds to end. An open transaction keeps others from updating its tables until the
// session ends, and sq has only a moment before it exits.
func (s *session) runOnce(ctx context.Context, c *connector, q *bigquery.Query,
	props []*bigquery.ConnectionProperty,
) (*bigquery.Job, *bigquery.JobStatus, error) {
	s.configure(q, props)
	s.affected, s.inTx = 0, false
	q.JobID = newJobID()
	w := c.waits
	w.afterCancel, w.longPoll = w.interrupted, c.longPoll
	job, st, err := w.runJobHandle(ctx, c.client, q.JobID, q.Location, q.Run)
	s.interrupted = ctx.Err() != nil

	if s.id == "" && job != nil {
		// If the job's final status isn't known, an earlier one can still name the session.
		last := st
		if last == nil {
			last = job.LastStatus()
		}
		if last != nil && last.Statistics != nil && last.Statistics.SessionInfo != nil {
			s.id, s.location = last.Statistics.SessionInfo.SessionID, job.Location()
		}
	}
	if st != nil && st.Statistics != nil {
		s.inTx = st.Statistics.TransactionInfo != nil
		s.affected = affectedRows(st)
	}
	return job, st, err
}

// setsDatasetProject returns true if sql sets @@dataset_project_id, as "SET
// @@dataset_project_id = 'p'" or "SET (@@dataset_project_id, a) = ('p', 1)" do.
func setsDatasetProject(sql string) bool {
	const name = "@@DATASET_PROJECT_ID"
	upper := strings.ToUpper(sql)
	if !strings.Contains(upper, name) {
		return false
	}
	toks, err := sqlsplit.Tokens(upper, sqlsplit.BigQuery())
	if err != nil {
		return false
	}
	for i, tok := range toks {
		if tok != "SET" || !startsStmt(toks, i) {
			continue
		}
		end := slices.Index(toks[i:], "=")
		if end > 0 && strings.Contains(strings.Join(toks[i:i+end], ""), name) {
			return true
		}
	}
	return false
}

// query is run, but it returns the rows of q.
func (s *session) query(ctx context.Context, c *connector, q *bigquery.Query) (sqldriver.Rows, error) {
	job, err := s.run(ctx, c, q)
	if err != nil {
		return nil, err
	}
	it, err := job.Read(ctx)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, errw(err)
	}
	return newRows(ctx, c, it)
}

// longPollTime is how long BigQuery can wait for a query to end before it answers a request of
// connector.longPoll.
const longPollTime = 10 * time.Second

// longPoll implements waits.longPoll for a query. Many statements are short, and in a script,
// the pauses would add up. If BigQuery doesn't answer, longPoll returns after c.waits.poll.
func (c *connector) longPoll(ctx context.Context, job *bigquery.Job) {
	ctx, cancel := context.WithTimeout(ctx, c.waits.poll)
	defer cancel()
	// If the job fails, so does the request. The job's status has the error.
	_, _ = c.rest.Jobs.GetQueryResults(job.ProjectID(), job.ID()).
		Location(job.Location()).
		MaxResults(0).
		TimeoutMs(longPollTime.Milliseconds()).
		Fields("jobComplete").
		Context(ctx).
		Do()
}

// childrenAffected returns the number of rows changed by the statements that job ran, such
// as those of a BEGIN...END block. BigQuery reports it only for each of them. If it can't be
// read, it returns dialect.RowsAffectedUnsupported, and logs a warning. Google's client isn't
// used, for the reason given at connector.findQueryJob.
func (c *connector) childrenAffected(ctx context.Context, job *bigquery.Job) (affected int64) {
	call := c.rest.Jobs.List(job.ProjectID()).
		ParentJobId(job.ID()).
		Projection("full").
		Fields("nextPageToken", "jobs(statistics/query/numDmlAffectedRows)")
	for {
		page, err := quickRead(ctx, c.waits, func(ctx context.Context) (*bq.JobList, error) {
			return call.Context(ctx).Do()
		})
		if err != nil {
			lg.FromContext(ctx).Warn("Can't tell how many rows BigQuery job changed",
				logJobID, job.ID(), lga.Err, errw(err))
			return dialect.RowsAffectedUnsupported
		}
		for _, child := range page.Jobs {
			if child.Statistics != nil && child.Statistics.Query != nil {
				affected += child.Statistics.Query.NumDmlAffectedRows
			}
		}
		if page.NextPageToken == "" {
			return affected
		}
		call.PageToken(page.NextPageToken)
	}
}

// startSession makes every later statement of c run in a new session. The first one
// creates it.
func (c *conn) startSession() {
	c.session = &session{}
}

// endSession ends the session, if there is one. BigQuery undoes the changes of any open
// transaction, and drops the temporary tables.
func (c *conn) endSession(ctx context.Context) error {
	s, w := c.session, c.connector.waits
	c.session = nil
	if s == nil || s.id == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, w.endSession)
	defer cancel()

	// The source's settings aren't needed, and can be at odds with those of the script.
	q := c.connector.client.Query("CALL BQ.ABORT_SESSION()")
	interrupted := s.interrupted
	for {
		_, _, err := s.runOnce(ctx, c.connector, q, nil)
		_, msg := queryErrInfo(err)
		switch {
		case strings.Contains(msg, errTextSessionOver):
			return nil
		case interrupted:
			// There's no time for another try. If this one succeeded, it has at least
			// ended any transaction.
			return err
		case err == nil && !s.inTx:
			return nil
		case err != nil && !strings.Contains(msg, errTextSessionBusy):
			return err
		}
		// While a transaction is open, BigQuery only rolls it back, which can take a moment
		// longer than the statement does. The session then has to be ended again.
		if !sleep(ctx, w.pause) {
			return errz.Wrap(ctx.Err(), "bigquery: end session")
		}
	}
}
