package location

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestDisplay_ObjectStore(t *testing.T) {
	for _, tc := range []struct{ loc, display, short string }{
		{"s3://bucket/dir/a.parquet", "=", "a.parquet"},
		{"S3://bucket/a.parquet", "=", "a.parquet"},
		// The key isn't decoded, and a "%" in it doesn't have to start an escape.
		{"s3://bucket/a%20b.parquet", "=", "a%20b.parquet"},
		{"s3://bucket/100%.parquet", "=", "100%.parquet"},
		{"s3://bucket/a b.parquet", "=", "a b.parquet"},
		{"s3://bucket/year=2026/a@b.parquet", "=", "a@b.parquet"},
		{"s3://bucket", "=", "bucket"},
		{"s3://bucket/a.parquet?region=x1&token=se/kr%2Fit", "s3://bucket/a.parquet?region=xxxxx&token=xxxxx", "a.parquet"},
		{
			"s3://bucket/a.parquet?s3_secret_access_key=hunter2",
			"s3://bucket/a.parquet?s3_secret_access_key=xxxxx", "a.parquet",
		},
		{"s3://bucket/folder?marker/a.parquet", "s3://bucket/folder?xxxxx", "folder"},
		{"s3://alice:hunter2@bucket/a.parquet", "s3://xxxxx:xxxxx@bucket/a.parquet", "a.parquet"},
		{"s3://t0ken@bucket/a.parquet", "s3://xxxxx@bucket/a.parquet", "a.parquet"},
		{"abfss://container@account.dfs.core.windows.net/a.parquet", "=", "a.parquet"},
		{"abfss://alice:hunter2@account/a.parquet", "abfss://xxxxx:xxxxx@account/a.parquet", "a.parquet"},
	} {
		for _, typ := range []drivertype.Type{drivertype.Parquet, drivertype.None} {
			want := tc.display
			if want == "=" {
				want = tc.loc
			}
			loc := Parse(typ, tc.loc)
			require.NoError(t, loc.Err(), tc.loc)
			require.Equal(t, want, loc.Display(), tc.loc)
			require.Equal(t, tc.short, loc.Short(), tc.loc)
			require.False(t, loc.Ambiguous(), tc.loc)
		}
	}
}

func TestErr_Parquet(t *testing.T) {
	for _, tc := range []struct {
		typ       drivertype.Type
		loc, want string
	}{
		{drivertype.Parquet, "/data/a.parquet", ""},
		{drivertype.Parquet, "https://h/a.parquet", ""},
		{drivertype.Parquet, "s3:///a.parquet", "invalid parquet location: no host at byte 6"},
		{drivertype.Parquet, "file:///data/a.parquet", "invalid parquet location: unsupported scheme"},
		{drivertype.Parquet, "FILE:///data/a.parquet", "invalid parquet location: unsupported scheme"},
		{drivertype.CSV, "s3://bucket/a.csv", "invalid csv location: unsupported scheme"},
	} {
		err := Parse(tc.typ, tc.loc).Err()
		if tc.want == "" {
			require.NoError(t, err, tc.loc)
			continue
		}
		require.EqualError(t, err, tc.want, tc.loc)
	}
}

func TestIsObjectStore(t *testing.T) {
	for _, loc := range []string{"s3://b/k", "S3://b/k", `s3://b/a\b%.parquet`, "gs://b/k", "abfss://c@a/k"} {
		require.True(t, IsObjectStore(loc), loc)
	}
	for _, loc := range []string{"/data/s3/k", "s3:/b/k", "https://h/k", "s3x://b/k", "file:///k", ""} {
		require.False(t, IsObjectStore(loc), loc)
	}
}

func TestParseFields_ObjectStore(t *testing.T) {
	for loc, want := range map[string]Fields{
		"S3://bucket/dir/100%.parquet":    {Scheme: "s3", Hostname: "bucket", Name: "100%", Ext: ".parquet"},
		"s3://bucket/a%2Fb.parquet?x=/y":  {Scheme: "s3", Hostname: "bucket", Name: "a%2Fb", Ext: ".parquet"},
		"abfss://container@account/a.pq":  {Scheme: "abfss", Hostname: "account", Name: "a", Ext: ".pq"},
		"s3://bucket/no_ext#a/b.parquet":  {Scheme: "s3", Hostname: "bucket", Name: "no_ext"},
		"s3://al:pw@bucket/dir/x.parquet": {Scheme: "s3", Hostname: "bucket", Name: "x", Ext: ".parquet"},
	} {
		want.Loc = loc
		got, err := ParseFields(loc)
		require.NoError(t, err, loc)
		require.Equal(t, want, *got)
	}
	_, err := ParseFields("s3:///k.parquet")
	require.EqualError(t, err, "parse location: object store URL has no bucket")
}

// TestRegisterSecrets_ObjectStore checks that a secret is masked in an error from DuckDB, which has
// the URL of the request that failed. The key in it, with the location's params, is encoded.
func TestRegisterSecrets_ObjectStore(t *testing.T) {
	for loc, encoded := range map[string]string{
		"s3://bkt/a.parquet?token=abc/def+ghi":  "abc/def%2Bghi",
		"s3://bkt/a.parquet?token=se/kr%2Fit99": "se/kr%252Fit99",
	} {
		s := &secret.Scrubber{}
		ParseLiteral(drivertype.Parquet, loc).RegisterSecrets(s, nil)
		require.Equal(t, "HEAD to 'https://bkt.s3.amazonaws.com/a.parquet%3Ftoken%3Dxxxxx'",
			s.Scrub("HEAD to 'https://bkt.s3.amazonaws.com/a.parquet%3Ftoken%3D"+encoded+"'"), loc)
		require.Equal(t, "'s3://bkt/a.parquet?token=xxxxx'", s.Scrub("'"+loc+"'"))
	}
}
