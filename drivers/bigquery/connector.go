package bigquery

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/bigquery"
	gax "github.com/googleapis/gax-go/v2"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/drivers/bigquery/internal/opentrace"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// envCredentials is the envar in which Google's application-default lookup
// first looks for the path of a credentials file.
const envCredentials = "GOOGLE_APPLICATION_CREDENTIALS" //nolint:gosec // The name of an envar.

// config is what the connector needs to know about a source.
type config struct {
	locInfo

	// Handle is the source's handle, for error messages.
	Handle string

	// MaxBytesBilled limits the bytes that a query or exec can bill. If zero, no
	// limit is sent, and the project's own default applies.
	MaxBytesBilled int64
}

// waits are the limits on waiting for BigQuery, and the time between tries.
type waits struct {
	// longPoll, if non-nil, returns once a job is done. It can also return early, for any
	// reason. It's called before each pause of pollStatus.
	longPoll func(ctx context.Context, job *bigquery.Job)

	// findQuery limits the time to find and cancel a query's job.
	findQuery time.Duration

	// finalState limits the time to find out what became of a job.
	finalState time.Duration

	// afterCancel is used in place of finalState once ctx is done, unless it's zero.
	afterCancel time.Duration

	// interrupted is afterCancel for a statement in a session. It's short, because ending
	// the session matters more. See session.runOnce.
	interrupted time.Duration

	// endSession limits the time to end a session. Even that can wait in BigQuery's queue
	// for more than ten seconds.
	endSession time.Duration

	// rateLimit limits the time for which a statement that BigQuery refuses, because a
	// table's definition has changed too often, is sent again. BigQuery counts the changes
	// of the last ten seconds. See session.run. It also limits the time for which a load job
	// is submitted again: see loader.run.
	rateLimit time.Duration

	// retry limits the time for which a failing read is tried again. It also limits the time
	// for a request that should be quick: see quick.
	retry time.Duration

	// handshake limits the time for a TLS handshake: see handshakeRetrier.
	handshake time.Duration

	// poll limits the time for one request of connector.longPoll.
	poll time.Duration

	// pause is the time between tries. Where it grows, it's the first one.
	pause time.Duration

	// maxPause limits a growing pause.
	maxPause time.Duration
}

// defaultWaits are the waits that sq uses. The tests have their own.
var defaultWaits = waits{
	findQuery:   5 * time.Second,
	finalState:  10 * time.Second,
	afterCancel: 8 * time.Second, // Less than shutdown.HoldLimit, to leave time to report it.
	interrupted: time.Second,
	endSession:  30 * time.Second,
	rateLimit:   30 * time.Second,
	retry:       time.Minute,
	handshake:   3 * time.Second,
	poll:        3 * longPollTime,
	pause:       250 * time.Millisecond,
	maxPause:    2 * time.Second,
}

// sleep waits for d. It returns false if ctx is done first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// retryRead calls fn, a request that only reads, and that doesn't go through
// Google's client, which has its own retries. If fn fails in a way that may
// pass, retryRead tries again for w.retry.
func (w waits) retryRead(ctx context.Context, fn func(ctx context.Context) error) error {
	start := time.Now()
	backoff := gax.Backoff{Initial: w.pause, Max: w.maxPause, Multiplier: 2}
	return errz.Err(gax.Invoke(ctx, func(ctx context.Context, _ gax.CallSettings) error {
		return fn(ctx)
	}, gax.WithRetry(func() gax.Retryer {
		return gax.OnErrorFunc(backoff, func(err error) bool {
			return isRetryable(err) && time.Since(start) < w.retry
		})
	})))
}

// connector implements driver.Connector over Google's client. The API is
// stateless HTTP, so all connections share one client, which lives until
// Close.
type connector struct {
	// client is set by the first successful open, and doesn't change.
	client *bigquery.Client

	// rest gives access to the parts of the API that client hides: rows as
	// BigQuery sent them, and the labels of any job. It's set with client.
	rest *bq.Service

	// stepOf names the steps of an open, for the log. Tests replace it.
	stepOf func(addr string) string

	// shutdown lets the connector ask for more time if the user interrupts sq. It
	// can be nil.
	shutdown *shutdown.Grace

	opts  []option.ClientOption
	cfg   config
	waits waits

	// mu guards the setting of client and rest.
	mu sync.Mutex
}

var _ sqldriver.Connector = (*connector)(nil)

// newConnector returns a connector for cfg. It makes no request. The opts are
// for tests.
func newConnector(cfg config, opts ...option.ClientOption) *connector {
	return &connector{cfg: cfg, opts: opts, waits: defaultWaits, stepOf: opentrace.StepOf}
}

// Connect implements driver.Connector.
func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	if _, err := c.open(ctx); err != nil {
		return nil, err
	}
	return &conn{connector: c}, nil
}

// Driver implements driver.Connector.
func (c *connector) Driver() sqldriver.Driver { return connectorOnlyDriver{} }

// Close implements io.Closer. sql.DB calls it.
func (c *connector) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		return nil
	}
	return errw(c.client.Close())
}

// connectorOnlyDriver is the driver.Driver of a connector. It can't open a
// connection from a DSN.
type connectorOnlyDriver struct{}

// Open implements driver.Driver.
func (connectorOnlyDriver) Open(string) (sqldriver.Conn, error) {
	return nil, errz.New("bigquery: opening a connection by DSN isn't supported")
}

// open returns the client. The first call creates it and reads the dataset,
// which checks the login, and gives the location that the client needs. A
// dataset that doesn't exist isn't an error, because sq opens a source before
// it checks that the schema exists. The error of a failed open names the
// source and where the login came from. The time that each request took is
// logged, because the error of a request that stalls doesn't name it.
//
// The ctx usually has the time limit of the option conn.open-timeout. If it has
// none, because the source wasn't opened by driveri.Open, the limit is w.retry.
func (c *connector) open(ctx context.Context) (*bigquery.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil {
		return c.client, nil
	}

	callerCtx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.waits.retry)
		defer cancel()
	}
	client, rest, err := c.newClients(ctx)
	if err == nil {
		traceCtx, trace := opentrace.New(ctx, c.stepOf)
		client.Location, err = c.checkDataset(traceCtx, client)
		lg.FromContext(ctx).Debug("Checked BigQuery dataset", logOpenSteps, trace.Summary(err).String())
	}
	if err != nil {
		err = limitErr(callerCtx, ctx, c.waits.retry, err)
		return nil, errz.Wrapf(errw(err), "open %s with %s", c.cfg.Handle, c.loginSource())
	}
	c.client, c.rest = client, rest
	return client, nil
}

// logOpenSteps is the log attribute for the requests of an open. In CI, "bqfixture
// opens" reads its value from the log.
const logOpenSteps = "open_steps"

// newClients returns Google's client, and a REST client. They share one HTTP
// client, and so one login.
func (c *connector) newClients(ctx context.Context) (*bigquery.Client, *bq.Service, error) {
	opts := append([]option.ClientOption{
		option.WithScopes(bigquery.Scope),
		option.WithUserAgent(buildinfo.Get().UserAgent()),
	}, c.opts...)
	if c.cfg.CredentialsFile != "" {
		typ, err := credentialsType(c.cfg.CredentialsFile)
		if err != nil {
			return nil, nil, err
		}
		opts = append(opts, option.WithAuthCredentialsFile(typ, c.cfg.CredentialsFile))
	}

	// The clients outlive ctx.
	ctx = context.WithoutCancel(ctx)
	httpClient, endpoint, err := newHTTPClient(ctx, c.waits.handshake, opts)
	if err != nil {
		if c.cfg.CredentialsFile == "" && strings.Contains(err.Error(), "could not find default credentials") {
			// Google's text goes on to link to its docs.
			return nil, nil, errz.New("bigquery: no login found")
		}
		return nil, nil, loginSetupErr(err)
	}
	// The clients sign in with the HTTP client. They need the other options too, because if the
	// billing project is bigquery.DetectProjectID, it's the login's. The endpoint has to be the
	// one that the HTTP client was made for, which the clients can't always tell from it.
	opts = append(opts, option.WithHTTPClient(httpClient), option.WithEndpoint(endpoint))
	client, err := bigquery.NewClient(ctx, c.cfg.BillingProject, opts...)
	if err != nil {
		return nil, nil, loginSetupErr(err)
	}
	rest, err := bq.NewService(ctx, opts...)
	if err != nil {
		return nil, nil, loginSetupErr(err)
	}
	return client, rest, nil
}

// externalAccountAuthorizedUser is a type that the client accepts, but that
// package option has no constant for.
const externalAccountAuthorizedUser option.CredentialsType = "external_account_authorized_user"

// credentialsType returns the type of login in the credentials file at path.
// The error doesn't include the path, or any of the file's content except its
// type.
func credentialsType(path string) (option.CredentialsType, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return "", errz.Err(err)
	}

	var file struct {
		Type option.CredentialsType `json:"type"`
	}
	if json.Unmarshal(b, &file) != nil {
		// The JSON error can quote the content.
		return "", errz.New("bigquery: not valid JSON")
	}
	if !slices.Contains([]option.CredentialsType{
		option.ServiceAccount, option.AuthorizedUser, option.ExternalAccount,
		externalAccountAuthorizedUser, option.ImpersonatedServiceAccount,
	}, file.Type) {
		return "", errz.Errorf("bigquery: unsupported credentials type {%s}", file.Type)
	}
	return file.Type, nil
}

// loginSource says where the login comes from, for error messages.
func (c *connector) loginSource() string {
	if c.cfg.CredentialsFile != "" {
		return "credentials file {" + c.cfg.CredentialsFile + "}"
	}
	if path := os.Getenv(envCredentials); path != "" {
		return "credentials file {" + path + "} from " + envCredentials
	}
	return "Google's application-default credentials"
}

// checkDataset reads the metadata of the source's dataset, which is free, and
// returns the dataset's location. The location is empty if the dataset
// doesn't exist. If the source has no dataset, checkDataset lists one of the
// project's datasets instead, to check the login.
func (c *connector) checkDataset(ctx context.Context, client *bigquery.Client) (location string, err error) {
	if c.cfg.Dataset == "" {
		err = listOneDataset(ctx, client, c.cfg.Project)
	} else {
		var md *bigquery.DatasetMetadata
		if md, err = client.DatasetInProject(c.cfg.Project, c.cfg.Dataset).Metadata(ctx); err == nil {
			location = md.Location
		}
	}

	if err != nil && httpCode(err) != http.StatusNotFound {
		return "", errw(err)
	}
	return location, nil
}

// checkProject is listOneDataset with the limit of quick.
func (c *connector) checkProject(ctx context.Context, project string) error {
	_, err := quick(ctx, c.waits, func(ctx context.Context) (any, error) {
		return nil, listOneDataset(ctx, c.client, project)
	})
	return err
}

// listOneDataset lists one of the project's datasets, which is free. It returns
// an error if that fails, but not if there are no datasets.
func listOneDataset(ctx context.Context, client *bigquery.Client, project string) error {
	it := client.Datasets(ctx)
	it.ProjectID = project
	it.PageInfo().MaxSize = 1
	if _, err := it.Next(); !errors.Is(err, iterator.Done) {
		return errw(err)
	}
	return nil
}

// dataset returns the source's dataset. The connector must be open, as it is
// once there's a connection.
func (c *connector) dataset() *bigquery.Dataset {
	return c.client.DatasetInProject(c.cfg.Project, c.cfg.Dataset)
}

// tableMD returns the metadata of tbl, with the limit of quick.
func (c *connector) tableMD(ctx context.Context, tbl *bigquery.Table, opts ...bigquery.TableMetadataOption,
) (*bigquery.TableMetadata, error) {
	return quick(ctx, c.waits, func(ctx context.Context) (*bigquery.TableMetadata, error) {
		return tbl.Metadata(ctx, opts...)
	})
}

// cancelQuery cancels the job of the query that has label, and that was sent
// at sentAt. The client doesn't return the job of a query that it was still
// waiting for, so the job is looked for among the user's recent jobs. The
// query's ctx is done by now, and gives only the logger. On failure, a warning
// is logged.
func (c *connector) cancelQuery(ctx context.Context, label string, sentAt time.Time) {
	c.tryCancel(ctx, []any{queryLabel, label}, func(ctx context.Context) error {
		job, err := c.findQueryJob(ctx, label, sentAt)
		if err != nil {
			return err
		}
		return c.cancelJob(ctx, job)
	})
}

// cancelKnownQuery is cancelQuery for a query whose job is known.
func (c *connector) cancelKnownQuery(ctx context.Context, job *bigquery.Job) {
	ref := &bq.JobReference{ProjectId: job.ProjectID(), JobId: job.ID(), Location: job.Location()}
	c.tryCancel(ctx, []any{logJobID, ref.JobId}, func(ctx context.Context) error {
		return c.cancelJob(ctx, ref)
	})
}

// logJobID is the log attribute for a job's ID.
const logJobID = "job_id"

// These are shown to the user if sq is interrupted, and has to wait for BigQuery.
const (
	msgConfirmWrite = "Waiting for BigQuery to confirm the write"
	msgCancelQuery  = "Waiting for BigQuery to cancel the query"
)

// tryCancel calls fn until it succeeds, for at most c.waits.findQuery. If it
// doesn't succeed, a warning is logged, with attrs, which identify the query.
func (c *connector) tryCancel(ctx context.Context, attrs []any, fn func(ctx context.Context) error) {
	// A query that keeps running is billed.
	release := c.shutdown.Hold(msgCancelQuery)
	defer release()
	log := lg.FromContext(ctx).With(attrs...)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.waits.findQuery)
	defer cancel()

	var err error
	for {
		tryErr := fn(ctx)
		if tryErr == nil {
			log.Debug("Canceled BigQuery query")
			return
		}
		if err == nil || ctx.Err() == nil {
			// Don't let the time limit hide the reason.
			err = tryErr
		}
		if isPermanent(err) || !sleep(ctx, c.waits.pause) {
			log.Warn("Failed to cancel BigQuery query, which may still be running", lga.Err, errw(err))
			return
		}
	}
}

// clockSkew allows for a local clock that's ahead of BigQuery's. Jobs are
// listed newest first, so a longer list costs little.
const clockSkew = 5 * time.Minute

// findQueryJob returns the job of the query that has label, and that was sent
// at sentAt. It returns an error if there's none, which may mean only that the
// job isn't listed yet. The job can be in any state. Google's client isn't
// used, because it can't parse a job that has a NULL query parameter.
func (c *connector) findQueryJob(ctx context.Context, label string, sentAt time.Time) (*bq.JobReference, error) {
	var found *bq.JobReference
	err := c.rest.Jobs.List(c.cfg.BillingProject).
		Projection("full").
		MinCreationTime(uint64(sentAt.Add(-clockSkew).UnixMilli())).
		Fields("nextPageToken", "jobs(jobReference,configuration/labels)").
		Pages(ctx, func(page *bq.JobList) error {
			for _, job := range page.Jobs {
				if job.JobReference != nil && job.Configuration != nil && job.Configuration.Labels[queryLabel] == label {
					found = job.JobReference
					return errz.ErrStop
				}
			}
			return nil
		})
	switch {
	case found != nil:
		return found, nil
	case err != nil:
		return nil, errz.Err(err)
	default:
		return nil, errz.New("bigquery: the query's job isn't listed")
	}
}

// cancelJob asks BigQuery to cancel job. It doesn't wait for the job to end.
func (c *connector) cancelJob(ctx context.Context, job *bq.JobReference) error {
	call := c.rest.Jobs.Cancel(job.ProjectId, job.JobId).Context(ctx)
	if job.Location != "" {
		call.Location(job.Location)
	}
	_, err := call.Do()
	return errz.Err(err)
}

// withConnector calls fn with the connector behind db, which must be a *sql.DB
// or *sql.Conn. It's for driver methods that need Google's client, since they
// get only a sqlz.DB. No connection is held while fn runs.
func withConnector(ctx context.Context, db sqlz.DB, fn func(*connector) error) error {
	var c *connector
	getConnector := func(sqlConn *sql.Conn) error {
		return sqlConn.Raw(func(driverConn any) error {
			bqConn, ok := driverConn.(*conn)
			if !ok {
				return errz.Errorf("bigquery: unexpected connection type %T", driverConn)
			}
			c = bqConn.connector
			return nil
		})
	}

	var err error
	switch db := db.(type) {
	case *sql.Conn:
		err = getConnector(db)
	case *sql.DB:
		var sqlConn *sql.Conn
		if sqlConn, err = db.Conn(ctx); err == nil {
			err = getConnector(sqlConn)
			lg.WarnIfCloseError(lg.FromContext(ctx), "Close connection", sqlConn)
		}
	default:
		err = errz.Errorf("bigquery: unexpected DB type %T", db)
	}
	if err != nil {
		return errw(err)
	}
	return fn(c)
}
