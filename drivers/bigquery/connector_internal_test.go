package bigquery

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh/tu"
)

// tokenServer is a login server on this machine.
type tokenServer struct {
	*httptest.Server
	hits atomic.Int64
}

// newTokenServer returns a login server. If reject is true, it refuses every
// login, with a response that echoes the request.
func newTokenServer(t *testing.T, reject bool) *tokenServer {
	t.Helper()
	ts := &tokenServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if reject {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": "invalid_grant", "error_description": "Invalid JWT Signature.", "echo": string(body),
			})
			return
		}
		_, _ = w.Write([]byte(`{"access_token": "tok3n", "token_type": "Bearer", "expires_in": 3600}`))
	}))
	t.Cleanup(ts.Close)
	return ts
}

// writeKeyFile writes a service account key file whose login goes to tokenURL,
// and returns its path and its private key's text.
func writeKeyFile(t *testing.T, tokenURL string) (path, key string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	key = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	b, err := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "p", "client_email": "a@example.com", "private_key_id": "k1",
		"private_key": key, "token_uri": tokenURL,
	})
	require.NoError(t, err)
	return writeFile(t, "key.json", string(b)), key
}

// writeFile writes a file with content to a new temp dir, and returns its path.
func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(tu.TempDir(t), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestOpen_CredentialsFile(t *testing.T) {
	decoyLogin := newTokenServer(t, false)
	decoy, _ := writeKeyFile(t, decoyLogin.URL)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", decoy)

	rejecting := newTokenServer(t, true)
	rejected, key := writeKeyFile(t, rejecting.URL)

	testCases := []struct {
		name, path, want string
	}{
		{"missing", filepath.Join(tu.TempDir(t), "nope.json"), ""},
		{"directory", tu.TempDir(t), ""},
		{"empty", writeFile(t, "a.json", ""), "not valid JSON"},
		{"invalid_json", writeFile(t, "a.json", `{"private_key": "s3cret`), "not valid JSON"},
		{"no_type", writeFile(t, "a.json", `{"private_key": "s3cret"}`), "unsupported credentials type"},
		{"unknown_type", writeFile(t, "a.json", `{"type": "foo", "private_key": "s3cret"}`), "unsupported credentials type"},
		{"bad_key", writeFile(t, "a.json", `{"type": "service_account", "private_key": "s3cret"}`), ""},
		{"login_rejected", rejected, "invalid_grant: Invalid JWT Signature."},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			cfg := testConfig()
			cfg.CredentialsFile = tc.path
			ctx, log := logContext(t)
			c := newConnector(cfg, option.WithEndpoint(f.srv.URL))
			_, err := c.open(ctx)
			require.ErrorContains(t, err, "@bq")
			require.ErrorContains(t, err, tc.path)
			require.ErrorContains(t, err, tc.want)
			require.Equal(t, 1, strings.Count(err.Error(), tc.path), err.Error())

			for _, txt := range []string{err.Error(), fmt.Sprintf("%+v", err), log.String()} {
				require.NotContains(t, txt, "s3cret")
				require.NotContains(t, txt, "assertion")
				require.NotContains(t, txt, strings.Split(key, "\n")[1])
			}
			require.Empty(t, f.requests())
			require.Zero(t, decoyLogin.hits.Load(), "must not fall back to the default login")
		})
	}
	require.Positive(t, rejecting.hits.Load())
}

func TestOpen_CredentialsFile_Valid(t *testing.T) {
	decoyLogin, login := newTokenServer(t, false), newTokenServer(t, false)
	decoy, _ := writeKeyFile(t, decoyLogin.URL)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", decoy)

	f := newFakeBQ(t)
	schema := schemaOf(col("iv", "INTERVAL"))
	f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", schema, "", rawRowOf("0-0 1 0:0:0")) })
	f.handle(routeResults, func(*fakeReq) fakeResp { return resultPage("job1", schema, "", rawRowOf("0-0 1 0:0:0")) })
	cfg := testConfig()
	cfg.CredentialsFile, _ = writeKeyFile(t, login.URL)
	c := newConnector(cfg, option.WithEndpoint(f.srv.URL))
	db := sql.OpenDB(c)
	defer func() { require.NoError(t, db.Close()) }()

	// The raw read uses another client, with the same login.
	var got string
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT 1").Scan(&got))
	require.Equal(t, "0-0 1 0:0:0", got)
	require.Len(t, f.requests(routeResults), 1)
	for _, r := range f.requests() {
		require.Equal(t, "Bearer tok3n", r.Header.Get("Authorization"), r.Route)
		require.Regexp(t, `^sq/`, r.Header.Get("User-Agent"), r.Route)
	}
	require.Positive(t, login.hits.Load())
	require.Zero(t, decoyLogin.hits.Load())
}

func TestOpen_DefaultLogin(t *testing.T) {
	rejecting := newTokenServer(t, true)
	path, _ := writeKeyFile(t, rejecting.URL)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", path)
	f := newFakeBQ(t)
	_, err := newConnector(testConfig(), option.WithEndpoint(f.srv.URL)).open(t.Context())
	require.ErrorContains(t, err, "@bq")
	require.ErrorContains(t, err, "GOOGLE_APPLICATION_CREDENTIALS")
	require.ErrorContains(t, err, path)
	require.Empty(t, f.requests())
}

func TestOpen_CredentialsTypes(t *testing.T) {
	for _, typ := range []string{
		"service_account", "authorized_user", "external_account", "external_account_authorized_user",
		"impersonated_service_account",
	} {
		t.Run(typ, func(t *testing.T) {
			got, err := credentialsType(writeFile(t, "a.json", `{"type": "`+typ+`"}`))
			require.NoError(t, err)
			require.Equal(t, option.CredentialsType(typ), got)
		})
	}
}

func TestOpen_Location(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeDatasetGet, func(*fakeReq) fakeResp { return respOK(&bq.Dataset{Location: "asia-south1"}) })
	require.Equal(t, defaultWaits, newConnector(testConfig()).waits)
	db, c := openFake(t, f, testConfig())
	client, err := c.open(t.Context())
	require.NoError(t, err)
	require.Equal(t, "asia-south1", client.Location)
	require.Equal(t, "bill", client.Project())
	require.Equal(t, "proj", c.dataset().ProjectID)
	require.Equal(t, "ds", c.dataset().DatasetID)
	require.Contains(t, f.requests()[0].Path, "projects/proj/datasets/ds")

	// The client is shared by all connections.
	again, err := c.open(t.Context())
	require.NoError(t, err)
	require.Same(t, client, again)
	require.Len(t, f.requests(), 1)

	require.NoError(t, db.PingContext(t.Context()))
	require.Len(t, f.requests(routeDatasetGet), 2)
}

func TestOpen_MissingDataset(t *testing.T) {
	respond := func(code int) fakeHandler {
		return func(*fakeReq) fakeResp { return respErr(code, "x", "server says no") }
	}

	t.Run("not_found", func(t *testing.T) {
		f := newFakeBQ(t)
		f.handle(routeDatasetGet, respond(http.StatusNotFound))
		db, c := openFake(t, f, testConfig())
		client, err := c.open(t.Context())
		require.NoError(t, err)
		require.Empty(t, client.Location)
		require.NoError(t, db.PingContext(t.Context()))
	})

	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			f := newFakeBQ(t)
			f.handle(routeDatasetGet, respond(code))
			db, c := openFake(t, f, testConfig())
			_, err := c.open(t.Context())
			require.ErrorContains(t, err, "server says no")
			require.ErrorContains(t, err, "@bq")
			require.Error(t, db.PingContext(t.Context()))

			// A failure isn't remembered, but Ping reads the dataset each time.
			f.handle(routeDatasetGet, func(*fakeReq) fakeResp { return respOK(&bq.Dataset{Location: "EU"}) })
			require.NoError(t, db.PingContext(t.Context()))
			f.handle(routeDatasetGet, respond(code))
			require.ErrorContains(t, db.PingContext(t.Context()), "server says no")
		})
	}
}

func TestOpen_NoDataset(t *testing.T) {
	cfg := testConfig()
	cfg.Dataset = ""
	f := newFakeBQ(t)
	f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
	db, c := openFake(t, f, cfg)
	client, err := c.open(t.Context())
	require.NoError(t, err)
	require.Empty(t, client.Location)
	require.NoError(t, db.PingContext(t.Context()))

	reqs := f.requests()
	require.Len(t, reqs, 2)
	for _, r := range reqs {
		require.Contains(t, r.Path, "projects/proj/datasets")
		require.Equal(t, "1", r.Query.Get("maxResults"))
	}

	f.handle(routeDatasets, func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "accessDenied", "no") })
	require.Error(t, db.PingContext(t.Context()))
}

func TestWithConnector(t *testing.T) {
	db, c := openFake(t, newFakeBQ(t), testConfig())
	db.SetMaxOpenConns(1)
	errBoom := errors.New("boom")

	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	require.ErrorIs(t, withConnector(t.Context(), conn, func(got *connector) error {
		require.Same(t, c, got)
		// The connection isn't locked while fn runs.
		return errz.Append(errBoom, conn.PingContext(t.Context()))
	}), errBoom)
	require.NoError(t, conn.Close())

	require.ErrorIs(t, withConnector(t.Context(), db, func(got *connector) error {
		require.Same(t, c, got)
		// Nor is it taken from the pool.
		return errz.Append(errBoom, db.PingContext(t.Context()))
	}), errBoom)

	require.Error(t, withConnector(t.Context(), nil, func(*connector) error { return nil }))
}

func TestErrw(t *testing.T) {
	require.NoError(t, errw(nil))

	apiErr := func(code int, reason, msg string) error {
		return &googleapi.Error{Code: code, Message: msg, Errors: []googleapi.ErrorItem{{Reason: reason, Message: msg}}}
	}

	t.Run("not_found", func(t *testing.T) {
		for _, err := range []error{
			apiErr(http.StatusNotFound, "notFound", "Not found: Table p:d.t"),
			&bigquery.Error{Reason: "notFound", Message: "Not found: Table p:d.t"},
		} {
			got := errw(err)
			var notExist *driver.NotExistError
			require.ErrorAs(t, got, &notExist)
			require.ErrorIs(t, got, err)
			require.Empty(t, notExist.Name)
			require.ErrorContains(t, got, "Not found: Table p:d.t")
			// Another call changes nothing.
			require.Equal(t, got.Error(), errw(got).Error())
			require.Equal(t, "x: "+got.Error(), errw(errz.Wrap(got, "x")).Error())
		}
	})

	t.Run("bytes_billed", func(t *testing.T) {
		const msg = "Query exceeded limit for bytes billed: 10737418240. 38482739200 or higher required."
		for _, err := range []error{
			apiErr(http.StatusInternalServerError, "bytesBilledLimitExceeded", msg),
			&bigquery.Error{Reason: "bytesBilledLimitExceeded", Message: msg},
		} {
			got := errw(err).Error()
			require.Contains(t, got, "10737418240")
			require.Contains(t, got, "38482739200")
			require.Contains(t, got, "driver.bigquery.max-bytes-billed")
		}

		// The text may change.
		got := errw(&bigquery.Error{Reason: "bytesBilledLimitExceeded", Message: "Too big."}).Error()
		require.Contains(t, got, "Too big.")
		require.Contains(t, got, "driver.bigquery.max-bytes-billed")
	})

	t.Run("text_unchanged", func(t *testing.T) {
		const msg = "Cannot query over table 'p.d.t' without a filter over column(s) \"day\"\n" +
			"that can be used for partition elimination"
		require.ErrorContains(t, errw(apiErr(http.StatusBadRequest, "invalidQuery", msg)), msg)
		require.ErrorContains(t, errw(&bigquery.Error{Reason: "invalidQuery", Message: msg}), msg)
	})

	t.Run("no_message", func(t *testing.T) {
		require.ErrorContains(t, errw(&googleapi.Error{Code: 502, Body: "<html>"}), "HTTP 502")
	})

	t.Run("request_failed", func(t *testing.T) {
		err := &url.Error{Op: "Put", URL: "https://example.com/upload?upload_id=s3cret", Err: io.ErrUnexpectedEOF}
		got := errw(err)
		require.EqualError(t, got, "bigquery: request failed: unexpected EOF")
		require.ErrorIs(t, got, io.ErrUnexpectedEOF)
	})

	t.Run("other", func(t *testing.T) {
		require.ErrorIs(t, errw(io.ErrUnexpectedEOF), io.ErrUnexpectedEOF)
	})
}

func TestClassifyExecErr(t *testing.T) {
	bare4xx := errw(&googleapi.Error{Code: http.StatusBadRequest, Message: "x"})
	testCases := []struct {
		name      string
		err       error
		submitted bool
		want      driver.ExecErrClass
	}{
		{"not_submitted", errz.New("x"), false, driver.ExecErrLocal},
		{
			"rejected", errz.Wrap(&outcomeError{error: io.EOF, Class: driver.ExecErrRejected}, "x"), true,
			driver.ExecErrRejected,
		},
		{"local", &outcomeError{error: io.EOF, Class: driver.ExecErrLocal}, true, driver.ExecErrLocal},
		{"unconfirmed", &outcomeError{error: io.EOF, Class: driver.ExecErrUnconfirmed}, true, driver.ExecErrUnconfirmed},
		{"bare_4xx", bare4xx, true, driver.ExecErrUnconfirmed},
		{"canceled", context.Canceled, true, driver.ExecErrUnconfirmed},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, classifyExecErr(tc.err, tc.submitted))
		})
	}
	require.ErrorIs(t, &outcomeError{error: io.EOF}, io.EOF)
}

func TestRunJob_Outcome(t *testing.T) {
	require.Equal(t, 10*time.Second, defaultWaits.finalState)

	const success = driver.ExecErrClass(-1)
	badRow := &bq.ErrorProto{Reason: "invalidQuery", Message: "bad row"}

	insertErr := func(code int) fakeHandler {
		return func(*fakeReq) fakeResp { return respErr(code, "x", "refused") }
	}
	insertDrop := func(*fakeReq) fakeResp { return fakeResp{drop: true} }
	getJob := func(state string, errResult *bq.ErrorProto) fakeHandler {
		return func(r *fakeReq) fakeResp { return respOK(queryJob(r.ID, state, 1, errResult)) }
	}
	getErr := func(code int) fakeHandler {
		return func(*fakeReq) fakeResp { return respErr(code, "x", "lookup failed") }
	}

	testCases := []struct {
		name string

		// insert is the submission's response. If nil, the job starts.
		insert fakeHandler

		// results is the response while waiting for the query. If nil, the job
		// has ended.
		results fakeHandler
		get     fakeHandler

		// cancel cancels the context while waiting, or, if insert is set, while
		// submitting.
		cancel bool

		noLocation bool
		wantText   string
		want       driver.ExecErrClass
		wantCancel bool
	}{
		{name: "success", get: getJob("DONE", nil), want: success},
		{
			// The API reports the job's error as an error of the request.
			name: "job_error", get: getJob("DONE", badRow),
			results: func(*fakeReq) fakeResp { return respErr(http.StatusBadRequest, "invalidQuery", "bad row") },
			want:    driver.ExecErrRejected, wantText: "bad row",
		},
		{name: "job_error_in_status", get: getJob("DONE", badRow), want: driver.ExecErrRejected, wantText: "bad row"},
		{
			name: "400_not_found", insert: insertErr(400), get: getErr(404),
			want: driver.ExecErrRejected, wantText: "refused",
		},
		{
			// Without a location, a lookup finds only jobs in the US and EU.
			name: "400_not_found_no_location", insert: insertErr(400), get: getErr(404), noLocation: true,
			want: driver.ExecErrUnconfirmed, wantText: "refused",
		},
		{name: "400_found", insert: insertErr(400), get: getJob("DONE", nil), want: success},
		{
			name: "400_lookup_fails", insert: insertErr(400), get: getErr(403),
			want: driver.ExecErrUnconfirmed, wantText: "refused",
		},
		{
			name: "503_then_409",
			insert: func(r *fakeReq) fakeResp {
				if r.N == 1 {
					return respErr(http.StatusServiceUnavailable, "backendError", "try again")
				}
				return respErr(http.StatusConflict, "duplicate", "Already Exists")
			},
			get: getJob("DONE", nil), want: success,
		},
		{
			// The job exists, wherever it is.
			name: "409_not_found", insert: insertErr(409), get: getErr(404), want: driver.ExecErrUnconfirmed,
		},
		{
			name: "5xx_not_found", insert: insertErr(501), get: getErr(404),
			want: driver.ExecErrUnconfirmed, wantText: "refused",
		},
		{name: "drop_not_found", insert: insertDrop, get: getErr(404), want: driver.ExecErrUnconfirmed},
		{
			// The job takes a moment to be visible.
			name: "drop_found_late", insert: insertDrop,
			get: func(r *fakeReq) fakeResp {
				if r.N < 3 {
					return respErr(http.StatusNotFound, "notFound", "no such job")
				}
				return respOK(queryJob(r.ID, "DONE", 1, nil))
			},
			want: success,
		},
		{name: "get_403", get: getErr(403), want: driver.ExecErrUnconfirmed, wantText: "lookup failed"},
		{
			name: "wait_fails_then_done",
			results: func(r *fakeReq) fakeResp {
				if r.N < 3 {
					return respErr(http.StatusForbidden, "accessDenied", "no")
				}
				return resultPage(r.ID, nil, "")
			},
			get: func(r *fakeReq) fakeResp {
				state := "RUNNING"
				if r.N > 3 {
					state = "DONE"
				}
				return respOK(queryJob(r.ID, state, 1, nil))
			},
			want: success,
		},
		{
			name: "cancel_still_running", cancel: true, get: getJob("RUNNING", nil),
			want: driver.ExecErrUnconfirmed, wantCancel: true, wantText: "context canceled",
		},
		{name: "cancel_too_late", cancel: true, get: getJob("DONE", nil), want: success, wantCancel: true},
		{
			name: "cancel_stopped", cancel: true,
			get:  getJob("DONE", &bq.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled"}),
			want: driver.ExecErrRejected, wantCancel: true, wantText: "context canceled",
		},
		{
			name: "cancel_job_error", cancel: true, get: getJob("DONE", badRow),
			want: driver.ExecErrRejected, wantCancel: true, wantText: "bad row",
		},
		{
			name: "cancel_get_403", cancel: true, get: getErr(403), want: driver.ExecErrUnconfirmed, wantCancel: true,
		},
		{
			name: "cancel_submit_found", cancel: true, insert: insertDrop,
			get:  getJob("DONE", &bq.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled"}),
			want: driver.ExecErrRejected, wantCancel: true,
		},
		{
			name: "cancel_submit_not_found", cancel: true, insert: insertDrop, get: getErr(404),
			want: driver.ExecErrUnconfirmed, wantText: "context canceled",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			if tc.noLocation {
				f.handle(routeDatasetGet, getErr(404))
			}
			handleExec(t, f, 1)
			ctx, log := logContext(t)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			canceling := func(r *fakeReq) fakeResp {
				cancel()
				<-r.Ctx.Done()
				return fakeResp{drop: true}
			}
			if tc.insert != nil {
				f.handle(routeInsert, tc.insert)
			}
			if tc.results != nil {
				f.handle(routeResults, tc.results)
			}
			f.handle(routeGet, tc.get)
			switch {
			case tc.cancel && tc.insert != nil:
				f.handle(routeInsert, canceling)
			case tc.cancel:
				f.handle(routeResults, canceling)
			}

			c := newConnector(testConfig(), f.clientOpts()...)
			client, err := c.open(t.Context())
			require.NoError(t, err)

			start := time.Now()
			st, err := testWaits.runJob(ctx, client, "job1", func(ctx context.Context) (*bigquery.Job, error) {
				q := client.Query("INSERT INTO a VALUES (1)")
				q.JobID = "job1"
				return q.Run(ctx)
			})
			require.Less(t, time.Since(start), 5*time.Second)

			for _, r := range f.requests(routeGet) {
				require.Equal(t, "job1", r.ID)
			}
			if tc.wantCancel {
				require.Equal(t, []string{"job1"}, f.canceled())
			} else {
				require.Empty(t, f.canceled())
			}

			if tc.want == success {
				require.NoError(t, err)
				require.True(t, st.Done())
				require.Equal(t, int64(1), affectedRows(st))
				return
			}
			var outcome *outcomeError
			require.ErrorAs(t, err, &outcome)
			require.Equal(t, tc.want, outcome.Class)
			require.Equal(t, tc.want, classifyExecErr(err, true))
			require.ErrorContains(t, err, tc.wantText)
			if tc.want == driver.ExecErrUnconfirmed {
				require.Contains(t, log.String(), "level=WARN")
				require.Contains(t, log.String(), "job_id=job1")
				require.NotContains(t, log.String(), "googleapi")
			}
			if tc.wantText == "context canceled" {
				require.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}

func TestRunJob_ScriptError(t *testing.T) {
	// A script's earlier statements took effect, even though the job failed.
	f := newFakeBQ(t)
	handleExec(t, f, 0)
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		job := queryJob(r.ID, "DONE", 0, &bq.ErrorProto{Reason: "invalidQuery", Message: "bad"})
		job.Statistics.Query.StatementType = "SCRIPT"
		return respOK(job)
	})
	db, _ := openFake(t, f, testConfig())
	_, err := db.ExecContext(t.Context(), "INSERT INTO a VALUES (1); SELECT 1/0")
	require.ErrorContains(t, err, "bad")
	require.Equal(t, driver.ExecErrUnconfirmed, classifyExecErr(err, true))
}

func TestRunJob_Start(t *testing.T) {
	f := newFakeBQ(t)
	c := newConnector(testConfig(), f.clientOpts()...)
	client, err := c.open(t.Context())
	require.NoError(t, err)

	// Nothing is submitted if the context is already done.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = runJob(ctx, client, "job1", func(context.Context) (*bigquery.Job, error) {
		require.Fail(t, "the job must not be started")
		return nil, nil //nolint:nilnil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, driver.ExecErrLocal, classifyExecErr(err, true))

	// If start knows the outcome, the job isn't looked up.
	want := &outcomeError{error: io.ErrClosedPipe, Class: driver.ExecErrLocal}
	_, err = runJob(t.Context(), client, "job1", func(context.Context) (*bigquery.Job, error) { return nil, want })
	require.ErrorIs(t, err, want)
	require.Len(t, f.requests(), 1, "expected only datasets.get")
}

func TestRunJob_LoadError(t *testing.T) {
	// A load's top-level error is generic, and the entry that has a location
	// says what's wrong.
	generic := &bq.ErrorProto{Reason: "invalid", Message: "Error while reading data, error message: see errors[]"}
	f := newFakeBQ(t)
	load := func(id, state string) *bq.Job {
		return &bq.Job{
			JobReference:  jobRef(id),
			Configuration: &bq.JobConfiguration{Load: &bq.JobConfigurationLoad{}},
			Status:        &bq.JobStatus{State: state},
		}
	}
	f.handle(routeInsert, func(r *fakeReq) fakeResp { return respOK(load(insertedID(t, r), "PENDING")) })
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		job := load(r.ID, "DONE")
		job.Status.ErrorResult = generic
		job.Status.Errors = []*bq.ErrorProto{
			generic, {Reason: "invalid", Location: "file-1", Message: "Invalid NUMERIC value: 0.1234567891 Field: c"},
		}
		return respOK(job)
	})
	c := newConnector(testConfig(), f.clientOpts()...)
	client, err := c.open(t.Context())
	require.NoError(t, err)

	st, err := runJob(t.Context(), client, "job1", func(ctx context.Context) (*bigquery.Job, error) {
		l := client.Dataset("ds").Table("t").LoaderFrom(bigquery.NewGCSReference("gs://b/o"))
		l.JobID = "job1"
		return l.Run(ctx)
	})
	require.EqualError(t, err, "bigquery: Invalid NUMERIC value: 0.1234567891 Field: c")
	require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
	require.Len(t, st.Errors, 2)
}
