package location_test

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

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
		{loc: "/path/to/data.xlsx", want: location.TypeFile},
		{loc: "relative/data.csv", want: location.TypeFile},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			require.Equal(t, tc.want, location.TypeOf(tc.loc))
		})
	}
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

// TestOutline verifies that Outline keeps no secret from a location,
// valid or not.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestOutline(t *testing.T) {
	const secret = "S3CRET"

	testCases := []struct {
		loc  string
		want string
	}{
		{loc: "", want: ""},
		{loc: "/path/to/sakila.db", want: "/path/to/sakila.db"},
		{loc: "relative/sakila.csv", want: "relative/sakila.csv"},
		{loc: `C:\data\sakila.db`, want: `C:\data\sakila.db`},
		{loc: "C:/data/sakila.db", want: "C:/data/sakila.db"},
		{loc: "sqlite3:///path/to/sakila.db", want: "sqlite3:///path/to/sakila.db"},
		{loc: "sqlite3:///path/to/sakila.db?_auth_pass=" + secret, want: "sqlite3:///path/to/sakila.db"},
		{loc: `sqlite3://C:\data\sakila.db`, want: `sqlite3://C:\data\sakila.db`},
		{loc: "duckdb:///data/sakila.duckdb#" + secret, want: "duckdb:///data/sakila.duckdb"},
		{loc: "sqlite3://alice:" + secret, want: "sqlite3://" + location.OutlineHidden},
		{loc: "sqlite3://alice:" + secret + "?tail@db/sakila", want: "sqlite3://" + location.OutlineHidden},
		{loc: "sqlite3:///C:/data/sakila.db", want: "sqlite3:///C:/data/sakila.db"},
		{loc: "duckdb://:memory:", want: "duckdb://:memory:"},
		{loc: "${env:PG_DSN}", want: "${env:PG_DSN}"},
		{loc: "${file:///run/secrets/pg.dsn}", want: "${file:///run/secrets/pg.dsn}"},
		{loc: "${keyring:pg/prod}", want: "${keyring:pg/prod}"},
		{loc: "${op://vault/item/password}", want: "${op://vault/item/password}"},
		{
			// A placeholder passes only for a known resolver with a plain
			// reference.
			loc:  "${env:postgres://alice:" + secret + "@db/x}",
			want: location.OutlineHidden,
		},
		{loc: "${x:alice:" + secret + "}", want: location.OutlineHidden},
		{loc: "u:" + secret, want: location.OutlineHidden},
		{loc: "postgres://alice:" + secret + "@host:5432/db", want: "postgres://host/db"},
		{loc: "postgres://alice@host/db?sslpassword=" + secret, want: "postgres://host/db"},
		{loc: "postgres://alice:" + secret + "@[::1]:5432/db", want: "postgres://[::1]/db"},
		{
			// A secret under a key that IsSecretQueryParam doesn't know.
			loc:  "databricks://alice@host:443/sql/1.0/warehouses/w?clientSecrt=" + secret,
			want: "databricks://host/sql/1.0/warehouses/w",
		},
		{
			// A port with no userinfo drops the path: it may be a password
			// typed before its "@".
			loc:  "postgres://alice:1234/" + secret,
			want: "postgres://alice",
		},
		{loc: "postgres://db:5432/sakila", want: "postgres://db"},
		{loc: "postgres://alice@db:5432/sakila", want: "postgres://db/sakila"},
		{loc: "https://example.com/data/sakila.csv", want: "https://example.com/data/sakila.csv"},
		{
			// A password holding "@" and "/", "?" or "#": the parser takes
			// the first "@" as the end of the userinfo.
			loc:  "postgres://alice:p@" + secret + "/word@db/sakila",
			want: "postgres://" + location.OutlineHidden,
		},
		{loc: "postgres://alice:p@" + secret + "?x@db/sakila", want: "postgres://" + location.OutlineHidden},
		{loc: "postgres://alice:p@" + secret + "#x@db/sakila", want: "postgres://" + location.OutlineHidden},
		{loc: "postgres://alice:p@ss@db/sakila", want: "postgres://" + location.OutlineHidden},
		{
			// Connection-string pairs in the host or path.
			loc:  "sqlserver://db;password=" + secret + ";database=x",
			want: "sqlserver://" + location.OutlineHidden,
		},
		{loc: "postgres://db/sakila;password=" + secret, want: "postgres://" + location.OutlineHidden},
		{loc: "postgres://db/sakila,password=" + secret, want: "postgres://" + location.OutlineHidden},
		{
			// A partially typed, all-digit password parses as a port.
			loc:  "postgres://alice:12345",
			want: "postgres://alice",
		},
		{
			// A "/" in the password ends the authority early.
			loc:  "postgres://alice:1234/" + secret + "@host/db",
			want: "postgres://" + location.OutlineHidden,
		},
		{
			// So does a "#" or a "?".
			loc:  "postgres://alice:1234#" + secret + "@host/db",
			want: "postgres://" + location.OutlineHidden,
		},
		{
			loc:  "postgres://alice:1234?" + secret + "@host/db",
			want: "postgres://" + location.OutlineHidden,
		},
		{loc: "postgres://alice:" + secret + "@ho st/db", want: "postgres://" + location.OutlineHidden},
		{
			loc:  "jdbc:databricks://host:443/default;UID=token;PWD=" + secret,
			want: "jdbc:databricks://" + location.OutlineHidden,
		},
		{
			// Only "jdbc:" may precede the scheme: anything else before
			// "://" that contains a colon may be "user:password".
			loc:  "alice:" + secret + "://host/db",
			want: location.OutlineHidden,
		},
		{loc: "postgres:alice:" + secret + "://host/db", want: location.OutlineHidden},
		{loc: "token:" + secret + "@host:443/sql/1.0/warehouses/w", want: location.OutlineHidden},
		{loc: "alice:" + secret + "@tcp(localhost:3306)/db", want: location.OutlineHidden},
		{loc: "alice:" + secret, want: location.OutlineHidden},
		{loc: "host=localhost user=u password=" + secret, want: location.OutlineHidden},
		{loc: "a b:" + secret + "@host://x", want: location.OutlineHidden},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got := location.Outline(tc.loc)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, secret)
		})
	}
}
