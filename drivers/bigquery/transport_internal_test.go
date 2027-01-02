package bigquery

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/drivers/bigquery/internal/opentrace"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/testh/tu"
)

// stallListener is a net.Listener that accepts connections, but never answers the
// first ones, so that their TLS handshakes stall.
type stallListener struct {
	net.Listener

	// left is the number of connections still to stall.
	left atomic.Int64

	// stalled counts the connections that were stalled.
	stalled atomic.Int64

	held []net.Conn
	mu   sync.Mutex
}

// Accept implements net.Listener. It returns only the connections that don't stall.
func (l *stallListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.left.Add(-1) < 0 {
			return conn, nil
		}
		l.stalled.Add(1)
		l.mu.Lock()
		l.held = append(l.held, conn)
		l.mu.Unlock()
	}
}

// Close implements net.Listener.
func (l *stallListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, conn := range l.held {
		_ = conn.Close()
	}
	return l.Listener.Close()
}

// requireStalled requires that l stalls n connections. It waits, because a client can connect,
// and give up, before the server has accepted the connection.
func (l *stallListener) requireStalled(t *testing.T, n int64) {
	t.Helper()
	require.Eventually(t, func() bool { return l.stalled.Load() >= n }, 10*time.Second, time.Millisecond)
	require.Equal(t, n, l.stalled.Load())
}

// startStallTLS starts srv with TLS. The handshakes of its first n connections stall.
func startStallTLS(t *testing.T, srv *httptest.Server, n int) *stallListener {
	t.Helper()
	lis := &stallListener{Listener: srv.Listener}
	lis.left.Store(int64(n))
	srv.Listener = lis
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return lis
}

// trustTestServers makes Google's libraries trust the certificate of an httptest.Server.
// They copy http.DefaultTransport, both to sign in and for BigQuery.
func trustTestServers(t *testing.T) {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())

	prev := http.DefaultTransport
	tr := prev.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	http.DefaultTransport = tr
	t.Cleanup(func() {
		http.DefaultTransport = prev
		tr.CloseIdleConnections()
	})
}

// TestOpen_StalledHandshake verifies that an open succeeds within the default time limit even
// if a TLS handshake stalls, whichever request it's for.
func TestOpen_StalledHandshake(t *testing.T) {
	require.Equal(t, 3*time.Second, defaultWaits.handshake)
	trustTestServers(t)

	for _, step := range loginSteps {
		t.Run(step, func(t *testing.T) {
			lc := newLoginChainTLS(t, step, 1)
			c := lc.connector()
			c.waits.handshake = time.Second
			ctx, log := logCtx(t)
			ctx, cancel := context.WithTimeout(ctx, driver.OptConnOpenTimeout.Default())
			defer cancel()
			_, err := c.open(ctx)
			require.NoError(t, err)

			require.EqualValues(t, 1, lc.lis.stalled.Load())
			for _, s := range loginSteps {
				want := 1
				if s == opentrace.StepGitHubToken && step == opentrace.StepTokenExchange {
					want = 2 // Google's library doesn't cache this token until it's exchanged.
				}
				require.Equal(t, want, lc.hits[s], s)
			}
			// The log has the handshake that stalled, and then the one that didn't.
			names := stepNames(openSummary(t, log))
			require.Equal(t, 2, strings.Count(strings.Join(names, ","), step), names)
		})
	}
}

// TestHandshakeRetrier checks what's sent again after a stalled handshake.
func TestHandshakeRetrier(t *testing.T) {
	t.Parallel()
	// serve returns a client whose first n handshakes stall, and the requests' bodies.
	serve := func(t *testing.T, n int, limit time.Duration) (*http.Client, string, *stallListener, *[]string) {
		t.Helper()
		var bodies []string
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			_, _ = w.Write([]byte("pong"))
		}))
		lis := startStallTLS(t, srv, n)
		return &http.Client{Transport: &handshakeRetrier{base: srv.Client().Transport, limit: limit}}, srv.URL, lis, &bodies
	}
	post := func(t *testing.T, ctx context.Context, c *http.Client, srvURL string, body io.Reader) (string, error) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srvURL, body)
		require.NoError(t, err)
		resp, err := c.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return string(b), err
	}

	t.Run("body_sent_again", func(t *testing.T) {
		t.Parallel()
		c, srvURL, lis, bodies := serve(t, 1, time.Second)
		got, err := post(t, t.Context(), c, srvURL, strings.NewReader("ping"))
		require.NoError(t, err)
		require.Equal(t, "pong", got)
		require.Equal(t, []string{"ping"}, *bodies)
		require.EqualValues(t, 1, lis.stalled.Load())
	})

	t.Run("gives_up", func(t *testing.T) {
		t.Parallel()
		c, srvURL, lis, bodies := serve(t, 1000, 50*time.Millisecond)
		_, err := post(t, t.Context(), c, srvURL, strings.NewReader("ping"))
		var netErr net.Error
		require.ErrorAs(t, err, &netErr)
		require.True(t, netErr.Timeout())
		require.ErrorContains(t, err, "TLS handshake timeout")
		require.True(t, isRetryable(err))
		require.EqualError(t, errw(err), "bigquery: request failed: TLS handshake timeout")
		lis.requireStalled(t, handshakeTries)
		require.Empty(t, *bodies)
	})

	t.Run("body_not_repeatable", func(t *testing.T) {
		t.Parallel()
		c, srvURL, lis, _ := serve(t, 1000, 50*time.Millisecond)
		// The struct hides the reader's type, so the request has no GetBody.
		_, err := post(t, t.Context(), c, srvURL, struct{ io.Reader }{strings.NewReader("ping")})
		require.ErrorContains(t, err, "TLS handshake timeout")
		lis.requireStalled(t, 1)
	})

	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		c, srvURL, lis, _ := serve(t, 1000, time.Minute)
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(50*time.Millisecond, cancel)
		_, err := post(t, ctx, c, srvURL, nil)
		require.ErrorIs(t, err, context.Canceled)
		require.LessOrEqual(t, lis.stalled.Load(), int64(1))
	})

	// The limit is only for the handshake, and not for the response.
	t.Run("slow_response", func(t *testing.T) {
		t.Parallel()
		const limit = time.Second
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(limit + 200*time.Millisecond)
			_, _ = w.Write([]byte("po"))
			_ = http.NewResponseController(w).Flush()
			time.Sleep(200 * time.Millisecond)
			_, _ = w.Write([]byte("ng"))
		}))
		startStallTLS(t, srv, 0)
		c := &http.Client{Transport: &handshakeRetrier{base: srv.Client().Transport, limit: limit}}
		got, err := post(t, t.Context(), c, srv.URL, nil)
		require.NoError(t, err)
		require.Equal(t, "pong", got)
	})
}

// TestHandshakeWatch checks which handshake is timed. The dial of an earlier request can go on
// after that request has got another connection, and it still reports its events.
func TestHandshakeWatch(t *testing.T) {
	t.Parallel()
	const limit = time.Second
	for _, tc := range []struct {
		name    string
		events  func(tr *httptrace.ClientTrace)
		stalled bool
	}{
		{"unfinished", func(tr *httptrace.ClientTrace) {
			tr.GetConn("")
			tr.TLSHandshakeStart()
		}, true},
		{"finished", func(tr *httptrace.ClientTrace) {
			tr.GetConn("")
			tr.TLSHandshakeStart()
			// With an HTTPS proxy, this is followed by a request to the proxy, which can be slow.
			tr.TLSHandshakeDone(tls.ConnectionState{}, nil)
		}, false},
		{"second_unfinished", func(tr *httptrace.ClientTrace) {
			tr.GetConn("")
			tr.TLSHandshakeStart()
			tr.TLSHandshakeDone(tls.ConnectionState{}, nil)
			tr.TLSHandshakeStart()
		}, true},
		{"other_connection", func(tr *httptrace.ClientTrace) {
			tr.GetConn("")
			tr.TLSHandshakeStart()
			tr.GotConn(httptrace.GotConnInfo{})
		}, false},
		{"earlier_dial_ends", func(tr *httptrace.ClientTrace) {
			tr.GetConn("")
			tr.TLSHandshakeStart()
			tr.GotConn(httptrace.GotConnInfo{})
			tr.GetConn("")
			tr.TLSHandshakeStart()
			tr.TLSHandshakeDone(tls.ConnectionState{}, nil) // The first one.
		}, true},
		{"both_dials_end", func(tr *httptrace.ClientTrace) {
			tr.GetConn("")
			tr.TLSHandshakeStart()
			tr.GotConn(httptrace.GotConnInfo{})
			tr.GetConn("")
			tr.TLSHandshakeStart()
			tr.TLSHandshakeDone(tls.ConnectionState{}, nil)
			tr.TLSHandshakeDone(tls.ConnectionState{}, nil)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				w := &handshakeWatch{limit: limit, cancel: cancel}
				tc.events(httptrace.ContextClientTrace(w.trace(ctx)))
				time.Sleep(2 * limit)
				require.Equal(t, tc.stalled, ctx.Err() != nil)
				stalled, _ := w.stop()
				require.Equal(t, tc.stalled, stalled)
			})
		})
	}
}

// TestNewClients_Endpoint verifies that the requests go to the address that Google's library
// chose for the HTTP client.
func TestNewClients_Endpoint(t *testing.T) {
	const (
		regular = "https://bigquery.googleapis.com/bigquery/v2/"
		mtls    = "https://bigquery.mtls.googleapis.com/bigquery/v2/"
	)
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Metadata-Flavor", "Google")
		_, _ = w.Write([]byte(`{"s2a": {"plaintext_address": "localhost:1"}}`))
	}))
	t.Cleanup(metadata.Close)

	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"default", nil, regular},
		{"mtls", map[string]string{"GOOGLE_API_USE_MTLS_ENDPOINT": "always"}, mtls},
		{"universe", map[string]string{
			"GOOGLE_CLOUD_UNIVERSE_DOMAIN": "example.goog",
		}, "https://bigquery.example.goog/bigquery/v2/"},
		// S2A is Google's service for mutual TLS on its own machines. The library gets the
		// service's address only once per process.
		{"s2a", map[string]string{
			"EXPERIMENTAL_GOOGLE_API_USE_S2A": "true",
			"GCE_METADATA_HOST":               strings.TrimPrefix(metadata.URL, "http://"),
		}, mtls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The computer may have settings of its own.
			for _, k := range []string{
				"GOOGLE_API_USE_MTLS_ENDPOINT", "GOOGLE_API_USE_MTLS", "GOOGLE_API_USE_CLIENT_CERTIFICATE",
				"GOOGLE_CLOUD_UNIVERSE_DOMAIN", "EXPERIMENTAL_GOOGLE_API_USE_S2A",
			} {
				t.Setenv(k, "")
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg := testConfig()
			cfg.CredentialsFile, _ = writeKeyFile(t, "http://localhost:1")
			_, rest, err := newConnector(cfg).newClients(t.Context())
			require.NoError(t, err)
			require.Equal(t, tc.want, rest.BasePath)
		})
	}
}

// TestNewClients_DetectProject verifies that if Google's client has to find the project to bill,
// it looks in the source's credentials file, and not in the computer's own login.
func TestNewClients_DetectProject(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "") // It would take precedence.
	t.Setenv(envCredentials, filepath.Join(tu.TempDir(t), "none.json"))
	cfg := testConfig()
	cfg.BillingProject = bigquery.DetectProjectID
	cfg.CredentialsFile, _ = writeKeyFile(t, "http://localhost:1")
	b, err := os.ReadFile(cfg.CredentialsFile)
	require.NoError(t, err)
	var key struct {
		ProjectID string `json:"project_id"`
	}
	require.NoError(t, json.Unmarshal(b, &key))
	require.NotEmpty(t, key.ProjectID)

	client, _, err := newConnector(cfg).newClients(t.Context())
	require.NoError(t, err)
	require.Equal(t, key.ProjectID, client.Project())
}

// TestUnanswered verifies that sq gives up on a request that should be quick, if BigQuery
// doesn't answer it, even though the context has no deadline.
func TestUnanswered(t *testing.T) {
	t.Parallel()
	never := func(r *fakeReq) fakeResp {
		<-r.Ctx.Done()
		return fakeResp{drop: true}
	}
	noAnswer := "bigquery: no answer within " + shortWait.String()
	d := &driveri{}
	tbl := func(*fakeReq) fakeResp {
		return respOK(&bq.Table{Type: "TABLE", TableReference: tableRef("a"), Schema: schemaOf(col("a", "INTEGER"))})
	}

	for _, tc := range []struct {
		name  string
		route string // The one that isn't answered.
		do    func(ctx context.Context, db *sql.DB) error
	}{
		{"ping", routeDatasetGet, func(ctx context.Context, db *sql.DB) error { return db.PingContext(ctx) }},
		{"schema_exists", routeDatasetGet, func(ctx context.Context, db *sql.DB) error {
			_, err := d.SchemaExists(ctx, db, "x")
			return err
		}},
		{"catalog_exists", routeDatasets, func(ctx context.Context, db *sql.DB) error {
			_, err := d.CatalogExists(ctx, db, "x")
			return err
		}},
		{"list_schemas", routeDatasets, func(ctx context.Context, db *sql.DB) error {
			_, err := d.ListSchemas(ctx, db)
			return err
		}},
		{"list_tables", routeTables, func(ctx context.Context, db *sql.DB) error {
			_, err := d.ListTableNames(ctx, db, "", true, true)
			return err
		}},
		{"table_exists", routeTableGet, func(ctx context.Context, db *sql.DB) error {
			_, err := d.TableExists(ctx, db, "a")
			return err
		}},
		{"table_metadata", routeTableGet, func(ctx context.Context, db *sql.DB) error {
			return withConnector(ctx, db, func(c *connector) error {
				_, err := tableMetadata(ctx, c, "a")
				return err
			})
		}},
		{"dest_cols", routeTableGet, func(ctx context.Context, db *sql.DB) error {
			_, err := readDestCols(ctx, db, "a", []string{"a"})
			return err
		}},
		{"loader", routeTableGet, func(ctx context.Context, db *sql.DB) error {
			return withConnector(ctx, db, func(c *connector) error {
				_, err := newLoader(ctx, c, "a", []string{"a"})
				return err
			})
		}},
		{"copy_table", routeTableGet, func(ctx context.Context, db *sql.DB) error {
			_, err := d.CopyTable(ctx, db, tablefq.New("a"), tablefq.New("b"), true)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeBQ(t)
			f.handle(routeTableGet, tbl)
			db, c := openFake(t, f, testConfig())
			_, err := c.open(t.Context())
			require.NoError(t, err)

			c.waits.retry = shortWait
			f.handle(tc.route, never)
			err = tc.do(t.Context(), db)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorContains(t, err, noAnswer)

			// If it's the caller's own limit that passes, the error is only that.
			c.waits.retry = time.Minute
			ctx, cancel := context.WithTimeout(t.Context(), shortWait)
			defer cancel()
			err = tc.do(ctx, db)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotContains(t, err.Error(), "no answer")
		})
	}

	// The table may have been created, so the error has to say so.
	t.Run("create_table", func(t *testing.T) {
		t.Parallel()
		f := newFakeBQ(t)
		_, c := openFake(t, f, testConfig())
		_, err := c.open(t.Context())
		require.NoError(t, err)
		c.waits.retry = shortWait
		f.handle(routeTableNew, never)
		err = c.createTable(t.Context(), c.dataset().Table("a"), nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.EqualError(t, err, noAnswer)
		require.Equal(t, driver.ExecErrUnconfirmed, classifyExecErr(err, true))
	})

	// The open itself has a limit if its context has none.
	t.Run("open", func(t *testing.T) {
		t.Parallel()
		f := newFakeBQ(t)
		f.handle(routeDatasetGet, never)
		f.waits.retry = shortWait
		_, c := openFake(t, f, testConfig())
		_, err := c.open(t.Context())
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, noAnswer)
	})

	// But the option conn.open-timeout can be longer than that.
	t.Run("open_timeout", func(t *testing.T) {
		t.Parallel()
		f := newFakeBQ(t)
		f.handle(routeDatasetGet, func(*fakeReq) fakeResp {
			time.Sleep(2 * shortWait)
			return respOK(&bq.Dataset{Location: "US"})
		})
		f.waits.retry = shortWait
		_, c := openFake(t, f, testConfig())
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		_, err := c.open(ctx)
		require.NoError(t, err)
	})

	// A poll that isn't answered doesn't keep sq from seeing that the statement is done.
	t.Run("long_poll", func(t *testing.T) {
		t.Parallel()
		f := newFakeBQ(t)
		f.handle(routeInsert, func(r *fakeReq) fakeResp { return respOK(queryJob(insertedID(t, r), "RUNNING", 0, nil)) })
		f.handle(routeResults, never)
		db, c := openFake(t, f, testConfig())
		_, err := c.open(t.Context())
		require.NoError(t, err)
		c.waits.poll = shortWait
		f.handle(routeGet, func(r *fakeReq) fakeResp {
			state := "RUNNING"
			if r.N > 1 {
				state = "DONE"
			}
			return respOK(queryJob(r.ID, state, 7, nil))
		})
		res, err := db.ExecContext(t.Context(), "DELETE FROM a WHERE TRUE")
		require.NoError(t, err)
		affected, err := res.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 7, affected)
	})
}

// TestUnavailable_Quick verifies that if BigQuery keeps refusing a request that should be quick, the
// error is BigQuery's own, and not that the time limit has passed.
func TestUnavailable_Quick(t *testing.T) {
	t.Parallel()
	d := &driveri{}
	for _, tc := range []struct {
		name  string
		route string
		do    func(ctx context.Context, db *sql.DB) error
	}{
		{"client", routeDatasetGet, func(ctx context.Context, db *sql.DB) error { return db.PingContext(ctx) }},
		{"list_schemas", routeDatasets, func(ctx context.Context, db *sql.DB) error {
			_, err := d.ListSchemas(ctx, db)
			return err
		}},
		{"list_tables", routeTables, func(ctx context.Context, db *sql.DB) error {
			_, err := d.ListTableNames(ctx, db, "", true, true)
			return err
		}},
	} {
		for _, refusal := range []fakeResp{
			respErr(http.StatusServiceUnavailable, reasonBackend, "the server says why"),
			respErr(http.StatusForbidden, reasonRateLimit, "the server says why"),
		} {
			t.Run(tc.name+"/"+strconv.Itoa(refusal.code), func(t *testing.T) {
				t.Parallel()
				f := newFakeBQ(t)
				db, c := openFake(t, f, testConfig())
				_, err := c.open(t.Context())
				require.NoError(t, err)

				c.waits.retry = 3 * time.Second // Enough for a few tries, even on a slow computer.
				f.handle(tc.route, func(*fakeReq) fakeResp { return refusal })
				err = tc.do(t.Context(), db)
				require.ErrorContains(t, err, "bigquery: the server says why")

				// If the caller gives up, the error is that.
				c.waits.retry = time.Minute
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(shortWait, cancel)
				require.ErrorIs(t, tc.do(ctx, db), context.Canceled)
			})
		}
	}
}

// openVia returns the DB of an open source, whose requests go to endpoint through tr.
func openVia(t *testing.T, f *fakeBQ, endpoint string, tr http.RoundTripper) (*sql.DB, *connector) {
	t.Helper()
	db, c := openFake(t, f, testConfig())
	c.opts = append(c.opts, option.WithEndpoint(endpoint), option.WithHTTPClient(&http.Client{Transport: tr}))
	client, rest, err := c.newClients(t.Context())
	require.NoError(t, err)
	c.client, c.rest = client, rest
	return db, c
}

// quickCalls are calls that use quick or quickRead.
var quickCalls = []struct {
	do   func(ctx context.Context, db *sql.DB) error
	name string
}{
	{name: "client", do: func(ctx context.Context, db *sql.DB) error { return db.PingContext(ctx) }},
	{name: "list_schemas", do: func(ctx context.Context, db *sql.DB) error {
		_, err := (&driveri{}).ListSchemas(ctx, db)
		return err
	}},
	{name: "list_tables", do: func(ctx context.Context, db *sql.DB) error {
		_, err := (&driveri{}).ListTableNames(ctx, db, "", true, true)
		return err
	}},
}

// TestConnectTimeout verifies that sq tries again if a connection times out, and that the error
// says so if they all do. The error of package net matches context.DeadlineExceeded.
func TestConnectTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range quickCalls {
		for _, always := range []bool{false, true} {
			t.Run(tc.name+"/"+strconv.FormatBool(always), func(t *testing.T) {
				t.Parallel()
				f := newFakeBQ(t)
				f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
				f.handle(routeTables, func(*fakeReq) fakeResp { return respOK(&bq.TableList{}) })
				var dials atomic.Int64
				tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					d := &net.Dialer{}
					if dials.Add(1) == 1 || always {
						d.Deadline = time.Now().Add(-time.Second)
					}
					return d.DialContext(ctx, network, addr)
				}}
				t.Cleanup(tr.CloseIdleConnections)
				db, c := openVia(t, f, f.srv.URL, tr)
				if !always {
					require.NoError(t, tc.do(t.Context(), db))
					require.EqualValues(t, 2, dials.Load())
					return
				}
				c.waits.retry = 3 * time.Second
				err := tc.do(t.Context(), db)
				require.ErrorContains(t, err, "bigquery: request failed: dial tcp")
				require.ErrorContains(t, err, "i/o timeout")
				require.Greater(t, dials.Load(), int64(1))
			})
		}
	}
}

// TestNoRetry verifies that sq gives up at once if a connection fails in a way that won't pass.
func TestNoRetry(t *testing.T) {
	t.Parallel()
	proxy := func(status int) func(t *testing.T) (*http.Transport, string) {
		return func(t *testing.T) (*http.Transport, string) {
			t.Helper()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			t.Cleanup(srv.Close)
			proxyURL, err := url.Parse(srv.URL)
			require.NoError(t, err)
			return &http.Transport{Proxy: http.ProxyURL(proxyURL)}, "https://bigquery.example.com/"
		}
	}
	for _, tc := range []struct {
		setup func(t *testing.T) (tr *http.Transport, endpoint string)
		name  string
		want  string
	}{
		{proxy(http.StatusProxyAuthRequired), "proxy_login", "Proxy Authentication Required"},
		{proxy(http.StatusForbidden), "proxy_forbids", "Forbidden"},
		{func(t *testing.T) (*http.Transport, string) {
			t.Helper()
			srv := httptest.NewUnstartedServer(http.NotFoundHandler())
			srv.Config.ErrorLog = log.New(io.Discard, "", 0)
			srv.StartTLS()
			t.Cleanup(srv.Close)
			tr := srv.Client().Transport.(*http.Transport).Clone()
			tr.TLSClientConfig.ServerName = "wrong.test"
			return tr, srv.URL
		}, "wrong_certificate", "tls: failed to verify certificate"},
	} {
		for _, call := range quickCalls {
			t.Run(tc.name+"/"+call.name, func(t *testing.T) {
				t.Parallel()
				var dials atomic.Int64
				tr, endpoint := tc.setup(t)
				tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					dials.Add(1)
					return (&net.Dialer{}).DialContext(ctx, network, addr)
				}
				t.Cleanup(tr.CloseIdleConnections)
				db, c := openVia(t, newFakeBQ(t), endpoint, tr)
				c.waits.retry = 3 * time.Second
				require.ErrorContains(t, call.do(t.Context(), db), "bigquery: request failed: "+tc.want)
				require.EqualValues(t, 1, dials.Load())
			})
		}
	}
}

// TestLoginTimeout checks the error for a login server that stops answering. Google's library
// uses an http.Client with a time limit to sign in, and only for that.
func TestLoginTimeout(t *testing.T) {
	t.Parallel()
	ended := make(chan struct{})
	login := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-ended }))
	t.Cleanup(login.Close)
	t.Cleanup(func() { close(ended) })

	var err error
	// If the clock is coarse, as on Windows, net/http can miss that it was the client's own limit
	// that passed. Then the error is only the context's.
	require.Eventually(t, func() bool {
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodPost, login.URL, nil)
		if reqErr != nil {
			return false
		}
		var resp *http.Response
		if resp, err = (&http.Client{Timeout: 50 * time.Millisecond}).Do(req); err == nil {
			_ = resp.Body.Close()
			return false
		}
		return strings.Contains(err.Error(), "Client.Timeout")
	}, 30*time.Second, time.Millisecond)

	// The request to BigQuery fails with the login's error.
	err = &url.Error{Op: "Get", URL: "https://bigquery.example.com/", Err: err}
	require.EqualError(t, errw(err), "bigquery: login failed: no answer")
	require.ErrorIs(t, errw(err), context.DeadlineExceeded)
	require.True(t, isRetryable(err))
}

// TestListSchemas_SlowPages verifies that the limit on listing datasets is for each page.
func TestListSchemas_SlowPages(t *testing.T) {
	t.Parallel()
	const pages = 4
	f := newFakeBQ(t)
	f.handle(routeDatasets, func(r *fakeReq) fakeResp {
		time.Sleep(800 * time.Millisecond)
		n, _ := strconv.Atoi(r.Query.Get("pageToken"))
		list := &bq.DatasetList{Datasets: []*bq.DatasetListDatasets{
			{DatasetReference: &bq.DatasetReference{DatasetId: "d" + strconv.Itoa(n)}},
		}}
		if n+1 < pages {
			list.NextPageToken = strconv.Itoa(n + 1)
		}
		return respOK(list)
	})
	db, c := openFake(t, f, testConfig())
	_, err := c.open(t.Context())
	require.NoError(t, err)
	c.waits.retry = 3 * time.Second // Less than all the pages take.
	got, err := (&driveri{}).ListSchemas(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, []string{"d0", "d1", "d2", "d3"}, got)
}

// TestChildrenAffected verifies that the rows changed by a script's statements are added up
// across pages, and that if a page doesn't arrive, there's a warning.
func TestChildrenAffected(t *testing.T) {
	t.Parallel()
	for _, answered := range []bool{true, false} {
		t.Run(strconv.FormatBool(answered), func(t *testing.T) {
			t.Parallel()
			f := newFakeBQ(t)
			f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(queryJob(r.ID, "DONE", 0, nil)) })
			f.handle(routeList, func(r *fakeReq) fakeResp {
				require.Equal(t, "script", r.Query.Get("parentJobId"))
				if r.Query.Get("pageToken") == "" {
					return respOK(&bq.JobList{NextPageToken: "page2", Jobs: []*bq.JobListJobs{
						{Statistics: queryJob("", "", 4, nil).Statistics},
					}})
				}
				if !answered {
					<-r.Ctx.Done()
					return fakeResp{drop: true}
				}
				return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{{Statistics: queryJob("", "", 1, nil).Statistics}}})
			})
			_, c := openFake(t, f, testConfig())
			ctx, log := logContext(t)
			client, err := c.open(ctx)
			require.NoError(t, err)
			job, err := client.JobFromID(ctx, "script")
			require.NoError(t, err)

			if answered {
				require.EqualValues(t, 5, c.childrenAffected(ctx, job))
				require.Empty(t, log.String())
				return
			}
			c.waits.retry = 3 * time.Second // Enough for the first page.
			require.Equal(t, dialect.RowsAffectedUnsupported, c.childrenAffected(ctx, job))
			require.Contains(t, log.String(), "Can't tell how many rows BigQuery job changed")
		})
	}
}

// TestUnanswered_Login is TestUnanswered for a login server that stops answering once
// the source is open and the token has expired.
func TestUnanswered_Login(t *testing.T) {
	t.Parallel()
	var hits atomic.Int64
	ended := make(chan struct{})
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if hits.Add(1) > 1 {
			// Google's library also signs in ahead of time, in the background, for up to 30
			// seconds. The server's Close shouldn't wait for that.
			select {
			case <-r.Context().Done():
			case <-ended:
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token": "tok3n", "token_type": "Bearer", "expires_in": 1}`))
	}))
	t.Cleanup(login.Close)
	t.Cleanup(func() { close(ended) })
	f := newFakeBQ(t)
	cfg := testConfig()
	cfg.CredentialsFile, _ = writeKeyFile(t, login.URL)
	c := newConnector(cfg, option.WithEndpoint(f.srv.URL))
	db := sql.OpenDB(c)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	// Only one request, so that it's sent before the token expires.
	_, err := c.open(t.Context())
	require.NoError(t, err)

	time.Sleep(1100 * time.Millisecond) // Until the token has expired.
	c.waits.retry = 3 * time.Second     // Enough to send the login request, even on a slow computer.
	start := time.Now()
	_, err = (&driveri{}).ListTableNames(t.Context(), db, "", true, true)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 10*time.Second, "the library's own limit is 30 seconds")
	require.Eventually(t, func() bool { return hits.Load() > 1 }, 10*time.Second, time.Millisecond)
	require.Empty(t, f.requests(routeTables))
}

// TestSlowResult verifies that the limit on quick requests doesn't apply to a query's
// result, which can take any time.
func TestSlowResult(t *testing.T) {
	t.Parallel()
	interval := schemaOf(col("a", "INTERVAL"))
	integer := schemaOf(col("a", "INTEGER"))
	for _, tc := range []struct {
		name   string
		schema *bq.TableSchema
		val    string
	}{
		{"client", integer, "1"},
		{"raw", interval, "0-0 1 0:0:0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			slowly := func(resp fakeResp) fakeHandler {
				return func(*fakeReq) fakeResp {
					time.Sleep(2 * shortWait)
					return resp
				}
			}
			f := newFakeBQ(t)
			f.handle(routeQuery, slowly(respOK(&bq.QueryResponse{JobReference: jobRef("job1")})))
			f.handle(routeResults, slowly(resultPage("job1", tc.schema, "", rawRowOf(tc.val))))
			db, c := openFake(t, f, testConfig())
			_, err := c.open(t.Context())
			require.NoError(t, err)
			c.waits.retry = shortWait

			rows, err := db.QueryContext(t.Context(), "SELECT 1")
			require.NoError(t, err)
			require.Equal(t, [][]string{{tc.val}}, scanAll(t, rows))
		})
	}
}
