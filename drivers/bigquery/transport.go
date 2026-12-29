package bigquery

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/option/internaloption"
	htransport "google.golang.org/api/transport/http"
)

// newHTTPClient returns an HTTP client that signs in as opts say. All of the source's
// requests use it, so they share one login, and one pool of connections.
//
// Google's library makes the client as it does for its own ones. In particular, it applies a
// client certificate, if the computer has one for access to Google Cloud.
func newHTTPClient(ctx context.Context, handshakeLimit time.Duration, opts []option.ClientOption,
) (*http.Client, error) {
	// These are options that bq.NewService adds too. Without the last one, signing in would
	// ignore the request's context.
	opts = append([]option.ClientOption{
		internaloption.WithDefaultEndpointTemplate("https://bigquery.UNIVERSE_DOMAIN/bigquery/v2/"),
		internaloption.WithDefaultMTLSEndpoint("https://bigquery.mtls.googleapis.com/bigquery/v2/"),
		internaloption.EnableNewAuthLibrary(),
	}, opts...)
	base, _, err := htransport.NewClient(ctx, opts...)
	if err != nil {
		return nil, err
	}

	client := *base // It can be the caller's own.
	if client.Transport == nil {
		client.Transport = http.DefaultTransport
	}
	client.Transport = &handshakeRetrier{base: client.Transport, limit: handshakeLimit}
	return &client, nil
}

// handshakeTries is how often a request is tried if its TLS handshakes stall. With the default
// limit for each, that fits in the default time limit for opening a source.
const handshakeTries = 3

// handshakeRetrier is an http.RoundTripper that gives up on a TLS handshake that takes longer
// than limit, and tries again on a new connection. Now and then, one of Google's servers
// accepts a connection, but doesn't answer the handshake. Google's libraries, like net/http,
// wait ten seconds, which is as long as sq allows for opening a source.
//
// The base can make other requests first, to sign in, if they have the context of the original
// one. Their handshakes are limited too. If one stalls, base is called again, and it repeats
// only those that it hasn't cached the result of. The original request can't have been sent
// yet, so it's safe to repeat, whatever it does.
type handshakeRetrier struct {
	base  http.RoundTripper
	limit time.Duration
}

// RoundTrip implements http.RoundTripper.
func (h *handshakeRetrier) RoundTrip(req *http.Request) (*http.Response, error) {
	for try := 1; ; try++ {
		resp, unsent, err := h.roundTrip(req)
		if !unsent || try == handshakeTries || req.Context().Err() != nil {
			return resp, err
		}
		if req.Body != nil && req.Body != http.NoBody {
			// The base has closed the body.
			if req.GetBody == nil {
				return nil, err
			}
			body, bodyErr := req.GetBody()
			if bodyErr != nil {
				return nil, err
			}
			req = req.Clone(req.Context()) // A RoundTripper must not change the caller's request.
			req.Body = body
		}
	}
}

// roundTrip is one try of RoundTrip. If unsent is true, a handshake took too long, and req
// can be sent again.
func (h *handshakeRetrier) roundTrip(req *http.Request) (resp *http.Response, unsent bool, err error) {
	ctx, cancel := context.WithCancel(req.Context())
	watch := &handshakeWatch{limit: h.limit, cancel: cancel}
	resp, err = h.base.RoundTrip(req.WithContext(watch.trace(ctx)))
	stalled, connected := watch.stop()
	switch {
	case stalled:
		if err == nil {
			_ = resp.Body.Close() // Reading it would fail, because ctx is done.
		}
		return nil, !connected, handshakeTimeoutError{}
	case err != nil:
		cancel()
		return nil, false, err
	default:
		// Until the body has been read, ctx is needed.
		resp.Body = &cancelingBody{ReadCloser: resp.Body, cancel: cancel}
		return resp, false, nil
	}
}

// handshakeWatch calls cancel if a TLS handshake takes longer than limit.
type handshakeWatch struct {
	cancel context.CancelFunc

	// timer runs during a handshake. Otherwise, it's nil.
	timer *time.Timer

	limit time.Duration
	mu    sync.Mutex

	// connected is true if the latest request got a connection. It may not have waited for
	// its own handshake, because another connection became free first.
	connected bool

	// stalled is true once a handshake has taken too long.
	stalled bool
}

// trace returns a context that makes w watch the requests that are sent with it.
func (w *handshakeWatch) trace(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn:           func(string) { w.setConnected(false) },
		GotConn:           func(httptrace.GotConnInfo) { w.setConnected(true) },
		TLSHandshakeStart: w.start,
		TLSHandshakeDone:  func(tls.ConnectionState, error) { w.stop() },
	})
}

// setConnected sets w.connected. In either case, there's no handshake to wait for.
func (w *handshakeWatch) setConnected(connected bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.connected = connected
	w.stopTimer()
}

// start starts the timer, unless the request already has a connection.
func (w *handshakeWatch) start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.connected {
		return
	}
	w.stopTimer()
	var timer *time.Timer
	timer = time.AfterFunc(w.limit, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.timer == timer { // Otherwise, it was stopped too late to keep this from running.
			w.timer, w.stalled = nil, true
			w.cancel()
		}
	})
	w.timer = timer
}

// stop stops the timer, and returns the state.
func (w *handshakeWatch) stop() (stalled, connected bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopTimer()
	return w.stalled, w.connected
}

// stopTimer stops the timer, if there is one. The caller must hold w.mu.
func (w *handshakeWatch) stopTimer() {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

// cancelingBody is a response body that calls cancel when it's closed.
type cancelingBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

// Close implements io.Closer.
func (b *cancelingBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

// handshakeTimeoutError is the error of a request whose TLS handshakes all took too long. Like
// net/http's own, it's a net.Error, and one that may pass.
type handshakeTimeoutError struct{}

var _ net.Error = handshakeTimeoutError{}

// Error implements error.
func (handshakeTimeoutError) Error() string { return "TLS handshake timeout" }

// Timeout implements net.Error.
func (handshakeTimeoutError) Timeout() bool { return true }

// Temporary implements net.Error.
func (handshakeTimeoutError) Temporary() bool { return true }

// quick calls fn, which makes a request that BigQuery should answer quickly, and limits it to
// w.retry. That includes any time to sign in, and any further tries. Without it, sq could wait
// for an answer until the user interrupts it.
//
// It isn't for a query's result, which can take hours, and whose pages can be big.
func quick[T any](ctx context.Context, w waits, fn func(ctx context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, w.retry)
	defer cancel()
	return fn(ctx)
}

// quickRead is quick for a request that only reads, and that doesn't go through Google's
// client: see waits.retryRead. For a list, it's for one page, since a list can be long.
func quickRead[T any](ctx context.Context, w waits, fn func(ctx context.Context) (T, error)) (T, error) {
	return quick(ctx, w, func(ctx context.Context) (got T, err error) {
		err = w.retryRead(ctx, func(ctx context.Context) error {
			got, err = fn(ctx)
			return err
		})
		return got, err
	})
}
