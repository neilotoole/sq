package bigquery

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/option/internaloption"
	htransport "google.golang.org/api/transport/http"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// newHTTPClient returns an HTTP client that signs in as opts say, and the URL of the API to use
// it with. All of the source's requests use it, so they share one login, and one pool of
// connections.
//
// Google's library makes the client as it does for its own ones. In particular, it applies a
// client certificate, if the computer has one for access to Google Cloud.
func newHTTPClient(ctx context.Context, handshakeLimit time.Duration, opts []option.ClientOption,
) (client *http.Client, endpoint string, err error) {
	// These are options that bq.NewService adds too. Without the last one, signing in would
	// ignore the request's context.
	opts = append([]option.ClientOption{
		internaloption.WithDefaultEndpointTemplate("https://bigquery.UNIVERSE_DOMAIN/bigquery/v2/"),
		internaloption.WithDefaultMTLSEndpoint("https://bigquery.mtls.googleapis.com/bigquery/v2/"),
		internaloption.EnableNewAuthLibrary(),
	}, opts...)
	base, endpoint, err := htransport.NewClient(ctx, opts...)
	if err != nil {
		return nil, "", err
	}

	clone := *base // It can be the caller's own.
	if clone.Transport == nil {
		clone.Transport = http.DefaultTransport
	}
	clone.Transport = &handshakeRetrier{base: clone.Transport, limit: handshakeLimit}
	return &clone, endpoint, nil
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

	// handshakes counts those that have started and not ended. There can be two, because an
	// earlier request's handshake goes on if that request got another connection. What's
	// reported doesn't say which one it's about.
	handshakes int

	mu sync.Mutex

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
		TLSHandshakeDone:  func(tls.ConnectionState, error) { w.done() },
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
	w.handshakes++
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

// done records the end of a handshake. It stops the timer, unless there's another handshake,
// since the one that has ended may be an earlier request's.
func (w *handshakeWatch) done() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.handshakes--
	if w.handshakes == 0 {
		w.stopTimer()
	}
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
// for an answer until the user interrupts it. The limit can be exceeded if another request is
// signing in, because Google's library doesn't stop waiting for that one. It gives up on a login
// server that doesn't answer after 30 seconds.
//
// It isn't for a query's result, which can take hours, and whose pages can be big.
func quick[T any](ctx context.Context, w waits, fn func(ctx context.Context) (T, error)) (T, error) {
	limited, cancel := context.WithTimeout(ctx, w.retry)
	defer cancel()
	got, err := fn(limited)
	return got, limitErr(ctx, limited, w.retry, err)
}

// limitErr returns err, the error of a request made with limited, which is ctx with a limit. If
// the limit has passed, and err says only that, limitErr returns an error that says that there
// was no answer. The CLI leaves out the text of context.DeadlineExceeded, so on its own, that
// wouldn't tell the user what failed.
func limitErr(ctx, limited context.Context, limit time.Duration, err error) error {
	if err == nil || ctx.Err() != nil || limited.Err() == nil {
		return err
	}
	// Google's client returns the context's error with that of the last try, which is the one
	// that it unwraps to.
	cause := err
	for next := errors.Unwrap(cause); next != nil; next = errors.Unwrap(cause) {
		cause = next
	}
	if !errors.Is(cause, context.DeadlineExceeded) {
		return err
	}
	return newAPIError(err, "", "no answer within "+limit.String())
}

// quickRead is quick for a request that only reads, and that doesn't go through Google's
// client: see waits.retryRead. For a list, it's for one page, since a list can be long.
//
// If it runs out of time after a try has failed, the error is that of the last such try.
func quickRead[T any](ctx context.Context, w waits, fn func(ctx context.Context) (T, error)) (T, error) {
	var lastErr error
	got, err := quick(ctx, w, func(ctx context.Context) (got T, err error) {
		err = w.retryRead(ctx, func(ctx context.Context) error {
			got, err = fn(ctx)
			if err != nil && !errz.IsErrContext(err) {
				lastErr = err
			}
			return err
		})
		return got, err
	})
	if lastErr != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		err = errz.Err(lastErr)
	}
	return got, err
}
