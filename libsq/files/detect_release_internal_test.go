package files

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TestFiles_DetectType_releasesDownload verifies that DetectType ends the
// download that it starts once it has read its sample, whether or not it
// detects a type: the request ends, and the download lock is released, without
// waiting for Files.Close. The source can then be detected again, and read.
func TestFiles_DetectType_releasesDownload(t *testing.T) {
	testCases := []struct {
		name     string
		detected drivertype.Type
		score    float32
		err      error
	}{
		{name: "detected", detected: drivertype.CSV, score: 1},
		{name: "not_detected"},
		{name: "detector_fails", err: errz.New("detector failed")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// The body is too big for the connection's buffers, so the request
			// stays open until the client closes it.
			body := strings.Repeat("a,b,c,d\n", 3<<20)
			var gets, open atomic.Int32
			srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				gets.Add(1)
				open.Add(1)
				defer open.Add(-1)
				_, _ = io.Copy(w, strings.NewReader(body))
			}))
			t.Cleanup(srvr.Close)

			fs := newInternalFiles(t)
			fs.AddDriverDetectors(func(ctx context.Context, newRdrFn NewReaderFunc) (drivertype.Type, float32, error) {
				r, err := newRdrFn(ctx)
				if err != nil {
					return drivertype.None, 0, err
				}
				_, err = io.ReadFull(r, make([]byte, 1024))
				if closeErr := r.Close(); err == nil {
					err = closeErr
				}
				if err == nil {
					err = tc.err
				}
				return tc.detected, tc.score, err
			})

			ctx := lg.NewContext(context.Background(), lgt.New(t))
			loc := srvr.URL + "/data"
			untyped := &source.Source{Handle: "@remote", Location: location.ParseLiteral(drivertype.None, loc)}

			for i := range 2 {
				typ, err := fs.DetectType(ctx, untyped.Handle, loc)
				if tc.detected == drivertype.None {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, tc.detected, typ)
				require.Equal(t, int32(i+1), gets.Load())
				require.Eventually(t, func() bool { return open.Load() == 0 },
					5*time.Second, 10*time.Millisecond, "the request has ended")
				requireDownloadLockReleased(t, fs, untyped)
			}

			typed := &source.Source{Handle: "@remote", Location: location.Parse(drivertype.CSV, loc)}
			r, err := fs.NewReader(ctx, typed, true)
			require.NoError(t, err)
			n, err := io.Copy(io.Discard, r)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			require.Equal(t, int64(len(body)), n)
		})
	}
}

// TestFiles_DetectType_thenPing verifies that a remote source can be pinged
// after DetectType, as "sq add" does, if its server handles one request at a
// time: a download that's still open would block the ping.
func TestFiles_DetectType_thenPing(t *testing.T) {
	// The body is too big for the connection's buffers, so the handler doesn't
	// return until the client ends the request.
	body := strings.Repeat("a,b,c,d\n", 3<<20)
	var mu sync.Mutex
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			_, _ = io.Copy(w, strings.NewReader(body))
		}
	}))
	t.Cleanup(srvr.Close)

	fs := newInternalFiles(t)
	fs.AddDriverDetectors(func(ctx context.Context, newRdrFn NewReaderFunc) (drivertype.Type, float32, error) {
		r, err := newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, err
		}
		_, err = io.ReadFull(r, make([]byte, 1024))
		if closeErr := r.Close(); err == nil {
			err = closeErr
		}
		return drivertype.CSV, 1, err
	})

	ctx := lg.NewContext(context.Background(), lgt.New(t))
	loc := srvr.URL + "/data"
	typ, err := fs.DetectType(ctx, "@remote", loc)
	require.NoError(t, err)
	require.Equal(t, drivertype.CSV, typ)

	// The timeout only makes the test fail, rather than wait for the HTTP
	// client's own timeout.
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, fs.Ping(pingCtx, &source.Source{Handle: "@remote", Location: location.Parse(typ, loc)}))
}
