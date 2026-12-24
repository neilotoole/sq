package bigquery

import (
	"net/url"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func TestParseLocation(t *testing.T) {
	got, err := parseLocation("bigquery://p/d?billing_project=b&credentials_file=%2Fa%20b%2Fk.json")
	require.NoError(t, err)
	require.Equal(t, locInfo{Project: "p", Dataset: "d", BillingProject: "b", CredentialsFile: "/a b/k.json"}, got)

	got, err = parseLocation("bigquery://p/d")
	require.NoError(t, err)
	require.Equal(t, locInfo{Project: "p", Dataset: "d", BillingProject: "p"}, got)

	for _, bad := range []string{
		"?location=hunter2",
		"?hunter2",
		"?credentials_file=",
		"?billing_project=",
		"?billing_project=a&billing_project=hunter2",
		"?credentials_file=%zzhunter2",
		"?credentials_file=a;hunter2",
	} {
		_, err = parseLocation("bigquery://p/d" + bad)
		require.Error(t, err, bad)
		require.NotContains(t, err.Error(), "hunter2", bad)
	}

	_, err = parseLocation("bigquery://user:hunter2@p/d")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "hunter2")
}

func TestValidateLocation(t *testing.T) {
	for _, loc := range []string{
		"bigquery://p/d",
		"bigquery://${env:PROJ}/${env:DS}?billing_project=${env:B}&credentials_file=${file:/a&b%zz}",
		"bigquery://${env:U}:my-proj/d",
		"bigquery://${env:U}:my-proj/d?credentials_file=/a@b/k.json",
	} {
		require.NoError(t, validateLocation(loc), loc)
	}

	for _, loc := range []string{
		"${env:BQ}",
		"bigquery://p",
		"bigquery://p-${env:BQ}",
		"bigquery://${env:BQ}",
		"bigquery://${env:BQ}?billing_project=b",
		"bigquery://${env:BQ/d",
		"bigquery://p/d?credentials_file=${env:BQ",
		"bigquery://${env:BQ",
		"bigquery://p/d?location=${env:LOC}",
	} {
		require.Error(t, validateLocation(loc), loc)
	}
}

func TestCanonicalLocation(t *testing.T) {
	// The directories are absolute on every OS. A "$" in one of them
	// mustn't become a placeholder in the location.
	home := filepath.Join(tu.TempDir(t), "home $me")
	cwd := filepath.Join(tu.TempDir(t), "work")
	abs := filepath.Join(tu.TempDir(t), "k.json")

	const base = "bigquery://p/d?billing_project=b&credentials_file="

	testCases := []struct {
		name, file, want string
	}{
		{name: "tilde", file: "~/k.json", want: filepath.Join(home, "k.json")},
		{name: "tilde_alone", file: "~", want: home},
		{name: "relative", file: "k.json", want: filepath.Join(cwd, "k.json")},
		{name: "escaped_dollar", file: "a$$b.json", want: filepath.Join(cwd, "a$b.json")},
		{name: "percent_encoded", file: "a%20b.json", want: filepath.Join(cwd, "a b.json")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := canonicalLocation(base+tc.file, home, cwd)
			require.NoError(t, err)
			require.NotContains(t, got, "$")

			info, err := parseLocation(got)
			require.NoError(t, err)
			require.Equal(t, tc.want, info.CredentialsFile)
			require.Equal(t, "b", info.BillingProject)

			again, err := canonicalLocation(got, home, cwd)
			require.NoError(t, err)
			require.Equal(t, got, again)
		})
	}

	for _, loc := range []string{
		base + url.QueryEscape(abs),
		base + "${env:BQ_CREDS}",
		base + "${env:DIR}/k.json",
		"bigquery://${file:/a?b}/d",
		"bigquery://p/d",
		"bigquery://${env:U}:my-proj/d",
		"bigquery://p/d?credentials_file=${file:/a&b}",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			got, err := canonicalLocation(loc, home, cwd)
			require.NoError(t, err)
			require.Equal(t, loc, got)
		})
	}

	// A reference elsewhere in the location doesn't stop the file's expansion.
	got, err := canonicalLocation("bigquery://${file:/a?b}/d?credentials_file=k.json&billing_project=b", home, cwd)
	require.NoError(t, err)
	require.Equal(t, "bigquery://${file:/a?b}/d?credentials_file="+
		encodeParam(filepath.Join(cwd, "k.json"))+"&billing_project=b", got)

	got, err = canonicalLocation("bigquery://${env:U}:my-proj/d?credentials_file=k.json", home, cwd)
	require.NoError(t, err)
	require.Equal(t, "bigquery://${env:U}:my-proj/d?credentials_file="+encodeParam(filepath.Join(cwd, "k.json")), got)

	_, err = canonicalLocation("bigquery://p?credentials_file=k.json", home, cwd)
	require.Error(t, err)
}
