package bigquery

import (
	"bufio"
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
	"net"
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

// newEchoServer returns a login server that refuses every login, with a plain
// text response that echoes the request.
func newEchoServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, "can't handle: %s %s", r.Header.Get("Authorization"), body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// subjectToken is the secret of writeExternalAccount's login.
const subjectToken = "SUBJECT-T0KEN"

// writeExternalAccount writes a credentials file for a login that exchanges a
// subject token, which comes from source, at tokenURL. If impersonateURL isn't
// empty, the login then impersonates a service account there. It returns the
// file's path.
func writeExternalAccount(t *testing.T, tokenURL, impersonateURL string, source map[string]any) string {
	t.Helper()
	file := map[string]any{
		"type":               "external_account",
		"audience":           "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/a/providers/b",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url":          tokenURL,
		"credential_source":  source,
	}
	if impersonateURL != "" {
		file["service_account_impersonation_url"] = impersonateURL
	}
	b, err := json.Marshal(file)
	require.NoError(t, err)
	return writeFile(t, "external.json", string(b))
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

	// External accounts. A source is where the subject token comes from.
	accepting, echo := newTokenServer(t, false), newEchoServer(t)
	stopped := httptest.NewServer(http.NotFoundHandler())
	stopped.Close()
	tokenFile := map[string]any{"file": writeFile(t, "subject.txt", subjectToken)}
	noTokenFile := map[string]any{"file": filepath.Join(tu.TempDir(t), "gone.txt")}
	badOutputFile := map[string]any{"executable": map[string]any{
		"command":     "false",
		"output_file": writeFile(t, "output.json", `{"version": 1, "success": true, "id_token": "`+subjectToken+`"`),
	}}

	testCases := []struct {
		name, path, want string
	}{
		{"missing", filepath.Join(tu.TempDir(t), "nope.json"), ""},
		{"directory", tu.TempDir(t), ""},
		{"empty", writeFile(t, "a.json", ""), "not valid JSON"},
		{"invalid_json", writeFile(t, "a.json", `{"private_key": "s3cret`), "not valid JSON"},
		{"no_type", writeFile(t, "a.json", `{"private_key": "s3cret"}`), "unsupported credentials type"},
		{"unknown_type", writeFile(t, "a.json", `{"type": "foo", "private_key": "s3cret"}`), "unsupported credentials type"},
		{"bad_key", writeFile(t, "a.json", `{"type": "service_account", "private_key": "s3cret"}`), "login"},
		{"login_rejected", rejected, "invalid_grant: Invalid JWT Signature."},
		{"external_bad_output", writeExternalAccount(t, accepting.URL, "", badOutputFile), "login failed"},
		{"external_no_token", writeExternalAccount(t, accepting.URL, "", noTokenFile), "gone.txt"},
		{
			"external_rejected", writeExternalAccount(t, rejecting.URL, "", tokenFile),
			"login failed: HTTP 400: invalid_grant: Invalid JWT Signature.",
		},
		{"external_echo", writeExternalAccount(t, echo.URL, "", tokenFile), "login failed: HTTP 403"},
		{"external_server_down", writeExternalAccount(t, stopped.URL, "", tokenFile), "request failed: dial tcp"},
		{
			"external_impersonation_echo",
			writeExternalAccount(t, accepting.URL, echo.URL, tokenFile), "login failed: HTTP 403",
		},
		{
			"external_malformed_response",
			writeExternalAccount(t, "http://"+serveRaw(t, subjectToken+"\r\n\r\n"), "", tokenFile),
			"request failed: net/http: HTTP/1.x transport connection broken: malformed response",
		},
		{"external_no_source", writeExternalAccount(t, accepting.URL, "", nil), "login"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			cfg := testConfig()
			cfg.CredentialsFile = tc.path
			ctx, log := logContext(t)
			if tc.name == "external_server_down" {
				// The client tries again for as long as the context lasts.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 500*time.Millisecond)
				defer cancel()
			}
			c := newConnector(cfg, option.WithEndpoint(f.srv.URL))
			_, err := c.open(ctx)
			require.ErrorContains(t, err, "@bq")
			require.ErrorContains(t, err, tc.path)
			require.ErrorContains(t, err, tc.want)
			require.Equal(t, 1, strings.Count(err.Error(), tc.path), err.Error())

			for _, txt := range []string{err.Error(), fmt.Sprintf("%+v", err), log.String()} {
				require.NotContains(t, txt, "s3cret")
				require.NotContains(t, txt, "assertion")
				require.NotContains(t, txt, subjectToken)
				require.NotContains(t, txt, "subject_token")
				require.NotContains(t, txt, "tok3n")
				require.NotContains(t, txt, strings.Split(key, "\n")[1])
			}
			require.Empty(t, f.requests())
			require.Zero(t, decoyLogin.hits.Load(), "must not fall back to the default login")
		})
	}
	require.Positive(t, rejecting.hits.Load())
}

func TestOpen_NetworkError(t *testing.T) {
	t.Run("stream_reset", func(t *testing.T) {
		f := newFakeBQ(t)
		f.useHTTP2()
		f.handle(routeDatasetGet, func(*fakeReq) fakeResp { return fakeResp{drop: true} })
		_, err := newConnector(testConfig(), f.clientOpts()...).open(t.Context())
		require.ErrorContains(t, err, "request failed: stream error: stream ID 1; INTERNAL_ERROR")
		require.NotContains(t, err.Error(), "login")
	})

	// A proxy refuses to connect, and gives its own reason or the usual one.
	for _, tc := range []struct{ name, status, want string }{
		{"proxy_refuses", "407 Proxy Authentication Required", "bigquery: request failed: Proxy Authentication Required"},
		{"proxy_refuses_oddly", "407 Not you s3cret", "bigquery: request failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy, err := url.Parse("http://" + serveRaw(t, "HTTP/1.1 "+tc.status+"\r\nContent-Length: 0\r\n\r\n"))
			require.NoError(t, err)
			tr := &http.Transport{Proxy: http.ProxyURL(proxy)}
			defer tr.CloseIdleConnections()
			// The proxy is on this machine, and never connects to the endpoint.
			_, err = newConnector(testConfig(), option.WithEndpoint("https://bigquery.invalid"),
				option.WithHTTPClient(&http.Client{Transport: tr})).open(t.Context())
			require.Error(t, err)
			require.True(t, strings.HasSuffix(err.Error(), tc.want), err.Error())
			require.NotContains(t, err.Error(), "login failed")
		})
	}
}

// serveRaw starts a server that reads a request on each connection, writes
// resp, and hangs up. It returns the server's address.
func serveRaw(t *testing.T, resp string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // The test has ended.
			}
			if req, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
				_, _ = io.Copy(io.Discard, req.Body)
				_, _ = io.WriteString(conn, resp)
			}
			_ = conn.Close()
		}
	}()
	return ln.Addr().String()
}

func TestLoginError_AfterOpen(t *testing.T) {
	// The login works once, and then its token expires.
	var hits atomic.Int64
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token": "tok3n", "token_type": "Bearer", "expires_in": 1}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, "can't handle: %s", body)
	}))
	defer login.Close()

	f := newFakeBQ(t)
	cfg := testConfig()
	cfg.CredentialsFile = writeExternalAccount(t, login.URL, "", map[string]any{
		"file": writeFile(t, "subject.txt", subjectToken),
	})
	c := newConnector(cfg, option.WithEndpoint(f.srv.URL))
	c.waits = testWaits
	c.waits.finalState = shortWait
	db := sql.OpenDB(c)
	defer func() { require.NoError(t, db.Close()) }()
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	time.Sleep(1100 * time.Millisecond) // Until the token has expired.
	ctx, log := logContext(t)
	_, queryErr := conn.QueryContext(ctx, "SELECT 1")
	_, execErr := conn.ExecContext(ctx, "DELETE FROM a WHERE TRUE")
	require.Contains(t, log.String(), "login failed: HTTP 400")
	for _, err := range []error{queryErr, execErr} {
		require.ErrorContains(t, err, "login failed: HTTP 400")
		for _, txt := range []string{err.Error(), fmt.Sprintf("%+v", err), log.String()} {
			require.NotContains(t, txt, subjectToken)
			require.NotContains(t, txt, "subject_token")
		}
	}
	require.Len(t, f.requests(), 1, "expected only datasets.get")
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

	// The raw read uses another client, which shares the login.
	var got string
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT 1").Scan(&got))
	require.Equal(t, "0-0 1 0:0:0", got)
	require.Len(t, f.requests(routeResults), 1)
	for _, r := range f.requests() {
		require.Equal(t, "Bearer tok3n", r.Header.Get("Authorization"), r.Route)
		require.Regexp(t, `^sq/`, r.Header.Get("User-Agent"), r.Route)
	}
	require.EqualValues(t, 1, login.hits.Load())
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
	db, c := openFake(t, f, billedConfig())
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
			apiErr(http.StatusBadRequest, "bytesBilledLimitExceeded", msg),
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

	t.Run("login_failed", func(t *testing.T) {
		for _, tc := range []struct{ text, want string }{
			{`credentials: unable to parse "response": {"id_token": "s3cret"`, "bigquery: login failed"},
			// It isn't clear that this is about the login.
			{`something new: s3cret`, "bigquery: request failed"},
			{`auth: s3cret`, "bigquery: login failed"},
			{`externalaccount: s3cret`, "bigquery: login failed"},
			{`credentials: unable to parse "response": status code 400: {"error": "s3cret"}`, "bigquery: login failed"},
			{`credentials: status code 500: s3cret`, "bigquery: login failed: HTTP 500"},
			{
				`impersonate: status code 403: {"error": "denied", "error_description": "No.", "x": "s3cret"}`,
				"bigquery: login failed: HTTP 403: denied: No.",
			},
			{`impersonate: status code 403: {"error": {"message": "s3cret"}}`, "bigquery: login failed: HTTP 403"},
			{
				`credentials: status code 403: {"error": {"code": 403, "message": "s3cret", "status": "PERMISSION_DENIED"}}`,
				"bigquery: login failed: HTTP 403: PERMISSION_DENIED",
			},
			{
				`credentials: status code 403: {"error": {"code": 403, "message": "x", "status": "NOT OK s3cret"}}`,
				"bigquery: login failed: HTTP 403",
			},
			{`credentials: status code 403: {"error": {"status": ["s3cret"]}}`, "bigquery: login failed: HTTP 403"},
		} {
			got := errw(&url.Error{Op: "Get", URL: "https://example.com", Err: errors.New(tc.text)})
			require.EqualError(t, got, tc.want)
			// The original isn't kept either.
			require.False(t, errz.Has[*url.Error](got))
		}

		// A canceled context is still recognized.
		cause := fmt.Errorf("credentials: s3cret: %w", context.Canceled)
		var err error = &url.Error{Op: "Get", URL: "https://example.com", Err: cause}
		got := errw(err)
		require.ErrorIs(t, got, context.Canceled)
		require.NotContains(t, got.Error(), "s3cret")

		// So is one that ended the client's retries.
		err = &url.Error{Op: "Get", URL: "https://example.com", Err: errors.New("credentials: s3cret")}
		got = errw(errors.Join(context.DeadlineExceeded, err))
		require.ErrorIs(t, got, context.DeadlineExceeded)
		require.EqualError(t, got, "bigquery: login failed")
	})

	t.Run("network", func(t *testing.T) {
		for _, tc := range []struct{ text, want string }{
			{"stream error: stream ID 1; INTERNAL_ERROR; received from peer", ""},
			{"connection error: PROTOCOL_ERROR", ""},
			{"http2: client connection lost", ""},
			{"net/http: HTTP/1.x transport connection broken: x", ""},
			{
				`net/http: HTTP/1.x transport connection broken: malformed HTTP response "s3cret"`,
				"net/http: HTTP/1.x transport connection broken: malformed response",
			},
			// A proxy's refusal is the text of its status.
			{"Proxy Authentication Required", ""},
			{"Bad Gateway", ""},
		} {
			if tc.want == "" {
				tc.want = tc.text
			}
			err := &url.Error{Op: "Get", URL: "https://example.com", Err: errors.New(tc.text)}
			require.EqualError(t, errw(err), "bigquery: request failed: "+tc.want)
			// A login needs the network too.
			err.Err = fmt.Errorf("credentials: can't log in: %w", &url.Error{Op: "Post", URL: "x", Err: err.Err})
			require.EqualError(t, errw(err), "bigquery: request failed: "+tc.want)
		}
	})

	t.Run("request_body", func(t *testing.T) {
		// An upload's body comes from sq, and so does its error.
		got := errw(&url.Error{Op: "Post", URL: "https://example.com", Err: errz.New("bad value in column {a}")})
		require.EqualError(t, got, "bigquery: request failed: bad value in column {a}")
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

	// insertErr returns the codes in turn, and then the last one again.
	insertErr := func(codes ...int) fakeHandler {
		return func(r *fakeReq) fakeResp { return respErr(codes[min(r.N, len(codes))-1], "x", "refused") }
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

		// get is the response to a lookup of the job or its status.
		get fakeHandler

		// cancel cancels the context while waiting, before the first response
		// from get, or, if insert is set, while submitting.
		cancel bool

		// givesUp is true if the driver looks for the job's state until the limit.
		givesUp bool

		noLocation bool
		wantText   string
		want       driver.ExecErrClass
		wantCancel bool
	}{
		{name: "success", get: getJob("DONE", nil), want: success},
		{name: "job_error", get: getJob("DONE", badRow), want: driver.ExecErrRejected, wantText: "bad row"},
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
			// The first attempt may have started the job, which isn't visible yet.
			name: "503_then_400_not_found", givesUp: true, insert: insertErr(503, 400), get: getErr(404),
			want: driver.ExecErrUnconfirmed, wantText: "refused",
		},
		{name: "503_then_400_found", insert: insertErr(503, 400), get: getJob("DONE", nil), want: success},
		{
			name: "drop_then_400_not_found", givesUp: true,
			insert: func(r *fakeReq) fakeResp {
				if r.N == 1 {
					// The client tries again after an "unexpected EOF".
					return fakeResp{header: http.Header{"Content-Length": {"100"}}, body: "x"}
				}
				return respErr(http.StatusBadRequest, "x", "refused")
			},
			get: getErr(404), want: driver.ExecErrUnconfirmed, wantText: "refused",
		},
		{
			// The job exists, wherever it is.
			name: "409_not_found", givesUp: true, insert: insertErr(409), get: getErr(404), want: driver.ExecErrUnconfirmed,
		},
		{
			name: "5xx_not_found", givesUp: true, insert: insertErr(501), get: getErr(404),
			want: driver.ExecErrUnconfirmed, wantText: "refused",
		},
		{name: "drop_not_found", givesUp: true, insert: insertDrop, get: getErr(404), want: driver.ExecErrUnconfirmed},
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
			name: "get_fails_then_done",
			get: func(r *fakeReq) fakeResp {
				switch {
				case r.N%2 == 1:
					return respErr(http.StatusTooManyRequests, "x", "not now")
				case r.N < 6:
					return respOK(queryJob(r.ID, "RUNNING", 1, nil))
				default:
					return respOK(queryJob(r.ID, "DONE", 1, nil))
				}
			},
			want: success,
		},
		{name: "get_429", givesUp: true, get: getErr(429), want: driver.ExecErrUnconfirmed},
		{
			name: "cancel_still_running", givesUp: true, cancel: true, get: getJob("RUNNING", nil),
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
			name: "cancel_submit_not_found", givesUp: true, cancel: true, insert: insertDrop, get: getErr(404),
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
			var canceledAt time.Time
			canceling := func(r *fakeReq) fakeResp {
				canceledAt = time.Now()
				cancel()
				<-r.Ctx.Done()
				return fakeResp{drop: true}
			}
			if tc.insert != nil {
				f.handle(routeInsert, tc.insert)
			}
			f.handle(routeGet, tc.get)
			switch {
			case tc.cancel && tc.insert != nil:
				f.handle(routeInsert, canceling)
			case tc.cancel:
				f.handle(routeGet, func(r *fakeReq) fakeResp {
					if r.N == 1 {
						return canceling(r)
					}
					return tc.get(r)
				})
			}

			c := newConnector(testConfig(), f.clientOpts()...)
			client, err := c.open(t.Context())
			require.NoError(t, err)

			w := testWaits
			if tc.givesUp {
				w.finalState = shortWait
				if !tc.cancel {
					w.retry = shortWait // Until a cancel, it's this that limits reading the status.
				}
			}
			start := time.Now()
			st, err := w.runJob(ctx, client, "job1", func(ctx context.Context) (*bigquery.Job, error) {
				q := client.Query("INSERT INTO a VALUES (1)")
				q.JobID = "job1"
				return q.Run(ctx)
			})
			if tc.cancel {
				start = canceledAt
			}
			// The client's own retry of a submission waits for up to a second.
			require.Less(t, time.Since(start), w.finalState+2*time.Second)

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

func TestRunJob_CancelDeadline(t *testing.T) {
	// The time to find the job and the time to wait for it have one limit, which
	// starts with the cancel.
	w := testWaits
	w.finalState = 2 * time.Second
	const visibleAfter = time.Second

	f := newFakeBQ(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var canceledAt time.Time
	f.handle(routeInsert, func(r *fakeReq) fakeResp {
		canceledAt = time.Now()
		cancel()
		<-r.Ctx.Done()
		return fakeResp{drop: true}
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		if time.Since(canceledAt) < visibleAfter {
			return respErr(http.StatusNotFound, "notFound", "no such job")
		}
		return respOK(queryJob(r.ID, "RUNNING", 0, nil))
	})
	client, err := newConnector(testConfig(), f.clientOpts()...).open(t.Context())
	require.NoError(t, err)

	_, err = w.runJob(ctx, client, "job1", func(ctx context.Context) (*bigquery.Job, error) {
		q := client.Query("INSERT INTO a VALUES (1)")
		q.JobID = "job1"
		return q.Run(ctx)
	})
	took := time.Since(canceledAt)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, driver.ExecErrUnconfirmed, classifyExecErr(err, true))
	require.Equal(t, []string{"job1"}, f.canceled())
	require.GreaterOrEqual(t, took, visibleAfter)
	require.Less(t, took, w.finalState+visibleAfter/2)
}

func TestRunJob_FailedJobClass(t *testing.T) {
	query := func(statementType string) *bq.Job { return withType(queryJob("", "", 0, nil), statementType) }
	withChildren := query("INSERT")
	withChildren.Statistics.NumChildJobs = 2
	noDetails := query("")
	noDetails.Statistics.Query = nil
	noStats := query("")
	noStats.Statistics = nil
	noConfig := query("")
	noConfig.Statistics, noConfig.Configuration = nil, nil
	nullParam := query("INSERT")
	nullParam.Configuration.Query.QueryParameters = []*bq.QueryParameter{{
		ParameterType: &bq.QueryParameterType{Type: "INT64"}, ParameterValue: &bq.QueryParameterValue{},
	}}
	nullParamNoStats := query("")
	nullParamNoStats.Configuration, nullParamNoStats.Statistics = nullParam.Configuration, nil
	nullParamNoDetails := query("")
	nullParamNoDetails.Configuration, nullParamNoDetails.Statistics.Query = nullParam.Configuration, nil
	noDetailsChildren := query("")
	noDetailsChildren.Statistics = &bq.JobStatistics{NumChildJobs: 1}
	noTypeChildren := query("")
	noTypeChildren.Statistics.NumChildJobs = 1
	noDetailsNoConfig := query("")
	noDetailsNoConfig.Statistics.Query, noDetailsNoConfig.Configuration = nil, nil

	testCases := []struct {
		name string
		job  *bq.Job
		want driver.ExecErrClass
	}{
		{"insert", query("INSERT"), driver.ExecErrRejected},
		{"update", query("UPDATE"), driver.ExecErrRejected},
		{"delete", query("DELETE"), driver.ExecErrRejected},
		{"merge", query("MERGE"), driver.ExecErrRejected},
		{"truncate", query("TRUNCATE_TABLE"), driver.ExecErrRejected},
		{"create_table_as", query("CREATE_TABLE_AS_SELECT"), driver.ExecErrRejected},
		{"alter_table", query("ALTER_TABLE"), driver.ExecErrRejected},
		{"drop_view", query("DROP_VIEW"), driver.ExecErrRejected},
		{"null_param", nullParam, driver.ExecErrRejected},
		{"load", &bq.Job{Configuration: &bq.JobConfiguration{Load: &bq.JobConfigurationLoad{}}}, driver.ExecErrRejected},
		{"copy", &bq.Job{Configuration: &bq.JobConfiguration{Copy: &bq.JobConfigurationTableCopy{}}}, driver.ExecErrRejected},

		// BigQuery refused the query before it ran, so it has no type.
		{"no_type", query(""), driver.ExecErrRejected},
		{"no_details", noDetails, driver.ExecErrRejected},
		{"null_param_no_details", nullParamNoDetails, driver.ExecErrRejected},

		// The statements before the one that failed took effect.
		{"script", query("SCRIPT"), driver.ExecErrUnconfirmed},
		{"call", query("CALL"), driver.ExecErrUnconfirmed},
		{"child_jobs", withChildren, driver.ExecErrUnconfirmed},
		{"no_type_child_jobs", noTypeChildren, driver.ExecErrUnconfirmed},
		{"no_details_child_jobs", noDetailsChildren, driver.ExecErrUnconfirmed},
		// It drops the tables in the dataset too, and may drop only some.
		{"drop_schema", query("DROP_SCHEMA"), driver.ExecErrUnconfirmed},
		// These could be anything.
		{"unknown_type", query("CREATE_SOMETHING_NEW"), driver.ExecErrUnconfirmed},
		{"select", query("SELECT"), driver.ExecErrUnconfirmed},
		{"no_stats", noStats, driver.ExecErrUnconfirmed},
		{"no_details_no_config", noDetailsNoConfig, driver.ExecErrUnconfirmed},
		{"null_param_no_stats", nullParamNoStats, driver.ExecErrUnconfirmed},
		{"no_config", noConfig, driver.ExecErrUnconfirmed},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.handle(routeInsert, func(r *fakeReq) fakeResp {
				tc.job.JobReference = jobRef(insertedID(t, r))
				tc.job.Status = &bq.JobStatus{State: "RUNNING"}
				return respOK(tc.job)
			})
			f.handle(routeGet, func(*fakeReq) fakeResp {
				tc.job.Status = &bq.JobStatus{State: "DONE", ErrorResult: &bq.ErrorProto{Reason: "invalid", Message: "bad"}}
				return respOK(tc.job)
			})
			db, _ := openFake(t, f, testConfig())
			_, err := db.ExecContext(t.Context(), "x")
			require.ErrorContains(t, err, "bad")
			require.Equal(t, tc.want, classifyExecErr(err, true))
		})
	}
}

func TestRunJob_UploadAttempts(t *testing.T) {
	// A big upload is sent in chunks, each of which is a request. That's one
	// attempt, unless a chunk is sent again.
	const chunkSize = googleapi.MinUploadChunkSize
	testCases := []struct {
		name   string
		upload fakeHandler
		want   driver.ExecErrClass
	}{
		{
			name:   "refused_at_start",
			upload: func(*fakeReq) fakeResp { return respErr(http.StatusBadRequest, "invalid", "refused") },
			want:   driver.ExecErrRejected,
		},
		{
			name: "refused_at_last_chunk",
			upload: func(r *fakeReq) fakeResp {
				if strings.HasSuffix(r.Header.Get("Content-Range"), "/*") {
					return fakeResp{code: http.StatusOK, header: http.Header{"X-Http-Status-Code-Override": {"308"}}}
				}
				return respErr(http.StatusBadRequest, "invalid", "refused")
			},
			want: driver.ExecErrRejected,
		},
		{
			name: "last_chunk_sent_twice",
			upload: func(r *fakeReq) fakeResp {
				switch {
				case strings.HasSuffix(r.Header.Get("Content-Range"), "/*"):
					return fakeResp{code: http.StatusOK, header: http.Header{"X-Http-Status-Code-Override": {"308"}}}
				case r.N == 4:
					return respErr(http.StatusServiceUnavailable, "backendError", "try again")
				default:
					return respErr(http.StatusBadRequest, "invalid", "refused")
				}
			},
			want: driver.ExecErrUnconfirmed,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.handle(routeUpload, func(r *fakeReq) fakeResp {
				if tc.name != "refused_at_start" && r.Header.Get("Content-Range") == "" {
					return fakeResp{header: http.Header{"Location": {f.srv.URL + "/upload/projects/proj/jobs?upload_id=u"}}}
				}
				return tc.upload(r)
			})
			f.handle(routeGet, func(*fakeReq) fakeResp {
				return respErr(http.StatusNotFound, "notFound", "no such job")
			})
			client, err := newConnector(testConfig(), f.clientOpts()...).open(t.Context())
			require.NoError(t, err)

			w := testWaits
			if tc.want == driver.ExecErrUnconfirmed {
				w.finalState = shortWait
			}
			_, err = w.runJob(t.Context(), client, "job1", func(ctx context.Context) (*bigquery.Job, error) {
				data := io.LimitReader(zeros{}, 2*chunkSize+1)
				l := client.Dataset("ds").Table("t").LoaderFrom(bigquery.NewReaderSource(data))
				l.JobID = "job1"
				l.MediaOptions = []googleapi.MediaOption{googleapi.ChunkSize(chunkSize)}
				return l.Run(ctx)
			})
			require.ErrorContains(t, err, "refused")
			require.Equal(t, tc.want, classifyExecErr(err, true))
			if tc.name != "refused_at_start" {
				require.GreaterOrEqual(t, len(f.requests(routeUpload)), 4)
			}
		})
	}
}

func TestAttempts(t *testing.T) {
	// The API uses HTTP/2, but fakeBQ doesn't.
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2=%t", http2), func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if (r.ProtoMajor == 2) != http2 {
					w.WriteHeader(http.StatusHTTPVersionNotSupported)
				}
			}))
			srv.EnableHTTP2 = http2
			srv.StartTLS()
			defer srv.Close()

			tries := &attempts{}
			ctx := tries.trace(t.Context())
			require.False(t, tries.single(), "there was no attempt")
			send := func(contentRange string) {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, http.NoBody)
				require.NoError(t, err)
				if contentRange != "" {
					req.Header.Set("Content-Range", contentRange)
				}
				resp, err := srv.Client().Do(req)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				require.Equal(t, http.StatusOK, resp.StatusCode)
			}

			send("")
			require.True(t, tries.single())
			send("")
			require.False(t, tries.single())

			// In a big upload, only the chunks count.
			send("bytes 0-9/*")
			send("bytes 10-19/20")
			require.True(t, tries.single())
			send("bytes 10-19/20")
			require.False(t, tries.single())
		})
	}
}

// zeros is an endless io.Reader of zeros.
type zeros struct{}

// Read implements io.Reader.
func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestRunJob_Start(t *testing.T) {
	f := newFakeBQ(t)
	c := newConnector(testConfig(), f.clientOpts()...)
	client, err := c.open(t.Context())
	require.NoError(t, err)

	// Nothing is submitted if the context is already done.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = defaultWaits.runJob(ctx, client, "job1", func(context.Context) (*bigquery.Job, error) {
		require.Fail(t, "the job must not be started")
		return nil, nil //nolint:nilnil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, driver.ExecErrLocal, classifyExecErr(err, true))

	// If start knows the outcome, the job isn't looked up.
	want := &outcomeError{error: io.ErrClosedPipe, Class: driver.ExecErrLocal}
	_, err = defaultWaits.runJob(t.Context(), client, "job1", func(context.Context) (*bigquery.Job, error) {
		return nil, want
	})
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

	st, err := defaultWaits.runJob(t.Context(), client, "job1", func(ctx context.Context) (*bigquery.Job, error) {
		l := client.Dataset("ds").Table("t").LoaderFrom(bigquery.NewGCSReference("gs://b/o"))
		l.JobID = "job1"
		return l.Run(ctx)
	})
	require.EqualError(t, err, "bigquery: Invalid NUMERIC value: 0.1234567891 Field: c")
	require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
	require.Len(t, st.Errors, 2)
}

func TestErrw_DecodesNames(t *testing.T) {
	testCases := []struct{ name, in, want string }{
		{"backticks", "Unrecognized name: `ǃǃPrice ǃ28ǃ24ǃ29` at [1:8]", "Unrecognized name: `Price ($)` at [1:8]"},
		{"double_quotes", `No column "ǃǃaǃ2eb".`, `No column "a.b".`},
		{"single_quotes", "No column 'ǃǃaǃ2eb' in 'ds.t'", "No column 'a.b' in 'ds.t'"},
		{"several", "Can't use `ǃǃaǃ28` or `ǃǃbǃ29`; it's `c`", "Can't use `a(` or `b)`; it's `c`"},

		// The end of a name isn't certain here.
		{"unquoted", "Name ǃǃaǃ28 not found", "Name ǃǃaǃ28 not found"},
		{"apostrophe", "No column 'ǃǃǃ28it'sǃ29'", "No column 'ǃǃǃ28it'sǃ29'"},
		{"unterminated", "Bad name `ǃǃaǃ28", "Bad name `ǃǃaǃ28"},

		// Not encoded names.
		{"no_marker", "No column `aǃ28`", "No column `aǃ28`"},
		{"not_exact", "No column `ǃǃabc`", "No column `ǃǃabc`"},
		{"marker_inside", "No column `x.ǃǃaǃ28`", "No column `x.ǃǃaǃ28`"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.EqualError(t, errw(&googleapi.Error{Code: http.StatusBadRequest, Message: tc.in}), "bigquery: "+tc.want)
			require.EqualError(t, errw(&bigquery.Error{Reason: "invalidQuery", Message: tc.in}), "bigquery: "+tc.want)
		})
	}
}
