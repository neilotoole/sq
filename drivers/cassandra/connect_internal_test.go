package cassandra

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// newHost returns the host at addr, an "ip:port".
func newHost(t *testing.T, addr string) *gocql.HostInfo {
	t.Helper()
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	require.NoError(t, err)
	host, err := gocql.NewHostInfoFromAddrPort(tcpAddr.IP, tcpAddr.Port)
	require.NoError(t, err)
	return host
}

// TestHostDialer_verifiesName checks that a host's certificate is verified
// against the name in the location, and not the IP address that it resolves to.
func TestHostDialer_verifiesName(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	var serverName string
	srv.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		serverName = hello.ServerName
		return nil, nil //nolint:nilnil // It keeps the server's config.
	}}
	srv.StartTLS() // Its certificate is for example.com.
	t.Cleanup(srv.Close)

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	d := &hostDialer{
		dialer: &net.Dialer{},
		tls:    &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		names:  map[string]string{addr: "example.com"},
	}
	conn, err := d.DialHost(t.Context(), newHost(t, addr))
	require.NoError(t, err)
	require.NoError(t, conn.Conn.Close())
	require.Equal(t, "example.com", serverName)

	d.names[addr] = "node1.test"
	_, err = d.DialHost(t.Context(), newHost(t, addr))
	require.ErrorContains(t, err, "not node1.test")
}

// TestHostDialer_refused checks that gocql can tell that a host refused the
// connection. Otherwise it tries again for seconds, as it would each time for
// the IPv6 address of localhost.
func TestHostDialer_refused(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, lis.Close())

	_, err = (&hostDialer{dialer: &net.Dialer{}}).DialHost(t.Context(), newHost(t, lis.Addr().String()))
	opErr, ok := err.(*net.OpError) //nolint:errorlint // As gocql checks it.
	require.True(t, ok, "got: %T", err)
	require.False(t, opErr.Temporary())
}

// TestHostPolicy_sharedAddress checks that nodes that share an IP address, as
// with a published container port for each, all get statements. gocql's own
// policies use only the first of them.
func TestHostPolicy_sharedAddress(t *testing.T) {
	p := &hostPolicy{}
	var hosts []*gocql.HostInfo
	for _, addr := range []string{"127.0.0.1:9001", "127.0.0.1:9002", "127.0.0.1:9003"} {
		hosts = append(hosts, newHost(t, addr))
		p.AddHost(hosts[len(hosts)-1])
	}

	// Each statement starts at the next host, and can move on to all of them.
	for i := range 4 {
		var got []*gocql.HostInfo
		next := p.Pick(nil)
		for host := next(); host != nil; host = next() {
			got = append(got, host.Info())
		}
		start := i % len(hosts)
		require.Equal(t, slices.Concat(hosts[start:], hosts[:start]), got)
	}
}

// TestResolveHosts_literal checks that an IP address in any form is a key of the
// form that gocql gives it. Otherwise the host would be filtered out.
func TestResolveHosts_literal(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "::1", "0:0:0:0:0:0:0:1", "2001:DB8::1", "::ffff:127.0.0.1"} {
		names, err := resolveHosts(t.Context(), nil, []string{net.JoinHostPort(addr, "9042")})
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			newHost(t, net.JoinHostPort(addr, "9042")).ConnectAddressAndPort(): addr,
		}, names)
	}
}

// TestOpen_slowDNS checks that conn.open-timeout limits how long opening a
// source waits for a DNS server that doesn't answer.
func TestOpen_slowDNS(t *testing.T) {
	var lookups atomic.Int32
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			lookups.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	src := &source.Source{
		Handle: "@slow_dns", Type: Type, Location: "cassandra://node1.test/ks",
		Options: options.Options{driver.OptConnOpenTimeout.Key(): 200 * time.Millisecond},
	}
	start := time.Now()
	_, err := (&driveri{log: lgt.New(t), resolver: resolver}).Open(t.Context(), src, driver.ModeReadOnly)
	require.Error(t, err)
	dnsErr, ok := errors.AsType[*net.DNSError](err)
	require.True(t, ok, "got: %v", err)
	require.True(t, dnsErr.IsTimeout)
	require.Positive(t, lookups.Load())
	// Without the limit, it's at least the resolver's own timeout of 5 seconds.
	require.Less(t, time.Since(start), 3*time.Second)
}

// TestHostTimeouts checks that each host gets a share of the time to open a
// session, but not so little that a distant host can't answer.
func TestHostTimeouts(t *testing.T) {
	for _, tc := range []struct {
		timeout, wantDial, wantStartup time.Duration
		hosts                          int
	}{
		{timeout: 10 * time.Second, hosts: 1, wantDial: 5 * time.Second, wantStartup: 5 * time.Second},
		{timeout: 10 * time.Second, hosts: 5, wantDial: time.Second, wantStartup: minStartupTimeout},
		{timeout: 10 * time.Second, hosts: 50, wantDial: minDialTimeout, wantStartup: minStartupTimeout},
		{timeout: time.Second, hosts: 3, wantDial: minDialTimeout, wantStartup: time.Second},
		{timeout: 100 * time.Millisecond, hosts: 3, wantDial: 100 * time.Millisecond, wantStartup: 100 * time.Millisecond},
	} {
		dial, startup := hostTimeouts(tc.timeout, tc.hosts)
		require.Equal(t, tc.wantDial, dial, "%s, %d hosts", tc.timeout, tc.hosts)
		require.Equal(t, tc.wantStartup, startup, "%s, %d hosts", tc.timeout, tc.hosts)
	}
}

// TestConnect_canceled checks that a canceled context stops a connection to a
// host that doesn't answer, and that the error says so, even if another host
// has already refused.
func TestConnect_canceled(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = silent.Close() })
	refusing, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, refusing.Close())

	cfg, err := clusterConfig("cassandra://"+refusing.Addr().String()+"/ks", "")
	require.NoError(t, err)
	cfg.Hosts = append(cfg.Hosts, silent.Addr().String())
	require.NoError(t, useOnlyHosts(t.Context(), nil, cfg, time.Minute))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	c := newConnector(cfg, lgt.New(t))
	t.Cleanup(func() { require.NoError(t, c.Close()) })
	_, err = c.Connect(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), 10*time.Second)
}

// serverError is an error response from a server.
type serverError struct {
	gocql.RequestError
	msg  string
	code int
}

func (e serverError) Code() int       { return e.code }
func (e serverError) Message() string { return e.msg }
func (e serverError) Error() string   { return e.msg }

// TestErrors checks what each kind of failure of a statement leads to: whether
// it's sent again, and whether a row of an insert may have been written.
func TestErrors(t *testing.T) {
	testCases := []struct {
		name      string
		err       error
		wantRetry gocql.RetryType
		wantClass driver.ExecErrClass
	}{
		{
			name: "invalid", err: serverError{code: gocql.ErrCodeInvalid},
			wantRetry: gocql.Rethrow, wantClass: driver.ExecErrRejected,
		},
		{
			name: "write-timeout", err: serverError{code: gocql.ErrCodeWriteTimeout},
			wantRetry: gocql.Retry, wantClass: driver.ExecErrUnconfirmed,
		},
		{
			name: "bootstrapping", err: serverError{code: gocql.ErrCodeBootstrapping},
			wantRetry: gocql.RetryNextHost, wantClass: driver.ExecErrUnconfirmed,
		},
		{
			name: "connection", err: &net.OpError{Op: "read", Err: errors.New("connection reset")},
			wantRetry: gocql.RetryNextHost, wantClass: driver.ExecErrUnconfirmed,
		},
		{
			// The server may still be executing it.
			name: "no-response", err: gocql.ErrTimeoutNoResponse,
			wantRetry: gocql.Rethrow, wantClass: driver.ExecErrUnconfirmed,
		},
		{
			name: "never-sent", err: gocql.ErrNoConnections,
			wantRetry: gocql.RetryNextHost, wantClass: driver.ExecErrLocal,
		},
		{
			name: "bad-value", err: &valueError{val: "x", typ: typeInt},
			wantRetry: gocql.Rethrow, wantClass: driver.ExecErrLocal,
		},
		{name: "canceled", err: context.Canceled, wantRetry: gocql.Rethrow, wantClass: driver.ExecErrUnconfirmed},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.wantRetry, retryPolicy{}.GetRetryType(tc.err))
			require.Equal(t, tc.wantClass, classifyExecErr(errw(tc.err), true))
		})
	}
}

// TestErrw_timeout checks that the error of a statement that takes too long
// names the location's parameter that limits it.
func TestErrw_timeout(t *testing.T) {
	err := errw(errz.Err(gocql.ErrTimeoutNoResponse))
	require.ErrorIs(t, err, gocql.ErrTimeoutNoResponse)
	require.EqualError(t, err, `no response from Cassandra within the "timeout" of the source's location`)
	require.EqualError(t, errw(err), err.Error())
}

func TestMissingTable(t *testing.T) {
	for msg, want := range map[string]string{
		"table nope does not exist":             "nope",
		"unconfigured table nope":               "nope",
		"table options foo does not exist":      "",
		"Undefined column name nope in table t": "",
	} {
		got, ok := missingTable(serverError{code: gocql.ErrCodeInvalid, msg: msg})
		require.Equal(t, want != "", ok, msg)
		if ok {
			require.Equal(t, want, got)
		}
	}
}

// TestNoRefresh checks that only the lookup of a server for a refresh fails: see
// TestLostConnections.
func TestNoRefresh(t *testing.T) {
	cfg := gocql.NewCluster("127.0.0.1:29042")
	(&noRefresh{}).set(cfg)
	require.Zero(t, cfg.Port)
	addr := net.IPv4(127, 0, 0, 1)
	requireSame := func(port int) {
		t.Helper()
		gotAddr, gotPort := cfg.AddressTranslator.Translate(addr, port)
		require.Equal(t, addr, gotAddr)
		require.Equal(t, port, gotPort)
	}

	requireSame(0)
	for range 2 {
		requireSame(29042)
		gotAddr, _ := cfg.AddressTranslator.Translate(addr, 0)
		require.Nil(t, gotAddr)
		// These are for a schema change.
		requireSame(0)
		requireSame(0)
	}
}

// TestHostPolicy_AddHost checks that a host that's added again, as after a
// reconnection, doesn't get more than its share of the statements.
func TestHostPolicy_AddHost(t *testing.T) {
	const addr1, addr2 = "127.0.0.1:1", "127.0.0.1:2"
	first, second := newHost(t, addr1), newHost(t, addr2)
	p := &hostPolicy{}
	for _, host := range []*gocql.HostInfo{first, second, first, newHost(t, addr1), newHost(t, addr2)} {
		p.AddHost(host)
	}
	require.Len(t, p.hosts, 2)
	require.Same(t, first, p.hosts[0])
	require.Same(t, second, p.hosts[1])
}
