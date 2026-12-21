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

	"github.com/stretchr/testify/require"
	"github.com/xo/dburl"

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
		{loc: "rqlite://alice:secret@[::1", want: "rqlite://alice:xxxxx@[::1"},
		// HTTP URL with no usable path component: fall back to hostname.
		{loc: "https://acme.com", want: "acme.com"},
		{loc: "https://acme.com/", want: "acme.com"},
		// SQL DSN with the database in query params (clickhouse), not the path.
		{loc: "clickhouse://sakila:p_ssW0rd@localhost:9000?database=mydb", want: "sakila@localhost:9000/mydb"},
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
			loc:  "rqlites://host/data?password=${keyring:demo}#section",
			want: "rqlites://host/data?password=${keyring:demo}#section",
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
				"redactBestEffort should mask the password")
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
			name: "fragment after secret query param",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2#frag",
			want: "sqlite3:///data/app.db?_auth_pass=#frag",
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
			// The $$-escaped copy is literal text, so the password value
			// is still a placeholder.
			name: "escaped copy before placeholder secret query value",
			loc:  "postgres://u@h/db?note=$${env:P}&password=${env:P}",
			want: "postgres://u@h/db?note=$${env:P}&password=${env:P}",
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
			name: "sqlite3 fragment after secret query param",
			loc:  "sqlite3:///data/app.db?_auth_pass=hunter2#frag",
			want: "sqlite3:///data/app.db?_auth_pass=xxxxx#frag",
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
			// The fallback looks for secrets in the query only, not in
			// the fragment or the path.
			name: "query-shaped fragment unchanged in fallback",
			loc:  "rqlites://host/data#section?token=overview",
			want: "rqlites://host/data#section?token=overview",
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
			name: "placeholder password query value and fragment kept in fallback",
			loc:  "rqlites://host/data?password=${keyring:demo}#section",
			want: "rqlites://host/data?password=${keyring:demo}#section",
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

// TestPlaceholders_SentinelFormedByNeighbor verifies that a placeholder
// that formatting drops isn't restored at a spot where other text spells
// its sentinel (gh2085). The digits can come from literal text, the start
// of the next placeholder's sentinel, a percent-escape that decoding turns
// into a digit, or an escape that formatting adds.
func TestPlaceholders_SentinelFormedByNeighbor(t *testing.T) {
	// The literal digits plus the first "9999" of the next sentinel spell
	// the first sentinel, "999900000000009999".
	const digits = "99990000000000"
	const dbxHost = "dbc-1a2b3c4d-5e6f.cloud.databricks.com"

	fns := map[string]func(t *testing.T, loc string) string{
		"Short":        func(_ *testing.T, loc string) string { return location.Short(loc) },
		"Redact":       func(_ *testing.T, loc string) string { return location.Redact(loc) },
		"StripSecrets": func(_ *testing.T, loc string) string { return location.StripSecrets(loc) },
		"ClassifyDatabricks": func(t *testing.T, loc string) string {
			t.Helper()
			got, ok, err := location.ClassifyDatabricks(loc, true)
			require.NoError(t, err)
			require.True(t, ok)
			return got
		},
	}

	testCases := []struct {
		name string
		fn   string
		loc  string
		want string
	}{
		{
			name: "postgres",
			fn:   "Short",
			loc:  "postgres://u:${env:P}@h/" + digits + "${env:DB}",
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			name: "sqlserver",
			fn:   "Short",
			loc:  "sqlserver://u:${env:P}@h?database=" + digits + "${env:DB}",
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			name: "postgres",
			fn:   "Redact",
			loc:  "postgres://u:${env:P}@h/" + digits + "${env:DB}",
			want: "postgres://u:xxxxx@h/" + digits + "${env:DB}",
		},
		{
			name: "sqlserver",
			fn:   "Redact",
			loc:  "sqlserver://u:${env:P}@h?database=" + digits + "${env:DB}",
			want: "sqlserver://u:xxxxx@h?database=" + digits + "${env:DB}",
		},
		{
			name: "mixed password",
			fn:   "StripSecrets",
			loc:  "postgres://u:pw${env:P}@h/" + digits + "${env:DB}",
			want: "postgres://u@h/" + digits + "${env:DB}",
		},
		{
			// The Databricks short form drops the warehouse ID as well as
			// the password.
			name: "databricks",
			fn:   "Short",
			loc: "databricks://token:${env:P}@" + dbxHost + ":443/sql/1.0/warehouses/${env:WH}" +
				"?catalog=" + digits + "${env:CAT}",
			want: "dbc-1a2b3c4d-5e6f/" + digits + "${env:CAT}",
		},
		{
			// "%39" decodes to "9", and Short shows the decoded path.
			name: "decoded digit",
			fn:   "Short",
			loc:  "postgres://u:${env:P}@h/999%39" + digits[4:] + "${env:DB}",
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			// The "%" before the password placeholder makes "%99", which
			// decoding consumes, so the real sentinel is gone from the
			// decoded text.
			name: "escape before dropped placeholder",
			fn:   "Short",
			loc:  "postgres://u:%${env:P}@h/999%39" + digits[4:] + "${env:DB}",
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			name: "escape before dropped placeholder, sqlserver",
			fn:   "Short",
			loc:  "sqlserver://u:%${env:P}@h?database=999%39" + digits[4:] + "${env:DB}",
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			// Formatting escapes ")" as "%29", which supplies a "9".
			name: "escape added by formatting",
			fn:   "Redact",
			loc:  "postgres://u:${env:P}@h/ )" + digits[1:] + "${env:DB}",
			want: "postgres://u:xxxxx@h/%20%29" + digits[1:] + "${env:DB}",
		},
		{
			name: "escape added by formatting, databricks",
			fn:   "Short",
			loc:  "databricks://token:${env:P}@h/sql/1.0/warehouses/w?catalog=)" + digits[1:] + "${env:CAT}",
			want: "h/%29" + digits[1:] + "${env:CAT}",
		},
		{
			// ConnSchema overrides the /<schema> segment, so the ${env:SCHEMA}
			// placeholder is dropped.
			name: "escape added by formatting, jdbc",
			fn:   "ClassifyDatabricks",
			loc: "jdbc:databricks://h/${env:SCHEMA};httpPath=/sql/1.0/warehouses/w;ConnSchema=public" +
				";ConnCatalog=)" + digits[1:] + "${env:CAT}",
			want: "databricks://h:443/sql/1.0/warehouses/w?catalog=%29" + digits[1:] + "${env:CAT}&schema=public",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.fn+"/"+tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, fns[tc.fn](t, tc.loc))
		})
	}
}

// TestStripSecrets_ManyLiteralSentinels verifies that the sentinel search
// gets past a location that holds the sentinels for many salts, and keeps
// a placeholder password.
func TestStripSecrets_ManyLiteralSentinels(t *testing.T) {
	nonces := make([]string, 1000)
	for i := range nonces {
		nonces[i] = fmt.Sprintf("9999%06d00009999", i+1)
	}
	loc := "postgres://u:${env:P}@h/99990000000000${env:DB}?x=" + strings.Join(nonces, ",")
	require.Equal(t, loc, location.StripSecrets(loc))
}

// spellSentinels returns n placeholders, each preceded by digits that,
// with the start of the placeholder's own sentinel, spell the sentinel
// for salt 1, 3, 5 and so on of the location's first placeholder (index
// 0). That placeholder must come before the result in the location, and
// formatting must drop it. Each of those salts then gives a wrong result,
// so with n at maxAgreementRuns/2 (16) no two consecutive salts agree.
func spellSentinels(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "9999%06d0000${env:A%d}", 2*i+1, i)
	}
	return b.String()
}

// TestStripSecrets_SpelledSentinels verifies where crafted digit runs
// stop the salts agreeing: with 15 digit runs, StripSecrets keeps a
// placeholder secret value; with 16 (maxAgreementRuns/2), it falls back
// and drops the value like a literal secret, which leaks nothing.
func TestStripSecrets_SpelledSentinels(t *testing.T) {
	const prefix = "postgres://u:pw${env:P}@h/db?a="

	loc := prefix + spellSentinels(15) + "&token=${env:T}"
	require.Equal(t, "postgres://u@h/db?a="+spellSentinels(15)+"&token=${env:T}", location.StripSecrets(loc))

	loc = prefix + spellSentinels(16) + "&token=${env:T}"
	require.Equal(t, "postgres://u@h/db?a="+spellSentinels(16)+"&token=", location.StripSecrets(loc))
}
