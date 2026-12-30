package rqlite

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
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
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, db := newFakeCluster(t, time.Minute, time.Minute)
			ctx, cancel := context.WithCancel(t.Context())
			c.setFirst(func(w http.ResponseWriter, r *http.Request) bool {
				cancel()
				return hang(w, r)
			})
			err := send(ctx, db, "SELECT 1")
			require.ErrorIs(t, err, context.Canceled)
			require.False(t, errz.Has[*driver.CanceledWriteError](err))
		})
	}
}

// TestCancel_NotSent tests that a write isn't waited for if there's no connection to the node
// yet.
func TestCancel_NotSent(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	guard := &writeGuard{cancelLimit: time.Minute, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		httptrace.ContextClientTrace(req.Context()).GetConn("")
		cancel()
		select {
		case <-req.Context().Done():
		case <-time.After(20 * time.Second):
			return nil, errz.New("the request wasn't canceled")
		}
		return nil, req.Context().Err()
	})}
	err := guard.write(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost", nil)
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
	c.setFirst(func(w http.ResponseWriter, _ *http.Request) bool {
		cancel()
		go func() { _ = grace.Wait(nil) }()
		require.Equal(t, "Waiting for rqlite to finish the write", <-msgs)
		_, _ = io.WriteString(w, `{"results":[{"rows_affected":1}]}`)
		return true
	})
	require.NoError(t, viaExec(ctx, db, "INSERT INTO t VALUES (1)"))
}

// TestCancel_Truncate tests that the error says that rows may be gone, if Truncate is canceled
// after it deleted them.
func TestCancel_Truncate(t *testing.T) {
	t.Parallel()
	c := &fakeCluster{}
	server := c.addNode(t)
	src := &source.Source{Handle: "@rq", Location: location.Parse(drivertype.Rqlite,
		"rqlite://"+strings.TrimPrefix(server.URL, "http://")+"?disableClusterDiscovery=true")}
	ctx, cancel := context.WithCancel(t.Context())
	c.setFirst(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/db/execute" {
			return false
		}
		cancel()
		return hang(w, r)
	})
	affected, err := (&driveri{log: lgt.New(t)}).Truncate(ctx, src, "t", true)
	require.Equal(t, int64(1), affected)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, errz.Has[*driver.CanceledWriteError](err))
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
