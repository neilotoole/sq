package location

import (
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestDisplayFile(t *testing.T) {
	windowsBase := `C:\data\a.csv`
	if runtime.GOOS == "windows" {
		windowsBase = "a.csv"
	}

	for _, tc := range []struct {
		typ                 drivertype.Type
		loc, display, short string
	}{
		{
			drivertype.SQLite, "sqlite3:///data/x.db?_auth_user=alice&_auth_pass=hunter2&mode=ro",
			"sqlite3:///data/x.db?_auth_user=alice&_auth_pass=xxxxx&mode=ro", "x.db",
		},
		{
			drivertype.SQLite, "sqlite3:///data/x.db?_key=hunter2#x9",
			"sqlite3:///data/x.db?_key=xxxxx#xxxxx", "x.db",
		},
		{drivertype.SQLite, "sqlite3://file:/data/x.db?mode=ro", "=", "x.db"},
		{drivertype.SQLite, "sqlite3://file:/data/a@b.db?mode=ro", "=", "a@b.db"},
		{drivertype.SQLite, "sqlite3://file:///Users/a@b.com/x.db", "=", "x.db"},
		{drivertype.SQLite, "sqlite3://C:/data/x.db", "=", "x.db"},
		{drivertype.SQLite, "sqlite3://C:/Users/a@b.com/x.db", "=", "x.db"},
		{drivertype.SQLite, `sqlite3://C:\Users\a@b.com\x.db`, "=", `C:\Users\a@b.com\x.db`},
		{drivertype.SQLite, "/data/x.db", "=", "x.db"},
		{drivertype.SQLite, "sqlite3:x.db", "=", "x.db"},
		{drivertype.SQLite, "sqlite3:/data/x.db", "=", "x.db"},
		{drivertype.SQLite, ":memory:", "=", ":memory:"},
		{drivertype.SQLite, "weird:notes.db", "=", "weird:notes.db"},
		{
			drivertype.SQLite, "sqlite3:///data/x.db?_fk=1&_timeout=9&cache=shared&vfs=unix&hunter2",
			"sqlite3:///data/x.db?_fk=1&_timeout=9&cache=shared&vfs=unix&xxxxx", "x.db",
		},
		{
			drivertype.SQLite, "sqlite3:///data/x.db?_auth_user=alice:hunter2",
			"sqlite3:///data/x.db?_auth_user=xxxxx", "x.db",
		},
		{drivertype.SQLite, "sqlite3:///data/x.db?_auth_pass=${env:PW}", "=", "x.db"},
		{drivertype.SQLite, "sqlite3:///data/10:30@home.db", "sqlite3:///data/10:xxxxx@home.db", "10:xxxxx@home.db"},
		{drivertype.None, "sqlite3:///data/x.db?_key=hunter2", "sqlite3:///data/x.db?_key=xxxxx", "x.db"},

		{drivertype.SQLite, "sqlite3://", "=", "sqlite3://"},
		{drivertype.SQLite, "sqlite3://?_key=x", "sqlite3://?_key=xxxxx", "sqlite3://?_key=xxxxx"},
		{drivertype.SQLite, "", "=", ""},
		{drivertype.CSV, "", "=", ""},

		{drivertype.DuckDB, "duckdb://:memory:?threads=2", "=", ":memory:"},
		{drivertype.DuckDB, "duckdb://:memory:?temp_directory=/a@b", "=", ":memory:"},
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?threads=4&memory_limit=1GB&allowed_paths=a",
			"duckdb:///x.duckdb?threads=4&memory_limit=1GB&allowed_paths=xxxxx", "x.duckdb",
		},
		{drivertype.DuckDB, "duckdb:///a#b.duckdb?threads=2", "=", "a#b.duckdb"},
		{drivertype.DuckDB, "duckdb://https://h/x.duckdb", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb://https://h/me@1.2/x.duckdb", "=", "x.duckdb"},
		// "sq add" cleans the path, so a URL in it has only one slash.
		{drivertype.DuckDB, "duckdb:///cwd/https:/h/x.duckdb", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb:///cwd/https:/h/me@1.2/x.duckdb", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb:///data/ab:/x.duckdb", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb:///data/a:/me@corp/x.duckdb", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb:///data/a b:/me@corp/x.duckdb", "=", "x.duckdb"},
		{drivertype.SQLite, "sqlite3://file:/a@b.db", "=", "a@b.db"},
		{drivertype.SQLite, "sqlite3:///cwd/file:/a@b.db", "=", "a@b.db"},
		{drivertype.SQLite, "sqlite3://C:/a@b.db", "=", "a@b.db"},
		{drivertype.DuckDB, "duckdb://https://h/me%401.2/x.duckdb?temp_directory=a@b", "=", "x.duckdb"},
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?extension_directory=/e/a=b&extension_directories=['/e/a=b']",
			"=", "x.duckdb",
		},
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?s3_region=eu&s3_endpoint=h:9000&s3_url_style=path&s3_use_ssl=false",
			"=", "x.duckdb",
		},
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?s3_endpoint=u:hunter2@h&s3_access_key_id=AKIA1",
			"duckdb:///x.duckdb?s3_endpoint=xxxxx&s3_access_key_id=xxxxx", "x.duckdb",
		},
		{drivertype.DuckDB, "duckdb:///x.duckdb?error_on_division_by_zero=true&logging_storage=stdout", "=", "x.duckdb"},
		{drivertype.DuckDB, `duckdb://C:\x.duckdb?threads=2`, "=", `C:\x.duckdb`},
		{drivertype.DuckDB, "duckdb:///data/me@corp/x.duckdb", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb://${env:HOME}/me@corp/x.duckdb", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb:///data/${file:/a?b}.duckdb?threads=2", "=", "${file:/a?b}.duckdb"},
		{
			drivertype.DuckDB, "${env:DIR}/x.duckdb?motherduck_token=hunter2",
			"${env:DIR}/x.duckdb?motherduck_token=xxxxx", "x.duckdb",
		},
		{drivertype.DuckDB, "${env:DB}&motherduck_token=hunter2", "${env:DB}&motherduck_token=xxxxx", "${env:DB}"},
		// The value of this param is a directory, so a "=" in it isn't another field.
		{drivertype.DuckDB, "duckdb:///x.duckdb?temp_directory=/t/env=prod", "=", "x.duckdb"},
		{drivertype.DuckDB, "duckdb:///x.duckdb?Temp_Directory=C%3A%5Ca@b", "=", "x.duckdb"},
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?memory_limit=1GB%3Bpassword%3Dhunter2",
			"duckdb:///x.duckdb?memory_limit=xxxxx", "x.duckdb",
		},

		{drivertype.CSV, "/data/10:30@home.csv", "/data/10:xxxxx@home.csv", "10:xxxxx@home.csv"},
		{drivertype.CSV, "/data/10:${env:X}@home.csv", "=", "10:${env:X}@home.csv"},
		{drivertype.CSV, "/data/a=b?c#d.csv", "=", "a=b?c#d.csv"},
		{drivertype.CSV, "report;token=summary.csv", "=", "report;token=summary.csv"},
		{drivertype.CSV, "reports/a@b.csv", "=", "a@b.csv"},
		// Only a password together with a user or host is a connection string.
		{drivertype.SQLite, "exports/password=summary.db", "=", "password=summary.db"},
		{drivertype.CSV, "password=a.csv", "=", "password=a.csv"},
		{drivertype.CSV, "/data/host=a/user=b.csv", "=", "user=b.csv"},
		{drivertype.CSV, "/data/myhost=a/password=b.csv", "=", "password=b.csv"},
		{drivertype.CSV, "/data/host/user/password.csv", "=", "password.csv"},
		{drivertype.CSV, `C:\data\a.csv`, "=", windowsBase},
		{drivertype.TSV, "${env:DIR}/actor.tsv", "=", "actor.tsv"},
		{drivertype.CSV, "${env:DIR}/actor.csv", "=", "actor.csv"},
		{drivertype.CSV, "${env:DIR}/a#1.csv", "=", "a#1.csv"},
		// What follows the placeholder is the rest of a path, even if it has an "@".
		{drivertype.CSV, "${env:DIR}/me@corp.com/actor.csv", "=", "actor.csv"},
		{drivertype.CSV, "${env:DIR}/me%40corp.com/actor.csv", "=", "actor.csv"},
		{drivertype.DuckDB, `${env:DIR}\me@corp.com/x.duckdb`, "=", "x.duckdb"},
		{drivertype.CSV, "${env:DIR}/10:30@home.csv", "${env:DIR}/10:xxxxx@home.csv", "10:xxxxx@home.csv"},
		{
			drivertype.CSV, "${env:DIR}/me@corp.com/a.csv?sig=hun@ter2",
			"${env:DIR}/me@corp.com/a.csv?sig=xxxxx", "a.csv",
		},
		{drivertype.CSV, "/data/${env:REGION}/a.csv?b", "=", "a.csv?b"},
		{drivertype.CSV, "${env:BASE}/a.csv?sig=hunter2", "${env:BASE}/a.csv?sig=xxxxx", "a.csv"},
		{
			drivertype.CSV, "${env:BASE}/api?$limit=5&f[a]=b&hunter2&s=${env:S}#x9",
			"${env:BASE}/api?$limit=xxxxx&f[a]=xxxxx&xxxxx&s=${env:S}#xxxxx", "api",
		},
		{drivertype.CSV, "${env:URL}&sig=hunter2&page=2", "${env:URL}&sig=xxxxx&page=xxxxx", "${env:URL}"},
		{drivertype.CSV, "${env:BASE}ter2@h/a.csv", "${env:BASE}xxxxx", "${env:BASE}xxxxx"},
		{drivertype.CSV, "${env:BASE}ter2%40h/a.csv", "${env:BASE}xxxxx", "${env:BASE}xxxxx"},
		{drivertype.CSV, "${file:/abs/a@b}", "=", "${file:/abs/a@b}"},
		{drivertype.CSV, "@stdin", "=", "@stdin"},
		{drivertype.XLSX, "/data/what?now#1.xlsx", "=", "what?now#1.xlsx"},
		{drivertype.JSONL, "ab:c.jsonl", "=", "ab:c.jsonl"},
	} {
		t.Run(string(tc.typ)+" "+tc.loc, func(t *testing.T) {
			want := tc.display
			if want == "=" {
				want = tc.loc
			}
			loc := Parse(tc.typ, tc.loc)
			require.Equal(t, want, loc.Display())
			require.Equal(t, want, loc.String())
			require.Equal(t, tc.short, loc.Short())
			require.NoError(t, loc.Err())
			ambiguous := strings.HasSuffix(tc.display, "}xxxxx") || strings.HasSuffix(tc.loc, "alice:hunter2")
			require.Equal(t, ambiguous, loc.Ambiguous())
			require.False(t, loc.IsURL())
		})
	}
}

// TestDisplayFile_Masked has locations that are masked in full.
func TestDisplayFile_Masked(t *testing.T) {
	for _, tc := range []struct {
		typ       drivertype.Type
		loc, want string
	}{
		{drivertype.DuckDB, "postgres://u:hunter2@h/d", "postgres://xxxxx"},
		{drivertype.DuckDB, "duckdb://alice:hun/ter2@h/d", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://alice:hun?ter2@h/d", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://alice:hun?x=ter2@h/d", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://alice:hun?x#ter2@h/d", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://https://u:hun/ter2@h/x.duckdb", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://https://u:hun?ter2@h/x.duckdb", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb:///x.duckdb?my hunter2=1", "duckdb://xxxxx"},
		{drivertype.SQLite, "sqlite://u:hunter2@h", "sqlite://xxxxx"},
		{drivertype.SQLite, "SQLITE3:///data/x.db", "SQLITE3://xxxxx"},
		{drivertype.SQLite, "https://u:hunter2@h/x.db", "https://xxxxx"},
		{drivertype.CSV, "sftp://u:hunter2@h/a.csv", "xxxxx"},
		{drivertype.JSON, "postgres://u:hunter2@h/d", "postgres://xxxxx"},
		{drivertype.CSV, "/data/sftp://u:hun/ter2@h/a.csv", "xxxxx"},
		{drivertype.DuckDB, "duckdb://alice:hun/ter2%40h/d", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://alice:hun?ter2%40h/d", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://https://hunter2@h/x", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://https://hunter2%40h/x", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://https://u:hun/ter2%40h/x", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://https://u%3Ahun/ter2@h/x", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://https://p.example/https://u:hun/ter2@h/x", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb://alice:hun/ter2@h/s3://b/x", "duckdb://xxxxx"},
		// "sq add" cleans the path of a database, so there's only one slash.
		{drivertype.DuckDB, "duckdb:///cwd/https:/hunter2@h/x", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb:///cwd/https:/hunter2%40h/x", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb:///cwd/postgres:/u:hun/ter2@h/d", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb:///cwd/s3:/b/https:/hunter2@h/x", "duckdb://xxxxx"},
		{drivertype.SQLite, "sqlite3:///cwd/file:/https:/hunter2@h/x", "sqlite3://xxxxx"},
		{drivertype.SQLite, "sqlite3:///cwd/sqlite3+x:/u:hun?ter2@h", "sqlite3://xxxxx"},
		// A server's connection string, with the driver of a file.
		{drivertype.CSV, "host=db password=hunter2", "xxxxx"},
		{drivertype.CSV, "/data/host=db password=hunter2", "xxxxx"},
		{drivertype.XLSX, `C:\data\Server=db;User ID=alice;Password=hunter2`, "xxxxx"},
		{drivertype.CSV, "h1,h2:9042?password=hunter2&username=y", "xxxxx"},
		{drivertype.CSV, "AuthMech=3;UID=token;PWD=50%${env:PAT}", "xxxxx"},
		{drivertype.CSV, "DRIVER={pg};UID=alice;PWD=hunter2", "xxxxx"},
		{drivertype.CSV, "PWD=hunter2,uid=x", "xxxxx"},
		{drivertype.CSV, "jdbc:databricks://h:443/default;httpPath=/x;PWD=hunter2", "xxxxx"},
		{drivertype.CSV, "/data/jdbc:postgresql://h/d?token=hunter2", "xxxxx"},
		{drivertype.CSV, "jdbc:postgresql://h/d?\npassword=hunter2", "xxxxx"},
		{drivertype.CSV, "jdbc:oracle:thin:alice/hunter2@h:1521:orcl", "xxxxx"},
		{drivertype.SQLite, "jdbc:databricks://h:443/default;PWD=hunter2", "xxxxx"},
		{drivertype.DuckDB, "duckdb:///data/jdbc:mysql:/h/d?token=hunter2", "duckdb://xxxxx"},
		{drivertype.DuckDB, "duckdb:///data/host=db password=hunter2", "duckdb://xxxxx"},
		{drivertype.SQLite, "user=alice password=hunter2", "xxxxx"},
		{drivertype.None, "duckdb://alice:hun/ter2@h/d", "duckdb://xxxxx"},
	} {
		loc := Parse(tc.typ, tc.loc)
		require.Equal(t, tc.want, loc.Display(), tc.loc)
		require.Equal(t, tc.want, loc.String(), tc.loc)
		require.Equal(t, tc.want, loc.Short(), tc.loc)
		require.Empty(t, loc.Stripped(), tc.loc)
		require.True(t, loc.Ambiguous(), tc.loc)
	}
}

func TestParseFile_Err(t *testing.T) {
	for _, tc := range []struct {
		typ       drivertype.Type
		loc, want string
	}{
		{drivertype.DuckDB, "postgres://u@h/d", "invalid duckdb location: doesn't start with 'duckdb://'"},
		{drivertype.SQLite, "https://h/x.db", "invalid sqlite3 location: doesn't start with 'sqlite3://'"},
		{drivertype.CSV, "sftp://h/a.csv", "invalid csv location: unsupported scheme"},
		{drivertype.XLSX, "s3+x://h/a.xlsx", "invalid xlsx location: unsupported scheme"},
		{drivertype.CSV, "/a\x00.csv", "invalid csv location: NUL isn't allowed at byte 3"},
		{drivertype.JSONA, "${env:X.json", "invalid jsona location: malformed placeholder"},
		{drivertype.CSV, "c://a.csv", ""},
		{drivertype.CSV, "a/b://c.csv", ""},
		{drivertype.CSV, "", ""},
		{drivertype.DuckDB, "", ""},
		{drivertype.DuckDB, "duckdb://", ""},
		{drivertype.DuckDB, "duckdb://postgres://h/d", ""},
	} {
		err := Parse(tc.typ, tc.loc).Err()
		if tc.want == "" {
			require.NoError(t, err, tc.loc)
			continue
		}
		require.EqualError(t, err, tc.want, tc.loc)
	}
}

func TestParseFile_Parts(t *testing.T) {
	for _, tc := range []struct {
		typ  drivertype.Type
		text string
		want []string
	}{
		{drivertype.DuckDB, "duckdb:///a#b?threads=2&&x#c?d", []string{"path=/a#b", "threads=2", "=x", "fragment=c?d"}},
		{drivertype.DuckDB, "duckdb://", []string{"path="}},
		{drivertype.DuckDB, "duckdb:x?${env:P}#", []string{"path=x", "fragment="}},
		{drivertype.SQLite, "x.db", []string{"path=x.db"}},
		{drivertype.SQLite, "sqlite3:/x.db?_loc=a;b", []string{"path=/x.db", "=_loc=a;b"}},
		{drivertype.CSV, "/a?b=c#d", []string{"path=/a?b=c#d"}},
		{drivertype.CSV, "${env:A}/a?b=c#d", []string{"path=${env:A}/a", "b=c", "fragment=d"}},
		{drivertype.CSV, "${env:A}${env:B}&b=c", []string{"path=${env:A}${env:B}", "b=c"}},
	} {
		p := locData{typ: tc.typ, text: tc.text}.parse()
		require.Nil(t, p.err, tc.text)
		require.Equal(t, tc.want, partStrings(p, tc.text), tc.text)
		require.NoError(t, checkSpans(p), tc.text)
	}
}

func TestLoc_Stripped_File(t *testing.T) {
	for _, tc := range []struct {
		typ       drivertype.Type
		loc, want string
	}{
		{drivertype.SQLite, "sqlite3:///x.db?_auth_pass=hunter2&mode=ro#x9", "sqlite3:///x.db?_auth_pass=&mode=ro"},
		{drivertype.SQLite, "sqlite3:///x.db?_auth_pass=${env:PW}", "sqlite3:///x.db?_auth_pass=${env:PW}"},
		{drivertype.DuckDB, "duckdb:///x.duckdb?threads=2", "duckdb:///x.duckdb?threads=2"},
		{drivertype.CSV, "/data/a=b?c#d.csv", "/data/a=b?c#d.csv"},
		// Without part of its name, it's the path of another file.
		{drivertype.SQLite, "sqlite3:///data/10:30@home.db", ""},
		{drivertype.CSV, "/data/10:30@home.csv", ""},
		{drivertype.CSV, "${env:BASE}ter2@h/a.csv", ""},
	} {
		require.Equal(t, tc.want, Parse(tc.typ, tc.loc).Stripped(), tc.loc)
	}
}

func TestIsServer(t *testing.T) {
	for _, typ := range []drivertype.Type{
		drivertype.Pg, drivertype.MSSQL, drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
		drivertype.Rqlite, drivertype.Cassandra, drivertype.Databricks, drivertype.BigQuery,
	} {
		require.True(t, IsServer(typ), typ)
	}
	for _, typ := range []drivertype.Type{
		drivertype.None, drivertype.SQLite, drivertype.DuckDB, drivertype.CSV, drivertype.TSV,
		drivertype.JSON, drivertype.JSONA, drivertype.JSONL, drivertype.XLSX, drivertype.Parquet, "ppl",
	} {
		require.False(t, IsServer(typ), typ)
	}
}
