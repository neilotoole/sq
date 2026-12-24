package bigquery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/libsq/core/lg"
)

// The routes of fakeBQ, named after the REST API's methods.
const (
	routeQuery      = "jobs.query"
	routeResults    = "jobs.getQueryResults"
	routeInsert     = "jobs.insert"
	routeUpload     = "jobs.upload" // jobs.insert with media.
	routeGet        = "jobs.get"
	routeList       = "jobs.list"
	routeCancel     = "jobs.cancel"
	routeTableData  = "tabledata.list"
	routeDatasetGet = "datasets.get"
	routeDatasets   = "datasets.list"
)

// fakeBQ is an HTTP server that stands in for the BigQuery REST API. Each
// route has a handler that a test can set. By default, datasets.get returns a
// dataset in the US, jobs.cancel succeeds, and any other request fails the
// test.
type fakeBQ struct {
	t        *testing.T
	srv      *httptest.Server
	handlers map[string]fakeHandler
	reqs     []*fakeReq
	mu       sync.Mutex
}

// fakeHandler returns the response to a request. It can block until r.Ctx is
// done, which is when the client goes away.
type fakeHandler func(r *fakeReq) fakeResp

// fakeReq is a request that fakeBQ received.
type fakeReq struct {
	Ctx    context.Context
	Query  url.Values
	Header http.Header

	// Route is one of the route constants, or, for a route that has none, the
	// API's name for it, such as "tables.insert".
	Route string

	// ID is the ID of the job, table or dataset in the path, if any.
	ID string

	// Path is the path below the server's root.
	Path string

	Body []byte

	// N is the number of requests to Route so far, including this one.
	N int
}

// decode unmarshals the request's body.
func (r *fakeReq) decode(t *testing.T, v any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(r.Body, v), string(r.Body))
}

// fakeResp is a response of fakeBQ.
type fakeResp struct {
	// body is marshaled to JSON.
	body any

	// header has extra response headers.
	header http.Header

	// code is the HTTP status. Zero means 200.
	code int

	// drop closes the connection without a response.
	drop bool
}

// respOK returns a 200 response.
func respOK(body any) fakeResp { return fakeResp{body: body} }

// respErr returns an error response in the API's format.
func respErr(code int, reason, msg string) fakeResp {
	return fakeResp{code: code, body: map[string]any{"error": map[string]any{
		"code":    code,
		"message": msg,
		"errors":  []any{map[string]any{"reason": reason, "message": msg, "domain": "global"}},
	}}}
}

// newFakeBQ starts a fake BigQuery server, which is closed when t ends.
func newFakeBQ(t *testing.T) *fakeBQ {
	t.Helper()
	f := &fakeBQ{t: t, handlers: map[string]fakeHandler{
		routeDatasetGet: func(*fakeReq) fakeResp {
			return respOK(&bq.Dataset{Location: "US"})
		},
		routeCancel: func(*fakeReq) fakeResp { return respOK(&bq.JobCancelResponse{}) },
	}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// handle sets the handler of route.
func (f *fakeBQ) handle(route string, h fakeHandler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[route] = h
}

// requests returns the requests received so far. If routes are given, only
// theirs are returned.
func (f *fakeBQ) requests(routes ...string) []*fakeReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	var got []*fakeReq
	for _, r := range f.reqs {
		if len(routes) == 0 || slices.Contains(routes, r.Route) {
			got = append(got, r)
		}
	}
	return got
}

// canceled returns the IDs of the jobs that jobs.cancel was called for.
func (f *fakeBQ) canceled() []string {
	var ids []string
	for _, r := range f.requests(routeCancel) {
		ids = append(ids, r.ID)
	}
	return ids
}

// clientOpts returns the options that point a client at f, without a login.
func (f *fakeBQ) clientOpts() []option.ClientOption {
	return []option.ClientOption{option.WithEndpoint(f.srv.URL), option.WithoutAuthentication()}
}

// serve implements http.HandlerFunc.
func (f *fakeBQ) serve(w http.ResponseWriter, r *http.Request) {
	// The server detects that a client went away only once the body is read.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return // The client went away.
	}

	route, id := routeOf(r)
	req := &fakeReq{
		Route: route, ID: id, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header, Body: body, Ctx: r.Context(),
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	for _, prev := range f.reqs {
		if prev.Route == route {
			req.N++
		}
	}
	h := f.handlers[route]
	f.mu.Unlock()

	if h == nil {
		f.t.Errorf("unexpected request: %s %s (%s)", r.Method, r.URL, route)
		h = func(*fakeReq) fakeResp {
			return respErr(http.StatusNotImplemented, "notImplemented", "unexpected request")
		}
	}
	resp := h(req)
	if resp.drop {
		panic(http.ErrAbortHandler)
	}

	for k, vals := range resp.header {
		w.Header()[k] = vals
	}
	w.Header().Set("Content-Type", "application/json")
	if resp.code != 0 {
		w.WriteHeader(resp.code)
	}
	if resp.body != nil {
		_ = json.NewEncoder(w).Encode(resp.body) // Fails if the client went away.
	}
}

// routeOf returns the API method that r calls, and the ID in its path.
func routeOf(r *http.Request) (route, id string) {
	_, path, _ := strings.Cut(r.URL.Path, "projects/")
	parts := strings.Split(path, "/")[1:] // Without the project.
	if strings.Contains(r.URL.Path, "/upload/") {
		return routeUpload, ""
	}

	// verb returns the API's name for a call on a collection or an item.
	verb := func(item bool) string {
		switch {
		case r.Method == http.MethodGet && !item:
			return "list"
		case r.Method == http.MethodPost:
			return "insert"
		default:
			return strings.ToLower(r.Method)
		}
	}

	switch {
	case len(parts) == 1 && parts[0] == "queries":
		return routeQuery, ""
	case len(parts) == 2 && parts[0] == "queries":
		return routeResults, parts[1]
	case len(parts) == 3 && parts[0] == "jobs" && parts[2] == "cancel":
		return routeCancel, parts[1]
	case len(parts) == 5 && parts[4] == "data":
		return routeTableData, parts[3]
	case len(parts)%2 == 1:
		return parts[len(parts)-1] + "." + verb(false), ""
	case len(parts) > 0:
		return parts[len(parts)-2] + "." + verb(true), parts[len(parts)-1]
	default:
		return r.URL.Path, ""
	}
}

// testWaits are short, so that tests are fast.
var testWaits = waits{
	findQuery:  300 * time.Millisecond,
	finalState: 300 * time.Millisecond,
	pause:      5 * time.Millisecond,
}

// testConfig returns the config for bigquery://proj/ds?billing_project=bill.
func testConfig() config {
	return config{
		locInfo:        locInfo{Project: "proj", Dataset: "ds", BillingProject: "bill"},
		MaxBytesBilled: 1 << 30,
		Handle:         "@bq",
	}
}

// openFake returns a DB that uses f, and its connector.
func openFake(t *testing.T, f *fakeBQ, cfg config) (*sql.DB, *connector) {
	t.Helper()
	c := newConnector(cfg, f.clientOpts()...)
	c.waits = testWaits
	db := sql.OpenDB(c)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db, c
}

// logBuf is a buffer for log text that's safe for concurrent use.
type logBuf struct {
	buf bytes.Buffer
	mu  sync.Mutex
}

// Write implements io.Writer.
func (b *logBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns the text written so far.
func (b *logBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// logContext returns a context whose logger writes to the returned buffer.
func logContext(t *testing.T) (context.Context, *logBuf) {
	t.Helper()
	buf := &logBuf{}
	return lg.NewContext(t.Context(), slog.New(slog.NewTextHandler(buf, nil))), buf
}

// col returns a result column.
func col(name, typ string, fields ...*bq.TableFieldSchema) *bq.TableFieldSchema {
	return &bq.TableFieldSchema{Name: name, Type: typ, Mode: "NULLABLE", Fields: fields}
}

// repeated returns f as an ARRAY column.
func repeated(f *bq.TableFieldSchema) *bq.TableFieldSchema {
	f.Mode = "REPEATED"
	return f
}

// rangeCol returns a RANGE column.
func rangeCol(name, elem string) *bq.TableFieldSchema {
	f := col(name, "RANGE")
	f.RangeElementType = &bq.TableFieldSchemaRangeElementType{Type: elem}
	return f
}

// schemaOf returns a result schema.
func schemaOf(cols ...*bq.TableFieldSchema) *bq.TableSchema { return &bq.TableSchema{Fields: cols} }

// rawRowOf returns a result row, whose values are in the form that the REST API
// uses.
func rawRowOf(vals ...any) *bq.TableRow {
	r := &bq.TableRow{}
	for _, v := range vals {
		r.F = append(r.F, &bq.TableCell{V: v})
	}
	return r
}

// rawArray returns an ARRAY value in the REST API's form.
func rawArray(vals ...any) []any {
	cells := make([]any, len(vals))
	for i, v := range vals {
		cells[i] = map[string]any{"v": v}
	}
	return cells
}

// rawStruct returns a STRUCT value in the REST API's form.
func rawStruct(vals ...any) map[string]any { return map[string]any{"f": rawArray(vals...)} }

// jobRef returns a reference to a job in the billing project.
func jobRef(id string) *bq.JobReference {
	return &bq.JobReference{ProjectId: "bill", JobId: id, Location: "US"}
}

// queryResult returns a jobs.query response for a finished job.
func queryResult(jobID string, schema *bq.TableSchema, nextPage string, rows ...*bq.TableRow) fakeResp {
	return respOK(&bq.QueryResponse{
		JobComplete: true, JobReference: jobRef(jobID), Schema: schema, Rows: rows, PageToken: nextPage,
	})
}

// resultPage returns a jobs.getQueryResults response for a finished job.
func resultPage(jobID string, schema *bq.TableSchema, nextPage string, rows ...*bq.TableRow) fakeResp {
	return respOK(&bq.GetQueryResultsResponse{
		JobComplete: true, JobReference: jobRef(jobID), Schema: schema, Rows: rows, PageToken: nextPage,
	})
}

// queryJob returns the resource of a query job. A nil errResult means that the
// job has no error.
func queryJob(id, state string, affected int64, errResult *bq.ErrorProto) *bq.Job {
	job := &bq.Job{
		JobReference:  jobRef(id),
		Configuration: &bq.JobConfiguration{Query: &bq.JobConfigurationQuery{Query: "x"}},
		Status:        &bq.JobStatus{State: state, ErrorResult: errResult},
		Statistics: &bq.JobStatistics{Query: &bq.JobStatistics2{
			StatementType: "INSERT", NumDmlAffectedRows: affected,
		}},
	}
	if errResult != nil {
		job.Status.Errors = []*bq.ErrorProto{errResult}
	}
	return job
}

// insertedID returns the job ID in a jobs.insert request.
func insertedID(t *testing.T, r *fakeReq) string {
	t.Helper()
	var job bq.Job
	r.decode(t, &job)
	require.NotNil(t, job.JobReference)
	return job.JobReference.JobId
}
