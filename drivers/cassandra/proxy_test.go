package cassandra_test

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	sqldriver "database/sql/driver"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/cassandra"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// proxy is a server that forwards each connection to the Cassandra server that
// the tests use. It stands in for a server with another configuration.
type proxy struct {
	lis      net.Listener
	upstream string
	conns    []net.Conn
	requests bytes.Buffer // What the clients sent.
	changed  *sync.Cond   // For the fields below. It uses mu.
	stalled  int          // The number of conns, from the first, that are stalled.
	stallOn  string       // See stallOnText.
	blocked  int          // The number of conns that wait because of either.
	mu       sync.Mutex
	wg       sync.WaitGroup
	closed   bool
	down     bool   // See outage.
	holdOn   string // See holdReplies.
	held     bool   // True if a client has sent holdOn.
}

// newProxy returns a proxy to the host of loc. It uses TLS if tlsCfg is non-nil.
func newProxy(t *testing.T, loc *url.URL, tlsCfg *tls.Config) *proxy {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	if tlsCfg != nil {
		lis = tls.NewListener(lis, tlsCfg)
	}
	p := &proxy{lis: lis, upstream: loc.Host}
	p.changed = sync.NewCond(&p.mu)
	p.wg.Go(func() { p.serve(lis) })
	t.Cleanup(p.close)
	return p
}

// addr returns the "ip:port" of p.
func (p *proxy) addr() string { return p.lis.Addr().String() }

// serve forwards the connections that lis accepts, until it's closed.
func (p *proxy) serve(lis net.Listener) {
	for {
		client, err := lis.Accept()
		if err != nil {
			return
		}
		server, err := net.Dial("tcp", p.upstream)
		if err != nil {
			_ = client.Close()
			continue
		}
		if !p.add(client, server) {
			return
		}
		forward := func(dst, src net.Conn, r io.Reader) {
			_, _ = io.Copy(dst, r)
			_ = dst.Close()
			_ = src.Close()
		}
		p.wg.Go(func() { forward(server, client, io.TeeReader(client, &proxyRecorder{p: p, conn: client})) })
		p.wg.Go(func() { forward(client, server, &proxyReplies{p: p, conn: server}) })
	}
}

// add records the two ends of a connection, or closes them and returns false
// if p is closed or down.
func (p *proxy) add(client, server net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.down {
		_ = client.Close()
		_ = server.Close()
		return false
	}
	p.conns = append(p.conns, client, server)
	return true
}

// proxyRecorder records what the client on conn sent.
type proxyRecorder struct {
	p    *proxy
	conn net.Conn
}

// Write implements io.Writer. If the connection is stalled, it doesn't return until
// p is closed, so the server doesn't get b.
func (r *proxyRecorder) Write(b []byte) (int, error) {
	r.p.mu.Lock()
	defer r.p.mu.Unlock()
	stalled := func() bool {
		return slices.Contains(r.p.conns[:r.p.stalled], r.conn) ||
			(r.p.stallOn != "" && bytes.Contains(b, []byte(r.p.stallOn)))
	}
	r.p.blocked++
	defer func() { r.p.blocked-- }()
	for stalled() {
		if r.p.closed {
			return 0, net.ErrClosed
		}
		r.p.changed.Wait()
	}
	if r.p.holdOn != "" && bytes.Contains(b, []byte(r.p.holdOn)) {
		r.p.held = true
	}
	return r.p.requests.Write(b)
}

// proxyReplies reads what the server on conn sends.
type proxyReplies struct {
	p    *proxy
	conn net.Conn
}

// Read implements io.Reader. If the replies are held, it doesn't return until they no longer are,
// or p is closed.
func (r *proxyReplies) Read(b []byte) (int, error) {
	n, err := r.conn.Read(b)
	r.p.mu.Lock()
	defer r.p.mu.Unlock()
	for r.p.held && !r.p.closed {
		r.p.changed.Wait()
	}
	return n, err
}

// holdReplies holds the server's replies once a client has sent text. The server gets the text. If
// text is empty, the replies aren't held any longer.
func (p *proxy) holdReplies(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.holdOn, p.held = text, false
	p.changed.Broadcast()
}

// stall stops forwarding what the clients that are connected now send, as if the
// server didn't answer. It forwards new connections.
func (p *proxy) stall() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stalled = len(p.conns)
}

// hasBlocked returns true if a client has sent something that p doesn't forward.
func (p *proxy) hasBlocked() bool { return p.countBlocked() > 0 }

// countBlocked returns the number of connections on which hasBlocked is true.
func (p *proxy) countBlocked() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.blocked
}

// stallOnText stops forwarding a connection when a client sends text on it.
func (p *proxy) stallOnText(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stallOn = text
	p.changed.Broadcast()
}

// received returns true if a client has sent a statement with that text.
func (p *proxy) received(text string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return bytes.Contains(p.requests.Bytes(), []byte(text))
}

// count returns how many times clients have sent text.
func (p *proxy) count(text string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return bytes.Count(p.requests.Bytes(), []byte(text))
}

// drop closes the connections that p has now. It still accepts new ones.
func (p *proxy) drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, conn := range p.conns {
		_ = conn.Close()
	}
}

// outage makes p refuse connections for d, and drops the ones that it has.
func (p *proxy) outage(t *testing.T, d time.Duration) {
	t.Helper()
	p.mu.Lock()
	addr := p.addr()
	p.down = true
	_ = p.lis.Close()
	p.mu.Unlock()
	p.drop()
	time.Sleep(d)

	lis, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lis, p.down = lis, false
	p.wg.Go(func() { p.serve(lis) })
}

// close stops p, and drops its connections, as if the node went down.
func (p *proxy) close() {
	p.mu.Lock()
	p.closed = true
	_ = p.lis.Close()
	for _, conn := range p.conns {
		_ = conn.Close()
	}
	p.changed.Broadcast()
	p.mu.Unlock()
	p.wg.Wait()
}

// cassURL returns the location of sakila.Cass.
func cassURL(t *testing.T, th *testh.Helper) *url.URL {
	t.Helper()
	loc, err := url.Parse(th.Source(sakila.Cass).Location.Reveal())
	require.NoError(t, err)
	return loc
}

// openHosts opens a source that differs from the one at loc in its hosts and its
// params.
func openHosts(th *testh.Helper, loc *url.URL, hosts, params string) (driver.Grip, error) {
	u := *loc
	u.Host, u.RawQuery = hosts, params
	return th.Grips().Open(th.Context, &source.Source{
		Handle:   "@proxied_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.Cassandra, u.String()),
	}, driver.ModeReadOnly)
}

const queryCountActors = "SELECT count(*) FROM actor"

// countActors returns the number of rows of the actor table.
func countActors(th *testh.Helper, grip driver.Grip) (count int, err error) {
	db, err := grip.DB(th.Context)
	if err != nil {
		return 0, err
	}
	err = db.QueryRowContext(th.Context, queryCountActors).Scan(&count)
	return count, err
}

// TestTLS checks the TLS params of a location against a server that requires a
// client certificate.
func TestTLS(t *testing.T) {
	t.Parallel()
	loc := cassURL(t, testh.New(t))

	// The certificate of an httptest.Server is for 127.0.0.1, among others, and
	// is its own CA.
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.StartTLS()
	cert, ca := srv.TLS.Certificates[0], srv.Certificate()
	srv.Close()
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	require.NoError(t, err)

	dir := tu.TempDir(t)
	writePEM := func(name, typ string, der []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600))
		return url.QueryEscape(filepath.ToSlash(path))
	}
	caParam := "&tls_ca=" + writePEM("ca.pem", "CERTIFICATE", ca.Raw)
	certParams := "&tls_cert=" + writePEM("cert.pem", "CERTIFICATE", cert.Certificate[0]) +
		"&tls_key=" + writePEM("key.pem", "PRIVATE KEY", key)

	p := newProxy(t, loc, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert,
	})

	for _, tc := range []struct {
		name    string
		params  string
		wantErr string
	}{
		{name: "verified", params: "tls=true" + caParam + certParams},
		{name: "skip-verify", params: "tls=true&tls_skip_verify=true" + certParams},
		{name: "unknown-ca", params: "tls=true" + certParams, wantErr: "certificate"},
		{name: "no-client-cert", params: "tls=true" + caParam, wantErr: "certificate required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			grip, err := openHosts(th, loc, p.addr(), tc.params)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			count, err := countActors(th, grip)
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, count)
		})
	}
}

// TestMultipleHosts checks a location with several hosts. The hosts are proxies
// to one node, so it doesn't check how the nodes of a cluster work together.
func TestMultipleHosts(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	loc := cassURL(t, th)
	p1, p2, down := newProxy(t, loc, nil), newProxy(t, loc, nil), newProxy(t, loc, nil)
	down.close()

	// One host is down from the start.
	grip, err := openHosts(th, loc, strings.Join([]string{down.addr(), p1.addr(), p2.addr()}, ","), loc.RawQuery)
	require.NoError(t, err)
	requireCounts := func() {
		t.Helper()
		// More queries than hosts, so that each host has its turn.
		for range 6 {
			count, err := countActors(th, grip)
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, count)
		}
	}
	requireCounts()

	// The source is open as soon as it has a connection to one host. Wait until
	// each has executed a query, so that the other can take over from p1.
	require.Eventually(t, func() bool {
		_, err := countActors(th, grip)
		return err == nil && p1.received(queryCountActors) && p2.received(queryCountActors)
	}, 30*time.Second, 10*time.Millisecond)

	// Another goes down while the source is open.
	p1.close()
	requireCounts()

	// With no hosts left, a query fails, and doesn't hang.
	p2.close()
	_, err = countActors(th, grip)
	require.Error(t, err)
}

// openProxies returns a source with n hosts, which are proxies to the server. The
// server doesn't know their addresses.
func openProxies(t *testing.T, n int) (*testh.Helper, driver.Grip, []*proxy) {
	t.Helper()
	th := testh.New(t)
	loc := cassURL(t, th)
	proxies, addrs := make([]*proxy, n), make([]string, n)
	for i := range proxies {
		proxies[i] = newProxy(t, loc, nil)
		addrs[i] = proxies[i].addr()
	}
	grip, err := openHosts(th, loc, strings.Join(addrs, ","), loc.RawQuery)
	require.NoError(t, err)

	// The source is open as soon as it has a connection to one host.
	requireAllUsed(t, th, grip, proxies)
	return th, grip, proxies
}

// requireAllUsed waits until each of proxies has executed a query. A test can then
// drop their connections: if gocql loses one while it's opening it, it may keep it,
// and later statements on it fail.
func requireAllUsed(t *testing.T, th *testh.Helper, grip driver.Grip, proxies []*proxy) {
	t.Helper()
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	// gocql sends the text of a statement to each host only once, so it has to be
	// new.
	query := queryCountActors + " /* " + stringz.Uniq8() + " */"
	require.Eventually(t, func() bool {
		var count int
		err := db.QueryRowContext(th.Context, query).Scan(&count)
		return err == nil && !slices.ContainsFunc(proxies, func(p *proxy) bool { return !p.received(query) })
	}, 30*time.Second, 10*time.Millisecond)
}

// countAll returns how many times clients have sent text to any of proxies.
func countAll(proxies []*proxy, text string) (count int) {
	for _, p := range proxies {
		count += p.count(text)
	}
	return count
}

// lookupServer is what gocql sends to look up the server that it's connected to.
// When it has replaced its control connection, it does so once, and again to
// refresh its hosts.
const lookupServer = "SELECT * FROM system.local WHERE key='local'"

// TestLostConnections checks that a source still uses all of its hosts after it
// has lost its connections to them.
func TestLostConnections(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 3} {
		t.Run(strconv.Itoa(n)+"-hosts", func(t *testing.T) {
			t.Parallel()
			th, grip, proxies := openProxies(t, n)

			// Twice, because the first time, gocql adds the server again, with its own ID.
			for range 2 {
				lookups := countAll(proxies, lookupServer)
				for _, p := range proxies {
					p.drop()
				}
				require.Eventually(t, func() bool {
					_, err := countActors(th, grip)
					return err == nil && countAll(proxies, lookupServer) >= lookups+2
				}, 30*time.Second, 10*time.Millisecond)

				// The refresh continues after its lookup.
				for start := time.Now(); time.Since(start) < 500*time.Millisecond; time.Sleep(10 * time.Millisecond) {
					count, err := countActors(th, grip)
					require.NoError(t, err)
					require.Equal(t, sakila.TblActorCount, count)
				}

				requireAllUsed(t, th, grip, proxies)
			}
		})
	}
}

// TestLostConnections_outage checks that statements succeed once gocql has
// reconnected, if its hosts refused connections for a while.
func TestLostConnections_outage(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 3} {
		t.Run(strconv.Itoa(n)+"-hosts", func(t *testing.T) {
			t.Parallel()
			th, grip, proxies := openProxies(t, n)

			for range 2 {
				// A connection for statements starts with a USE statement.
				const use = `USE "`
				lookups, uses := countAll(proxies, lookupServer), countAll(proxies, use)
				var wg sync.WaitGroup
				for _, p := range proxies {
					wg.Go(func() { p.outage(t, 300*time.Millisecond) })
				}
				wg.Wait()

				// Don't execute a statement yet, because that would make gocql connect.
				require.Eventually(t, func() bool {
					return countAll(proxies, lookupServer) >= lookups+2 && countAll(proxies, use) > uses
				}, 30*time.Second, 10*time.Millisecond)
				time.Sleep(500 * time.Millisecond) // For the answer to the USE statement.
				for range 2 * n {
					count, err := countActors(th, grip)
					require.NoError(t, err)
					require.Equal(t, sakila.TblActorCount, count)
				}
				requireAllUsed(t, th, grip, proxies)
			}
		})
	}
}

// TestLostConnections_schemaChange checks that a schema change at the same time as
// a refresh neither lets the refresh through nor fails.
func TestLostConnections_schemaChange(t *testing.T) {
	t.Parallel()
	loc := cassURL(t, testh.New(t))
	p := newProxy(t, loc, nil)
	loc.Host = p.addr()
	db, prevented := cassandra.OpenRefreshing(t, loc.String())
	require.NoError(t, db.PingContext(t.Context()))
	require.Zero(t, prevented.Load())

	for range 3 {
		before := prevented.Load()
		p.drop()
		require.Eventually(t, func() bool { return prevented.Load() > before }, 30*time.Second, 10*time.Millisecond)
		require.Eventually(t, func() bool {
			var count int
			err := db.QueryRowContext(t.Context(), queryCountActors).Scan(&count)
			return err == nil && count == sakila.TblActorCount
		}, 30*time.Second, 10*time.Millisecond)
	}
}

// TestUse_silentServer verifies that a USE statement doesn't wait for the
// connections that it replaces, if they no longer get an answer.
func TestUse_silentServer(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	loc := cassURL(t, th)
	p := newProxy(t, loc, nil)
	grip, err := openHosts(th, loc, p.addr(), "timeout=30s")
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	_, err = conn.ExecContext(th.Context, "USE system")
	require.NoError(t, err)

	// gocql sends each server a heartbeat every few seconds. Closing its session
	// waits for the answer.
	p.stall()
	require.Eventually(t, p.hasBlocked, 20*time.Second, 10*time.Millisecond)
	start := time.Now()
	_, err = conn.ExecContext(th.Context, "USE system_schema")
	require.NoError(t, err)
	var name string
	require.NoError(t, conn.QueryRowContext(th.Context,
		"SELECT keyspace_name FROM keyspaces WHERE keyspace_name = 'system'").Scan(&name))
	require.NoError(t, conn.Close())
	require.Less(t, time.Since(start), 15*time.Second)
}

// TestUse_closeSilentServer verifies that closing a source takes no longer if a USE statement gave a
// connection a session of its own. After a canceled write, sq has only a little time left.
func TestUse_closeSilentServer(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	loc := cassURL(t, th)
	p := newProxy(t, loc, nil)
	loc.Host, loc.RawQuery = p.addr(), "timeout=30s"
	db := cassandra.OpenCancelLimit(t, loc.String(), time.Second, nil)
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	_, err = conn.ExecContext(th.Context, "USE system")
	require.NoError(t, err)

	// Each session has a connection for statements, and one that it controls the others with. Wait
	// for the heartbeat of each.
	p.stall()
	require.Eventually(t, func() bool { return p.countBlocked() == 4 }, 60*time.Second, 10*time.Millisecond)
	start := time.Now()
	_ = conn.Raw(func(any) error { return sqldriver.ErrBadConn }) // Closes conn, as sq does.
	require.NoError(t, db.Close())
	took := time.Since(start)
	require.Greater(t, took, 900*time.Millisecond, "the sessions closed without waiting")
	require.Less(t, took, 1700*time.Millisecond)
}

// TestUse_timeout verifies that the error doesn't say that a keyspace doesn't exist
// if the server only didn't answer.
func TestUse_timeout(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	loc := cassURL(t, th)
	p := newProxy(t, loc, nil)
	grip, err := openHosts(th, loc, p.addr(), "timeout=2s")
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	p.stallOnText(`USE "system`)
	_, err = db.ExecContext(th.Context, "USE system_schema")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "does not exist")
	t.Log(err)

	p.stallOnText("")
	_, err = db.ExecContext(th.Context, "USE nope")
	require.EqualError(t, err, "keyspace {nope} does not exist")
}
