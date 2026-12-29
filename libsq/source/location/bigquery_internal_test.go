package location

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestDisplayBigQuery(t *testing.T) {
	const masked = "bigquery://xxxxx"
	or := func(s, same string) string {
		if s == "=" {
			return same
		}
		return s
	}

	for _, tc := range []struct {
		loc, display, short, stripped string
		ambiguous                     bool
	}{
		{"bigquery://my-project/sakila", "=", "my-project/sakila", "=", false},
		{
			"bigquery://example.com:p/d?billing_project=b&credentials_file=/k/a@b.json",
			"=", "example.com:p/d", "=", false,
		},
		// The "@" in the path follows the colon of a Windows drive.
		{`bigquery://p/d?credentials_file=C:\Users\a@b.com\k.json`, "=", "p/d", "=", false},
		{"bigquery://p/d?credentials_file=C:/Users/a@b.com/k.json", "=", "p/d", "=", false},
		{"bigquery://p/d?credentials_file=c%3A%2Fa%40b%2Fk.json", "=", "p/d", "=", false},
		{
			"bigquery://p/d?credentials_file=alice:hunter2@h", "bigquery://p/d?credentials_file=xxxxx",
			"p/d", "bigquery://p/d?credentials_file=", false,
		},
		{
			"bigquery://p/d?billing_project=alice:hunter2", "bigquery://p/d?billing_project=xxxxx",
			"p/d", "bigquery://p/d?billing_project=", false,
		},
		{
			"bigquery://p/d?billing_project=alice%3Ahunter2", "bigquery://p/d?billing_project=xxxxx",
			"p/d", "bigquery://p/d?billing_project=", false,
		},
		{"bigquery://p/d?billing_project=example.com:p", "=", "p/d", "=", false},
		{"bigquery://p/d?billing_project=${env:DOMAIN}:p", "=", "p/d", "=", false},
		// A "=" in the path of a file isn't another field, unless it's after a "?".
		{"bigquery://p/d?credentials_file=/keys/env=prod/k.json", "=", "p/d", "=", false},
		{"bigquery://p/d?credentials_file=/keys/env%3Dprod/k.json", "=", "p/d", "=", false},
		{
			"bigquery://p/d?credentials_file=/k.json?token=hunter2", "bigquery://p/d?credentials_file=xxxxx",
			"p/d", "bigquery://p/d?credentials_file=", false,
		},
		// The credentials, not the path of their file.
		{
			`bigquery://p/d?credentials_file={"client_id":"x","client_secret":"hunter2","type":"a"}`,
			"bigquery://p/d?credentials_file=xxxxx", "p/d", "bigquery://p/d?credentials_file=", false,
		},
		{
			"bigquery://p/d?credentials_file=%7B%22client_secret%22%3A%22hunter2%22%7D",
			"bigquery://p/d?credentials_file=xxxxx", "p/d", "bigquery://p/d?credentials_file=", false,
		},
		{
			`bigquery://p/d?credentials_file="hunter2"`, "bigquery://p/d?credentials_file=xxxxx",
			"p/d", "bigquery://p/d?credentials_file=", false,
		},
		{"bigquery://p/d?credentials%5Ffile=/k@b.json", "=", "p/d", "=", false},
		{
			"bigquery://p/d?token=hunter2&x", "bigquery://p/d?token=xxxxx&xxxxx", "p/d",
			"bigquery://p/d?token=&", false,
		},
		{"bigquery://p/d?x=1#2", "bigquery://p/d?x=xxxxx", "p/d", "bigquery://p/d?x=", false},
		{
			"bigquery://${env:P}/${env:D}?credentials_file=${env:F}",
			"=", "${env:P}/${env:D}", "=", false,
		},
		{"bigquery://${env:DOMAIN}:my-proj/d", "=", "${env:DOMAIN}:my-proj/d", "=", false},

		{"bigquery://alice:hunter2@h/d", masked, masked, "", true},
		{"bigquery://alice:hunter2/d", masked, masked, "", true},
		{"bigquery://user.name:hunter2/d?x@h", masked, masked, "", true},
		{"bigquery://p/d?billing_project=a%40b", masked, masked, "", true},
		{"bigquery://p/d?credentials_file@h", masked, masked, "", true},
		{"bigquery://p", masked, masked, "", true},
		{"bigquery://p/d#x", masked, masked, "", true},
		{"bigquery://p/d/e", masked, masked, "", true},
		{"bigquery://p=1/d", masked, masked, "", true},
		{"bigquery://p/alice:hunter2", masked, masked, "", true},
		{"bigquery://p/${env:D}:hunter2", masked, masked, "", true},
		{"BigQuery://p/d", "BigQuery://xxxxx", "BigQuery://xxxxx", "", true},
	} {
		t.Run(tc.loc, func(t *testing.T) {
			types := []drivertype.Type{drivertype.BigQuery}
			if hasScheme(tc.loc, "bigquery", false) {
				types = append(types, drivertype.None) // The scheme gives the type.
			}
			display := or(tc.display, tc.loc)
			for _, typ := range types {
				loc := Parse(typ, tc.loc)
				require.Equal(t, display, loc.Display())
				require.Equal(t, display, loc.String())
				require.Equal(t, or(tc.short, display), loc.Short())
				require.Equal(t, or(tc.stripped, display), loc.Stripped())
				require.Equal(t, tc.ambiguous, loc.Ambiguous())
			}
		})
	}
}

func TestParseBigQuery_Err(t *testing.T) {
	for _, tc := range []struct{ loc, want string }{
		{"postgres://p/d", "doesn't start with 'bigquery://'"},
		{"bigquery:/p/d", "doesn't start with 'bigquery://'"},
		{"bigquery://p", "no dataset at byte 13"},
		{"bigquery://p/", "no dataset at byte 14"},
		{"bigquery://p?x=/d", "no dataset at byte 13"},
		{"bigquery:///d", "no project at byte 12"},
		{"bigquery://alice:hunter2/d", "invalid project at byte 12"},
		{"bigquery://u@p/d", "invalid project at byte 12"},
		{"bigquery://p#x/d", "invalid project at byte 12"},
		{"bigquery://p/d/e", "invalid dataset at byte 14"},
		{"bigquery://p/d#x", "invalid dataset at byte 14"},
		{"bigquery://p/d e", "invalid dataset at byte 14"},
		// These parse.
		{"bigquery://p/d", ""},
		{"bigquery://p/d?x=#&y", ""},
		{"bigquery://example.com:p/d?x@h", ""},
		{"bigquery://${env:P}:p/${env:D}", ""},
		{"bigquery://${file:/a?b}/${file:/c/d}?credentials_file=${file:/e}", ""},
	} {
		p, ok := locData{typ: drivertype.BigQuery, text: tc.loc}.parse()
		require.True(t, ok)
		got := ""
		if p.err != nil {
			got = p.err.reason()
		}
		require.Equal(t, tc.want, got, tc.loc)
		require.True(t, p.isURL(), tc.loc)
		if p.err == nil {
			require.NoError(t, checkSpans(p), tc.loc)
		}
	}
}

func TestParseBigQuery_Parts(t *testing.T) {
	const text = "bigquery://${env:P}/d?billing_project=b&x&credentials_file=a%20b;c"
	p, ok := locData{typ: drivertype.BigQuery, text: text}.parse()
	require.True(t, ok)
	require.Nil(t, p.err)
	require.Equal(t, "${env:P}", text[p.authority.start:p.authority.end])

	var got []string
	for _, pt := range p.parts {
		got = append(got, pt.key+"|"+text[pt.start:pt.end])
	}
	// The library drops a param that has a ";", name and all.
	require.Equal(t, []string{
		"|${env:P}", "|d", "billing_project|b", "|x", "|credentials_file=a%20b;c",
	}, got)

	for _, key := range []string{"billing_project", "credentials_file"} {
		require.Equal(t, ParamSafe, ClassifyParam(drivertype.BigQuery, key))
	}
}
