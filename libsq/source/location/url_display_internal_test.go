package location

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// displayURLTests holds what's shown of each location, as in displayPostgresTests.
var displayURLTests = []struct {
	typ                           drivertype.Type
	loc, display, short, stripped string
	ambiguous                     bool
}{
	{
		drivertype.MSSQL, "sqlserver://alice:hunter2@h:1433?database=sakila",
		"sqlserver://alice:xxxxx@h:1433?database=sakila", "alice@h:1433/sakila",
		"sqlserver://alice@h:1433?database=sakila", false,
	},
	{
		drivertype.MSSQL, "sqlserver://alice:hunter2@h/SQLEXPRESS?database=sakila",
		"sqlserver://alice:xxxxx@h/SQLEXPRESS?database=sakila", "alice@h/SQLEXPRESS",
		"sqlserver://alice@h/SQLEXPRESS?database=sakila", false,
	},
	{
		drivertype.MSSQL, "sqlserver://h?user id=alice&password=hunter2",
		"sqlserver://h?user id=alice&password=xxxxx", "h", "sqlserver://h?user id=alice&password=", false,
	},
	{
		drivertype.MSSQL, "sqlserver://alice:p@h?App+Name=sq&foo=hunter2",
		"sqlserver://alice:xxxxx@h?App+Name=sq&foo=xxxxx", "alice@h", "sqlserver://alice@h?App+Name=sq&foo=", false,
	},
	{
		drivertype.MSSQL, "sqlserver://alice:p@h?database=d;password=hunter2",
		"sqlserver://alice:xxxxx@h?xxxxx", "alice@h", "sqlserver://alice@h?", false,
	},
	{
		drivertype.MSSQL, "sqlserver://alice:p@h#hunter2",
		"sqlserver://alice:xxxxx@h#xxxxx", "alice@h", "sqlserver://alice@h", false,
	},
	{
		drivertype.MSSQL,
		"sqlserver://alice:${env:PW}@${env:H}:${env:P}?${env:MORE}&database=${env:DB}",
		"sqlserver://alice:${env:PW}@${env:H}:${env:P}?${env:MORE}&database=${env:DB}",
		"alice@${env:H}:${env:P}/${env:DB}",
		"sqlserver://alice:${env:PW}@${env:H}:${env:P}?${env:MORE}&database=${env:DB}", false,
	},
	{drivertype.MSSQL, "sqlserver://[::1]:1433?user id=me@corp", "=", "[::1]:1433", "=", false},
	{
		drivertype.MySQL, "mysql://alice:a@b@h:1/d",
		"mysql://alice:xxxxx@h:1/d", "alice@h:1/d", "mysql://alice@h:1/d", false,
	},
	{
		drivertype.ClickHouse, "clickhouse://alice:hunter2@h1:9000,h2:9001/d?http_proxy=http://bob:pw@p&max_threads=4",
		"clickhouse://alice:xxxxx@h1:9000,h2:9001/d?http_proxy=xxxxx&max_threads=4", "alice@h1:9000,h2:9001/d",
		"clickhouse://alice@h1:9000,h2:9001/d?http_proxy=&max_threads=4", false,
	},
	{
		drivertype.ClickHouse, "http://alice:hunter2@h:8123/d",
		"http://alice:xxxxx@h:8123/d", "alice@h:8123/d", "http://alice@h:8123/d", false,
	},
	{
		drivertype.Oracle, "oracle://alice:hunter2@h:1521/svc?WALLET+PASSWORD=w&SSL=true&CONNSTR=x",
		"oracle://alice:xxxxx@h:1521/svc?WALLET+PASSWORD=xxxxx&SSL=true&CONNSTR=xxxxx", "alice@h:1521/svc",
		"oracle://alice@h:1521/svc?WALLET+PASSWORD=&SSL=true&CONNSTR=", false,
	},

	{
		drivertype.Rqlite, "rqlite://alice:hunter2@h:4001?level=strong&foo=x9",
		"rqlite://alice:xxxxx@h:4001?level=strong&foo=xxxxx", "alice@h:4001",
		"rqlite://alice@h:4001?level=strong&foo=", false,
	},
	{drivertype.Rqlite, "rqlite://h/db?tls=true", "=", "h/db", "=", false},
	// The path is empty.
	{
		drivertype.Rqlite, "rqlite://alice:pw@h:4001/?tls=true",
		"rqlite://alice:xxxxx@h:4001/?tls=true", "alice@h:4001", "rqlite://alice@h:4001/?tls=true", false,
	},
	{drivertype.Rqlite, "rqlite://h/${env:DB}", "=", "h/${env:DB}", "=", false},
	{drivertype.Cassandra, "cassandra://h1,h2/", "=", "h1,h2", "=", false},
	{drivertype.MySQL, "mysql://alice@h/", "=", "alice@h/", "=", false},
	{
		drivertype.Cassandra, "Cassandra://alice:hunter2@h/ks",
		"Cassandra://alice:xxxxx@h/ks", "alice@h/ks", "Cassandra://alice@h/ks", false,
	},
	{
		drivertype.Cassandra, "cassandra://alice:hunter2@h1,h2:9042/ks?tls=true",
		"cassandra://alice:xxxxx@h1,h2:9042/ks?tls=true", "alice@h1,h2:9042/ks",
		"cassandra://alice@h1,h2:9042/ks?tls=true", false,
	},
	// A "=" in the path of a file isn't another field, unless it's after a "?".
	{
		drivertype.Cassandra, "cassandra://h/ks?tls_ca=/k/env=prod/ca.pem&tls_cert=/a%3Db&tls_key=/c=d",
		"=", "h/ks", "=", false,
	},
	{
		drivertype.Cassandra, "cassandra://h/ks?tls_key=/k.pem?token=hunter2",
		"cassandra://h/ks?tls_key=xxxxx", "h/ks", "cassandra://h/ks?tls_key=", false,
	},
	{
		drivertype.Databricks, "databricks://token:dapi1@h:443/sql/1.0/warehouses/a?catalog=main&schema=s",
		"databricks://token:xxxxx@h:443/sql/1.0/warehouses/a?catalog=main&schema=s", "h/main.s",
		"databricks://token@h:443/sql/1.0/warehouses/a?catalog=main&schema=s", false,
	},
	{
		drivertype.Databricks, "databricks://token:p@h:443/sql?accessToken=dapi1",
		"databricks://token:xxxxx@h:443/sql?accessToken=xxxxx", "h",
		"databricks://token@h:443/sql?accessToken=", false,
	},
	// Part of the params is masked, or has a placeholder.
	{
		drivertype.Databricks, "databricks://token:p@h:443/sql?catalog=c;PWD%3Dhunter2&schema=${env:S}.x",
		"databricks://token:xxxxx@h:443/sql?catalog=xxxxx&schema=${env:S}.x", "h/xxxxx.${env:S}%2Ex",
		"databricks://token@h:443/sql?catalog=&schema=${env:S}.x", true,
	},
	// With no password, the user is probably the token.
	{
		drivertype.Databricks, "databricks://dapi1234@h:443/sql?catalog=c",
		"databricks://xxxxx@h:443/sql?catalog=c", "xxxxx@h/c", "databricks://h:443/sql?catalog=c", false,
	},
	{
		drivertype.Databricks, "databricks://dapi1234:@h:443/sql",
		"databricks://xxxxx:xxxxx@h:443/sql", "xxxxx@h", "databricks://h:443/sql", false,
	},
	{
		drivertype.Databricks, "databricks://${env:U}hunter2@h:443/sql",
		"databricks://xxxxx@h:443/sql", "xxxxx@h", "databricks://h:443/sql", false,
	},
	{drivertype.Databricks, "databricks://${env:U}@h:443/sql", "=", "${env:U}@h", "=", false},
	{drivertype.Databricks, "databricks://token@h:443/sql", "=", "h", "=", false},
	{drivertype.Databricks, "databricks://t%6Fken@h:443/sql", "=", "h", "=", false},
	{
		drivertype.Databricks, "databricks://alice:${env:PW}@h:443/sql",
		"databricks://alice:${env:PW}@h:443/sql", "alice@h", "databricks://alice:${env:PW}@h:443/sql", false,
	},

	// A MySQL URL with no host, or with ".", has the path of a socket.
	{
		drivertype.MySQL, "mysql://alice:hunter2@/var/run/mysql.sock/d",
		"mysql://alice:xxxxx@/var/run/mysql.sock/d", "alice@/var/run/mysql.sock/d",
		"mysql://alice@/var/run/mysql.sock/d", false,
	},
	{
		drivertype.MySQL, "mysql://alice:hunter2@./run/mysql.sock/d",
		"mysql://alice:xxxxx@./run/mysql.sock/d", "alice@./run/mysql.sock/d",
		"mysql://alice@./run/mysql.sock/d", false,
	},
	{drivertype.MySQL, "mysql:///run/a@b.sock/d", "=", "/run/a@b.sock/d", "=", false},

	// The path of any other driver's URL isn't decoded before the library splits it.
	{drivertype.Oracle, "oracle://h:1/a%3Fb%3Dc%2Fd", "=", "h:1/a%3Fb%3Dc%2Fd", "=", false},

	// An IPv6 address without brackets.
	{
		drivertype.MSSQL, "sqlserver://alice:hunter2@2001:db8::1234?database=s",
		"sqlserver://alice:xxxxx@2001:db8::1234?database=s", "alice@2001:db8::1234/s",
		"sqlserver://alice@2001:db8::1234?database=s", false,
	},
	{drivertype.MSSQL, "sqlserver://fe80::1:1433/x", "=", "fe80::1:1433/x", "=", false},

	// A URL with no scheme.
	{
		drivertype.ClickHouse, "//alice:hunter2@h:9000/d?max_threads=4&x=hunter2",
		"//alice:xxxxx@h:9000/d?max_threads=4&x=xxxxx", "alice@h:9000/d",
		"//alice@h:9000/d?max_threads=4&x=", false,
	},
	{
		drivertype.Oracle, "//alice:hunter2@h:1521/svc#hunter2",
		"//alice:xxxxx@h:1521/svc#xxxxx", "alice@h:1521/svc", "//alice@h:1521/svc", false,
	},

	// The database is in a param.
	{drivertype.MSSQL, "sqlserver://h/?Database=a%20b", "=", "h/a%20b", "=", false},
	{drivertype.MSSQL, "sqlserver://h?database=a&database=b", "=", "h/b", "=", false},
	{drivertype.MSSQL, "sqlserver://h?database=a&database=", "=", "h", "=", false},
	{drivertype.MSSQL, "sqlserver://h?database=a&database", "=", "h/a", "=", false},
	// The library ignores this name in a URL.
	{drivertype.MSSQL, "sqlserver://h?database=a&initial catalog=b", "=", "h/a", "=", false},
	{
		drivertype.MSSQL, "sqlserver://h?database=u:hunter2@h",
		"sqlserver://h?database=xxxxx", "h/xxxxx", "sqlserver://h?database=", true,
	},
	{drivertype.ClickHouse, "clickhouse://h?database=d", "=", "h/d", "=", false},
	// The library reads the first one, only in lower case, and it replaces the path.
	{drivertype.ClickHouse, "clickhouse://h:9000/a?database=b", "=", "h:9000/b", "=", false},
	{drivertype.ClickHouse, "clickhouse://h:9000?database=a&database=b", "=", "h:9000/a", "=", false},
	{drivertype.ClickHouse, "clickhouse://h:9000?Database=a", "=", "h:9000", "=", false},
	{drivertype.ClickHouse, "clickhouse://h:9000/a?Database=b", "=", "h:9000/a", "=", false},
	{drivertype.ClickHouse, "clickhouse://h:9000/a?database=", "=", "h:9000", "=", false},
	{drivertype.ClickHouse, "clickhouse://h:9000/a?database&database=b", "=", "h:9000", "=", false},
	{drivertype.ClickHouse, "clickhouse://h:9000/a?database=${env:DB}", "=", "h:9000/${env:DB}", "=", false},
	{
		drivertype.ClickHouse, "clickhouse://h:9000/a?database=b;x=1&dat%61base=c",
		"clickhouse://h:9000/a?xxxxx&dat%61base=c", "h:9000/c", "clickhouse://h:9000/a?&dat%61base=c", false,
	},
	{drivertype.MySQL, "mysql://h?database=d", "mysql://h?database=xxxxx", "h", "mysql://h?database=", false},

	// A param with no "=".
	{
		drivertype.MySQL, "mysql://h/d?hunter2&TLS&&x%20y&tls",
		"mysql://h/d?xxxxx&TLS&&xxxxx&tls", "h/d", "mysql://h/d?&TLS&&&tls", false,
	},
	{drivertype.MSSQL, "sqlserver://h?Password&user+id&port", "=", "h", "=", false},
	// It can be the end of the password, if there's an "@" in it.
	{
		drivertype.MySQL, "mysql://alice:hun@ter2x?y@h/d",
		"mysql://xxxxx", "mysql://xxxxx", "", true,
	},
	{
		drivertype.ClickHouse, "clickhouse://alice:hun@ter2x?a=b&y%40h/d",
		"clickhouse://xxxxx", "clickhouse://xxxxx", "", true,
	},
	{
		drivertype.Oracle, "oracle://alice:hun@ter2x:1/d?a=b;y@h/d",
		"oracle://xxxxx", "oracle://xxxxx", "", true,
	},
	{drivertype.MSSQL, "sqlserver://h?x@y", "sqlserver://xxxxx", "sqlserver://xxxxx", "", true},
	{drivertype.MSSQL, "sqlserver://h?x%40y", "sqlserver://h?xxxxx", "h", "sqlserver://h?", false},
	{
		drivertype.MSSQL, "sqlserver://alice:pw@h?app name=x@y",
		"sqlserver://alice:xxxxx@h?app name=x@y", "alice@h", "sqlserver://alice@h?app name=x@y", false,
	},
	{
		drivertype.MySQL, "mysql://h/d?tls=%zz&${env:A}${env:B}&${env:A}b",
		"mysql://h/d?xxxxx&${env:A}${env:B}&xxxxx", "h/d", "mysql://h/d?&${env:A}${env:B}&", false,
	},

	// A fragment.
	{drivertype.MySQL, "mysql://h/d#", "=", "h/d", "=", false},
	{drivertype.MySQL, "mysql://h/d#${env:A}${env:B}", "=", "h/d", "=", false},
	{drivertype.MySQL, "mysql://h/d#${env:A}b", "mysql://h/d#xxxxx", "h/d", "mysql://h/d", false},

	// The first placeholder in the user can supply the ":".
	{
		drivertype.Oracle, "oracle://${env:U}hunter2@h:1/d",
		"oracle://${env:U}xxxxx@h:1/d", "${env:U}xxxxx@h:1/d", "oracle://${env:U}@h:1/d", false,
	},
	{drivertype.Oracle, "${env:DSN}", "=", "=", "=", false},
	{drivertype.MySQL, "${env:BASE}/hunter2", "${env:BASE}xxxxx", "=", "", true},

	// Without the password, the ":" in the user would be before it.
	{
		drivertype.MSSQL, "sqlserver://a%3Ab:hunter2@h",
		"sqlserver://a%3Ab:xxxxx@h", "a%3Ab@h", "", false,
	},

	// The value of a safe param has a login or a "=" in it.
	{
		drivertype.ClickHouse, "clickhouse://h/d?alt_hosts=h2:1,h3&hosts=/u:hunter2",
		"clickhouse://h/d?alt_hosts=h2:1,h3&hosts=xxxxx", "h/d", "clickhouse://h/d?alt_hosts=h2:1,h3&hosts=", true,
	},
	{
		drivertype.Oracle, "oracle://alice@h:1/d?os user=u:hunter2@h&server=h2:1",
		"oracle://alice@h:1/d?os user=xxxxx&server=h2:1", "alice@h:1/d",
		"oracle://alice@h:1/d?os user=&server=h2:1", false,
	},
	{
		drivertype.ClickHouse, "clickhouse://h/d?username=u:hunter2",
		"clickhouse://h/d?username=xxxxx", "h/d", "clickhouse://h/d?username=", true,
	},
	{
		drivertype.MSSQL, "sqlserver://h?app name=x;password%3Dhunter2",
		"sqlserver://h?xxxxx", "h", "sqlserver://h?", false,
	},
	{
		drivertype.MSSQL, "sqlserver://h?app name=x%3Bpassword%3Dhunter2",
		"sqlserver://h?app name=xxxxx", "h", "sqlserver://h?app name=", false,
	},
	{
		drivertype.MSSQL, "sqlserver://h?port=hunter2",
		"sqlserver://h?port=xxxxx", "h", "sqlserver://h?port=", false,
	},

	// If there's no ":" before it, an "@" in a param is ordinary.
	{drivertype.MSSQL, "sqlserver://h?user id=me@corp", "=", "h", "=", false},
	{
		drivertype.MSSQL, "sqlserver://alice:hunter2@h:1433?user id=me@corp",
		"sqlserver://alice:xxxxx@h:1433?user id=me@corp", "alice@h:1433",
		"sqlserver://alice@h:1433?user id=me@corp", false,
	},
	{drivertype.MySQL, "mysql://h/my%40db", "=", "h/my%40db", "=", false},
}

// maskedURLs holds locations of which any part can be the password.
var maskedURLs = []struct {
	typ drivertype.Type
	loc string
}{
	{drivertype.MSSQL, "sqlserver://alice:hunter2"},
	{drivertype.MSSQL, "sqlserver://alice:hunter2/x"},
	{drivertype.MSSQL, "sqlserver://h:1433?user id=me@corp"},
	{drivertype.MSSQL, "sqlserver://alice/hunter2@h"},
	{drivertype.MSSQL, "sqlserver://localhost&password=p@ss"},
	{drivertype.MSSQL, "sqlserver://h:1433&password=p@ss"},
	{drivertype.MSSQL, "sqlserver://h;user id=a;password=hunter2"},
	{drivertype.MSSQL, "sqlserver://alice%3Ahunter2@h"},
	{drivertype.MSSQL, "sqlserver://h?hunter2$=x"},
	{drivertype.MySQL, "mysql://a%3Ab:hunter2@h/d"},
	{drivertype.MySQL, "mysql://alice:hunter2:3306/d"},
	{drivertype.MySQL, "mysql://alice:12?hunter2@h/d"},
	{drivertype.MySQL, "mysql://alice:12#hunter2@h/d"},
	{drivertype.Oracle, "oracle://alice:12?hunter2@h:1521/svc"},
	{drivertype.Oracle, "oracle://alice:pw@h/svc"},
	{drivertype.ClickHouse, "clickhouse://alice:hunter2,h2/d"},

	{drivertype.Rqlite, "rqlite://alice:hun/ter2@h"},
	{drivertype.Rqlite, "rqlite://alice:hunter2"},
	{drivertype.Cassandra, "cassandra://alice:9042?hunter2@h/ks"},
	{drivertype.Cassandra, "CASSANDRA://alice:hunter2"},
	{drivertype.Rqlite, "RQLITE://alice:hunter2@h"},
	{drivertype.Databricks, "Databricks://token:hunter2@h:443/sql"},
	{drivertype.Databricks, "databricks://token:12/dapi1@h:443/sql"},
	{drivertype.Databricks, "databricks://token:hunter2@h/sql"},
	{drivertype.Databricks, "databricks://token:p@h:443/default;PWD=hunter2"},

	// The fragment counts as part of the path.
	{drivertype.MySQL, "mysql://alice#hunter2@h/d"},
	{drivertype.MySQL, "mysql://alice:pw@h/d#hunter2@h2"},
	{drivertype.MySQL, "mysql://alice:pw@h/d?x=1#hunter2%40h2"},
	// A placeholder can supply the ":".
	{drivertype.MSSQL, "sqlserver://${env:H}?user id=me@corp"},
	// Only Postgres reads this host as the path of a socket.
	{drivertype.MySQL, "mysql://./run/a@b.sock/d"},
	{drivertype.MySQL, "mysql://alice:pw@/run/a@b.sock/d"},
	{drivertype.ClickHouse, "clickhouse://[::1],alice:2024/Winter@h/d"},
	// go-sql-driver reads the path after it's decoded, so it can have params in it.
	{drivertype.MySQL, "mysql://alice:pw@h:3306/sales%3Fapp_token%3Dhunter2"},
	{drivertype.MySQL, "mysql://h/sales%3fhunter2?tls=true"},
	{drivertype.MySQL, "mysql://alice:pw@/run/mysql.sock/sales%3Fapp_token%3Dhunter2"},
	{drivertype.MySQL, "mysql://alice:pw@h/hunter2)%2Fsales"},
	// The host is an IPv6 address, but it can also be a user and the start of a password.
	{drivertype.MSSQL, "sqlserver://dba::2024/Winter@h"},
	{drivertype.MSSQL, "sqlserver://alice:pw@dba::2024/Winter@h"},
	// The name isn't one that sq knows.
	{drivertype.MSSQL, "sqlserver://h?pass+word=hunter2"},
	{drivertype.MySQL, "mysql://h/d?user%20id=alice"},
	{drivertype.MySQL, "mysql://h/mysql://alice:hunter2@h/d"},
	// It's another driver's URL.
	{drivertype.MySQL, "postgres://alice:hunter2@h/d"},
	{drivertype.MySQL, "MySQL://alice:hunter2@h/d"},
	{drivertype.MySQL, "mysql://alice:hunter2@h/\x00"},
	{drivertype.ClickHouse, "clickhouse://alice:hunter2@h/${"},
}

func TestDisplayURL(t *testing.T) {
	or := func(s, same string) string {
		if s == "=" {
			return same
		}
		return s
	}

	for _, tc := range displayURLTests {
		t.Run(tc.loc, func(t *testing.T) {
			display := or(tc.display, tc.loc)
			types := []drivertype.Type{tc.typ}
			if strings.HasPrefix(tc.loc, string(tc.typ)+"://") {
				types = append(types, drivertype.None) // The scheme gives the type.
			}
			for _, typ := range types {
				loc := Parse(typ, tc.loc)
				require.Equal(t, display, loc.Display())
				require.Equal(t, display, loc.String())
				require.Equal(t, or(tc.short, display), loc.Short())
				require.Equal(t, or(tc.stripped, display), loc.Stripped())
				require.Equal(t, tc.ambiguous, loc.Ambiguous())
				require.Equal(t, loc.Stripped(), loc.WithText(loc.Stripped()).Stripped(), "stripped twice")
			}
		})
	}

	requireMasked := func(typ drivertype.Type, text, want string) {
		loc := Parse(typ, text)
		for _, got := range []string{loc.Display(), loc.String(), loc.Short()} {
			require.Equal(t, want, got, "%s %q", typ, text)
		}
		require.Empty(t, loc.Stripped(), "%s %q", typ, text)
		require.True(t, loc.Ambiguous(), "%s %q", typ, text)
	}
	for _, tc := range maskedURLs {
		scheme, _, _ := strings.Cut(tc.loc, "://")
		requireMasked(tc.typ, tc.loc, scheme+"://xxxxx")
	}
	// These have no scheme that sq knows.
	requireMasked(drivertype.MySQL, "", "")
	requireMasked(drivertype.MySQL, "alice:hun/ter2@tcp(h:3306)/d", "xxxxx")
	requireMasked(drivertype.MySQL, "hunter2://alice@h/d", "xxxxx")
	requireMasked(drivertype.ClickHouse, "tcp://alice:hunter2/d", "xxxxx")
	requireMasked(drivertype.ClickHouse, "clickhouse:/alice:hunter2@h:1/d", "xxxxx")
	requireMasked(drivertype.ClickHouse, "//alice:hunter2/d", "xxxxx")
	requireMasked(drivertype.Oracle, "alice:hunter2@h:1521/svc", "xxxxx")
	requireMasked(drivertype.Oracle, "//alice:12?hunter2@h:1521/svc", "xxxxx")
	requireMasked(drivertype.Databricks, "jdbc:databricks://h:443/default;PWD=hunter2", "xxxxx")
	requireMasked(drivertype.Databricks, "token:hunter2@h:443/sql", "xxxxx")
}

// TestDisplayURL_Symbols is like TestDisplayPostgres_Symbols.
func TestDisplayURL_Symbols(t *testing.T) {
	for _, url := range urlPrefixes {
		for _, position := range urlPositions {
			if position.whole {
				checkSymbols(t, url.typ, url.prefix+position.format)
			}
		}
	}
}
