package databricks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	dbsqlerr "github.com/databricks/databricks-sql-go/v2/errors"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
)

// coldStartPAT is a fake PAT for the cold-start tests.
const coldStartPAT = "dapiCOLDSTART0123"

// newStateServer returns a TLS server that answers the warehouse state
// endpoint for warehouse "abc" with handler, and a dsnParts pointing at it
// with the given HTTP path and the driver's default lookup timeout.
// The returned counter counts requests.
func newStateServer(t *testing.T, httpPath string, handler http.HandlerFunc) (dsnParts, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/api/2.0/sql/warehouses/abc" ||
			r.Header.Get("Authorization") != "Bearer "+coldStartPAT {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	p := dsnParts{
		host:     strings.TrimPrefix(srv.URL, "https://"),
		token:    coldStartPAT,
		httpPath: httpPath,
		hc:       srv.Client(),
	}
	return p, &calls
}

// stateHandler returns a handler that reports state.
func stateHandler(state string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"abc","name":"wh","state":%q}`, state)
	}
}

func TestDiagnoseColdStart(t *testing.T) {
	const warehousePath = "/sql/1.0/warehouses/abc"
	origErr := errz.Wrap(context.DeadlineExceeded, "open ping @dbx")

	testCases := []struct {
		name     string
		httpPath string
		handler  http.HandlerFunc
		wantMsg  string // Empty means err is returned unchanged.
		wantCall bool
	}{
		{
			name:     "starting",
			httpPath: warehousePath,
			handler:  stateHandler("STARTING"),
			wantMsg:  "databricks: warehouse abc is starting: open ping @dbx: context deadline exceeded",
			wantCall: true,
		},
		{
			name:     "stopped",
			httpPath: warehousePath,
			handler:  stateHandler("STOPPED"),
			wantMsg:  "databricks: warehouse abc is stopped: open ping @dbx: context deadline exceeded",
			wantCall: true,
		},
		{
			name:     "endpoints_path_starting",
			httpPath: "/sql/1.0/endpoints/abc",
			handler:  stateHandler("STARTING"),
			wantMsg:  "databricks: warehouse abc is starting: open ping @dbx: context deadline exceeded",
			wantCall: true,
		},
		{
			name:     "routed_path_decoded_starting",
			httpPath: "/sql/1.0/warehouses/abc?o=7474651956624955",
			handler:  stateHandler("STARTING"),
			wantMsg:  "databricks: warehouse abc is starting: open ping @dbx: context deadline exceeded",
			wantCall: true,
		},
		{
			name:     "routed_path_encoded_starting",
			httpPath: "/sql/1.0/warehouses/abc%3Fo%3D7474651956624955",
			handler:  stateHandler("STARTING"),
			wantMsg:  "databricks: warehouse abc is starting: open ping @dbx: context deadline exceeded",
			wantCall: true,
		},
		{
			name:     "running",
			httpPath: warehousePath,
			handler:  stateHandler("RUNNING"),
			wantCall: true,
		},
		{
			name:     "stopping",
			httpPath: warehousePath,
			handler:  stateHandler("STOPPING"),
			wantCall: true,
		},
		{
			name:     "http_500",
			httpPath: warehousePath,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprintf(w, `{"error_code":"INTERNAL_ERROR","message":"token %s"}`, coldStartPAT)
			},
			wantCall: true,
		},
		{
			name:     "malformed_json",
			httpPath: warehousePath,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"state":`))
			},
			wantCall: true,
		},
		{
			name:     "cluster_path",
			httpPath: "/sql/protocolv1/o/1/2",
			handler:  stateHandler("STARTING"),
		},
		{
			name:     "routed_cluster_path",
			httpPath: "/sql/protocolv1/o/1/2?o=1",
			handler:  stateHandler("STARTING"),
		},
		{
			name:     "routed_suffix_not_digits",
			httpPath: "/sql/1.0/warehouses/abc?o=x",
			handler:  stateHandler("STARTING"),
		},
		{
			name:     "no_path",
			httpPath: "",
			handler:  stateHandler("STARTING"),
		},
		{
			name:     "extra_segment",
			httpPath: "/sql/1.0/warehouses/abc/x",
			handler:  stateHandler("STARTING"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			p, calls := newStateServer(t, tc.httpPath, tc.handler)

			got := diagnoseColdStart(context.Background(), p, origErr)
			require.Error(t, got)
			require.True(t, errors.Is(got, context.DeadlineExceeded))
			require.NotContains(t, got.Error(), coldStartPAT)
			require.NotContains(t, fmt.Sprintf("%+v", got), coldStartPAT)
			if tc.wantCall {
				require.Equal(t, int32(1), calls.Load())
			} else {
				require.Equal(t, int32(0), calls.Load())
			}

			if tc.wantMsg == "" {
				require.Same(t, origErr, got)
				return
			}
			require.Equal(t, tc.wantMsg, got.Error())
		})
	}
}

func TestDiagnoseColdStart_timeout(t *testing.T) {
	// Let the request deadline expire on the fake clock without a TLS handshake.
	synctest.Test(t, func(t *testing.T) {
		origErr := errz.Wrap(context.DeadlineExceeded, "open ping @dbx")
		p := dsnParts{
			host:     "host.example:443",
			token:    coldStartPAT,
			httpPath: "/sql/1.0/warehouses/abc",
			timeout:  200 * time.Millisecond,
			hc: &http.Client{
				Transport: httpz.RoundTrip(nil, func(_ http.RoundTripper, r *http.Request) (*http.Response, error) {
					ctx := r.Context()
					_, bounded := ctx.Deadline()
					require.True(t, bounded, "warehouse state request must have a deadline")
					<-ctx.Done()
					require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
					return nil, errz.Err(ctx.Err())
				}),
			},
		}

		start := time.Now()
		require.Same(t, origErr, diagnoseColdStart(context.Background(), p, origErr))
		require.Equal(t, p.timeout, time.Since(start))
	})
}

// TestDiagnoseColdStart_ctx verifies that an expired caller context, as
// after a ping timeout, doesn't stop the lookup, and that a canceled one
// skips it.
func TestDiagnoseColdStart_ctx(t *testing.T) {
	origErr := errz.Wrap(context.DeadlineExceeded, "ping @dbx")

	p, calls := newStateServer(t, "/sql/1.0/warehouses/abc", stateHandler("STARTING"))
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	got := diagnoseColdStart(expired, p, origErr)
	require.Equal(t, "databricks: warehouse abc is starting: ping @dbx: context deadline exceeded", got.Error())
	require.Equal(t, int32(1), calls.Load())

	p, calls = newStateServer(t, "/sql/1.0/warehouses/abc", stateHandler("STARTING"))
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	got = diagnoseColdStart(canceled, p, origErr)
	require.Same(t, origErr, got)
	require.Equal(t, int32(0), calls.Load())

	require.Nil(t, diagnoseColdStart(context.Background(), p, nil))
	require.Equal(t, int32(0), calls.Load())
}

func TestWarehouseState(t *testing.T) {
	p, _ := newStateServer(t, "", stateHandler("RUNNING"))
	state, err := warehouseState(context.Background(), p.host, coldStartPAT, "abc", p.hc)
	require.NoError(t, err)
	require.Equal(t, "RUNNING", state)

	p, _ = newStateServer(t, "", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `{"message":"bad token %s"}`, coldStartPAT)
	})
	_, err = warehouseState(context.Background(), p.host, coldStartPAT, "abc", p.hc)
	require.Error(t, err)
	require.Contains(t, err.Error(), "403")
	require.NotContains(t, err.Error(), coldStartPAT)
}

func TestDSNPartsOf(t *testing.T) {
	p := dsnPartsOf("databricks://token:" + coldStartPAT + "@host.example:443/sql/1.0/warehouses/abc?catalog=c")
	require.Equal(t, "host.example:443", p.host)
	require.Equal(t, coldStartPAT, p.token)
	require.Equal(t, "/sql/1.0/warehouses/abc", p.httpPath)

	require.Equal(t, dsnParts{}, dsnPartsOf("not a location"))
}

// TestDsnPartsOf_Routed verifies that the HTTP path of a location carrying
// the encoded ?o= routing suffix yields the bare warehouse ID.
func TestDsnPartsOf_Routed(t *testing.T) {
	p := dsnPartsOf(base + "%3Fo%3D7474651956624955?catalog=c")
	id, ok := warehouseID(p.httpPath)
	require.True(t, ok)
	require.Equal(t, "abc", id)
}

// TestDiagnoseOpenErr_RealTime checks the error for a Real-Time warehouse,
// for both error chains databricks-sql-go v2.1.0 returns: on the first
// connect, its kernel error joined with the Thrift rejection; on a later
// connect, which skips Thrift for a warehouse it has cached as Real-Time, only
// the kernel error, which tells the user to rebuild sq. Each chain passes
// through the scrubbing connector and the opening ping's wrap, as in Open. The
// error is one line, names the warehouse type, keeps the driver's errors in
// its chain, and skips the cold-start lookup.
func TestDiagnoseOpenErr_RealTime(t *testing.T) {
	kernelErr := fmt.Errorf("databricks: %w; rebuild with -tags databricks_kernel and "+
		"CGO_ENABLED=1, or unset WithUseKernel", dbsqlerr.ErrKernelNotCompiled)
	thriftErr := fmt.Errorf("databricks: request error: open session request error: %w",
		dbsqlerr.ErrReydenThriftUnsupported)

	testCases := []struct {
		name     string
		err      error
		isThrift bool // The chain has the Thrift rejection, and spans lines.
	}{
		{name: "first_connect", err: errors.Join(kernelErr, thriftErr), isThrift: true},
		{
			name: "cached",
			err: fmt.Errorf("databricks: warehouse abc is cached as Reyden so Thrift was skipped, "+
				"but the kernel backend could not be created: %w", kernelErr),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			p, calls := newStateServer(t, "/sql/1.0/warehouses/abc", stateHandler("RUNNING"))
			err := errz.Wrapf(scrub(tc.err, nil), "open ping %s", "@dbx")
			require.Equal(t, tc.isThrift, strings.Contains(err.Error(), "\n"))

			got := diagnoseOpenErr(context.Background(), p, "open ping @dbx", err)
			require.Equal(t,
				"open ping @dbx: databricks: warehouse abc is a Real-Time warehouse, which isn't supported",
				got.Error())
			require.ErrorIs(t, got, dbsqlerr.ErrKernelNotCompiled)
			require.Equal(t, tc.isThrift, errors.Is(got, dbsqlerr.ErrReydenThriftUnsupported))
			require.Zero(t, calls.Load(), "no warehouse state lookup")
		})
	}

	t.Run("cluster_path", func(t *testing.T) {
		p := dsnParts{httpPath: "/sql/protocolv1/o/123/0123-456789-abcdefgh"}
		got := diagnoseOpenErr(context.Background(), p, "ping @dbx", kernelErr)
		require.Equal(t, "ping @dbx: databricks: Real-Time warehouses aren't supported", got.Error())
		require.ErrorIs(t, got, dbsqlerr.ErrKernelNotCompiled)
	})

	t.Run("other_error", func(t *testing.T) {
		p, calls := newStateServer(t, "/sql/1.0/warehouses/abc", stateHandler("STARTING"))
		err := errz.Wrap(context.DeadlineExceeded, "open ping @dbx")
		got := diagnoseOpenErr(context.Background(), p, "open ping @dbx", err)
		require.Equal(t, "databricks: warehouse abc is starting: open ping @dbx: context deadline exceeded", got.Error())
		require.Equal(t, int32(1), calls.Load(), "the cold-start lookup runs")
	})
}
