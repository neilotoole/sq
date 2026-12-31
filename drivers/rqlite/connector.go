package rqlite

import (
	"cmp"
	"context"
	"crypto/tls"
	"database/sql/driver"
	"net/http"
	"time"

	"github.com/rqlite/gorqlite"
	"github.com/rqlite/gorqlite/stdlib"

	"github.com/neilotoole/sq/libsq/core/shutdown"
)

// connector is a database/sql connector that opens gorqlite connections with
// an http.Client that sq builds. gorqlite's own Open always uses its default
// client, whose timeout is fixed at 10 seconds, whatever the DSN's timeout
// param says. Nor can that client skip verification of TLS certificates, for
// ?insecure=true.
type connector struct {
	// transport is used for every request.
	transport http.RoundTripper
	grace     *shutdown.Grace
	dsn       string

	// openTimeout limits the time that Connect takes.
	openTimeout time.Duration

	// reqTimeout limits the time that each HTTP request takes, including those
	// that Connect makes.
	reqTimeout time.Duration

	// cancelLimit is that of writeGuard. If it's zero, it's defaultCancelLimit.
	cancelLimit time.Duration
}

// defaultCancelLimit is how long the driver waits for the outcome of a write that was canceled. It
// must be less than shutdown.HoldLimit.
const defaultCancelLimit = 8 * time.Second

// Connect implements driver.Connector. Unless cluster discovery is disabled,
// gorqlite makes requests to the node here, but without a context. So, until
// it returns, the client's requests are canceled when ctx is done, or when
// c.openTimeout expires.
func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, c.openTimeout)
	defer cancel()

	client := &http.Client{
		Timeout:   c.reqTimeout,
		Transport: &ctxTransport{ctx: ctx, inner: c.transport},
	}
	conn, err := gorqlite.OpenWithClient(c.dsn, client)
	if err != nil {
		// Strip any *url.Error wrapper first: c.dsn carries inline
		// userinfo, and gorqlite returns a bare net/url parse error for a
		// bad URL, whose message embeds the raw URL (password included).
		// Mirrors dsnFromLocation's redaction guarantee.
		return nil, errw(stripURLError(err))
	}

	// The conn is open, and nothing else uses client yet. From here on, each
	// request has the context of its query.
	guard := &writeGuard{
		inner: c.transport, grace: c.grace, cancelLimit: cmp.Or(c.cancelLimit, defaultCancelLimit),
	}
	client.Transport = guard

	// Wrap with sqConn (matching sqDriver.Open) so the
	// ColumnTypeDatabaseTypeName enrichment from sqRows is in
	// effect. Without this wrap, every column kind resolves to
	// kind.Unknown.
	return &sqConn{Conn: &stdlib.Conn{Connection: conn}, guard: guard}, nil
}

// Driver implements driver.Connector. Returns sqDriver (the same
// driver registered as sqDBDrvrName) for sql.DB.Driver() introspection.
func (c *connector) Driver() driver.Driver {
	return &sqDriver{inner: &stdlib.Driver{}}
}

// ctxTransport is an http.RoundTripper that also ends each request when ctx is
// done.
type ctxTransport struct {
	ctx   context.Context //nolint:containedctx // Lives only as long as Connect.
	inner http.RoundTripper
}

// RoundTrip implements http.RoundTripper.
func (t *ctxTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// The response body is read after RoundTrip returns, so reqCtx must
	// outlive it. It ends with t.ctx, or with the request's own context, which
	// has the client's timeout.
	reqCtx, cancel := context.WithCancel(t.ctx)
	context.AfterFunc(req.Context(), cancel)
	return t.inner.RoundTrip(req.WithContext(reqCtx))
}

// newTransport returns a transport for requests to an rqlite node. If insecure
// is true, it doesn't verify the server's TLS certificate: that's only for
// ?insecure=true.
//
// For insecure, http.DefaultTransport is cloned so that ProxyFromEnvironment,
// HTTP/2 support, keepalive tuning, and dial timeouts are preserved. Only the
// TLSClientConfig is overridden.
func newTransport(insecure bool) http.RoundTripper {
	if !insecure {
		return http.DefaultTransport
	}

	// http.DefaultTransport is documented as *http.Transport, but
	// test harnesses sometimes replace it. Fall back to a fresh
	// *http.Transport on the (unreachable in production) path.
	var transport *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = dt.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.TLSClientConfig = &tls.Config{
		//nolint:gosec // ?insecure=true is an explicit user opt-in
		InsecureSkipVerify: true,
		// MinVersion is set explicitly as defense in depth; TLS 1.2 is the
		// modern floor even when certificate verification is skipped.
		MinVersion: tls.VersionTLS12,
	}
	return transport
}
