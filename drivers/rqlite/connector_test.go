package rqlite

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// newRqliteMockHandler returns a handler that satisfies gorqlite's cluster
// discovery protocol. hostPtr is a pointer to the "host:port" string of the
// test server; it is resolved at request time so the handler can be
// constructed before the server has a URL. The handler responds to:
//   - GET /status  — returns a minimal JSON body with an empty store.leader so
//     gorqlite falls through to the /nodes fallback.
//   - GET /nodes   — returns the test server itself as the single reachable
//     leader, using *hostPtr resolved at call time.
//   - GET /db/query — returns a no-op single-row result. gorqlite routes
//     both PingContext and SELECT queries (e.g. the driver Ping's
//     "SELECT 1") here.
func newRqliteMockHandler(hostPtr *string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/status":
			// Return a store.leader raft addr with no matching metadata api_addr
			// so gorqlite successfully parses the leader but then falls back to
			// /nodes to resolve the HTTP API address.
			_, _ = w.Write([]byte(`{"node":{},"store":{"leader":"127.0.0.1:4002","metadata":{}}}`))
		case "/nodes":
			// Return the test server itself as the reachable leader.
			body := fmt.Sprintf(
				`{"1":{"api_addr":"https://%s","addr":"127.0.0.1:4002","reachable":true,"leader":true}}`,
				*hostPtr,
			)
			_, _ = w.Write([]byte(body))
		case "/db/query":
			_, _ = w.Write([]byte(`{"results":[{"columns":["1"],"types":["integer"],"values":[[1]]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// newTestConnector returns a connector for dsn with 5s timeouts.
func newTestConnector(dsn string, transport http.RoundTripper) *connector {
	return &connector{dsn: dsn, transport: transport, openTimeout: 5 * time.Second, reqTimeout: 5 * time.Second}
}

func TestConnector_DriverReturnsSqDriver(t *testing.T) {
	c := newTestConnector("https://example.invalid", newTransport(false))
	drvr := c.Driver()
	require.NotNil(t, drvr)
	_, ok := drvr.(*sqDriver)
	require.True(t, ok, "Driver() must return *sqDriver")
}

func TestConnector_SkipsVerifyOnSelfSignedCert(t *testing.T) {
	var host string
	server := httptest.NewTLSServer(newRqliteMockHandler(&host))
	t.Cleanup(server.Close)
	host = server.Listener.Addr().String()

	// Pass the full https:// URL; gorqlite's OpenWithClient accepts it directly.
	dsn := server.URL

	db := sql.OpenDB(newTestConnector(dsn, newTransport(true)))
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	// gorqlite calls /status then /nodes during cluster discovery, so a
	// successful ping confirms the TLS request went through with InsecureSkipVerify.
	require.NoError(t, db.PingContext(ctx))
}

func TestConnector_VerifyingClientFailsOnSelfSignedCert(t *testing.T) {
	var host string
	server := httptest.NewTLSServer(newRqliteMockHandler(&host))
	t.Cleanup(server.Close)
	host = server.Listener.Addr().String()

	// A transport WITHOUT InsecureSkipVerify must reject the test
	// server's self-signed cert. We check the error message for
	// "x509:" rather than type-asserting an exact x509 type because
	// the actual surfaced type depends on gorqlite's wrapping.
	verifying := &http.Transport{
		TLSClientConfig: &tls.Config{}, // default verification
	}
	db := sql.OpenDB(newTestConnector(server.URL, verifying))
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	err := db.PingContext(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "x509:",
		"expected an x509 verification error, got: %v", err)
}

// TestDoOpen_Insecure verifies that doOpen applies ?insecure=true:
// with ?tls=true&insecure=true the transport must skip verification,
// so PingContext succeeds against a self-signed
// TLS server. Without insecure=true, the default transport verifies
// the cert, and the ping must fail.
func TestDoOpen_Insecure(t *testing.T) {
	var host string
	server := httptest.NewTLSServer(newRqliteMockHandler(&host))
	t.Cleanup(server.Close)
	host = server.Listener.Addr().String()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	d := &driveri{}
	t.Run("insecure=true succeeds via skip-verify", func(t *testing.T) {
		src := &source.Source{
			Handle:   "@rq_insecure",
			Type:     drivertype.Rqlite,
			Location: location.Parse(drivertype.Rqlite, "rqlite://"+host+"?tls=true&insecure=true"),
		}
		db, err := d.doOpen(ctx, src)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.PingContext(ctx))
	})

	t.Run("without insecure the default path fails cert verification", func(t *testing.T) {
		src := &source.Source{
			Handle:   "@rq_verify",
			Type:     drivertype.Rqlite,
			Location: location.Parse(drivertype.Rqlite, "rqlite://"+host+"?tls=true"),
		}
		db, err := d.doOpen(ctx, src)
		require.NoError(t, err) // The DB connects lazily.
		t.Cleanup(func() { _ = db.Close() })
		err = db.PingContext(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "x509:")
	})
}

func TestConnector_ColumnTypeDatabaseTypeName(t *testing.T) {
	var host string
	server := httptest.NewTLSServer(newRqliteMockHandler(&host))
	t.Cleanup(server.Close)
	host = server.Listener.Addr().String()

	db := sql.OpenDB(newTestConnector(server.URL, newTransport(true)))
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	rows, err := db.QueryContext(ctx, "SELECT 1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = rows.Close() })

	cts, err := rows.ColumnTypes()
	require.NoError(t, err)
	require.Len(t, cts, 1, "expected one column from SELECT 1")
	require.Equal(t, "integer", cts[0].DatabaseTypeName(),
		"DatabaseTypeName must be propagated through sqConn->sqStmt->sqRows; "+
			"an empty string means the connector bypassed sqDriver")
}

// TestDoOpen_Timeouts verifies that conn.open-timeout limits only the time
// taken to connect, and that the location's timeout param limits each request,
// with and without TLS. See #2260.
func TestDoOpen_Timeouts(t *testing.T) {
	t.Parallel()

	const slow = 1500 * time.Millisecond

	for _, insecure := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			// slowPath is the path of the request that takes slow to answer.
			slowPath    string
			params      string
			openTimeout time.Duration
			ctxTimeout  time.Duration
			wantErr     bool
		}{
			{name: "open_timeout_connect", slowPath: "/status", openTimeout: 200 * time.Millisecond, wantErr: true},
			{name: "open_timeout_connect_nodes", slowPath: "/nodes", openTimeout: 200 * time.Millisecond, wantErr: true},
			{name: "open_timeout_not_query", slowPath: "/db/query", openTimeout: 200 * time.Millisecond},
			{name: "ctx_connect", slowPath: "/status", ctxTimeout: 200 * time.Millisecond, wantErr: true},
			{name: "param_connect", slowPath: "/status", params: "timeout=1", wantErr: true},
			{name: "param_query", slowPath: "/db/query", params: "timeout=1", wantErr: true},
			{name: "param_long_query", slowPath: "/db/query", params: "timeout=5", openTimeout: 200 * time.Millisecond},
			{name: "defaults", slowPath: "/status"},
		} {
			t.Run(fmt.Sprintf("%s/insecure_%v", tc.name, insecure), func(t *testing.T) {
				t.Parallel()

				var host string
				mock := newRqliteMockHandler(&host)
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == tc.slowPath {
						select {
						case <-time.After(slow):
						case <-r.Context().Done():
							return
						}
					}
					mock.ServeHTTP(w, r)
				})

				newServer, params := httptest.NewServer, tc.params
				if insecure {
					newServer, params = httptest.NewTLSServer, "tls=true&insecure=true&"+tc.params
				}
				server := newServer(handler)
				t.Cleanup(server.Close)
				host = server.Listener.Addr().String()

				src := &source.Source{
					Handle:   "@rq",
					Type:     drivertype.Rqlite,
					Location: location.Parse(drivertype.Rqlite, "rqlite://"+host+"?"+params),
					Options:  options.Options{},
				}
				if tc.openTimeout != 0 {
					src.Options[driver.OptConnOpenTimeout.Key()] = tc.openTimeout
				}

				ctx := context.Background()
				if tc.ctxTimeout != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.ctxTimeout)
					t.Cleanup(cancel)
				}

				db, err := (&driveri{}).doOpen(ctx, src)
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })

				start := time.Now()
				var got int
				err = db.QueryRowContext(ctx, "SELECT 1").Scan(&got)
				elapsed := time.Since(start)
				if tc.wantErr {
					require.Error(t, err)
					require.Less(t, elapsed, slow)
					return
				}
				require.NoError(t, err)
				require.Equal(t, 1, got)
				require.GreaterOrEqual(t, elapsed, slow)
			})
		}
	}
}
