package bigquery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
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
	routeTableGet   = "tables.get"
	routeTableNew   = "tables.insert"
	routeTables     = "tables.list"
)

// fakeBQ is an HTTP server that stands in for the BigQuery REST API. Each
// route has a handler that a test can set. By default, datasets.get returns a
// dataset in the US, jobs.cancel succeeds, and any other request fails the
// test.
//
// As BigQuery does, it finds a job only if the request has the job's location,
// or has none and the job is in the US or EU, and it returns only the fields
// that the request asks for.
type fakeBQ struct {
	t        *testing.T
	srv      *httptest.Server
	handlers map[string]fakeHandler

	// location is that of the dataset and of every job. A test can set it
	// before the first request.
	location string

	// waits are the limits of a connector that openFake returns. They're testWaits,
	// unless a test sets them before that.
	waits waits

	reqs []*fakeReq
	mu   sync.Mutex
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
	f := &fakeBQ{t: t, location: "US", waits: testWaits}
	f.handlers = map[string]fakeHandler{
		routeDatasetGet: func(*fakeReq) fakeResp { return respOK(&bq.Dataset{Location: f.location}) },
		routeCancel:     func(*fakeReq) fakeResp { return respOK(&bq.JobCancelResponse{}) },
	}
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

// useHTTP2 replaces f's server with one that uses HTTP/2, as BigQuery does.
// There, a dropped response is a stream reset.
func (f *fakeBQ) useHTTP2() {
	f.t.Helper()
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.srv.EnableHTTP2 = true
	f.srv.StartTLS()
	f.t.Cleanup(f.srv.Close)
}

// clientOpts returns the options that point a client at f, without a login.
func (f *fakeBQ) clientOpts() []option.ClientOption {
	if f.srv.TLS != nil {
		// The client must trust the server's certificate.
		return []option.ClientOption{option.WithEndpoint(f.srv.URL), option.WithHTTPClient(f.srv.Client())}
	}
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
	var resp fakeResp
	if f.wrongLocation(req) {
		resp = respErr(http.StatusNotFound, "notFound", "Not found: Job proj:"+id)
	} else {
		resp = h(req)
	}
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
	if resp.body == nil {
		return
	}
	respBody := f.finishBody(resp.body)
	if fields := req.Query.Get("fields"); fields != "" && resp.code == 0 {
		mask, _ := parseMask(fields)
		respBody = mask.apply(respBody)
	}
	_ = json.NewEncoder(w).Encode(respBody) // Fails if the client went away.
}

// wrongLocation returns true if r is about a job, but BigQuery wouldn't find
// the job, because of the location that r has, or doesn't have.
func (f *fakeBQ) wrongLocation(r *fakeReq) bool {
	if !slices.Contains([]string{routeGet, routeResults, routeCancel}, r.Route) {
		return false
	}
	if loc := r.Query.Get("location"); loc != "" {
		return loc != f.location
	}
	return f.location != "US" && f.location != "EU"
}

// finishBody returns body as decoded JSON, with the location of any job in it.
func (f *fakeBQ) finishBody(body any) any {
	b, err := json.Marshal(body)
	if err != nil {
		f.t.Errorf("marshal response: %v", err)
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err = dec.Decode(&v); err != nil {
		f.t.Errorf("decode response: %v", err)
	}

	setLocation := func(v any) {
		if obj, ok := v.(map[string]any); ok {
			if ref, ok := obj["jobReference"].(map[string]any); ok {
				ref["location"] = f.location
			}
		}
	}
	setLocation(v)
	if obj, ok := v.(map[string]any); ok {
		if jobs, ok := obj["jobs"].([]any); ok {
			for _, job := range jobs {
				setLocation(job)
			}
		}
	}
	return v
}

// fieldMask is the parsed "fields" parameter of a request. An empty mask
// selects everything.
type fieldMask map[string]fieldMask

// parseMask parses s, such as "a,b/c,d(e,f)", up to the end or an unmatched
// ")". It returns what follows.
func parseMask(s string) (mask fieldMask, rest string) {
	mask = fieldMask{}
	for {
		end := strings.IndexAny(s, ",/()")
		if end < 0 {
			mask[s] = nil
			return mask, ""
		}

		name, sep := s[:end], s[end]
		s = s[end+1:]
		m := mask
		for sep == '/' {
			if m[name] == nil {
				m[name] = fieldMask{}
			}
			m = m[name]
			if end = strings.IndexAny(s, ",/()"); end < 0 {
				m[s] = nil
				return mask, ""
			}
			name, sep, s = s[:end], s[end], s[end+1:]
		}
		m[name] = nil
		if sep == '(' {
			m[name], s = parseMask(s)
			if s == "" {
				return mask, ""
			}
			sep, s = s[0], s[1:]
		}
		if sep == ')' {
			return mask, s
		}
	}
}

// apply returns the parts of v, which is decoded JSON, that m selects.
func (m fieldMask) apply(v any) any {
	if len(m) == 0 {
		return v
	}
	switch v := v.(type) {
	case []any:
		for i := range v {
			v[i] = m.apply(v[i])
		}
		return v
	case map[string]any:
		got := map[string]any{}
		for name, sub := range m {
			if val, ok := v[name]; ok {
				got[name] = sub.apply(val)
			}
		}
		return got
	default:
		return v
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

// testWaits have limits that a test reaches only if something is wrong, however slow the
// computer is. A test in which the driver has to give up sets the limit that it's about to
// shortWait, and leaves the others alone. The exception is interrupted, because the driver
// always reaches it if the canceled statement doesn't end.
var testWaits = waits{
	findQuery:   30 * time.Second,
	finalState:  30 * time.Second,
	interrupted: shortWait,
	endSession:  30 * time.Second,
	rateLimit:   30 * time.Second,
	retry:       30 * time.Second,
	handshake:   30 * time.Second,
	poll:        30 * time.Second,
	pause:       5 * time.Millisecond,
	maxPause:    20 * time.Millisecond,
}

// shortWait is a limit that a test waits for. On a slow computer, one request can take longer
// than that, so the test can't expect any request to succeed within the limit.
const shortWait = 300 * time.Millisecond

// testConfig returns the config for bigquery://proj/ds.
func testConfig() config {
	return config{
		locInfo:        locInfo{Project: "proj", Dataset: "ds", BillingProject: "proj"},
		MaxBytesBilled: 1 << 30,
		Handle:         "@bq",
	}
}

// billedConfig returns testConfig with a separate billing project, as for
// bigquery://proj/ds?billing_project=bill.
func billedConfig() config {
	cfg := testConfig()
	cfg.BillingProject = "bill"
	return cfg
}

// openFake returns a DB that uses f, and its connector.
func openFake(t *testing.T, f *fakeBQ, cfg config) (*sql.DB, *connector) {
	t.Helper()
	c := newConnector(cfg, f.clientOpts()...)
	c.waits = f.waits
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

// jobRef returns a reference to a job in project proj. The server adds
// the location.
func jobRef(id string) *bq.JobReference { return &bq.JobReference{ProjectId: "proj", JobId: id} }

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

// queryJob returns the resource of a query job that runs an INSERT. A nil
// errResult means that the job has no error.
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

// withType sets the statement type of job, a query job, and returns job.
func withType(job *bq.Job, statementType string) *bq.Job {
	job.Statistics.Query.StatementType = statementType
	return job
}

// loadJob returns the resource of a load job. If there are errs, the job failed,
// and the first of them is its top-level error.
func loadJob(id, state string, errs ...*bq.ErrorProto) *bq.Job {
	job := &bq.Job{
		JobReference:  jobRef(id),
		Configuration: &bq.JobConfiguration{Load: &bq.JobConfigurationLoad{}},
		Status:        &bq.JobStatus{State: state, Errors: errs},
	}
	if len(errs) > 0 {
		job.Status.ErrorResult = errs[0]
	}
	return job
}

// copyJob returns the resource of a copy job. A nil errResult means that the job
// has no error.
func copyJob(id, state string, errResult *bq.ErrorProto) *bq.Job {
	return &bq.Job{
		JobReference: jobRef(id),
		Configuration: &bq.JobConfiguration{Copy: &bq.JobConfigurationTableCopy{
			SourceTable: tableRef("src"), DestinationTable: tableRef("dest"),
		}},
		Status: &bq.JobStatus{State: state, ErrorResult: errResult},
	}
}

// tableRef returns a reference to a table in the source's dataset.
func tableRef(name string) *bq.TableReference {
	return &bq.TableReference{ProjectId: "proj", DatasetId: "ds", TableId: name}
}

// fakeUpload is the upload of a load job's data.
type fakeUpload struct {
	job  *bq.Job
	data []byte
}

// lines returns the lines of the data.
func (u *fakeUpload) lines() []string {
	return strings.Split(strings.TrimSuffix(string(u.data), "\n"), "\n")
}

// acceptUploads returns a handler for routeUpload that accepts an upload in one
// request or, as Google's client sends a big one, in chunks. Once an upload is
// complete, which is when BigQuery starts the job, the handler returns what
// submit does.
func acceptUploads(f *fakeBQ, submit func(r *fakeReq, u *fakeUpload) fakeResp) fakeHandler {
	var mu sync.Mutex
	chunked := map[string]*fakeUpload{}

	return func(r *fakeReq) fakeResp {
		contentRange := r.Header.Get("Content-Range")
		if r.Query.Get("uploadType") == "multipart" {
			u, err := parseUpload(r)
			if err != nil {
				f.t.Errorf("invalid upload: %v", err)
				return fakeResp{code: http.StatusBadRequest}
			}
			return submit(r, u)
		}

		mu.Lock()
		if contentRange == "" {
			defer mu.Unlock()
			u := &fakeUpload{job: &bq.Job{}}
			if err := json.Unmarshal(r.Body, u.job); err != nil {
				f.t.Errorf("invalid upload: %v", err)
			}
			id := u.job.JobReference.JobId
			chunked[id] = u
			return fakeResp{header: http.Header{"Location": {f.srv.URL + "/upload/projects/proj/jobs?upload_id=" + id}}}
		}
		u := chunked[r.Query.Get("upload_id")]
		start, total, err := parseContentRange(contentRange)
		if err != nil || start > len(u.data) {
			f.t.Errorf("invalid range %q after %d bytes: %v", contentRange, len(u.data), err)
			mu.Unlock()
			return fakeResp{code: http.StatusBadRequest}
		}
		// If the client sends a chunk again, it replaces the earlier one.
		u.data = append(u.data[:start], r.Body...)
		size := len(u.data)
		mu.Unlock()

		if total < 0 {
			return fakeResp{header: http.Header{"X-Http-Status-Code-Override": {"308"}}}
		}
		if total != size {
			f.t.Errorf("got %d bytes, but the range is %q", size, contentRange)
		}
		return submit(r, u)
	}
}

// parseContentRange returns the offset at which a chunk starts, and the total
// size of the upload, which is -1 unless the chunk is the last. The range is
// "bytes 0-9/*", "bytes 10-19/20" or, for an empty last chunk, "bytes */20".
func parseContentRange(s string) (start, total int, err error) {
	bounds, totalText, _ := strings.Cut(strings.TrimPrefix(s, "bytes "), "/")
	total = -1
	if totalText != "*" {
		if total, err = strconv.Atoi(totalText); err != nil {
			return 0, 0, err
		}
	}
	if bounds == "*" {
		return total, total, nil
	}
	startText, _, _ := strings.Cut(bounds, "-")
	start, err = strconv.Atoi(startText)
	return start, total, err
}

// parseUpload returns the content of an upload that's in one request.
func parseUpload(r *fakeReq) (*fakeUpload, error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	parts := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
	jobPart, err := parts.NextPart()
	if err != nil {
		return nil, err
	}
	u := &fakeUpload{job: &bq.Job{}}
	if err = json.NewDecoder(jobPart).Decode(u.job); err != nil {
		return nil, err
	}
	dataPart, err := parts.NextPart()
	if err != nil {
		return nil, err
	}
	u.data, err = io.ReadAll(dataPart)
	return u, err
}

// insertedID returns the job ID in a jobs.insert request.
func insertedID(t *testing.T, r *fakeReq) string {
	t.Helper()
	var job bq.Job
	r.decode(t, &job)
	require.NotNil(t, job.JobReference)
	return job.JobReference.JobId
}

// insertedJobs returns the configurations of the jobs in the jobs.insert
// requests received so far.
func (f *fakeBQ) insertedJobs() []*bq.JobConfiguration {
	f.t.Helper()
	var jobs []*bq.JobConfiguration
	for _, r := range f.requests(routeInsert) {
		var job bq.Job
		r.decode(f.t, &job)
		jobs = append(jobs, job.Configuration)
	}
	return jobs
}

// statements returns the SQL of the query jobs received so far.
func (f *fakeBQ) statements() []string {
	f.t.Helper()
	var stmts []string
	for _, job := range f.insertedJobs() {
		require.NotNil(f.t, job.Query, "expected only queries")
		stmts = append(stmts, job.Query.Query)
	}
	return stmts
}

func TestFieldMask(t *testing.T) {
	testCases := []struct{ mask, want string }{
		{"a", `{"a":1}`},
		{"a,b", `{"a":1,"b":{"c":[{"d":2,"e":3}],"f":4}}`},
		{"b/f,a", `{"a":1,"b":{"f":4}}`},
		{"b/c/d", `{"b":{"c":[{"d":2}]}}`},
		{"b(c(e),f),x", `{"b":{"c":[{"e":3}],"f":4}}`},
		{"b(c/e),a", `{"a":1,"b":{"c":[{"e":3}]}}`},
	}
	for _, tc := range testCases {
		t.Run(tc.mask, func(t *testing.T) {
			var v any
			require.NoError(t, json.Unmarshal([]byte(`{"a":1,"b":{"c":[{"d":2,"e":3}],"f":4},"g":5}`), &v))
			mask, rest := parseMask(tc.mask)
			require.Empty(t, rest)
			got, err := json.Marshal(mask.apply(v))
			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(got))
		})
	}
}
