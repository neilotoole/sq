package rqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

// writeGuard is an http.RoundTripper that keeps a write from running more than once on a
// cluster (#2448).
//
// If a request fails for any reason, gorqlite sends it to the next node. For a write, that's
// only safe if the first node can't have started it. If the node was merely slow, both copies
// can complete, because every node passes writes on to the leader. gorqlite has no option for
// this, and doesn't stop when a request fails. So after a failed write that may have completed,
// writeGuard fails the rest of gorqlite's attempts without sending them.
//
// Each connection has its own writeGuard, and database/sql doesn't use a connection from more
// than one goroutine at a time, so the fields need no lock.
//
// It also waits for the outcome of a write that's canceled: see roundTripWrite.
type writeGuard struct {
	inner http.RoundTripper
	grace *shutdown.Grace

	// ctx is that of the current write. The context of its request can also end because of
	// http.Client's timeout, and doesn't always say which it was.
	ctx context.Context //nolint:containedctx // It's only for the write.

	// unconfirmed is an unconfirmedWriteError for the current write, once it may have completed
	// without sq knowing. Otherwise, it's nil.
	unconfirmed error

	// cancelLimit is how long to wait for the outcome of a write that's canceled.
	cancelLimit time.Duration

	// writing is true during a call to write.
	writing bool
}

// write calls fn, which makes gorqlite send one write with ctx. If the write may have completed,
// but there's no valid response that says so, write returns an unconfirmedWriteError instead of
// fn's error. If ctx was canceled, that's in a driver.CanceledWriteError. If g is nil, write only
// calls fn.
func (g *writeGuard) write(ctx context.Context, fn func() error) error {
	if g == nil {
		return fn()
	}
	g.writing, g.ctx = true, ctx
	defer func() { g.writing, g.ctx, g.unconfirmed = false, nil, nil }()
	err := fn()
	switch {
	case g.unconfirmed == nil:
		return err
	case g.isCanceled():
		return driver.NewCanceledWriteError(g.unconfirmed)
	default:
		return g.unconfirmed
	}
}

// isCanceled returns true if the current write was canceled, and didn't merely time out.
func (g *writeGuard) isCanceled() bool {
	return errors.Is(g.ctx.Err(), context.Canceled)
}

// RoundTrip implements http.RoundTripper.
func (g *writeGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if !g.writing {
		return g.inner.RoundTrip(req)
	}
	if g.unconfirmed != nil {
		return nil, g.unconfirmed
	}
	return g.roundTripWrite(req)
}

// roundTripWrite sends the request of a write.
//
// rqlite has no way to stop a write, and completes it even if the client is gone. So if the
// write is canceled once the node may have it, roundTripWrite goes on waiting for the response,
// for up to g.cancelLimit.
func (g *writeGuard) roundTripWrite(req *http.Request) (*http.Response, error) {
	// The node can't have the request until there's a connection to it. The transport can try
	// again by itself, with another connection, but for a POST, it does that only if the node
	// can't have handled the first try.
	var connected atomic.Bool
	ctx, stop := g.grace.Extend(req.Context(), g.cancelLimit, "Waiting for rqlite to finish the write")
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	unwatch := context.AfterFunc(g.ctx, func() {
		if !connected.Load() {
			cancel()
		}
	})
	defer unwatch()
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { connected.Store(false) },
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	resp, err := g.inner.RoundTrip(req.WithContext(ctx))
	if err != nil {
		if connected.Load() {
			g.unconfirmed = g.newUnconfirmedWriteError(req, err)
		}
		return nil, err
	}

	// gorqlite also tries the next node if it can't read the response, so read it here.
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err == nil {
		err = checkWriteResponse(resp, body)
	}
	if err != nil {
		g.unconfirmed = g.newUnconfirmedWriteError(req, err)
		return nil, g.unconfirmed
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// errTextNoLeader is the body of rqlite's HTTP 503 for a write that it had no leader for.
const errTextNoLeader = "leader not found"

// lostTrackTexts has text from rqlite's errors, in an HTTP 200, for a write that may have
// completed although the node lost track of it.
var lostTrackTexts = []string{
	// The node passed the write on to the leader, but couldn't read the reply.
	"read protobuf ", "protobuf unmarshal: ", "panic reading response from node: ",
	// These are from the Raft library.
	"while committing log", "raft is already shutdown",
}

// checkWriteResponse returns an error if resp, the response to a write, leaves open whether the
// write completed. The error says what's wrong with the response. It's nil if the write
// completed, if one of its statements failed, or if the write wasn't started.
func checkWriteResponse(resp *http.Response, body []byte) error {
	if resp.StatusCode != http.StatusOK {
		text := strings.TrimSpace(string(body))
		switch {
		case resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusInternalServerError,
			resp.StatusCode == http.StatusServiceUnavailable && text == errTextNoLeader:
			return nil
		default:
		}
		// rqlite sends a 500 if it can't encode the results of a write that completed, but also
		// for some errors before it starts one. The other codes, and any other 503, are from a
		// proxy, which may have passed the write on.
		const maxText = 500
		if len(text) > maxText {
			text = strings.ToValidUTF8(text[:maxText], "") + "..."
		}
		return errz.Errorf("%s: %s", resp.Status, text)
	}

	var result struct {
		Error   string          `json:"error"`
		Results json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return errz.Wrap(err, "invalid response")
	}
	switch {
	case result.Error != "":
		// This can also say that the write wasn't started, or that its transaction couldn't be
		// committed.
		if slices.ContainsFunc(lostTrackTexts, func(s string) bool { return strings.Contains(result.Error, s) }) {
			return errz.New(result.Error)
		}
		return nil
	case len(result.Results) == 0 || string(result.Results) == "null":
		return errz.New("invalid response: no results")
	default:
		return nil
	}
}

// unconfirmedWriteError is the error for a write that may have completed, although its request
// failed.
type unconfirmedWriteError struct {
	cause error
	host  string
}

// newUnconfirmedWriteError returns an unconfirmedWriteError for req, which failed with err.
func (g *writeGuard) newUnconfirmedWriteError(req *http.Request, err error) error {
	ctx := req.Context()
	if g.isCanceled() {
		err = g.ctx.Err()
	} else if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		// http.Client also cancels the request at its timeout, and err can be either one's.
		err = context.DeadlineExceeded
	} else if ctx.Err() != nil {
		err = ctx.Err()
	}
	return errz.Err(&unconfirmedWriteError{cause: err, host: req.URL.Host})
}

// Error implements error.
func (e *unconfirmedWriteError) Error() string {
	msg := "rqlite: can't tell whether the write completed: request to " + e.host
	if errors.Is(e.cause, context.DeadlineExceeded) {
		return msg + " timed out"
	}
	return fmt.Sprintf("%s failed: %v", msg, e.cause)
}

// Unwrap returns the reason that the request failed.
func (e *unconfirmedWriteError) Unwrap() error { return e.cause }

// isUnconfirmedWrite returns true if err is, or wraps, an unconfirmedWriteError.
func isUnconfirmedWrite(err error) bool {
	_, ok := errors.AsType[*unconfirmedWriteError](err)
	return ok
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	// If the query hasn't started to return its result, its error says it: see writeGuard.
	if !started || isReadOnly(query) {
		return false
	}
	toks, err := sqlsplit.Tokens(query, sqlsplit.SQLite())
	if err != nil || len(toks) == 0 {
		return err != nil
	}
	var writeToks []string
	switch strings.ToUpper(toks[0]) {
	case "EXPLAIN":
		return false
	case "PRAGMA":
		writeToks = []string{"="}
	case "SELECT", "VALUES", "WITH":
		// It can also be several statements.
		writeToks = []string{"INTO", "UPDATE", "DELETE", ";"}
		if toks[len(toks)-1] == ";" {
			toks = toks[:len(toks)-1]
		}
	default:
		return true
	}
	return slices.ContainsFunc(toks, func(tok string) bool {
		return slices.Contains(writeToks, strings.ToUpper(tok))
	})
}

// isReadOnly returns true if query is one statement that can't change anything. If in doubt, it
// returns false.
func isReadOnly(query string) bool {
	splitter := sqlsplit.New(strings.NewReader(query), sqlsplit.SQLite())
	stmt, err := splitter.Next()
	if err != nil || (stmt.Verb != "SELECT" && stmt.Verb != "VALUES") {
		return false
	}
	_, err = splitter.Next()
	return errors.Is(err, io.EOF)
}
