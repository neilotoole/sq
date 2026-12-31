package location_test

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

func TestLoc_Err(t *testing.T) {
	const prefix = "invalid postgres location: "

	for _, tc := range []struct {
		loc  string
		want string
	}{
		{"postgres://alice:hunter2/sakila", "invalid port at byte 18"},
		{"postgres://alice:%zz@h/d", "invalid percent-encoding at byte 18"},
		{"postgres://alice:a%00@h/d", "invalid percent-encoding at byte 19"},
		{"postgres://alice:a b@h/d", "space must be written as %20 at byte 19"},
		{"postgres://[]/d", "invalid IPv6 host at byte 12"},
		{"postgres://[::1]x/d", "invalid IPv6 host at byte 17"},
		{"postgres://h/d?hunter2", "param must have one '=' at byte 16"},
		{"postgres://h/d?a=b=c", "param must have one '=' at byte 16"},
		{"postgres://h/d?port=hunter2", "invalid port at byte 21"},
		{"postgres://h/d?port=65536", "invalid port at byte 21"},
		{"postgres://h/d?host=bad@host", "host has an '@' in it at byte 24"},
		{"postgres://h1 , h2/d", "space must be written as %20 at byte 14"},
		{"host=h hunter2", "keyword has no '=' at byte 8"},
		{"host=h password='hunter2", "quote isn't closed at byte 17"},
		{"postgres://alice:hunter\x002@h/d", "NUL isn't allowed at byte 24"},
		{"host=h password=hunter\x002", "NUL isn't allowed at byte 23"},
		{"postgres://h/${env:X", "malformed placeholder"},

		{"postgres://[::1/d", "invalid IPv6 host at byte 12"},
		{"postgres://h1,[::1]${env:X}/d", "invalid IPv6 host at byte 20"},
		{"postgres://%zz/d", "invalid percent-encoding at byte 12"},
		{"postgres://h1:1,h%2:2/d", "invalid percent-encoding at byte 18"},
		{"postgres://h:1%/d", "invalid percent-encoding at byte 15"},
		{"postgres://h1:1,h2:2 2/d", "space must be written as %20 at byte 21"},
		{"postgres://h/a b", "space must be written as %20 at byte 15"},
		{"postgres://h/d?a%=b", "invalid percent-encoding at byte 17"},
		{"postgres://h/d?a=b%", "invalid percent-encoding at byte 19"},
		{"postgres://h/d?a=b&&c=d", "param must have one '=' at byte 20"},
		{"postgres://h/d?${env:X}y", "param must have one '=' at byte 16"},
		{"postgres://h1:1,h2:0/d", "invalid port at byte 20"},
		{"postgres://h1,h2:+1/d", "invalid port at byte 18"},
		{"postgres://h:1%2Cx/d", "invalid port at byte 14"},
		{"postgres://h:5${env:P}/d", "invalid port at byte 14"},
		{"postgres://alice:${env:A}${env:B}/d", "invalid port at byte 18"},
		{"postgres://h:1/d?port=1&port=x", "invalid port at byte 30"},
		{"postgres://u:p@h/d?host=a%40b,c@d", "host has an '@' in it at byte 32"},
		{"host=h =hunter2", "'=' has no keyword at byte 8"},
		{"host=h ${env:K} =hunter2", "'=' has no keyword at byte 17"},
		{"host=h user name=hunter2", "keyword has no '=' at byte 8"},
		{`password='hunter2\'`, "quote isn't closed at byte 10"},

		// The driver rejects these, unless sq changes them first.
		{"postgres://alice:a@b@h/d", ""},
		{"postgres://u:p@a@b,c%40d/d", ""},
		{"postgres://u:p@a%40b/d", ""},

		{"postgres://u:a@b@old:1/d?host=h", ""},
		{"postgres://alice:x/d?port=5432", ""},
		{"postgres://u:p@a@b,c/d", ""},
		{"postgres://alice:p@%2Fvar%2Fa%40b/d", ""},
		{"postgres://u:p@C%3A%5Ctmp%40sock/d", ""},
		{"postgres://h/d?port=x&port=1", ""},
		{"postgres://h:1%2C002,h2:${env:P}/d?port=1,,2%2C65535", ""},
		{"postgres://h/d?port=${env:P}", ""},
		{"", ""},
	} {
		err := location.Parse(drivertype.Pg, tc.loc).Err()
		if tc.want == "" {
			require.NoError(t, err, "%q", tc.loc)
			continue
		}
		require.EqualError(t, err, prefix+tc.want, "%q", tc.loc)
	}

	require.EqualError(t, location.Parse(drivertype.MySQL, "mysql://alice:hunter2/x").Err(),
		"invalid mysql location: invalid port at byte 15")
	require.EqualError(t, location.Parse(drivertype.None, "sqlserver://alice:hunter2/x").Err(),
		"invalid sqlserver location: invalid port at byte 19")
	require.EqualError(t, location.Parse(drivertype.MySQL, "alice:hun/ter2@tcp(h:3306)/d").Err(),
		"invalid mysql location: doesn't start with 'mysql://'")
	// The user can have typed a location in place of the driver's name.
	require.EqualError(t, location.Parse("mysql://alice:hunter2@h", "foo://h/d").Err(),
		"invalid location: unsupported scheme")
	require.EqualError(t, location.Parse(drivertype.Rqlite, "rqlite://alice:hunter2/x").Err(),
		"invalid rqlite location: invalid port at byte 16")
	require.NoError(t, location.Parse(drivertype.DuckDB, "duckdb://alice:hunter2/x").Err())
	require.NoError(t, location.Loc{}.Err())
	require.EqualError(t, location.Parse(drivertype.None, "postgresql://alice:hunter2/x").Err(),
		prefix+"invalid port at byte 20")

	// A template that doesn't parse can still resolve to text that does.
	require.EqualError(t, location.Parse(drivertype.Pg, "postgres://alice:hunter2${env:AT}/db").Err(),
		prefix+"invalid port at byte 18")
	require.NoError(t, location.ParseLiteral(drivertype.Pg, "postgres://alice:hunter2@h/db").Err())
}

// FuzzParsePostgres checks that sq accepts every location that pgx does, other
// than one in which each host has an "@" from a "host" param, and that both read it the same way.
func FuzzParsePostgres(f *testing.F) {
	addCorpus(f, drivertype.Pg)

	// What pgx uses if there's no user or host, and for an empty host in a list.
	defaults, err := pgconn.ParseConfig("")
	require.NoError(f, err)
	emptyHost, err := pgconn.ParseConfig("host=''")
	require.NoError(f, err)

	f.Fuzz(func(t *testing.T, text string) {
		cfg, err := pgconn.ParseConfig(text)
		if err != nil {
			return
		}

		loc := location.ParseLiteral(drivertype.Pg, text)
		if err = loc.Err(); err != nil {
			require.ErrorContains(t, err, "invalid postgres location: host has an '@' in it")
			for _, h := range append([]*pgconn.FallbackConfig{{Host: cfg.Host}}, cfg.Fallbacks...) {
				require.Contains(t, h.Host, "@")
			}
			return
		}

		require.NoError(t, location.CheckSpans(loc))
		settings := location.PostgresSettings(loc)
		user, ok := settings["user"]
		if !ok {
			user = defaults.User
		}
		require.Equal(t, user, cfg.User)
		require.Equal(t, settings["password"], cfg.Password)
		require.Equal(t, settings["database"], cfg.Database)

		type hostPort struct {
			host string
			port uint64
		}
		hostList, ok := settings["host"]
		if !ok {
			hostList = defaults.Host
		}
		ports := strings.Split(settings["port"], ",")
		var want []hostPort
		for i, host := range strings.Split(hostList, ",") {
			port := ports[0]
			if len(ports) > 1 {
				port = ports[i]
			}
			n, err := strconv.ParseUint(cmp.Or(port, "5432"), 10, 16)
			require.NoError(t, err)
			want = append(want, hostPort{cmp.Or(host, emptyHost.Host), n})
		}
		got := []hostPort{{cfg.Host, uint64(cfg.Port)}}
		for _, fallback := range cfg.Fallbacks {
			got = append(got, hostPort{fallback.Host, uint64(fallback.Port)})
		}
		// pgx can try each host twice, with and without TLS.
		require.Equal(t, slices.Compact(want), slices.Compact(got))
	})
}
