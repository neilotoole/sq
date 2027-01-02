package location

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestDisplayHTTP(t *testing.T) {
	for _, tc := range []struct{ loc, display, short string }{
		{"https://h/data/a.csv", "=", "a.csv"},
		{"HTTPS://h/a%20b.csv", "=", "a b.csv"},
		{
			"https://alice:hunter2@h:8443/a.csv?page=2&sig=x9#f1",
			"https://xxxxx:xxxxx@h:8443/a.csv?page=xxxxx&sig=xxxxx#xxxxx", "a.csv",
		},
		{"https://ghp_x9@h/a.csv", "https://xxxxx@h/a.csv", "a.csv"},
		{"https://${env:T}@h/a.csv?sig=${env:S}", "=", "a.csv"},
		{"https://alice:${env:PW}@h/a.csv", "https://xxxxx:${env:PW}@h/a.csv", "a.csv"},
		{"https://h/npm/pkg@1.2/a.csv", "=", "a.csv"},
		{"https://${env:HOST}/npm/pkg@1.2/a.csv", "=", "a.csv"},
		{"https://h/report;token=summary/a=b.csv", "=", "a=b.csv"},
		{"https://h/${file:/x/y}.csv", "=", "${file:/x/y}.csv"},
		{"https://h/api?$limit=5&f[a]=b", "https://h/api?$limit=xxxxx&f[a]=xxxxx", "api"},
		{"https://h/a.csv?hunter2&c2VjcmV0==&q=", "https://h/a.csv?xxxxx&xxxxx&xxxxx", "a.csv"},
		{"https://h/", "=", "h"},
		{"http://[::1]:8080", "=", "::1"},
	} {
		for _, typ := range []drivertype.Type{drivertype.CSV, drivertype.None} {
			want := tc.display
			if want == "=" {
				want = tc.loc
			}
			loc := Parse(typ, tc.loc)
			require.Equal(t, want, loc.Display(), tc.loc)
			require.Equal(t, tc.short, loc.Short(), tc.loc)
			require.NoError(t, loc.Err(), tc.loc)
			require.False(t, loc.Ambiguous(), tc.loc)
			require.True(t, loc.IsURL(), tc.loc)
		}
	}
}

// TestDisplayHTTP_Masked has locations that are masked in full.
func TestDisplayHTTP_Masked(t *testing.T) {
	for _, tc := range []struct{ loc, wantErr string }{
		{"https://alice:hunter2/a.csv", "invalid HTTP location: invalid port at byte 15"},
		{"https://alice:12/hunter2@h/a.csv", ""},
		{"https:///a.csv", "invalid HTTP location: no host at byte 9"},
	} {
		for _, typ := range []drivertype.Type{drivertype.CSV, drivertype.None} {
			loc := Parse(typ, tc.loc)
			require.Equal(t, "https://xxxxx", loc.Display(), tc.loc)
			require.Equal(t, "https://xxxxx", loc.String(), tc.loc)
			require.Equal(t, "https://xxxxx", loc.Short(), tc.loc)
			require.Empty(t, loc.Stripped(), tc.loc)
			require.True(t, loc.Ambiguous(), tc.loc)
			if tc.wantErr == "" {
				require.NoError(t, loc.Err(), tc.loc)
			} else {
				require.EqualError(t, loc.Err(), tc.wantErr, tc.loc)
			}
		}
	}
}

func TestLoc_String_HTTP(t *testing.T) {
	for loc, want := range map[string]string{
		"https://alice:hunter2@h:8443/a.csv?page=2#f1": "https://h:8443",
		"HTTPS://h/a.csv":                "https://h",
		"https://h:${env:PORT}/data.csv": "xxxxx", // net/url rejects it.
	} {
		require.Equal(t, want, Parse(drivertype.CSV, loc).String(), loc)
	}
}

func TestLoc_Stripped_HTTP(t *testing.T) {
	for _, tc := range []struct{ loc, want string }{
		{"https://alice:hunter2@h/a.csv?page=2&hunter2#f1", "https://h/a.csv?page=&"},
		{"https://ghp_x9@h/a.csv", "https://h/a.csv"},
		{"https://${env:U}:${env:PW}@h/a.csv", "https://${env:U}:${env:PW}@h/a.csv"},
		{"https://${env:U}:hunter2@h/a.csv", "https://${env:U}@h/a.csv"},
		{"https://alice:${env:PW}@h/a.csv", "https://h/a.csv"},
		{"https://h/npm/pkg@1.2/a.csv", "https://h/npm/pkg@1.2/a.csv"},
	} {
		require.Equal(t, tc.want, Parse(drivertype.CSV, tc.loc).Stripped(), tc.loc)
	}
}

func TestParseLiteralMasked_HTTPPath(t *testing.T) {
	const secret = "s3cr3t-path-token"
	tmpl := Parse(drivertype.CSV, "https://h/${env:TOKEN}/x.csv")
	vals := tmpl.URLPathRefValues([]string{secret})
	loc := ParseLiteralMasked(drivertype.CSV, "https://h/"+secret+"/x.csv", vals)
	require.Equal(t, "https://h/xxxxx/x.csv", loc.Display())
	require.NotContains(t, loc.String(), secret)
	require.Equal(t, "https://h/"+secret+"/x.csv", loc.Reveal())
	require.NoError(t, loc.Err())

	// A placeholder in the userinfo or query isn't a path value.
	other := Parse(drivertype.CSV, "https://${env:USER}@h/x.csv?token=${env:TOKEN}")
	require.Empty(t, other.URLPathRefValues([]string{"u", "t"}))
}
