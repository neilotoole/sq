package dbxfixture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeAPI is a scriptable fake of the Statement Execution and Unity Catalog
// APIs, for client tests.
type fakeAPI struct {
	// onSubmit returns the submit response for a statement. If nil, the
	// statement succeeds at once with no rows.
	onSubmit func(w http.ResponseWriter, r *http.Request, stmt string)

	// onPoll returns the state of statement id for poll number n (from 1).
	onPoll func(id string, n int) map[string]any

	// onCancel is called for a cancel request.
	onCancel func(id string)

	// catalogs handles /api/2.1/unity-catalog/catalogs requests.
	catalogs func(w http.ResponseWriter, r *http.Request)

	polls   map[string]int
	submits int
	cancels []string
	mu      sync.Mutex
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPost && path == "/api/2.0/sql/statements":
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.submits++
		f.mu.Unlock()
		if f.onSubmit != nil {
			f.onSubmit(w, r, body["statement"])
			return
		}
		writeJSON(w, http.StatusOK, stmtJSON("s1", stateSucceeded, nil))
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/cancel"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/2.0/sql/statements/"), "/cancel")
		f.mu.Lock()
		f.cancels = append(f.cancels, id)
		f.mu.Unlock()
		if f.onCancel != nil {
			f.onCancel(id)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/2.0/sql/statements/"):
		id := strings.TrimPrefix(path, "/api/2.0/sql/statements/")
		f.mu.Lock()
		if f.polls == nil {
			f.polls = map[string]int{}
		}
		f.polls[id]++
		n := f.polls[id]
		f.mu.Unlock()
		if f.onPoll == nil {
			writeJSON(w, http.StatusOK, stmtJSON(id, stateSucceeded, nil))
			return
		}
		resp := f.onPoll(id, n)
		if code, ok := resp["_status"].(int); ok {
			writeJSON(w, code, resp)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	case strings.HasPrefix(path, "/api/2.1/unity-catalog/catalogs"):
		if f.catalogs == nil {
			http.NotFound(w, r)
			return
		}
		f.catalogs(w, r)
	default:
		http.Error(w, "unexpected "+r.Method+" "+path, http.StatusTeapot)
	}
}

func (f *fakeAPI) counts() (submits int, cancels []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.submits, append([]string(nil), f.cancels...)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// stmtJSON returns a statement response body.
func stmtJSON(id, state string, rows [][]*string) map[string]any {
	resp := map[string]any{
		"statement_id": id,
		"status":       map[string]any{"state": state},
	}
	if rows != nil {
		resp["result"] = map[string]any{"data_array": rows}
	}
	return resp
}

// newTestClient returns a client for an httptest server running api, with
// short timings.
func newTestClient(t *testing.T, api http.Handler) *client {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)

	cfg, err := ParseLocation(testLoc)
	require.NoError(t, err)
	c := newClient(cfg, srv.Client())
	c.baseURL = srv.URL
	c.pollEvery = 5 * time.Millisecond
	c.drainTimeout = 300 * time.Millisecond
	c.submitTimeout = 5 * time.Second
	return c
}

func strp(s string) *string { return &s }

func TestExecSucceeded(t *testing.T) {
	api := &fakeAPI{onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
		writeJSON(w, http.StatusOK, stmtJSON("s1", stateSucceeded, [][]*string{{strp("1"), nil}}))
	}}
	c := newTestClient(t, api)

	rows, err := c.exec(context.Background(), "", "", "SELECT 1, NULL", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "1", *rows[0][0])
	require.Nil(t, rows[0][1])
}

func TestExecPreCanceledDoesNotSubmit(t *testing.T) {
	api := &fakeAPI{}
	c := newTestClient(t, api)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.exec(ctx, "", "", "SELECT 1", nil)
	require.ErrorIs(t, err, context.Canceled)
	submits, _ := api.counts()
	require.Equal(t, 0, submits)
}

func TestExecFailedStates(t *testing.T) {
	for _, state := range []string{"FAILED", "CANCELED", "CLOSED"} {
		t.Run(state, func(t *testing.T) {
			api := &fakeAPI{onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
				resp := stmtJSON("s1", state, nil)
				resp["status"] = map[string]any{
					"state": state,
					"error": map[string]any{
						"error_code": "BAD_REQUEST",
						"message":    "[SOME_ERROR] it broke near " + testToken,
					},
				}
				writeJSON(w, http.StatusOK, resp)
			}}
			c := newTestClient(t, api)

			_, err := c.exec(context.Background(), "", "", "SELECT 1", nil)
			require.Error(t, err)
			require.Contains(t, err.Error(), state)
			require.Contains(t, err.Error(), "[SOME_ERROR] it broke")
			require.NotContains(t, fmt.Sprintf("%+v", err), testToken)
		})
	}
}

// TestExecPollOmittedState checks that a poll response with no state is not
// read as the previous poll's state.
func TestExecPollOmittedState(t *testing.T) {
	var canceled atomic.Bool
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s9", statePending, nil))
		},
		onPoll: func(id string, _ int) map[string]any {
			if canceled.Load() {
				return stmtJSON(id, "CANCELED", nil)
			}
			return map[string]any{"statement_id": id, "status": map[string]any{}}
		},
		onCancel: func(string) { canceled.Store(true) },
	}
	c := newTestClient(t, api)

	var failed atomic.Bool
	_, err := c.exec(context.Background(), "", "", "SELECT 1", func() { failed.Store(true) })
	require.ErrorContains(t, err, "unknown state")
	require.True(t, failed.Load())
}

func TestExecPollsUntilFinal(t *testing.T) {
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s1", statePending, nil))
		},
		onPoll: func(id string, n int) map[string]any {
			if n < 3 {
				return stmtJSON(id, stateRunning, nil)
			}
			return stmtJSON(id, stateSucceeded, [][]*string{{strp("ok")}})
		},
	}
	c := newTestClient(t, api)

	rows, err := c.exec(context.Background(), "", "", "SELECT 'ok'", nil)
	require.NoError(t, err)
	require.Equal(t, "ok", *rows[0][0])
	_, cancels := api.counts()
	require.Empty(t, cancels)
}

func TestExecMultiChunkIsError(t *testing.T) {
	api := &fakeAPI{onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
		resp := stmtJSON("s1", stateSucceeded, [][]*string{{strp("1")}})
		resp["manifest"] = map[string]any{"total_chunk_count": 2}
		writeJSON(w, http.StatusOK, resp)
	}}
	c := newTestClient(t, api)

	_, err := c.exec(context.Background(), "", "", "SELECT * FROM big", nil)
	require.ErrorContains(t, err, "more than one chunk")
}

func TestExecSubmitNotRetried(t *testing.T) {
	api := &fakeAPI{onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
		hj, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, _, err := hj.Hijack()
		require.NoError(t, err)
		_ = conn.Close()
	}}
	c := newTestClient(t, api)

	_, err := c.exec(context.Background(), "", "", "INSERT INTO t VALUES (1)", nil)
	require.Error(t, err)
	require.NotContains(t, err.Error(), testToken)
	submits, _ := api.counts()
	require.Equal(t, 1, submits)
}

func TestExecCancelDuringHeldSubmit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			cancel() // The caller gives up while the submit is in flight.
			<-release
			writeJSON(w, http.StatusOK, stmtJSON("held", statePending, nil))
		},
		onPoll: func(id string, _ int) map[string]any {
			return stmtJSON(id, "CANCELED", nil)
		},
	}
	c := newTestClient(t, api)

	go func() {
		time.Sleep(50 * time.Millisecond)
		close(release)
	}()
	_, err := c.exec(ctx, "", "", "INSERT INTO t VALUES (1)", nil)
	require.ErrorIs(t, err, context.Canceled)
	_, cancels := api.counts()
	require.Equal(t, []string{"held"}, cancels)
}

func TestExecCancelDuringPolling(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var canceled bool
	var mu sync.Mutex
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s2", statePending, nil))
		},
		onPoll: func(id string, n int) map[string]any {
			mu.Lock()
			defer mu.Unlock()
			if canceled {
				return stmtJSON(id, "CANCELED", nil)
			}
			if n == 2 {
				cancel()
			}
			return stmtJSON(id, stateRunning, nil)
		},
		onCancel: func(string) {
			mu.Lock()
			canceled = true
			mu.Unlock()
		},
	}
	c := newTestClient(t, api)

	var failed atomic.Bool
	_, err := c.exec(ctx, "", "", "INSERT INTO t VALUES (1)", func() { failed.Store(true) })
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, failed.Load(), "a canceled caller is not a statement failure")
	_, cancels := api.counts()
	require.Equal(t, []string{"s2"}, cancels)
}

func TestExecPollFailureCancels(t *testing.T) {
	var canceled bool
	var mu sync.Mutex
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s3", statePending, nil))
		},
		onPoll: func(id string, _ int) map[string]any {
			mu.Lock()
			defer mu.Unlock()
			if canceled {
				return stmtJSON(id, "CANCELED", nil)
			}
			return map[string]any{"_status": http.StatusInternalServerError, "error_code": "INTERNAL_ERROR"}
		},
		onCancel: func(string) {
			mu.Lock()
			canceled = true
			mu.Unlock()
		},
	}
	c := newTestClient(t, api)

	var failed atomic.Bool
	_, err := c.exec(context.Background(), "", "", "INSERT INTO t VALUES (1)", func() {
		mu.Lock()
		defer mu.Unlock()
		require.False(t, canceled, "onFail must be called before the cleanup")
		failed.Store(true)
	})
	require.ErrorContains(t, err, "poll statement s3")
	require.True(t, failed.Load())
	_, cancels := api.counts()
	require.Equal(t, []string{"s3"}, cancels)
}

func TestExecDrainTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("stuck", statePending, nil))
		},
		onPoll: func(id string, n int) map[string]any {
			if n == 1 {
				cancel()
			}
			return stmtJSON(id, stateRunning, nil) // Never finishes.
		},
	}
	c := newTestClient(t, api)

	_, err := c.exec(ctx, "", "", "INSERT INTO t VALUES (1)", nil)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "cleanup failed")
}

func TestExecUnknownStateCancels(t *testing.T) {
	var failed atomic.Bool
	var canceled atomic.Bool
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s4", "", nil)) // No state.
		},
		onPoll: func(id string, _ int) map[string]any {
			if canceled.Load() {
				return stmtJSON(id, "CANCELED", nil)
			}
			return map[string]any{} // An empty status is not final.
		},
		onCancel: func(string) { canceled.Store(true) },
	}
	c := newTestClient(t, api)

	_, err := c.exec(context.Background(), "", "", "INSERT INTO t VALUES (1)", func() { failed.Store(true) })
	require.ErrorContains(t, err, "unknown state")
	require.True(t, failed.Load(), "onFail must be called before the cleanup")
	_, cancels := api.counts()
	require.Equal(t, []string{"s4"}, cancels)
}

func TestExecStatementGoneDuringCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s5", statePending, nil))
		},
		onPoll: func(_ string, n int) map[string]any {
			if n == 1 {
				cancel()
				return stmtJSON("s5", stateRunning, nil)
			}
			return map[string]any{"_status": http.StatusNotFound, "error_code": "NOT_FOUND"}
		},
	}
	c := newTestClient(t, api)

	_, err := c.exec(ctx, "", "", "INSERT INTO t VALUES (1)", nil)
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, errCleanupFailed, "a statement that is gone is finished")
}

// TestExecOtherNotFoundDuringCleanup checks that a 404 other than the
// statement's own NOT_FOUND, such as a wrong endpoint, does not confirm that
// a canceled statement finished.
func TestExecOtherNotFoundDuringCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s6", statePending, nil))
		},
		onPoll: func(_ string, n int) map[string]any {
			if n == 1 {
				cancel()
				return stmtJSON("s6", stateRunning, nil)
			}
			return map[string]any{"_status": http.StatusNotFound, "error_code": "ENDPOINT_NOT_FOUND"}
		},
	}
	c := newTestClient(t, api)

	_, err := c.exec(ctx, "", "", "INSERT INTO t VALUES (1)", nil)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, errCleanupFailed)
}

// TestResponseBodyDeadline checks that a deadline hit while reading a
// response body keeps its identity.
func TestResponseBodyDeadline(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{"))
		w.(http.Flusher).Flush()
		<-stop // Stall the rest of the body.
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.getCatalog(ctx, "sq_test_x")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// TestGetRetryFreshDecode checks that a retried GET decodes into a fresh
// value: a field from an attempt that failed partway through decoding, here
// a fixture marker, must not survive into the result.
func TestGetRetryFreshDecode(t *testing.T) {
	var n atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			// The comment decodes before the bad created_at fails.
			_, _ = w.Write([]byte(`{"name":"sq_test_x","comment":"sq test fixture: building since=1","created_at":"bad"}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"sq_test_x","created_at":1796800000000}`))
	}))

	info, err := c.getCatalog(context.Background(), "sq_test_x")
	require.NoError(t, err)
	require.Equal(t, int32(2), n.Load())
	require.Empty(t, info.Comment, "a field from the failed attempt survived")
}

// TestGetNoBackoffAfterLastAttempt checks that a GET whose attempts are
// used up returns without waiting out a backoff it will not use. The
// backoff is an hour, so a wait would run into the context's deadline.
func TestGetNoBackoffAfterLastAttempt(t *testing.T) {
	var n atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error_code": "TEMPORARILY_UNAVAILABLE"})
	}))
	c.getAttempts = 1
	c.backoff = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := c.getCatalog(ctx, "sq_test_x")
	require.ErrorContains(t, err, "TEMPORARILY_UNAVAILABLE")
	require.NotErrorIs(t, err, context.DeadlineExceeded, "backed off after the last attempt")
	require.Equal(t, int32(1), n.Load())
}

// TestExecPollErrorKeptOnCancel checks that a poll that fails as the
// context ends reports the API error along with the context's. The poll's
// response is injected at the transport, so that it arrives deterministically
// together with the cancellation.
func TestExecPollErrorKeptOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	api := &fakeAPI{
		onSubmit: func(w http.ResponseWriter, _ *http.Request, _ string) {
			writeJSON(w, http.StatusOK, stmtJSON("s7", statePending, nil))
		},
		onPoll: func(string, int) map[string]any { return stmtJSON("s7", stateCanceled, nil) },
	}
	c := newTestClient(t, api)
	orig := c.hc.Transport
	var polled atomic.Bool
	c.hc.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && polled.CompareAndSwap(false, true) {
			cancel() // The context ends as the first poll fails.
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Body:       io.NopCloser(strings.NewReader(`{"error_code":"PERMISSION_DENIED"}`)),
			}, nil
		}
		return orig.RoundTrip(r)
	})

	_, err := c.exec(ctx, "", "", "SELECT 1", nil)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "PERMISSION_DENIED")
}

// roundTripFunc is an http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestGetNonRetryableKeepsCancel checks that a GET whose context ends while
// it receives an error that is not retried still reports the cancellation.
func TestGetNonRetryableKeepsCancel(t *testing.T) {
	c := newTestClient(t, http.NotFoundHandler())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.hc.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		cancel() // The context ends as the response arrives.
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Body:       io.NopCloser(strings.NewReader(`{"error_code":"PERMISSION_DENIED"}`)),
		}, nil
	})

	_, err := c.getCatalog(ctx, "sq_test_x")
	require.ErrorContains(t, err, "PERMISSION_DENIED")
	require.ErrorIs(t, err, context.Canceled)
}

// TestGetBackoffDeadline checks that a deadline hit while waiting to retry
// a GET is reported as the deadline, not as the error being retried.
func TestGetBackoffDeadline(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error_code": "TEMPORARILY_UNAVAILABLE"})
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.getCatalog(ctx, "sq_test_x")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "TEMPORARILY_UNAVAILABLE")
}

func TestNoRedirects(t *testing.T) {
	var submits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/2.0/sql/statements", func(w http.ResponseWriter, r *http.Request) {
		submits.Add(1)
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, _ *http.Request) {
		submits.Add(1)
		writeJSON(w, http.StatusOK, stmtJSON("s1", stateSucceeded, nil))
	})
	c := newTestClient(t, mux)

	_, err := c.exec(context.Background(), "", "", "INSERT INTO t VALUES (1)", nil)
	require.ErrorContains(t, err, "HTTP 307")
	require.Equal(t, int32(1), submits.Load(), "a redirect must not replay the submission")
}

func TestCatalogAPI(t *testing.T) {
	catalogs := func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/2.1/unity-catalog/catalogs")
		switch {
		case r.Method == http.MethodGet && path == "":
			switch r.URL.Query().Get("page_token") {
			case "":
				writeJSON(w, http.StatusOK, map[string]any{
					"catalogs":        []map[string]any{{"name": "a"}, {"name": "b"}},
					"next_page_token": "t1",
				})
			case "t1":
				writeJSON(w, http.StatusOK, map[string]any{"next_page_token": "t2"})
			default:
				writeJSON(w, http.StatusOK, map[string]any{
					"catalogs": []map[string]any{{"name": "c"}},
				})
			}
		case r.Method == http.MethodGet && path == "/sq_test_present":
			writeJSON(w, http.StatusOK, map[string]any{
				"name": "sq_test_present", "comment": "sq test fixture: complete sha256=3fa9c2e1",
				"created_at": int64(1796804882151),
			})
		case path == "/sq_test_wrong_404":
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error_code": "ENDPOINT_NOT_FOUND", "message": "no such endpoint",
			})
		case r.Method == http.MethodDelete && path == "/sq_test_present":
			require.Equal(t, "true", r.URL.Query().Get("force"))
			writeJSON(w, http.StatusOK, map[string]any{})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error_code": "CATALOG_DOES_NOT_EXIST", "message": "does not exist",
			})
		}
	}
	c := newTestClient(t, &fakeAPI{catalogs: catalogs})
	ctx := context.Background()

	infos, err := c.listCatalogs(ctx)
	require.NoError(t, err)
	var names []string
	for _, info := range infos {
		names = append(names, info.Name)
	}
	require.Equal(t, []string{"a", "b", "c"}, names)

	info, err := c.getCatalog(ctx, "sq_test_present")
	require.NoError(t, err)
	require.Equal(t, "sq test fixture: complete sha256=3fa9c2e1", info.Comment)
	require.Equal(t, int64(1796804882151), info.CreatedAt.UnixMilli())

	info, err = c.getCatalog(ctx, "sq_test_missing")
	require.NoError(t, err)
	require.Nil(t, info)

	require.NoError(t, c.deleteCatalog(ctx, "sq_test_present"))
	require.NoError(t, c.deleteCatalog(ctx, "sq_test_missing"))

	_, err = c.getCatalog(ctx, "sq_test_wrong_404")
	require.ErrorContains(t, err, "ENDPOINT_NOT_FOUND", "only CATALOG_DOES_NOT_EXIST means missing")
	require.Error(t, c.deleteCatalog(ctx, "sq_test_wrong_404"))

	_, err = c.getCatalog(ctx, "workspace")
	require.Error(t, err)
	require.Error(t, c.deleteCatalog(ctx, "workspace"))
}

func TestCreateCatalogExists(t *testing.T) {
	api := &fakeAPI{onSubmit: func(w http.ResponseWriter, _ *http.Request, stmt string) {
		require.Equal(t, "CREATE CATALOG sq_test_x COMMENT 'sq test fixture: building since=1'", stmt)
		resp := stmtJSON("s1", "FAILED", nil)
		resp["status"] = map[string]any{
			"state": "FAILED",
			"error": map[string]any{
				"error_code": "BAD_REQUEST",
				"message":    "[CATALOG_ALREADY_EXISTS] Cannot create catalog `sq_test_x` because it already exists.",
			},
		}
		writeJSON(w, http.StatusOK, resp)
	}}
	c := newTestClient(t, api)

	err := c.createCatalog(context.Background(), "sq_test_x", "sq test fixture: building since=1")
	require.True(t, errors.Is(err, errCatalogExists), "%v", err)
}

func TestAuthHeaderEchoRedacted(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized: "+r.Header.Get("Authorization"), http.StatusUnauthorized)
	})
	c := newTestClient(t, api)

	_, err := c.exec(context.Background(), "", "", "SELECT 1", nil)
	require.Error(t, err)
	require.NotContains(t, fmt.Sprintf("%+v", err), testToken)

	_, err = c.listCatalogs(context.Background())
	require.Error(t, err)
	require.NotContains(t, fmt.Sprintf("%+v", err), testToken)
}
