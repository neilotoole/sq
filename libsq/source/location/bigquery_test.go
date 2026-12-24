package location_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func TestSplitBigQuery(t *testing.T) {
	testCases := []struct {
		in, project, dataset, query string
		wantErr                     bool
	}{
		{in: "bigquery://p/d", project: "p", dataset: "d"},
		{
			in: "bigquery://my-proj/d?billing_project=b", project: "my-proj", dataset: "d",
			query: "billing_project=b",
		},
		{in: "bigquery://example.com:my-proj/d", project: "example.com:my-proj", dataset: "d"},
		{
			in:      "bigquery://${env:PROJ}/${file:/dir/ds}?credentials_file=${file:/dir/k?.json}",
			project: "${env:PROJ}", dataset: "${file:/dir/ds}", query: "credentials_file=${file:/dir/k?.json}",
		},
		{
			in: "bigquery://${env:DOMAIN}:my-proj/d", project: "${env:DOMAIN}:my-proj", dataset: "d",
		},
		{in: "postgres://p/d", wantErr: true},
		{in: "bigquery://p", wantErr: true},
		{in: "bigquery://p/", wantErr: true},
		{in: "bigquery:///d", wantErr: true},
		{in: "bigquery://p/d/t", wantErr: true},
		{in: "bigquery://p/d#frag", wantErr: true},
		{in: "bigquery://user:pass@p/d", wantErr: true},
		{in: "bigquery://user@p/d", wantErr: true},
		{in: "bigquery://user:pass/d", wantErr: true},
		{in: "bigquery://example.com:/d", wantErr: true},
		{in: "bigquery://example.com:a:pass/d", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			project, dataset, query, err := location.SplitBigQuery(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "pass")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.project, project)
			require.Equal(t, tc.dataset, dataset)
			require.Equal(t, tc.query, query)
		})
	}
}

func TestBigQueryLocation(t *testing.T) {
	testCases := []struct {
		loc, project, short string
	}{
		{loc: "bigquery://p/d?credentials_file=/k.json", project: "p", short: "p/d"},
		{
			loc:     "bigquery://example.com:my-proj/d?credentials_file=/Users/a@b.com/k.json",
			project: "example.com:my-proj", short: "example.com:my-proj/d",
		},
		{
			loc:     "bigquery://${env:PROJ}/d?credentials_file=${env:CREDS}",
			project: "${env:PROJ}", short: "${env:PROJ}/d",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.True(t, location.IsSQL(tc.loc))
			require.Equal(t, location.Type(location.TypeSQL), location.TypeOf(tc.loc))

			fields, err := location.Parse(tc.loc)
			require.NoError(t, err)
			require.Equal(t, drivertype.BigQuery, fields.DriverType)
			require.Equal(t, "bigquery", fields.Scheme)
			require.Equal(t, tc.project, fields.Hostname)
			require.Equal(t, "d", fields.Name)
			require.Equal(t, tc.loc, fields.DSN)

			require.False(t, location.HasAmbiguousUserinfo(tc.loc))
			require.Equal(t, tc.short, location.Short(tc.loc))
			require.Equal(t, tc.short, location.ShortForDriver(tc.loc, drivertype.BigQuery, false))
			require.Equal(t, tc.loc, location.Redact(tc.loc))
			require.Equal(t, tc.loc, location.RedactLiteral(tc.loc))
			require.Equal(t, tc.loc, location.StripSecrets(tc.loc))

			handle, err := source.SuggestHandle(&source.Collection{}, drivertype.None, tc.loc)
			require.NoError(t, err)
			require.Equal(t, "@d", handle)
		})
	}
}

// TestBigQueryLocation_Invalid verifies that a location that isn't a
// BigQuery location, such as one with userinfo, doesn't leak a secret.
func TestBigQueryLocation_Invalid(t *testing.T) {
	const secret = "hunter2"

	for _, loc := range []string{
		"bigquery://user:" + secret + "@p/d",
		"bigquery://user:" + secret + "@example.com:my-proj/d?credentials_file=/Users/a@b.com/k.json",
		"bigquery://user:" + secret + "/tail@p/d",
		"bigquery://user:12/" + secret + "@p/d",
		"bigquery://p?token=" + secret,
		"bigquery://p/d?token=" + secret,
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			require.NotContains(t, location.Redact(loc), secret)
			require.NotContains(t, location.Short(loc), secret)
			if _, err := location.Parse(loc); err != nil {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}
