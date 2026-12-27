package cassandra_test

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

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
	mu       sync.Mutex
	wg       sync.WaitGroup
	closed   bool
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
	p.wg.Go(p.serve)
	t.Cleanup(p.close)
	return p
}

// addr returns the "ip:port" of p.
func (p *proxy) addr() string { return p.lis.Addr().String() }

// serve forwards connections until p is closed.
func (p *proxy) serve() {
	for {
		client, err := p.lis.Accept()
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
		p.wg.Go(func() { forward(server, client, io.TeeReader(client, p)) })
		p.wg.Go(func() { forward(client, server, server) })
	}
}

// add records the two ends of a connection, or closes them and returns false
// if p is closed.
func (p *proxy) add(client, server net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		_ = client.Close()
		_ = server.Close()
		return false
	}
	p.conns = append(p.conns, client, server)
	return true
}

// Write implements io.Writer. It records what a client sent.
func (p *proxy) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests.Write(b)
}

// received returns true if a client has sent a statement with that text.
func (p *proxy) received(text string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return bytes.Contains(p.requests.Bytes(), []byte(text))
}

// close stops p, and drops its connections, as if the node went down.
func (p *proxy) close() {
	p.mu.Lock()
	p.closed = true
	_ = p.lis.Close()
	for _, conn := range p.conns {
		_ = conn.Close()
	}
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
		Type:     drivertype.Cassandra,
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
