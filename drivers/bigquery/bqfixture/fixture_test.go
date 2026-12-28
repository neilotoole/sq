package bqfixture

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// testNow is the current time in the tests.
var testNow = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func TestSweep(t *testing.T) {
	f := newFakeBQ(t)
	for name, ds := range map[string]*fakeDataset{
		"sq_test_run_old":      {labels: labeled("complete_1234abcd"), created: testNow.Add(-25 * time.Hour)},
		"sq_test_run_failed":   {labels: labeled("building"), created: testNow.Add(-25 * time.Hour)},
		"sq_test_run_young":    {labels: labeled("complete_1234abcd"), created: testNow.Add(-23 * time.Hour)},
		"sq_test_run_no_label": {created: testNow.Add(-25 * time.Hour)},
		"sq_test_run_no_time":  {labels: labeled("building")},
		"sq_test_dev_pinned":   {labels: labeled("complete_1234abcd"), created: testNow.Add(-1000 * time.Hour)},
		"sq_test_other":        {labels: labeled("complete_1234abcd"), created: testNow.Add(-1000 * time.Hour)},
		"prod":                 {labels: labeled("complete_1234abcd"), created: testNow.Add(-1000 * time.Hour)},
		"prod_sq_test_run_old": {labels: labeled("complete_1234abcd"), created: testNow.Add(-1000 * time.Hour)},
	} {
		f.datasets[name] = ds
	}
	before := slices.Collect(maps.Keys(f.datasets))

	deleted, err := newTestFixture(t, f, "sq_test_dev_a").Sweep(t.Context())
	require.NoError(t, err)
	want := []string{"sq_test_run_failed", "sq_test_run_old"}
	require.ElementsMatch(t, want, deleted)

	left := slices.Collect(maps.Keys(f.datasets))
	require.ElementsMatch(t, before, append(left, want...))
}

// TestSweep_ReadsLabelBeforeDelete verifies that a dataset that no longer has
// the label is kept, even though the list says that it has.
func TestSweep_ReadsLabelBeforeDelete(t *testing.T) {
	f := newFakeBQ(t)
	const name = "sq_test_run_old"
	f.datasets[name] = &fakeDataset{labels: labeled("building"), created: testNow.Add(-25 * time.Hour)}
	f.onList = func() { f.datasets[name].labels = nil }

	deleted, err := newTestFixture(t, f, "sq_test_dev_a").Sweep(t.Context())
	require.NoError(t, err)
	require.Empty(t, deleted)
	require.Contains(t, f.datasets, name)
}

// TestSweep_Errors verifies that a sweep goes on after a dataset that it can't
// read or delete, and returns every error.
func TestSweep_Errors(t *testing.T) {
	f := newFakeBQ(t)
	for _, name := range []string{"sq_test_run_a", "sq_test_run_b", "sq_test_run_c", "sq_test_run_d"} {
		f.datasets[name] = &fakeDataset{labels: labeled("building"), created: testNow.Add(-25 * time.Hour)}
	}
	f.fail = map[string]bool{"DELETE sq_test_run_a": true, "GET sq_test_run_b": true}
	f.unavailable = map[string]bool{"DELETE sq_test_run_c": true}

	fx := newTestFixture(t, f, "sq_test_dev_a")
	fx.requestTimeout = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deleted, err := fx.Sweep(ctx)
	require.Equal(t, []string{"sq_test_run_d"}, deleted)
	require.ErrorContains(t, err, "delete dataset {sq_test_run_a}: googleapi: Error 403: fake failure")
	require.ErrorContains(t, err, "dataset {sq_test_run_b}: googleapi: Error 403: fake failure")
	require.ErrorContains(t, err, "delete dataset {sq_test_run_c}: ")
	require.ErrorContains(t, err, "fake outage")
}

func TestDrop(t *testing.T) {
	testCases := []struct {
		name        string
		labels      map[string]string
		wantErr     string
		wantDeleted bool
	}{
		{name: "sq_test_dev_a", labels: labeled("complete_1234abcd"), wantDeleted: true},
		{name: "sq_test_run_young", labels: labeled("building"), wantDeleted: true},
		{name: "sq_test_dev_no_label", wantErr: "isn't a fixture dataset"},
		{
			name: "sq_test_dev_other_label", labels: map[string]string{"env": "sq_test_fixture"},
			wantErr: "isn't a fixture dataset",
		},
		{name: "prod", labels: labeled("complete_1234abcd"), wantErr: "invalid fixture dataset name"},
		{name: "my_sq_test_a", labels: labeled("complete_1234abcd"), wantErr: "invalid fixture dataset name"},
		{name: "sq_test_", labels: labeled("complete_1234abcd"), wantErr: "invalid fixture dataset name"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.datasets[tc.name] = &fakeDataset{labels: tc.labels, created: testNow}
			f.datasets["sq_test_dev_bystander"] = &fakeDataset{labels: labeled("building"), created: testNow}

			deleted, err := newTestFixture(t, f, "sq_test_dev_pinned").Drop(t.Context(), tc.name)
			require.Equal(t, tc.wantDeleted, deleted)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Contains(t, f.datasets, tc.name)
			} else {
				require.NoError(t, err)
				require.NotContains(t, f.datasets, tc.name)
			}
			require.Contains(t, f.datasets, "sq_test_dev_bystander")
		})
	}
}

func TestDrop_Missing(t *testing.T) {
	deleted, err := newTestFixture(t, newFakeBQ(t), "sq_test_dev_a").Drop(t.Context(), "sq_test_dev_missing")
	require.NoError(t, err)
	require.False(t, deleted)
}

func TestEnsure_Build(t *testing.T) {
	testCases := []struct {
		dataset      string
		wantExpireMS int64
	}{
		{dataset: "sq_test_dev_a"},
		{dataset: "sq_test_run_gh1_1", wantExpireMS: 24 * 60 * 60 * 1000},
	}
	for _, tc := range testCases {
		t.Run(tc.dataset, func(t *testing.T) {
			f := newFakeBQ(t)
			f.datasets["sq_test_run_old"] = &fakeDataset{labels: labeled("building"), created: testNow.Add(-25 * time.Hour)}
			fx := newTestFixture(t, f, tc.dataset)
			require.NoError(t, fx.ensure(t.Context()))

			ds := f.datasets[tc.dataset]
			require.NotNil(t, ds)
			require.Equal(t, labeled("complete_"+fx.sakila.hash), ds.labels)
			require.Equal(t, tc.wantExpireMS, ds.tableExpireMS)
			require.Equal(t, sakila.AllTbls(), slices.Sorted(maps.Keys(ds.loads)))
			require.Equal(t, fx.sakila.data, ds.loads)
			require.Equal(t, sakila.AllTbls(), created(t, "TABLE", ds.sqlOf("CREATE TABLE")))
			require.Equal(t, sakila.AllViews(), created(t, "VIEW", ds.sqlOf("CREATE VIEW")))
			require.Len(t, ds.sqlOf("ALTER TABLE"), len(fx.sakila.constraints))
			for _, q := range ds.sqlOf("CREATE VIEW") {
				require.Contains(t, q, "FROM `proj."+tc.dataset+"`.")
				require.NotContains(t, q, "{ds}")
			}
			require.NotContains(t, f.datasets, "sq_test_run_old", "a build sweeps old datasets")

			// The second call reuses the dataset.
			f.reset()
			require.NoError(t, newTestFixture(t, f, tc.dataset).ensure(t.Context()))
			require.Equal(t, []string{"GET " + tc.dataset}, f.calls)
		})
	}
}

// TestEnsure_Existing verifies that a dataset that can't be used is an error,
// and isn't changed.
func TestEnsure_Existing(t *testing.T) {
	testCases := []struct {
		name    string
		labels  map[string]string
		wantErr string
	}{
		{name: "not_ours", wantErr: "isn't a fixture dataset"},
		{name: "building", labels: labeled("building"), wantErr: "its build failed, was interrupted or is still running"},
		{name: "other_files", labels: labeled("complete_00000000"), wantErr: "was built from different Sakila files"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.datasets["sq_test_dev_a"] = &fakeDataset{labels: tc.labels, created: testNow}
			err := newTestFixture(t, f, "sq_test_dev_a").ensure(t.Context())
			require.ErrorContains(t, err, tc.wantErr)
			require.Equal(t, []string{"GET sq_test_dev_a"}, f.calls)
		})
	}
}

// TestEnsure_Expired verifies that a run dataset whose tables have expired is
// an error, and isn't changed.
func TestEnsure_Expired(t *testing.T) {
	testCases := []struct {
		dataset string
		age     time.Duration
		wantErr string
	}{
		{dataset: "sq_test_run_gh1_1", age: 24 * time.Hour, wantErr: "its tables have expired"},
		{dataset: "sq_test_run_gh1_1", age: 23 * time.Hour},
		{dataset: "sq_test_dev_a", age: 1000 * time.Hour},
	}
	for _, tc := range testCases {
		t.Run(tc.dataset+"_"+tc.age.String(), func(t *testing.T) {
			f := newFakeBQ(t)
			fx := newTestFixture(t, f, tc.dataset)
			f.datasets[tc.dataset] = &fakeDataset{
				labels: labeled("complete_" + fx.sakila.hash), created: testNow.Add(-tc.age),
			}
			err := fx.ensure(t.Context())
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
			require.Equal(t, []string{"GET " + tc.dataset}, f.calls)
		})
	}
}

// TestEnsure_Unavailable verifies that ensure gives up on an API that keeps
// failing, although the caller's context has no deadline.
func TestEnsure_Unavailable(t *testing.T) {
	f := newFakeBQ(t)
	f.unavailable = map[string]bool{"GET sq_test_dev_a": true}
	fx := newTestFixture(t, f, "sq_test_dev_a")
	fx.requestTimeout = 200 * time.Millisecond

	done := make(chan error, 1)
	go func() { done <- fx.ensure(t.Context()) }()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "dataset {sq_test_dev_a}: ")
		require.ErrorContains(t, err, "fake outage")
	case <-time.After(5 * time.Second):
		require.Fail(t, "ensure didn't return")
	}
}

// TestEnsure_Lock verifies that a build holds the dataset's lock file from its
// first request to its last.
func TestEnsure_Lock(t *testing.T) {
	f := newFakeBQ(t)
	fx := newTestFixture(t, f, "sq_test_dev_a")
	lock, err := lockfile.New(filepath.Join(fx.lockDir, "sq-test-bq-sq_test_dev_a.lock"))
	require.NoError(t, err)

	calls := 0
	f.onCall = func(call string) {
		calls++
		assert.True(t, lock.HeldByProcess(), call)
	}
	require.NoError(t, fx.ensure(t.Context()))
	// Read, create, 34 statements, 16 loads, read and update.
	require.Equal(t, 2+34+16+2, calls)
	require.False(t, lock.HeldByProcess())
}

// TestEnsure_BuildFails verifies that a failed build leaves its dataset marked
// as building, so that other processes fail at once instead of using it.
func TestEnsure_BuildFails(t *testing.T) {
	for _, fail := range []string{"CREATE TABLE film ", "ALTER TABLE film\n", "LOAD film", "CREATE VIEW film_list "} {
		t.Run(strings.TrimSpace(fail), func(t *testing.T) {
			f := newFakeBQ(t)
			f.fail = map[string]bool{fail: true}
			err := newTestFixture(t, f, "sq_test_run_gh1_1").ensure(t.Context())
			require.ErrorContains(t, err, "sq_test_run_gh1_1")
			require.ErrorContains(t, err, "fake failure")

			// Requests of the failed build can still be arriving.
			f.mu.Lock()
			require.Equal(t, labeled("building"), f.datasets["sq_test_run_gh1_1"].labels)
			f.fail = nil
			f.mu.Unlock()
			err = newTestFixture(t, f, "sq_test_run_gh1_1").ensure(t.Context())
			require.ErrorContains(t, err, "its build failed")
		})
	}
}

// TestEnsure_Replaced verifies that Ensure doesn't put its label on a dataset
// that replaced the one it built.
func TestEnsure_Replaced(t *testing.T) {
	f := newFakeBQ(t)
	const name = "sq_test_dev_a"
	f.onQuery = func(sql string) {
		if strings.HasPrefix(sql, "CREATE VIEW staff_list ") {
			f.datasets[name].labels = nil
		}
	}
	err := newTestFixture(t, f, name).ensure(t.Context())
	require.ErrorContains(t, err, "was replaced or changed")
	require.Empty(t, f.datasets[name].labels)
}

// newTestFixture returns a Fixture for dataset, which uses f.
func newTestFixture(t *testing.T, f *fakeBQ, dataset string) *Fixture {
	t.Helper()
	client, err := bigquery.NewClient(t.Context(), "bill",
		option.WithEndpoint(f.srv.URL), option.WithoutAuthentication())
	require.NoError(t, err)
	fx, err := newFixture(&Config{Project: "proj", BillingProject: "bill", Dataset: dataset}, client)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fx.Close()) })
	fx.now = func() time.Time { return testNow }
	fx.lockDir = tu.TempDir(t)
	return fx
}

// labeled returns the labels of a fixture dataset in the given state.
func labeled(state string) map[string]string {
	return map[string]string{"sq_test_fixture": state}
}

// fakeBQ is an HTTP server that stands in for the BigQuery REST API. It keeps
// datasets, and records the statements and load jobs that it gets, which all
// succeed at once.
type fakeBQ struct {
	t        *testing.T
	srv      *httptest.Server
	datasets map[string]*fakeDataset

	// fail has the calls that fail: such as "DELETE ds", "LOAD tbl", or the
	// start of a statement.
	fail map[string]bool

	// unavailable has the calls to a dataset that get a 503, which Google's client
	// retries.
	unavailable map[string]bool

	// onCall is called for each call to a dataset, and each job that starts.
	onCall func(call string)

	// onList is called before the datasets are listed, but its effect isn't in
	// the list. onQuery is called for each statement.
	onList  func()
	onQuery func(sql string)

	// jobErrs has the error of each failed job, by job ID.
	jobErrs map[string]*bq.ErrorProto

	// calls has each call to a dataset, such as "GET ds".
	calls []string

	mu sync.Mutex
}

// fakeDataset is a dataset of fakeBQ.
type fakeDataset struct {
	created       time.Time
	labels        map[string]string
	loads         map[string][]byte // The uploaded file, by table.
	sql           []string
	tableExpireMS int64
}

// sqlOf returns the dataset's statements that start with prefix.
func (d *fakeDataset) sqlOf(prefix string) []string {
	var got []string
	for _, s := range d.sql {
		if strings.HasPrefix(s, prefix) {
			got = append(got, s)
		}
	}
	return got
}

// newFakeBQ starts a fake BigQuery server, which is closed when t ends.
func newFakeBQ(t *testing.T) *fakeBQ {
	t.Helper()
	f := &fakeBQ{t: t, datasets: map[string]*fakeDataset{}, jobErrs: map[string]*bq.ErrorProto{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/proj/datasets", f.list)
	mux.HandleFunc("POST /projects/proj/datasets", f.create)
	mux.HandleFunc("/projects/proj/datasets/{ds}", f.dataset)
	mux.HandleFunc("POST /projects/bill/jobs", f.query)
	mux.HandleFunc("POST /upload/bigquery/v2/projects/bill/jobs", f.load)
	mux.HandleFunc("GET /projects/bill/jobs/{job}", f.job)
	mux.HandleFunc("GET /projects/bill/queries/{job}", f.job)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotImplemented)
	})
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return // The client went away, as it does when another job fails.
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		f.mu.Lock()
		defer f.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// reset forgets the calls so far.
func (f *fakeBQ) reset() { f.calls = nil }

// called records a call to a dataset.
func (f *fakeBQ) called(call string) {
	f.calls = append(f.calls, call)
	if f.onCall != nil {
		f.onCall(call)
	}
}

// list handles datasets.list. As it returns datasets without the label too, the
// tests show that the fixture doesn't rely on the list's filter.
func (f *fakeBQ) list(w http.ResponseWriter, r *http.Request) {
	assert.Equal(f.t, "labels.sq_test_fixture", r.URL.Query().Get("filter"))
	var resp bq.DatasetList
	for _, name := range slices.Sorted(maps.Keys(f.datasets)) {
		resp.Datasets = append(resp.Datasets, &bq.DatasetListDatasets{
			DatasetReference: &bq.DatasetReference{ProjectId: "proj", DatasetId: name},
			Labels:           f.datasets[name].labels,
		})
	}
	if f.onList != nil {
		f.onList()
	}
	f.respond(w, http.StatusOK, &resp)
}

// create handles datasets.insert.
func (f *fakeBQ) create(w http.ResponseWriter, r *http.Request) {
	var req bq.Dataset
	if !f.decode(w, r.Body, &req) {
		return
	}
	name := req.DatasetReference.DatasetId
	f.called("CREATE " + name)
	if f.datasets[name] != nil {
		f.respondErr(w, http.StatusConflict, "duplicate", "Already Exists: Dataset proj:"+name)
		return
	}
	f.datasets[name] = &fakeDataset{
		created: testNow, labels: req.Labels, tableExpireMS: req.DefaultTableExpirationMs, loads: map[string][]byte{},
	}
	f.respond(w, http.StatusOK, &req)
}

// dataset handles datasets.get, patch and delete.
func (f *fakeBQ) dataset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("ds")
	call := r.Method + " " + name
	f.called(call)
	ds := f.datasets[name]
	switch {
	case f.unavailable[call]:
		f.respondErr(w, http.StatusServiceUnavailable, "backendError", "fake outage")
		return
	case ds == nil:
		f.respondErr(w, http.StatusNotFound, "notFound", "Not found: Dataset proj:"+name)
		return
	case f.fail[call]:
		f.respondErr(w, http.StatusForbidden, "accessDenied", "fake failure")
		return
	case r.Method == http.MethodDelete:
		assert.Equal(f.t, "true", r.URL.Query().Get("deleteContents"))
		delete(f.datasets, name)
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodPatch:
		assert.Equal(f.t, "etag-"+ds.labels[Label], r.Header.Get("If-Match"))
		var req bq.Dataset
		if !f.decode(w, r.Body, &req) {
			return
		}
		ds.labels = req.Labels
	}

	resp := &bq.Dataset{Labels: ds.labels, Etag: "etag-" + ds.labels[Label], Location: "US"}
	if !ds.created.IsZero() {
		resp.CreationTime = ds.created.UnixMilli()
	}
	f.respond(w, http.StatusOK, resp)
}

// query handles jobs.insert for a query.
func (f *fakeBQ) query(w http.ResponseWriter, r *http.Request) {
	var req bq.Job
	if !f.decode(w, r.Body, &req) {
		return
	}
	q := req.Configuration.Query
	assert.Equal(f.t, "proj", q.DefaultDataset.ProjectId)
	ds := f.datasets[q.DefaultDataset.DatasetId]
	if ds == nil {
		f.respondErr(w, http.StatusNotFound, "notFound", "Not found: Dataset proj:"+q.DefaultDataset.DatasetId)
		return
	}
	ds.sql = append(ds.sql, q.Query)
	if f.onQuery != nil {
		f.onQuery(q.Query)
	}
	f.startJob(w, &req, q.Query)
}

// load handles jobs.insert for a load job, whose file is in the request.
func (f *fakeBQ) load(w http.ResponseWriter, r *http.Request) {
	var req bq.Job
	file, err := readUpload(r, &req)
	if !assert.NoError(f.t, err) {
		f.respondErr(w, http.StatusBadRequest, "invalid", "invalid upload")
		return
	}

	cfg := req.Configuration.Load
	assert.Equal(f.t, "NEWLINE_DELIMITED_JSON", cfg.SourceFormat)
	assert.Equal(f.t, "CREATE_NEVER", cfg.CreateDisposition)
	assert.Empty(f.t, cfg.WriteDisposition, "WRITE_EMPTY removes the table's constraints")
	assert.Equal(f.t, "proj", cfg.DestinationTable.ProjectId)
	ds := f.datasets[cfg.DestinationTable.DatasetId]
	if ds == nil {
		f.respondErr(w, http.StatusNotFound, "notFound", "Not found: Dataset proj:"+cfg.DestinationTable.DatasetId)
		return
	}
	ds.loads[cfg.DestinationTable.TableId] = file
	f.startJob(w, &req, "LOAD "+cfg.DestinationTable.TableId)
}

// readUpload reads the two parts of an upload: the job, and its file.
func readUpload(r *http.Request, job *bq.Job) (file []byte, err error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	mr := multipart.NewReader(r.Body, params["boundary"])
	part, err := mr.NextPart()
	if err != nil {
		return nil, err
	}
	if err = json.NewDecoder(part).Decode(job); err != nil {
		return nil, err
	}
	if part, err = mr.NextPart(); err != nil {
		return nil, err
	}
	return io.ReadAll(part)
}

// startJob responds to jobs.insert. The job fails if f.fail has a prefix of
// what the job does.
func (f *fakeBQ) startJob(w http.ResponseWriter, job *bq.Job, what string) {
	if f.onCall != nil {
		f.onCall(what)
	}
	for prefix := range f.fail {
		if strings.HasPrefix(what, prefix) {
			f.jobErrs[job.JobReference.JobId] = &bq.ErrorProto{Reason: "invalid", Message: "fake failure"}
		}
	}
	job.Status = &bq.JobStatus{State: "RUNNING"}
	f.respond(w, http.StatusOK, job)
}

// job handles jobs.get and jobs.getQueryResults, for a job that is done.
func (f *fakeBQ) job(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("job")
	jobErr := f.jobErrs[id]
	ref := &bq.JobReference{ProjectId: "bill", JobId: id, Location: "US"}
	if strings.Contains(r.URL.Path, "/queries/") {
		if jobErr != nil {
			f.respondErr(w, http.StatusBadRequest, jobErr.Reason, jobErr.Message)
			return
		}
		f.respond(w, http.StatusOK, &bq.GetQueryResultsResponse{JobComplete: true, JobReference: ref})
		return
	}
	f.respond(w, http.StatusOK, &bq.Job{
		JobReference:  ref,
		Configuration: &bq.JobConfiguration{Load: &bq.JobConfigurationLoad{DestinationTable: &bq.TableReference{}}},
		Status:        &bq.JobStatus{State: "DONE", ErrorResult: jobErr},
	})
}

// decode unmarshals a request's body. If that fails, it fails the test, sends
// an error response, and returns false.
func (f *fakeBQ) decode(w http.ResponseWriter, r io.Reader, v any) bool {
	if !assert.NoError(f.t, json.NewDecoder(r).Decode(v)) {
		f.respondErr(w, http.StatusBadRequest, "invalid", "invalid request")
		return false
	}
	return true
}

func (f *fakeBQ) respond(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body) // Fails if the client went away.
}

func (f *fakeBQ) respondErr(w http.ResponseWriter, code int, reason, msg string) {
	f.respond(w, code, map[string]any{"error": map[string]any{
		"code": code, "message": msg, "errors": []any{map[string]any{"reason": reason, "message": msg}},
	}})
}

// gunzip returns the decompressed form of b.
func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(got)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}
