package rqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rqlite/gorqlite"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// fakeCluster is an rqlite cluster of three nodes. The first is the leader, to which gorqlite
// sends each request first. A write that reaches any node counts, because every node passes
// writes on to the leader.
type fakeCluster struct {
	nodes []*httptest.Server

	// first handles each statement that's sent to the first node. If it returns true, that
	// was the whole response.
	first func(w http.ResponseWriter, r *http.Request) (done bool)

	// got has the path of each request with a statement, by node.
	got [3][]string
	mu  sync.Mutex
}

// addNode starts the next node.
func (c *fakeCluster) addNode(t *testing.T) *httptest.Server {
	t.Helper()
	i := len(c.nodes)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.serve(i, w, r)
	}))
	t.Cleanup(server.Close)
	c.nodes = append(c.nodes, server)
	return server
}

// newFakeCluster returns a cluster, and a DB for it whose requests time out after reqTimeout. It
// waits for a write that was canceled for up to cancelLimit.
func newFakeCluster(t *testing.T, reqTimeout, cancelLimit time.Duration) (*fakeCluster, *sql.DB) {
	t.Helper()
	c := &fakeCluster{}
	for range len(c.got) {
		c.addNode(t)
	}

	connector := newTestConnector(c.nodes[0].URL, &http.Transport{DisableKeepAlives: true})
	connector.reqTimeout, connector.cancelLimit = reqTimeout, cancelLimit
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.PingContext(t.Context()))
	c.reset()
	return c, db
}

func (c *fakeCluster) serve(node int, w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/status":
		_, _ = io.WriteString(w, `{"node":{},"store":{"leader":"raft0","metadata":{}}}`)
		return
	case "/nodes":
		nodes := map[string]any{}
		for i, server := range c.nodes {
			nodes[strconv.Itoa(i)] = map[string]any{
				"api_addr": server.URL, "addr": fmt.Sprintf("raft%d", i), "reachable": true, "leader": i == 0,
			}
		}
		_ = json.NewEncoder(w).Encode(nodes)
		return
	}

	// The server notices that the client has gone only once the body is read.
	_, _ = io.Copy(io.Discard, r.Body)
	c.mu.Lock()
	c.got[node] = append(c.got[node], r.URL.Path)
	first := c.first
	c.mu.Unlock()
	if node == 0 && first != nil && first(w, r) {
		return
	}
	if r.URL.Path == "/db/execute" {
		_, _ = io.WriteString(w, `{"results":[{"rows_affected":1}]}`)
		return
	}
	_, _ = io.WriteString(w, `{"results":[{"columns":["1"],"types":["integer"],"values":[[1]]}]}`)
}

// reset forgets the requests so far.
func (c *fakeCluster) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = [3][]string{}
}

// setFirst sets c.first.
func (c *fakeCluster) setFirst(first func(w http.ResponseWriter, r *http.Request) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.first = first
}

// counts returns the number of statements that the first node got, and that the others got.
// gorqlite uses those in any order.
func (c *fakeCluster) counts() [2]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return [2]int{len(c.got[0]), len(c.got[1]) + len(c.got[2])}
}

// Ways for the first node to fail once it has the request.
var (
	hang = func(_ http.ResponseWriter, r *http.Request) bool {
		<-r.Context().Done()
		return true
	}
	drop = func(http.ResponseWriter, *http.Request) bool { panic(http.ErrAbortHandler) }
	// cutOff breaks off in the response's body.
	cutOff = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, `{"results":`)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	respond = func(code int, body string) func(w http.ResponseWriter, _ *http.Request) bool {
		return func(w http.ResponseWriter, _ *http.Request) bool {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body+"\n")
			return true
		}
	}
)

// The ways that sq sends a statement.
var (
	viaExec = func(ctx context.Context, db *sql.DB, query string) error {
		_, err := db.ExecContext(ctx, query)
		return err
	}
	viaBatch = func(ctx context.Context, db *sql.DB, query string) error {
		_, err := writeAtomic(ctx, db, gorqlite.ParameterizedStatement{Query: query})
		return err
	}
	viaQuery = func(ctx context.Context, db *sql.DB, query string) error {
		var got int
		return db.QueryRowContext(ctx, query).Scan(&got)
	}
	// viaScript is how a script sends a statement that can return rows.
	viaScript = func(ctx context.Context, db *sql.DB, query string) error {
		var got int
		return db.QueryRowContext(ctx, query, unifiedQuery{}).Scan(&got)
	}
)

// TestFailover_Unconfirmed tests that a write that may have completed isn't sent to another
// node, where it could run again. See #2448.
func TestFailover_Unconfirmed(t *testing.T) {
	t.Parallel()

	const insert, returning = "INSERT INTO t VALUES (1)", "INSERT INTO t VALUES (1) RETURNING a"
	for _, send := range []struct {
		name  string
		send  func(ctx context.Context, db *sql.DB, query string) error
		query string
	}{
		{"exec", viaExec, insert},
		{"batch", viaBatch, insert},
		{"script", viaScript, returning},
		{"script_with", viaScript, "WITH a AS (SELECT 1) INSERT INTO t SELECT * FROM a RETURNING a"},
		{"script_pragma", viaScript, "PRAGMA user_version = 1"},
		{"script_two", viaScript, "SELECT 1; " + insert},
	} {
		for _, tc := range []struct {
			name    string
			first   func(w http.ResponseWriter, r *http.Request) bool
			wantErr string
		}{
			{"timeout", hang, "timed out"},
			{"drop", drop, "failed: EOF"},
			{"cut_off", cutOff, "failed: unexpected EOF"},
			{"bad_gateway", respond(http.StatusBadGateway, "proxy says no"), "failed: 502 Bad Gateway: proxy says no"},
			{"gateway_timeout", respond(http.StatusGatewayTimeout, ""), "failed: 504 Gateway Timeout"},
			{
				// rqlite couldn't encode the results of a write that completed.
				"server_error", respond(http.StatusInternalServerError, "json: unsupported value: +Inf"),
				"failed: 500 Internal Server Error: json: unsupported value: +Inf",
			},
			{
				// Envoy's response if the connection to the node breaks.
				"proxy_unavailable", respond(http.StatusServiceUnavailable, "upstream connect error"),
				"failed: 503 Service Unavailable: upstream connect error",
			},
			{
				// The node lost its connection to the leader.
				"forward", respond(http.StatusOK, `{"results":[],"error":"read protobuf length: i/o timeout"}`),
				"failed: read protobuf length: i/o timeout",
			},
			{
				// The node couldn't decode the leader's reply.
				"forward_reply", respond(http.StatusOK, `{"results":[],"error":"protobuf unmarshal: proto: bad"}`),
				"failed: protobuf unmarshal: proto: bad",
			},
			{
				"forward_panic", respond(http.StatusOK, `{"results":[],"error":"panic reading response from node: x"}`),
				"failed: panic reading response from node: x",
			},
			{
				"leadership", respond(http.StatusOK, `{"results":[],"error":"leadership lost while committing log"}`),
				"failed: leadership lost while committing log",
			},
			{
				"snapshot", respond(http.StatusOK, `{"results":[],"error":"snapshot restored while committing log"}`),
				"failed: snapshot restored while committing log",
			},
			{
				"shutdown", respond(http.StatusOK, `{"results":[],"error":"raft is already shutdown"}`),
				"failed: raft is already shutdown",
			},
			{
				// A proxy accepted the write, but didn't pass on the node's response.
				"accepted", respond(http.StatusAccepted, "queued"), "failed: 202 Accepted: queued",
			},
			{"not_json", respond(http.StatusOK, "<html>"), "failed: invalid response"},
			{"no_results", respond(http.StatusOK, "{}"), "failed: invalid response: no results"},
			{"null_results", respond(http.StatusOK, `{"results":null}`), "failed: invalid response: no results"},
			{"bad_results", respond(http.StatusOK, `{"results":{}}`), "failed: invalid response: json: cannot unmarshal"},
		} {
			t.Run(send.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				reqTimeout := time.Minute
				if tc.name == "timeout" {
					reqTimeout = 2 * time.Second
				}
				c, db := newFakeCluster(t, reqTimeout, time.Minute)
				c.setFirst(tc.first)

				err := send.send(t.Context(), db, send.query)
				require.Equal(t, [2]int{1, 0}, c.counts())
				host := c.nodes[0].Listener.Addr().String()
				require.ErrorContains(t, err, "rqlite: can't tell whether the write completed: request to "+host)
				require.ErrorContains(t, err, tc.wantErr)
				require.NotContains(t, err.Error(), gorqlitePeersPreamble)
				require.NotContains(t, err.Error(), context.DeadlineExceeded.Error())
				require.Equal(t, tc.name == "timeout", errors.Is(err, context.DeadlineExceeded))

				// It isn't taken for a problem with connecting, such as a node that needs TLS.
				src := &source.Source{Handle: "@rq", Location: location.Parse(drivertype.Rqlite, "rqlite://"+host)}
				wrapped := enrichConnError(errw(err), src)
				require.ErrorContains(t, wrapped, "rqlite: can't tell whether the write completed")
				_, isHuman := errors.AsType[errz.HumanReadable](wrapped)
				require.False(t, isHuman)

				// The connection still works.
				c.setFirst(nil)
				c.reset()
				require.NoError(t, send.send(t.Context(), db, send.query))
				require.Equal(t, [2]int{1, 0}, c.counts())
			})
		}
	}
}

// TestFailover_Write tests that a write still goes to another node if it can't have completed.
func TestFailover_Write(t *testing.T) {
	for name, send := range map[string]func(ctx context.Context, db *sql.DB, query string) error{
		"exec": viaExec, "batch": viaBatch, "script": viaScript,
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("refused", func(t *testing.T) {
				c, db := newFakeCluster(t, time.Minute, time.Minute)
				c.nodes[0].Close()
				require.NoError(t, send(t.Context(), db, "INSERT INTO t VALUES (1)"))
				require.Equal(t, [2]int{0, 1}, c.counts())
			})

			// The node has no leader to send the write to.
			t.Run("no_leader", func(t *testing.T) {
				c, db := newFakeCluster(t, time.Minute, time.Minute)
				c.setFirst(respond(http.StatusServiceUnavailable, errTextNoLeader))
				require.NoError(t, send(t.Context(), db, "INSERT INTO t VALUES (1)"))
				require.Equal(t, [2]int{1, 1}, c.counts())
			})

			t.Run("unauthorized", func(t *testing.T) {
				c, db := newFakeCluster(t, time.Minute, time.Minute)
				c.setFirst(respond(http.StatusUnauthorized, "Unauthorized"))
				require.NoError(t, send(t.Context(), db, "INSERT INTO t VALUES (1)"))
				require.Equal(t, [2]int{1, 1}, c.counts())
			})
		})
	}

	// The first node doesn't answer the attempt to connect.
	t.Run("connect_timeout", func(t *testing.T) {
		c, db := newFakeCluster(t, time.Minute, time.Minute)
		require.NoError(t, db.Close())
		stuck := c.nodes[0].Listener.Addr().String()
		var opened bool
		transport := &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if opened && addr == stuck {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		}
		connector := newTestConnector(c.nodes[0].URL, transport)
		connector.reqTimeout = time.Second
		db = sql.OpenDB(connector)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.PingContext(t.Context()))
		c.reset()
		opened = true
		require.NoError(t, viaExec(t.Context(), db, "INSERT INTO t VALUES (1)"))
		require.Equal(t, [2]int{0, 1}, c.counts())
	})
}

// TestFailover_Rejected tests that a write that the server says has failed keeps its error, and
// isn't sent to another node.
func TestFailover_Rejected(t *testing.T) {
	for name, send := range map[string]func(ctx context.Context, db *sql.DB, query string) error{
		"exec": viaExec, "batch": viaBatch, "script": viaScript,
	} {
		for _, tc := range []struct{ name, body, wantErr string }{
			{"statement", `{"results":[{"error":"UNIQUE constraint failed: t.a"}]}`, "UNIQUE constraint failed: t.a"},
			{"commit", `{"results":[],"error":"FOREIGN KEY constraint failed"}`, "FOREIGN KEY constraint failed"},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				c, db := newFakeCluster(t, time.Minute, time.Minute)
				c.setFirst(respond(http.StatusOK, tc.body))
				err := send(t.Context(), db, "INSERT INTO t VALUES (1)")
				require.ErrorContains(t, err, tc.wantErr)
				require.False(t, isUnconfirmedWrite(err))
				require.Equal(t, [2]int{1, 0}, c.counts())
			})
		}
	}
}

// TestFailover_Query tests that a query goes to another node after any failure.
func TestFailover_Query(t *testing.T) {
	t.Parallel()

	for _, send := range []struct {
		name  string
		send  func(ctx context.Context, db *sql.DB, query string) error
		query string
	}{
		{"query", viaQuery, "SELECT 1"},
		{"script", viaScript, "SELECT 1;"},
		{"script_with", viaScript, "WITH a AS (SELECT 1) SELECT * FROM a"},
		{"script_values", viaScript, "/* a */ VALUES (1)"},
	} {
		for name, first := range map[string]func(w http.ResponseWriter, r *http.Request) bool{
			"timeout": hang, "drop": drop, "bad_gateway": respond(http.StatusBadGateway, ""),
		} {
			t.Run(send.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				reqTimeout := time.Minute
				if name == "timeout" {
					reqTimeout = 2 * time.Second
				}
				c, db := newFakeCluster(t, reqTimeout, time.Minute)
				c.setFirst(first)
				require.NoError(t, send.send(t.Context(), db, send.query))
				require.Equal(t, [2]int{1, 1}, c.counts())
			})
		}
	}
}

// roundTripFunc is an http.RoundTripper.
type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestWriteGuard_Reconnect tests that a write isn't taken for one that may have completed if the
// transport gave up on a reused connection, and then couldn't connect again.
func TestWriteGuard_Reconnect(t *testing.T) {
	t.Parallel()

	for _, reconnect := range []bool{false, true} {
		t.Run(strconv.FormatBool(reconnect), func(t *testing.T) {
			t.Parallel()
			errFailed := errors.New("failed")
			guard := &writeGuard{inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				_, _ = io.ReadAll(req.Body)
				if reconnect {
					_, err := req.GetBody()
					require.NoError(t, err)
				}
				return nil, errFailed
			})}
			err := guard.write(t.Context(), func() error {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost", strings.NewReader("a"))
				require.NoError(t, err)
				_, err = guard.RoundTrip(req)
				return err
			})
			require.ErrorIs(t, err, errFailed)
			require.Equal(t, !reconnect, isUnconfirmedWrite(err))
		})
	}
}
