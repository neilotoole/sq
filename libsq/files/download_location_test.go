package files_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TestFiles_NewReader_HTTPSecrets verifies that the server of a remote source
// gets the userinfo and the query of its location as they are, not masked.
func TestFiles_NewReader_HTTPSecrets(t *testing.T) {
	const body = "a,b\n1,2\n"
	type request struct {
		user, password, query string
	}
	requests := make(chan request, 10)
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		requests <- request{user: user, password: password, query: r.URL.RawQuery}
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srvr.Close)

	ctx, fs := newTestFiles(t)
	t.Cleanup(func() { assert.NoError(t, fs.Close()) })

	src := &source.Source{
		Handle: "@remote",
		Type:   drivertype.CSV,
		Location: location.Parse(drivertype.CSV, "http://alice:s3cret@"+strings.TrimPrefix(srvr.URL, "http://")+
			"/data.csv?token=t0ken&page=2"),
	}

	r, err := fs.NewReader(ctx, src, false)
	require.NoError(t, err)
	got, err := readAllAndClose(t, r)
	require.NoError(t, err)
	require.Equal(t, body, string(got))

	require.Equal(t, request{user: "alice", password: "s3cret", query: "token=t0ken&page=2"}, <-requests)
}
