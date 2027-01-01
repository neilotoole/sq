package location

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestParseURL_Err(t *testing.T) {
	for _, tc := range []struct {
		typ  drivertype.Type
		loc  string
		want string
	}{
		{drivertype.MSSQL, "sqlserver://alice:hunter2/x", "invalid port at byte 19"},
		{drivertype.MySQL, "mysql://alice:hunter2:3306/d", "invalid port at byte 15"},
		{drivertype.MySQL, "mysql://alice:pa ss@h/d", "character must be percent-encoded at byte 17"},
		{drivertype.MySQL, "mysql://alice:pé@h/d", "character must be percent-encoded at byte 16"},
		{drivertype.MySQL, "mysql://alice:pa%zz@h/d", "invalid percent-encoding at byte 17"},
		{drivertype.MySQL, "mysql://alice:pw@h/a%zz", "invalid percent-encoding at byte 21"},
		{drivertype.MySQL, "mysql://alice:pw@h/d#%zz", "invalid percent-encoding at byte 22"},
		{drivertype.MySQL, "mysql://alice:pw\n@h/d", "control character isn't allowed at byte 17"},
		{drivertype.MySQL, "mysql://alice:pw@h:70000/d", "invalid port at byte 20"},
		{drivertype.MySQL, "mysql://alice:pw@[::1/d", "invalid IPv6 host at byte 18"},
		{drivertype.MySQL, "mysql://alice:pw@[::1]x/d", "invalid IPv6 host at byte 23"},
		{drivertype.MySQL, "mysql://alice:pw@h%20x/d", "invalid host at byte 18"},
		{drivertype.MySQL, "alice:hun/ter2@tcp(h:3306)/d", "doesn't start with 'mysql://'"},
		{drivertype.ClickHouse, "clickhouse:/alice:hunter2@h:1/d", "no '://' after the scheme"},
		{drivertype.Oracle, "oracle://alice:pw@h/svc", "host has no port at byte 19"},
		{drivertype.Oracle, "oracle://alice:pw@${env:HOSTPORT}/svc", ""},
		{drivertype.MySQL, "mysql://alice:pw@h:/d", ""},
		{drivertype.MySQL, "mysql://alice:pw@h:${env:P}/d", ""},
		{drivertype.MySQL, "mysql://alice:%${env:HEX}@h/d", ""},
		{drivertype.MySQL, "mysql://alice:pw@/var/run/mysql.sock/d", ""},
		{drivertype.MySQL, "mysql://alice:pw@h/d?x=%zz&a;b", ""},
		{drivertype.ClickHouse, "tcp://alice:pw@h1:9000,[::1]:9001,h3/d", ""},
		{drivertype.MSSQL, "sqlserver://", ""},

		// The scheme.
		{drivertype.MSSQL, "SQLServer://h", "doesn't start with 'sqlserver://'"},
		{drivertype.MSSQL, "server=h;password=hunter2", "doesn't start with 'sqlserver://'"},
		{drivertype.MySQL, "MYSQL://h/d", "doesn't start with 'mysql://'"},
		{drivertype.MySQL, "//h/d", "doesn't start with 'mysql://'"},
		{drivertype.ClickHouse, "", "no '://' after the scheme"},
		{drivertype.ClickHouse, "alice:hunter2@h:1/d", "no '://' after the scheme"},
		{drivertype.ClickHouse, "9a://h", "no '://' after the scheme"},
		{drivertype.ClickHouse, "a_b://h", "no '://' after the scheme"},
		{drivertype.Oracle, "alice/hunter2@h:1/svc", "no '://' after the scheme"},
		{drivertype.ClickHouse, "Tcp+x.y-1://h", ""},
		{drivertype.ClickHouse, "//alice:pw@h:1/d", ""},
		{drivertype.Oracle, "//alice:pw@h:1/svc", ""},

		// The hosts. Only ClickHouse has a list of them.
		{drivertype.ClickHouse, "clickhouse://h1:1,h2:x/d", "invalid port at byte 22"},
		{drivertype.ClickHouse, "clickhouse://h1,[::1]x/d", "invalid IPv6 host at byte 22"},
		{drivertype.ClickHouse, "clickhouse://h1,h%20/d", "invalid host at byte 17"},
		{drivertype.ClickHouse, "clickhouse://alice:hunter2[::1]:1/d", "invalid host at byte 14"},
		{drivertype.MySQL, "mysql://h1:1,h2:2/d", "invalid port at byte 12"},
		{drivertype.Oracle, "oracle://[::1]/svc", "host has no port at byte 10"},
		{drivertype.Oracle, "oracle:///svc", "host has no port at byte 10"},
		{drivertype.Oracle, "oracle://h:/svc", ""},
		{drivertype.Oracle, "oracle://:1/svc", ""},
		{drivertype.ClickHouse, "clickhouse://h1,,h2:/d", ""},
		{drivertype.MySQL, "mysql://h1,h2:1/d", ""},

		// Only go-mssqldb and go-sql-driver can use an IPv6 address without brackets, and not one with a
		// zone.
		{drivertype.MSSQL, "sqlserver://alice:pw@2001:db8::1234/x", ""},
		{drivertype.MSSQL, "sqlserver://fe80::1:1433", ""},
		{drivertype.MSSQL, "sqlserver://fe80::1%25en0", "invalid port at byte 18"},
		{drivertype.MSSQL, "sqlserver://2001:db8::1234:70000", "invalid port at byte 18"},
		{drivertype.MSSQL, "sqlserver://1.2.3.4:x", "invalid port at byte 21"},
		{drivertype.MSSQL, "sqlserver://fe80::${env:H}", "invalid port at byte 18"},
		{drivertype.MySQL, "mysql://2001:db8::1234/d", ""},
		{drivertype.MySQL, "mysql://alice:pw@::1/d", ""},
		{drivertype.MySQL, "mysql://alice:pw@::1:3306/d", ""},
		{drivertype.MySQL, "mysql://2001:db8::/d", "invalid port at byte 14"},
		{drivertype.MySQL, "mysql://2001:db8::a/d", "invalid port at byte 14"},
		{drivertype.MySQL, "mysql://fe80::1%25en0/d", "invalid port at byte 14"},
		{drivertype.MySQL, "mysql://alice:hunter2:3306/d", "invalid port at byte 15"},
		{drivertype.ClickHouse, "clickhouse://2001:db8::1234/d", "invalid port at byte 19"},
		{drivertype.Oracle, "oracle://2001:db8::1234/d", "invalid port at byte 15"},

		// What a placeholder can supply.
		{drivertype.MySQL, "mysql://[${env:H}]:1/d", ""},
		{drivertype.MySQL, "mysql://[fe80::${env:H}]/d", ""},
		{drivertype.MySQL, "mysql://a${env:H}.example/d", ""},
		{drivertype.MySQL, "mysql://alice:%4${env:HEX}@h/%${env:HEX}#%${env:HEX}", ""},
		{drivertype.MySQL, "mysql://alice:${file:/a b@c}@h/d?${x:&=}#${x:#}", ""},
		{drivertype.MySQL, "mysql://h:1${env:P}/d", "invalid port at byte 11"},
		{drivertype.MySQL, "mysql://h:${env:P}${env:P}/d", "invalid port at byte 11"},
		{drivertype.MySQL, "mysql://[::1]${env:P}/d", "invalid IPv6 host at byte 14"},
		{drivertype.MySQL, "mysql://[::1]:hunter2,[${env:H}]:1/d", "invalid IPv6 host at byte 14"},
		{drivertype.MySQL, "mysql://[::1]x${env:H}]/d", "invalid IPv6 host at byte 14"},
		{drivertype.MySQL, "mysql://[alice:hunter2${env:H}]/d", "invalid host at byte 9"},
		{drivertype.MySQL, "mysql://[${env:H}%25hunter2]/d", ""},
		{drivertype.MySQL, "mysql://alice:%g${env:HEX}@h/d", "invalid percent-encoding at byte 15"},

		// The order of the checks.
		{drivertype.MySQL, "mysql://a b%zz@[/%zz\n", "control character isn't allowed at byte 21"},
		{drivertype.MySQL, "mysql://a b%zz@[/%zz", "character must be percent-encoded at byte 10"},
		{drivertype.MySQL, "mysql://a@[/%zz", "invalid percent-encoding at byte 13"},
		{drivertype.MySQL, "mysql://a@[/#%zz", "invalid percent-encoding at byte 14"},
		{drivertype.MySQL, "mysql://a@h%20:x/d", "invalid port at byte 16"},

		// The rules for rqlite, Cassandra and Databricks.
		{drivertype.Rqlite, "rqlite://", "no host at byte 10"},
		{drivertype.Rqlite, "rqlite://alice:pw@:4001", "no host at byte 19"},
		{drivertype.Rqlite, "rqlite://alice:hunter2", "invalid port at byte 16"},
		{drivertype.Rqlite, "http://alice:pw@h", "doesn't start with 'rqlite://'"},
		{drivertype.Rqlite, "RQLITE://h", "doesn't start with 'rqlite://'"},
		{drivertype.Rqlite, "rqlite://${env:HOST}", ""},
		{drivertype.Rqlite, "rqlite://alice:pw@h?tls=true#x", ""},
		{drivertype.Cassandra, "cassandra://alice:pw@h1,,h2/ks", "no host at byte 25"},
		{drivertype.Cassandra, "cassandra://h1,:9042/ks", "no host at byte 16"},
		{drivertype.Cassandra, "cassandra://h1/ks#x", "fragment isn't allowed at byte 18"},
		{drivertype.Cassandra, "cassandra://h1/ks#${env:X}", "fragment isn't allowed at byte 18"},
		{drivertype.Cassandra, "cassandra://h1/ks#", ""},
		{drivertype.Cassandra, "CASSANDRA://h1/ks", ""}, // net/url puts it in lower case.
		{drivertype.Cassandra, "cassandras://h1/ks", "doesn't start with 'cassandra://'"},
		{drivertype.Cassandra, "cassandra://alice:pw@h1,h2:9042/ks?tls=true", ""},
		{drivertype.Cassandra, "cassandra://[::1],[::2]:9042/ks", ""},
		{drivertype.Databricks, "databricks://token:pw@h/sql", "host has no port at byte 23"},
		{drivertype.Databricks, "databricks://token:pw@h:443/sql#x", "fragment isn't allowed at byte 32"},
		{drivertype.Databricks, "https://token:pw@h:443/sql", "doesn't start with 'databricks://'"},
		{drivertype.Databricks, "jdbc:databricks://h:443/default;PWD=hunter2", "doesn't start with 'databricks://'"},
		{drivertype.Databricks, "databricks://token:${env:PAT}@${env:HOST}/sql/1.0/warehouses/a", ""},
		// These checks come after the others.
		{drivertype.Databricks, "databricks:///sql#x", "no host at byte 14"},
		{drivertype.Databricks, "databricks://:x/sql#x", "invalid port at byte 15"},
		{drivertype.Databricks, "databricks://h/sql#x", "host has no port at byte 14"},
		{drivertype.Databricks, "databricks://h:443/sql#%zz", "invalid percent-encoding at byte 24"},

		// net/url doesn't check the fragment for control characters.
		{drivertype.MySQL, "mysql://h/d#\n", ""},
		{drivertype.MySQL, "mysql://h/d?a=\x7f", "control character isn't allowed at byte 15"},
		{drivertype.MySQL, "mysql://h/d#\x00", "NUL isn't allowed at byte 13"},
	} {
		require.Equal(t, tc.want, urlErrText(parseURLText(tc.typ, tc.loc, false).err), "%s %q", tc.typ, tc.loc)
	}

	// These are the same for each driver. The offset doesn't count the scheme.
	for _, driver := range []struct {
		typ    drivertype.Type
		scheme string
	}{
		{drivertype.MSSQL, "sqlserver://"},
		{drivertype.MySQL, "mysql://"},
		{drivertype.ClickHouse, "tcp://"},
		{drivertype.Oracle, "oracle://"},
		{drivertype.Rqlite, "rqlite://"},
		{drivertype.Cassandra, "cassandra://"},
		{drivertype.Databricks, "databricks://"},
	} {
		for _, tc := range []struct {
			rest       string
			problem    string
			wantOffset int
		}{
			{"alice:pw@h:1/d?a=\t", "control character isn't allowed", 17},
			{"alice:p/w@h:1/d\n", "control character isn't allowed", 15},
			{"al[ice:pw@h:1/d", "character must be percent-encoded", 2},
			{"alice:p\\w@h:1/d", "character must be percent-encoded", 7},
			{"al%ice@h:1/d", "invalid percent-encoding", 2},
			{"alice:pw%@h:1/d", "invalid percent-encoding", 8},
			{"h:1/a/b%2", "invalid percent-encoding", 7},
			{"h:1#%2x", "invalid percent-encoding", 4},
			{"alice:pw@[::1:1/d", "invalid IPv6 host", 9},
			{"[::1].:1/d", "invalid IPv6 host", 5},
			{"alice:pa?ss@h:1/d", "invalid port", 6},
			{"alice:pa#ss@h:1/d", "invalid port", 6},
			{"h:+1/d", "invalid port", 2},
			{"h:65536/d", "invalid port", 2},
			{"alice:pw@a b:1/d", "invalid host", 9},
			{"[1.2.3.4]:1/d", "invalid host", 0},
			{"[alice]:1/d", "invalid host", 0},
		} {
			err := parseURLText(driver.typ, driver.scheme+tc.rest, false).err
			want := &syntaxError{tc.problem, len(driver.scheme) + tc.wantOffset}
			require.Equal(t, want, err, "%s %q", driver.typ, tc.rest)
		}
	}
}

// urlErrText returns the text of err as Loc.Err shows it, without the driver, or "" if
// err is nil.
func urlErrText(err *syntaxError) string {
	switch {
	case err == nil:
		return ""
	case err.offset < 0:
		return err.problem
	default:
		return fmt.Sprintf("%s at byte %d", err.problem, err.offset+1)
	}
}

func TestParseURL_Parts(t *testing.T) {
	type wantPart struct {
		text  string
		key   string
		kind  partKind
		class ParamClass
		bare  bool
	}
	for _, tc := range []struct {
		typ  drivertype.Type
		text string
		want []wantPart
	}{
		{
			drivertype.MySQL, "mysql://a:b@c@h:1/d/e?x=1&&TLS=2&y&${env:MORE}&z=${env:Z}#f?g",
			[]wantPart{
				{kind: partUser, text: "a"},
				{kind: partPassword, text: "b@c"},
				{kind: partHost, text: "h"},
				{kind: partPort, text: "1"},
				{kind: partDatabase, text: "d/e"},
				{kind: partParam, text: "1", key: "x"},
				{kind: partParam, text: "2", key: "TLS", class: ParamSafe},
				{kind: partParam, text: "y", bare: true},
				{kind: partParam, text: "${env:Z}", key: "z"},
				{kind: partFragment, text: "f?g"},
			},
		},
		{
			drivertype.MSSQL, "sqlserver://h?user id=alice&App+Name=sq&%50assword=p&a;b=c",
			[]wantPart{
				{kind: partHost, text: "h"},
				{kind: partParam, text: "alice", key: "user", class: ParamSafe},
				{kind: partParam, text: "sq", key: "App Name", class: ParamSafe},
				{kind: partParam, text: "p", key: "password", class: ParamSecret},
				{kind: partParam, text: "a;b=c", bare: true},
			},
		},
		{
			drivertype.ClickHouse, "clickhouse://h1:1,h2/?username=a&alt_hosts=h3",
			[]wantPart{
				{kind: partHost, text: "h1"},
				{kind: partPort, text: "1"},
				{kind: partHost, text: "h2"},
				{kind: partDatabase, text: ""},
				{kind: partParam, text: "a", key: "user", class: ParamSafe},
				{kind: partParam, text: "h3", key: "host", class: ParamSafe},
			},
		},

		// A param with no "=" has its name if that's known. One that net/url drops has none,
		// because what's after its "=" can be anything.
		{
			drivertype.MySQL, "mysql://h?t%6Cs&tls=%zz&tls;x=1&%zz&tls=a=b&=c",
			[]wantPart{
				{kind: partHost, text: "h"},
				{kind: partParam, text: "t%6Cs", key: "tls", class: ParamSafe, bare: true},
				{kind: partParam, text: "tls=%zz", bare: true},
				{kind: partParam, text: "tls;x=1", bare: true},
				{kind: partParam, text: "%zz", bare: true},
				{kind: partParam, text: "a=b", key: "tls", class: ParamSafe},
				{kind: partParam, text: "c"},
			},
		},
		{
			drivertype.MSSQL, "sqlserver://h?Password&${env:K}=1&${env:A}${env:B}&${env:C}x",
			[]wantPart{
				{kind: partHost, text: "h"},
				{kind: partParam, text: "Password", key: "password", class: ParamSecret, bare: true},
				{kind: partParam, text: "1", key: strings.Repeat("\x00", len("${env:K}"))},
				{kind: partParam, text: "${env:C}x", bare: true},
			},
		},

		// The Databricks driver takes a ";" for part of a param's value. The others drop the param.
		{
			drivertype.Databricks, "databricks://token:p@h:443/sql?Catalog=a;b&o;=c&d;e",
			[]wantPart{
				{kind: partUser, text: "token"},
				{kind: partPassword, text: "p"},
				{kind: partHost, text: "h"},
				{kind: partPort, text: "443"},
				{kind: partDatabase, text: "sql"},
				{kind: partParam, text: "a;b", key: "database", class: ParamSafe},
				{kind: partParam, text: "c", key: "o;"},
				{kind: partParam, text: "d;e", bare: true},
			},
		},

		// A part can be empty.
		{drivertype.MSSQL, "sqlserver://", []wantPart{{kind: partHost}}},
		{
			drivertype.MSSQL, "sqlserver://:@:/?#",
			[]wantPart{
				{kind: partUser},
				{kind: partPassword},
				{kind: partHost},
				{kind: partPort},
				{kind: partDatabase},
				{kind: partFragment},
			},
		},
		{
			drivertype.ClickHouse, "clickhouse://@h1,,?a=",
			[]wantPart{
				{kind: partUser},
				{kind: partHost, text: "h1"},
				{kind: partHost},
				{kind: partHost},
				{kind: partParam, key: "a"},
			},
		},

		// The brackets aren't part of an IPv6 address, but its zone can have one in it.
		{
			drivertype.ClickHouse, "//[::1]:1,[fe80::1%25a]b]",
			[]wantPart{
				{kind: partHost, text: "::1"}, {kind: partPort, text: "1"}, {kind: partHost, text: "fe80::1%25a]b"},
			},
		},

		// Without brackets, all of it is the address, even if the end looks like a port.
		{
			drivertype.MSSQL, "sqlserver://a:b@fe80::1:1433/x",
			[]wantPart{
				{kind: partUser, text: "a"},
				{kind: partPassword, text: "b"},
				{kind: partHost, text: "fe80::1:1433"},
				{kind: partDatabase, text: "x"},
			},
		},

		// The delimiters are found in the same order as net/url does.
		{
			drivertype.MySQL, "mysql://h#a?b/c@d",
			[]wantPart{{kind: partHost, text: "h"}, {kind: partFragment, text: "a?b/c@d"}},
		},
		{
			drivertype.MySQL, "mysql://h?a=b/c@d",
			[]wantPart{{kind: partHost, text: "h"}, {kind: partParam, text: "b/c@d", key: "a"}},
		},
		{
			drivertype.MySQL, "mysql://h/a:b@c",
			[]wantPart{{kind: partHost, text: "h"}, {kind: partDatabase, text: "a:b@c"}},
		},
		{
			drivertype.MySQL, "mysql://a:b:c@d@h",
			[]wantPart{{kind: partUser, text: "a"}, {kind: partPassword, text: "b:c@d"}, {kind: partHost, text: "h"}},
		},
	} {
		p := parseURLText(tc.typ, tc.text, false)
		require.Nil(t, p.err, tc.text)
		require.True(t, p.isURL(), tc.text)
		require.NoError(t, checkSpans(p), tc.text)
		var got []wantPart
		for _, pt := range p.parts {
			got = append(got, wantPart{tc.text[pt.start:pt.end], pt.key, pt.kind, pt.class, pt.bare})
		}
		require.Equal(t, tc.want, got, tc.text)
	}
}

// TestParseURL_Spans checks the fields of the result other than the parts' values.
func TestParseURL_Spans(t *testing.T) {
	const withUser = "clickhouse://alice:pw@[::1]:1,h2/d?a=1&${env:X}&%62=&y&c;=d#f"
	p := parseURLText(drivertype.ClickHouse, withUser, false)
	require.Nil(t, p.err)
	require.True(t, p.userinfo)
	require.Equal(t, "alice:pw@[::1]:1,h2", withUser[p.authority.start:p.authority.end])
	require.Equal(t, []string{"a=1", "%62=", "y", "c;=d"}, wholeStrings(p, withUser))

	const noUser = "//h:1/a@b"
	p = parseURLText(drivertype.Oracle, noUser, false)
	require.Nil(t, p.err)
	require.False(t, p.userinfo)
	require.Equal(t, "h:1", noUser[p.authority.start:p.authority.end])
}

func TestDecodeURL(t *testing.T) {
	for _, tc := range []struct {
		shape     string
		want      string
		wantParam string
	}{
		{"", "", ""},
		{"a+b", "a+b", "a b"},
		{" a b ", " a b ", " a b "},
		{"%2B%2b", "++", "++"},
		{"%00", "\x00", "\x00"},
		{"%C3%A9é\xff", "éé\xff", "éé\xff"},
		{"a\x00\x00+b", "a\x00\x00+b", "a\x00\x00 b"},
		// The placeholder supplies the digits.
		{"a%\x00\x00b", "a\x00\x00b", "a\x00\x00b"},
		{"a%2\x00\x00b", "a\x00\x00b", "a\x00\x00b"},
	} {
		for _, isParam := range []bool{false, true} {
			got, err := decodeURL("@"+tc.shape+"%", span{1, 1 + len(tc.shape)}, isParam)
			require.Nil(t, err, "%q", tc.shape)
			want := tc.want
			if isParam {
				want = tc.wantParam
			}
			require.Equal(t, want, got, "%q", tc.shape)
		}
	}

	for _, tc := range []struct {
		shape      string
		wantOffset int
	}{
		{"a%", 1},
		{"a%4", 1},
		{"a%4g", 1},
		{"a%g\x00", 1},
		{"%41%zz", 3},
	} {
		// The text after the span isn't read, although it'd complete an escape.
		_, err := decodeURL("@"+tc.shape+"41", span{1, 1 + len(tc.shape)}, true)
		require.Equal(t, &syntaxError{problemEscape, 1 + tc.wantOffset}, err, "%q", tc.shape)
	}
}
