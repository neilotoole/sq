package files

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// TestDetectType_failedDownload verifies that the detectors don't each retry
// a failed download. A subsequent DetectType can try again (gh1797).
func TestDetectType_failedDownload(t *testing.T) {
	for _, failure := range []string{"404", "transport"} {
		t.Run(failure, func(t *testing.T) {
			const body = "a,b,c\n1,2,3\n"
			var requests atomic.Int32
			var recovered atomic.Bool
			srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				if recovered.Load() {
					_, _ = w.Write([]byte(body))
					return
				}
				if failure == "transport" {
					panic(http.ErrAbortHandler)
				}
				http.Error(w, "not found", http.StatusNotFound)
			}))
			t.Cleanup(srvr.Close)

			fs := newInternalFiles(t)
			ctx := lg.NewContext(context.Background(), lgt.New(t))
			detectCSV := func(ctx context.Context, open NewReaderFunc) (drivertype.Type, float32, error) {
				r, err := open(ctx)
				if err != nil {
					return drivertype.None, 0, err
				}
				data, err := errz.Return(io.ReadAll(r))
				if closeErr := errz.Err(r.Close()); err == nil {
					err = closeErr
				}
				if err != nil || string(data) != body {
					return drivertype.None, 0, err
				}
				return drivertype.CSV, 1, nil
			}
			fs.AddDriverDetectors(DetectMagicNumber, detectCSV)

			loc := srvr.URL + "/data"
			typ, err := fs.DetectType(ctx, "@remote", loc)
			require.Equal(t, int32(1), requests.Load())
			require.Equal(t, drivertype.None, typ)
			if failure == "transport" {
				var urlErr *url.Error
				require.ErrorAs(t, err, &urlErr)
			} else {
				require.ErrorContains(t, err, "404 Not Found")
			}

			recovered.Store(true)
			typ, err = fs.DetectType(ctx, "@remote", loc)
			require.NoError(t, err)
			require.Equal(t, drivertype.CSV, typ)
			require.Equal(t, int32(2), requests.Load())
		})
	}
}

// TestDetectType_emptyDownload verifies that EOF from the magic number
// probe doesn't prevent other detectors from examining an open stream.
func TestDetectType_emptyDownload(t *testing.T) {
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	ctx := lg.NewContext(context.Background(), lgt.New(t))
	var called bool
	fs.AddDriverDetectors(func(context.Context, NewReaderFunc) (drivertype.Type, float32, error) {
		called = true
		return drivertype.None, 0, nil
	})
	typ, err := fs.DetectType(ctx, "@remote", srvr.URL+"/data")
	require.True(t, called)
	require.Equal(t, drivertype.None, typ)
	require.ErrorContains(t, err, "unable to determine driver type")
}
