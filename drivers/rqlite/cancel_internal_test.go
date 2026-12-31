package rqlite

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TestCancel_Write tests the error of a write that's canceled once the node has it.
func TestCancel_Write(t *testing.T) {
	t.Parallel()

	// answer has the node wait a little before it responds.
	answer := func(first func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			time.Sleep(100 * time.Millisecond)
			return first != nil && first(w, r)
		}
	}
	const never = time.Minute
	testCases := []struct {
		name       string
		first      func(http.ResponseWriter, *http.Request) bool
		reqTimeout time.Duration
		limit      time.Duration

		// wantErr is text in the error. If it's empty, the write succeeds.
		wantErr string

		// wantUnknown is true if the error is a driver.CanceledWriteError.
		wantUnknown bool
	}{
		{name: "completes", first: answer(nil), limit: never},
		{
			name:  "fails",
			first: answer(respond(http.StatusOK, `{"results":[{"error":"no such table: t"}]}`)),
			limit: never, wantErr: "no such table: t",
		},
		{
			name: "bad_answer", first: answer(respond(http.StatusBadGateway, "oops")),
			limit: never, wantErr: "context canceled", wantUnknown: true,
		},
		{name: "no_answer", first: hang, limit: 100 * time.Millisecond, wantErr: "context canceled", wantUnknown: true},
		{name: "drop", first: answer(drop), limit: never, wantErr: "context canceled", wantUnknown: true},
		{
			name: "request_timeout", first: hang, reqTimeout: 2 * time.Second, limit: never,
			wantErr: "context canceled", wantUnknown: true,
		},
	}
	for _, tc := range testCases {
		for name, send := range map[string]func(ctx context.Context, db *sql.DB, query string) error{
			"exec": viaExec, "batch": viaBatch,
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				reqTimeout := tc.reqTimeout
				if reqTimeout == 0 {
					reqTimeout = never
				}
				c, db := newFakeCluster(t, reqTimeout, tc.limit)
				ctx, cancel := context.WithCancel(t.Context())
				c.setFirst(func(w http.ResponseWriter, r *http.Request) bool {
					cancel()
					return tc.first(w, r)
				})
				err := send(ctx, db, "INSERT INTO t VALUES (1)")
				require.Equal(t, [2]int{1, 0}, c.counts())
				if tc.wantErr == "" {
					require.NoError(t, err)
					return
				}
				require.ErrorContains(t, err, tc.wantErr)
				require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err))
				require.Equal(t, tc.wantUnknown, isUnconfirmedWrite(err))
				if tc.wantUnknown {
					require.ErrorIs(t, err, context.Canceled)
				}
			})
		}
	}
}

// TestCancel_Returning is like TestCancel_Write, but for a write that returns rows.
func TestCancel_Returning(t *testing.T) {
	t.Parallel()
	c, db := newFakeCluster(t, time.Minute, 100*time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	c.setFirst(func(w http.ResponseWriter, r *http.Request) bool {
		cancel()
		return hang(w, r)
	})
	err := viaScript(ctx, db, "INSERT INTO t VALUES (1) RETURNING a")
	require.True(t, errz.Has[*driver.CanceledWriteError](err))
	require.Equal(t, [2]int{1, 0}, c.counts())
}

// TestCancel_Deadline tests that a write whose deadline passes isn't waited for.
func TestCancel_Deadline(t *testing.T) {
	t.Parallel()
	c, db := newFakeCluster(t, time.Minute, time.Minute)
	c.setFirst(hang)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err := viaExec(ctx, db, "INSERT INTO t VALUES (1)")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.True(t, isUnconfirmedWrite(err))
	require.False(t, errz.Has[*driver.CanceledWriteError](err))
}

// TestCancel_Query tests that a canceled query isn't waited for.
func TestCancel_Query(t *testing.T) {
	t.Parallel()
	for name, send := range map[string]func(ctx context.Context, db *sql.DB, query string) error{
		"query": viaQuery, "script": viaScript,
	} {
		for _, query := range []string{"SELECT 1", "EXPLAIN DELETE FROM t"} {
			t.Run(name+"/"+query, func(t *testing.T) {
				t.Parallel()
				c, db := newFakeCluster(t, time.Minute, time.Minute)
				ctx, cancel := context.WithCancel(t.Context())
				c.setFirst(func(w http.ResponseWriter, r *http.Request) bool {
					cancel()
					return hang(w, r)
				})
				err := send(ctx, db, query)
				require.ErrorIs(t, err, context.Canceled)
				require.False(t, errz.Has[*driver.CanceledWriteError](err))
			})
		}
	}
}

// TestCancel_NotSent tests that a write isn't waited for if there's no connection to the node
// yet.
func TestCancel_NotSent(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	guard := &writeGuard{cancelLimit: time.Minute, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		cancel()
		select {
		case <-req.Context().Done():
		case <-time.After(20 * time.Second):
			return nil, errz.New("the request wasn't canceled")
		}
		return nil, req.Context().Err()
	})}
	err := guard.write(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost", strings.NewReader("a"))
		require.NoError(t, err)
		_, err = guard.RoundTrip(req)
		return err
	})
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, isUnconfirmedWrite(err))
	require.False(t, errz.Has[*driver.CanceledWriteError](err))
}

// TestCancel_Hold tests that the driver asks for more time, and says what for.
func TestCancel_Hold(t *testing.T) {
	t.Parallel()
	c := &fakeCluster{}
	server := c.addNode(t)
	msgs := make(chan string, 1)
	grace := shutdown.New()
	grace.SetNotify(func(msg string) { msgs <- msg })

	p := &Provider{Log: lgt.New(t), Shutdown: grace}
	drvr, err := p.DriverFor(drivertype.Rqlite)
	require.NoError(t, err)
	src := &source.Source{
		Handle: "@rq", Location: location.Parse(drivertype.Rqlite,
			"rqlite://"+strings.TrimPrefix(server.URL, "http://")+"?disableClusterDiscovery=true"),
		Schema: "main", // The driver of the grip is then a copy.
	}
	db, err := drvr.(*driveri).withSchema("main").doOpen(t.Context(), src)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx, cancel := context.WithCancel(t.Context())
	got := make(chan string, 1)
	c.setFirst(func(w http.ResponseWriter, _ *http.Request) bool {
		cancel()
		go func() { _ = grace.Wait(nil) }()
		select {
		case msg := <-msgs:
			got <- msg
		case <-time.After(5 * time.Second): // Hold has the message shown after half a second.
			got <- "no message"
		}
		_, _ = io.WriteString(w, `{"results":[{"rows_affected":1}]}`)
		return true
	})
	require.NoError(t, viaExec(ctx, db, "INSERT INTO t VALUES (1)"))
	require.Equal(t, "Waiting for rqlite to finish the write", <-got)
}

// TestCancel_NotSent_connected tests that a canceled write isn't sent if the transport has a
// connection already, whenever the cancellation comes.
func TestCancel_NotSent_connected(t *testing.T) {
	t.Parallel()
	var got atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err == nil {
			got.Add(1)
		}
		_, _ = io.WriteString(w, `{"results":[{"rows_affected":1}]}`)
	}))
	defer server.Close()
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()

	// post sends a write. It calls before ahead of that, and gotConn once there's a connection.
	post := func(ctx context.Context, before, gotConn func()) error {
		guard := &writeGuard{cancelLimit: time.Minute, inner: transport}
		return guard.write(ctx, func() error {
			traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				GotConn: func(httptrace.GotConnInfo) { gotConn() },
			})
			req, err := http.NewRequestWithContext(traced, http.MethodPost, server.URL, strings.NewReader("[]"))
			if err != nil {
				return err
			}
			before()
			resp, err := guard.RoundTrip(req)
			if err != nil {
				return err
			}
			return resp.Body.Close()
		})
	}
	nop := func() {}
	for range 200 {
		require.NoError(t, post(t.Context(), nop, nop)) // This leaves an idle connection.
		got.Store(0)

		ctx, cancel := context.WithCancel(t.Context())
		err := post(ctx, cancel, nop)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, errz.Has[*driver.CanceledWriteError](err))
		require.Zero(t, got.Load())

		// Now the cancellation comes just before the request is sent. If the driver noticed in
		// time, the node doesn't get it. If not, the driver waits for the answer.
		ctx, cancel = context.WithCancel(t.Context())
		err = post(ctx, nop, cancel)
		if err == nil {
			require.Equal(t, int32(1), got.Load())
			continue
		}
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, errz.Has[*driver.CanceledWriteError](err))
		require.Zero(t, got.Load())
	}
}

// TestCancel_NotSent_retry tests that a write that's canceled isn't sent if the transport tries
// again by itself.
func TestCancel_NotSent_retry(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	guard := &writeGuard{cancelLimit: time.Minute, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		_, err := io.ReadAll(req.Body) // The first try sends it.
		require.NoError(t, err)
		cancel()
		time.Sleep(50 * time.Millisecond)
		require.NoError(t, req.Context().Err())
		_, err = req.GetBody()
		return nil, err
	})}
	err := guard.write(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost", strings.NewReader("a"))
		require.NoError(t, err)
		_, err = guard.RoundTrip(req)
		return err
	})
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, errz.Has[*driver.CanceledWriteError](err))
}

// TestCancel_Truncate tests a Truncate that's canceled during one of its statements. Once the rows
// are gone, it finishes the job.
func TestCancel_Truncate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		cancelOn    int  // The number of the statement.
		hangs       bool // If true, the node doesn't answer that statement, or any later one.
		wantUnknown bool
	}{
		{name: "delete", cancelOn: 1},
		{name: "probe", cancelOn: 2},
		{name: "update", cancelOn: 3},
		{name: "reset_hangs", cancelOn: 2, hangs: true, wantUnknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &fakeCluster{}
			server := c.addNode(t)
			src := &source.Source{Handle: "@rq", Location: location.Parse(drivertype.Rqlite,
				"rqlite://"+strings.TrimPrefix(server.URL, "http://")+"?disableClusterDiscovery=true")}
			ctx, cancel := context.WithCancel(t.Context())
			var count atomic.Int32
			c.setFirst(func(w http.ResponseWriter, r *http.Request) bool {
				n := int(count.Add(1))
				if n == tc.cancelOn {
					cancel()
					time.Sleep(50 * time.Millisecond)
				}
				return tc.hangs && n >= tc.cancelOn && hang(w, r)
			})
			start := time.Now()
			affected, err := (&driveri{log: lgt.New(t)}).Truncate(ctx, src, "t", true)
			require.Equal(t, int64(1), affected)
			if tc.wantUnknown {
				require.ErrorIs(t, err, context.Canceled)
				require.True(t, errz.Has[*driver.CanceledWriteError](err))
				require.Less(t, time.Since(start), 5*time.Second)
				return
			}
			require.NoError(t, err)
			// The last statement is the one that resets the counter.
			require.Equal(t, "/db/execute", c.got[0][len(c.got[0])-1])
			require.GreaterOrEqual(t, len(c.got[0]), 3)
		})
	}
}

// TestCancelLimits tests that there's time to report the outcome of a canceled Truncate.
func TestCancelLimits(t *testing.T) {
	require.Less(t, defaultCancelLimit+resetCancelLimit, shutdown.HoldLimit)
}

func TestQueryMayWrite(t *testing.T) {
	t.Parallel()
	d := &driveri{}
	for query, want := range map[string]bool{
		"SELECT 1":                                       false,
		"/* a */ SELECT 1; -- b":                         false,
		"VALUES (1)":                                     false,
		"WITH a AS (SELECT 1) SELECT * FROM a;":          false,
		"EXPLAIN DELETE FROM t":                          false,
		"PRAGMA table_info(t)":                           false,
		"PRAGMA user_version = 1":                        true,
		"INSERT INTO t VALUES (1) RETURNING a":           true,
		"WITH a AS (SELECT 1) INSERT INTO t SELECT 1":    true,
		"WITH a AS (SELECT 1) DELETE FROM t RETURNING a": true,
		"WITH a AS (SELECT 1) update t SET a = 1":        true,
		"SELECT 1; DROP TABLE t":                         true,
		"SELECT 'a":                                      true,
		"":                                               false,
	} {
		require.Equal(t, want, d.QueryMayWrite(query, true), query)
		require.False(t, d.QueryMayWrite(query, false), query)
	}
}
