package rqlite

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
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
type writeGuard struct {
	inner http.RoundTripper

	// unconfirmed is the error of the current write, once it may have completed without sq
	// knowing. It says which node had the write.
	unconfirmed error

	// writing is true during a call to write.
	writing bool
}

// write calls fn, which makes gorqlite send one write. If the write may have completed, but
// there's no valid response that says so, write returns an error that says that, instead of
// fn's. If g is nil, write only calls fn.
func (g *writeGuard) write(fn func() error) error {
	if g == nil {
		return fn()
	}
	g.writing = true
	defer func() { g.writing, g.unconfirmed = false, nil }()
	err := fn()
	if g.unconfirmed != nil {
		return g.unconfirmed
	}
	return err
}

// RoundTrip implements http.RoundTripper.
func (g *writeGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if !g.writing {
		return g.inner.RoundTrip(req)
	}
	if g.unconfirmed != nil {
		return nil, g.unconfirmed
	}

	// The node can't have the request until there's a connection to it. The transport can try
	// again by itself, with another connection, but for a POST, it does that only if the node
	// can't have handled the first try.
	var connected atomic.Bool
	ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GetConn: func(string) { connected.Store(false) },
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	resp, err := g.inner.RoundTrip(req.WithContext(ctx))
	if err != nil {
		if connected.Load() {
			g.unconfirmed = errUnconfirmedWrite(req, err)
		}
		return nil, err
	}

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusBadGateway, http.StatusGatewayTimeout:
		// A proxy got no valid response from the node.
		_ = resp.Body.Close()
		g.unconfirmed = errUnconfirmedWrite(req, errz.New(resp.Status))
		return nil, g.unconfirmed
	default:
		// The node didn't run the write. If it did, and that failed, the response is a 200
		// that has an error.
		return resp, nil
	}

	// gorqlite also tries the next node if it can't read the response, so read it here.
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		g.unconfirmed = errUnconfirmedWrite(req, err)
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// errUnconfirmedWrite returns the error for req, a write that may have completed, although the
// request failed with err.
func errUnconfirmedWrite(req *http.Request, err error) error {
	outcome := "failed"
	ctx := req.Context()
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		// http.Client also cancels the request at its timeout, and err can be either one's.
		outcome, err = "timed out", context.DeadlineExceeded
	} else if ctx.Err() != nil {
		err = ctx.Err()
	}
	return errz.Wrapf(err, "rqlite: can't tell whether the write completed: request to %s %s", req.URL.Host, outcome)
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
