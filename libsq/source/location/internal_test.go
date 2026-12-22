package location

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

// parseTestCases seeds both TestParse and FuzzParse. The dbuser and
// dbpass constants are the credentials in its URLs.
const (
	dbuser = "sakila"
	dbpass = "p_ssW0rd"
)

var parseTestCases = []struct {
	loc     string
	want    Fields
	wantErr bool
	windows bool
}{
	{
		loc:  "/path/to/sakila.xlsx",
		want: Fields{Name: "sakila", Ext: ".xlsx"},
	},
	{
		loc:  "relative/path/to/sakila.xlsx",
		want: Fields{Name: "sakila", Ext: ".xlsx"},
	},
	{
		loc:  "./relative/path/to/sakila.xlsx",
		want: Fields{Name: "sakila", Ext: ".xlsx"},
	},
	{
		loc:  "https://server:8080/path/to/sakila.xlsx",
		want: Fields{Scheme: "https", Hostname: "server", Port: 8080, Name: "sakila", Ext: ".xlsx"},
	},
	{
		loc:  "http://server/path/to/sakila.xlsx?param=val&param2=val2",
		want: Fields{Scheme: "http", Hostname: "server", Name: "sakila", Ext: ".xlsx"},
	},
	{
		loc:     "sqlite3:/path/to/sakila.db",
		wantErr: true,
	}, // the scheme is malformed (should be "sqlite3://...")
	{
		loc: "sqlite3:///path/to/sakila.sqlite",
		want: Fields{
			DriverType: drivertype.SQLite, Scheme: "sqlite3", Name: "sakila", Ext: ".sqlite",
			DSN: "/path/to/sakila.sqlite",
		},
	},
	{
		loc:     `sqlite3://C:\path\to\sakila.sqlite`,
		windows: true,
		want: Fields{
			DriverType: drivertype.SQLite, Scheme: "sqlite3", Name: "sakila", Ext: ".sqlite",
			DSN: `C:\path\to\sakila.sqlite`,
		},
	},
	{
		loc:     `sqlite3://C:\path\to\sakila.sqlite?param=val`,
		windows: true,
		want: Fields{
			DriverType: drivertype.SQLite, Scheme: "sqlite3", Name: "sakila", Ext: ".sqlite",
			DSN: `C:\path\to\sakila.sqlite?param=val`,
		},
	},
	{
		loc: "sqlite3:///path/to/sakila",
		want: Fields{
			DriverType: drivertype.SQLite, Scheme: "sqlite3", Name: "sakila", DSN: "/path/to/sakila",
		},
	},
	{
		// sqlite3 with a "?param" suffix: the params are snipped off
		// the name/ext but retained in the DSN.
		loc: "sqlite3:///path/to/sakila.db?_auth_pass=hunter2",
		want: Fields{
			DriverType: drivertype.SQLite, Scheme: "sqlite3", Name: "sakila", Ext: ".db",
			DSN: "/path/to/sakila.db?_auth_pass=hunter2",
		},
	},
	{
		// duckdb with a "?param" suffix.
		loc: "duckdb:///path/to/sakila.duckdb?access_mode=READ_ONLY",
		want: Fields{
			DriverType: drivertype.DuckDB, Scheme: "duckdb", Name: "sakila", Ext: ".duckdb",
			DSN: "/path/to/sakila.duckdb?access_mode=READ_ONLY",
		},
	},
	{
		loc: "sqlite3://path/to/sakila.db",
		want: Fields{
			DriverType: drivertype.SQLite, Scheme: "sqlite3", Name: "sakila", Ext: ".db", DSN: "path/to/sakila.db",
		},
	},
	{
		loc: "sqlite3:///path/to/sakila.db",
		want: Fields{
			DriverType: drivertype.SQLite, Scheme: "sqlite3", Name: "sakila", Ext: ".db", DSN: "/path/to/sakila.db",
		},
	},
	{
		loc:     "duckdb:/path/to/sakila.duckdb",
		wantErr: true,
	}, // the scheme is malformed (should be "duckdb://...")
	{
		loc: "duckdb:///path/to/sakila.duckdb",
		want: Fields{
			DriverType: drivertype.DuckDB, Scheme: "duckdb", Name: "sakila", Ext: ".duckdb",
			DSN: "/path/to/sakila.duckdb",
		},
	},
	{
		loc:     `duckdb://C:\path\to\sakila.duckdb`,
		windows: true,
		want: Fields{
			DriverType: drivertype.DuckDB, Scheme: "duckdb", Name: "sakila", Ext: ".duckdb",
			DSN: `C:\path\to\sakila.duckdb`,
		},
	},
	{
		loc:     `duckdb://C:\path\to\sakila.duckdb?param=val`,
		windows: true,
		want: Fields{
			DriverType: drivertype.DuckDB, Scheme: "duckdb", Name: "sakila", Ext: ".duckdb",
			DSN: `C:\path\to\sakila.duckdb?param=val`,
		},
	},
	{
		loc: "duckdb:///path/to/sakila",
		want: Fields{
			DriverType: drivertype.DuckDB, Scheme: "duckdb", Name: "sakila", DSN: "/path/to/sakila",
		},
	},
	{
		loc: "duckdb://path/to/sakila.db",
		want: Fields{
			DriverType: drivertype.DuckDB, Scheme: "duckdb", Name: "sakila", Ext: ".db", DSN: "path/to/sakila.db",
		},
	},
	{
		loc: "duckdb:///path/to/sakila.db",
		want: Fields{
			DriverType: drivertype.DuckDB, Scheme: "duckdb", Name: "sakila", Ext: ".db", DSN: "/path/to/sakila.db",
		},
	},
	{
		loc: "sqlserver://sakila:p_ssW0rd@localhost?database=sakila",
		want: Fields{
			DriverType: drivertype.MSSQL, Scheme: "sqlserver", User: dbuser, Pass: dbpass, Hostname: "localhost",
			Name: "sakila", DSN: "sqlserver://sakila:p_ssW0rd@localhost?database=sakila",
		},
	},
	{
		loc: "sqlserver://sakila:p_ssW0rd@server:1433?database=sakila",
		want: Fields{
			DriverType: drivertype.MSSQL, Scheme: "sqlserver", User: dbuser, Pass: dbpass, Hostname: "server",
			Port: 1433, Name: "sakila",
			DSN: "sqlserver://sakila:p_ssW0rd@server:1433?database=sakila",
		},
	},
	{
		loc: "postgres://sakila:p_ssW0rd@localhost/sakila?sslmode=disable",
		want: Fields{
			DriverType: drivertype.Pg, Scheme: "postgres", User: dbuser, Pass: dbpass, Hostname: "localhost",
			Name: "sakila", DSN: "dbname=sakila host=localhost password=p_ssW0rd sslmode=disable user=sakila",
		},
	},
	{
		loc: "postgres://sakila:p_ssW0rd@server:5432/sakila?sslmode=disable",
		want: Fields{
			DriverType: drivertype.Pg, Scheme: "postgres", User: dbuser, Pass: dbpass, Hostname: "server", Port: 5432,
			Name: "sakila",
			DSN:  "dbname=sakila host=server password=p_ssW0rd port=5432 sslmode=disable user=sakila",
		},
	},
	{
		loc: "clickhouse://sakila:p_ssW0rd@server:9000/sakila",
		want: Fields{
			DriverType: drivertype.ClickHouse, Scheme: "clickhouse", User: dbuser, Pass: dbpass, Hostname: "server", Port: 9000,
			Name: "sakila",
			DSN:  "clickhouse://sakila:p_ssW0rd@server:9000/sakila",
		},
	},
	{
		loc: "mysql://sakila:p_ssW0rd@localhost/sakila",
		want: Fields{
			DriverType: drivertype.MySQL, Scheme: "mysql", User: dbuser, Pass: dbpass, Hostname: "localhost",
			Name: "sakila", DSN: "sakila:p_ssW0rd@tcp(localhost:3306)/sakila",
		},
	},
	{
		loc: "mysql://sakila:p_ssW0rd@server:3306/sakila",
		want: Fields{
			DriverType: drivertype.MySQL, Scheme: "mysql", User: dbuser, Pass: dbpass, Hostname: "server", Port: 3306,
			Name: "sakila", DSN: "sakila:p_ssW0rd@tcp(server:3306)/sakila",
		},
	},
	{
		loc: "oracle://sakila:p_ssW0rd@server:1521/sakila",
		want: Fields{
			DriverType: drivertype.Oracle, Scheme: "oracle", User: dbuser, Pass: dbpass, Hostname: "server", Port: 1521,
			Name: "sakila", DSN: "oracle://sakila:p_ssW0rd@server:1521/sakila",
		},
	},
	{
		// ClickHouse database via the path component.
		loc: "clickhouse://sakila:p_ssW0rd@localhost/sakila",
		want: Fields{
			DriverType: drivertype.ClickHouse, Scheme: "clickhouse", User: dbuser, Pass: dbpass, Hostname: "localhost",
			Name: "sakila", DSN: "clickhouse://sakila:p_ssW0rd@localhost:9000/sakila",
		},
	},
	{
		// ClickHouse database via the ?database= query param (empty path).
		loc: "clickhouse://sakila:p_ssW0rd@localhost:9000?database=mydb",
		want: Fields{
			DriverType: drivertype.ClickHouse, Scheme: "clickhouse", User: dbuser, Pass: dbpass, Hostname: "localhost",
			Port: 9000, Name: "mydb", DSN: "clickhouse://sakila:p_ssW0rd@localhost:9000/?database=mydb",
		},
	},
	{
		// rqlite: full userinfo, port, and path.
		loc: "rqlite://sakila:p_ssW0rd@server:4001/sakila",
		want: Fields{
			DriverType: drivertype.Rqlite, Scheme: "rqlite", User: dbuser, Pass: dbpass, Hostname: "server",
			Port: 4001, Name: "sakila", DSN: "rqlite://sakila:p_ssW0rd@server:4001/sakila",
		},
	},
	{
		// rqlite without userinfo.
		loc: "rqlite://server:4001",
		want: Fields{
			DriverType: drivertype.Rqlite, Scheme: "rqlite", Hostname: "server", Port: 4001,
			DSN: "rqlite://server:4001",
		},
	},
	{
		// rqlite with a bad (non-numeric) port: error.
		loc:     "rqlite://server:notaport",
		wantErr: true,
	},
	{
		// rqlite malformed (unterminated IPv6 bracket): error.
		loc:     "rqlite://server:4001/db?x=y\x7f",
		wantErr: true,
	},
	{
		// sqlserver with a bad port: error.
		loc:     "sqlserver://sakila:p_ssW0rd@server:notaport?database=sakila",
		wantErr: true,
	},
	{
		// HTTP URL with a non-numeric port: Atoi fails, error.
		loc:     "http://server:notaport/data.csv",
		wantErr: true,
	},
	{
		// A scheme dburl accepts but sq does not support hits the
		// switch default and errors (without echoing the password).
		loc:     "cockroachdb://sakila:p_ssW0rd@server/sakila",
		wantErr: true,
	},
}

func TestParse(t *testing.T) {
	for _, tc := range parseTestCases {
		t.Run(tu.Name(1, Redact(tc.loc)), func(t *testing.T) {
			if tc.windows && runtime.GOOS != "windows" {
				return
			}

			tc.want.Loc = tc.loc // set this here rather than verbosely in the setup
			got, gotErr := Parse(tc.loc)
			if tc.wantErr {
				require.Error(t, gotErr)
				require.Nil(t, got)
				return
			}

			require.NoError(t, gotErr)
			require.Equal(t, tc.want, *got)
		})
	}
}

// TestRedactRaw_EdgeCases exercises redactRaw branches not reached via
// the well-formed inputs in the external Redact tests: the empty-string
// fast path and the http parse-error fallback to best-effort redaction.
func TestRedactRaw_EdgeCases(t *testing.T) {
	require.Equal(t, "", redactRaw("", nil))

	// A malformed http URL that url.ParseRequestURI rejects (control
	// char) must fall back to best-effort redaction, not leak the
	// inline password.
	got := redactRaw("http://alice:hunter2@host/db\x7f", nil)
	require.NotContains(t, got, "hunter2")
	require.Contains(t, got, "xxxxx")

	// Same for a malformed rqlite URL.
	got = redactRaw("rqlite://alice:hunter2@[::1", nil)
	require.NotContains(t, got, "hunter2")
	require.Contains(t, got, "xxxxx")

	// A DSN that dburl cannot parse falls back to best-effort too.
	got = redactRaw("postgres://alice:hunter2@host:badport/db", nil)
	require.NotContains(t, got, "hunter2")
	require.Contains(t, got, "xxxxx")
}

// TestReplaceSecretQueryValues_UnescapeFallback covers the branch where
// a query key cannot be URL-unescaped (a stray '%' not followed by two
// hex digits): the raw key is used for the secret check instead, and a
// secret-bearing key is still masked.
func TestReplaceSecretQueryValues_UnescapeFallback(t *testing.T) {
	// "%zz" is not a valid percent-escape, so QueryUnescape fails and
	// the raw key is used for the secret check. The raw key still ends
	// in "password", so the value is masked.
	got := replaceSecretQueryValues("my%zzpassword=hunter2", "xxxxx", nil)
	require.NotContains(t, got, "hunter2")
	require.Contains(t, got, "xxxxx")

	// A non-secret key with an invalid escape: unescape fails, raw key
	// used, no match, value left intact.
	got = replaceSecretQueryValues("my%zzkey=plainval", "xxxxx", nil)
	require.Equal(t, "my%zzkey=plainval", got)
}

// TestRedact_NoRefsWithDollar covers the Redact branch where loc
// contains "${" but no well-formed placeholder ref, which the
// table-driven external test doesn't hit.
func TestRedact_NoRefsWithDollar(t *testing.T) {
	// loc contains "${" but ExtractRefs finds no well-formed ref (the
	// brace is unterminated), so Redact takes the redactRaw(loc, nil)
	// path. The inline password must still be masked.
	got := Redact("postgres://alice:hunter2@host/db?x=${")
	require.NotContains(t, got, "hunter2")
}

// TestIsFpath exercises the heuristics in isFpath that decide whether a
// location is a plain filesystem path (vs a URL, a driver-scheme DSN, or
// a placeholder template).
func TestIsFpath(t *testing.T) {
	testCases := []struct {
		loc    string
		wantOK bool
	}{
		{loc: "/abs/path/data.csv", wantOK: true},
		{loc: "relative/data.csv", wantOK: true},
		{loc: "data.csv", wantOK: true},
		// '$$' escapes to a literal '$': ref-free, still a path.
		{loc: "q$$exports/data.csv", wantOK: true},
		// A colon is legal in a filename on Unix: the leading token isn't a
		// known scheme, so these stay paths rather than being read as a
		// driver DSN (gh #859).
		{loc: "./dump.sqlite3:old.db", wantOK: true},
		{loc: "./my-duckdb:thing.db", wantOK: true},
		// A bare Windows volume "C:" is not a known scheme, so a drive path
		// is treated as a path, dissolving the gh #797 trap without a
		// dedicated drive-letter branch.
		{loc: `C:\db.sqlite`, wantOK: true},
		// An unknown scheme with no "://" authority is treated as a path,
		// consistent with the no-slash form already being a path.
		{loc: "weird:notes.db", wantOK: true},
		{loc: "weird:/notes/x.db", wantOK: true},
		// A leading token matching a *network* DB scheme but lacking a
		// "://" authority is a colon-bearing filename, not a DSN (network
		// DSNs are always "scheme://..."), so it stays a path. Only the
		// file-DB schemes have a bare "scheme:path" DSN form.
		{loc: "postgres:notes.csv", wantOK: true},
		{loc: "mysql:data.csv", wantOK: true},
		// Any "scheme://" authority form is a URL, never a path, whether
		// the scheme is known or not (the latter avoids mangling a mistyped
		// URL into a garbage path before it fails downstream).
		{loc: "http://acme.com/data.csv", wantOK: false},
		{loc: "https://acme.com/data.csv", wantOK: false},
		{loc: "postgres://u:p@host/db", wantOK: false},
		{loc: "weird://host/x.db", wantOK: false},
		// File-DB driver schemes are not bare file paths.
		{loc: "sqlite3:sakila.db", wantOK: false},
		{loc: "sqlite:sakila.db", wantOK: false},
		{loc: `sqlite3:C:\db`, wantOK: false},
		{loc: "duckdb:foo.duckdb", wantOK: false},
		// Scheme matching is case-sensitive, consistent with Parse and
		// munging: an off-case "SQLITE3:" is not a DSN sq recognizes, so
		// it stays a path and is absolutized (otherwise isFpath would
		// disagree with the rest of the pipeline and skip absolutizing a
		// real file named "SQLITE3:foo.db").
		{loc: "SQLITE3:sakila.db", wantOK: true},
		// A known scheme with a malformed single slash is still not a path.
		{loc: "sqlite3:/path/to/file", wantOK: false},
		// Well-formed placeholder: resolves at use time, not a path.
		{loc: "${env:DB_PATH}", wantOK: false},
		// Malformed placeholder syntax: also excluded.
		{loc: "sakila${env:.db", wantOK: false},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			_, ok := isFpath(tc.loc)
			require.Equal(t, tc.wantOK, ok)
		})
	}
}

// TestIsRootedNoVolume exercises the predicate behind the Windows
// rooted-no-volume branch of absTemplatePath. The branch itself is
// reachable only on Windows (on Unix a rooted path is absolute, and
// '\' is not a separator), so the backslash and volume-bearing cases
// are GOOS-gated; the separator-free cases hold everywhere.
func TestIsRootedNoVolume(t *testing.T) {
	require.False(t, isRootedNoVolume(""))
	require.False(t, isRootedNoVolume("foo"))
	require.False(t, isRootedNoVolume("./foo"))
	require.True(t, isRootedNoVolume("/foo"),
		"'/' is a separator on every GOOS, and VolumeName('/foo') is empty")

	if runtime.GOOS == "windows" {
		require.True(t, isRootedNoVolume(`\foo`))
		require.False(t, isRootedNoVolume(`C:\foo`), "volume present: absolute, not this case")
		require.False(t, isRootedNoVolume(`C:foo`), "drive-relative: not rooted")
		require.False(t, isRootedNoVolume(`\\server\c$\foo`), "UNC: volume present")
	} else {
		require.False(t, isRootedNoVolume(`\foo`), "'\\' is not a separator on Unix")
	}
}

// TestJoinVolumeTemplatePath verifies the attribution rule of the
// rooted-no-volume join: the volume (filesystem-derived bytes) is
// escaped, while the typed path bytes pass through exactly as typed.
// The table inputs are already-clean backslash-style strings, on which
// filepath.Clean is the identity on every GOOS, so these assertions
// are effective cross-platform even though absTemplatePath reaches
// the join only on Windows. The trailing ".."-cleaning case depends
// on Windows separator semantics and is GOOS-gated.
func TestJoinVolumeTemplatePath(t *testing.T) {
	testCases := []struct {
		volume string
		p      string
		want   string
	}{
		{volume: "", p: `\foo`, want: `\foo`},
		{volume: "C:", p: `\foo\sakila.db`, want: `C:\foo\sakila.db`},
		// UNC administrative share: the volume's '$' is escaped.
		{volume: `\\server\c$`, p: `\data\sakila.db`, want: `\\server\c$$\data\sakila.db`},
		// Typed '$$' in p is preserved as typed, not re-escaped.
		{volume: `\\server\c$`, p: `\q$$x\sakila.db`, want: `\\server\c$$\q$$x\sakila.db`},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.volume, tc.p), func(t *testing.T) {
			require.Equal(t, tc.want, joinVolumeTemplatePath(tc.volume, tc.p))
		})
	}

	// Unescaping the joined template recovers the true filesystem path.
	got := joinVolumeTemplatePath(`\\server\c$`, `\q$$x\sakila.db`)
	require.Equal(t, `\\server\c$\q$x\sakila.db`, secret.Unescape(got))

	if runtime.GOOS == "windows" {
		// Clean resolves ".." segments, matching filepath.Abs semantics.
		require.Equal(t, `C:\bar.db`, joinVolumeTemplatePath("C:", `\foo\..\bar.db`))
	}
}

// TestAbsTemplatePath_RootedNoVolume_Windows exercises the
// rooted-no-volume branch of absTemplatePath end to end: from inside
// a '$'-bearing cwd, a rooted but volume-less path must resolve
// against the cwd's volume root (matching filepath.Abs), not be
// joined under the escaped cwd. Rooted-no-volume paths exist only on
// Windows (on Unix a rooted path is absolute and takes the IsAbs fast
// path), so this test is Windows-only; the helpers it composes are
// covered cross-platform by TestIsRootedNoVolume and
// TestJoinVolumeTemplatePath.
func TestAbsTemplatePath_RootedNoVolume_Windows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("rooted-no-volume paths exist only on Windows")
	}

	dir := filepath.Join(tu.TempDir(t), "q$exports")
	require.NoError(t, os.Mkdir(dir, 0o750))
	t.Chdir(dir)
	cwd, err := os.Getwd()
	require.NoError(t, err)

	const rooted = `\foo\sakila.db`
	got, err := absTemplatePath(rooted)
	require.NoError(t, err)
	require.Equal(t, secret.Escape(filepath.VolumeName(cwd))+rooted, got)

	// Parity with filepath.Abs: unescaping the template yields exactly
	// what Abs produces for the same input.
	wantAbs, err := filepath.Abs(rooted)
	require.NoError(t, err)
	require.Equal(t, wantAbs, secret.Unescape(got))
}

// TestPickSentinels verifies that the placeholder-substitution sentinel
// chooser avoids collisions with literal strings in loc. The sentinel
// format is "9999%03d%07d9999" (4 + salt(3) + idx(7) + 4 = 18 digits);
// if loc legitimately contains such a substring (e.g. an 18-digit
// number in a query parameter), the chooser must bump the salt until
// no candidate collides.
func TestPickSentinels(t *testing.T) {
	tests := []struct {
		name string
		loc  string
		n    int
	}{
		{
			name: "no collision",
			loc:  "postgres://alice:pw@host/db",
			n:    2,
		},
		{
			name: "collision on salt=0",
			// Embed exactly the default-salt sentinel "999900000000009999"
			// in a query parameter; the chooser must move past salt=0.
			loc: "postgres://alice:${env:PW}@host/db?nonce=999900000000009999",
			n:   1,
		},
		{
			name: "collision on multiple consecutive salts",
			// Embed sentinels for salt 0, 1, 2 — the chooser should
			// find salt=3 (or later) and succeed.
			loc: "postgres://alice:${env:PW}@host/db?nonce=999900000000009999&n=999900100000009999&m=999900200000009999",
			n:   1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, _, ok := pickSentinelsFrom(tc.loc, tc.n, 0)
			require.True(t, ok)
			require.Len(t, got, tc.n)
			for _, s := range got {
				require.NotContains(t, tc.loc, s,
					"sentinel %q must not already appear in loc", s)
			}
		})
	}
}

// TestPlaceholders_AdjacentDigitsFormSentinel checks that a placeholder
// stays in place when literal digits next to another placeholder spell its
// sentinel: "99990000000000" before the second sentinel spells the first,
// for salt 0. The first placeholder is the password, or the warehouse ID in
// the Databricks short form, which formatting drops, so restoring by first
// match used to put it in place of the digits (#2085). A percent-encoded copy
// of the digits does the same once decoded.
// decodedTailPairs holds a query pair for every salt, each "%39%39" followed by
// the salt and seven zeros, then a placeholder: decoded, a copy of the tail of
// that salt's first sentinel.
var decodedTailPairs = func() string {
	pairs := make([]string, maxSaltAttempts)
	for i := range pairs {
		pairs[i] = fmt.Sprintf("item=%%39%%39%03d0000000${env:X}", i)
	}
	return strings.Join(pairs, "&")
}()

func TestPlaceholders_AdjacentDigitsFormSentinel(t *testing.T) {
	const digits = "99990000000000"
	const escaped = "%39%39%39%390000000000"

	testCases := []struct {
		name string
		got  func(t *testing.T) string
		want string
	}{
		{
			name: "short_postgres",
			got:  func(*testing.T) string { return Short("postgres://u:${env:P}@h/" + digits + "${env:DB}") },
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			name: "short_sqlserver",
			got:  func(*testing.T) string { return Short("sqlserver://u:${env:P}@h?database=" + digits + "${env:DB}") },
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			name: "short_databricks",
			got: func(*testing.T) string {
				return Short("databricks://token:fake@ws.cloud.databricks.com:443/sql/1.0/warehouses/${env:WH}?catalog=" +
					digits + "${env:CAT}")
			},
			want: "ws/" + digits + "${env:CAT}",
		},
		{
			name: "redact_postgres",
			got:  func(*testing.T) string { return Redact("postgres://u:${env:P}@h/" + digits + "${env:DB}") },
			want: "postgres://u:xxxxx@h/" + digits + "${env:DB}",
		},
		{
			name: "redact_postgres_escaped",
			got:  func(*testing.T) string { return Redact("postgres://u:${env:P}@h/" + escaped + "${env:DB}") },
			want: "postgres://u:xxxxx@h/" + escaped + "${env:DB}",
		},
		{
			name: "strip_postgres",
			got:  func(*testing.T) string { return StripSecrets("postgres://u:${env:P}@h/" + digits + "${env:DB}") },
			want: "postgres://u:${env:P}@h/" + digits + "${env:DB}",
		},
		{
			// Escaping "é" as "%C3%A9" supplies the digit that completes
			// the first sentinel.
			name: "redact_escaped_byte_before_digits",
			got:  func(*testing.T) string { return Redact("postgres://u:${env:P}@h/é999" + digits[4:] + "${env:DB}") },
			want: "postgres://u:xxxxx@h/%C3%A9999" + digits[4:] + "${env:DB}",
		},
		{
			// Decoding "%2" and a sentinel consumes the sentinel's first
			// digit. The placeholders must survive.
			name: "strip_percent_before_placeholder",
			got: func(*testing.T) string {
				return StripSecrets("postgres://u:${env:P}@h/db?application_name=%2${env:HEX}")
			},
			want: "postgres://u:${env:P}@h/db?application_name=%2${env:HEX}",
		},
		{
			name: "classify_databricks_percent_before_placeholder",
			got: func(t *testing.T) string {
				t.Helper()
				loc, _, err := ClassifyDatabricks(
					"databricks://token:${env:PAT}@ws.cloud.databricks.com:443/sql/1.0/warehouses/abc%2${env:HEX}", false,
				)
				require.NoError(t, err)
				return loc
			},
			want: "databricks://token:${env:PAT}@ws.cloud.databricks.com:443/sql/1.0/warehouses/abc%2${env:HEX}",
		},
		{
			// Each pair decodes to a copy of one salt's first tail, but no
			// whole sentinel, so the salt search mustn't run out.
			name: "strip_decoded_tails_every_salt",
			got: func(*testing.T) string {
				return StripSecrets("postgres://u:${env:P}@h/db?" + decodedTailPairs)
			},
			want: "postgres://u:${env:P}@h/db?" + decodedTailPairs,
		},
		{
			// Escaping ")" as "%29" supplies the digits that complete the
			// sentinel.
			name: "classify_databricks_escaped_byte_before_digits",
			got: func(t *testing.T) string {
				t.Helper()
				loc, _, err := ClassifyDatabricks(
					"databricks://token:p)999"+digits[4:]+"${env:P}@ws.cloud.databricks.com/sql/1.0/warehouses/abc", false,
				)
				require.NoError(t, err)
				return loc
			},
			want: "databricks://token:p%29999" + digits[4:] + "${env:P}@ws.cloud.databricks.com:443/sql/1.0/warehouses/abc",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.got(t))
		})
	}
}

// TestPlaceholders_PartialEscape verifies that a placeholder right after a
// partial percent escape, a "%" with zero or one hex digit, is never shown
// or stored as sentinel digits, and that ClassifyDatabricks never stores it
// without its escape (gh2095). Where formatting decodes the escape together
// with the sentinel's first digits, display falls back to formatting
// without preserving placeholders, and ClassifyDatabricks returns an error.
// Where it doesn't decode, the placeholder survives as before. Display can
// still lose an escape in the known limit described at restoreSentinels.
func TestPlaceholders_PartialEscape(t *testing.T) {
	const dbxHost = "ws.cloud.databricks.com"

	testCases := []struct {
		fn   func(string) string
		loc  string
		want string
	}{
		// Short decodes the path and the SQL Server database name.
		{Short, "postgres://u:${env:P}@h/db%2${env:X}", "postgres://u:xxxxx@h/db%2${env:X}"},
		{Short, "postgres://u:${env:P}@h/db%4${env:X}", "postgres://u:xxxxx@h/db%4${env:X}"},
		{Short, "postgres://u:${env:P}@h/db%${env:X}", "postgres://u:xxxxx@h/db%${env:X}"},
		{Short, "postgres://u:${env:P}@h/db%3${env:X}", "postgres://u:xxxxx@h/db%3${env:X}"},
		// The database name with a partial escape doesn't decode, so it's
		// left out.
		{Short, "sqlserver://u:${env:P}@h?database=%4${env:X}", "u@h"},
		{Short, "sqlserver://u:${env:P}@h?database=%3${env:X}", "u@h"},
		{Short, "postgres://${env:U}:pw@h/db%2${env:X}", "postgres://${env:U}:xxxxx@h/db%2${env:X}"},
		{Short, "postgres://u:%2${env:P}@h/db", "u@h/db"},
		{
			// Decoding "%25" puts a literal "%2" before a copy of the
			// password's sentinel, spelled by decoded digits and the start
			// of the ${env:DB} sentinel.
			Short, "postgres://u:%2${env:P}@h/%252999%390000000000${env:DB}",
			"postgres://u:xxxxx@h/%252999%390000000000${env:DB}",
		},
		// Redact re-escapes the username with uppercase hex.
		{Redact, "postgres://%a${env:A}:secret@h/db", "postgres://%A${env:A}:xxxxx@h/db"},
		{Short, "databricks://token:${env:P}@" + dbxHost + "/sql/1.0/warehouses/abc?catalog=%2${env:X}", "ws/%2${env:X}"},

		// Redact keeps the path and query escapes as typed in its output,
		// and masks the password, so the placeholders there survive.
		// StripSecrets removes whole values as text. A secret value that
		// mixes literal text and a placeholder is masked or dropped like a
		// literal secret.
		{Redact, "postgres://u:${env:P}@h/db%2${env:X}", "postgres://u:xxxxx@h/db%2${env:X}"},
		{Redact, "postgres://u:${env:P}@h/db?password=%2${env:X}", "postgres://u:xxxxx@h/db?password=xxxxx"},
		{Redact, "postgres://u:%4${env:P}@h/db", "postgres://u:xxxxx@h/db"},
		{StripSecrets, "postgres://u:${env:P}@h/db%4${env:X}", "postgres://u:${env:P}@h/db%4${env:X}"},
		{
			StripSecrets, "postgres://u:${env:P}@h/db?application_name=%${env:X}",
			"postgres://u:${env:P}@h/db?application_name=%${env:X}",
		},
		{StripSecrets, "postgres://u:${env:P}@h/db?password=%2${env:X}", "postgres://u:${env:P}@h/db?password="},
		{
			// The path's digits are the remnant of the dropped query
			// value's sentinel, which doesn't matter to StripSecrets.
			StripSecrets, "postgres://u:${env:P}@h/00000000019999?password=%2${env:X}",
			"postgres://u:${env:P}@h/00000000019999?password=",
		},

		// When a sentinel can't be restored, the fallback doesn't read the
		// placeholders' text, so a "#" or ":" in it doesn't hide a literal
		// secret from masking.
		{
			Short, "postgres://u@h/db%2${env:X}?sslrootcert=${file:/certs/#1.pem}&password=s3cret",
			"postgres://u@h/db%2${env:X}?sslrootcert=${file:/certs/#1.pem}&password=xxxxx",
		},
		{
			Redact, "postgres://%4${env:U}@h/db?sslrootcert=${file:/certs/#1.pem}&password=s3cret",
			"postgres://%4${env:U}@h/db?sslrootcert=${file:/certs/#1.pem}&password=xxxxx",
		},
		{
			Short, "https://h/a%2${env:X}.csv?x=${file:/a#b}&token=s3cret",
			"https://h/a%2${env:X}.csv?x=${file:/a#b}&token=xxxxx",
		},
		// The path's digits are the remnant of the password's sentinel, so
		// the fallback runs.
		{Redact, "u:s3cret%${env:P}@h/00000000009999", "u:xxxxx@h/00000000009999"},
		// In the fallback, a location whose base is a placeholder still
		// has its query masked, and a value that is only a placeholder is
		// kept.
		{
			Short, "${env:URL}?token=s3cret&password=%2${env:P}&x=00000000019999",
			"${env:URL}?token=xxxxx&password=xxxxx&x=00000000019999",
		},
		{
			Short, "clickhouse://u:s3cret@h:5432/db%2${env:Z}?token=${env:Y}",
			"clickhouse://u:xxxxx@h:5432/db%2${env:Z}?token=${env:Y}",
		},
		// Text next to a placeholder, or decoded or case-folded text, that
		// spells a token moves the fallback to the next salt, so no
		// placeholder is restored in the wrong place.
		{Short, "https://h/zqgygq${env:B}/a%2${env:X}.csv", "https://h/zqgygq${env:B}/a%2${env:X}.csv"},
		{Short, "postgres://u:${env:A}@h/zqgygq${env:B}%2${env:C}", "postgres://u:xxxxx@h/zqgygq${env:B}%2${env:C}"},
		{Short, "postgres://u@h/zqgygqz%2${env:X}", "postgres://u@h/zqgygqz%2${env:X}"},
		// A token in a placeholder's own text would match there when a
		// later token is restored.
		{Short, "https://h/${file:/zqgyhqz}/a%2${env:X}.csv", "https://h/${file:/zqgyhqz}/a%2${env:X}.csv"},
		{Short, "postgres://u%2${env:zqgyhqz}@h/db?token=${env:B}", "postgres://u%2${env:zqgyhqz}@h/db?token=${env:B}"},
		{Short, "postgres://u@h/%7Aqgygqz%2${env:X}", "postgres://u@h/%7Aqgygqz%2${env:X}"},
		{
			// Redact lowercases the scheme.
			Redact, "postgres+ZQGYGQ${env:S}://u@h/db?token=%2${env:P}&x=00000000019999",
			"postgres+zqgygq${env:S}://u@h/db?token=xxxxx&x=00000000019999",
		},

		// The "%" makes "%99", which decoding consumes along with the
		// dropped password's sentinel. "%39" decodes to the digits that,
		// with the start of the ${env:DB} sentinel, spell a copy of it.
		{Short, "postgres://u:%${env:P}@h/999%390000000000${env:DB}", "postgres://u:xxxxx@h/999%390000000000${env:DB}"},
		{
			Short, "sqlserver://u:%${env:P}@h?database=999%390000000000${env:DB}",
			"sqlserver://u:xxxxx@h?database=999%390000000000${env:DB}",
		},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got := tc.fn(tc.loc)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, "s3cret")
			// Digits like a sentinel's remnant can only come from a
			// sentinel, unless the location has them itself.
			sentinelDigits := regexp.MustCompile(`\d{10}9999`)
			if !sentinelDigits.MatchString(tc.loc) {
				require.NotRegexp(t, sentinelDigits, strings.ReplaceAll(got, "999%39", ""), "no sentinel digits")
			}
		})
	}

	classifyCases := []struct {
		loc     string
		want    string
		wantErr bool
	}{
		// The classifier decodes the userinfo, so the PAT would be stored
		// as "I" and sentinel digits.
		{loc: "databricks://token:%4${env:X}@" + dbxHost + "/sql/1.0/warehouses/abc", wantErr: true},
		{
			// It re-escapes "%a" and the sentinel's first digit as "%A9".
			loc:  "databricks://token:%a${env:X}@" + dbxHost + "/sql/1.0/warehouses/abc",
			want: "databricks://token:%A${env:X}@" + dbxHost + ":443/sql/1.0/warehouses/abc",
		},
		{
			// The literal "%25" and "3" decode to "%3", which is escaped
			// again as "%253", but the partial escape "%3" is lost.
			loc: "databricks://token:%253%3${env:X}@" + dbxHost + "/sql/1.0/warehouses/abc", wantErr: true,
		},
		{
			// "%3" and "9" decode to "9", which rebuilds the sentinel, so
			// the PAT would be stored without its "%3".
			loc: "databricks://token:%3${env:X}@" + dbxHost + "/sql/1.0/warehouses/abc", wantErr: true,
		},
		{
			// It escapes ")" again as "%29", so the sentinel survives.
			loc:  "databricks://token:%2${env:X}@" + dbxHost + "/sql/1.0/warehouses/abc",
			want: "databricks://token:%2${env:X}@" + dbxHost + ":443/sql/1.0/warehouses/abc",
		},
		{
			loc:  "databricks://token:%${env:X}@" + dbxHost + "/sql/1.0/warehouses/abc",
			want: "databricks://token:%${env:X}@" + dbxHost + ":443/sql/1.0/warehouses/abc",
		},
		{
			loc:  "databricks://token:${env:P}@" + dbxHost + "/sql/1.0/warehouses/abc?catalog=%2${env:X}",
			want: "databricks://token:${env:P}@" + dbxHost + ":443/sql/1.0/warehouses/abc?catalog=%2${env:X}",
		},
		{
			// A JDBC value isn't URL-escaped, so "%4" is literal text and
			// its "%" is escaped in the canonical form.
			loc:  "jdbc:databricks://" + dbxHost + ":443;httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=%4${env:X}",
			want: "databricks://token:%254${env:X}@" + dbxHost + ":443/sql/1.0/warehouses/abc",
		},
		{
			loc:  "jdbc:databricks://" + dbxHost + ":443;httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=%3${env:X}",
			want: "databricks://token:%253${env:X}@" + dbxHost + ":443/sql/1.0/warehouses/abc",
		},
		{
			// The /<schema> segment isn't URL-escaped either.
			loc:  "jdbc:databricks://" + dbxHost + ":443/%4${env:S};httpPath=/sql/1.0/warehouses/abc",
			want: "databricks://" + dbxHost + ":443/sql/1.0/warehouses/abc?schema=%254${env:S}",
		},
		{
			// A JDBC host is decoded like a URL's, so "%C" and the
			// sentinel's first digit would become a byte in the host.
			loc:     "jdbc:databricks://h%C${env:X}.cloud.databricks.com:443;httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=p",
			wantErr: true,
		},
		{
			loc:     "jdbc:databricks://ws%c${env:X}.cloud.databricks.com:443;httpPath=/sql/1.0/warehouses/abc",
			wantErr: true,
		},
		{loc: "jdbc:spark://%${env:H}:443;httpPath=/sql/1.0/warehouses/abc", wantErr: true},
		{
			loc:  "jdbc:spark://" + dbxHost + ":443;httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=%4${env:X}",
			want: "databricks://token:%254${env:X}@" + dbxHost + ":443/sql/1.0/warehouses/abc",
		},
		{
			loc:  "JDBC:Databricks://" + dbxHost + ":443;httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=%4${env:X}",
			want: "databricks://token:%254${env:X}@" + dbxHost + ":443/sql/1.0/warehouses/abc",
		},
		{
			// The dropped property's placeholder follows "%2", and
			// escaping "Ù" as "%C3%99" puts "99" before digits like its
			// sentinel's. JDBC values have no partial escapes, so neither
			// matters.
			loc: "jdbc:databricks://" + dbxHost + ":443;httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=${env:P}" +
				";Ignored=%2${env:X};ConnCatalog=Ù00000000019999",
			want: "databricks://token:${env:P}@" + dbxHost + ":443/sql/1.0/warehouses/abc?catalog=%C3%9900000000019999",
		},
	}
	for _, tc := range classifyCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			for _, strict := range []bool{false, true} {
				got, ok, err := ClassifyDatabricks(tc.loc, strict)
				if tc.wantErr {
					require.Error(t, err)
					require.Contains(t, err.Error(), "invalid location")
					require.False(t, ok)
					require.Empty(t, got)
					continue
				}
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, tc.want, got)
			}
		})
	}
}

// TestPlaceholders_EscapedDigitsNoPartialEscape verifies that a location
// with no partial escape before a placeholder formats as it did before the
// partial escape check, even when an escape the formatter adds supplies
// digits next to a run of zeros and nines like a sentinel's.
func TestPlaceholders_EscapedDigitsNoPartialEscape(t *testing.T) {
	const dbxHost = "ws.cloud.databricks.com"

	got, ok, err := ClassifyDatabricks("jdbc:databricks://"+dbxHost+
		":443;httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=${env:P};ConnCatalog=a@0000000009999", false)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "databricks://token:${env:P}@"+dbxHost+":443/sql/1.0/warehouses/abc?catalog=a%400000000009999", got)

	got, ok, err = ClassifyDatabricks("databricks://token:${env:P}@"+dbxHost+
		"/sql/1.0/warehouses/abc 0000000009999", false)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "databricks://token:${env:P}@"+dbxHost+":443/sql/1.0/warehouses/abc%200000000009999", got)

	require.Equal(t, "postgres://u:xxxxx@h/${env:DB}/a%200000000009999",
		Redact("postgres://u:pw@h/${env:DB}/a 0000000009999"))
}

// TestRestoreSentinels checks that restoreSentinels restores kept
// sentinels, skips dropped ones, and fails for a sentinel with a partial
// escape prefix that wasn't kept right after its prefix.
func TestRestoreSentinels(t *testing.T) {
	sentinels := []string{"999900000000009999", "999900000000019999"}
	placeholders := []string{"${env:A}", "${env:B}"}
	noPrefixes := []string{"", ""}

	got, ok := restoreSentinels("x/999900000000019999", sentinels, placeholders, noPrefixes)
	require.True(t, ok)
	require.Equal(t, "x/${env:B}", got)

	prefixed := []string{"", "%2"}
	got, ok = restoreSentinels("x/%2999900000000019999", sentinels, placeholders, prefixed)
	require.True(t, ok, "kept after its prefix")
	require.Equal(t, "x/%2${env:B}", got)

	got, ok = restoreSentinels("x/%a999900000000019999", sentinels, placeholders, []string{"", "%A"})
	require.True(t, ok, "kept after its prefix, in another case")
	require.Equal(t, "x/%a${env:B}", got)

	_, ok = restoreSentinels("x/%252999900000000019999", sentinels, placeholders, prefixed)
	require.False(t, ok, "an escaped %25 is not the prefix")

	got, ok = restoreSentinels("x/y", sentinels, placeholders, prefixed)
	require.True(t, ok, "dropped without a trace")
	require.Equal(t, "x/y", got)

	// "%2" decoded with the sentinel's first digit.
	_, ok = restoreSentinels("x/)99900000000019999", sentinels, placeholders, prefixed)
	require.False(t, ok)

	// "%3" decoded with the sentinel's first digit rebuilds the sentinel,
	// but the prefix is gone.
	_, ok = restoreSentinels("x/999900000000019999", sentinels, placeholders, []string{"", "%3"})
	require.False(t, ok)

	// A copy of the sentinel elsewhere, not after the prefix.
	_, ok = restoreSentinels("x/999900000000009999", sentinels, placeholders, []string{"%", ""})
	require.False(t, ok)

	// A copy of the first sentinel after the same prefix took the second
	// sentinel's first digits, leaving its remnant.
	_, ok = restoreSentinels("x/%2"+"999900000000009999"+"00000000019999",
		sentinels, placeholders, []string{"%2", ""})
	require.False(t, ok)

	// Without a partial escape prefix, a remnant doesn't matter.
	got, ok = restoreSentinels("x/00000000019999", sentinels, placeholders, noPrefixes)
	require.True(t, ok)
	require.Equal(t, "x/00000000019999", got)
}

// TestSwapSentinels checks that swapSentinels moves past a salt whose
// sentinels' tails occur more than once in the swapped location, or whose
// whole sentinels occur more than once decoded, and that the sentinels it
// returns meet both rules.
func TestSwapSentinels(t *testing.T) {
	for _, loc := range []string{
		"postgres://u:${env:P}@h/db",
		"postgres://u:${env:P}@h/99990000000000${env:DB}",
		"postgres://u:${env:P}@h/%39%39%39%390000000000${env:DB}",
		"postgres://u:${env:P}@h/99990000000000${env:DB}?n=99990010000000${env:X}",
		"postgres://u:${env:P}@h/db?application_name=%2${env:HEX}",
		"postgres://u:${env:P}@h/é9990000000000${env:DB}",
	} {
		t.Run(loc, func(t *testing.T) {
			refs, err := secret.ExtractRefs(loc)
			require.NoError(t, err)

			swapped, sentinels, placeholders, ok := swapSentinels(loc, refs)
			require.True(t, ok)
			require.Len(t, sentinels, len(refs))
			require.Len(t, placeholders, len(refs))
			decoded := decodeEscapes(swapped)
			for i, sen := range sentinels {
				require.True(t, occursOnce(swapped, sen[2:]), sen)
				require.True(t, occursAtMostOnce(decoded, sen), sen)
				require.Equal(t, "${"+refs[i].Scheme+":"+refs[i].Path+"}", placeholders[i])
			}
		})
	}

	require.True(t, occursOnce("a99b", "99"))
	require.False(t, occursOnce("999", "99"), "overlapping matches count")
	require.False(t, occursOnce("ab", "99"))
	require.True(t, occursAtMostOnce("ab", "99"))
	require.True(t, occursAtMostOnce("a99b", "99"))
	require.False(t, occursAtMostOnce("999", "99"))
}

// TestRedact_SentinelCollisionDoesNotMangleQueryParam verifies that
// Redact's restoration step picks the right occurrence of the sentinel
// even when loc legitimately contains the default-salt sentinel string.
// Without the salt-bump in pickSentinelsFrom, the literal nonce in the
// query parameter would be rewritten as the placeholder text on
// restoration.
func TestRedact_SentinelCollisionDoesNotMangleQueryParam(t *testing.T) {
	const placeholder = "${env:PW}"
	// 18-digit nonce that, were the chooser to use salt=0, would
	// exactly match the first sentinel.
	const nonce = "999900000000009999"
	loc := "postgres://alice:" + placeholder + "@host/db?nonce=" + nonce
	got := Redact(loc)
	// The query-parameter nonce must survive unchanged — it's a
	// user-provided value, not a sentinel.
	require.Contains(t, got, "nonce="+nonce,
		"literal nonce in query string must not be rewritten by sentinel restoration")
}

// TestRedact_BestEffortFallbackOnMalformed verifies that even when
// neither secret.ExtractRefs nor the structured DSN parsers can handle
// the input (because of malformed placeholders, broken ports, or
// non-URL-shaped DSNs), Redact still masks credentials best-effort.
// Without this fallback, inputs like "postgres://alice:hunter2@host:bad/db"
// or an ODBC string with "PWD=hunter2" would flow through error
// messages and log lines verbatim.
func TestRedact_BestEffortFallbackOnMalformed(t *testing.T) {
	tests := []struct {
		name      string
		loc       string
		notLeaked string // substring that MUST NOT appear in the redacted form
	}{
		{
			name:      "url with malformed port and unclosed placeholder",
			loc:       "postgres://alice:hunter2@host:invalid_port/db?token=${env:UNCLOSED",
			notLeaked: "hunter2",
		},
		{
			name:      "url with backslash mangling and unclosed placeholder",
			loc:       `postgres://alice:hunter2@host\db?token=${`,
			notLeaked: "hunter2",
		},
		{
			name:      "odbc-style PWD= form",
			loc:       "DRIVER={pg};SERVER=host;UID=alice;PWD=hunter2;TOKEN=${env:UNCLOSED",
			notLeaked: "hunter2",
		},
		{
			name:      "case-insensitive password= form",
			loc:       "Server=host;User=alice;Password=hunter2;Trusted=No;BAD=${",
			notLeaked: "hunter2",
		},
		{
			// Bare "user:pw@host" with no scheme prefix — the regex
			// anchor includes start-of-string so this is masked too.
			name:      "bare userinfo, no scheme",
			loc:       "alice:hunter2@host/db?token=${env:UNCLOSED",
			notLeaked: "hunter2",
		},
		{
			// Password-only userinfo on a scheme dburl can't parse:
			// the best-effort regex must mask it even with no username.
			name:      "password-only userinfo, unknown scheme",
			loc:       "mysqlx://:hunter2@host:33060",
			notLeaked: "hunter2",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.loc)
			require.NotContains(t, got, tc.notLeaked,
				"Redact must mask %q in malformed inputs; got: %s", tc.notLeaked, got)
		})
	}
}

// FuzzParse checks Parse on arbitrary input: it returns fields or an
// error, never both and never neither, and it doesn't panic. When loc
// carries a URL password or a secret query value, neither Parse's error
// nor the redacted or short forms of loc may contain it.
func FuzzParse(f *testing.F) {
	for _, tc := range parseTestCases {
		f.Add(tc.loc)
	}
	for _, loc := range []string{
		"rqlites://alice:s3cretpw@host",
		"mysqlx://bob:hunter22@host:33060",
		"rqlite://alice:s3cretpw@[::1",
		"postgres://alice:s3cretpw@host:5432/db?sslpassword=pa55word",
		"postgres://alice:${keyring:pw}@host/db",
		"postgres://alice@host:99999999999999999999/db?sslpassword=pa55word",
		"https://host/data.csv?api_key=k3yk3yk3y&x=1",
	} {
		f.Add(loc)
	}

	f.Fuzz(func(t *testing.T, loc string) {
		fields, err := Parse(loc)
		require.Equal(t, err == nil, fields != nil)
		if fields != nil {
			require.Equal(t, loc, fields.Loc)
		}

		parseErrText := func(loc string) string {
			if _, err := Parse(loc); err != nil {
				return err.Error()
			}
			return ""
		}
		for _, secret := range distinctiveSecrets(loc) {
			require.False(t, leaksPassword(parseErrText, loc, secret), "Parse error leaks a secret")
			require.False(t, leaksPassword(RedactLiteral, loc, secret), "RedactLiteral leaks a secret")
			require.False(t, leaksPassword(ShortLiteral, loc, secret), "ShortLiteral leaks a secret")
			if !strings.Contains(loc, "${") {
				require.False(t, leaksPassword(Redact, loc, secret), "Redact leaks a secret")
				require.False(t, leaksPassword(Short, loc, secret), "Short leaks a secret")
			}
		}
	})
}

// leaksPassword reports whether fn's output for loc contains pw because
// pw is loc's password. Output can contain pw's text for other reasons:
// percent-encoding the rest of loc can produce it, for example. So when
// the output contains pw, the check is repeated with the password
// swapped for a different string of the same shape: if that output
// still contains pw, the text came from elsewhere and is not a leak.
func leaksPassword(fn func(string) string, loc, pw string) bool {
	if !strings.Contains(fn(loc), pw) {
		return false
	}
	swapped := []byte(pw)
	for i, c := range swapped {
		switch {
		case unicode.IsLetter(rune(c)):
			swapped[i] = 'z'
			if c == 'z' {
				swapped[i] = 'y'
			}
		case unicode.IsDigit(rune(c)):
			swapped[i] = '9'
			if c == '9' {
				swapped[i] = '8'
			}
		}
	}
	return !strings.Contains(fn(strings.Replace(loc, pw, string(swapped), 1)), pw)
}

// distinctiveSecrets returns the secrets in loc, if it is a URL: the
// password in its userinfo, and the value of each query parameter that
// IsSecretQueryParam reports as secret. The text before "://" must be a
// URL scheme, or empty: otherwise loc is more likely a file path, such
// as "/a://b:c@d", than a URL.
//
// Both are found textually, not with url.Parse, so that a secret is
// still found in a location url.Parse rejects, such as one with a bad
// port. The userinfo is the text between "://" and the last '@' after
// it, which must contain no '/', '?' or '#'; a file DB location such as
// "sqlite3://a:b@c" is a file path, so it has none. The query is the
// text after the first '?' that precedes any '#', up to that '#'. It is
// split as url.ParseQuery splits it: into pairs on '&', each split at
// its first '=', and a pair containing ';' is dropped. So in
// "?x=a?token=b" the only key is "x".
//
// To keep FuzzParse free of false positives, a secret is returned only
// if it is unlikely to appear in output for any other reason: it must
// be at least six bytes, contain both a letter and a digit, contain no
// percent-encoding, and occur exactly once in loc.
func distinctiveSecrets(loc string) []string {
	if !hasURLScheme(loc) {
		return nil
	}
	scheme, rest, _ := strings.Cut(loc, "://")

	var candidates []string
	if at := strings.LastIndexByte(rest, '@'); at >= 0 && !isFileDBScheme(scheme) {
		if userinfo := rest[:at]; !strings.ContainsAny(userinfo, "/?#") {
			if _, pw, ok := strings.Cut(userinfo, ":"); ok {
				candidates = append(candidates, pw)
			}
		}
	}
	beforeFragment, _, _ := strings.Cut(rest, "#")
	if _, query, ok := strings.Cut(beforeFragment, "?"); ok {
		for _, kv := range strings.Split(query, "&") {
			key, val, ok := strings.Cut(kv, "=")
			if !ok || strings.Contains(kv, ";") {
				continue
			}
			if unescaped, err := url.QueryUnescape(key); err == nil {
				key = unescaped
			}
			if IsSecretQueryParam(key) {
				candidates = append(candidates, val)
			}
		}
	}

	var secrets []string
	for _, c := range candidates {
		if len(c) < 6 || strings.Count(loc, c) != 1 || strings.ContainsAny(c, "%+") {
			continue
		}
		if !strings.ContainsFunc(c, unicode.IsLetter) || !strings.ContainsFunc(c, unicode.IsDigit) {
			continue
		}
		secrets = append(secrets, c)
	}
	return secrets
}

// TestPlaceholderTokens_AllCollide verifies that when the location holds
// every salt's first token, the fallback shows each placeholder as "xxxxx"
// and still masks the password.
func TestPlaceholderTokens_AllCollide(t *testing.T) {
	tokens := make([]string, maxSaltAttempts)
	for salt := range tokens {
		tokens[salt] = placeholderToken(salt, 0)
	}
	app := strings.Join(tokens, "-")
	loc := "postgres://u:s3cret@h/db%2${env:X}?application_name=" + app
	require.Equal(t, "postgres://u:xxxxx@h/db%2xxxxx?application_name="+app, Short(loc))
}

// TestPlaceholderToken verifies that placeholder tokens are distinct, have
// no hex digits or URL delimiters, and don't occur inside one another.
func TestPlaceholderToken(t *testing.T) {
	var tokens []string
	for salt := range 3 {
		for i := range 200 {
			tokens = append(tokens, placeholderToken(salt, i))
		}
	}
	for _, tok := range tokens {
		require.Regexp(t, `^[g-z]+$`, tok)
	}
	for i, a := range tokens {
		for j, b := range tokens {
			if i != j {
				require.NotContains(t, a, b)
			}
		}
	}
}
