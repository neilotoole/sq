package location

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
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
		// The fragment isn't part of the param.
		loc: "sqlserver://sakila:p_ssW0rd@server?database=sakila#frag",
		want: Fields{
			DriverType: drivertype.MSSQL, Scheme: "sqlserver", User: dbuser, Pass: dbpass, Hostname: "server",
			Name: "sakila", DSN: "sqlserver://sakila:p_ssW0rd@server?database=sakila#frag",
		},
	},
	{
		loc: "clickhouse://sakila:p_ssW0rd@server:9000?database=sakila#frag",
		want: Fields{
			DriverType: drivertype.ClickHouse, Scheme: "clickhouse", User: dbuser, Pass: dbpass, Hostname: "server", Port: 9000,
			Name: "sakila", DSN: "clickhouse://sakila:p_ssW0rd@server:9000/?database=sakila#frag",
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
		loc: "cassandra://sakila:p_ssW0rd@h1,h2:9042/sakila?consistency=ONE",
		want: Fields{
			DriverType: drivertype.Cassandra, Scheme: "cassandra", User: dbuser, Pass: dbpass, Hostname: "h1,h2",
			Port: 9042, Name: "sakila", DSN: "h1,h2:9042?consistency=ONE&keyspace=sakila&password=p_ssW0rd&username=sakila",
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
		t.Run(tu.Name(1, redact(tc.loc)), func(t *testing.T) {
			if tc.windows && runtime.GOOS != "windows" {
				return
			}

			tc.want.Loc = tc.loc // set this here rather than verbosely in the setup
			got, gotErr := ParseFields(tc.loc)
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
// the well-formed inputs in the external redact tests: the empty-string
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
	got := replaceSecretQueryValues("my%zzpassword=hunter2", "xxxxx", nil, false)
	require.NotContains(t, got, "hunter2")
	require.Contains(t, got, "xxxxx")

	// A non-secret key with an invalid escape: unescape fails, raw key
	// used, no match, value left intact.
	got = replaceSecretQueryValues("my%zzkey=plainval", "xxxxx", nil, false)
	require.Equal(t, "my%zzkey=plainval", got)
}

// TestRedact_NoRefsWithDollar covers the redact branch where loc
// contains "${" but no well-formed placeholder ref, which the
// table-driven external test doesn't hit.
func TestRedact_NoRefsWithDollar(t *testing.T) {
	// loc contains "${" but ExtractRefs finds no well-formed ref (the
	// brace is unterminated), so redact takes the redactRaw(loc, nil)
	// path. The inline password must still be masked.
	got := redact("postgres://alice:hunter2@host/db?x=${")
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
		// Scheme matching is case-sensitive, consistent with ParseFields and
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
			got: func(*testing.T) string {
				return shortForDriver("postgres://u:${env:P}@h/"+digits+"${env:DB}", drivertype.None, false)
			},
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			name: "short_sqlserver",
			got: func(*testing.T) string {
				return shortForDriver("sqlserver://u:${env:P}@h?database="+digits+"${env:DB}", drivertype.None, false)
			},
			want: "u@h/" + digits + "${env:DB}",
		},
		{
			name: "short_databricks",
			got: func(*testing.T) string {
				return shortForDriver("databricks://token:fake@ws.cloud.databricks.com:443/sql/1.0/warehouses/${env:WH}?catalog="+
					digits+"${env:CAT}", drivertype.None, false)
			},
			want: "ws/" + digits + "${env:CAT}",
		},
		{
			name: "redact_postgres",
			got:  func(*testing.T) string { return redact("postgres://u:${env:P}@h/" + digits + "${env:DB}") },
			want: "postgres://u:xxxxx@h/" + digits + "${env:DB}",
		},
		{
			name: "redact_postgres_escaped",
			got:  func(*testing.T) string { return redact("postgres://u:${env:P}@h/" + escaped + "${env:DB}") },
			want: "postgres://u:xxxxx@h/" + escaped + "${env:DB}",
		},
		{
			name: "strip_postgres",
			got:  func(*testing.T) string { return stripSecrets("postgres://u:${env:P}@h/" + digits + "${env:DB}") },
			want: "postgres://u:${env:P}@h/" + digits + "${env:DB}",
		},
		{
			// Escaping "é" as "%C3%A9" supplies the digit that completes
			// the first sentinel.
			name: "redact_escaped_byte_before_digits",
			got:  func(*testing.T) string { return redact("postgres://u:${env:P}@h/é999" + digits[4:] + "${env:DB}") },
			want: "postgres://u:xxxxx@h/%C3%A9999" + digits[4:] + "${env:DB}",
		},
		{
			// Decoding "%2" and a sentinel consumes the sentinel's first
			// digit. The placeholders must survive.
			name: "strip_percent_before_placeholder",
			got: func(*testing.T) string {
				return stripSecrets("postgres://u:${env:P}@h/db?application_name=%2${env:HEX}")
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
				return stripSecrets("postgres://u:${env:P}@h/db?" + decodedTailPairs)
			},
			want: "postgres://u:${env:P}@h/db?" + decodedTailPairs,
		},
		{
			// The userinfo is kept as typed, so ")" isn't escaped as "%29",
			// which would supply the digits that complete the sentinel.
			name: "classify_databricks_escaped_byte_before_digits",
			got: func(t *testing.T) string {
				t.Helper()
				loc, _, err := ClassifyDatabricks(
					"databricks://token:p)999"+digits[4:]+"${env:P}@ws.cloud.databricks.com/sql/1.0/warehouses/abc", false,
				)
				require.NoError(t, err)
				return loc
			},
			want: "databricks://token:p)999" + digits[4:] + "${env:P}@ws.cloud.databricks.com:443/sql/1.0/warehouses/abc",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.got(t))
		})
	}
}

// TestPlaceholders_PartialEscape checks that a placeholder after a partial
// percent-escape, which the placeholder's value completes, keeps its text,
// and that a secret holding a partial escape is masked or dropped like a
// mixed literal and placeholder secret (gh2095).
func TestPlaceholders_PartialEscape(t *testing.T) {
	const ws = "ws.cloud.databricks.com"

	classify := func(loc string) func(t *testing.T) string {
		return func(t *testing.T) string {
			t.Helper()
			got, ok, err := ClassifyDatabricks(loc, true)
			require.NoError(t, err)
			require.True(t, ok)
			return got
		}
	}
	of := func(fn func(string) string, loc string) func(*testing.T) string {
		return func(*testing.T) string { return fn(loc) }
	}

	testCases := []struct {
		name string
		got  func(t *testing.T) string
		want string
	}{
		{
			name: "short_path",
			got:  of(shortOf(false), "postgres://u:${env:P}@h/db%2${env:X}"),
			want: "u@h/db%2${env:X}",
		},
		{
			name: "redact_path",
			got:  of(redact, "postgres://u:${env:P}@h/db%2${env:X}"),
			want: "postgres://u:xxxxx@h/db%2${env:X}",
		},
		{
			name: "strip_path",
			got:  of(stripSecrets, "postgres://u:${env:P}@h/db%2${env:X}"),
			want: "postgres://u:${env:P}@h/db%2${env:X}",
		},
		{
			name: "short_query",
			got:  of(shortOf(false), "sqlserver://u:${env:P}@h?database=db%4${env:X}"),
			want: "u@h/db%4${env:X}",
		},
		{
			name: "redact_query",
			got:  of(redact, "postgres://u:${env:P}@h/db?application_name=%${env:X}"),
			want: "postgres://u:xxxxx@h/db?application_name=%${env:X}",
		},
		{
			name: "redact_secret_query",
			got:  of(redact, "postgres://u:${env:P}@h/db?password=%4${env:X}"),
			want: "postgres://u:xxxxx@h/db?password=xxxxx",
		},
		{
			name: "strip_secret_query",
			got:  of(stripSecrets, "postgres://u:${env:P}@h/db?password=%4${env:X}"),
			want: "postgres://u:${env:P}@h/db?password=",
		},
		{
			name: "redact_userinfo",
			got:  of(redact, "postgres://u:%4${env:P}@h/db"),
			want: "postgres://u:xxxxx@h/db",
		},
		{
			name: "strip_userinfo",
			got:  of(stripSecrets, "postgres://u:%4${env:P}@h/db"),
			want: "postgres://u@h/db",
		},
		{
			name: "classify_databricks_userinfo",
			got:  classify("databricks://token:%4${env:X}@" + ws + "/sql/1.0/warehouses/abc"),
			want: "databricks://token:%4${env:X}@" + ws + ":443/sql/1.0/warehouses/abc",
		},
		{
			name: "classify_databricks_userinfo_bare_percent",
			got:  classify("databricks://token:%${env:X}@" + ws + "/sql/1.0/warehouses/abc"),
			want: "databricks://token:%${env:X}@" + ws + ":443/sql/1.0/warehouses/abc",
		},
		{
			name: "classify_databricks_path",
			got:  classify("databricks://token:${env:PAT}@" + ws + "/sql/1.0/warehouses/abc%${env:X}"),
			want: "databricks://token:${env:PAT}@" + ws + ":443/sql/1.0/warehouses/abc%${env:X}",
		},
		{
			name: "classify_databricks_query",
			got:  classify("databricks://token:${env:PAT}@" + ws + "/sql/1.0/warehouses/abc?catalog=c%2${env:X}"),
			want: "databricks://token:${env:PAT}@" + ws + ":443/sql/1.0/warehouses/abc?catalog=c%2${env:X}",
		},
		{
			// In a JDBC URL, "%" is literal, so it's escaped.
			name: "classify_databricks_jdbc_pwd",
			got: classify("jdbc:databricks://" + ws + ":443/default;httpPath=sql/1.0/warehouses/abc;" +
				"AuthMech=3;UID=token;PWD=%4${env:PAT}"),
			want: "databricks://token:%254${env:PAT}@" + ws + ":443/sql/1.0/warehouses/abc?schema=default",
		},
		{
			name: "classify_databricks_jdbc_pwd_bare_percent",
			got: classify("jdbc:databricks://" + ws + ":443/default;httpPath=sql/1.0/warehouses/abc;" +
				"AuthMech=3;UID=token;PWD=50%${env:PAT}"),
			want: "databricks://token:50%25${env:PAT}@" + ws + ":443/sql/1.0/warehouses/abc?schema=default",
		},
		{
			// The userinfo is kept as typed, so ")" isn't escaped as "%29",
			// which would form a sentinel's tail.
			name: "classify_databricks_escaped_byte_forms_tail",
			got:  classify("databricks://token:p)900000000009999@" + ws + "/sql/1.0/warehouses/${env:WH}"),
			want: "databricks://token:p)900000000009999@" + ws + ":443/sql/1.0/warehouses/${env:WH}",
		},
		{
			name: "redact_escaped_byte_forms_tail",
			got:  of(redact, "postgres://u:demo@h/é900000000009999?password=${env:P}"),
			want: "postgres://u:xxxxx@h/%C3%A9900000000009999?password=${env:P}",
		},
		{
			// Decoding the catalog and escaping "é" again forms a false copy
			// of the warehouse sentinel, which ends with the start of the
			// catalog sentinel. shortForDriver then falls back to formatting the
			// location as typed.
			name: "short_false_sentinel_falls_back",
			got: of(shortOf(false), "databricks://token:demo@h/sql/1.0/warehouses/${env:WH}"+
				"?catalog=%C3%A9%39%39%390000000000%4${env:CAT}"),
			want: "h",
		},
		{
			name: "short_databricks_query",
			got:  of(shortOf(false), "databricks://token:${env:PAT}@"+ws+"/sql/1.0/warehouses/abc?catalog=c%2${env:X}"),
			want: "ws/c%2${env:X}",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.got(t))
		})
	}

	// The workspace ID's value isn't known.
	_, _, err := ClassifyDatabricks("databricks://token:${env:PAT}@"+ws+"/sql/1.0/warehouses/abc?o=%${env:W}", false)
	require.EqualError(t, err, "databricks: invalid workspace ID")

	// A JDBC URL's host and port are decoded, unlike its properties, so a
	// partial escape there would take the sentinel's first digits. See #2140.
	// Go's url.Parse accepts each of these hosts, so only the new check
	// rejects them.
	const props = ";httpPath=/sql/1.0/warehouses/abc;UID=token;PWD=p"
	for _, in := range []string{
		"jdbc:databricks://h%C${env:X}.cloud.databricks.com:443" + props,
		"jdbc:databricks://ws%c${env:X}.cloud.databricks.com:443" + props,
		"JDBC:Databricks://ws%c${env:X}.cloud.databricks.com:443" + props,
		"jdbc:spark://%${env:H}:443" + props,
		"jdbc:databricks://h%8${env:X}:443" + props,
		"jdbc:databricks://h%C3%A${env:X}:443" + props,
		"jdbc:databricks://h%25%C${env:X}:443" + props,
		"jdbc:databricks://${env:A}%${env:B}:443" + props,
		"jdbc:databricks://[fe80::1%25en%4${env:X}]:443" + props,
	} {
		_, _, err = ClassifyDatabricks(in, false)
		require.EqualError(t, err, "databricks: invalid location", in)
	}

	// url.Parse rejects these hosts and ports on its own.
	for _, in := range []string{
		"jdbc:spark://h%%4${env:X}:443" + props,
		"jdbc:databricks://h%4${env:X}:443" + props,
		"jdbc:databricks://" + ws + ":%${env:P}" + props,
		"jdbc:databricks://" + ws + ":%${env:P}/default" + props,
	} {
		_, _, err = ClassifyDatabricks(in, false)
		require.EqualError(t, err, "databricks: invalid location", in)
	}

	// A complete escape before a placeholder in the host is kept as typed,
	// with the host and port placeholders intact, and a partial escape in the
	// schema is literal.
	for in, want := range map[string]string{
		"jdbc:databricks://h%C3%A9${env:X}:${env:P}" + props: "databricks://token:p@h%C3%A9${env:X}:${env:P}" +
			"/sql/1.0/warehouses/abc",
		"jdbc:spark://" + ws + ":443/a%${env:S}" + props: "databricks://token:p@" + ws +
			":443/sql/1.0/warehouses/abc?schema=a%25${env:S}",
	} {
		got, ok, err := ClassifyDatabricks(in, false)
		require.NoError(t, err, in)
		require.True(t, ok, in)
		require.Equal(t, want, got, in)
	}
}

// TestSentinelSwap_Restore checks that restoring swaps each sentinel back
// for its text, leaves a dropped sentinel dropped, and fails if a sentinel
// occurs more than once or two sentinels' matches overlap, in which case
// withPlaceholdersPreserved formats the location as typed, without
// placeholder preservation.
func TestSentinelSwap_Restore(t *testing.T) {
	const loc = "postgres://u:${env:P}@h/db${env:X}"
	sw, ok := swapSentinels(loc, true)
	require.True(t, ok)
	s0, s1 := sw.sentinels[0], sw.sentinels[1]

	restored, ok := sw.restore(sw.swapped)
	require.True(t, ok)
	require.Equal(t, loc, restored)

	restored, ok = sw.restore(strings.Replace(sw.swapped, s0, "", 1))
	require.True(t, ok, "a dropped sentinel")
	require.Equal(t, "postgres://u:@h/db${env:X}", restored)

	_, ok = sw.restore(sw.swapped + "/" + s1)
	require.False(t, ok, "a sentinel twice")

	// A false copy of s0 that ends with the start of s1.
	_, ok = sw.restore("h/" + s0[:len(s0)-4] + s1)
	require.False(t, ok, "overlapping matches")

	// On the fallback call, sentinels is nil.
	got := withPlaceholdersPreserved(loc, func(s string, sentinels []string) string {
		return s + "/" + strings.Join(sentinels[min(1, len(sentinels)):], "")
	})
	require.Equal(t, loc+"/", got, "fallback formats loc as typed")
}

// TestSwapSentinels checks that swapSentinels moves past a salt whose
// sentinels' tails occur more than once in the swapped location, or whose
// whole sentinels don't occur exactly once decoded, that the sentinels it
// returns meet both rules, and that each sentinel replaces its placeholder
// along with any partial percent-escape before it.
func TestSwapSentinels(t *testing.T) {
	testCases := []struct {
		loc   string
		texts []string
		pure  []bool
	}{
		{loc: "postgres://u:${env:P}@h/db", texts: []string{"${env:P}"}, pure: []bool{true}},
		{
			loc:   "postgres://u:${env:P}@h/99990000000000${env:DB}",
			texts: []string{"${env:P}", "${env:DB}"},
			pure:  []bool{true, true},
		},
		{
			loc:   "postgres://u:${env:P}@h/%39%39%39%390000000000${env:DB}",
			texts: []string{"${env:P}", "${env:DB}"},
			pure:  []bool{true, true},
		},
		{
			loc:   "postgres://u:${env:P}@h/99990000000000${env:DB}?n=99990010000000${env:X}",
			texts: []string{"${env:P}", "${env:DB}", "${env:X}"},
			pure:  []bool{true, true, true},
		},
		{
			loc:   "postgres://u:${env:P}@h/é9990000000000${env:DB}",
			texts: []string{"${env:P}", "${env:DB}"},
			pure:  []bool{true, true},
		},
		{
			loc:   "postgres://u:${env:P}@h/db?application_name=%2${env:HEX}",
			texts: []string{"${env:P}", "%2${env:HEX}"},
			pure:  []bool{true, false},
		},
		{
			loc:   "postgres://u:%${env:P}@h/db%41%a${env:X}%%4${env:Y}",
			texts: []string{"%${env:P}", "%a${env:X}", "%%4${env:Y}"},
			pure:  []bool{false, false, false},
		},
		{
			// A placeholder after another one, or after a complete escape,
			// doesn't take a partial escape.
			loc:   "postgres://u:${env:P}@h/db%${env:A}${env:B}%414${env:C}",
			texts: []string{"${env:P}", "%${env:A}", "${env:B}", "${env:C}"},
			pure:  []bool{true, false, true, true},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			sw, ok := swapSentinels(tc.loc, true)
			require.True(t, ok)
			require.Equal(t, tc.texts, sw.texts)
			require.Len(t, sw.sentinels, len(tc.texts))
			decoded := decodeEscapes(sw.swapped)
			var wantPure []string
			for i, sen := range sw.sentinels {
				require.True(t, occursOnce(sw.swapped, sen[2:]), sen)
				require.True(t, occursOnce(decoded, sen), sen)
				if tc.pure[i] {
					wantPure = append(wantPure, sen)
				}
			}
			require.Equal(t, wantPure, sw.pure)

			restored, ok := sw.restore(sw.swapped)
			require.True(t, ok)
			require.Equal(t, tc.loc, restored)
		})
	}

	_, ok := swapSentinels("postgres://u:pw@h/db", true)
	require.False(t, ok, "no placeholders")

	// With a literal "%", a placeholder doesn't take the "%" before it.
	sw, ok := swapSentinels("jdbc:databricks://h;PWD=%4${env:X}", false)
	require.True(t, ok)
	require.Equal(t, []string{"${env:X}"}, sw.texts)
	require.Equal(t, sw.sentinels, sw.pure)
	require.Equal(t, "jdbc:databricks://h;PWD=%4"+sw.sentinels[0], sw.swapped)

	require.True(t, occursOnce("a99b", "99"))
	require.False(t, occursOnce("999", "99"), "overlapping matches count")
	require.False(t, occursOnce("ab", "99"))
}

// TestPartialEscapeStart checks the start of the run of partial
// percent-escapes that ends a string.
func TestPartialEscapeStart(t *testing.T) {
	testCases := []struct {
		s    string
		want int
	}{
		{s: "", want: 0},
		{s: "db", want: 2},
		{s: "db%", want: 2},
		{s: "db%4", want: 2},
		{s: "db%a", want: 2},
		{s: "db%g", want: 4},
		{s: "db%41", want: 5},
		{s: "db%414", want: 6},
		{s: "%%4", want: 0},
		{s: "%4%", want: 0},
		{s: "%4%4", want: 0},
		{s: "a%%%%", want: 1},
		{s: "%%41", want: 4},
		{s: "%41%", want: 3},
	}
	for _, tc := range testCases {
		t.Run(tc.s, func(t *testing.T) {
			require.Equal(t, tc.want, partialEscapeStart(tc.s))
		})
	}
}

// TestRedact_SentinelCollisionDoesNotMangleQueryParam verifies that
// redact's restoration step picks the right occurrence of the sentinel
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
	got := redact(loc)
	// The query-parameter nonce must survive unchanged — it's a
	// user-provided value, not a sentinel.
	require.Contains(t, got, "nonce="+nonce,
		"literal nonce in query string must not be rewritten by sentinel restoration")
}

// TestRedact_BestEffortFallbackOnMalformed verifies that even when
// neither secret.ExtractRefs nor the structured DSN parsers can handle
// the input (because of malformed placeholders, broken ports, or
// non-URL-shaped DSNs), redact still masks credentials best-effort.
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
			got := redact(tc.loc)
			require.NotContains(t, got, tc.notLeaked,
				"redact must mask %q in malformed inputs; got: %s", tc.notLeaked, got)
		})
	}
}

// secretPositions are locations with "%s" in each position where FuzzParse
// looks for a secret. FuzzParse is seeded with them, and FuzzLoc fills them.
var secretPositions = []string{
	// The password in the userinfo.
	"postgres://alice:%s@host/db",
	"rqlite://alice:%s@host",
	"mysqlx://:%s@host:33060",
	"https://alice:%s@host/data.csv",
	// The username of an HTTP URL.
	"https://%s@host/data.csv",
	// The text after the first colon, if there's no userinfo.
	"postgres://alice:%s",
	"sqlserver://alice:%s",
	"postgres://alice:%s/sakila",
	// The value of a secret query param.
	"postgres://alice@host/db?sslpassword=%s",
	"postgres://alice@host/db?sslmode=require&password=%s",
	"sqlite3:///data/sakila.db?_auth_pass=%s",
	"https://host/data.csv?api_key=%s&x=1",
	// A query param that has no value.
	"https://host/data.csv?x=1&%s",
}

// dsnPositions are DSNs that only one driver reads, with "%s" in the position of a secret. For those
// of SQL Server, see sqlServerPositions.
var dsnPositions = []struct {
	typ      drivertype.Type
	position string
}{
	{drivertype.Pg, "host=db user=alice password=%s dbname=sakila"},
	{drivertype.MySQL, "alice:%s@tcp(db:3306)/sakila"},
	{drivertype.MySQL, "mysql://alice@db:3306/sakila%%3Fapp_token%%3D%s"},
	{drivertype.DuckDB, "duckdb:///x.duckdb?motherduck_token=%s"},
	{drivertype.DuckDB, "duckdb:///x.duckdb?threads=2&allowed_paths=%s"},
	{drivertype.DuckDB, "duckdb:///x.duckdb?threads=2;%s"},
	{drivertype.DuckDB, "duckdb:///x.duckdb?a%%zz%s"},
	{drivertype.DuckDB, "duckdb:///x.duckdb?0%s"},
	{drivertype.DuckDB, "duckdb:///a#b.duckdb?threads=2#%s"},
	{drivertype.DuckDB, "duckdb://alice:12/%s@h/d"},
	{drivertype.DuckDB, "duckdb://alice:12?threads=%s@h/d"},
	{drivertype.DuckDB, "duckdb://https://alice:12/%s@h/x.duckdb"},
	{drivertype.DuckDB, "duckdb://https://%s@h/x.duckdb"},
	{drivertype.DuckDB, "duckdb://alice:12/%s%%40h/d"},
	{drivertype.DuckDB, "/data/host=db password=%s"},
	{drivertype.DuckDB, "postgres://alice:%s@h/d"},
	{drivertype.SQLite, "sqlite3:///x.db?_auth_pass=%s"},
	{drivertype.SQLite, "sqlite3:x.db?_AUTH_PASS=%s"},
	{drivertype.SQLite, "/data/x.db?_auth_salt=%s"},
	{drivertype.SQLite, "sqlite3:///data/alice:%s@h.db"},
	{drivertype.CSV, "/data/alice:%s@h.csv"},
	{drivertype.CSV, "sftp://alice:%s@h/a.csv"},
	{drivertype.CSV, "sftp://alice:12/%s@h/a.csv"},
	{drivertype.CSV, "${env:B}?sig=%s"},
	{drivertype.CSV, "${env:B}/a.csv?0%s"},
	{drivertype.CSV, "${env:B}&page=%s"},
	{drivertype.CSV, "${env:B}%s@h/a.csv"},
	{drivertype.CSV, "${env:B}/alice:%s@h.csv"},
	{drivertype.CSV, "https://%s@h/a.csv"},
	{drivertype.CSV, "https://h/a.csv?page=%s"},
	{drivertype.CSV, "https://h/a.csv?%s="},
	{drivertype.CSV, "h1,h2:9042?password=%s&username=alice"},
	{drivertype.CSV, "AuthMech=3;UID=token;PWD=%s"},
}

// postgresPositions are Postgres locations with "%s" in a place where a password,
// or part of one, can be. If whole is set, it's all of the password.
var postgresPositions = []struct {
	format string
	whole  bool
}{
	{"postgres://alice:%s@h/d", true},
	{"postgres://alice:x?%s@h/d", false},
	{"postgres://alice:x@%s@h/d", false},
	{"postgres://alice:%s/d", true},
	{"postgres://h/d?foo=%s", true},
	{"postgres://h/d?%s", false},
	{"postgres://h?password=%s@x", false},
	{"postgres://alice@h/d#password=%s", true},
	{"host=h password='a %s'", false},
	{"host=h foo=%s", true},
	{"host=h;password=%s", true},
	{"host=h password='%s", true},
	{"postgres://h:1?user=a&password=x@%s", false},
	{"postgres://h1:1,h2:2?password=x@%s", false},
	{"postgres://[::1]?password=x@%s", false},
	{"postgres://h/d?dbname=postgres://u:%s@h", true},
	{"postgres://h/d?host=u%%3A%s%%40h", true},
	{"host=h dbname=postgres://u:%s@h", true},
	{"host=u:%s@h", true},
	{"user=u:%s@h", true},
	{"host=u:%s", true},
	{"user=u:%s", true},
	{"postgres://h/d?host=u:%s", true},
	{"postgres://h/d?user=u:%s", true},
}

// urlPrefixes are the starts of the URLs that parseURL reads.
var urlPrefixes = []struct {
	typ    drivertype.Type
	prefix string
}{
	{drivertype.MSSQL, "sqlserver://"},
	{drivertype.MySQL, "mysql://"},
	{drivertype.ClickHouse, "clickhouse://"},
	{drivertype.ClickHouse, "http://"},
	{drivertype.ClickHouse, "//"},
	{drivertype.Oracle, "oracle://"},
	{drivertype.Oracle, "//"},
	{drivertype.Rqlite, "rqlite://"},
	{drivertype.Cassandra, "cassandra://"},
	{drivertype.Databricks, "databricks://"},
	{drivertype.BigQuery, "bigquery://"},
	{drivertype.CSV, "https://"},
	{drivertype.None, "HTTP://"},
}

// urlPositions are like postgresPositions. Each goes after one of urlPrefixes.
var urlPositions = []struct {
	format string
	whole  bool
}{
	{"alice:%s@h:1/d", true},
	{"alice:%s", true},
	{"alice:%s/d", true},
	{"alice:%s:1/d", true},
	{"alice:12?%s@h:1/d", false},
	{"alice:12#%s@h:1/d", false},
	{"alice:12/%s@h:1/d", false},
	{"alice:12:%s@h:1/d", false},
	{"alice/%s@h:1/d", false},
	{"alice%%3A%s@h:1/d", false},
	{"h:1?user=a&password=x@%s", false},
	{"alice@h:1/d?foo=%s", true},
	{"alice@h:1/d?password=%s", true},
	{"alice@h:1/d?user=a;password=%s", true},
	{"alice@h:1/d?catalog=a;password=%s", true},
	{"alice@h:1/d?accessToken=%s", true},
	{"alice:%s@h1:1,h2:1/d", true},
	{"alice@h:1/d?a%%zz%s", false},
	{"alice@h:1/d?0%s", false}, // With the "0", it isn't the name of a param.
	{"alice@h:1/d#%s", true},
	{"alice@h:1/d?a=b#password=%s", true},
}

// FuzzLoc checks that, with a password in any of secretPositions, a Loc's
// String, Display, Short and Stripped don't contain it, whether the text is a
// template or resolved. For the other positions, it checks Err and Format too.
//
// It only tries passwords made of letters. Part of a password that has characters
// such as ':', '@' or "${" can be shown in some forms of location.
func FuzzLoc(f *testing.F) {
	for _, pw := range []string{"hunterhunter", "password", "postgres", "Zzzzzzzzzz"} {
		f.Add(pw)
	}

	f.Fuzz(func(t *testing.T, input string) {
		// Map each byte to a letter, so that no input is wasted.
		const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
		b := []byte(input)
		for i, c := range b {
			if !strings.ContainsRune(letters, rune(c)) {
				b[i] = letters[int(c)%len(letters)]
			}
		}
		pw := string(b)
		if len(pw) < 8 {
			t.Skip("password is too short")
		}

		// Output can contain pw's text for other reasons: a password of
		// "postgres" matches a scheme, for example. So it's a leak only if it
		// goes away when another password is in the position.
		other := strings.Repeat("z", len(pw))
		if other == pw {
			other = strings.Repeat("y", len(pw))
		}

		parsers := []func(drivertype.Type, string) Loc{Parse, ParseLiteral}
		check := func(name string, fn func(Loc) string, typ drivertype.Type, position string) {
			loc, otherLoc := fmt.Sprintf(position, pw), fmt.Sprintf(position, other)
			parsers := parsers
			if strings.HasPrefix(position, "${") {
				parsers = parsers[:1] // If it's resolved, "${env:B}?x=y" is the name of a file.
			}
			for _, parse := range parsers {
				got := fn(parse(typ, loc))
				leaks := strings.Contains(got, pw) && !strings.Contains(fn(parse(typ, otherLoc)), pw)
				require.False(t, leaks, "%s leaks the password in %s as %q: %s", name, position, typ, got)
			}
		}

		// Short depends on the type, and these have different rules. The others
		// don't read it.
		types := []drivertype.Type{
			drivertype.None, drivertype.Pg, drivertype.MSSQL, drivertype.MySQL, drivertype.CSV,
		}
		for _, position := range secretPositions {
			for name, fn := range map[string]func(Loc) string{
				"String": Loc.String, "Display": Loc.Display, "Stripped": Loc.Stripped,
			} {
				check(name, fn, drivertype.None, position)
			}
			for _, typ := range types {
				check("Short", Loc.Short, typ, position)
			}
		}
		checkAll := func(typ drivertype.Type, position string) {
			for name, fn := range map[string]func(Loc) string{
				"String": Loc.String, "Display": Loc.Display, "Short": Loc.Short, "Stripped": Loc.Stripped,
				"Err": func(l Loc) string { return fmt.Sprintf("%+v", l.Err()) },
				"%+v": func(l Loc) string { return fmt.Sprintf("%+v", l) },
			} {
				check(name, fn, typ, position)
			}
		}
		for _, dsn := range dsnPositions {
			checkAll(dsn.typ, dsn.position)
		}
		for _, position := range postgresPositions {
			checkAll(drivertype.Pg, position.format)
		}
		for _, position := range sqlServerPositions {
			checkAll(drivertype.MSSQL, position.format)
		}
		for _, url := range urlPrefixes {
			for _, position := range urlPositions {
				if position.format == "alice/%s@h:1/d" && hasHTTPScheme(url.prefix) && url.typ != drivertype.ClickHouse {
					continue // In the URL of a file, it's an ordinary path.
				}
				checkAll(url.typ, url.prefix+position.format)
			}
		}
	})
}

// FuzzParse checks ParseFields on arbitrary input: it returns fields or an
// error, never both and never neither, and it doesn't panic. When loc
// carries a URL password or a secret query value, neither ParseFields's error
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
		"postgres://alice@db.example.com/sales?password=ab#cd1234",
		"postgres://alice@db.example.com/sales?sslmode=require#x&password=s3cretpw",
		"https://host/data.csv?api_key=k3yk3yk3y&x=1",
		"postgres://alice:s3cretpw/pa55word@host/db",
		"rqlite://alice:s3cretpw?pa55word@host/db",
		"mysql://alice:s3cretpw#pa55word@host/db",
		"sqlserver://alice:s3cretpw",
		"postgres://alice:s3cretpw/sakila",
		"postgres://alice:s3cretpw:5432/sakila",
		"https://s3cretpw@host/data.csv",
		"https://host/data.csv?x=1&s3cretpw",
		"clickhouse://alice@host/db?http_proxy=http://bob:s3cretpw@proxy:3128",
	} {
		f.Add(loc)
	}
	for _, position := range secretPositions {
		f.Add(fmt.Sprintf(position, "s3cretpw"))
	}

	f.Fuzz(func(t *testing.T, loc string) {
		fields, err := ParseFields(loc)
		require.Equal(t, err == nil, fields != nil)
		if fields != nil {
			require.Equal(t, loc, fields.Loc)
		}

		parseErrText := func(loc string) string {
			if _, err := ParseFields(loc); err != nil {
				return err.Error()
			}
			return ""
		}
		// ParseFields's error must show nothing after the scheme, because a
		// malformed location can have its password anywhere.
		if _, rest, ok := strings.Cut(loc, "://"); ok {
			parts := strings.FieldsFunc(rest, func(r rune) bool { return strings.ContainsRune(":/?#@&=", r) })
			for _, part := range distinctive(loc, parts) {
				require.False(t, leaksPassword(parseErrText, loc, part), "ParseFields error shows part of the location")
			}
		}
		for _, secret := range distinctiveSecrets(loc) {
			require.False(t, leaksPassword(parseErrText, loc, secret), "ParseFields error leaks a secret")
			require.False(t, leaksPassword(redactLiteral, loc, secret), "redactLiteral leaks a secret")
			require.False(t, leaksPassword(shortOf(true), loc, secret), "shortForDriver leaks a literal secret")
			if !strings.Contains(loc, "${") {
				require.False(t, leaksPassword(redact, loc, secret), "redact leaks a secret")
				require.False(t, leaksPassword(shortOf(false), loc, secret), "shortForDriver leaks a secret")
				require.False(t, leaksPassword(stripSecrets, loc, secret), "stripSecrets leaks a secret")
			}
		}
	})
}

// shortOf returns shortForDriver for an unknown driver, as a func that
// leaksPassword takes.
func shortOf(literal bool) func(loc string) string {
	return func(loc string) string { return shortForDriver(loc, drivertype.None, literal) }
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
// password in its userinfo, the username too if it's an HTTP URL, the text
// after the first colon if there's no userinfo, the value of each query
// parameter that IsSecretQueryParam reports as secret, and each parameter
// that has no value. The text before "://" must be a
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
// Only the secrets that distinctive accepts are returned.
func distinctiveSecrets(loc string) []string {
	if !hasURLScheme(loc) {
		return nil
	}
	scheme, rest, _ := strings.Cut(loc, "://")

	var candidates []string
	if at := strings.LastIndexByte(rest, '@'); at >= 0 && !isFileDBScheme(scheme) {
		if userinfo := rest[:at]; !strings.ContainsAny(userinfo, "/?#") {
			username, pw, ok := strings.Cut(userinfo, ":")
			if ok {
				candidates = append(candidates, pw)
			}
			if strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https") {
				candidates = append(candidates, username)
			}
		}
	}
	// A comma separates hosts, and a bracket or a second colon can be part of an
	// IPv6 host. BigQuery's domain-scoped projects have a colon.
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	if !strings.ContainsAny(authority, "@,[]") && strings.Count(authority, ":") == 1 &&
		!isFileDBScheme(scheme) && scheme != "bigquery" {
		_, port, _ := strings.Cut(authority, ":")
		candidates = append(candidates, port)
	}
	beforeFragment, _, _ := strings.Cut(rest, "#")
	if _, query, ok := strings.Cut(beforeFragment, "?"); ok {
		for _, kv := range strings.Split(query, "&") {
			key, val, ok := strings.Cut(kv, "=")
			if strings.Contains(kv, ";") {
				continue
			}
			if !ok {
				candidates = append(candidates, kv)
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

	return distinctive(loc, candidates)
}

// distinctive returns the candidates that are unlikely to appear in output
// for any reason other than a leak from loc, to keep FuzzParse free of false
// positives. Each must be at least six bytes, contain both a letter and a
// digit, contain no percent-encoding, and occur exactly once in loc.
func distinctive(loc string, candidates []string) []string {
	var found []string
	for _, c := range candidates {
		if len(c) < 6 || strings.Count(loc, c) != 1 || strings.ContainsAny(c, "%+") {
			continue
		}
		if !strings.ContainsFunc(c, unicode.IsLetter) || !strings.ContainsFunc(c, unicode.IsDigit) {
			continue
		}
		found = append(found, c)
	}
	return found
}
