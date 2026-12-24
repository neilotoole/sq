package parquet

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

func TestErrw(t *testing.T) {
	// errw(nil) returns nil; errz.Wrap propagates the nil-in/nil-out
	// contract, and we depend on it at call sites.
	require.Nil(t, errw(nil))

	wrapped := errw(errors.New("underlying"))
	require.Error(t, wrapped)
	require.Contains(t, wrapped.Error(), "parquet")
}

func TestParseLocation(t *testing.T) {
	testCases := []struct {
		name       string
		loc        string
		wantPath   string
		wantDsnQry string
		wantErr    bool
	}{
		{
			name:     "plain_local",
			loc:      "/abs/path/events.parquet",
			wantPath: "/abs/path/events.parquet",
		},
		{
			name:       "local_with_options",
			loc:        "/abs/path/events.parquet?threads=4&memory_limit=2GB",
			wantPath:   "/abs/path/events.parquet",
			wantDsnQry: "threads=4&memory_limit=2GB",
		},
		{
			name:     "https_url",
			loc:      "https://example.com/data.parquet",
			wantPath: "https://example.com/data.parquet",
		},
		{
			// For URLs, the query string belongs to the URL itself, not to sq.
			// Connection options on remote sources must come via env or config.
			name:     "https_query_belongs_to_url",
			loc:      "https://example.com/data.parquet?threads=2",
			wantPath: "https://example.com/data.parquet?threads=2",
		},
		{
			// Presigned S3 URLs carry signature/expiry as query parameters that
			// must reach read_parquet() intact; stripping them breaks auth.
			name:     "s3_presigned_url_preserved",
			loc:      "https://bucket.s3.amazonaws.com/k.parquet?X-Amz-Signature=abc&X-Amz-Expires=900",
			wantPath: "https://bucket.s3.amazonaws.com/k.parquet?X-Amz-Signature=abc&X-Amz-Expires=900",
		},
		{
			name:     "s3_scheme_url_preserved",
			loc:      "s3://bucket/k.parquet?region=us-east-1",
			wantPath: "s3://bucket/k.parquet?region=us-east-1",
		},
		{
			name:    "empty",
			loc:     "",
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path, dsn, err := parseLocation(tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantPath, path)
			require.Equal(t, tc.wantDsnQry, dsn)
		})
	}
}

// TestGripSourceMetadata_NonHTTPRemote verifies that SourceMetadata works
// for s3-style remote locations. location.Filename and files.Filesize treat
// such locations as local file paths and fail, so the grip must derive the
// name from the URL path and leave Size nil.
func TestGripSourceMetadata_NonHTTPRemote(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	reg := driver.NewRegistry(log)
	reg.AddProvider(drivertype.DuckDB, &duckdb.Provider{Log: log})
	drvr, err := reg.DriverFor(drivertype.DuckDB)
	require.NoError(t, err)

	memSrc := &source.Source{
		Type:     drivertype.DuckDB,
		Handle:   "@remote_pq",
		Location: "duckdb://:memory:",
	}
	dbGrip, err := drvr.Open(ctx, memSrc, driver.ModeReadWrite)
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbGrip.Close() })

	g := &grip{
		log: log,
		src: &source.Source{
			Type:     drivertype.Parquet,
			Handle:   "@remote",
			Location: "s3://bucket/dir/actor.parquet?region=us-east-1",
		},
		dbGrip: dbGrip,
	}

	md, err := g.SourceMetadata(ctx, true)
	require.NoError(t, err)
	require.Equal(t, drivertype.Parquet, md.Driver)
	require.Equal(t, "@remote", md.Handle)
	require.Equal(t, "s3://bucket/dir/actor.parquet?region=us-east-1", md.Location)
	// DuckDB treats the query string as part of the object key.
	require.Equal(t, "actor.parquet?region=us-east-1", md.Name)
	require.Equal(t, md.Name, md.FQName)
	require.Nil(t, md.Size)
}

func TestRemoteFileName(t *testing.T) {
	testCases := []struct {
		loc  string
		want string
	}{
		{"s3://bucket/k.parquet", "k.parquet"},
		{"s3://bucket/dir/sub/k.parquet", "k.parquet"},
		{"s3://bucket/dir/", "dir"},
		{"s3://bucket/dir/a b.parquet", "a b.parquet"},
		{"s3://alice:hunter2@bucket/a b#token=sekrit", "a b#token=xxxxx"},
		{"s3://bucket/a%2Fb.parquet", "a%2Fb.parquet"},
		{"s3://bucket/a?b.parquet", "a?b.parquet"},
		{"s3://bucket/a#b.parquet", "a#b.parquet"},
		{"s3://alice:hunter2@bucket/k.parquet?token=se/krit", "k.parquet?token=xxxxx"},
		{"gs://bucket/k.parquet", "k.parquet"},
		{"abfss://container@account/k.parquet", "k.parquet"},
		{"s3://bucket", "bucket"},
		{"https://alice:hunter2@example.com/?token=sekrit", "example.com"},
		{"https://alice:hunter2@example.com/dir/k.parquet?token=sekrit", "k.parquet"},
		{"https://alice:hunter2@example.com", "example.com"},
		{"https://example.com/dir/a%2Fb.parquet", "a/b.parquet"},
		{"https://example.com/dir/a%20b.parquet", "a b.parquet"},
		{"https://example.com/dir/k.parquet/", "k.parquet"},
	}
	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			require.Equal(t, tc.want, remoteFileName(tc.loc))
		})
	}
}

func TestScrubErr(t *testing.T) {
	const loc = "https://alice:hunter2@example.com/missing.parquet?token=sekrit&page=2"
	duckErr := errors.New("HTTP Error: HTTP HEAD error on '" + loc + "' (HTTP 404 Not Found)\n\n" +
		"LINE 1: CREATE VIEW \"data\" AS SELECT * FROM read_parquet('https://alice:hunt...\n" +
		"                                            ^^^^^^^^^^")

	got := scrubErr(duckErr, loc)
	require.Error(t, got)
	msg := got.Error()
	require.NotContains(t, msg, "hunter2")
	require.NotContains(t, msg, "hunt")
	require.NotContains(t, msg, "sekrit")
	require.NotContains(t, msg, "LINE 1")
	require.Contains(t, msg, "HTTP 404 Not Found")
	require.Contains(t, msg, "example.com/missing.parquet")
	require.Contains(t, msg, "page=2")

	// A presigned URL's signature is masked even where the message has only
	// part of the URL.
	got = scrubErr(errors.New("HTTP Error: bad request: X-Amz-Signature=abc123def456"),
		"https://example.com/x.parquet?X-Amz-Signature=abc123def456&page=2020")
	require.EqualError(t, got, "HTTP Error: bad request: X-Amz-Signature=xxxxx")

	// A local path's error is returned unchanged.
	localErr := errors.New("IO Error: No files found" + "\n\nLINE 1: x") // DuckDB's format.
	require.Same(t, localErr, scrubErr(localErr, "/data/x.parquet"))

	// So is a remote error with nothing to remove.
	plainErr := errors.New("HTTP Error: timeout")
	require.Same(t, plainErr, scrubErr(plainErr, "https://example.com/x.parquet"))

	require.NoError(t, scrubErr(nil, loc))
}

// TestParseLocation_LiteralPathWithQuestionMark verifies that a local file
// whose name legally contains '?' is not split into path + DSN options: if
// the literal path exists on disk, it wins.
func TestParseLocation_LiteralPathWithQuestionMark(t *testing.T) {
	// On Windows, '?' can't appear in a filename, so a location containing
	// one never names an existing file, and parseLocation always splits it.
	tu.SkipWindows(t, "'?' is not a legal filename character on Windows")
	dir := tu.TempDir(t)
	fpath := filepath.Join(dir, "data?.parquet")
	require.NoError(t, os.WriteFile(fpath, []byte("PAR1"), 0o600))

	gotPath, gotDSN, err := parseLocation(fpath)
	require.NoError(t, err)
	require.Equal(t, fpath, gotPath)
	require.Empty(t, gotDSN)

	// DuckDB would read '?' as a wildcard, so the source is then rejected,
	// with an error that names the character.
	err = checkNoWildcard(gotPath)
	require.ErrorContains(t, err, `'?' is a wildcard character`)
}

func TestCheckNoWildcard(t *testing.T) {
	testCases := []struct {
		loc     string
		wantErr string
	}{
		{loc: "/data/actor.parquet"},
		{loc: "actor.parquet"},
		{loc: `C:\data\actor.parquet`},
		{loc: "/data/a*b.parquet", wantErr: `'*'`},
		{loc: "/data/a?b.parquet", wantErr: `'?'`},
		{loc: "/data/a[1].parquet", wantErr: `'['`},
		{loc: "/data/**/x.parquet", wantErr: `'*'`},
		{loc: "s3://bucket/key.parquet"},
		{loc: "s3://bucket/key.parquet?X-Amz-Signature=abc"},
		{loc: "s3://bucket/*.parquet", wantErr: `'*'`},
		{loc: "gs://bucket/a[1].parquet", wantErr: `'['`},
		{loc: "s3://bucket/a?b.parquet"},
		{loc: "s3://bucket/a.parquet?x=*", wantErr: `'*'`},
		{loc: "s3://bucket/a.parquet?x=[1]", wantErr: `'['`},
		{loc: "s3://bucket/a.parquet#x*", wantErr: `'*'`},
		{loc: "s3://bucket"},
		{loc: "s3://al*ce:p*w@bucket/a.parquet"},
		{loc: "https://example.com/a.parquet?token=x"},
		{loc: "https://example.com/a[1].parquet"},
		{loc: "https://example.com/a?b.parquet"},
		{loc: "https://example.com/a%2A.parquet"},
		{loc: "https://example.com/a*.parquet", wantErr: `'*'`},
		{loc: "https://example.com/a.parquet?q=*", wantErr: `'*'`},
		{loc: "https://example.com/a.parquet#x*", wantErr: `'*'`},
		{loc: `https://example.com/a\b.parquet`},
		{loc: `s3://bucket/a\b.parquet`, wantErr: `'\'`},
		{loc: `s3://bucket/a.parquet?x=\`, wantErr: `'\'`},
		{loc: "file:///data/a.parquet"},
		{loc: "file:///data/a?b.parquet", wantErr: `'?'`},
		{loc: "file:///data/a*.parquet", wantErr: `'*'`},
		{loc: "file:///data/a[1].parquet", wantErr: `'['`},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			err := checkNoWildcard(tc.loc)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr+" is a wildcard character")
		})
	}
}

// TestCheckNoWildcard_RedactsLocation verifies that the error doesn't print
// credentials from the location.
func TestCheckNoWildcard_RedactsLocation(t *testing.T) {
	err := checkNoWildcard("https://alice:hunter2@example.com/a*.parquet?token=sekrit")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "hunter2")
	require.NotContains(t, err.Error(), "sekrit")
}

func TestEscapeSingleQuotes(t *testing.T) {
	require.Equal(t, `'abc'`, "'"+escapeSingleQuotes("abc")+"'")
	require.Equal(t, `'a''b'`, "'"+escapeSingleQuotes("a'b")+"'")
	require.Equal(t, `''''`, "'"+escapeSingleQuotes("'")+"'")
}

func TestIsRemote(t *testing.T) {
	testCases := []struct {
		loc  string
		want bool
	}{
		{"/abs/path/to.parquet", false},
		{"./rel.parquet", false},
		{"/abs/path/to.parquet?threads=4", false},
		{"http://example.com/x.parquet", true},
		{"https://example.com/x.parquet", true},
		{"https://example.com/x.parquet?X-Amz-Signature=abc", true},
		{"s3://bucket/k.parquet", true},
		{"gs://bucket/k.parquet", true},
		{"r2://bucket/k.parquet", true},
		{"azure://account/c/k.parquet", true},
		{"abfss://container@account/k.parquet", true},
	}
	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			require.Equal(t, tc.want, isRemote(tc.loc))
		})
	}
}

func TestUpdateSlidingWindow(t *testing.T) {
	t.Run("fills_then_slides_across_iterations", func(t *testing.T) {
		var window [4]byte
		have := 0

		updateSlidingWindow(&window, &have, []byte{1, 2})
		require.Equal(t, 2, have)
		require.Equal(t, []byte{1, 2, 0, 0}, window[:])

		updateSlidingWindow(&window, &have, []byte{3})
		require.Equal(t, 3, have)
		require.Equal(t, []byte{1, 2, 3, 0}, window[:])

		updateSlidingWindow(&window, &have, []byte{4, 5})
		require.Equal(t, 4, have)
		require.Equal(t, []byte{2, 3, 4, 5}, window[:])

		updateSlidingWindow(&window, &have, []byte{6})
		require.Equal(t, 4, have)
		require.Equal(t, []byte{3, 4, 5, 6}, window[:])
	})

	t.Run("chunk_at_least_window_overwrites", func(t *testing.T) {
		window := [4]byte{9, 9, 9, 9}
		have := 4
		updateSlidingWindow(&window, &have, []byte{1, 2, 3, 4, 5, 6})
		require.Equal(t, 4, have)
		require.Equal(t, []byte{3, 4, 5, 6}, window[:])
	})

	t.Run("empty_chunk_is_noop", func(t *testing.T) {
		window := [4]byte{1, 2, 3, 4}
		have := 4
		updateSlidingWindow(&window, &have, nil)
		require.Equal(t, 4, have)
		require.Equal(t, []byte{1, 2, 3, 4}, window[:])
	})
}
