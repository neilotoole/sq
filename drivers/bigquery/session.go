package bigquery

import (
	"context"
	sqldriver "database/sql/driver"

	"cloud.google.com/go/bigquery"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
)

// propSessionID is the connection property that names the session of a statement.
const propSessionID = "session_id"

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
}

// configure makes q run in the session.
func (s *session) configure(q *bigquery.Query) {
	if s.id == "" {
		q.CreateSession = true
		return
	}
	q.Location = s.location
	q.ConnectionProperties = append(q.ConnectionProperties, &bigquery.ConnectionProperty{Key: propSessionID, Value: s.id})
}

// run runs q, which must be configured, and returns its job, which is done. The error is
// that of waits.runJob.
//
// If ctx is done, run doesn't wait long for the canceled job, which can take many seconds
// to end. An open transaction keeps others from updating its tables until the session
// ends, and sq has only a moment before it exits.
func (s *session) run(ctx context.Context, c *connector, q *bigquery.Query) (*bigquery.Job, error) {
	s.affected, s.inTx = 0, false
	q.JobID = newJobID()
	w := c.waits
	w.finalState, w.longPoll = w.interrupted, c.longPoll
	job, st, err := w.runJobHandle(ctx, c.client, q.JobID, q.Run)
	if st == nil || st.Statistics == nil {
		return job, err
	}

	if info := st.Statistics.SessionInfo; s.id == "" && info != nil {
		s.id, s.location = info.SessionID, job.Location()
	}
	s.inTx = st.Statistics.TransactionInfo != nil
	s.affected = affectedRows(st)
	if err == nil && st.Statistics.NumChildJobs > 0 {
		s.affected = c.childrenAffected(ctx, job)
	}
	return job, err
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

// longPoll implements waits.longPoll for a query. A script has many short statements, for
// which the pauses would add up.
func (c *connector) longPoll(ctx context.Context, job *bigquery.Job) {
	// If the job fails, so does the request. The job's status has the error.
	_, _ = c.rest.Jobs.GetQueryResults(job.ProjectID(), job.ID()).
		Location(job.Location()).
		MaxResults(0).
		TimeoutMs(10_000).
		Fields("jobComplete").
		Context(ctx).
		Do()
}

// childrenAffected returns the number of rows changed by the statements that job ran, such
// as those of a BEGIN...END block. BigQuery reports it only for each of them. If it can't be
// read, a warning is logged. Google's client isn't used, for the reason given at
// connector.findQueryJob.
func (c *connector) childrenAffected(ctx context.Context, job *bigquery.Job) (affected int64) {
	err := c.rest.Jobs.List(job.ProjectID()).
		ParentJobId(job.ID()).
		Projection("full").
		Fields("nextPageToken", "jobs(statistics/query/numDmlAffectedRows)").
		Pages(ctx, func(page *bq.JobList) error {
			for _, child := range page.Jobs {
				if child.Statistics != nil && child.Statistics.Query != nil {
					affected += child.Statistics.Query.NumDmlAffectedRows
				}
			}
			return nil
		})
	if err != nil {
		lg.FromContext(ctx).Warn("Can't tell how many rows BigQuery job changed", logJobID, job.ID(), lga.Err, errw(err))
		return 0
	}
	return affected
}

// startSession makes every later statement of c run in a new session. The first one
// creates it.
func (c *conn) startSession() {
	c.session = &session{}
}

// endSession ends the session, if there is one. BigQuery undoes the changes of any open
// transaction, and drops the temporary tables.
func (c *conn) endSession(ctx context.Context) error {
	if c.session == nil || c.session.id == "" {
		c.session = nil
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.connector.waits.findQuery)
	defer cancel()
	_, err := c.ExecContext(ctx, "CALL BQ.ABORT_SESSION()", nil)
	c.session = nil
	return errz.Err(err)
}
