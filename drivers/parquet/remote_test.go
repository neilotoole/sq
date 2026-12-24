package parquet_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
)

// newRemoteParquetServer returns an httptest server that serves the sakila
// parquet actor fixture at every path. Requests under /presigned/ emulate an
// S3 presigned GET URL: SigV4 signs the HTTP method, so S3 rejects a HEAD
// against a URL that was presigned for GET with 403 Forbidden. A server that
// answers GET (and Range GET) but not HEAD is the behavior sq must tolerate.
func newRemoteParquetServer(t *testing.T) *httptest.Server {
	t.Helper()

	body, err := os.ReadFile(proj.Abs(sakila.PathParquetActor))
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/presigned/") {
			if r.URL.Query().Get("X-Amz-Signature") == "" || r.Method != http.MethodGet {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Content-Type", "binary/octet-stream")
		http.ServeContent(w, r, "actor.parquet", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestRemote_CLI exercises the full CLI path (add, ping, inspect, query) for
// parquet sources served over HTTP. Driver-level tests that call Open directly
// bypass sq add's ping and inspect's SourceMetadata, which is where remote
// sources previously failed.
//
// The server is local, but DuckDB reads it with its httpfs extension, which
// isn't statically linked: on a cold extension cache, DuckDB downloads it
// from its extension repository first. Like the DuckDB driver's
// TestExtensions_AutoloadOnDemand, these tests deliberately run under -short,
// and CI caches ~/.duckdb/extensions.
func TestRemote_CLI(t *testing.T) {
	srv := newRemoteParquetServer(t)

	testCases := []struct {
		name     string
		path     string
		wantName string
	}{
		{name: "plain", path: "/bucket/actor.parquet", wantName: "actor.parquet"},
		{
			name: "presigned",
			path: "/presigned/actor.parquet?X-Amz-Algorithm=AWS4-HMAC-SHA256" +
				"&X-Amz-Expires=3600&X-Amz-Signature=abc123",
			wantName: "actor.parquet",
		},
		{name: "no_ext", path: "/download?id=42", wantName: "download"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			loc := srv.URL + tc.path
			const handle = "@remote"

			tr := testrun.New(ctx, t, nil)
			require.NoError(t, tr.Exec("add", loc, "--handle", handle))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("ping", handle))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("inspect", "-j", "--overview", handle))
			md := tr.BindMap()
			require.Equal(t, drivertype.Parquet.String(), md["driver"])
			require.Equal(t, strings.Replace(loc, "Signature=abc123", "Signature=xxxxx", 1), md["location"],
				"a presigned URL's signature is masked")
			require.Equal(t, tc.wantName, md["name"])
			require.NotContains(t, md, "size", "size of a remote parquet file is not known")

			// The "data" view reports as a table, like other monotables.
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("inspect", "-j", handle))
			md = tr.BindMap()
			require.EqualValues(t, 1, md["table_count"])
			require.EqualValues(t, 0, md["view_count"])
			tbls, ok := md["tables"].([]any)
			require.True(t, ok)
			require.Len(t, tbls, 1)
			tbl, ok := tbls[0].(map[string]any)
			require.True(t, ok)
			require.Equal(t, "table", tbl["table_type"])
			require.Equal(t, "VIEW", tbl["table_type_db"])
			require.NotContains(t, tbl, "view_definition")

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "--no-header", handle+".data | count"))
			require.Equal(t, [][]string{{"200"}}, tr.BindCSV())
		})
	}
}

// TestRemote_CLI_AddObjectStore verifies that sq add infers the parquet driver
// and a handle for object-store URLs, without --driver or --handle. The
// post-add ping is skipped: it would need a reachable bucket.
func TestRemote_CLI_AddObjectStore(t *testing.T) {
	testCases := []struct {
		loc     string
		wantErr bool
	}{
		{loc: "s3://my-bucket/path/to/events.parquet"},
		{loc: "gs://my-bucket/events.pq"},
		{loc: "hf://datasets/org/ds/data/events.parquet"},
		{loc: "s3://my-bucket/path/to/events", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			ctx := context.Background()
			tr := testrun.New(ctx, t, nil)
			err := tr.Exec("add", "-j", "--skip-verify", tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			got := tr.BindMap()
			require.Equal(t, drivertype.Parquet.String(), got["driver"])
			require.Equal(t, tc.loc, got["location"])
			require.Equal(t, "@events", got["handle"])
		})
	}
}

// TestRemote_CLI_PingUnreachable verifies that ping reports a remote parquet
// location that can't be read. It checks for the server's 404 in the error,
// so that some other failure, such as DuckDB failing to download httpfs,
// can't pass for it.
func TestRemote_CLI_PingUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	ctx := context.Background()
	const handle = "@remote"
	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Exec("add", "--skip-verify", "--driver", drivertype.Parquet.String(),
		srv.URL+"/missing.parquet", "--handle", handle))

	tr = testrun.New(ctx, t, tr)
	err := tr.Exec("ping", handle)
	require.Error(t, err)
	require.Contains(t, err.Error()+tr.OutString(), "404")
}

// TestCLI_StdinName verifies that a parquet file piped to sq is buffered to a
// temp file with a .parquet extension, so inspect doesn't report a name that
// looks like a database file.
func TestCLI_StdinName(t *testing.T) {
	f, err := os.Open(proj.Abs(sakila.PathParquetActor))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	tr := testrun.New(context.Background(), t, nil)
	tr.Run.Stdin = f
	require.NoError(t, tr.Exec("inspect", "-j", "--overview"))
	md := tr.BindMap()
	name, _ := md["name"].(string)
	require.True(t, strings.HasPrefix(name, "stdin_"), "name: %s", name)
	require.True(t, strings.HasSuffix(name, ".parquet"), "name: %s", name)
}
