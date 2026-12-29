package location

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// displayPostgresTests holds what's shown of each location, as a template. For
// display, "=" means the location. For short and stripped, it means the same as
// display.
var displayPostgresTests = []struct {
	loc, display, short, stripped string
	ambiguous                     bool
}{
	{
		"postgres://alice:hunter2@h:5432/sakila",
		"postgres://alice:xxxxx@h:5432/sakila", "alice@h:5432/sakila", "postgres://alice@h:5432/sakila", false,
	},
	{
		"postgresql://alice:p?s#s@h1,h2:1/d",
		"postgresql://alice:xxxxx@h1,h2:1/d", "alice@h1,h2:1/d", "postgresql://alice@h1,h2:1/d", false,
	},
	{
		"postgres://alice:@h/d",
		"postgres://alice:xxxxx@h/d", "alice@h/d", "postgres://alice@h/d", false,
	},
	{
		"postgres://alice:${env:PW}@h/d",
		"postgres://alice:${env:PW}@h/d", "alice@h/d", "postgres://alice:${env:PW}@h/d", false,
	},
	{
		"postgres://${env:U}hunter2@h/d",
		"postgres://${env:U}xxxxx@h/d", "${env:U}xxxxx@h/d", "postgres://${env:U}@h/d", false,
	},
	{"postgres://a%20b@h/d%2Fe", "=", "a%20b@h/d%2Fe", "=", false},
	{
		"postgres://alice:p@%2Fvar%2Fa%40b/d",
		"postgres://alice:xxxxx@%2Fvar%2Fa%40b/d", "alice@%2Fvar%2Fa%40b/d",
		"postgres://alice@%2Fvar%2Fa%40b/d", false,
	},
	{
		"postgres://pé:hunter2@h/é",
		"postgres://pé:xxxxx@h/é", "pé@h/é", "postgres://pé@h/é", false,
	},
	{
		"postgres://h/d?SSLMODE=disable&foo=hunter2",
		"postgres://h/d?SSLMODE=disable&foo=xxxxx", "h/d", "postgres://h/d?SSLMODE=disable&foo=", false,
	},
	{
		"postgres://h/d?foo=&bar=${env:X}&baz=a${env:X}",
		"postgres://h/d?foo=&bar=${env:X}&baz=xxxxx", "h/d", "postgres://h/d?foo=&bar=${env:X}&baz=", false,
	},

	// Any part of these can be the password.
	{"postgres://localhost?user=alice&password=p@ss", "postgres://xxxxx", "=", "", true},
	{"postgres://alice@h/sakila#password=hunter2", "postgres://xxxxx", "=", "", true},
	{"postgres://h/d?$$hunter2#user=", "postgres://xxxxx", "=", "", true},
	{"postgres://alice:hunter2/sakila", "postgres://xxxxx", "=", "", true},
	{"postgres://alice:2024/Winter@db.example/sakila", "postgres://xxxxx", "=", "", true},
	{"postgres://alice${env:X}/Winter@h/d", "postgres://xxxxx", "=", "", true},
	{"postgres://alice/hunter2@db.corp:5432/sales", "postgres://xxxxx", "=", "", true},
	{"postgres://h/my@db", "postgres://xxxxx", "=", "", true},
	{"postgres://u:hunter2@tail9@h,h2/d", "postgres://xxxxx", "=", "", true},
	{"postgres://alice%3Ahunter2@h/d", "postgres://xxxxx", "=", "", true},
	{"postgres://alice%3ahunter2:@h/d", "postgres://xxxxx", "=", "", true},
	{"postgres://alice:p@%2Fab@localhost/d", "postgres://xxxxx", "=", "", true},
	{"postgres://localhost:5432?user=alice&password=hun@ter2", "postgres://xxxxx", "=", "", true},
	{"postgres://h1:1,h2:2?password=hun@ter2", "postgres://xxxxx", "=", "", true},
	{"postgres://[::1]?password=hun@ter2", "postgres://xxxxx", "=", "", true},
	{"postgres://h:5432#password=p@ss/d", "postgres://xxxxx", "=", "", true},
	{"postgres://h:5432#password=p@ss", "postgres://xxxxx", "=", "", true},
	{"postgres://alice:p#a=b@h/d", "postgres://xxxxx", "=", "", true},
	{"postgres://h:5432&password=#P@Q", "postgres://xxxxx", "=", "", true},
	{"postgres://h:5432&password=p@ss/d", "postgres://xxxxx", "=", "", true},
	{"postgres://h:5432;PASSWORD=p@ss/d", "postgres://xxxxx", "=", "", true},
	{
		"postgres://alice:p&a=b@h/d",
		"postgres://alice:xxxxx@h/d", "alice@h/d", "postgres://alice@h/d", false,
	},
	{"host=h hunter2", "xxxxx", "=", "", true},

	{"${env:DSN}", "=", "=", "=", false},
	{"${env:BASE}/hunter2", "${env:BASE}xxxxx", "=", "", true},

	{
		"host=h user=alice password='a b' foo=x",
		"host=h user=alice password=xxxxx foo=xxxxx", "=", "host=h user=alice password='' foo=''", false,
	},
	{"password='${env:PW}' host=h ${env:MORE}", "=", "=", "=", false},
	{"host=db;user=alice;password=hunter2", "host=xxxxx", "=", "host=''", true},
	{
		"port=hunter2 port=5432 host=h",
		"port=xxxxx port=5432 host=h", "=", "port='' port=5432 host=h", false,
	},
	{"password= user=alice host=h", "password= xxxxx host=h", "=", "password= '' host=h", false},

	// These aren't like "alice/hunter2@db": the "@" is encoded or in a param, or what's
	// before the "/" can't be a user.
	{"postgres://h/my%40db", "=", "h/my%40db", "=", false},
	{"postgres://h/d?user=a@b", "=", "h/d", "=", false},
	{"postgres://[::1]/my@db", "=", "[::1]/my@db", "=", false},
	{"postgres://%2Fvar%2Frun/my@db", "=", "%2Fvar%2Frun/my@db", "=", false},
	{"postgres:///a@b", "=", "/a@b", "=", false},

	// If the URL has a password, a ":" in its user is only part of the user's name. Without
	// the password, all of it is masked, so stripped is empty.
	{
		"postgres://IAM%3Aalice:tok@h/dev",
		"postgres://IAM%3Aalice:xxxxx@h/dev", "IAM%3Aalice@h/dev", "", false,
	},
	{
		"postgres://IAM%3Aalice:${env:PW}@h/d",
		"postgres://IAM%3Aalice:${env:PW}@h/d", "IAM%3Aalice@h/d", "postgres://IAM%3Aalice:${env:PW}@h/d", false,
	},

	// The value of a safe param has a login in it. pgx quotes the user, host and
	// database if it can't connect.
	{
		"postgres://h/d?dbname=postgres://u:hunter2@h/d",
		"postgres://h/d?dbname=xxxxx", "h/d", "postgres://h/d?dbname=", true,
	},
	{
		"postgres://alice:x@127.0.0.1:1/d?dbname=postgres://bob:hunter2@h/d",
		"postgres://alice:xxxxx@127.0.0.1:1/d?dbname=xxxxx", "alice@127.0.0.1:1/d",
		"postgres://alice@127.0.0.1:1/d?dbname=", true,
	},
	{
		"postgres://h/d?d%61tabase=u:hunter2@h",
		"postgres://h/d?d%61tabase=xxxxx", "h/d", "postgres://h/d?d%61tabase=", true,
	},
	{
		"postgres://h/d?host=u%3Ahunter2%40db",
		"postgres://h/d?host=xxxxx", "h/d", "postgres://h/d?host=", true,
	},
	{
		"postgres://h/d?user=bob%3Ahunter2%40h",
		"postgres://h/d?user=xxxxx", "h/d", "postgres://h/d?user=", true,
	},
	{"postgres://127.0.0.1:1/d?user=bob%3Ahunter2%40h", "postgres://xxxxx", "=", "", true},
	{
		"postgres://h/d?application_name=https://x",
		"postgres://h/d?application_name=xxxxx", "h/d", "postgres://h/d?application_name=", false,
	},
	{
		"postgres://h/d?password=u:hunter2@h",
		"postgres://h/d?password=xxxxx", "h/d", "postgres://h/d?password=", false,
	},
	{"postgres://h/d?application_name=sq@cli&user=a@b", "=", "h/d", "=", false},
	{"host=h dbname=postgres://u:hunter2@h/d", "host=h dbname=xxxxx", "=", "host=h dbname=''", true},
	{"host=u:hunter2@db user=a@b", "host=xxxxx user=a@b", "=", "host='' user=a@b", true},

	// The user or host has a password after it.
	{"user=alice:hunter2 host=h", "user=xxxxx host=h", "=", "user='' host=h", true},
	{"host=u:hunter2", "host=xxxxx", "=", "host=''", true},
	{"host=u:hun ter=2@h", "host=xxxxx ter=xxxxx", "=", "host='' ter=''", true},
	{"host=u:,hun ter=2@h", "host=xxxxx ter=xxxxx", "=", "host='' ter=''", true},
	{
		"postgres://h/d?user=alice:hunter2",
		"postgres://h/d?user=xxxxx", "h/d", "postgres://h/d?user=", true,
	},
	{
		"postgres://h/d?host=db,u%3Ahunter2",
		"postgres://h/d?host=xxxxx", "h/d", "postgres://h/d?host=", true,
	},

	// Other fields in a value of a keyword string.
	{"host=h user=a;password=hunter2", "host=h user=xxxxx", "=", "host=h user=''", true},
	{"host=h dbname=d;password=hunter2", "host=h dbname=xxxxx", "=", "host=h dbname=''", true},
	{
		"host=h statement_timeout=5;password=hunter2",
		"host=h statement_timeout=xxxxx", "=", "host=h statement_timeout=''", true,
	},
	{"host=h options='-c search_path=x'", "host=h options=xxxxx", "=", "host=h options=''", false},
	{"host=h sslpassword=YWJj=", "host=h sslpassword=xxxxx", "=", "host=h sslpassword=''", false},
	{"host=h foo=u:hunter2@h", "host=h foo=xxxxx", "=", "host=h foo=''", false},
	{
		"host=h application_name=https://x",
		"host=h application_name=xxxxx", "=", "host=h application_name=''", false,
	},

	// The same in a URL, where the "=" has to be encoded.
	{
		"postgres://h/d?user=bob;password%3Dhunter2",
		"postgres://h/d?user=xxxxx", "h/d", "postgres://h/d?user=", true,
	},
	{
		"postgres://h/d?host=h2;password%3dhunter2",
		"postgres://h/d?host=xxxxx", "h/d", "postgres://h/d?host=", true,
	},
	{
		"postgres://h/d?dbname=d2;password%3Dhunter2",
		"postgres://h/d?dbname=xxxxx", "h/d", "postgres://h/d?dbname=", true,
	},
	{
		"postgres://h/d?database=d2;password%3Dhunter2",
		"postgres://h/d?database=xxxxx", "h/d", "postgres://h/d?database=", true,
	},
	// pgx doesn't quote the value of any other param.
	{
		"postgres://h/d?application_name=a%3Db",
		"postgres://h/d?application_name=xxxxx", "h/d", "postgres://h/d?application_name=", false,
	},
	{
		"postgres://h/d?statement_timeout=5;password%3Dhunter2",
		"postgres://h/d?statement_timeout=xxxxx", "h/d", "postgres://h/d?statement_timeout=", false,
	},
	{
		"postgres://h/d?port=5;password%3Dhunter2&port=1",
		"postgres://h/d?port=xxxxx&port=1", "h/d", "postgres://h/d?port=&port=1", false,
	},
	{
		"postgres://h/d?options=-c%20work_mem%3D64MB&sslpassword=YWJj%3D",
		"postgres://h/d?options=xxxxx&sslpassword=xxxxx", "h/d", "postgres://h/d?options=&sslpassword=", false,
	},
	{"postgres://a%3Db@h%3Dc/d%3De", "=", "a%3Db@h%3Dc/d%3De", "=", false},
	{"host=h user=a%3Db application_name=c%3Dd", "=", "=", "=", false},

	// Without the "/", pgx reads another user.
	{
		"postgres://h?password=/hunter2&user=a@b",
		"postgres://h?password=xxxxx&user=a@b", "h", "", false,
	},
}

func TestDisplayPostgres(t *testing.T) {
	or := func(s, same string) string {
		if s == "=" {
			return same
		}
		return s
	}

	for _, tc := range displayPostgresTests {
		t.Run(tc.loc, func(t *testing.T) {
			display := or(tc.display, tc.loc)
			loc := Parse(drivertype.Pg, tc.loc)
			require.Equal(t, display, loc.Display())
			require.Equal(t, display, loc.String())
			require.Equal(t, or(tc.short, display), loc.Short())
			require.Equal(t, or(tc.stripped, display), loc.Stripped())
			require.Equal(t, tc.ambiguous, loc.Ambiguous())
			require.Equal(t, loc.Stripped(), loc.WithText(loc.Stripped()).Stripped(), "stripped twice")
		})
	}
}

// TestDisplayPostgres_Rules checks what TestDisplayPostgres doesn't of the rules
// for masking.
func TestDisplayPostgres_Rules(t *testing.T) {
	const masked = "postgres://xxxxx"
	for _, tc := range []struct{ loc, want string }{
		// Part of a param can be in the user, password, host or database.
		{"postgres://localhost&password=hun@ter2/d", masked},
		{"postgres://localhost?hunter2@h/d", masked},
		{"postgres://alice:x@password=hunter2/d", masked},
		{"postgres://alice:p=a?ss@h/d", "postgres://alice:xxxxx@h/d"},
		{"postgres://alice:p=a#ss@h/d", "postgres://alice:xxxxx@h/d"},
		{"postgres://alice:p&a=b;c=d@h/d", "postgres://alice:xxxxx@h/d"},
		{"postgres://alice:my&password@h/d", "postgres://alice:xxxxx@h/d"},

		// A login that's the user, host or database.
		{"postgres://u%3Ahunter2%40db@h/d", masked},
		{"postgres://%2Fu%3Ahunter2%40db/d", masked},
		{"postgres://h/postgres://u:hunter2@h/d", masked},
		{"postgres://h/u%3A%2F%2Fhunter2", masked},
		{"postgres://alice%3Ahunter2: @h/d", masked}, // pgx drops the space, so the password is empty.
		{"postgres://alice%3A@h/d", masked},
		{"postgres://${env:U}%3Ahunter2@h/d", masked},
		{"postgres://alice%3Ahunter2@h/d?password=x", masked},
		{"postgres://alice%3Ahunter2:%20@h/d", "postgres://alice%3Ahunter2:xxxxx@h/d"},
		{"postgres://h%3A5432/a%3Ab", "postgres://h%3A5432/a%3Ab"},

		// What looks like a host and port can be the user and part of the password.
		{"postgres://alice:2024/Winter%40db.example/sakila", masked},
		{"postgres://alice:2024,%2Fhunter2%40db/d", masked},
		{"postgres://alice:p@h/hunter2@db/d", masked},
		{"postgres://alice:p@h/hunter2%40db/d", masked},
		{"postgres://alice:p@[::1]/d@e", "postgres://alice:xxxxx@[::1]/d@e"},
		{"postgres://h:5432/d?user=a@b", masked},
		{"postgres://${env:H}/d?user=a@b", masked},
		{"postgres://[alice]:2024/Winter@db/d", masked},
		{"postgres://[::1],alice:2024/Winter@db/d", masked},
		{"postgres://alice,bob/hunter2@db/d", masked},
		{"postgres://%2Frun,alice/hunter2@db/d", masked},
		{"postgres://%2Frun:5432/hunter2@db/d", masked},
		{"postgres://%2Frun,C%3A%5Crun,%3A%3A1/d@e", "postgres://%2Frun,C%3A%5Crun,%3A%3A1/d@e"},
		{"postgres://alice@h/d@e", "postgres://alice@h/d@e"},
		{"postgres://%2Fvar%2Fa%40b:5432/d", "postgres://%2Fvar%2Fa%40b:5432/d"},
		{"postgres://h/d?user=a@b", "postgres://h/d?user=a@b"},
		{"postgres://${env:U}@h/d@e", "postgres://${env:U}@h/d@e"},
		{"postgres://alice:p@h:5432/d?user=a@b", "postgres://alice:xxxxx@h:5432/d?user=a@b"},
		{"postgres://[::1]:5432,[fe80::1%25en0]/d?user=a@b", "postgres://[::1]:5432,[fe80::1%25en0]/d?user=a@b"},

		// The name of a param.
		{"postgres://h/d?a%26hunter2=x", masked},
		{"postgres://h/d?hunter2é=x", masked},
		{`host=h hunter2;user=alice`, "xxxxx"},
		{
			"postgres://h/d?a_b.c-1=x&p${env:X}=x&ssl%6Dode=require&password=",
			"postgres://h/d?a_b.c-1=xxxxx&p${env:X}=xxxxx&ssl%6Dode=require&password=",
		},

		// The first placeholder in the user can supply the ":".
		{"postgres://alice${env:A}${env:B}@h/d", "postgres://alice${env:A}xxxxx@h/d"},
		{"postgres://alice${env:A}b:hunter2@h/d", "postgres://alice${env:A}b:xxxxx@h/d"},
		{"postgres://alice${env:A}@${env:H}b/d", "postgres://alice${env:A}@${env:H}b/d"},

		// Values.
		{"postgres://h/d?foo= ${env:X} &bar= &sslpassword=x", "postgres://h/d?foo= ${env:X} &bar= &sslpassword=xxxxx"},
		{"host=h foo='' bar=' ${env:X}' options='-c a.b=1'", "host=h foo='' bar=xxxxx options=xxxxx"},
		{"host=h application_name='a=b' user=${env:A}b", "host=h application_name=xxxxx user=${env:A}b"},
		{"host=h password= '' dbname=a%3Ab%40c", "host=h password= '' dbname=a%3Ab%40c"},
		{"host=h application_name=http://x krbspn=a@b:c", "host=h application_name=xxxxx krbspn=a@b:c"},

		// A port.
		{"postgres://h?port=1%2C2&port= 3 &port=${env:P}", "postgres://h?port=1%2C2&port= 3 &port=${env:P}"},
		{"postgres://h?port=${env:A}${env:B}&port=1${env:P}&port=1", "postgres://h?port=xxxxx&port=xxxxx&port=1"},
		{"host=h port='5432' port='' port='${env:P}' port=", "host=h port='5432' port='' port='${env:P}' port="},
		{"host=h port='hunter2' PORT=hunter2 port=1x", "host=h port=xxxxx PORT=xxxxx port=xxxxx"},
	} {
		require.Equal(t, tc.want, Parse(drivertype.Pg, tc.loc).Display(), tc.loc)
	}
}

// TestDisplayPostgres_Host checks which values of a host param or field are shown. A
// ":" can be before a port, or in an IPv6 address or the path of a socket.
// Otherwise, a password can follow it.
func TestDisplayPostgres_Host(t *testing.T) {
	for _, tc := range []struct {
		host  string
		shown bool
	}{
		{"db", true},
		{"db:5432", true},
		{"h1:5432,h2", true},
		{"${env:H}:5432", true},
		{"h:${env:PORT}", true},
		{"h:${env:A}${env:B}", true},
		{"::1", true},
		{"[::1]", true},
		{"[::1]:5432", true},
		{"[::1]:5432,[fe80::1%25en0]", true},
		{"[${env:H}]:5432", true},
		{"/var/run/a:b", true},
		{`C:\\run`, true},

		{"db:", false},
		{"[::1]:", false},
		{"u:,hunter2", false},
		{"u:hunter2", false},
		{"db:5432,u:hunter2", false},
		{"/var/run/a:b,u:hunter2", false},
		{"db:5432:hunter2", false},
		{"u:hunter2:5432", false},
		{"db:5432x", false},
		{"h:1${env:P}", false},
		{"${env:H}:hunter2", false},
		{"[::1]:hunter2", false},
		{"[::1]hunter2", false},
		{"[u:hunter2]", false},
	} {
		for _, format := range []string{"host=%s user=a", "host='%s'", "HOST=%s", "postgres://h/d?host=%s"} {
			text := fmt.Sprintf(format, tc.host)
			if strings.HasPrefix(format, "postgres://") {
				text = strings.ReplaceAll(text, `\\`, "%5C")
			} else {
				text = strings.ReplaceAll(text, "%25", "%")
			}
			loc := Parse(drivertype.Pg, text)
			require.Equal(t, tc.shown, loc.Display() == text, "%s: %s", text, loc.Display())
			// pgx doesn't read "HOST" as the host, so its errors don't quote it.
			require.Equal(t, !tc.shown && format != "HOST=%s", loc.Ambiguous(), text)
		}
	}

	for text, want := range map[string]string{
		// pgx drops the backslashes, so the first isn't a socket path, and the second has "://".
		`host=C:\hunter2`:       "host=xxxxx",
		`dbname=u:\/\/hunter2`:  "dbname=xxxxx",
		`host='h' user='a\:pw'`: "host='h' user=xxxxx",
		`user='a' host=h:1\`:    `user='a' host=h:1\`,
		"User=alice:hunter2":    "User=xxxxx",
	} {
		require.Equal(t, want, Parse(drivertype.Pg, text).Display())
	}
}

// TestDisplayPostgres_Short checks what TestDisplayPostgres doesn't of Loc.Short.
func TestDisplayPostgres_Short(t *testing.T) {
	for _, tc := range []struct{ loc, want string }{
		{"postgres://h1:1,h2", "h1:1,h2"},
		{"postgres://alice@h/", "alice@h/"},
		{"postgres://alice@${env:H}b/d", "alice@${env:H}b/d"},
		{"postgres://:hunter2@h/d", "h/d"},
		{"postgres://@h/d", "h/d"},
		{"postgres://", ""},
		{"postgres://alice@[::1]:5432?sslmode=disable", "alice@[::1]:5432"},
		{"postgres://${env:A}${env:B}:hunter2@${env:H}:${env:P}/${env:D}", "${env:A}${env:B}@${env:H}:${env:P}/${env:D}"},
	} {
		require.Equal(t, tc.want, Parse(drivertype.Pg, tc.loc).Short(), tc.loc)
	}
}

// TestDisplayPostgres_Stripped checks what TestDisplayPostgres doesn't of
// Loc.Stripped.
func TestDisplayPostgres_Stripped(t *testing.T) {
	for _, tc := range []struct{ loc, want string }{
		{"postgres://${env:A}${env:B}@h/d", "postgres://${env:A}${env:B}@h/d"},
		{"postgres://alice:${env:A}b@h/d", "postgres://alice@h/d"},
		{"postgres://:hunter2@h/d", "postgres://@h/d"},
		{"dbname='a'password='b'user=c", "dbname='a'password=''user=c"},
		{"${env:DSN} ", ""},
	} {
		require.Equal(t, tc.want, Parse(drivertype.Pg, tc.loc).Stripped(), tc.loc)
	}
}

func TestDisplayPostgres_InvalidUTF8(t *testing.T) {
	loc := Parse(drivertype.Pg, "postgres://alice:hunter2@h/\xff\xfe")
	require.Equal(t, "postgres://alice:xxxxx@h/\xff\xfe", loc.Display())
	require.Equal(t, "alice@h/\xff\xfe", loc.Short())
	require.Equal(t, "postgres://alice@h/\xff\xfe", loc.Stripped())
}

// TestDisplayPostgres_Literal checks that "${env:X}" in a resolved location isn't
// a placeholder.
func TestDisplayPostgres_Literal(t *testing.T) {
	loc := ParseLiteral(drivertype.Pg, "postgres://alice:x@h/d?foo=${env:X}")
	require.Equal(t, "postgres://alice:xxxxx@h/d?foo=xxxxx", loc.Display())
	require.Equal(t, "postgres://alice@h/d?foo=", loc.Stripped())
	// In a template, "${" would be a malformed placeholder.
	require.Equal(t, "postgres://alice@h/${", ParseLiteral(drivertype.Pg, "postgres://alice:x@h/${").Stripped())
}

// TestDisplayPostgres_NoType checks that the type comes from the scheme if it
// isn't known.
func TestDisplayPostgres_NoType(t *testing.T) {
	loc := Parse(drivertype.None, "postgres://alice:p?s@h/d")
	require.Equal(t, "postgres://alice:xxxxx@h/d", loc.Display())
	require.Equal(t, "alice@h/d", loc.Short())
	require.Equal(t, "postgres://alice@h/d", loc.Stripped())
	require.True(t, Parse(drivertype.None, "postgresql://alice:hunter2/d").Ambiguous())
}

// TestDisplayPostgres_Symbols checks that no part of a password is shown if it has
// symbols in it, other than a part that pgx reads as the name of a param.
func TestDisplayPostgres_Symbols(t *testing.T) {
	for _, position := range postgresPositions {
		if position.whole {
			checkSymbols(t, drivertype.Pg, position.format)
		}
	}
}

// checkSymbols checks that no part of a password in format, a location of driver typ, is
// shown, for each pair of symbols that the password can have in it. The name of a param is
// shown.
func checkSymbols(t *testing.T, typ drivertype.Type, format string) {
	t.Helper()
	symbols := []string{
		"", ":", "@", "/", "?", "&", "=", "#", "%", "%40", "%3A", "%2F", "%5C", ";", "'", " ", "$", "{", "}",
		",", `\`, "+", "[", "]", "://", `"`,
		// After the "@", what looks like the path of a socket.
		"@%2F", "@C%3A%5C",
	}
	_, afterPassword, _ := strings.Cut(format, "alice:%s")
	noHost := strings.Contains(format, "alice:%s") && !strings.Contains(afterPassword, "@")
	for _, x := range symbols {
		for _, y := range symbols {
			text := fmt.Sprintf(format, "Qaa"+x+"Qbb"+y+"Qcc")
			if noHost && strings.Contains(text, "@") {
				continue // An ordinary URL: what follows the "@" is the host.
			}
			loc := Parse(typ, text)
			for _, got := range []string{loc.Display(), loc.String(), loc.Short(), loc.Stripped()} {
				for _, piece := range []string{"Qaa", "Qbb", "Qcc"} {
					if strings.Contains(got, piece) && !isParamName(typ, text, piece) {
						t.Errorf("%s %q: %q is shown in %q", typ, text, piece, got)
					}
				}
			}
		}
	}
}

// isParamName returns true if piece is between a delimiter of params, or of the
// fields of a keyword string, and "=".
func isParamName(typ drivertype.Type, text, piece string) bool {
	switch p, _ := (locData{typ: typ, text: text}).parse(); {
	case p.isSQLServerKeywords():
		return strings.Contains(text, ";"+piece+"=")
	case Scheme(text) != "" || strings.HasPrefix(text, "//"):
		return strings.Contains(text, "&"+piece+"=")
	}
	return strings.Contains(text, " "+piece+"=") || strings.Contains(text, "'"+piece+"=")
}

func TestClassifyParam(t *testing.T) {
	require.Equal(t, ParamSafe, ClassifyParam(drivertype.Pg, "sslmode"))
	require.Equal(t, ParamSafe, ClassifyParam(drivertype.Pg, "SSLMode"))
	require.Equal(t, ParamSecret, ClassifyParam(drivertype.Pg, "password"))
	require.Equal(t, ParamSecret, ClassifyParam(drivertype.Pg, "SSLPASSWORD"))
	require.Equal(t, ParamUnlisted, ClassifyParam(drivertype.Pg, "options"))
	require.Equal(t, ParamUnlisted, ClassifyParam(drivertype.Pg, ""))
	require.Equal(t, ParamUnlisted, ClassifyParam(drivertype.MySQL, "sslmode"))
}
