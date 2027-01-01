package location_test

import (
	"cmp"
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
		{in: "bigquery://example.com%3Apass/d", wantErr: true},
		{in: "bigquery://p/d%2Fpass", wantErr: true},
		{in: "bigquery://my pass/d", wantErr: true},
		{in: "bigquery://p\x00/d", wantErr: true},
		{in: "bigquery://alice:pass\x00/d", wantErr: true},
		{in: "bigquery://p/d?credentials_file=pass\x00", wantErr: true},
		{in: "bigquery://p/pass\td", wantErr: true},
		{
			in: "bigquery://${file:/a %b}/${file:/c %d}", project: "${file:/a %b}", dataset: "${file:/c %d}",
		},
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
		redactLiteral       string // Same as loc if empty.
	}{
		{loc: "bigquery://p/d?credentials_file=/k.json", project: "p", short: "p/d"},
		{
			loc:     "bigquery://example.com:my-proj/d?credentials_file=/Users/a@b.com/k.json",
			project: "example.com:my-proj", short: "example.com:my-proj/d",
		},
		{
			loc:     "bigquery://p/d?credentials_file=/Users/a@b.com/k.json",
			project: "p", short: "p/d",
		},
		{
			loc:     "bigquery://p/d?credentials_file=${file:/a&b@c}",
			project: "p", short: "p/d",
			// In a resolved location, the '&' starts a param with no value.
			redactLiteral: "bigquery://p/d?credentials_file=${file:/a&xxxxx",
		},
		{
			loc:     "bigquery://${env:PROJ}/d?credentials_file=${env:CREDS}",
			project: "${env:PROJ}", short: "${env:PROJ}/d",
		},
		{
			loc:     "bigquery://${env:DOMAIN}:my-proj/d?credentials_file=/Users/a@b.com/k.json",
			project: "${env:DOMAIN}:my-proj", short: "${env:DOMAIN}:my-proj/d",
		},
		{
			loc:     "bigquery://example.com:my-proj/d?billing_project=b&credentials_file=/a%40b/k@.json",
			project: "example.com:my-proj", short: "example.com:my-proj/d",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.True(t, location.IsSQL(tc.loc))
			require.Equal(t, location.Kind(location.KindSQL), location.KindOf(tc.loc))

			fields, err := location.ParseFields(tc.loc)
			require.NoError(t, err)
			require.Equal(t, drivertype.BigQuery, fields.DriverType)
			require.Equal(t, "bigquery", fields.Scheme)
			require.Equal(t, tc.project, fields.Hostname)
			require.Equal(t, "d", fields.Name)
			require.Equal(t, tc.loc, fields.DSN)

			require.False(t, location.Parse(drivertype.None, tc.loc).Ambiguous())
			require.Equal(t, tc.short, location.Parse(drivertype.None, tc.loc).Short())
			require.Equal(t, tc.short, location.Parse(drivertype.BigQuery, tc.loc).Short())
			require.Equal(t, tc.loc, location.Parse(drivertype.None, tc.loc).Display())
			require.Equal(t, cmp.Or(tc.redactLiteral, tc.loc), location.ParseLiteral(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.loc, location.Parse(drivertype.None, tc.loc).Stripped())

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
			require.NotContains(t, location.Parse(drivertype.None, loc).Display(), secret)
			require.NotContains(t, location.Parse(drivertype.None, loc).Short(), secret)
			if _, err := location.ParseFields(loc); err != nil {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

// TestBigQueryLocation_PasswordLikeProject verifies that a malformed
// location whose "user:password" passes for a domain-scoped project is
// still treated as ambiguous userinfo, since an '@' in the query isn't in
// the value of credentials_file.
func TestBigQueryLocation_PasswordLikeProject(t *testing.T) {
	for _, loc := range []string{
		"bigquery://neil.o:hun/ter2?x@p/d",
		"bigquery://neil.o:hun/ter2?x%40p/d",
		"bigquery://neil.o:hun/ter2?a=b&x@p/d",
		"bigquery://neil.o:hun/ter2?@p/d",
		"bigquery://neil.o:${env:PW}/ter2?x@p/d",
		"bigquery://user:hun/ter2?x@p/d",
		"bigquery://neil.o:hun/ter2?x=@p/d",
		"bigquery://neil.o:hun/ter2?billing_project=a@b",
		"bigquery://neil.o:hun/ter2?billing_project=a%40b",
		"bigquery://neil.o:hun/ter2?Credentials_File=a@b",
		"bigquery://example.com:my-proj/ter2?billing_project=a@b",
		"bigquery://example.com:my-proj/ter2?credentials_file=/k@.json&x=@p",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			require.True(t, location.Parse(drivertype.None, loc).Ambiguous())
			require.Equal(t, "bigquery://xxxxx", location.Parse(drivertype.None, loc).Display())
			require.Equal(t, "bigquery://xxxxx", location.ParseLiteral(drivertype.None, loc).Display())
			require.Equal(t, "bigquery://xxxxx", location.Parse(drivertype.None, loc).Short())
			require.Equal(t, "bigquery://xxxxx", location.ParseLiteral(drivertype.None, loc).Short())

			handle, err := source.SuggestHandle(&source.Collection{}, drivertype.None, loc)
			if err == nil {
				require.NotContains(t, handle, "ter2")
			}
		})
	}
}
