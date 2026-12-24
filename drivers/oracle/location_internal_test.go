package oracle

import (
	"testing"

	"github.com/sijms/go-ora/v2/configurations"
	"github.com/stretchr/testify/require"
)

// TestDSNFromLocation verifies that the DSN sets go-ora's SERVER LOCATION
// option to UTC, unless the source's location already sets it. The DSN is
// checked by parsing it with go-ora. See: https://github.com/neilotoole/sq/issues/2253
func TestDSNFromLocation(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		loc  string
		want string // go-ora's SERVER LOCATION value
	}{
		{name: "no_params", loc: "oracle://sakila:pw@host:1521/SAKILA", want: "UTC"},
		{name: "empty_query", loc: "oracle://sakila:pw@host:1521/SAKILA?", want: "UTC"},
		{name: "other_param", loc: "oracle://sakila:pw@host:1521/SAKILA?PREFETCH_ROWS=7", want: "UTC"},
		{name: "trailing_ampersand", loc: "oracle://sakila:pw@host:1521/SAKILA?PREFETCH_ROWS=7&", want: "UTC"},
		{
			name: "user_zone",
			loc:  "oracle://sakila:pw@host:1521/SAKILA?SERVER%20LOCATION=America/New_York",
			want: "America/New_York",
		},
		{
			name: "user_zone_lowercase_key",
			loc:  "oracle://sakila:pw@host:1521/SAKILA?server+location=America/New_York",
			want: "America/New_York",
		},
		{
			// go-ora upper-cases the key, which maps the dotless i to I.
			name: "user_zone_dotless_i_key",
			loc:  "oracle://sakila:pw@host:1521/SAKILA?SERVER+LOCAT%C4%B1ON=America/New_York",
			want: "America/New_York",
		},
		// go-ora treats an empty value as unset, and asks the server.
		{name: "user_zone_empty", loc: "oracle://sakila:pw@host:1521/SAKILA?server+location=", want: "UTC"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// go-ora reads its options from a map, so a DSN that sets an option
			// twice would give a result that varies between parses.
			for range 20 {
				dsn, err := dsnFromLocation(tc.loc)
				require.NoError(t, err)
				cfg, err := configurations.ParseConfig(dsn)
				require.NoError(t, err)
				require.Equal(t, tc.want, cfg.Location)
			}
		})
	}
}

// TestDSNFromLocation_PreservesLocation verifies that the rest of the location
// reaches go-ora unchanged.
func TestDSNFromLocation_PreservesLocation(t *testing.T) {
	t.Parallel()

	const loc = "oracle://sakila:p%40ss%2FW%250rd+%26x@host:1522/SAKILA?PREFETCH_ROWS=7&TRACE+FILE=a%26b.log"
	want, err := configurations.ParseConfig(loc)
	require.NoError(t, err)
	want.Location = "UTC"

	dsn, err := dsnFromLocation(loc)
	require.NoError(t, err)
	got, err := configurations.ParseConfig(dsn)
	require.NoError(t, err)
	require.Equal(t, want, got)

	// A location that isn't a valid URL is returned as is. See doOpen.
	const badLoc = "oracle://sakila:p%zz@host:1521/SAKILA"
	dsn, err = dsnFromLocation(badLoc)
	require.NoError(t, err)
	require.Equal(t, badLoc, dsn)
}

// TestDSNFromLocation_InvalidZone verifies that a SERVER LOCATION value that
// isn't a time zone name is an error. go-ora ignores such a value, and uses the
// server's UTC offset. See: https://github.com/neilotoole/sq/issues/2279
func TestDSNFromLocation_InvalidZone(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		query   string
		wantErr string
	}{
		{name: "misspelled", query: "SERVER%20LOCATION=America/New_Yrok", wantErr: "unknown time zone America/New_Yrok"},
		{name: "offset", query: "SERVER%20LOCATION=-05:00", wantErr: "unknown time zone -05:00"},
		{name: "lowercase_key", query: "server+location=Nowhere", wantErr: "unknown time zone Nowhere"},
		{name: "second_key", query: "SERVER+LOCATION=UTC&server+location=Nowhere", wantErr: "unknown time zone Nowhere"},
		{name: "relative_path", query: "SERVER+LOCATION=../UTC", wantErr: "invalid location name"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Query params are read from a map, so repeat to vary their order.
			for range 20 {
				_, err := dsnFromLocation("oracle://sakila:p_ssW0rd@host:1521/SAKILA?" + tc.query)
				require.ErrorContains(t, err, "SERVER LOCATION")
				require.ErrorContains(t, err, tc.wantErr)
				require.NotContains(t, err.Error(), "p_ssW0rd")
			}
		})
	}
}
