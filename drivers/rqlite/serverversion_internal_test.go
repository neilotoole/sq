package rqlite

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestFetchServerVersion(t *testing.T) {
	t.Run("header without body", func(t *testing.T) {
		release := make(chan struct{})
		seen := make(chan *http.Request, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen <- r
			w.Header().Set("X-Rqlite-Version", "v10.9.0")
			w.WriteHeader(http.StatusUnauthorized)
			_ = http.NewResponseController(w).Flush()
			<-release
		}))
		defer srv.Close()
		defer close(release)

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		loc := "rqlite://user:password@" + strings.TrimPrefix(srv.URL, "http://") + "?timeout=10"
		version, err := fetchServerVersion(ctx, &source.Source{Location: location.Parse(drivertype.Rqlite, loc)})
		require.NoError(t, err)
		require.Equal(t, "v10.9.0", version)
		req := <-seen
		require.Equal(t, "/status", req.URL.RequestURI())
		user, password, ok := req.BasicAuth()
		require.True(t, ok)
		require.Equal(t, "user", user)
		require.Equal(t, "password", password)
	})

	t.Run("redirect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/other" {
				w.Header().Set("X-Rqlite-Version", "v11.0.0")
				return
			}
			http.Redirect(w, r, "/other", http.StatusMovedPermanently)
		}))
		defer srv.Close()
		version, err := fetchServerVersion(t.Context(), &source.Source{
			Location: location.Parse(drivertype.Rqlite, "rqlite://"+strings.TrimPrefix(srv.URL, "http://")),
		})
		require.NoError(t, err)
		require.Empty(t, version)
	})

	t.Run("TLS", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Rqlite-Version", "v10.9.0")
		}))
		defer srv.Close()
		loc := "rqlite://" + strings.TrimPrefix(srv.URL, "https://") + "?tls=true"
		_, err := fetchServerVersion(t.Context(), &source.Source{
			Location: location.Parse(drivertype.Rqlite, loc),
		})
		require.Error(t, err)
		got, err := fetchServerVersion(t.Context(), &source.Source{
			Location: location.Parse(drivertype.Rqlite, loc+"&insecure=true"),
		})
		require.NoError(t, err)
		require.Equal(t, "v10.9.0", got)
	})

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := fetchServerVersion(ctx, &source.Source{Location: location.Parse(drivertype.Rqlite, "rqlite://localhost")})
		require.ErrorIs(t, err, context.Canceled)
	})
}

// TestOverviewVersionProbe distinguishes a canceled inspection from an
// unavailable version endpoint. Only the former should fail the overview.
func TestOverviewVersionProbe(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errz.New("stop inspection")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel(cause)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	src := &source.Source{Location: location.Parse(drivertype.Rqlite, "rqlite://"+strings.TrimPrefix(srv.URL, "http://"))}
	md, err := getSourceMetadata(ctx, src, db, true, driver.MetadataOpts{})
	srv.Close()
	require.ErrorIs(t, err, cause)
	require.Nil(t, md)

	md, err = getSourceMetadata(t.Context(), src, db, true, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Empty(t, md.DBVersion)
	require.NotNil(t, md.DBDialect)
	require.NotEmpty(t, md.DBDialect.Version)
}

func TestSetSourceVersions(t *testing.T) {
	var md metadata.Source
	setSourceVersions(t.Context(), &md, "10.9.0", "3.54.1")
	require.Equal(t, "rqlite 10.9.0", md.DBProduct)
	require.Equal(t, "10.9.0", md.DBVersion)
	require.Equal(t, "v10.9.0", md.DBSemver)
	require.Equal(t, &metadata.Dialect{Name: "SQLite", Version: "3.54.1", Semver: "v3.54.1"}, md.DBDialect)

	setSourceVersions(t.Context(), &md, "", "3.54.1")
	require.Equal(t, "rqlite", md.DBProduct)
	require.Empty(t, md.DBVersion)
	require.Empty(t, md.DBSemver)
	require.Equal(t, "v3.54.1", md.DBDialect.Semver)
}
