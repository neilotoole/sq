package parquet

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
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

// TestGripSourceMetadata_NonHTTPRemote verifies that SourceMetadata works
// for s3-style remote locations. files.Filesize treats such a location as a local
// file path and fails, so the grip must leave Size nil.
func TestGripSourceMetadata_NonHTTPRemote(t *testing.T) {
	const loc = "s3://bucket/dir/actor 100%.parquet?token=sekrit99"
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	reg := driver.NewRegistry(log)
	reg.AddProvider(drivertype.DuckDB, &duckdb.Provider{Log: log})
	drvr, err := reg.DriverFor(drivertype.DuckDB)
	require.NoError(t, err)

	memSrc := &source.Source{
		Handle:   "@remote_pq",
		Location: location.ParseLiteral(drivertype.DuckDB, duckdbMemory),
	}
	dbGrip, err := drvr.Open(ctx, memSrc, driver.ModeReadWrite)
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbGrip.Close() })

	g := &grip{
		log: log,
		src: &source.Source{
			Handle:   "@remote",
			Location: location.ParseLiteral(drivertype.Parquet, loc),
		},
		dbGrip: dbGrip,
	}

	md, err := g.SourceMetadata(ctx, true, driver.NoRowCounts)
	require.NoError(t, err)
	require.Equal(t, drivertype.Parquet, md.Driver)
	require.Equal(t, "@remote", md.Handle)
	require.Equal(t, loc, md.Location.Reveal())
	require.Equal(t, "actor 100%.parquet", md.Name)
	require.Equal(t, md.Name, md.FQName)
	require.Nil(t, md.Size)
}

func TestTrimExcerpt(t *testing.T) {
	require.NoError(t, trimExcerpt(nil))

	err := trimExcerpt(errors.New("HTTP Error: HTTP 404 Not Found\n\n" +
		"LINE 1: CREATE VIEW \"data\" AS SELECT * FROM read_parquet('https://alice:hunt...\n" +
		"                                            ^^^^^^^^^^"))
	require.EqualError(t, err, "HTTP Error: HTTP 404 Not Found")

	wantErr := errors.New("HTTP Error: timeout")
	require.ErrorIs(t, trimExcerpt(wantErr), wantErr)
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
		{loc: `s3://bucket/100%zz\b.parquet`, wantErr: `'\'`},
		{loc: "s3://bucket/100%zz?b.parquet"},
		{loc: "S3://bucket/a?b.parquet"},
		{loc: "HTTPS://example.com/a?b.parquet"},
		{loc: `s3://bucket/a.parquet?x=\`, wantErr: `'\'`},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			err := checkNoWildcard(&source.Source{
				Handle: "@p", Location: location.ParseLiteral(drivertype.Parquet, tc.loc),
			})
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr+" is a wildcard character")
		})
	}
}

func TestIsRemote(t *testing.T) {
	testCases := []struct {
		loc  string
		want bool
	}{
		{"/abs/path/to.parquet", false},
		{"./rel.parquet", false},
		{"http://example.com/x.parquet", true},
		{"https://example.com/x.parquet", true},
		{"https://example.com/x.parquet?X-Amz-Signature=abc", true},
		{"s3://bucket/k.parquet", true},
		{"S3://bucket/100%.parquet", true},
		{"HTTPS://example.com/x.parquet", true},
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
