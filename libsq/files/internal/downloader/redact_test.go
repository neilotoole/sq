package downloader_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/files/internal/downloader"
	"github.com/neilotoole/sq/testh/tu"
)

// TestGet_LogOmitsURLSecrets verifies that the downloader doesn't log the
// password or query values of the download URL, nor does New's error for
// an invalid URL show the URL.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestGet_LogOmitsURLSecrets(t *testing.T) {
	const (
		pwSecret  = "PWS3CRET"
		sigSecret = "SIGS3CRET"
	)

	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte("a,b\n1,2\n"))
	}))
	t.Cleanup(srvr.Close)

	dlURL := strings.Replace(srvr.URL, "http://", "http://alice:"+pwSecret+"@", 1) +
		"/data.csv?sig=" + sigSecret + "#" + sigSecret

	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := lg.NewContext(context.Background(), log)

	dl, err := downloader.New(t.Name(), httpz.NewDefaultClient(), dlURL, tu.TempDir(t))
	require.NoError(t, err)
	_, stream, err := dl.Get(ctx)
	require.NoError(t, err)
	require.NotNil(t, stream)
	// Drain the stream, which promotes the download to the cache and closes
	// the staging file. An open file would fail the temp dir's cleanup on
	// Windows.
	r := stream.NewReader(ctx)
	stream.Seal()
	_, err = ioz.DrainClose(r)
	require.NoError(t, err)

	got := buf.String()
	require.Contains(t, got, "url="+srvr.URL)
	require.NotContains(t, got, "data.csv?sig")
	require.NotContains(t, got, pwSecret)
	require.NotContains(t, got, sigSecret)

	for _, badURL := range []string{
		"http://alice:" + pwSecret + "@ho st/x.csv",
		// url.ParseRequestURI accepts this, but http.NewRequest doesn't.
		"http://example.com/x.csv?sig=" + sigSecret + "#%zz",
	} {
		_, err = downloader.New(t.Name(), httpz.NewDefaultClient(), badURL, tu.TempDir(t))
		require.Error(t, err)
		require.NotContains(t, err.Error(), pwSecret)
		require.NotContains(t, err.Error(), sigSecret)
	}
}

// TestDownloader_ErrorsOmitURLSecrets verifies that the downloader's
// errors don't show the password or query values of the download URL.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestDownloader_ErrorsOmitURLSecrets(t *testing.T) {
	const (
		pwSecret  = "PWS3CRET"
		sigSecret = "SIGS3CRET"
	)

	// Nothing listens on port 1, so the request fails.
	dlURL := "http://alice:" + pwSecret + "@127.0.0.1:1/data.csv?sig=" + sigSecret

	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := lg.NewContext(context.Background(), log)

	dl, err := downloader.New(t.Name(), httpz.NewDefaultClient(), dlURL, tu.TempDir(t))
	require.NoError(t, err)

	// No download has run, so there's no cache yet.
	_, err = dl.CacheFile(ctx)
	require.Error(t, err)
	require.NotContains(t, err.Error(), pwSecret)
	require.NotContains(t, err.Error(), sigSecret)

	_, _, err = dl.Get(ctx)
	require.Error(t, err)
	require.NotContains(t, err.Error(), pwSecret)
	require.NotContains(t, err.Error(), sigSecret)

	// The failed download left nothing in the cache.
	_, err = dl.CacheFile(ctx)
	require.Error(t, err)
	require.NotContains(t, err.Error(), pwSecret)
	require.NotContains(t, err.Error(), sigSecret)

	got := buf.String()
	require.NotContains(t, got, pwSecret)
	require.NotContains(t, got, sigSecret)
}
