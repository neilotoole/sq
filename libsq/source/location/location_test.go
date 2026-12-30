package location_test

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xo/dburl"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func TestIsSQL(t *testing.T) {
	testCases := []struct {
		loc  string
		want bool
	}{
		{loc: "/path/to/data.xlsx", want: false},
		{loc: "relative/path/to/data.xlsx", want: false},
		{loc: "./relative/path/to/data.xlsx", want: false},
		{loc: "../relative/path/to/data.xlsx", want: false},
		{loc: "https://path/to/data.xlsx", want: false},
		{loc: "http://path/to/data.xlsx", want: false},
		{loc: "sqlite3:///path/to/sqlite.db", want: true},
		{loc: "duckdb:///path/to/duck.duckdb", want: true},
		{loc: "sqlserver://sq:p_ssW0rd@localhost?database=sqtest", want: true},
		{loc: "postgres://sq:p_ssW0rd@localhost/sqtest?sslmode=disable", want: true},
		{loc: "mysql://sq:p_ssW0rd@tcp(localhost:3306)/sqtest", want: true},
		{loc: "clickhouse://sakila:p_ssW0rd@localhost:9000/sakila", want: true},
		{loc: "cassandra://sakila:p_ssW0rd@h1,h2:9042/sakila", want: true},
	}

	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			got := location.IsSQL(tc.loc)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestLoc_Filename(t *testing.T) {
	testCases := []struct {
		loc     string
		want    string
		wantErr bool
	}{
		{loc: "/path/to/data.xlsx", want: "data.xlsx"},
		{loc: "relative/path/data.csv", want: "data.csv"},
		{loc: "https://acme.com/path/data.json", want: "data.json"},
		{loc: "noext", want: "noext"},
		// SQL locations are not files.
		{loc: "postgres://sakila:p_ssW0rd@localhost/sakila", wantErr: true},
		{loc: "sqlite3:///path/to/sakila.db", wantErr: true},
		// Malformed scheme that fails ParseFields.
		{loc: "sqlite3:/path/to/sakila.db", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got, err := location.Parse(drivertype.None, tc.loc).Filename()
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestKindOf(t *testing.T) {
	testCases := []struct {
		loc  string
		want location.Kind
	}{
		{loc: "@stdin", want: location.KindStdin},
		{loc: "postgres://sakila:p_ssW0rd@localhost/sakila", want: location.KindSQL},
		{loc: "sqlite3:///path/to/sakila.db", want: location.KindSQL},
		{loc: "http://acme.com/data.csv", want: location.KindHTTP},
		{loc: "https://acme.com/data.csv", want: location.KindHTTP},
		{loc: "HTTP://acme.com/data.csv", want: location.KindHTTP},
		{loc: "hTtPs://acme.com/data.csv", want: location.KindHTTP},
		{loc: "http:data.csv", want: location.KindFile},
		{loc: "/path/to/data.xlsx", want: location.KindFile},
		{loc: "relative/data.csv", want: location.KindFile},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.want, location.KindOf(tc.loc))
		})
	}
}

func TestParse_HTTPInvalidPortOmitsCredentials(t *testing.T) {
	const sig = "SqRemoteCanary1816"
	const oversizedPort = "999999999999999999999999"
	loc := "hTtPs://example.test:" + oversizedPort + "/data.csv?sig=" + sig
	_, err := location.ParseFields(loc)
	require.ErrorIs(t, err, strconv.ErrRange)
	require.ErrorContains(t, err, "invalid HTTP port")
	require.NotContains(t, err.Error(), oversizedPort)
	require.NotContains(t, err.Error(), sig)
}

func TestKind_IsURL(t *testing.T) {
	require.True(t, location.Kind(location.KindHTTP).IsURL())
	require.True(t, location.Kind(location.KindSQL).IsURL())
	require.False(t, location.Kind(location.KindFile).IsURL())
	require.False(t, location.Kind(location.KindStdin).IsURL())
	require.False(t, location.Kind(location.KindUnknown).IsURL())
}

func TestWithPassword_InvalidLoc(t *testing.T) {
	// A non-file loc that url.ParseRequestURI rejects (relative-ish URI
	// with a space) must surface an error, not panic.
	_, err := location.WithPassword("postgres://alice@ho st/db", "pw")
	require.Error(t, err)
}

// TestWithPassword_InvalidLocNoLeak verifies that the error for a loc
// that url.ParseRequestURI rejects doesn't echo the loc's secrets.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestWithPassword_InvalidLocNoLeak(t *testing.T) {
	const secret = "S3CRET"
	locs := []string{
		"postgres://alice:" + secret + "@host:badport/db",
		"sqlserver://alice@host:badport?database=db&password=" + secret,
		// An invalid escape in the password: net/url's error quotes it.
		"postgres://alice:%X" + secret + "@db/sakila",
		// A "#" or "/" in the password defeats redaction.
		"postgres://alice:2024#" + secret + "@db/sakila",
		"postgres://alice:2024/" + secret + "@db/sakila",
		"postgres://alice@host#x/db?sslpassword=" + secret,
	}
	for _, loc := range locs {
		_, err := location.WithPassword(loc, "pw")
		require.Error(t, err)
		require.NotContains(t, err.Error(), secret)
		require.NotContains(t, fmt.Sprintf("%+v", err), secret)
		// net/url's error for an invalid escape quotes only "%X" and
		// the next character, not the whole password.
		require.NotContains(t, err.Error(), "%X")
		require.NotContains(t, fmt.Sprintf("%+v", err), "%X")
	}
}

func TestWithPassword(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		loc     string
		pw      string
		want    string
		wantErr bool
	}{
		{
			loc:  "/some/file",
			want: "/some/file",
		},
		{
			loc:  "postgres://sakila:p_ssW0rd@localhost/sakila",
			pw:   "p_ssW0rd",
			want: "postgres://sakila:p_ssW0rd@localhost/sakila",
		},
		{
			loc:  "clickhouse://sakila:p_ssW0rd@localhost:9000/sakila",
			pw:   "p_ssW0rd",
			want: "clickhouse://sakila:p_ssW0rd@localhost:9000/sakila",
		},
		{
			loc:  "postgres://sakila:p_ssW0rd@localhost/sakila",
			pw:   `abc_";''\'_*&-  9""'' `,
			want: `postgres://sakila:abc_%22;%27%27%5C%27_%2A&-%20%209%22%22%27%27%20@localhost/sakila`,
		},
		{
			loc:  "postgres://sakila@localhost/sakila",
			pw:   "",
			want: "postgres://sakila@localhost/sakila",
		},
		{
			loc:  "postgres://sakila:p_ssW0rd@localhost/sakila",
			pw:   "",
			want: "postgres://sakila@localhost/sakila",
		},
		{
			// Empty password on a URL without userinfo: leave as-is
			// rather than emitting "postgres://@host/db".
			loc:  "postgres://localhost/sakila",
			pw:   "",
			want: "postgres://localhost/sakila",
		},
		{
			// Non-empty password but no username: reject.
			// "postgres://:hunter2@host/db" is rarely intentional.
			loc:     "postgres://localhost/sakila",
			pw:      "hunter2",
			wantErr: true,
		},
		{
			// Same case but with an empty-username userinfo block.
			loc:     "postgres://:oldpw@localhost/sakila",
			pw:      "hunter2",
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			t.Parallel()

			beforeURL, err := url.ParseRequestURI(tc.loc)
			require.NoError(t, err)

			got, gotErr := location.WithPassword(tc.loc, tc.pw)
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.NoError(t, gotErr)
			require.Equal(t, tc.want, got)
			afterURL, err := url.ParseRequestURI(got)
			require.NoError(t, err)

			if tc.pw != "" {
				afterPass, hasPass := afterURL.User.Password()
				require.True(t, hasPass)
				require.Equal(t, tc.pw, afterPass)
			}

			if beforeURL.User != nil {
				require.Equal(t, beforeURL.User.Username(), afterURL.User.Username(),
					"username should not have been modified")
			}
		})
	}
}

// maskedInFull returns what's shown of loc if all of it is masked. A location that has a
// grammar keeps its scheme.
func maskedInFull(loc string) string {
	scheme, _, _ := strings.Cut(loc, "://")
	switch scheme {
	case "postgres", "sqlserver", "mysql", "clickhouse", "oracle", "rqlite", "cassandra", "databricks",
		"bigquery", "https":
		return scheme + "://xxxxx"
	default:
		return "xxxxx"
	}
}

func TestAmbiguousUserinfo(t *testing.T) {
	for _, loc := range []string{
		"https://alice:1234/PasswordTail@host.csv",
		"https://alice:1234/PasswordTail%40host.csv",
		"https://alice:1234/PasswordTail?contact=team%40host",
		"https://alice:1234/PasswordTail?contact=team@host",
		"https://alice:pw@example.test:8443/report@home.csv?contact=team",
		"https://alice:pw@example.test:8443/report.csv?contact=team#tail@host",
		"postgres://alice:1234/PasswordTail#tail@db.test/sakila",
	} {
		masked := maskedInFull(loc)
		require.True(t, location.Parse(drivertype.None, loc).Ambiguous())
		require.Equal(t, masked, location.Parse(drivertype.None, loc).Short())
		require.Equal(t, masked, location.ParseLiteral(drivertype.None, loc).Short())
		require.Equal(t, masked, location.Parse(drivertype.None, loc).Display())
		require.Equal(t, masked, location.ParseLiteral(drivertype.None, loc).Display())
	}

	for _, loc := range []string{
		"https://example.test/report@home.csv",
		"https://[2001:db8::1]/report@home.csv",
		"https://[2001:db8::1]:8443/report@home.csv",
		"https://reader@[2001:db8::1]/report@home.csv",
		"https://reader@[2001:db8::1]:8443/report@home.csv",
		"https://alice:${file:/dir/pw}@example.test/report.csv",
		"https://alice:pw@example.test:8443/report.csv?contact=team%40host",
		"https://alice:pw@example.test:8443/report.csv?contact=team@host",
	} {
		require.False(t, location.Parse(drivertype.None, loc).Ambiguous(), loc)
		require.NotEqual(t, "xxxxx", location.Parse(drivertype.None, loc).Short(), loc)
		require.NotEqual(t, "xxxxx", location.Parse(drivertype.None, loc).Display(), loc)
	}
}

func TestShort(t *testing.T) {
	testCases := []struct {
		loc  string
		want string
	}{
		{loc: "/path/to/data.xlsx", want: "data.xlsx"},
		{loc: "data.xlsx", want: "data.xlsx"},
		{loc: "sqlite3:///path/to/sqlite.db", want: "sqlite.db"},
		{loc: "duckdb:///path/to/sakila.duckdb", want: "sakila.duckdb"},
		// sqlite3/duckdb file DB with a secret query param: the query is
		// stripped so the secret can't leak into the short string.
		{loc: "sqlite3:///path/to/app.db?_auth_pass=p_ssW0rd", want: "app.db"},
		{loc: "duckdb:///path/to/x.duckdb?motherduck_token=p_ssW0rd", want: "x.duckdb"},
		// Credential-shaped text in a file-DB path is masked too.
		{loc: "sqlite3:///data/user:p_ssW0rd@host.db", want: "user:xxxxx@host.db"},
		// Bare filepath whose final segment embeds credential-shaped
		// text is masked best-effort.
		{loc: "/path/to/user:p_ssW0rd@host.db", want: "user:xxxxx@host.db"},
		// A file name has no query, so query-shaped text in it is kept.
		{loc: "/data/report;token=summary.csv", want: "report;token=summary.csv"},
		{loc: "/data/a&api_key=b.csv", want: "a&api_key=b.csv"},
		// An unknown scheme takes the best-effort fallback, which masks a
		// literal secret query value.
		{loc: "rqlites://host/data?token=p_ssW0rd", want: "data"},
		{loc: "rqlites://host/data?token=ab;p_ssW0rd", want: "data"},
		{loc: "rqlites://alice:pw=p_ssW0rd@db/sakila", want: "xxxxx"},
		{loc: "data", want: "data"},
		// An ODBC-style string containing a URL is not a URL.
		{loc: "Server=host;Password=p_ssW0rd/x;Url=http://x", want: "xxxxx"},
		{loc: "postgres://sakila:p_ssW0rd@localhost:5432/sakila", want: "sakila@localhost:5432/sakila"},
		{loc: "mysql://sakila:p_ssW0rd@localhost:3306/sakila", want: "sakila@localhost:3306/sakila"},
		{loc: "mysql://:p_ssW0rd@localhost/sakila", want: "localhost/sakila"},
		{loc: "oracle://sakila:p_ssW0rd@localhost:1521/sakila", want: "sakila@localhost:1521/sakila"},
		{loc: "rqlite://sakila:p_ssW0rd@localhost:4001", want: "sakila@localhost:4001"},
		{loc: "rqlite://sakila:p_ssW0rd@localhost:4001?tls=true", want: "sakila@localhost:4001"},
		{loc: "rqlite://localhost:4001", want: "localhost:4001"},
		{loc: "rqlite://sakila:p_ssW0rd@localhost:4001?level=strong", want: "sakila@localhost:4001"},
		{loc: "rqlite://alice:secret@[::1", want: "rqlite://xxxxx"},
		// HTTP URL with no usable path component: fall back to hostname.
		{loc: "https://acme.com", want: "acme.com"},
		{loc: "https://acme.com/", want: "acme.com"},
		// SQL DSN with the database in query params (clickhouse), not the path.
		{loc: "clickhouse://sakila:p_ssW0rd@localhost:9000?database=mydb", want: "sakila@localhost:9000/mydb"},
		// Cassandra can have several hosts.
		{loc: "cassandra://sakila:p_ssW0rd@h1,h2:9042/ks?consistency=ONE", want: "sakila@h1,h2:9042/ks"},
		{loc: "cassandra://localhost/ks", want: "localhost/ks"},
		// MSSQL without a "?database=" part: just user@host.
		{loc: "sqlserver://sq:p_ssW0rd@localhost", want: "sq@localhost"},
		// Placeholder-prefixed location is returned verbatim.
		{loc: "${file:/abs/path/pg.dsn}", want: "${file:/abs/path/pg.dsn}"},
		// Unknown schemes must not leak inline credentials. rqlites:// was once
		// special-cased; now it flows through the generic redaction paths.
		{loc: "rqlites://alice:secret@host:4001", want: "xxxxx"},
		{loc: "mysqlx://bob:hunter2@host:33060", want: "xxxxx"},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got := location.Parse(drivertype.None, tc.loc).Short()
			require.NotContains(t, got, "p_ssW0rd",
				"Short must not echo passwords")
			require.NotContains(t, got, "secret",
				"Short must not echo passwords for unknown schemes")
			require.NotContains(t, got, "hunter2",
				"Short must not echo passwords for unknown schemes")
			require.Equal(t, tc.want, got)
		})
	}
}

// TestShort_Placeholders verifies that Short gives a location with a
// ${scheme:path} placeholder the same short form as a literal value:
// a placeholder in the password position is dropped like a password,
// and a placeholder anywhere else is kept intact (gh1478).
func TestShort_Placeholders(t *testing.T) {
	testCases := []struct {
		loc  string
		want string
	}{
		{
			loc:  "postgres://alice:${env:PGPW}@localhost:5999/sakila",
			want: "alice@localhost:5999/sakila",
		},
		{
			loc:  "postgres://alice:${keyring:my_db_pw}@db/sakila",
			want: "alice@db/sakila",
		},
		{
			loc:  "mysql://alice:${file:/run/secrets/db_pw}@db:3306/sakila",
			want: "alice@db:3306/sakila",
		},
		{
			loc:  "postgres://alice:hunter2@${env:DB_HOST}/sakila",
			want: "alice@${env:DB_HOST}/sakila",
		},
		{
			loc:  "postgres://${env:USR}:hunter2@db/sakila",
			want: "${env:USR}@db/sakila",
		},
		{
			loc:  "postgres://alice:hunter2@db:${env:PORT}/sakila",
			want: "alice@db:${env:PORT}/sakila",
		},
		{
			loc:  "postgres://alice:hunter2@db/${env:DB}",
			want: "alice@db/${env:DB}",
		},
		{
			loc:  "sqlserver://sq:${env:PW}@localhost?database=sakila",
			want: "sq@localhost/sakila",
		},
		{
			loc:  "clickhouse://sakila:${env:PW}@localhost:9000?database=${env:DB}",
			want: "sakila@localhost:9000/${env:DB}",
		},
		{
			// rqlites:// is unknown to dburl, so Short takes the
			// best-effort fallback, which keeps a secret query value
			// made up entirely of placeholders.
			loc:  "data",
			want: "data",
		},
		{
			loc:  "data",
			want: "data",
		},
		{
			loc:  "rqlites://host/data?password=${keyring:demo}#section",
			want: "data",
		},
		{
			loc:  "rqlite://alice:${env:RQ_PW}@localhost:4001",
			want: "alice@localhost:4001",
		},
		{
			loc:  "sqlite3:///path/to/app.db?_auth_pass=${keyring:app_pw}",
			want: "app.db",
		},
		{
			loc:  "${env:DIR}/me@home.csv",
			want: "me@home.csv",
		},
		{
			loc:  "/data/${env:REGION}/sales.csv",
			want: "sales.csv",
		},
		// A $$-escaped copy of a placeholder is literal text, not a
		// reference: only the real reference after it is swapped out.
		{
			loc:  "https://example.com/$${file:/tmp/name.csv}?unused=${file:/tmp/name.csv}",
			want: "name.csv}",
		},
		// Literal text that only matches a sentinel once URL-decoded
		// ("%30" is "0") must not be restored as a placeholder.
		{
			loc:  "postgres://alice:hunter2@db/9999%300000000009999?application_name=${env:APP}",
			want: "alice@db/9999%300000000009999",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got := location.Parse(drivertype.None, tc.loc).Short()
			require.NotContains(t, got, "hunter2", "Short must not echo passwords")
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseUnknownSchemeRedaction(t *testing.T) {
	// ParseFields must not echo inline passwords in error messages for
	// unknown schemes. rqlites:// is used as a representative case
	// (it was once special-cased; now it flows through generic paths).
	cases := []struct {
		loc      string
		password string
	}{
		{loc: "rqlites://alice:secret@host", password: "secret"},
		{loc: "mysqlx://bob:hunter2@host:33060", password: "hunter2"},
	}
	for _, tc := range cases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			_, err := location.ParseFields(tc.loc)
			require.Error(t, err)
			require.NotContains(t, err.Error(), tc.password,
				"ParseFields must not echo inline passwords on unknown schemes")
			require.Contains(t, err.Error(), "xxxxx",
				"ParseFields should mask the location")
		})
	}
}

func TestParseRqliteMalformedRedaction(t *testing.T) {
	// Malformed IPv6 bracket: url.ParseRequestURI rejects it, and the
	// error must not echo the inline password.
	_, err := location.ParseFields("rqlite://alice:secret@[::1")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
	require.Contains(t, err.Error(), "xxxxx")
}

// TestParseErrorRedaction covers malformed locations whose inline
// password leaked into ParseFields's error, or past Loc.Display,
// before #1537's fuzz target found them.
func TestParseErrorRedaction(t *testing.T) {
	const password = "s3cretpw"
	locs := []string{
		// Port out of int range: the dburl path echoed the raw location.
		"postgres://alice:s3cretpw@db:99999999999999999999/sakila",
		"https://alice:s3cretpw@db:99999999999999999999/data.csv",
		// Whitespace in the userinfo: the best-effort redactor skipped it.
		"postgres://alice smith:s3cretpw@db/sakila",
		"sqlserver://alice smith:s3cretpw@db?database=sakila",
		"postgres://alice:s3cret pw s3cretpw@db/sakila",
		// An unescaped '@' in the password: only the part after the
		// last '@' but one was masked.
		"postgres://alice smith:s3cretpw@xyz@db/sakila",
		"postgres://alice:s3cretpw@xyz@db:99999999999999999999/sakila",
		// An unescaped ':' in the password: the part before it was shown.
		"postgres://alice smith:s3cretpw:xyz@db/sakila",
		"postgres://alice:xyz:s3cretpw@db:99999999999999999999/sakila",
		// A secret query parameter other than "password": the
		// best-effort redactor masked only "password=" and its short
		// forms.
		"postgres://alice@db:99999999999999999999/sakila?sslpassword=s3cretpw",
		"postgres://alice@db:99999999999999999999/sakila?sslmode=require&ssl%70assword=s3cretpw",
		"sqlserver://alice@db:99999999999999999999?database=sakila&access_token=s3cretpw",
		"https://db:99999999999999999999/data.csv?api_key=s3cretpw#top",
		"postgres://alice@db:99999999999999999999/sakila?sslpassword=ab#s3cretpw",
		"postgres://alice@db:99999999999999999999/sakila?sslmode=require#x&sslpassword=s3cretpw",
		"postgres://alice@db:99999999999999999999/sakila?sslmode=require#sslpassword=s3cretpw",
		"https://db:99999999999999999999/a&b=c.csv?token=s3cretpw",
		// The userinfo pattern reads ":&token=@" as a password, and
		// masking it hid the "&token=" before the secret value.
		"https://db:99999999999999999999/a.csv?/:&token=@s3cretpw",
	}
	for _, loc := range locs {
		t.Run(tu.Name(location.ParseLiteral(drivertype.None, loc).Display()), func(t *testing.T) {
			_, err := location.ParseFields(loc)
			require.Error(t, err)
			require.NotContains(t, err.Error(), password)
			require.NotContains(t, location.Parse(drivertype.None, loc).Display(), password)
			require.NotContains(t, location.ParseLiteral(drivertype.None, loc).Display(), password)
		})
	}
}

// TestParse_ErrorOmitsLocation verifies that a ParseFields error shows no part of
// the location other than its scheme. A password with an unescaped '/', '?'
// or '#' in it, or with no '@' after it, can end up in the host, port, path,
// query or fragment, so masking only the userinfo isn't enough.
func TestParse_ErrorOmitsLocation(t *testing.T) {
	schemes := []string{
		"postgres", "postgresql", "mysql", "sqlserver", "clickhouse", "oracle",
		"rqlite", "databricks", "cassandra", "cockroachdb", "https", "unknown",
	}
	rests := []string{
		"alice:s3cret/pa55@db/sakila",
		"alice:s3cret?pa55@db/sakila",
		"alice:s3cret#pa55@db/sakila",
		"alice:s3cret/x:pa55@db/sakila",
		"alice:99999999999999999999/pa55@db/sakila",
		"alice:s3cret",
		"alice:s3cret/sakila",
		"alice:s3cret:db/sakila",
		"alice:s3cret%40db/sakila",
		"alice:%zzs3cret@db/sakila",
		"alice:s3cret@db:pa55/sakila",
	}
	for _, scheme := range schemes {
		for _, rest := range rests {
			loc := scheme + "://" + rest
			t.Run(tu.Name(loc), func(t *testing.T) {
				_, err := location.ParseFields(loc)
				require.Error(t, err)
				for _, s := range []string{"s3cret", "pa55", "%zz", "9999", "alice", "sakila"} {
					require.NotContains(t, err.Error(), s)
				}
			})
		}
	}

	for _, loc := range []string{
		"postgres:/alice:s3cret/pa55@db/sakila",
		"alice:/s3cret@tcp(db)/sakila",
		"alice:s3cret/pa55:/x@tcp(db)/sakila",
		"sqlserver://alice@db?database=sakila&x=%zzs3cret",
		"rqlite://alice:1234#s3cret@db/sakila",
		"file://alice/s3cret@db/sakila",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			_, err := location.ParseFields(loc)
			require.Error(t, err)
			for _, s := range []string{"s3cret", "pa55", "%zz", "sakila"} {
				require.NotContains(t, err.Error(), s)
			}
		})
	}
}

// TestParse_ErrorReason verifies that a ParseFields error, which doesn't show the
// location, still says what's wrong with it.
func TestParse_ErrorReason(t *testing.T) {
	testCases := []struct {
		loc  string
		want string
	}{
		{"postgres://alice:s3cret@db:x/sakila", `parse location: postgres://xxxxx: invalid port "xxxxx" after host`},
		{"rqlite://alice:s3cret@db:x/sakila", `parse location: rqlite://xxxxx: invalid port "xxxxx" after host`},
		{
			"postgres://alice:s3cret@db:99999999999999999999/sakila",
			"parse location: postgres://xxxxx: invalid port: value out of range",
		},
		{"postgres://alice:s3cret@[::1", "parse location: postgres://xxxxx: missing ']' in host"},
		{"postgress://alice:s3cret@db/sakila", "parse location: xxxxx: unknown database scheme"},
		{"cockroachdb://alice:s3cret@db/sakila", "parse location: invalid scheme: cockroachdb"},
		{"odbc+s3cret://alice@db/sakila", "parse location: invalid scheme: odbc"},
		{"sqlite3:/path/to/sakila.db", `parse location: invalid scheme: missing "://"`},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			_, err := location.ParseFields(tc.loc)
			require.EqualError(t, err, tc.want)
		})
	}
}

func TestMergeQuery(t *testing.T) {
	testCases := []struct {
		name    string
		loc     string
		params  url.Values
		want    string
		wantErr bool
	}{
		{
			name:   "nil params returns loc unchanged",
			loc:    "rqlite://host:4001",
			params: nil,
			want:   "rqlite://host:4001",
		},
		{
			name:   "single param on bare loc",
			loc:    "rqlite://host:4001",
			params: url.Values{"tls": {"true"}},
			want:   "rqlite://host:4001?tls=true",
		},
		{
			name:   "existing unrelated params preserved",
			loc:    "rqlite://host:4001?level=strong",
			params: url.Values{"tls": {"true"}},
			want:   "rqlite://host:4001?level=strong&tls=true",
		},
		{
			name:   "existing same-key param replaced not duplicated",
			loc:    "rqlite://host:4001?tls=false",
			params: url.Values{"tls": {"true"}},
			want:   "rqlite://host:4001?tls=true",
		},
		{
			name:   "credentials round-trip unchanged",
			loc:    "rqlite://alice:pw@host:4001",
			params: url.Values{"tls": {"true"}},
			want:   "rqlite://alice:pw@host:4001?tls=true",
		},
		{
			name:    "unparseable loc errors without echoing it",
			loc:     "rqlite://alice:secret@[::1",
			params:  url.Values{"tls": {"true"}},
			wantErr: true,
		},
		{
			name:    "password with unescaped slash not echoed",
			loc:     "rqlite://alice:secret/x@host:4001",
			params:  url.Values{"tls": {"true"}},
			wantErr: true,
		},
		{
			name:    "scheme-less loc rejected",
			loc:     "/path/to/file.db",
			params:  url.Values{"tls": {"true"}},
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := location.MergeQuery(tc.loc, tc.params)
			if tc.wantErr {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "secret",
					"merge errors must not echo credentials")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestIsSecretQueryParam(t *testing.T) {
	testCases := []struct {
		key  string
		want bool
	}{
		{key: "", want: false},
		{key: "password", want: true},
		{key: "Password", want: true},
		{key: "passwd", want: true},
		{key: "pwd", want: true},
		{key: "pw", want: true},
		{key: "secret", want: true},
		{key: "token", want: true},
		{key: "apikey", want: true},
		{key: "api_key", want: true},
		{key: "access_token", want: true},
		{key: "auth_token", want: true},
		{key: "sslpassword", want: true},
		{key: "_auth_pass", want: true},
		{key: "client_secret", want: true},
		{key: "clientSecret", want: true},
		{key: "accessToken", want: true},
		{key: "OAuth2Secret", want: true},
		{key: "http_proxy", want: true},
		{key: "azure_http_proxy", want: true},
		{key: "AZURE_STORAGE_CONNECTION_STRING", want: true},
		{key: "s3_secret_access_key", want: true},
		{key: "S3_Secret_Access_Key", want: true},
		{key: "azure_storage_connection_string", want: true},
		// Non-secrets, including near-misses.
		{key: "s3_access_key_id", want: false},
		{key: "s3_region", want: false},
		{key: "azure_account_name", want: false},
		{key: "clientId", want: false},
		{key: "clientID", want: false},
		{key: "authType", want: false},
		{key: "user", want: false},
		{key: "_auth_user", want: false},
		{key: "_auth_salt", want: false},
		{key: "database", want: false},
		{key: "sslmode", want: false},
		{key: "allowCleartextPasswords", want: false},
		{key: "allowNativePasswords", want: false},
		{key: "_foreign_keys", want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.key, func(t *testing.T) {
			require.Equal(t, tc.want, location.IsSecretQueryParam(tc.key))
		})
	}
}

func TestStripSecrets(t *testing.T) {
	testCases := []struct {
		name string
		loc  string
		want string
	}{
		{
			name: "empty",
			loc:  "",
			want: "",
		},
		{
			name: "hash tail after secret query param stripped",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2#frag",
			want: "sqlite3:///data/app.db?_auth_pass=",
		},
		{
			name: "sqlite3 fragment after non-secret query param removed",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2&mode=ro#frag",
			want: "sqlite3:///data/app.db?_auth_pass=&mode=ro",
		},
		{
			name: "fragment no query",
			loc:  "postgres://alice:pw@host/db#frag",
			want: "postgres://alice@host/db#frag",
		},
		{
			name: "no secrets",
			loc:  "postgres://alice@localhost:5432/sakila?sslmode=require",
			want: "postgres://alice@localhost:5432/sakila?sslmode=require",
		},
		{
			name: "userinfo password dropped",
			loc:  "postgres://alice:hunter2@localhost:5432/sakila",
			want: "postgres://alice@localhost:5432/sakila",
		},
		{
			name: "empty userinfo password dropped, with a placeholder elsewhere",
			loc:  "mysql://alice:@localhost/sakila?charset=${env:CHARSET}",
			want: "mysql://alice@localhost/sakila?charset=${env:CHARSET}",
		},
		{
			name: "userinfo password and secret query value",
			loc:  "postgres://alice:hunter2@localhost/sakila?sslpassword=abc&sslmode=require",
			want: "postgres://alice@localhost/sakila?sslpassword=&sslmode=require",
		},
		{
			name: "sqlite auth query params",
			loc:  "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=hunter2",
			want: "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=",
		},
		{
			name: "sqlserver query before path",
			loc:  "sqlserver://alice:hunter2@server:1433?database=sakila&password=abc",
			want: "sqlserver://alice@server:1433?database=sakila&password=",
		},
		{
			name: "empty secret value unchanged",
			loc:  "sqlite3:///data/app.db?_auth_pass=",
			want: "sqlite3:///data/app.db?_auth_pass=",
		},
		{
			name: "username only userinfo unchanged",
			loc:  "postgres://alice@localhost/sakila",
			want: "postgres://alice@localhost/sakila",
		},
		{
			name: "empty password dropped with colon",
			loc:  "postgres://alice:@localhost/sakila",
			want: "postgres://alice@localhost/sakila",
		},
		{
			name: "ipv6 host",
			loc:  "postgres://alice:hunter2@[::1]:5432/sakila",
			want: "postgres://alice@[::1]:5432/sakila",
		},
		{
			name: "placeholder password kept verbatim",
			loc:  "postgres://alice:${keyring:pg-prod}@localhost/sakila",
			want: "postgres://alice:${keyring:pg-prod}@localhost/sakila",
		},
		{
			name: "mixed literal and placeholder password dropped",
			loc:  "postgres://alice:abc${env:PGPASS}@localhost/sakila",
			want: "postgres://alice@localhost/sakila",
		},
		{
			name: "placeholder secret query value kept verbatim",
			loc:  "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=${keyring:app-db}",
			want: "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=${keyring:app-db}",
		},
		{
			name: "mixed literal and placeholder query value blanked",
			loc:  "sqlite3:///data/app.db?_auth_pass=abc${env:DBPASS}",
			want: "sqlite3:///data/app.db?_auth_pass=",
		},
		{
			name: "placeholder in non-secret position untouched",
			loc:  "postgres://alice@${env:PGHOST}/sakila?application_name=app1",
			want: "postgres://alice@${env:PGHOST}/sakila?application_name=app1",
		},
		{
			name: "no scheme query still scrubbed",
			loc:  "/data/app.db?_auth_pass=hunter2",
			want: "/data/app.db?_auth_pass=",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, location.Parse(drivertype.None, tc.loc).Stripped())
		})
	}
}

// TestRedact_SecretQueryParams verifies that Loc.Display masks the values of
// secret-bearing query parameters (per location.IsSecretQueryParam) with
// the "xxxxx" display mask, across both file-style (sqlite3/duckdb) and
// DSN-style locations, while leaving userinfo masking and non-secret
// bytes unchanged. Values consisting entirely of ${scheme:path}
// placeholders are config-visible text, not secrets, and pass through
// verbatim.
func TestRedact_SecretQueryParams(t *testing.T) {
	testCases := []struct {
		name string
		loc  string
		want string
	}{
		{
			name: "sqlite3 auth query params",
			loc:  "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=hunter2",
			want: "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=xxxxx",
		},
		{
			name: "sqlite3 no query unchanged",
			loc:  "sqlite3:///path/to/sqlite.db",
			want: "sqlite3:///path/to/sqlite.db",
		},
		{
			name: "sqlite3 non-secret params unchanged",
			loc:  "sqlite3:///data/app.db?cache=shared&mode=ro",
			want: "sqlite3:///data/app.db?cache=shared&mode=ro",
		},
		{
			name: "sqlite3 empty secret value unchanged",
			loc:  "sqlite3:///data/app.db?_auth_pass=",
			want: "sqlite3:///data/app.db?_auth_pass=",
		},
		{
			name: "sqlite3 hash tail after secret query param masked",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2#frag",
			want: "sqlite3:///data/app.db?_auth_pass=xxxxx#xxxxx",
		},
		{
			name: "sqlite3 fragment after non-secret query param masked",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2&mode=ro#frag",
			want: "sqlite3:///data/app.db?_auth_pass=xxxxx&mode=ro#xxxxx",
		},
		{
			name: "duckdb s3 secret key",
			loc:  "duckdb:///data/x.duckdb?s3_region=us-east-1&s3_access_key_id=AKIA1&s3_secret_access_key=hunter2",
			want: "duckdb:///data/x.duckdb?s3_region=us-east-1&s3_access_key_id=xxxxx&s3_secret_access_key=xxxxx",
		},
		{
			name: "duckdb s3 secret key placeholder preserved",
			loc:  "duckdb:///data/x.duckdb?s3_secret_access_key=${env:S3_SECRET}",
			want: "duckdb:///data/x.duckdb?s3_secret_access_key=${env:S3_SECRET}",
		},
		{
			name: "duckdb azure connection string",
			loc:  "duckdb:///data/x.duckdb?azure_storage_connection_string=AccountName%3Dx%3BAccountKey%3Dhunter2&threads=4",
			want: "duckdb:///data/x.duckdb?azure_storage_connection_string=xxxxx&threads=4",
		},
		{
			name: "duckdb azure connection string unescaped",
			loc:  "duckdb:///data/x.duckdb?azure_storage_connection_string=AccountName=x;AccountKey=hunter2",
			want: "duckdb:///data/x.duckdb?xxxxx", // DuckDB doesn't read a param that has a ";".
		},
		{
			name: "duckdb token query param",
			loc:  "duckdb:///data/sakila.duckdb?motherduck_token=tok123",
			want: "duckdb:///data/sakila.duckdb?motherduck_token=xxxxx",
		},
		{
			name: "postgres sslpassword",
			loc:  "postgres://alice@localhost/sakila?sslpassword=hunter2",
			want: "postgres://alice@localhost/sakila?sslpassword=xxxxx",
		},
		{
			name: "postgres userinfo and secret query value both masked",
			loc:  "postgres://alice:hunter2@localhost/sakila?sslpassword=abc&sslmode=require",
			want: "postgres://alice:xxxxx@localhost/sakila?sslpassword=xxxxx&sslmode=require",
		},
		{
			name: "sqlserver password query param",
			loc:  "sqlserver://alice:hunter2@server:1433?database=sakila&password=abc",
			want: "sqlserver://alice:xxxxx@server:1433?database=sakila&password=xxxxx",
		},
		{
			name: "rqlite userinfo and token query param",
			loc:  "rqlite://alice:hunter2@localhost:4001/mydb?auth_token=abc",
			want: "rqlite://alice:xxxxx@localhost:4001/mydb?auth_token=xxxxx",
		},
		{
			name: "http url with token query param",
			loc:  "https://acme.com/data.csv?token=abc&format=csv",
			want: "https://acme.com/data.csv?token=xxxxx&format=xxxxx",
		},
		{
			name: "bare path with secret query param",
			loc:  "/data/app.db?_auth_pass=hunter2",
			want: "/data/app.db?_auth_pass=xxxxx",
		},
		{
			name: "placeholder secret query value kept verbatim",
			loc:  "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=${keyring:app-db}",
			want: "sqlite3:///data/app.db?_auth_user=admin&_auth_pass=${keyring:app-db}",
		},
		{
			// rqlites:// is unknown to dburl, so Loc.Display takes the
			// best-effort fallback, which must also keep a value made up
			// entirely of placeholders.
			name: "placeholder secret query value kept verbatim in fallback",
			loc:  "rqlites://host/data?token=${keyring:demo}",
			want: "rqlites://host/data?token=${keyring:demo}",
		},
		{
			name: "literal secret query value masked in fallback",
			loc:  "rqlites://host/data?token=t0kt0k",
			want: "rqlites://host/data?token=xxxxx",
		},
		{
			name: "placeholder password query value kept verbatim in fallback",
			loc:  "rqlites://host/data?password=${keyring:demo}",
			want: "rqlites://host/data?password=${keyring:demo}",
		},
		{
			name: "literal password query value masked in fallback",
			loc:  "rqlites://host/data?password=t0kt0k",
			want: "rqlites://host/data?password=xxxxx",
		},
		{
			// A secret query key inside a fragment is masked, while a
			// query-shaped segment in the path stays untouched.
			name: "query-shaped fragment masked in fallback",
			loc:  "rqlites://host/data#section?token=overview",
			want: "rqlites://host/data#xxxxx",
		},
		{
			name: "param in the path of an unknown scheme",
			loc:  "rqlites://host/report;token=summary.csv",
			want: "xxxxx",
		},
		{
			// By URL rules, the only key is "caption".
			name: "query-shaped value unchanged in fallback",
			loc:  "rqlites://host/data?caption=xxxxx",
			want: "rqlites://host/data?caption=xxxxx",
		},
		{
			name: "placeholder password query value and hash tail masked in fallback",
			loc:  "rqlites://host/data?password=${keyring:demo}#section",
			want: "rqlites://host/data?password=${keyring:demo}#xxxxx",
		},
		{
			name: "placeholder password query value and benign fragment kept in fallback",
			loc:  "rqlites://host/data?password=${keyring:demo}&mode=xxxxx#xxxxx",
			want: "rqlites://host/data?password=${keyring:demo}&mode=xxxxx#xxxxx",
		},
		{
			name: "secret query value with semicolon masked whole in fallback",
			loc:  "rqlites://host/data?token=ab;cd12",
			want: "rqlites://host/data?xxxxx",
		},
		{
			name: "password= in userinfo password keeps host in fallback",
			loc:  "rqlites://alice:pw=abc@db/sakila",
			want: "xxxxx",
		},
		{
			name: "password= in path masked in fallback",
			loc:  "rqlites://host/x;password=abc12",
			want: "xxxxx",
		},
		{
			// A URL inside a field doesn't make the string a URL.
			name: "odbc string containing a URL masks the whole password",
			loc:  "Server=host;Password=ab/cd12;Url=http://x",
			want: "xxxxx",
		},
		{
			name: "odbc string containing a URL masks a secret key",
			loc:  "Server=host;Password=hunter2;token=abc12;Url=http://x",
			want: "xxxxx",
		},
		{
			name: "placeholder secret query value in DSN kept verbatim",
			loc:  "postgres://alice@localhost/sakila?sslpassword=${env:PGPASS}",
			want: "postgres://alice@localhost/sakila?sslpassword=${env:PGPASS}",
		},
		{
			name: "mixed literal and placeholder query value masked",
			loc:  "sqlite3:///data/app.db?_auth_pass=abc${env:DBPASS}",
			want: "sqlite3:///data/app.db?_auth_pass=xxxxx",
		},
		{
			name: "placeholder userinfo password kept",
			loc:  "postgres://alice:${keyring:pg-prod}@localhost/sakila?sslmode=require",
			want: "postgres://alice:${keyring:pg-prod}@localhost/sakila?sslmode=require",
		},
		{
			name: "placeholder in non-secret position untouched",
			loc:  "postgres://alice@localhost/sakila?application_name=${env:APP}",
			want: "postgres://alice@localhost/sakila?application_name=${env:APP}",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, location.Parse(drivertype.None, tc.loc).Display())
		})
	}
}

func TestRedact_NoFileIO(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	stat, openFile := dburl.Stat, dburl.OpenFile
	t.Cleanup(func() { dburl.Stat, dburl.OpenFile = stat, openFile })
	dburl.Stat = func(name string) (os.FileInfo, error) {
		t.Fatalf("redaction called dburl.Stat(%q)", name)
		return nil, os.ErrInvalid
	}
	dburl.OpenFile = func(name string) (fs.File, error) {
		t.Fatalf("redaction called dburl.OpenFile(%q)", name)
		return nil, os.ErrInvalid
	}

	const name = "report.csv"
	require.Equal(t, name, location.Parse(drivertype.None, name).Display())
	// SQLite's header made dburl rewrite this relative filename with a scheme.
	require.NoError(t, os.WriteFile(name, []byte("SQLite format 3\x00"), 0o600))
	require.Equal(t, name, location.Parse(drivertype.None, name).Display())
	require.Equal(t, name, location.ParseLiteral(drivertype.None, name).Display())

	// Building a socket DSN can also stat paths, even with an explicit scheme.
	const socket = "mysql+unix:///tmp/mysql.sock/app"
	require.Equal(t, socket, location.Parse(drivertype.None, socket).Display())
	require.Equal(t, socket, location.ParseLiteral(drivertype.None, socket).Display())
}

// TestScheme verifies that Scheme returns only a scheme sq knows, and
// nothing else from a location, valid or not.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestScheme(t *testing.T) {
	const secret = "S3CRET"

	testCases := []struct {
		loc  string
		want string
	}{
		{loc: "", want: ""},
		{loc: "postgres://alice:" + secret + "@db/sakila", want: "postgres"},
		{loc: "postgres://alice:" + secret + "/x@db:5432/sakila", want: "postgres"},
		{loc: "sqlserver://db;password=" + secret, want: "sqlserver"},
		{loc: "https://example.com/data.csv?sig=" + secret, want: "https"},
		{loc: "HTTPS://example.com/data.csv", want: "HTTPS"},
		{loc: "sqlite3:///C:/data/sakila.db", want: "sqlite3"},
		{loc: "sqlite://sakila.db", want: "sqlite"},
		{loc: "clickhouse://alice:" + secret + "@db:9000/sakila", want: "clickhouse"},
		{
			loc: "databricks://token:" + secret +
				"@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890",
			want: "databricks",
		},
		{loc: "git+ssh://host/repo", want: ""},
		{loc: "AccessToken" + secret + "://pw@tcp(localhost:3306)/db", want: ""},
		{loc: secret + "://host/db", want: ""},
		{loc: "/path/to/sakila.db", want: ""},
		{loc: `C:\data\sakila.db`, want: ""},
		{loc: "sqlite3:sakila.db", want: ""},
		{loc: "${env:PG_DSN}", want: ""},
		{loc: "${env:postgres://alice:" + secret + "@db/x}", want: ""},
		{loc: "alice:" + secret + "://host/db", want: ""},
		{loc: "postgres:alice:" + secret + "://host/db", want: ""},
		{loc: "jdbc:databricks://host:443/default;PWD=" + secret, want: ""},
		{loc: "a b:" + secret + "@host://x", want: ""},
		{loc: "1abc://host", want: ""},
		{loc: "://host", want: ""},
		{loc: "alice:" + secret + "@tcp(localhost:3306)/db", want: ""},
		{loc: "host=localhost user=u password=" + secret, want: ""},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got := location.Scheme(tc.loc)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, secret)
		})
	}
}

func TestRedactSignedHTTPQuery(t *testing.T) {
	const (
		base = "https://example.test/data.csv?"
		meta = "sv=2024-01-01&part=a%2Fb"
	)
	for _, key := range []string{
		"subscription-key", "security-token", "X-Amz-S3session-Token",
		"api-key", "X-Api-Key", "X-Oss-Signature", "X-Oss-Credential", "X-Oss-Security-Token",
		"sig", "s%69G", "key", "Signature", "AWSAccessKeyId", "X-Amz-Signature",
		"X-Amz-Credential", "X-Amz-Security-Token", "X-Goog-Signature", "X-Goog-Credential",
	} {
		t.Run(key, func(t *testing.T) {
			prefix := base + meta + "&" + key + "="
			loc := prefix + "SignedCanary%2Bvalue#top"
			masked := base + "sv=xxxxx&part=xxxxx&" + key + "=xxxxx#xxxxx"
			require.Equal(t, masked, location.Parse(drivertype.None, loc).Display())
			require.Equal(t, masked, location.ParseLiteral(drivertype.None, loc).Display())
			require.Equal(t, base+"sv=&part=&"+key+"=", location.Parse(drivertype.None, loc).Stripped())
		})
	}

	const mixed = "hTtPs://example.test/data.csv?sig=first&sig=second&key=&part=1"
	require.Equal(t, "hTtPs://example.test/data.csv?sig=xxxxx&sig=xxxxx&xxxxx&part=xxxxx",
		location.Parse(drivertype.None, mixed).Display())
	const ref = base + "sig=${env:SIGNATURE}"
	require.Equal(t, ref, location.Parse(drivertype.None, ref).Display())
	require.Equal(t, base+"sig=xxxxx", location.ParseLiteral(drivertype.None, ref).Display())
	require.Equal(t, base+"sig=xxxxx", location.Parse(drivertype.None, ref+"suffix").Display())
	require.Equal(t, "${env:BASE}?sig=xxxxx", location.Parse(drivertype.None, "${env:BASE}?sig=SignedCanary").Display())
	for _, prefix := range []string{"${env:SCHEME}://example.test/data.csv?", "${env:URL}&"} {
		loc := prefix + "sig=SignedCanary&part=2"
		require.Equal(t, prefix+"sig=xxxxx&part=xxxxx", location.Parse(drivertype.None, loc).Display())
		require.Equal(t, prefix+"sig=&part=", location.Parse(drivertype.None, loc).Stripped())
		require.NotContains(t, location.Parse(drivertype.CSV, loc).Short(), "SignedCanary")
		require.NotContains(t, location.Parse(drivertype.None, loc).Short(), "SignedCanary")
	}
	const origin = "${env:ORIGIN}/data.csv?sig=SignedCanary"
	require.Equal(t, "${env:ORIGIN}/data.csv?sig=xxxxx", location.Parse(drivertype.None, origin).Display())
	require.Equal(t, "${env:ORIGIN}/data.csv?sig=", location.Parse(drivertype.None, origin).Stripped())
	require.NotContains(t, location.Parse(drivertype.None, origin).Short(), "SignedCanary")
	require.Equal(t, "data.csv", location.Parse(drivertype.CSV, origin).Short())
	const mysql = "${env:USER}:PasswordCanary?key=tail@tcp(db:3306)/reports"
	require.Equal(t, "${env:USER}xxxxx", location.Parse(drivertype.MySQL, mysql).Short())
	require.Equal(t, "${env:USER}xxxxx", location.Parse(drivertype.None, mysql).Short())
}

// TestRedactAndStrip_FragmentSecrets verifies that location redaction and
// secret stripping do not leak secrets after an unencoded '#', whether '#'
// appears inside a secret parameter value or precedes a credential key.
//
// See: https://github.com/neilotoole/sq/issues/2122.
func TestRedactAndStrip_FragmentSecrets(t *testing.T) {
	testCases := []struct {
		name       string
		loc        string
		wantRedact string
		wantStrip  string
	}{
		{
			name:       "password value containing hash",
			loc:        "postgres://alice@db.example.com/sales?password=ab#cd",
			wantRedact: "postgres://alice@db.example.com/sales?password=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales?password=",
		},
		{
			name:       "password value starting with hash",
			loc:        "postgres://alice@db.example.com/sales?password=#cd",
			wantRedact: "postgres://alice@db.example.com/sales?password=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales?password=",
		},
		{
			name:       "password value containing hash before non-secret param",
			loc:        "postgres://alice@db.example.com/sales?password=ab#cd&sslmode=require",
			wantRedact: "postgres://alice@db.example.com/sales?password=xxxxx&sslmode=require",
			wantStrip:  "postgres://alice@db.example.com/sales?password=&sslmode=require",
		},
		{
			name:       "credential param after hash and ampersand",
			loc:        "postgres://alice@db.example.com/sales?sslmode=require#x&password=s3cret",
			wantRedact: "postgres://alice@db.example.com/sales?sslmode=require#x&password=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales?sslmode=require#x&password=",
		},
		{
			name:       "credential param directly after hash",
			loc:        "postgres://alice@db.example.com/sales?sslmode=require#password=s3cret",
			wantRedact: "postgres://xxxxx",
		},
		{
			name:       "credential param after hash and semicolon",
			loc:        "postgres://alice@db.example.com/sales?sslmode=require#x&foo=bar;token=s3cret",
			wantRedact: "postgres://xxxxx",
		},
		{
			name:       "credential value after hash containing semicolon and question mark",
			loc:        "postgres://alice@db.example.com/sales?sslmode=require#password=ab;cd?ef#gh&foo=bar",
			wantRedact: "postgres://xxxxx",
		},
		{
			name:       "credential param after hash without query",
			loc:        "postgres://alice@db.example.com/sales#x?password=s3cret",
			wantRedact: "postgres://alice@db.example.com/sales#x?password=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales#x?password=",
		},
		{
			name:       "credential param after multiple hashes",
			loc:        "postgres://alice@db.example.com/sales?foo#x#token=ab#cd",
			wantRedact: "postgres://xxxxx",
		},
		{
			name:       "credential param after non-secret param and second hash",
			loc:        "postgres://alice@db.example.com/sales?foo#bar=1#token=s3cret",
			wantRedact: "postgres://xxxxx",
		},
		{
			name:       "sqlite3 auth_pass containing hash",
			loc:        "sqlite3:///data/app.db?_auth_pass=ab#cd",
			wantRedact: "sqlite3:///data/app.db?_auth_pass=xxxxx#xxxxx",
			wantStrip:  "sqlite3:///data/app.db?_auth_pass=",
		},
		{
			name:       "rqlite auth_token containing hash",
			loc:        "rqlite://alice@localhost:4001/mydb?auth_token=ab#cd",
			wantRedact: "rqlite://alice@localhost:4001/mydb?auth_token=xxxxx#xxxxx",
			wantStrip:  "rqlite://alice@localhost:4001/mydb?auth_token=",
		},
		{
			name:       "benign fragment after non-secret param preserved",
			loc:        "postgres://alice:pw@db.example.com/sales?sslmode=require#top",
			wantRedact: "postgres://alice:xxxxx@db.example.com/sales?sslmode=require#top",
			wantStrip:  "postgres://alice@db.example.com/sales?sslmode=require#top",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.wantRedact, location.Parse(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.wantRedact, location.ParseLiteral(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.wantRedact, location.Parse(drivertype.None, tc.loc).String())
			require.Equal(t, tc.wantRedact, location.ParseLiteral(drivertype.None, tc.loc).String())
			require.Equal(t, tc.wantStrip, location.Parse(drivertype.None, tc.loc).Stripped())
		})
	}
}

// TestRedactAndStrip_FragmentWithoutQuery covers the schemes parsed with
// url.ParseRequestURI, which reads a '#' in the path as path text.
func TestRedactAndStrip_FragmentWithoutQuery(t *testing.T) {
	testCases := []struct {
		loc        string
		wantRedact string
		wantStrip  string
	}{
		{
			loc:        "https://alice:pw@example.com/data.csv#password=ab#cd",
			wantRedact: "https://xxxxx:xxxxx@example.com/data.csv#xxxxx",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			loc:        "https://example.com/data.csv#x&sig=s3cret",
			wantRedact: "https://example.com/data.csv#xxxxx",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			loc:        "rqlite://localhost:4001/mydb#auth_token=s3cret",
			wantRedact: "rqlite://localhost:4001/mydb#xxxxx",
			wantStrip:  "rqlite://localhost:4001/mydb",
		},
		{
			loc:        "databricks://example.com:443/path#token=s3cret",
			wantRedact: "databricks://xxxxx",
			wantStrip:  "",
		},
		{
			loc:        "https://example.com/data.csv#top",
			wantRedact: "https://example.com/data.csv#xxxxx",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			loc:        "https://example.com/a%23b.csv",
			wantRedact: "https://example.com/a%23b.csv",
			wantStrip:  "https://example.com/a%23b.csv",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.wantRedact, location.Parse(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.wantRedact, location.ParseLiteral(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.wantStrip, location.Parse(drivertype.None, tc.loc).Stripped())
		})
	}

	t.Run("hash in username", func(t *testing.T) {
		const loc = "https://al#ice:s3cret@example.com/data.csv"
		require.Equal(t, "https://xxxxx", location.Parse(drivertype.None, loc).Display())
	})
}

// TestRedact_ImplausiblePort verifies that a URL is masked in full, and
// offers nothing to shell completion, if the text in its port position isn't
// a port. That text is likely a password whose "@host" is missing, or comes
// from a placeholder.
func TestRedact_ImplausiblePort(t *testing.T) {
	for _, loc := range []string{
		"postgres://alice:hunter2/sakila",
		"postgres://alice:hunter2",
		"postgres://alice:hunter2?sslmode=disable",
		"postgres://alice:hunter2#frag",
		"postgres://alice:hunter2:5432/sakila",
		"postgres://alice:2024:5432/sakila",
		"postgres://alice:hunter2${env:HOST}",
		"postgres://alice:2024${env:HOST}",
		"postgres://alice:${env:PW}2024/sakila",
		"postgres://alice:${env:PW}${env:HOST}/sakila",
		"postgres://bob:pw@alice:hunter2/sakila",
		"postgres://h1:5432,alice:hunter2/sakila",
		"postgres://[::1]:hunter2/sakila",
		"postgres://[::1]hunter2/sakila",
		"postgres://[::1:hunter2/sakila",
		"postgres://alice@2001:db8::/sakila", // pgx needs brackets.
		"mysql://alice:hunter2/sakila",
		"mysql://alice@[::1]hunter2/sakila",
		"mysql://alice@2001:db8::/sakila", // sq would add the port to the address.
		"sqlserver://alice:hunter2?database=sakila",
		"clickhouse://alice:hunter2/sakila",
		"cassandra://alice@2001:db8::/sakila",
		"rqlite://alice:hunter2",
		"databricks://token:hunter2/sql/1.0/warehouses/abc",
		"bigquery://alice:hunter2/sakila",
		"https://alice:hunter2/data.csv",
		"foo://alice:hunter2/sakila",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			require.True(t, location.Parse(drivertype.None, loc).Ambiguous())
			masked := maskedInFull(loc)
			require.Equal(t, masked, location.Parse(drivertype.None, loc).Display())
			require.Equal(t, masked, location.ParseLiteral(drivertype.None, loc).Display())
			require.Equal(t, masked, location.Parse(drivertype.None, loc).Short())
			require.Equal(t, masked, location.ParseLiteral(drivertype.None, loc).Short())
			require.Empty(t, location.Parse(drivertype.None, loc).Stripped())
		})
	}
}

// TestRedact_PlausiblePort verifies that locations similar to those in
// TestRedact_ImplausiblePort are still shown.
func TestRedact_PlausiblePort(t *testing.T) {
	for _, loc := range []string{
		"postgres://alice@db/sakila",
		"postgres://alice@db:5432/sakila",
		"postgres://alice@db:/sakila",
		"postgres://alice@db:${env:PORT}/sakila",
		"postgres://db:${env:PORT}/sakila",
		"postgres://${env:HOST}:${env:PORT}/sakila",
		"postgres://${env:HOSTPORT}/sakila",
		"postgres://alice@db1:5432,db2:5433/sakila",
		"postgres://alice@db1,db2:5433/sakila",
		"postgres://alice@[::1]/sakila",
		"postgres://alice@[::1]:5432/sakila",
		"postgres://alice@[::1]:${env:PORT}/sakila",
		"postgres:///sakila?host=/var/run",
		"bigquery://example.com:my-proj/sakila",
		"bigquery://${env:DOMAIN}:my-proj/sakila",
		"duckdb://:memory:",
		"sqlite3://C:/Users/alice/sakila.db",
		"file://C:/Users/alice/sakila.db",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			require.False(t, location.Parse(drivertype.None, loc).Ambiguous())
			require.Equal(t, loc, location.Parse(drivertype.None, loc).Display())
			require.NotEqual(t, maskedInFull(loc), location.Parse(drivertype.None, loc).Short())
			require.Equal(t, loc, location.Parse(drivertype.None, loc).Stripped())
		})
	}
}

// TestStripSecrets_AmbiguousUserinfo verifies that shell completion isn't
// offered any part of a location that Loc.Display masks in full.
func TestStripSecrets_AmbiguousUserinfo(t *testing.T) {
	for _, loc := range []string{
		"postgres://alice:2024/Winter@db.example/sakila",
		"postgres://alice:2024/Winter%40db.example/sakila",
		"postgres://alice:2024/${env:PW}@db.example/sakila",
	} {
		require.Equal(t, "postgres://xxxxx", location.Parse(drivertype.None, loc).Display())
		require.Empty(t, location.Parse(drivertype.None, loc).Stripped())
	}
}

// TestRedact_HTTPUsername verifies that the username of an HTTP URL is
// masked, since servers such as GitHub accept a token there.
func TestRedact_HTTPUsername(t *testing.T) {
	testCases := []struct {
		loc        string
		wantRedact string
		wantStrip  string
	}{
		{
			loc:        "https://t0ken@example.com/data.csv",
			wantRedact: "https://xxxxx@example.com/data.csv",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			loc:        "HTTPS://t0ken@example.com/data.csv",
			wantRedact: "HTTPS://xxxxx@example.com/data.csv",
			wantStrip:  "HTTPS://example.com/data.csv",
		},
		{
			loc:        "https://t0ken:@example.com/data.csv",
			wantRedact: "https://xxxxx:xxxxx@example.com/data.csv",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			loc:        "https://t0ken:x-oauth-basic@example.com/data.csv?a=1",
			wantRedact: "https://xxxxx:xxxxx@example.com/data.csv?a=xxxxx",
			wantStrip:  "https://example.com/data.csv?a=",
		},
		{
			loc:        "https://t0ken%40corp@example.com/data.csv",
			wantRedact: "https://xxxxx@example.com/data.csv",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			loc:        "https://t0k@en@example.com/data.csv",
			wantRedact: "https://xxxxx@example.com/data.csv",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			loc:        "https://${env:TOKEN}@example.com/data.csv",
			wantRedact: "https://${env:TOKEN}@example.com/data.csv",
			wantStrip:  "https://${env:TOKEN}@example.com/data.csv",
		},
		{
			loc:        "https://${env:USR}:${env:PW}@example.com/data.csv",
			wantRedact: "https://${env:USR}:${env:PW}@example.com/data.csv",
			wantStrip:  "https://${env:USR}:${env:PW}@example.com/data.csv",
		},
		{
			loc:        "https://t0k${env:TOKEN}@example.com/data.csv",
			wantRedact: "https://xxxxx@example.com/data.csv",
			wantStrip:  "https://example.com/data.csv",
		},
		{
			// An '@' in the path or query isn't userinfo.
			loc:        "https://example.com/@alice/data.csv?by=@bob",
			wantRedact: "https://example.com/@alice/data.csv?by=xxxxx",
			wantStrip:  "https://example.com/@alice/data.csv?by=",
		},
		{
			// The username of a database is shown.
			loc:        "postgres://alice@example.com/sakila",
			wantRedact: "postgres://alice@example.com/sakila",
			wantStrip:  "postgres://alice@example.com/sakila",
		},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.wantRedact, location.Parse(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.wantStrip, location.Parse(drivertype.None, tc.loc).Stripped())
			require.NotContains(t, location.Parse(drivertype.None, tc.loc).Short(), "t0k")
		})
	}

	// In a resolved location, text shaped like a placeholder is literal.
	require.Equal(t, "https://xxxxx",
		location.ParseLiteral(drivertype.None, "https://${env:TOKEN}@example.com/data.csv").Display())
}

// TestRedact_ParamWithoutValue verifies that a URL param with no '=' is
// masked, since the whole of it can be a token.
func TestRedact_ParamWithoutValue(t *testing.T) {
	testCases := []struct {
		loc        string
		wantRedact string
		wantStrip  string
	}{
		{
			loc:        "https://example.com/data.csv?s3cret",
			wantRedact: "https://example.com/data.csv?xxxxx",
			wantStrip:  "https://example.com/data.csv?",
		},
		{
			loc:        "https://example.com/data.csv?a=1&s3cret&b=2",
			wantRedact: "https://example.com/data.csv?a=xxxxx&xxxxx&b=xxxxx",
			wantStrip:  "https://example.com/data.csv?a=&&b=",
		},
		{
			loc:        "https://example.com/data.csv?s3cret#top",
			wantRedact: "https://example.com/data.csv?xxxxx#xxxxx",
			wantStrip:  "https://example.com/data.csv?",
		},
		{
			loc:        "https://example.com/data.csv?s3cret#token=s3cret",
			wantRedact: "https://example.com/data.csv?xxxxx#xxxxx",
			wantStrip:  "https://example.com/data.csv?",
		},
		{
			loc:        "clickhouse://alice@db:9000/sakila?s3cret",
			wantRedact: "clickhouse://alice@db:9000/sakila?xxxxx",
			wantStrip:  "clickhouse://alice@db:9000/sakila?",
		},
		{
			// The rest of a password that has an unescaped '&' in it.
			loc:        "sqlserver://db?user id=sa&password=ab&s3cret",
			wantRedact: "sqlserver://db?user id=sa&password=xxxxx&xxxxx",
			wantStrip:  "sqlserver://db?user id=sa&password=&",
		},
		{
			loc:        "https://example.com/data.csv?${env:PARAMS}",
			wantRedact: "https://example.com/data.csv?${env:PARAMS}",
			wantStrip:  "https://example.com/data.csv?${env:PARAMS}",
		},
		{
			loc:        "https://example.com/data.csv?${env:PARAMS}s3cret",
			wantRedact: "https://example.com/data.csv?xxxxx",
			wantStrip:  "https://example.com/data.csv?",
		},
		{
			loc:        "https://example.com/data.csv?a=1&",
			wantRedact: "https://example.com/data.csv?a=xxxxx&",
			wantStrip:  "https://example.com/data.csv?a=&",
		},
		{
			// A '?' can be part of a file's name.
			loc:        "/data/what?xxxxx",
			wantRedact: "/data/what?xxxxx",
			wantStrip:  "/data/what?",
		},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.wantRedact, location.Parse(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.wantStrip, location.Parse(drivertype.None, tc.loc).Stripped())
			require.NotContains(t, location.Parse(drivertype.None, tc.loc).Short(), "s3cret")
		})
	}
}

// TestRedact_ParamWithUserinfo verifies that a param is masked if its value
// is a URL, or part of one, that has its own credentials.
func TestRedact_ParamWithUserinfo(t *testing.T) {
	testCases := []struct {
		loc        string
		wantRedact string
		wantStrip  string
	}{
		{
			loc:        "clickhouse://alice@db:9000/sakila?http_proxy=http%3A%2F%2Fbob%3As3cret%40proxy%3A3128",
			wantRedact: "clickhouse://alice@db:9000/sakila?http_proxy=xxxxx",
			wantStrip:  "clickhouse://alice@db:9000/sakila?http_proxy=",
		},
		{
			loc:        "clickhouse://alice@db:9000/sakila?http_proxy=http://bob:s3cret@proxy:3128&secure=true",
			wantRedact: "clickhouse://alice@db:9000/sakila?http_proxy=xxxxx&secure=true",
			wantStrip:  "clickhouse://alice@db:9000/sakila?http_proxy=&secure=true",
		},
		{
			loc:        "clickhouse://alice@db:9000/sakila?http_proxy=http://bob:s3cret/proxy",
			wantRedact: "clickhouse://alice@db:9000/sakila?http_proxy=xxxxx",
			wantStrip:  "clickhouse://alice@db:9000/sakila?http_proxy=",
		},
		{
			loc:        "clickhouse://alice@db:9000/sakila?http_proxy=${env:PROXY}",
			wantRedact: "clickhouse://alice@db:9000/sakila?http_proxy=${env:PROXY}",
			wantStrip:  "clickhouse://alice@db:9000/sakila?http_proxy=${env:PROXY}",
		},
		{
			loc:        "https://example.com/get?from=https%3a%2f%2fs3cret%40other.com%2fdata.csv",
			wantRedact: "https://example.com/get?from=xxxxx",
			wantStrip:  "https://example.com/get?from=",
		},
		{
			loc:        "https://example.com/get?from=https://bob:s3#cret@other.com/data.csv",
			wantRedact: "https://xxxxx",
		},
		{
			loc:        "https://example.com/get?from=https://other.com:8443/data.csv",
			wantRedact: "https://example.com/get?from=xxxxx",
			wantStrip:  "https://example.com/get?from=",
		},
		{
			loc:        "sqlserver://db:1433?user id=me@corp",
			wantRedact: "sqlserver://xxxxx", // See Loc.Ambiguous.
		},
		{
			loc:        "sqlserver://db?user id=me@corp",
			wantRedact: "sqlserver://db?user id=me@corp",
			wantStrip:  "sqlserver://db?user id=me@corp",
		},
		{
			loc:        "bigquery://p/d?credentials_file=C:/Users/a@b.com/k.json",
			wantRedact: "bigquery://p/d?credentials_file=C:/Users/a@b.com/k.json",
			wantStrip:  "bigquery://p/d?credentials_file=C:/Users/a@b.com/k.json",
		},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.wantRedact, location.Parse(drivertype.None, tc.loc).Display())
			require.Equal(t, tc.wantStrip, location.Parse(drivertype.None, tc.loc).Stripped())
			require.NotContains(t, location.Parse(drivertype.None, tc.loc).Short(), "s3")
		})
	}
}

// TestNoDriver tests locations whose driver isn't known.
// TestUnknownDriver tests the location of a driver that isn't one of sq's own. In sq.yml, that can be
// a wrong name for one that is.
func TestUnknownDriver(t *testing.T) {
	for _, tc := range []struct {
		typ       drivertype.Type
		loc, want string
	}{
		{"sqlite", "/w/a.db?_auth_user=a&_auth_pass=synthetic", "/w/a.db?_auth_user=xxxxx&_auth_pass=xxxxx"},
		{"mssql", "server=h;token=synthetic", "xxxxx"},
		{"mssql", "data source=h;password=synthetic", "xxxxx"},
		{"postgresql", "dbname=x password=synthetic", "xxxxx"},
		{"postgresql", "postgres://alice:synthetic@h/d", "postgres://xxxxx"},
		{"ora", "alice/synthetic@h", "xxxxx"},
		{"sqlite", "/data/x.db", "/data/x.db"},
		{"sqlite", "/data/x.db#password=synthetic", "xxxxx"},
		{"sqlite", "file:/data/x.db&_auth_pass=synthetic", "xxxxx"},
		{"sqlite", `C:\data\x.db;_auth_pass=synthetic`, "xxxxx"},
		{"mariadb", "a:/synthetic@tcp4(h:3306)/d", "xxxxx"},
		{"mariadb", "a:/synthetic?tail@tcp4(h:3306)/d", "xxxxx"},
		{"mariadb", "a:/synthetic@my-net(h:3306)/d", "xxxxx"},
		{"mariadb", "a:/synthetic%40/d", "xxxxx"},
		{"ora", "/data/jdbc:oracle:thin:alice/synthetic@h:1521:orcl", "xxxxx"},
		{"jdbc", "jdbc:sqlserver://h:1;synthetic", "xxxxx"},
		// These can be paths, but the name of the driver is probably wrong.
		{"myxml", "/data/me@home.xml", "xxxxx"},
		{"myxml", "/data/year=2026/a.xml", "xxxxx"},
		{"myxml", "https://h/a.xml?token=synthetic", "https://h/a.xml?token=xxxxx"},
	} {
		for _, loc := range []location.Loc{location.Parse(tc.typ, tc.loc), location.ParseLiteral(tc.typ, tc.loc)} {
			require.Equal(t, tc.want, loc.Display(), tc.loc)
			for _, got := range []string{loc.String(), loc.Short(), loc.Stripped()} {
				require.NotContains(t, got, "synthetic", tc.loc)
			}
		}
	}
}

func TestNoDriver(t *testing.T) {
	for _, tc := range []struct{ loc, want, wantShort string }{
		{"@stdin", "@stdin", "@stdin"},
		{"/data/me@home.csv", "/data/me@home.csv", "me@home.csv"},
		{"/data/year=2026/a.csv", "/data/year=2026/a.csv", "a.csv"},
		{"./year=2026/a.csv", "./year=2026/a.csv", "a.csv"},
		{"me@home.csv", "me@home.csv", "me@home.csv"},
		{"C:/data/a.csv", "C:/data/a.csv", "a.csv"},
		{"/data/x.db?mode=ro", "/data/x.db?mode=xxxxx", "x.db"},
		{"sqlite3:///data/x.db?_auth_pass=pw&mode=ro", "sqlite3:///data/x.db?_auth_pass=xxxxx&mode=ro", "x.db"},
		{"foo://h:1/a.csv", "foo://h:1/a.csv", "a.csv"},
		{"foo://h/a.csv?x=y#z", "foo://h/a.csv?x=xxxxx#xxxxx", "a.csv"},
		{"foo://alice@h/a.csv", "xxxxx", "xxxxx"},
		{"foo://h:pw/a.csv", "xxxxx", "xxxxx"},
		{"foo://h/d;password=pw", "xxxxx", "xxxxx"},
		{"foo://h/d;token=pw", "xxxxx", "xxxxx"},
		{"year=2026/a.csv", "xxxxx", "xxxxx"},
		{"reports/me@home.csv", "xxxxx", "xxxxx"},
		{"C:/data/me@home.csv", "C:/data/me@home.csv", "me@home.csv"},
		{"C:/pw@tcp(h:3306)/d", "xxxxx", "xxxxx"},
		{"C:/pw@tcp4(h:3306)/d", "xxxxx", "xxxxx"},
		{`C:\pw@tcp6(h:3306)/d`, "xxxxx", "xxxxx"},
		{"C:/pw@(h:3306)/d", "xxxxx", "xxxxx"},
		{"C:/pw?tail@tcp4(h:3306)/d", "xxxxx", "xxxxx"},
		{"C:/pw@my-net(h:3306)/d", "xxxxx", "xxxxx"},
		{"/data/x.db#password=pw", "xxxxx", "xxxxx"},
		{"alice/pw@h:1521/d", "xxxxx", "xxxxx"},
		{"alice:pw@tcp(h:3306)/d", "xxxxx", "xxxxx"},
		{"host=h password=pw", "xxxxx", "xxxxx"},
		{"/data/password=pw", "xxxxx", "xxxxx"},
	} {
		for _, loc := range []location.Loc{
			location.Parse(drivertype.None, tc.loc), location.ParseLiteral(drivertype.None, tc.loc),
		} {
			require.Equal(t, tc.want, loc.Display(), tc.loc)
			require.Equal(t, tc.wantShort, loc.Short(), tc.loc)
		}
	}

	for _, text := range []string{
		`vertica://alice@db.example.com/sales?sslmode=require#password=synthetic`,
		`vertica://alice@db.example.com/sales?sslmode=require#x&foo=bar;token=synthetic`,
		`vertica://alice@db.example.com/sales?sslmode=require#password=synthetic#gh&foo=bar`,
		`vertica://alice@db.example.com/sales?foo#x#token=synthetic#cd`,
		`vertica://alice@db.example.com/sales?foo#bar=1#token=synthetic`,
		`rqlites://host/data?password=synthetic#cd`,
		`rqlites://host/data?sslmode=require#x&password=synthetic`,
		`rqlites://host/data#section?token=synthetic`,
		`token=synthetic`,
		`Access_Token=synthetic;Server=db.example`,
		`Server=db.example;TOKEN=synthetic/part;access_token=example;Database=sq`,
		`Server=db;token=synthetic first&second value;access_token=synthetic third value;Database=sq`,
		`token=example part=synthetic;Server=db`,
		`Server=db;token=aaa&part=synthetic;Database=sq`,
		`Server=db;token=aaa&access_token="synthetic;part=tail";Database=sq`,
		`Server=db&token=aaa&Application Name="report;preview"&access_token=synthetic`,
		`host=db.example access_token='synthetic part' dbname=sq`,
		`host=db application_name=R&D token=synthetic`,
		`Server=db&Application Name=R&D&token=synthetic&access_token=example`,
		`token=synthetic value&Application Name=report`,
		`Server=db.example;token={synthetic;part};access_token="example;part";Database=sq`,
		`Server=db;token={synthetic}};tail};Application Name={report}};token=preview};access_token="example"";tail"`,
		`Server=db;token=synthetic;Application Name="report/preview";access_token=example`,
		`Server=db;Password={synthetic;tail};Application Name="report/preview";token=example`,
		`host=db password=synthetic;suffix application_name='report/preview'`,
		`application_name=report;batch=nightly host=db password=synthetic`,
		`host=db application_name="report password=synthetic"`,
		`host=db dbname='reports'password=synthetic`,
		`Server=db;App Name='report;Password=synthetic'`,
		`DSN="reader:synthetic/part@tcp(localhost:3306)/reports"`,
		`DSN="alice@example.com:synthetic/part@tcp(db:3306)/reports"`,
		`URL="https://example.test/report;access_token=synthetic"`,
		`URL="https://db/report;token=${env:TOKEN}?access_token=synthetic&mode=ro#top"`,
		`Server=db;Url="https://example.test/reports;password=synthetic"`,
		`password=synthetic;suffix host=db application_name='report/preview'`,
		`host=db connect_timeout=10 password=synthetic;part&more=tail dbname=sq`,
		`host=db password=synthetic\ tail application_name='report/preview'`,
		`host=db password=synthetic\\ application_name='report/preview' access_token=example`,
		`Server=tcp:db;App Name="owner@company/report";Password=synthetic`,
		`Database=report period=Q4;Server=db;Password=synthetic`,
		`Server=db;App Name="report password=preview/private";Password="synthetic; suffix"`,
		`Server=db;App Name="report/preview";Url="https://reader:synthetic@db/path?token=example"`,
		`Url="jdbc:sqlserver://db;databaseName=sq;password=synthetic"`,
		`Server=db;App Name="report/preview";Invalid;Password="synthetic; suffix"`,
		`host=db password='synthetic value`,
		`Server=db;Database=sq&token=synthetic`,
		`Server=db;token="synthetic"&access_token=other`,
		`token="synthetic part=tail"`,
		`host=db token={synthetic part=tail} dbname=sq`,
		`Workstation ID="reports/preview";token=synthetic`,
		`;Server=db;Password=synthetic value;Database=sq`,
		`App Name="report/preview";Password="synthetic;more"`,
		`token=synthetic;Server=db;App Name="a/b"`,
		`Server=${env:DB_HOST};token=${file:/run/secrets/token};access_token=synthetic${env:DB_TOKEN}`,
		`Server=db;token={${env:TOKEN}}};synthetic tail};Application Name={report}`,
		`Server=db;Application Name={report token=preview;access_token=example};Database=sq;token=synthetic`,
		`host=db application_name='report; token=preview' access_token=synthetic dbname=sq`,
		`host=/tmp/socket dbname=reports password=synthetic`,
		`Setting=custom;Server=/tmp/socket;token=synthetic;Database=sq`,
		`Application Name="quarterly";Log Path=/var/report;token=synthetic;Server=db`,
		`https://example.test/report;token=summary.csv?access_token=synthetic`,
		`a:/synthetic@tcp(localhost:3306)/db`,
		`a:/synthetic@unix(/tmp/mysql(test).sock)/db`,
		`A:/synthetic@unix(/tmp/mysql.sock)/db`,
		`alice:synthetic@tcp(localhost:3306)/db`,
		`alice:synthetic/tail@tcp(localhost:3306)/db`,
		`alice:synthetic/part?tail#end:@tcp(localhost:3306)/db?token=synthetic#tail&time_zone=UTC`,
		`alice:synthetic?part#tail/end@unix(/tmp/mysql.sock)/db?token=synthetic`,
		`alice:synthetic/part@/db?token=synthetic`,
		`alice:synthetic/part@tcp/db`,
		`app=reader:synthetic/part@tcp/db`,
		`app=reader:synthetic/part?token=synthetic@tcp/db`,
		`app=reader:synthetic/part;more@tcp/db`,
		`alice:synthetic/part@unix/db`,
		`sqlite:synthetic/part@/db`,
		`sqlite3:synthetic/part@tcp/db`,
		`duckdb:synthetic/part@tcp(localhost:3306)/db`,
		`mysql://alice:synthetic%2Ftail@localhost:3306/db`,
		`mysqll://alice:synthetic@localhost:3306/db`,
		`alice@example.com:synthetic/part@tcp(db:3306)/reports`,
		`Server=example.test;Password=synthetic:part/tail@tcp/report;Database=orders`,
		`Server=db.example:3306;Password=synthetic/path@tcp/db;Database=orders`,
		`Server=db.example:3306;Token=synthetic/path@tcp/db`,
		`Server=db.example:3306;Token=synthetic@tcp/db`,
		`C:/exports/actor@tcp/report.csv?token=synthetic`,
		`C:/exports/actor@tcp()/report.csv?token=synthetic`,
		`sqlite3:C:/exports/actor@tcp(backup)/report.db?_auth_pass=synthetic`,
		`duckdb:/exports/actor@tcp(backup)/report.db?token=synthetic&mode=ro`,
		`sqlite3:..\exports/actor@tcp(backup)/report.db?_auth_pass=synthetic`,
		`sqlite3:exports/batch:2026@team.db?_auth_pass=synthetic`,
		`postgresql://alice:synthetic@localhost/password=reporting?sslpassword=synthetic`,
	} {
		for _, loc := range []location.Loc{
			location.Parse(drivertype.None, text), location.ParseLiteral(drivertype.None, text),
		} {
			for _, got := range []string{loc.Display(), loc.String(), loc.Short(), loc.Stripped()} {
				require.NotContains(t, got, "synthetic", text)
			}
		}
	}
}
