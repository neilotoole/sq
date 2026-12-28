package location_test

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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

func TestFilename(t *testing.T) {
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
		// Malformed scheme that fails Parse.
		{loc: "sqlite3:/path/to/sakila.db", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got, err := location.Filename(tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestTypeOf(t *testing.T) {
	testCases := []struct {
		loc  string
		want location.Type
	}{
		{loc: "@stdin", want: location.TypeStdin},
		{loc: "postgres://sakila:p_ssW0rd@localhost/sakila", want: location.TypeSQL},
		{loc: "sqlite3:///path/to/sakila.db", want: location.TypeSQL},
		{loc: "http://acme.com/data.csv", want: location.TypeHTTP},
		{loc: "https://acme.com/data.csv", want: location.TypeHTTP},
		{loc: "HTTP://acme.com/data.csv", want: location.TypeHTTP},
		{loc: "hTtPs://acme.com/data.csv", want: location.TypeHTTP},
		{loc: "http:data.csv", want: location.TypeFile},
		{loc: "/path/to/data.xlsx", want: location.TypeFile},
		{loc: "relative/data.csv", want: location.TypeFile},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.want, location.TypeOf(tc.loc))
		})
	}
}

func TestParse_HTTPInvalidPortOmitsCredentials(t *testing.T) {
	const sig = "SqRemoteCanary1816"
	const oversizedPort = "999999999999999999999999"
	loc := "hTtPs://example.test:" + oversizedPort + "/data.csv?sig=" + sig
	_, err := location.Parse(loc)
	require.ErrorIs(t, err, strconv.ErrRange)
	require.ErrorContains(t, err, "invalid HTTP port")
	require.NotContains(t, err.Error(), oversizedPort)
	require.NotContains(t, err.Error(), sig)
}

func TestType_IsURL(t *testing.T) {
	require.True(t, location.Type(location.TypeHTTP).IsURL())
	require.True(t, location.Type(location.TypeSQL).IsURL())
	require.False(t, location.Type(location.TypeFile).IsURL())
	require.False(t, location.Type(location.TypeStdin).IsURL())
	require.False(t, location.Type(location.TypeUnknown).IsURL())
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
		require.True(t, location.HasAmbiguousUserinfo(loc))
		require.Equal(t, "xxxxx", location.Short(loc))
		require.Equal(t, "xxxxx", location.ShortLiteral(loc))
		require.Equal(t, "xxxxx", location.Redact(loc))
		require.Equal(t, "xxxxx", location.RedactLiteral(loc))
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
		require.False(t, location.HasAmbiguousUserinfo(loc), loc)
		require.NotEqual(t, "xxxxx", location.Short(loc), loc)
		require.NotEqual(t, "xxxxx", location.Redact(loc), loc)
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
		{loc: "rqlites://host/data?token=p_ssW0rd", want: "rqlites://host/data?token=xxxxx"},
		{loc: "rqlites://host/data?token=ab;p_ssW0rd", want: "rqlites://host/data?token=xxxxx"},
		{loc: "rqlites://alice:pw=p_ssW0rd@db/sakila", want: "rqlites://alice:xxxxx@db/sakila"},
		{loc: "rqlites://host/data?caption=a?token=b", want: "rqlites://host/data?caption=a?token=b"},
		// An ODBC-style string containing a URL is not a URL.
		{loc: "Server=host;Password=p_ssW0rd/x;Url=http://x", want: "Server=host;Password=xxxxx;Url=http://x"},
		{loc: "postgres://sakila:p_ssW0rd@localhost:5432/sakila", want: "sakila@localhost:5432/sakila"},
		{loc: "mysql://sakila:p_ssW0rd@localhost:3306/sakila", want: "sakila@localhost:3306/sakila"},
		{loc: "oracle://sakila:p_ssW0rd@localhost:1521/sakila", want: "sakila@localhost:1521/sakila"},
		{loc: "rqlite://sakila:p_ssW0rd@localhost:4001", want: "sakila@localhost:4001"},
		{loc: "rqlite://sakila:p_ssW0rd@localhost:4001?tls=true", want: "sakila@localhost:4001"},
		{loc: "rqlite://localhost:4001", want: "localhost:4001"},
		{loc: "rqlite://sakila:p_ssW0rd@localhost:4001?level=strong", want: "sakila@localhost:4001"},
		// rqlite that fails url.ParseRequestURI: best-effort redaction, no leak.
		{loc: "rqlite://alice:secret@[::1", want: "xxxxx"},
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
		{loc: "rqlites://alice:secret@host:4001", want: "rqlites://alice:xxxxx@host:4001"},
		{loc: "mysqlx://bob:hunter2@host:33060", want: "mysqlx://bob:xxxxx@host:33060"},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got := location.Short(tc.loc)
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

func TestShort_NonURLTokenAssignments(t *testing.T) {
	testCases := []struct {
		name        string
		loc         string
		want        string
		wantLiteral string
	}{
		{
			name: "standalone token",
			loc:  "token=synthetic",
			want: "token=xxxxx",
		},
		{
			name: "leading access token",
			loc:  "Access_Token=synthetic;Server=db.example",
			want: "Access_Token=xxxxx;Server=db.example",
		},
		{
			name: "semicolon-separated tokens",
			loc:  "Server=db.example;TOKEN=synthetic/part;access_token=example;Database=sq",
			want: "Server=db.example;TOKEN=xxxxx;access_token=xxxxx;Database=sq",
		},
		{
			name: "unquoted multiword tokens",
			loc:  "Server=db;token=synthetic first&second value;access_token=synthetic third value;Database=sq",
			want: "Server=db;token=xxxxx;access_token=xxxxx;Database=sq",
		},
		{
			name: "leading token with a space",
			loc:  "token=abc def;Server=db",
			want: "token=xxxxx;Server=db",
		},
		{
			name: "leading token containing a space and assignment",
			loc:  "token=example part=synthetic;Server=db",
			want: "token=xxxxx;Server=db",
		},
		{
			name: "ampersand assignment inside a semicolon-delimited token",
			loc:  "Server=db;token=aaa&part=synthetic;Database=sq",
			want: "Server=db;token=xxxxx;Database=sq",
		},
		{
			name: "quoted token after an ambiguous ampersand",
			loc:  `Server=db;token=aaa&access_token="synthetic;part=tail";Database=sq`,
			want: "Server=db;token=xxxxx;Database=sq",
		},
		{
			name: "semicolon inside an ampersand-delimited label",
			loc:  `Server=db&token=aaa&Application Name="report;preview"&access_token=synthetic`,
			want: `Server=db&token=xxxxx&Application Name="report;preview"&access_token=xxxxx`,
		},
		{
			name: "space-separated fields with a quoted token",
			loc:  "host=db.example access_token='synthetic part' dbname=sq",
			want: "host=db.example access_token=xxxxx dbname=sq",
		},
		{
			name:        "ampersand inside a space-separated value",
			loc:         "token='${env:TOKEN}' host=db application_name=R&D",
			want:        "token='${env:TOKEN}' host=db application_name=R&D",
			wantLiteral: "token=xxxxx host=db application_name=R&D",
		},
		{
			name: "ampersand inside a space-separated value before another field",
			loc:  "host=db application_name=R&D token=synthetic",
			want: "host=db application_name=R&D token=xxxxx",
		},
		{
			name: "ampersand-separated assignments with a literal ampersand",
			loc:  "Server=db&Application Name=R&D&token=synthetic&access_token=example",
			want: "Server=db&Application Name=R&D&token=xxxxx&access_token=xxxxx",
		},
		{
			name: "ampersand before a multiword key",
			loc:  "token=synthetic value&Application Name=report",
			want: "token=xxxxx&Application Name=report",
		},
		{
			name: "delimiters inside token values",
			loc:  `Server=db.example;token={synthetic;part};access_token="example;part";Database=sq`,
			want: "Server=db.example;token=xxxxx;access_token=xxxxx;Database=sq",
		},
		{
			name: "escaped braces and quotes inside fields",
			loc: `Server=db;token={synthetic}};tail};Application Name={report}};token=preview};` +
				`access_token="example"";tail";label='test\';token=preview'`,
			want: `Server=db;token=xxxxx;Application Name={report}};token=preview};` +
				`access_token=xxxxx;label='test\';token=preview'`,
		},
		{
			name: "slash inside a quoted field",
			loc:  `Server=db;token=synthetic;Application Name="report/preview";access_token=example`,
			want: `Server=db;token=xxxxx;Application Name="report/preview";access_token=xxxxx`,
		},
		{
			name: "quoted password before a quoted field with a slash",
			loc:  `Server=db;Password={synthetic;tail};Application Name="report/preview";token=example`,
			want: `Server=db;Password=xxxxx;Application Name="report/preview";token=xxxxx`,
		},
		{
			name: "semicolon inside a PostgreSQL password",
			loc:  `host=db password=synthetic;suffix application_name='report/preview'`,
			want: `host=db password=xxxxx application_name='report/preview'`,
		},
		{
			name: "punctuation before PostgreSQL fields",
			loc:  "application_name=report;batch=nightly host=db password=synthetic",
			want: "application_name=report;batch=nightly host=db password=xxxxx",
		},
		{
			name: "PostgreSQL double quote is literal",
			loc:  `host=db application_name="report password=synthetic"`,
			want: `host=db application_name="report password=xxxxx`,
		},
		{
			name: "PostgreSQL adjacent fields",
			loc:  `host=db dbname='reports'password=synthetic`,
			want: `host=db dbname='reports'password=xxxxx`,
		},
		{
			name: "ADO single quote is literal",
			loc:  `Server=db;App Name='report;Password=synthetic'`,
			want: `Server=db;App Name='report;Password=xxxxx`,
		},
		{
			name: "native MySQL password with slash in a field",
			loc:  `DSN="reader:synthetic/part@tcp(localhost:3306)/reports"`,
			want: `DSN="reader:xxxxx@tcp(localhost:3306)/reports"`,
		},
		{
			name: "embedded MySQL email username",
			loc:  `DSN="alice@example.com:synthetic/part@tcp(db:3306)/reports"`,
			want: `DSN="alice@example.com:xxxxx@tcp(db:3306)/reports"`,
		},
		{
			name: "token in an embedded URL path",
			loc:  `URL="https://example.test/report;access_token=synthetic"`,
			want: `URL="https://example.test/report;access_token=xxxxx"`,
		},
		{
			name:        "embedded URL path and query tokens",
			loc:         `URL="https://db/report;token=${env:TOKEN}?access_token=synthetic&mode=ro#top"`,
			want:        `URL="https://db/report;token=${env:TOKEN}?access_token=xxxxx&mode=ro#top"`,
			wantLiteral: `URL="https://db/report;token=xxxxx?access_token=xxxxx&mode=ro#top"`,
		},
		{
			name: "password in an embedded URL path",
			loc:  `Server=db;Url="https://example.test/reports;password=synthetic"`,
			want: `Server=db;Url="https://example.test/reports;password=xxxxx"`,
		},
		{
			name: "PostgreSQL password before the first space",
			loc:  `password=synthetic;suffix host=db application_name='report/preview'`,
			want: `password=xxxxx host=db application_name='report/preview'`,
		},
		{
			name: "semicolon and ampersand in a PostgreSQL password",
			loc:  `host=db connect_timeout=10 password=synthetic;part&more=tail dbname=sq`,
			want: `host=db connect_timeout=10 password=xxxxx dbname=sq`,
		},
		{
			name: "escaped space inside a PostgreSQL password",
			loc:  `host=db password=synthetic\ tail application_name='report/preview'`,
			want: `host=db password=xxxxx application_name='report/preview'`,
		},
		{
			name: "escaped backslash before the next PostgreSQL field",
			loc:  `host=db password=synthetic\\ application_name='report/preview' access_token=example`,
			want: `host=db password=xxxxx application_name='report/preview' access_token=xxxxx`,
		},
		{
			name: "server and application name resemble userinfo across fields",
			loc:  `Server=tcp:db;App Name="owner@company/report";Password=synthetic`,
			want: `Server=tcp:db;App Name="owner@company/report";Password=xxxxx`,
		},
		{
			name: "space and equals sign inside a SQL Server database name",
			loc:  "Database=report period=Q4;Server=db;Password=synthetic",
			want: "Database=report period=Q4;Server=db;Password=xxxxx",
		},
		{
			name: "password text inside an application name",
			loc:  `Server=db;App Name="report password=preview/private";Password="synthetic; suffix"`,
			want: `Server=db;App Name="report password=preview/private";Password=xxxxx`,
		},
		{
			name: "inline credentials within a field",
			loc:  `Server=db;App Name="report/preview";Url="https://reader:synthetic@db/path?token=example"`,
			want: `Server=db;App Name="report/preview";Url="https://reader:xxxxx@db/path?token=xxxxx"`,
		},
		{
			name: "password in a JDBC URL field",
			loc:  `Url="jdbc:sqlserver://db;databaseName=sq;password=synthetic"`,
			want: `Url="jdbc:sqlserver://db;databaseName=sq;password=xxxxx"`,
		},
		{
			name: "unparsed fields after a quoted path",
			loc:  `Server=db;App Name="report/preview";Invalid;Password="synthetic; suffix"`,
			want: "xxxxx",
		},
		{
			name: "unterminated password",
			loc:  `host=db password='synthetic value`,
			want: "xxxxx",
		},
		{
			name: "mixed separators",
			loc:  `Server=db;Database=sq&token=synthetic`,
			want: `Server=db;Database=sq&token=xxxxx`,
		},
		{
			name: "mixed separators after a quoted token",
			loc:  `Server=db;token="synthetic"&access_token=other`,
			want: `Server=db;token=xxxxx&access_token=xxxxx`,
		},
		{
			name: "assignment inside a quoted token",
			loc:  `token="synthetic part=tail"`,
			want: `token=xxxxx`,
		},
		{
			name: "assignment inside a braced token",
			loc:  `host=db token={synthetic part=tail} dbname=sq`,
			want: `host=db token=xxxxx dbname=sq`,
		},
		{
			name: "workstation path before token",
			loc:  `Workstation ID="reports/preview";token=synthetic`,
			want: `Workstation ID="reports/preview";token=xxxxx`,
		},
		{
			name: "leading separator",
			loc:  `;Server=db;Password=synthetic value;Database=sq`,
			want: `;Server=db;Password=xxxxx;Database=sq`,
		},
		{
			name: "quoted path in first field",
			loc:  `App Name="report/preview";Password="synthetic;more"`,
			want: `App Name="report/preview";Password=xxxxx`,
		},
		{
			name: "multiword key after leading token",
			loc:  `token=synthetic;Server=db;App Name="a/b"`,
			want: `token=xxxxx;Server=db;App Name="a/b"`,
		},
		{
			name:        "password placeholder before a quoted path",
			loc:         `host=db password='${env:DB_PASS}' application_name='report/preview'`,
			want:        `host=db password='${env:DB_PASS}' application_name='report/preview'`,
			wantLiteral: `host=db password=xxxxx application_name='report/preview'`,
		},
		{
			name:        "whole and partial placeholders",
			loc:         "Server=${env:DB_HOST};token=${file:/run/secrets/token};access_token=synthetic${env:DB_TOKEN}",
			want:        "Server=${env:DB_HOST};token=${file:/run/secrets/token};access_token=xxxxx",
			wantLiteral: "Server=${env:DB_HOST};token=xxxxx;access_token=xxxxx",
		},
		{
			name:        "quoted and braced placeholders",
			loc:         `Server=db;token='${env:DB_TOKEN}';access_token="${env:ACCESS_TOKEN}";token={${env:BRACED_TOKEN}}`,
			want:        `Server=db;token='${env:DB_TOKEN}';access_token="${env:ACCESS_TOKEN}";token={${env:BRACED_TOKEN}}`,
			wantLiteral: "Server=db;token=xxxxx;access_token=xxxxx;token=xxxxx",
		},
		{
			name:        "braced placeholder before another braced field",
			loc:         "Server=db;token={${env:TOKEN}};Application Name={report};Database=sq",
			want:        "Server=db;token={${env:TOKEN}};Application Name={report};Database=sq",
			wantLiteral: "Server=db;token=xxxxx;Application Name={report};Database=sq",
		},
		{
			name: "escaped brace after a placeholder",
			loc:  "Server=db;token={${env:TOKEN}}};synthetic tail};Application Name={report}",
			want: "Server=db;token=xxxxx;Application Name={report}",
		},
		{
			name: "token text inside an unrelated braced field",
			loc:  "Server=db;Application Name={report token=preview;access_token=example};Database=sq;token=synthetic",
			want: "Server=db;Application Name={report token=preview;access_token=example};Database=sq;token=xxxxx",
		},
		{
			name: "token text inside an unrelated quoted field",
			loc:  "host=db application_name='report; token=preview' access_token=synthetic dbname=sq",
			want: "host=db application_name='report; token=preview' access_token=xxxxx dbname=sq",
		},
		{
			name: "filename",
			loc:  "report;token=summary.csv",
			want: "report;token=summary.csv",
		},
		{
			name: "filename starting with database",
			loc:  "database=annual report.csv",
			want: "database=annual report.csv",
		},
		{
			name: "filename starting with host",
			loc:  "host=west;report.csv",
			want: "host=west;report.csv",
		},
		{
			name: "filename with a connection key in the directory and token text",
			loc:  "application_name=reports/annual;token=summary.csv",
			want: "annual;token=summary.csv",
		},
		{
			name: "explicit path with a braced directory and token text",
			loc:  "./year={2026/12};token=summary.csv",
			want: "12};token=summary.csv",
		},
		{
			name: "ambiguous braced field before a token",
			loc:  "year={2026/12};token=summary.csv",
			want: "year={2026/12};token=xxxxx",
		},
		{
			name: "filename with a space before token",
			loc:  "weekly report token=summary.csv",
			want: "weekly report token=summary.csv",
		},
		{
			name: "relative path",
			loc:  "reports/archive;access_token=summary.csv",
			want: "archive;access_token=summary.csv",
		},
		{
			name: "relative path with an equals sign in the directory",
			loc:  filepath.Join("year=2026", "archive;token=summary.csv"),
			want: "archive;token=summary.csv",
		},
		{
			name: "relative path resembling PostgreSQL fields",
			loc:  filepath.Join("year=2026", "month=12 report=annual.csv"),
			want: "month=12 report=annual.csv",
		},
		{
			name: "PostgreSQL socket path",
			loc:  "host=/tmp/socket dbname=reports password=synthetic",
			want: "host=/tmp/socket dbname=reports password=xxxxx",
		},
		{
			name: "relative path with semicolon-separated assignments in the directory",
			loc:  "year=2026;month=12/archive;token=summary.csv",
			want: "archive;token=summary.csv",
		},
		{
			name: "relative path resembling a braced assignment",
			loc:  filepath.Join("year={2026", "12};report.csv"),
			want: "12};report.csv",
		},
		{
			name: "relative path with braces and token text in the filename",
			loc:  filepath.Join("year={2026", "12};report;token=summary.csv"),
			want: "12};report;token=summary.csv",
		},
		{
			name: "relative path resembling a quoted assignment",
			loc:  filepath.Join("archive='2026", "report.csv'"),
			want: "report.csv'",
		},
		{
			name: "relative path with a connection key in the directory",
			loc:  filepath.Join("server=reports", "annual;summary.csv"),
			want: "annual;summary.csv",
		},
		{
			name: "connection field with a path value",
			loc:  "Setting=custom;Server=/tmp/socket;token=synthetic;Database=sq",
			want: "socket;token=xxxxx;Database=sq",
		},
		{
			name: "quoted field before an unquoted path and token",
			loc:  `Application Name="quarterly";Log Path=/var/report;token=synthetic;Server=db`,
			want: "report;token=xxxxx;Server=db",
		},
		{
			name: "HTTP URL",
			loc:  "https://example.test/report;token=summary.csv?access_token=synthetic",
			want: "report;token=summary.csv",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantLiteral == "" {
				tc.wantLiteral = tc.want
			}
			t.Run("template", func(t *testing.T) {
				require.Equal(t, tc.want, location.Short(tc.loc))
			})
			t.Run("literal", func(t *testing.T) {
				require.Equal(t, tc.wantLiteral, location.ShortLiteral(tc.loc))
			})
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
			loc:  "rqlites://host/data?token=${keyring:demo}",
			want: "rqlites://host/data?token=${keyring:demo}",
		},
		{
			loc:  "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
			want: "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
		},
		{
			loc:  "rqlites://host/data?password=${keyring:demo}#section",
			want: "rqlites://host/data?password=xxxxx",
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
			want: "alice@db/999900000000009999",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got := location.Short(tc.loc)
			require.NotContains(t, got, "hunter2", "Short must not echo passwords")
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseUnknownSchemeRedaction(t *testing.T) {
	// Parse must not echo inline passwords in error messages for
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
			_, err := location.Parse(tc.loc)
			require.Error(t, err)
			require.NotContains(t, err.Error(), tc.password,
				"Parse must not echo inline passwords on unknown schemes")
			require.Contains(t, err.Error(), "xxxxx",
				"Parse should mask the location")
		})
	}
}

func TestParseRqliteMalformedRedaction(t *testing.T) {
	// Malformed IPv6 bracket: url.ParseRequestURI rejects it, and the
	// error must not echo the inline password.
	_, err := location.Parse("rqlite://alice:secret@[::1")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
	require.Contains(t, err.Error(), "xxxxx")
}

// TestParseErrorRedaction covers malformed locations whose inline
// password leaked into Parse's error, or past Redact and RedactLiteral,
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
		t.Run(tu.Name(location.RedactLiteral(loc)), func(t *testing.T) {
			_, err := location.Parse(loc)
			require.Error(t, err)
			require.NotContains(t, err.Error(), password)
			require.NotContains(t, location.Redact(loc), password)
			require.NotContains(t, location.RedactLiteral(loc), password)
		})
	}
}

// TestParse_ErrorOmitsLocation verifies that a Parse error shows no part of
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
				_, err := location.Parse(loc)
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
		"sqlserver://alice:1234#s3cret@db/sakila",
		"rqlite://alice:1234#s3cret@db/sakila",
		"file://alice/s3cret@db/sakila",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			_, err := location.Parse(loc)
			require.Error(t, err)
			for _, s := range []string{"s3cret", "pa55", "%zz", "sakila"} {
				require.NotContains(t, err.Error(), s)
			}
		})
	}
}

// TestParse_ErrorReason verifies that a Parse error, which doesn't show the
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
			_, err := location.Parse(tc.loc)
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
		// Non-secrets, including near-misses.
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
			name: "benign fragment after non-secret query param preserved",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2&mode=ro#frag",
			want: "sqlite3:///data/app.db?_auth_pass=&mode=ro#frag",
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
			require.Equal(t, tc.want, location.StripSecrets(tc.loc))
		})
	}
}

// TestRedact_SecretQueryParams verifies that Redact masks the values of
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
			want: "sqlite3:///data/app.db?_auth_pass=xxxxx",
		},
		{
			name: "sqlite3 benign fragment after non-secret query param preserved",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2&mode=ro#frag",
			want: "sqlite3:///data/app.db?_auth_pass=xxxxx&mode=ro#frag",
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
			want: "https://acme.com/data.csv?token=xxxxx&format=csv",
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
			// rqlites:// is unknown to dburl, so Redact takes the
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
			want: "rqlites://host/data#section?token=xxxxx",
		},
		{
			name: "query-shaped path unchanged in fallback",
			loc:  "rqlites://host/report;token=summary.csv",
			want: "rqlites://host/report;token=summary.csv",
		},
		{
			// By URL rules, the only key is "caption".
			name: "query-shaped value unchanged in fallback",
			loc:  "rqlites://host/data?caption=section?token=overview",
			want: "rqlites://host/data?caption=section?token=overview",
		},
		{
			name: "placeholder password query value and hash tail masked in fallback",
			loc:  "rqlites://host/data?password=${keyring:demo}#section",
			want: "rqlites://host/data?password=xxxxx",
		},
		{
			name: "placeholder password query value and benign fragment kept in fallback",
			loc:  "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
			want: "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
		},
		{
			name: "secret query value with semicolon masked whole in fallback",
			loc:  "rqlites://host/data?token=ab;cd12",
			want: "rqlites://host/data?token=xxxxx",
		},
		{
			name: "password= in userinfo password keeps host in fallback",
			loc:  "rqlites://alice:pw=abc@db/sakila",
			want: "rqlites://alice:xxxxx@db/sakila",
		},
		{
			name: "password= in path masked in fallback",
			loc:  "rqlites://host/x;password=abc12",
			want: "rqlites://host/x;password=xxxxx",
		},
		{
			// A URL inside a field doesn't make the string a URL.
			name: "odbc string containing a URL masks the whole password",
			loc:  "Server=host;Password=ab/cd12;Url=http://x",
			want: "Server=host;Password=xxxxx;Url=http://x",
		},
		{
			name: "odbc string containing a URL masks a secret key",
			loc:  "Server=host;Password=hunter2;token=abc12;Url=http://x",
			want: "Server=host;Password=xxxxx;token=xxxxx;Url=http://x",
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
			name: "placeholder userinfo password still masked",
			loc:  "postgres://alice:${keyring:pg-prod}@localhost/sakila?sslmode=require",
			want: "postgres://alice:xxxxx@localhost/sakila?sslmode=require",
		},
		{
			name: "placeholder in non-secret position untouched",
			loc:  "postgres://alice@localhost/sakila?application_name=${env:APP}",
			want: "postgres://alice@localhost/sakila?application_name=${env:APP}",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, location.Redact(tc.loc))
		})
	}
}

func TestRedact_SchemelessMySQL(t *testing.T) {
	testCases := []struct {
		loc  string
		want string
	}{
		{
			loc:  "a:/sample@tcp(localhost:3306)/db",
			want: "a:xxxxx@tcp(localhost:3306)/db",
		},
		{
			loc:  "a:/sample@unix(/tmp/mysql(test).sock)/db",
			want: "a:xxxxx@unix(/tmp/mysql(test).sock)/db",
		},
		{
			loc:  "A:/sample@unix(/tmp/mysql.sock)/db",
			want: "A:xxxxx@unix(/tmp/mysql.sock)/db",
		},
		{
			loc:  "alice:SECRET@tcp(localhost:3306)/db",
			want: "alice:xxxxx@tcp(localhost:3306)/db",
		},
		{
			loc:  "alice:SECRET/tail@tcp(localhost:3306)/db",
			want: "alice:xxxxx@tcp(localhost:3306)/db",
		},
		{
			loc:  "alice:synthetic/part?tail#end:@tcp(localhost:3306)/db?token=sample#tail&time_zone=UTC",
			want: "alice:xxxxx@tcp(localhost:3306)/db?token=xxxxx&time_zone=UTC",
		},
		{
			loc:  "alice:synthetic?part#tail/end@unix(/tmp/mysql.sock)/db?token=sample",
			want: "alice:xxxxx@unix(/tmp/mysql.sock)/db?token=xxxxx",
		},
		{
			loc:  "alice:synthetic/part@/db?token=sample",
			want: "alice:xxxxx@/db?token=xxxxx",
		},
		{
			loc:  "alice:synthetic/part@tcp/db",
			want: "alice:xxxxx@tcp/db",
		},
		{
			loc:  "app=reader:synthetic/part@tcp/db",
			want: "app=reader:xxxxx@tcp/db",
		},
		{
			loc:  "app=reader:synthetic/part?token=sample@tcp/db",
			want: "app=reader:xxxxx@tcp/db",
		},
		{
			loc:  "app=reader:synthetic/part;more@tcp/db",
			want: "app=reader:xxxxx@tcp/db",
		},
		{
			loc:  "alice:synthetic/part@unix/db",
			want: "alice:xxxxx@unix/db",
		},
		{
			loc:  "sqlite:synthetic/part@/db",
			want: "sqlite:xxxxx@/db",
		},
		{
			loc:  "sqlite3:synthetic/part@tcp/db",
			want: "sqlite3:xxxxx@tcp/db",
		},
		{
			loc:  "duckdb:synthetic/part@tcp(localhost:3306)/db",
			want: "duckdb:xxxxx@tcp(localhost:3306)/db",
		},
		{
			loc:  "mysql://alice:SECRET%2Ftail@localhost:3306/db",
			want: "mysql://alice:xxxxx@localhost:3306/db",
		},
		{
			loc:  "mysqll://alice:SECRET@localhost:3306/db",
			want: "mysqll://alice:xxxxx@localhost:3306/db",
		},
		{loc: "reports/actor@home.csv", want: "reports/actor@home.csv"},
		{loc: "postgres:reports/actor@home.csv", want: "postgres:reports/actor@home.csv"},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.want, location.Redact(tc.loc))
			require.Equal(t, tc.want, location.RedactLiteral(tc.loc))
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
	require.Equal(t, name, location.Redact(name))
	// SQLite's header made dburl rewrite this relative filename with a scheme.
	require.NoError(t, os.WriteFile(name, []byte("SQLite format 3\x00"), 0o600))
	require.Equal(t, name, location.Redact(name))
	require.Equal(t, name, location.RedactLiteral(name))

	// Building a socket DSN can also stat paths, even with an explicit scheme.
	const socket = "mysql+unix:///tmp/mysql.sock/app"
	require.Equal(t, socket, location.Redact(socket))
	require.Equal(t, socket, location.RedactLiteral(socket))
}

func TestRedact_BareSQLitePath(t *testing.T) {
	const loc = "sqlite3:exports/password=summary.db"
	require.Equal(t, loc, location.Redact(loc))
	require.Equal(t, loc, location.RedactLiteral(loc))
	require.Equal(t, loc+"?_auth_pass=xxxxx&mode=ro",
		location.Redact(loc+"?_auth_pass=sample&mode=ro"))
}

func TestRedact_RelativeSQLitePath(t *testing.T) {
	const path = "exports/password=summary.db"
	const nested = "exports/password=2026/summary.db"
	const team = "team@example.org/password=2026/summary.db"
	const explicit = "./" + team
	const explicitWithAmpersand = "./team@example.org/R&D/password=2026/summary.db"
	testCases := []struct {
		loc  string
		want string
	}{
		{loc: path, want: path},
		{loc: nested, want: nested},
		{loc: team, want: team},
		{loc: explicit, want: explicit},
		{loc: explicit + "?_auth_pass=sample", want: explicit + "?_auth_pass=xxxxx"},
		{loc: explicitWithAmpersand, want: explicitWithAmpersand},
		{loc: explicitWithAmpersand + "?token=sample", want: explicitWithAmpersand + "?token=xxxxx"},
		{loc: nested + "?_auth_pass=sample", want: nested + "?_auth_pass=xxxxx"},
		{loc: "sqlite3://" + path, want: "sqlite3://" + path},
		{loc: "sqlite3://" + path + "@tcp/db", want: "sqlite3://" + path + "@tcp/db"},
		{loc: path + "?_auth_pass=sample&mode=ro", want: path + "?_auth_pass=xxxxx&mode=ro"},
		{loc: path + "?mode=ro;password=sample", want: path + "?mode=ro;password=xxxxx"},
		{loc: "Password=summary.db", want: "Password=xxxxx"},
		{loc: "Password=exports/summary.db", want: "Password=xxxxx"},
		{loc: "Server=host;Password=exports/summary.db", want: "Server=host;Password=xxxxx"},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.want, location.Redact(tc.loc))
			require.Equal(t, tc.want, location.RedactLiteral(tc.loc))
		})
	}
}

func TestRedact_LocationForms(t *testing.T) {
	testCases := []struct {
		name string
		loc  string
		want string
	}{
		{
			name: "MySQL email username",
			loc:  "alice@example.com:synthetic/part@tcp(db:3306)/reports",
			want: "alice@example.com:xxxxx@tcp(db:3306)/reports",
		},
		{
			name: "keyword DSN",
			loc:  "Server=example.test;Password=sample:part/tail@tcp/report;Database=orders",
			want: "Server=example.test;Password=xxxxx;Database=orders",
		},
		{
			name: "keyword DSN with a port",
			loc:  "Server=db.example:3306;Password=sample/path@tcp/db;Database=orders",
			want: "Server=db.example:3306;Password=xxxxx;Database=orders",
		},
		{
			name: "keyword token with a port",
			loc:  "Server=db.example:3306;Token=sample/path@tcp/db",
			want: "Server=db.example:3306;Token=xxxxx",
		},
		{
			name: "keyword token with an address-shaped value",
			loc:  "Server=db.example:3306;Token=sample@tcp/db",
			want: "Server=db.example:3306;Token=xxxxx",
		},
		{
			name: "passwordless keyword DSN",
			loc:  "Server=db.example:3306;Application Name=reports/client@tcp/v2",
			want: "Server=db.example:3306;Application Name=reports/client@tcp/v2",
		},
		{
			name: "keyword DSN with an empty field",
			loc:  "Server=db.example:3306;Application Name=@tcp/v2",
			want: "Server=db.example:3306;Application Name=@tcp/v2",
		},
		{
			name: "Windows drive path",
			loc:  "C:/exports/actor@tcp/report.csv?token=sample",
			want: "C:/exports/actor@tcp/report.csv?token=xxxxx",
		},
		{
			name: "Windows drive path with empty transport address",
			loc:  "C:/exports/actor@tcp()/report.csv?token=sample",
			want: "C:/exports/actor@tcp()/report.csv?token=xxxxx",
		},
		{
			name: "bare SQLite Windows drive path",
			loc:  "sqlite3:C:/exports/actor@tcp()/report.db",
			want: "sqlite3:C:/exports/actor@tcp()/report.db",
		},
		{
			name: "bare SQLite Windows drive path with a transport-shaped directory",
			loc:  "sqlite3:C:/exports/actor@tcp(backup)/report.db?_auth_pass=sample",
			want: "sqlite3:C:/exports/actor@tcp(backup)/report.db?_auth_pass=xxxxx",
		},
		{
			name: "bare SQLite absolute path",
			loc:  "sqlite3:/exports/actor@tcp(backup)/report.db",
			want: "sqlite3:/exports/actor@tcp(backup)/report.db",
		},
		{
			name: "bare DuckDB absolute path with query",
			loc:  "duckdb:/exports/actor@tcp(backup)/report.db?token=sample&mode=ro",
			want: "duckdb:/exports/actor@tcp(backup)/report.db?token=xxxxx&mode=ro",
		},
		{
			name: "bare SQLite dot-relative path",
			loc:  "sqlite3:./exports/actor@tcp(backup)/report.db",
			want: "sqlite3:./exports/actor@tcp(backup)/report.db",
		},
		{
			name: "bare SQLite parent-relative path",
			loc:  `sqlite3:..\exports/actor@tcp(backup)/report.db?_auth_pass=sample`,
			want: `sqlite3:..\exports/actor@tcp(backup)/report.db?_auth_pass=xxxxx`,
		},
		{
			name: "bare SQLite filename",
			loc:  "sqlite3:exports/batch:2026@team.db?_auth_pass=sample",
			want: "sqlite3:exports/batch:2026@team.db?_auth_pass=xxxxx",
		},
		{
			name: "Postgres scheme alias",
			loc:  "postgresql://alice:sample@localhost/password=reporting?sslpassword=sample",
			want: "postgresql://alice:xxxxx@localhost/password=reporting?sslpassword=xxxxx",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, location.Redact(tc.loc))
			require.Equal(t, tc.want, location.RedactLiteral(tc.loc))
		})
	}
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
		meta = "sv=2024-01-01&sp=r&X-Amz-Expires=300&part=a%2Fb"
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
			// A '#' doesn't end a secret value: see TestRedactAndStrip_FragmentSecrets.
			require.Equal(t, prefix+"xxxxx", location.Redact(loc))
			require.Equal(t, prefix+"xxxxx", location.RedactLiteral(loc))
			require.Equal(t, prefix, location.StripSecrets(loc))

			// The key is also found after a '#', but only in an HTTP URL.
			frag := base + "part=1#top&" + key + "="
			require.Equal(t, frag+"xxxxx", location.Redact(frag+"SignedCanary"))
			require.Equal(t, frag, location.StripSecrets(frag+"SignedCanary"))
		})
	}

	const mixed = "hTtPs://example.test/data.csv?sig=first&sig=second&key=&part=1"
	require.Equal(t, "hTtPs://example.test/data.csv?sig=xxxxx&sig=xxxxx&key=&part=1", location.Redact(mixed))
	const ref = base + "sig=${env:SIGNATURE}"
	require.Equal(t, ref, location.Redact(ref))
	require.Equal(t, base+"sig=xxxxx", location.RedactLiteral(ref))
	require.Equal(t, base+"sig=xxxxx", location.Redact(ref+"suffix"))
	require.Equal(t, "${env:BASE}?sig=xxxxx", location.Redact("${env:BASE}?sig=SignedCanary"))
	for _, prefix := range []string{"${env:SCHEME}://example.test/data.csv?", "${env:URL}&"} {
		loc := prefix + "sig=SignedCanary&part=2"
		require.Equal(t, prefix+"sig=xxxxx&part=2", location.Redact(loc))
		require.Equal(t, prefix+"sig=&part=2", location.StripSecrets(loc))
		require.NotContains(t, location.ShortForDriver(loc, drivertype.CSV, false), "SignedCanary")
		require.NotContains(t, location.Short(loc), "SignedCanary")
	}
	const origin = "${env:ORIGIN}/data.csv?sig=SignedCanary"
	require.Equal(t, "${env:ORIGIN}/data.csv?sig=xxxxx", location.Redact(origin))
	require.Equal(t, "${env:ORIGIN}/data.csv?sig=", location.StripSecrets(origin))
	require.NotContains(t, location.Short(origin), "SignedCanary")
	require.Equal(t, "data.csv?sig=xxxxx", location.ShortForDriver(origin, drivertype.CSV, false))
	const mysql = "${env:USER}:PasswordCanary?key=tail@tcp(db:3306)/reports"
	const wantMySQL = "${env:USER}:xxxxx@tcp(db:3306)/reports"
	require.Equal(t, wantMySQL, location.ShortForDriver(mysql, drivertype.MySQL, false))
	require.Equal(t, wantMySQL, location.Short(mysql))
	for _, db := range []string{
		"postgres://db.example.test/sakila?key=column",
		"postgres://db.example.test/sakila?sslmode=require#key=column",
	} {
		require.Equal(t, db, location.Redact(db))
		require.Equal(t, db, location.StripSecrets(db))
	}
}

// TestRedactAndStrip_FragmentSecrets verifies that location redaction and
// secret stripping do not leak secrets after an unencoded '#', whether '#'
// appears inside a secret parameter value or precedes a credential key.
//
// See: https://github.com/neilotoole/sq/issues/2122.
func TestRedactAndStrip_FragmentSecrets(t *testing.T) {
	testCases := []struct {
		name             string
		loc              string
		wantRedact       string
		wantRedactLit    string
		wantStrip        string
		checkShort       bool
		wantShort        string
		wantShortLiteral string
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
			wantRedact: "postgres://alice@db.example.com/sales?sslmode=require#password=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales?sslmode=require#password=",
		},
		{
			name:       "credential param after hash and semicolon",
			loc:        "postgres://alice@db.example.com/sales?sslmode=require#x&foo=bar;token=s3cret",
			wantRedact: "postgres://alice@db.example.com/sales?sslmode=require#x&foo=bar;token=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales?sslmode=require#x&foo=bar;token=",
		},
		{
			name:       "credential value after hash containing semicolon and question mark",
			loc:        "postgres://alice@db.example.com/sales?sslmode=require#password=ab;cd?ef#gh&foo=bar",
			wantRedact: "postgres://alice@db.example.com/sales?sslmode=require#password=xxxxx&foo=bar",
			wantStrip:  "postgres://alice@db.example.com/sales?sslmode=require#password=&foo=bar",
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
			wantRedact: "postgres://alice@db.example.com/sales?xxxxx#x%23token=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales?#x#token=",
		},
		{
			name:       "credential param after non-secret param and second hash",
			loc:        "postgres://alice@db.example.com/sales?foo#bar=1#token=s3cret",
			wantRedact: "postgres://alice@db.example.com/sales?xxxxx#bar=1%23token=xxxxx",
			wantStrip:  "postgres://alice@db.example.com/sales?#bar=1#token=",
		},
		{
			name:       "sqlite3 auth_pass containing hash",
			loc:        "sqlite3:///data/app.db?_auth_pass=ab#cd",
			wantRedact: "sqlite3:///data/app.db?_auth_pass=xxxxx",
			wantStrip:  "sqlite3:///data/app.db?_auth_pass=",
		},
		{
			name:       "rqlite auth_token containing hash",
			loc:        "rqlite://alice@localhost:4001/mydb?auth_token=ab#cd",
			wantRedact: "rqlite://alice@localhost:4001/mydb?auth_token=xxxxx",
			wantStrip:  "rqlite://alice@localhost:4001/mydb?auth_token=",
		},
		{
			name:       "unknown scheme fallback password containing hash",
			loc:        "rqlites://host/data?password=ab#cd",
			wantRedact: "rqlites://host/data?password=xxxxx",
			wantStrip:  "rqlites://host/data?password=",
			checkShort: true,
			wantShort:  "rqlites://host/data?password=xxxxx",
		},
		{
			name:       "unknown scheme fallback credential after hash",
			loc:        "rqlites://host/data?sslmode=require#x&password=s3cret",
			wantRedact: "rqlites://host/data?sslmode=require#x&password=xxxxx",
			wantStrip:  "rqlites://host/data?sslmode=require#x&password=",
			checkShort: true,
			wantShort:  "rqlites://host/data?sslmode=require#x&password=xxxxx",
		},
		{
			name:       "unknown scheme fallback query-shaped fragment",
			loc:        "rqlites://host/data#section?token=s3cret",
			wantRedact: "rqlites://host/data#section?token=xxxxx",
			wantStrip:  "rqlites://host/data#section?token=",
			checkShort: true,
			wantShort:  "rqlites://host/data#section?token=xxxxx",
		},
		{
			name:       "mixed placeholder and hash tail masked",
			loc:        "rqlites://host/data?password=${keyring:demo}#tail",
			wantRedact: "rqlites://host/data?password=xxxxx",
			wantStrip:  "rqlites://host/data?password=",
			checkShort: true,
			wantShort:  "rqlites://host/data?password=xxxxx",
		},
		{
			name:             "placeholder secret before non-secret param and benign fragment kept",
			loc:              "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
			wantRedact:       "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
			wantRedactLit:    "rqlites://host/data?password=xxxxx&mode=ro#section",
			wantStrip:        "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
			checkShort:       true,
			wantShort:        "rqlites://host/data?password=${keyring:demo}&mode=ro#section",
			wantShortLiteral: "rqlites://host/data?password=xxxxx&mode=ro#section",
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
			wantLit := tc.wantRedactLit
			if wantLit == "" {
				wantLit = tc.wantRedact
			}
			require.Equal(t, tc.wantRedact, location.Redact(tc.loc))
			require.Equal(t, wantLit, location.RedactLiteral(tc.loc))
			require.Equal(t, tc.wantRedact, location.RedactForDiagnostics(tc.loc, false))
			require.Equal(t, wantLit, location.RedactForDiagnostics(tc.loc, true))
			require.Equal(t, tc.wantStrip, location.StripSecrets(tc.loc))
			if tc.checkShort {
				wantShortLit := tc.wantShortLiteral
				if wantShortLit == "" {
					wantShortLit = tc.wantShort
				}
				require.Equal(t, tc.wantShort, location.Short(tc.loc))
				require.Equal(t, wantShortLit, location.ShortLiteral(tc.loc))
			}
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
			wantRedact: "https://xxxxx:xxxxx@example.com/data.csv#password=xxxxx",
			wantStrip:  "https://example.com/data.csv#password=",
		},
		{
			loc:        "https://example.com/data.csv#x&sig=s3cret",
			wantRedact: "https://example.com/data.csv#x&sig=xxxxx",
			wantStrip:  "https://example.com/data.csv#x&sig=",
		},
		{
			loc:        "rqlite://localhost:4001/mydb#auth_token=s3cret",
			wantRedact: "rqlite://localhost:4001/mydb#auth_token=xxxxx",
			wantStrip:  "rqlite://localhost:4001/mydb#auth_token=",
		},
		{
			loc:        "databricks://example.com/path#token=s3cret",
			wantRedact: "databricks://example.com/path#token=xxxxx",
			wantStrip:  "databricks://example.com/path#token=",
		},
		{
			loc:        "https://example.com/data.csv#top",
			wantRedact: "https://example.com/data.csv#top",
			wantStrip:  "https://example.com/data.csv#top",
		},
		{
			loc:        "https://example.com/a%23b.csv",
			wantRedact: "https://example.com/a%23b.csv",
			wantStrip:  "https://example.com/a%23b.csv",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.wantRedact, location.Redact(tc.loc))
			require.Equal(t, tc.wantRedact, location.RedactLiteral(tc.loc))
			require.Equal(t, tc.wantStrip, location.StripSecrets(tc.loc))
		})
	}

	t.Run("hash in username", func(t *testing.T) {
		const loc = "https://al#ice:s3cret@example.com/data.csv"
		require.Equal(t, "https://xxxxx:xxxxx@example.com/data.csv", location.Redact(loc))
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
		"mysql://alice:hunter2/sakila",
		"sqlserver://alice:hunter2?database=sakila",
		"clickhouse://alice:hunter2/sakila",
		"rqlite://alice:hunter2",
		"databricks://token:hunter2/sql/1.0/warehouses/abc",
		"bigquery://alice:hunter2/sakila",
		"https://alice:hunter2/data.csv",
		"foo://alice:hunter2/sakila",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			require.True(t, location.HasAmbiguousUserinfo(loc))
			require.Equal(t, "xxxxx", location.Redact(loc))
			require.Equal(t, "xxxxx", location.RedactLiteral(loc))
			require.Equal(t, "xxxxx", location.Short(loc))
			require.Equal(t, "xxxxx", location.ShortLiteral(loc))
			require.Empty(t, location.StripSecrets(loc))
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
		"postgres://alice@2001:db8::/sakila",
		"postgres:///sakila?host=/var/run",
		"bigquery://example.com:my-proj/sakila",
		"bigquery://${env:DOMAIN}:my-proj/sakila",
		"duckdb://:memory:",
		"sqlite3://C:/Users/alice/sakila.db",
		"file://C:/Users/alice/sakila.db",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			require.False(t, location.HasAmbiguousUserinfo(loc))
			require.Equal(t, loc, location.Redact(loc))
			require.NotEqual(t, "xxxxx", location.Short(loc))
			require.Equal(t, loc, location.StripSecrets(loc))
		})
	}
}

// TestStripSecrets_AmbiguousUserinfo verifies that shell completion isn't
// offered any part of a location that Redact masks in full.
func TestStripSecrets_AmbiguousUserinfo(t *testing.T) {
	for _, loc := range []string{
		"postgres://alice:2024/Winter@db.example/sakila",
		"postgres://alice:2024/Winter%40db.example/sakila",
		"postgres://alice:2024/${env:PW}@db.example/sakila",
	} {
		require.Equal(t, "xxxxx", location.Redact(loc))
		require.Empty(t, location.StripSecrets(loc))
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
			wantRedact: "https://xxxxx:xxxxx@example.com/data.csv?a=1",
			wantStrip:  "https://example.com/data.csv?a=1",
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
			wantRedact: "https://${env:USR}:xxxxx@example.com/data.csv",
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
			wantRedact: "https://example.com/@alice/data.csv?by=@bob",
			wantStrip:  "https://example.com/@alice/data.csv?by=@bob",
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
			require.Equal(t, tc.wantRedact, location.Redact(tc.loc))
			require.Equal(t, tc.wantStrip, location.StripSecrets(tc.loc))
			require.NotContains(t, location.Short(tc.loc), "t0k")
		})
	}

	// In a resolved location, text shaped like a placeholder is literal.
	require.Equal(t, "https://xxxxx:xxxxx@example.com/data.csv",
		location.RedactLiteral("https://${env:TOKEN}@example.com/data.csv"))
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
			wantRedact: "https://example.com/data.csv?a=1&xxxxx&b=2",
			wantStrip:  "https://example.com/data.csv?a=1&&b=2",
		},
		{
			loc:        "https://example.com/data.csv?s3cret#top",
			wantRedact: "https://example.com/data.csv?xxxxx#top",
			wantStrip:  "https://example.com/data.csv?#top",
		},
		{
			loc:        "https://example.com/data.csv?s3cret#token=s3cret",
			wantRedact: "https://example.com/data.csv?xxxxx#token=xxxxx",
			wantStrip:  "https://example.com/data.csv?#token=",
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
			wantRedact: "https://example.com/data.csv?a=1&",
			wantStrip:  "https://example.com/data.csv?a=1&",
		},
		{
			// A '?' can be part of a file's name.
			loc:        "/data/what?now.csv",
			wantRedact: "/data/what?now.csv",
			wantStrip:  "/data/what?now.csv",
		},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.wantRedact, location.Redact(tc.loc))
			require.Equal(t, tc.wantStrip, location.StripSecrets(tc.loc))
			require.NotContains(t, location.Short(tc.loc), "s3cret")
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
			wantRedact: "https://example.com/get?from=xxxxx",
			wantStrip:  "https://example.com/get?from=",
		},
		{
			loc:        "https://example.com/get?from=https://other.com:8443/data.csv",
			wantRedact: "https://example.com/get?from=https://other.com:8443/data.csv",
			wantStrip:  "https://example.com/get?from=https://other.com:8443/data.csv",
		},
		{
			loc:        "sqlserver://db:1433?user id=me@corp",
			wantRedact: "xxxxx", // See HasAmbiguousUserinfo.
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
			require.Equal(t, tc.wantRedact, location.Redact(tc.loc))
			require.Equal(t, tc.wantStrip, location.StripSecrets(tc.loc))
			require.NotContains(t, location.Short(tc.loc), "s3")
		})
	}
}

// TestRedactAndStrip_KeywordDSN verifies that Redact, RedactLiteral,
// RedactForDriver and StripSecrets mask or remove secrets in Postgres,
// SQL Server ODBC and ADO keyword connection strings without leaking
// across quoted or braced delimiters (gh2359).
func TestRedactAndStrip_KeywordDSN(t *testing.T) {
	testCases := []struct {
		name        string
		typ         drivertype.Type
		loc         string
		wantRedact  string
		wantLiteral string
		wantStrip   string
	}{
		{
			name:       "pg quoted password with space",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice password='correct horse' dbname=sakila`,
			wantRedact: `host=db.example user=alice password=xxxxx dbname=sakila`,
			wantStrip:  `host=db.example user=alice password= dbname=sakila`,
		},
		{
			name:       "pg sslpassword",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice sslpassword=hunter2 dbname=sakila`,
			wantRedact: `host=db.example user=alice sslpassword=xxxxx dbname=sakila`,
			wantStrip:  `host=db.example user=alice sslpassword= dbname=sakila`,
		},
		{
			name:       "mssql odbc braced password with semicolon",
			typ:        drivertype.MSSQL,
			loc:        `odbc:server=db.example;user id=alice;password={correct;horse};database=sakila`,
			wantRedact: `odbc:server=db.example;user id=alice;password=xxxxx;database=sakila`,
			wantStrip:  `odbc:server=db.example;user id=alice;password=;database=sakila`,
		},
		{
			name:       "mssql ado double-quoted password with semicolon",
			typ:        drivertype.MSSQL,
			loc:        `server=db.example;user id=alice;password="correct;horse";database=sakila`,
			wantRedact: `server=db.example;user id=alice;password=xxxxx;database=sakila`,
			wantStrip:  `server=db.example;user id=alice;password=;database=sakila`,
		},
		{
			name:       "pg access_token",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice access_token=hunter2 dbname=sakila`,
			wantRedact: `host=db.example user=alice access_token=xxxxx dbname=sakila`,
			wantStrip:  `host=db.example user=alice access_token= dbname=sakila`,
		},
		{
			name:       "bare access_token",
			typ:        drivertype.None,
			loc:        `access_token=hunter2`,
			wantRedact: `access_token=xxxxx`,
			wantStrip:  `access_token=`,
		},
		{
			name:       "pg escaped quote and backslash",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice password='it\'s \\ secret' dbname=sakila`,
			wantRedact: `host=db.example user=alice password=xxxxx dbname=sakila`,
			wantStrip:  `host=db.example user=alice password= dbname=sakila`,
		},
		{
			name:       "pg unquoted escaped space",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice password=correct\ horse dbname=sakila`,
			wantRedact: `host=db.example user=alice password=xxxxx dbname=sakila`,
			wantStrip:  `host=db.example user=alice password= dbname=sakila`,
		},
		{
			name:       "pg whitespace around equals",
			typ:        drivertype.Pg,
			loc:        `host = db.example user = alice password = 'correct horse' dbname = sakila`,
			wantRedact: `host = db.example user = alice password = xxxxx dbname = sakila`,
			wantStrip:  `host = db.example user = alice password =  dbname = sakila`,
		},
		{
			name:       "odbc escaped closing brace",
			typ:        drivertype.MSSQL,
			loc:        `odbc:server=db.example;user id=alice;password={a}}b;c};database=sakila`,
			wantRedact: `odbc:server=db.example;user id=alice;password=xxxxx;database=sakila`,
			wantStrip:  `odbc:server=db.example;user id=alice;password=;database=sakila`,
		},
		{
			name:       "ado escaped double quote",
			typ:        drivertype.MSSQL,
			loc:        `server=db.example;user id=alice;password="a""b;c";database=sakila`,
			wantRedact: `server=db.example;user id=alice;password=xxxxx;database=sakila`,
			wantStrip:  `server=db.example;user id=alice;password=;database=sakila`,
		},
		{
			name:       "semicolon single-quoted escaped quote",
			typ:        drivertype.None,
			loc:        `server=db.example;user id=alice;password='a''b;c';database=sakila`,
			wantRedact: `server=db.example;user id=alice;password=xxxxx;database=sakila`,
			wantStrip:  `server=db.example;user id=alice;password=;database=sakila`,
		},
		{
			name:       "mixed case and multiple secrets in pg",
			typ:        drivertype.Pg,
			loc:        `Host=db.example PASSWORD='a;b' SSLPassword=hunter2 Access_Token=tok123 dbname=sakila`,
			wantRedact: `Host=db.example PASSWORD=xxxxx SSLPassword=xxxxx Access_Token=xxxxx dbname=sakila`,
			wantStrip:  `Host=db.example PASSWORD= SSLPassword= Access_Token= dbname=sakila`,
		},
		{
			name: "non-secret hint and non-secret value containing equals",
			typ:  drivertype.Pg,
			loc: `host=db.example my_password_hint=note ` +
				`application_name='k=v password=shown' password='real secret' dbname=sakila`,
			wantRedact: `host=db.example my_password_hint=note ` +
				`application_name='k=v password=shown' password=xxxxx dbname=sakila`,
			wantStrip: `host=db.example my_password_hint=note ` +
				`application_name='k=v password=shown' password= dbname=sakila`,
		},
		{
			name:       "non-secret path in keyword DSN is not shortened by Redact",
			typ:        drivertype.None,
			loc:        `Setting=custom;Server=/tmp/socket;token=hunter2;Database=sq`,
			wantRedact: `Setting=custom;Server=/tmp/socket;token=xxxxx;Database=sq`,
			wantStrip:  `Setting=custom;Server=/tmp/socket;token=;Database=sq`,
		},
		{
			name:       "keyword DSN with port and quoted password containing semicolon and @tcp",
			typ:        drivertype.MSSQL,
			loc:        `Server=db.example:1433;Password="a;b/c@tcp/db";Database=orders`,
			wantRedact: `Server=db.example:1433;Password=xxxxx;Database=orders`,
			wantStrip:  `Server=db.example:1433;Password=;Database=orders`,
		},
		{
			name:       "unterminated pg single quote fails closed",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice password='unterminated secret`,
			wantRedact: `xxxxx`,
			wantStrip:  ``,
		},
		{
			name:       "unterminated pg sslpassword single quote fails closed",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice sslpassword='unterminated secret`,
			wantRedact: `xxxxx`,
			wantStrip:  ``,
		},
		{
			name:       "unterminated pg access_token quote fails closed",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice access_token='unterminated secret`,
			wantRedact: `xxxxx`,
			wantStrip:  ``,
		},
		{
			name:       "unterminated odbc brace fails closed",
			typ:        drivertype.MSSQL,
			loc:        `odbc:server=db.example;user id=alice;password={unterminated;database=sakila`,
			wantRedact: `odbc:xxxxx`,
			wantStrip:  ``,
		},
		{
			name:        "pg placeholders preserved in Redact and StripSecrets",
			typ:         drivertype.Pg,
			loc:         `host=db.example user=alice password=${env:PGPASS} sslpassword='${env:SSL_PW}' dbname=sakila`,
			wantRedact:  `host=db.example user=alice password=${env:PGPASS} sslpassword='${env:SSL_PW}' dbname=sakila`,
			wantLiteral: `host=db.example user=alice password=xxxxx sslpassword=xxxxx dbname=sakila`,
			wantStrip:   `host=db.example user=alice password=${env:PGPASS} sslpassword='${env:SSL_PW}' dbname=sakila`,
		},
		{
			name:        "odbc braced placeholder preserved",
			typ:         drivertype.MSSQL,
			loc:         `odbc:server=db.example;user id=alice;password={${env:MSSQL_PW}};database=sakila`,
			wantRedact:  `odbc:server=db.example;user id=alice;password={${env:MSSQL_PW}};database=sakila`,
			wantLiteral: `odbc:xxxxx`,
			wantStrip:   `odbc:server=db.example;user id=alice;password={${env:MSSQL_PW}};database=sakila`,
		},
		{
			name:        "ado double-quoted placeholder preserved",
			typ:         drivertype.MSSQL,
			loc:         `server=db.example;user id=alice;password="${env:MSSQL_PW}";database=sakila`,
			wantRedact:  `server=db.example;user id=alice;password="${env:MSSQL_PW}";database=sakila`,
			wantLiteral: `server=db.example;user id=alice;password=xxxxx;database=sakila`,
			wantStrip:   `server=db.example;user id=alice;password="${env:MSSQL_PW}";database=sakila`,
		},
		{
			name:       "mixed literal and placeholder masked and stripped",
			typ:        drivertype.Pg,
			loc:        `host=db.example user=alice password='prefix${env:PGPASS}' dbname=sakila`,
			wantRedact: `host=db.example user=alice password=xxxxx dbname=sakila`,
			wantStrip:  `host=db.example user=alice password= dbname=sakila`,
		},
		{
			name:       "leading pg placeholder fragment before quoted password",
			typ:        drivertype.Pg,
			loc:        `${env:PG_DSN} password='correct horse' dbname=sakila`,
			wantRedact: `${env:PG_DSN} password=xxxxx dbname=sakila`,
			wantStrip:  `${env:PG_DSN} password= dbname=sakila`,
		},
		{
			name:       "whole url placeholder with secret query param",
			typ:        drivertype.Pg,
			loc:        `${env:DATABASE_URL}?sslmode=require&password=hunter2`,
			wantRedact: `${env:DATABASE_URL}?sslmode=require&password=xxxxx`,
			wantStrip:  `${env:DATABASE_URL}?sslmode=require&password=`,
		},
		{
			name:        "schemeless mysql dsn stripped",
			typ:         drivertype.MySQL,
			loc:         `alice:hunter2@tcp(localhost:3306)/db?token=tok123`,
			wantRedact:  `alice:xxxxx@tcp(localhost:3306)/db?token=xxxxx`,
			wantLiteral: `alice:xxxxx@tcp(localhost:3306)/db?token=xxxxx`,
			wantStrip:   `alice@tcp(localhost:3306)/db?token=`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			wantLit := tc.wantLiteral
			if wantLit == "" {
				wantLit = tc.wantRedact
			}
			require.Equal(t, tc.wantRedact, location.Redact(tc.loc))
			require.Equal(t, tc.wantRedact, location.RedactForDriver(tc.loc, tc.typ, false))
			require.Equal(t, tc.wantStrip, location.StripSecrets(tc.loc))
			if tc.name != "leading pg placeholder fragment before quoted password" &&
				tc.name != "whole url placeholder with secret query param" {
				require.Equal(t, wantLit, location.RedactLiteral(tc.loc))
				require.Equal(t, wantLit, location.RedactForDriver(tc.loc, tc.typ, true))
			} else {
				require.NotContains(t, location.RedactLiteral(tc.loc), "correct")
				require.NotContains(t, location.RedactLiteral(tc.loc), "horse")
				require.NotContains(t, location.RedactLiteral(tc.loc), "hunter2")
			}
		})
	}

	// Unterminated ADO double quote masks through the end of the string.
	const unterminatedADO = `server=db.example;user id=alice;password="unterminated;database=sakila`
	require.Equal(t, `server=db.example;user id=alice;password=xxxxx`,
		location.RedactForDriver(unterminatedADO, drivertype.MSSQL, false))
	require.Equal(t, `server=db.example;user id=alice;password=xxxxx`,
		location.Redact(unterminatedADO))
	require.Equal(t, `server=db.example;user id=alice;password=`,
		location.StripSecrets(unterminatedADO))

	// JDBC connection string with braced and quoted passwords (fallback path).
	require.Equal(t,
		`jdbc:sqlserver://db.example:1433;databaseName=sakila;password=xxxxx;encrypt=true`,
		location.Redact(`jdbc:sqlserver://db.example:1433;databaseName=sakila;password={correct;horse};encrypt=true`),
	)
	require.Equal(t,
		`jdbc:sqlserver://db.example:1433;databaseName=sakila;password=xxxxx;encrypt=true`,
		location.Redact(`jdbc:sqlserver://db.example:1433;databaseName=sakila;password={a}}b;c};encrypt=true`),
	)
	require.Equal(t,
		`jdbc:sqlserver://db.example:1433;databaseName=sakila;password=xxxxx`,
		location.Redact(`jdbc:sqlserver://db.example:1433;databaseName=sakila;password={unterminated;encrypt=true`),
	)

	// P2 #4: leading semicolon-separated placeholder fragment in keyword DSN.
	const msLeading = `${env:MSSQL_BASE};password="SECRET;HORSE";database=sakila`
	require.Equal(t, `${env:MSSQL_BASE};password=xxxxx;database=sakila`, location.Redact(msLeading))
	require.Equal(t, `${env:MSSQL_BASE};password=xxxxx;database=sakila`, location.Short(msLeading))
	require.Equal(t, `${env:MSSQL_BASE};password=;database=sakila`, location.StripSecrets(msLeading))
	require.NotContains(t, location.RedactLiteral(msLeading), "SECRET")
	require.NotContains(t, location.RedactLiteral(msLeading), "HORSE")
	require.NotContains(t, location.ShortLiteral(msLeading), "SECRET")
	require.NotContains(t, location.ShortLiteral(msLeading), "HORSE")

	// P2 #4: shortFileName fallback masks quoted and braced passwords whole.
	for _, pathLoc := range []string{
		`dir/password='correct horse'.db`,
		`dir/password={correct;horse}.db`,
		`dir/password="correct;horse".db`,
	} {
		got := location.Short(pathLoc)
		require.NotContains(t, got, "correct", pathLoc)
		require.NotContains(t, got, "horse", pathLoc)
	}

	// P2 #5: fallback scanner skips newlines after '='.
	const nlSecret = "foo:bar password=\nSECRET_NL dbname=sakila"
	require.Equal(t, "foo:bar password=\nxxxxx dbname=sakila", location.Redact(nlSecret))
	require.Equal(t, "foo:bar password=\nxxxxx dbname=sakila", location.RedactLiteral(nlSecret))
}

// TestRedactAndStrip_KeywordDSN_MySQLOverlap verifies that valid Postgres and
// SQL Server keyword DSNs containing ':' and '@/' or '@tcp/' are not
// misclassified as native MySQL DSNs, while genuine MySQL DSNs whose username
// contains '=' keep MySQL redaction.
func TestRedactAndStrip_KeywordDSN_MySQLOverlap(t *testing.T) {
	testCases := []struct {
		name     string
		typ      drivertype.Type
		loc      string
		leaked   []string
		wantPart string
	}{
		{
			name:     "pg ipv6 host with at-slash user",
			typ:      drivertype.Pg,
			loc:      `host=::1 user=alice@/db password='SECRET_HORSE' dbname=sakila`,
			leaked:   []string{"SECRET_HORSE"},
			wantPart: `password=xxxxx dbname=sakila`,
		},
		{
			name:     "pg host port with at-tcp app name",
			typ:      drivertype.Pg,
			loc:      `host=db.example:5432 application_name=x@tcp/y password='SECRET_HORSE' dbname=sakila`,
			leaked:   []string{"SECRET_HORSE"},
			wantPart: `password=xxxxx dbname=sakila`,
		},
		{
			name:     "pg host port with at-slash user and sslpassword",
			typ:      drivertype.Pg,
			loc:      `host=db.example:5432 user=ops@/prod sslpassword=SECRET_SSL dbname=sakila`,
			leaked:   []string{"SECRET_SSL"},
			wantPart: `sslpassword=xxxxx dbname=sakila`,
		},
		{
			name:     "mssql ado server with tcp prefix and at-slash before quoted password",
			typ:      drivertype.MSSQL,
			loc:      `Server=tcp:db.example@/foo;Password="SECRET;HORSE";Database=sakila`,
			leaked:   []string{"SECRET", "HORSE"},
			wantPart: `Password=xxxxx;Database=sakila`,
		},
		{
			name:     "pg non-dsn first key with at-slash before password",
			typ:      drivertype.Pg,
			loc:      `user=alice:1@/db host=db.example password='SECRET_HORSE' dbname=sakila`,
			leaked:   []string{"SECRET_HORSE"},
			wantPart: `password=xxxxx dbname=sakila`,
		},
		{
			name:     "mssql non-dsn first key with at-tcp before semicolon password",
			typ:      drivertype.MSSQL,
			loc:      `application_name=x:1@tcp/y;Password="SECRET;HORSE";Database=sakila`,
			leaked:   []string{"SECRET", "HORSE"},
			wantPart: `Password=xxxxx;Database=sakila`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, got := range []string{
				location.Redact(tc.loc),
				location.RedactLiteral(tc.loc),
				location.RedactForDriver(tc.loc, tc.typ, false),
				location.RedactForDriver(tc.loc, tc.typ, true),
				location.Short(tc.loc),
				location.ShortLiteral(tc.loc),
				location.ShortForDriver(tc.loc, tc.typ, false),
				location.ShortForDriver(tc.loc, tc.typ, true),
			} {
				for _, tok := range tc.leaked {
					require.NotContains(t, got, tok)
				}
				require.Contains(t, got, tc.wantPart)
			}
			stripped := location.StripSecrets(tc.loc)
			for _, tok := range tc.leaked {
				require.NotContains(t, stripped, tok)
			}
		})
	}
}

// TestRedactAndStrip_KeywordDSN_MalformedAfterDelimiter verifies that a
// malformed or double-quoted Postgres secret after an earlier ';' or '&key='
// fails closed rather than leaking plaintext when scanDelimited returns
// multiple fields.
func TestRedactAndStrip_KeywordDSN_MalformedAfterDelimiter(t *testing.T) {
	testCases := []struct {
		name   string
		loc    string
		leaked []string
	}{
		{
			name:   "semicolon before unterminated password",
			loc:    `host=db.example application_name=a;b user=alice password='UNTERM_SECRET`,
			leaked: []string{"UNTERM_SECRET"},
		},
		{
			name:   "semicolon before double-quoted password with space",
			loc:    `host=db.example application_name=a;b user=alice password="SECRET HORSE" dbname=sakila`,
			leaked: []string{"SECRET", "HORSE"},
		},
		{
			name:   "ampersand key before unterminated password",
			loc:    `host=db.example application_name=a&user=alice password='UNTERM_SECRET`,
			leaked: []string{"UNTERM_SECRET"},
		},
		{
			name:   "semicolon before unterminated sslpassword",
			loc:    `host=db.example application_name=a;b user=alice sslpassword='UNTERM_SECRET`,
			leaked: []string{"UNTERM_SECRET"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, got := range []string{
				location.Redact(tc.loc),
				location.RedactLiteral(tc.loc),
				location.Short(tc.loc),
				location.ShortLiteral(tc.loc),
			} {
				require.Equal(t, "xxxxx", got)
				for _, tok := range tc.leaked {
					require.NotContains(t, got, tok)
				}
			}
			require.Equal(t, "", location.StripSecrets(tc.loc))
		})
	}
}

// TestRedact_BracedPlaceholderLinearTime verifies that scanBracedValue runs
// in linear time on large unterminated or mismatched "${" runs without
// quadratic rescanning.
func TestRedact_BracedPlaceholderLinearTime(t *testing.T) {
	inputs := []struct {
		name string
		loc  string
	}{
		{
			name: "keyword dsn unterminated placeholder run",
			loc:  `server=db;password={` + strings.Repeat("${a:b", 5000) + `secret`,
		},
		{
			name: "jdbc fallback unterminated placeholder run",
			loc:  `jdbc:sqlserver://db;password={` + strings.Repeat("${a:b", 5000) + `secret`,
		},
		{
			name: "jdbc fallback uppercase scheme run with trailing brace",
			loc:  `jdbc:sqlserver://db;password={` + strings.Repeat("${A:b", 5000) + `secret}`,
		},
	}

	for _, tc := range inputs {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			got := location.Redact(tc.loc)
			gotLit := location.RedactLiteral(tc.loc)
			elapsed := time.Since(start)

			require.Less(t, elapsed, 500*time.Millisecond, "redaction must complete in linear time")
			require.NotContains(t, got, "secret")
			require.NotContains(t, gotLit, "secret")
		})
	}
}
