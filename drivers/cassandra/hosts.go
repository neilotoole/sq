package cassandra

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"maps"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// useOnlyHosts makes a session of cfg connect only to the hosts that cfg names,
// as cqlsh does, within timeout. It looks them up with resolver.
//
// By default, gocql connects to every node of the cluster. That suits a server
// that keeps its connections, but sq sends a few statements and exits. And the
// other nodes may not be reachable, as through a tunnel, or may be in another
// data center, where a LOCAL_ consistency wouldn't mean what the user expects.
func useOnlyHosts(ctx context.Context, resolver *net.Resolver, cfg *gocql.ClusterConfig, timeout time.Duration,
) error {
	resolveCtx, cancelFn := context.WithTimeout(ctx, timeout)
	defer cancelFn()
	names, err := resolveHosts(resolveCtx, resolver, cfg.Hosts)
	if err != nil {
		return err
	}
	cfg.Hosts = slices.Sorted(maps.Keys(names))
	var dialTimeout time.Duration
	dialTimeout, cfg.ConnectTimeout = hostTimeouts(timeout, len(cfg.Hosts))
	if err = setDialer(cfg, names, dialTimeout); err != nil {
		return err
	}

	cfg.ConvictionPolicy = keepHosts{}
	cfg.DisableInitialHostLookup = true
	cfg.HostFilter = gocql.HostFilterFunc(func(host *gocql.HostInfo) bool {
		// gocql looks up the other nodes if it has to reconnect.
		_, ok := names[host.ConnectAddressAndPort()]
		return ok
	})
	return nil
}

// noRefresh is a gocql.AddressTranslator that keeps gocql from refreshing its
// list of hosts. Each session needs its own: see createSession.
//
// When gocql loses its control connection, it opens another, and then replaces
// its hosts with the nodes that the server lists, even if DisableInitialHostLookup
// is set. It assumes that the server it's connected to is on the default port, and
// uses the addresses that the server has for the others. If none of those is in
// the source's location, as with a tunnel or another port, gocql has no hosts
// left, and every later statement fails. There's no option to turn that off, but
// gocql keeps its hosts if it can't translate the server's address.
//
// This can go when gocql has a fix for
// https://github.com/apache/cassandra-gocql-driver/issues/1721.
type noRefresh struct {
	mu sync.Mutex
	// connected means that gocql has looked up the server of a new control
	// connection. If it's replacing another, a refresh is next.
	connected bool
}

var _ gocql.AddressTranslator = (*noRefresh)(nil)

// set makes cfg use n.
func (n *noRefresh) set(cfg *gocql.ClusterConfig) {
	cfg.AddressTranslator = n
	// Each of cfg.Hosts has a port, so gocql uses this one only for a node whose
	// port it doesn't know. Translate can then tell them apart.
	cfg.Port = 0
}

// Translate implements gocql.AddressTranslator. It returns the address as is,
// except for the first one without a port after a new control connection. In a
// refresh, that's the address of the server.
//
// gocql also translates such an address when it waits for the nodes of an older
// cluster to agree on a schema change. If that comes first, gocql tries it again
// after 200ms.
func (n *noRefresh) Translate(addr net.IP, port int) (net.IP, int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if port != 0 {
		n.connected = true
		return addr, port
	}
	if n.connected {
		n.connected = false
		return nil, 0
	}
	return addr, port
}

const (
	// minDialTimeout is the least time for a host to accept a connection, which
	// takes one round trip.
	minDialTimeout = 500 * time.Millisecond
	// minStartupTimeout is the least time for a host that has accepted a
	// connection to complete the CQL handshake, which takes about three round
	// trips with a password.
	minStartupTimeout = 2 * time.Second
)

// hostTimeouts returns how long to wait for each of n hosts to accept a
// connection, and then to complete the CQL handshake, if opening a session can
// take as long as timeout.
//
// Opening a session tries the hosts one at a time, twice. One that doesn't
// answer shouldn't use up the time to try the others, so each gets a share of
// timeout. But with many hosts, a share is too short for a distant host. The
// minimum for the handshake is longer, because a host that's down rarely gets
// that far.
func hostTimeouts(timeout time.Duration, n int) (dial, startup time.Duration) {
	share := timeout / time.Duration(2*n)
	return min(max(share, minDialTimeout), timeout), min(max(share, minStartupTimeout), timeout)
}

// resolveHosts returns the "ip:port" of each address of hosts, each of the form
// "host:port", with the name of its host. It leaves out a name that can't be
// resolved, unless that's all of them.
func resolveHosts(ctx context.Context, resolver *net.Resolver, hosts []string) (map[string]string, error) {
	names := map[string]string{}
	var firstErr error
	for _, hostport := range hosts {
		host, port, err := net.SplitHostPort(hostport)
		if err != nil {
			return nil, errz.Err(err)
		}
		ips, err := resolver.LookupHost(ctx, host)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		for _, ip := range ips {
			// A literal address is returned as is, but gocql formats it.
			if parsed := net.ParseIP(ip); parsed != nil {
				ip = parsed.String()
			}
			names[net.JoinHostPort(ip, port)] = host
		}
	}
	if len(names) == 0 {
		return nil, errz.Err(firstErr)
	}
	return names, nil
}

// hostDialer is a gocql.HostDialer that verifies the certificate of a host
// against the name of the host in the source's location. gocql's own dialer
// knows only the IP address, which few certificates have.
type hostDialer struct {
	dialer *net.Dialer
	tls    *tls.Config       // Nil without TLS.
	names  map[string]string // As resolveHosts returns.
}

var _ gocql.HostDialer = (*hostDialer)(nil)

// setDialer makes cfg use a hostDialer that waits as long as timeout for a host
// to accept a connection. gocql then ignores cfg.SslOpts.
func setDialer(cfg *gocql.ClusterConfig, names map[string]string, timeout time.Duration) error {
	d := &hostDialer{names: names, dialer: &net.Dialer{Timeout: timeout}}
	if opts := cfg.SslOpts; opts != nil {
		d.tls = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: !opts.EnableHostVerification, //nolint:gosec // The user's choice.
		}
		if opts.CaPath != "" {
			pem, err := os.ReadFile(opts.CaPath)
			if err != nil {
				return errz.Wrapf(err, "cassandra: param {%s}", paramTLSCA)
			}
			d.tls.RootCAs = x509.NewCertPool()
			if !d.tls.RootCAs.AppendCertsFromPEM(pem) {
				return errz.Errorf("cassandra: param {%s}: no certificates in {%s}", paramTLSCA, opts.CaPath)
			}
		}
		if opts.CertPath != "" {
			cert, err := tls.LoadX509KeyPair(opts.CertPath, opts.KeyPath)
			if err != nil {
				return errz.Wrapf(err, "cassandra: params {%s} and {%s}", paramTLSCert, paramTLSKey)
			}
			d.tls.Certificates = []tls.Certificate{cert}
		}
	}
	cfg.HostDialer = d
	return nil
}

// DialHost implements gocql.HostDialer. It doesn't wrap an error, because gocql
// retries a refused connection, with a delay, unless the error is a
// *net.OpError.
func (d *hostDialer) DialHost(ctx context.Context, host *gocql.HostInfo) (*gocql.DialedHost, error) {
	addr := host.ConnectAddressAndPort()
	conn, err := d.dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	cfg := d.tls
	if cfg != nil {
		cfg = cfg.Clone()
		cfg.ServerName = d.names[addr]
	}
	return gocql.WrapTLS(ctx, conn, addr, cfg)
}

var (
	_ gocql.HostSelectionPolicy = (*hostPolicy)(nil)
	_ gocql.ConvictionPolicy    = keepHosts{}
)

// hostPolicy sends each statement to the next host in turn. gocql's own
// policies identify a host by its IP address, so they use only one of several
// nodes that share an address, as with a tunnel or a published container port
// for each.
type hostPolicy struct {
	hosts []*gocql.HostInfo
	next  int
	mu    sync.Mutex
}

// Pick implements gocql.HostSelectionPolicy.
func (p *hostPolicy) Pick(gocql.ExecutableStatement) gocql.NextHost {
	p.mu.Lock()
	defer p.mu.Unlock()
	hosts := slices.Clone(p.hosts)
	start := p.next
	p.next++

	var i int
	return func() gocql.SelectedHost {
		if i == len(hosts) {
			return nil
		}
		host := hosts[(start+i)%len(hosts)]
		i++
		return selectedHost{host: host}
	}
}

// AddHost implements gocql.HostStateNotifier. After gocql reconnects to a host,
// it adds the host again, with another ID.
func (p *hostPolicy) AddHost(host *gocql.HostInfo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.ContainsFunc(p.hosts, func(h *gocql.HostInfo) bool {
		return h.ConnectAddressAndPort() == host.ConnectAddressAndPort()
	}) {
		p.hosts = append(p.hosts, host)
	}
}

// RemoveHost implements gocql.HostStateNotifier.
func (p *hostPolicy) RemoveHost(host *gocql.HostInfo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hosts = slices.DeleteFunc(p.hosts, func(h *gocql.HostInfo) bool { return h == host })
}

// HostUp implements gocql.HostStateNotifier.
func (p *hostPolicy) HostUp(*gocql.HostInfo) {}

// HostDown implements gocql.HostStateNotifier.
func (p *hostPolicy) HostDown(*gocql.HostInfo) {}

// Init implements gocql.HostSelectionPolicy.
func (p *hostPolicy) Init(*gocql.Session) {}

// IsLocal implements gocql.HostSelectionPolicy.
func (p *hostPolicy) IsLocal(*gocql.HostInfo) bool { return true }

// SetPartitioner implements gocql.HostSelectionPolicy.
func (p *hostPolicy) SetPartitioner(string) {}

// KeyspaceChanged implements gocql.HostSelectionPolicy.
func (p *hostPolicy) KeyspaceChanged(gocql.KeyspaceUpdateEvent) {}

// selectedHost implements gocql.SelectedHost.
type selectedHost struct {
	host *gocql.HostInfo
}

// Info implements gocql.SelectedHost.
func (h selectedHost) Info() *gocql.HostInfo { return h.host }

// Mark implements gocql.SelectedHost.
func (h selectedHost) Mark(error) {}

// keepHosts never marks a host as down, for the same reason: gocql would mark
// the first host with the address. A host without a connection is skipped, and
// gocql keeps trying to connect to it.
type keepHosts struct{}

// AddFailure implements gocql.ConvictionPolicy.
func (keepHosts) AddFailure(error, *gocql.HostInfo) bool { return false }

// Reset implements gocql.ConvictionPolicy.
func (keepHosts) Reset(*gocql.HostInfo) {}

var _ gocql.ConnectObserver = (*connectErrs)(nil)

// connectErrs records why connections failed. If gocql can't open a session, it
// returns the error of whichever host it tried last.
type connectErrs struct {
	errs map[string]error // By "host:port".
	mu   sync.Mutex
}

// ObserveConnect implements gocql.ConnectObserver.
func (c *connectErrs) ObserveConnect(o gocql.ObservedConnect) {
	if o.Err == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.errs == nil {
		c.errs = map[string]error{}
	}
	c.errs[o.Host.ConnectAddressAndPort()] = o.Err
}

// best returns the error that says most about why no session could be opened, or
// nil if no connection failed. A host that answered says more than one that
// didn't, such as the IPv6 address of "localhost".
func (c *connectErrs) best() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	rank := func(err error) int {
		if _, ok := errors.AsType[gocql.RequestError](err); ok {
			return 2
		}
		if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Op == "dial" {
			return 0
		}
		return 1
	}
	var bestHost string
	for _, host := range slices.Sorted(maps.Keys(c.errs)) {
		if bestHost == "" || rank(c.errs[host]) > rank(c.errs[bestHost]) {
			bestHost = host
		}
	}
	if bestHost == "" {
		return nil
	}
	return errz.Wrapf(c.errs[bestHost], "connect to %s", bestHost)
}
