package bigquery

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"net/http"
	"slices"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/google/uuid"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver"
)

// queryLabel is the label on each query's job. Its value is unique, so that
// the job can be found and canceled. It's also the log attribute for the
// value.
const queryLabel = "sq_query_id"

// propDatasetProject is the connection property that names the project of a
// dataset that a statement names without one. By default, that's the project
// that runs the job.
const propDatasetProject = "dataset_project_id"

// conn is a connection. Other than for a script, it holds no state of its own.
type conn struct {
	connector *connector

	// session is the BigQuery session that every statement runs in, or nil.
	session *session
}

var (
	_ sqldriver.Conn              = (*conn)(nil)
	_ sqldriver.ConnBeginTx       = (*conn)(nil)
	_ sqldriver.ExecerContext     = (*conn)(nil)
	_ sqldriver.NamedValueChecker = (*conn)(nil)
	_ sqldriver.Pinger            = (*conn)(nil)
	_ sqldriver.QueryerContext    = (*conn)(nil)
	_ sqldriver.StmtExecContext   = (*stmt)(nil)
	_ sqldriver.StmtQueryContext  = (*stmt)(nil)
)

// Prepare implements driver.Conn. BigQuery has no prepared statements, so the
// query isn't checked until it's run.
func (c *conn) Prepare(query string) (sqldriver.Stmt, error) {
	return &stmt{conn: c, query: query}, nil
}

// Close implements driver.Conn. The client is the connector's.
func (c *conn) Close() error { return nil }

// Begin implements driver.Conn.
func (c *conn) Begin() (sqldriver.Tx, error) {
	return nil, errz.Wrap(errors.ErrUnsupported, "bigquery: begin transaction")
}

// BeginTx implements driver.ConnBeginTx. It always returns an error that
// matches errors.ErrUnsupported.
func (c *conn) BeginTx(context.Context, sqldriver.TxOptions) (sqldriver.Tx, error) {
	return c.Begin()
}

// Ping implements driver.Pinger. It reads the dataset's metadata, which is
// free. As in connector.open, a dataset that doesn't exist isn't an error.
func (c *conn) Ping(ctx context.Context) error {
	_, err := quick(ctx, c.connector.waits, func(ctx context.Context) (string, error) {
		return c.connector.checkDataset(ctx, c.connector.client)
	})
	return err
}

// CheckNamedValue implements driver.NamedValueChecker. Every arg becomes a
// *bigquery.QueryParameterValue, which has an explicit type.
func (c *conn) CheckNamedValue(arg *sqldriver.NamedValue) error {
	if _, ok := arg.Value.(*bigquery.QueryParameterValue); ok {
		return nil
	}
	p, err := paramFor(nil, arg.Value)
	if err != nil {
		return err
	}
	arg.Value = p
	return nil
}

// newQuery returns a query with the source's settings. If the query uses the
// parameters paramDataset or paramProject, newQuery supplies them.
func (c *conn) newQuery(query string, args []sqldriver.NamedValue) (*bigquery.Query, error) {
	cfg := c.connector.cfg
	q := c.connector.client.Query(query)
	q.MaxBytesBilled = cfg.MaxBytesBilled
	if cfg.Dataset != "" {
		q.DefaultProjectID, q.DefaultDatasetID = cfg.Project, cfg.Dataset
	}
	if cfg.Project != cfg.BillingProject {
		q.ConnectionProperties = []*bigquery.ConnectionProperty{{Key: propDatasetProject, Value: cfg.Project}}
	}
	for _, arg := range args {
		q.Parameters = append(q.Parameters, bigquery.QueryParameter{Name: arg.Name, Value: arg.Value})
	}
	if err := c.addNamedParams(q); err != nil {
		return nil, err
	}
	return q, nil
}

// addNamedParams adds the parameters paramDataset and paramProject to q, if its
// SQL uses them. BigQuery doesn't allow both positional and named parameters.
func (c *conn) addNamedParams(q *bigquery.Query) error {
	positional := slices.ContainsFunc(q.Parameters, func(p bigquery.QueryParameter) bool { return p.Name == "" })
	for _, p := range []struct{ name, val string }{
		{paramDataset, c.connector.cfg.Dataset},
		{paramProject, c.connector.cfg.Project},
	} {
		if !usesParam(q.Q, p.name) {
			continue
		}
		if positional {
			return errz.Errorf("bigquery: the query has both positional parameters and @%s", p.name)
		}
		// A missing value is NULL, as when the source has no default dataset.
		val, err := paramFor(nil, sql.NullString{String: p.val, Valid: p.val != ""})
		if err != nil {
			return err
		}
		q.Parameters = append(q.Parameters, bigquery.QueryParameter{Name: p.name, Value: val})
	}
	return nil
}

// QueryContext implements driver.QueryerContext. The query has a label, by which
// its job can be found. It has a job ID too only if it can't use the client's
// fast path for small queries, which a job ID turns off. If ctx is done before
// the rows have been read, the query's job is canceled.
func (c *conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, errz.Err(err)
	}

	q, err := c.newQuery(query, args)
	if err != nil {
		return nil, err
	}
	if c.session != nil {
		return c.session.query(ctx, c.connector, q)
	}
	label, sentAt := uuid.NewString(), time.Now()
	q.Labels = map[string]string{queryLabel: label}
	if len(q.ConnectionProperties) > 0 {
		// The fast path drops connection properties without an error.
		q.JobID = newJobID()
	}

	it, err := c.readQuery(ctx, q)
	if err != nil {
		if ctx.Err() != nil {
			c.connector.cancelQuery(ctx, label, sentAt)
			if mayWrite(q.Q) && errors.Is(ctx.Err(), context.Canceled) {
				return nil, driver.NewCanceledWriteError(ctx.Err())
			}
			return nil, errz.Err(ctx.Err())
		}
		if isNetworkErr(err) {
			// The network failed, perhaps after the query was sent.
			warnMayBeRunning(ctx, q, err)
		}
		return nil, errw(err)
	}
	return newRows(ctx, c.connector, it)
}

// readQuery runs q, and waits for its result. If q has a job ID, the client can
// submit it twice: when the response to the first attempt is lost, the second
// one gets a 409, because the job exists. Then, readQuery reads that job. If it
// can't find the job, it logs a warning, and returns the 409.
func (c *conn) readQuery(ctx context.Context, q *bigquery.Query) (*bigquery.RowIterator, error) {
	if q.JobID == "" {
		return q.Read(ctx)
	}

	job, err := q.Run(ctx)
	if httpCode(err) == http.StatusConflict {
		found, findErr := c.connector.waits.findSubmitted(ctx, c.connector.client, q.JobID, q.Location, false)
		if findErr != nil {
			if ctx.Err() == nil {
				warnMayBeRunning(ctx, q, findErr)
			}
			return nil, err
		}
		job, err = found, nil
	}
	if err != nil {
		return nil, err
	}
	return job.Read(ctx)
}

// warnMayBeRunning logs a warning that, because of err, it isn't known what
// became of q's job.
func warnMayBeRunning(ctx context.Context, q *bigquery.Query, err error) {
	log := lg.FromContext(ctx).With(queryLabel, q.Labels[queryLabel])
	if q.JobID != "" {
		log = log.With(logJobID, q.JobID)
	}
	log.Warn("Can't tell what became of BigQuery query, which may still be running", lga.Err, errw(err))
}

// ExecContext implements driver.ExecerContext.
func (c *conn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	q, err := c.newQuery(query, args)
	if err != nil {
		return nil, newOutcomeError(driver.ExecErrLocal, err)
	}
	if c.session != nil {
		if _, err = c.session.run(ctx, c.connector, q); err != nil {
			return nil, err
		}
		return sqldriver.RowsAffected(c.session.affected), nil
	}
	q.JobID = newJobID()
	w := c.connector.waits
	w.longPoll = c.connector.longPoll
	st, err := c.connector.runWrite(ctx, w, q.JobID, q.Run)
	if err != nil {
		return nil, err
	}
	return sqldriver.RowsAffected(affectedRows(st)), nil
}

// stmt implements driver.Stmt. It only holds the query's text.
type stmt struct {
	conn  *conn
	query string
}

// Close implements driver.Stmt.
func (s *stmt) Close() error { return nil }

// NumInput implements driver.Stmt. The number of params isn't known.
func (s *stmt) NumInput() int { return -1 }

// Exec implements driver.Stmt. database/sql calls ExecContext instead.
func (s *stmt) Exec([]sqldriver.Value) (sqldriver.Result, error) {
	return nil, errz.New("bigquery: Exec without a context isn't supported")
}

// Query implements driver.Stmt. database/sql calls QueryContext instead.
func (s *stmt) Query([]sqldriver.Value) (sqldriver.Rows, error) {
	return nil, errz.New("bigquery: Query without a context isn't supported")
}

// ExecContext implements driver.StmtExecContext.
func (s *stmt) ExecContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	return s.conn.ExecContext(ctx, s.query, args)
}

// QueryContext implements driver.StmtQueryContext.
func (s *stmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return s.conn.QueryContext(ctx, s.query, args)
}
