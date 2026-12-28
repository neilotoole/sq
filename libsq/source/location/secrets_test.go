package location_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
	"github.com/neilotoole/sq/testh/tu"
)

func TestLoc_RegisterSecrets(t *testing.T) {
	const pg = drivertype.Pg
	testCases := []struct {
		typ      drivertype.Type
		loc      string
		refs     []string
		in, want string
	}{
		{
			pg, "postgres://alice:p%40ss1@db.example/sales", nil,
			"alice p@ss1 p%40ss1 db.example sales", "alice xxxxx xxxxx db.example sales",
		},
		{
			pg, "postgres://alice:p%40ss1@db.example:5432/sales",
			[]string{"alice", "p@ss1", "db.example", "5432", "sales"},
			"alice p@ss1 db.example:5432 sales", "alice xxxxx db.example:5432 sales",
		},
		{
			pg, "postgres://alice:p%40ss1@db.example:5432/sales",
			[]string{"db.example:5432"},
			"p@ss1 db.example:5432 (1.2.3.4)", "xxxxx db.example:5432 (1.2.3.4)",
		},
		{
			pg, "postgres://alice@db.example/sales?timezone=Mars/Base&x=Venus/9",
			[]string{"Mars/Base", "Venus/9"},
			"Mars/Base Venus/9", "Mars/Base xxxxx",
		},
		{
			pg, "postgres://alice@[::1]:1/d",
			[]string{"[::1]:1"},
			"dial tcp [::1]:1: refused", "dial tcp [::1]:1: refused",
		},
		{
			pg, "postgres://alice@staging.db.example/app_staging?sslrootcert=/Users/me/ca.crt",
			[]string{"staging", "/Users/me"},
			"app_staging staging.db.example /Users/me/x", "app_staging staging.db.example /Users/me/x",
		},
		{
			pg, "postgres://alice@db.example/sales?role=reader1&jit=on&work_mem=64&x=1234", nil,
			"reader1 on 64 1234", "xxxxx on 64 xxxxx",
		},
		{
			pg, "postgres://alice@db.example/sales?options=-c%20work_mem%3Dabc1%20-c%20jit%3Doff", nil,
			`-c work_mem=abc1 -c jit=off; "abc1" off`, `xxxxx; "xxxxx" off`,
		},
		{
			pg, `postgres://alice@h/d?options=-c%20work_mem%3Dalpha9%5C%20beta9%20--app.tok%3Dabc12`, nil,
			`"alpha9 beta9" "abc12"`, `"xxxxx" "xxxxx"`,
		},
		// The space has no backslash before it, so "cd34" isn't part of the setting.
		{
			pg, "postgres://alice@h/d?options=-c%20a.b%3Dab12%20cd34%20-e%20on%20alice", nil,
			"ab12 cd34 -e on alice", "xxxxx xxxxx -e on alice",
		},
		{
			pg, "postgres://alice@h/d?options=--search-path%3Dpublic", nil,
			"public.actor", "public.actor",
		},
		{
			pg, "postgres://alice@h/d?options=-c%20search-path%3Dpublic", nil,
			"public.actor", "public.actor",
		},
		{pg, "postgres://alice@h/d?options=-c%20statement-timeout%3D5min", nil, "5min", "5min"},
		{pg, "postgres://alice@h/d?options=-csearch_path%3Dpublic", nil, "public", "public"},
		{
			pg, "postgres://alice@h/d?options=-chunter2%20-Winter9%20--on%20-e%20q7", nil,
			"-chunter2 hunter2 -Winter9 --on -e q7", "xxxxx xxxxx xxxxx --on -e xxxxx",
		},
		{
			pg, "postgres://alice@ep-cool-123.example/d?options=endpoint%3Dep-cool-123%20-c%20search_path%3Dpublic", nil,
			"ep-cool-123.example public.actor", "ep-cool-123.example public.actor",
		},
		{
			pg, "postgres://alice@db.example/sales?lock_timeout=postgres://u:hunter2@h/d", nil,
			`"postgres://u:hunter2@h/d" hunter2 u`, `"xxxxx" xxxxx u`,
		},
		{
			pg, "postgres://alice@h/d?lock_timeout=postgres://u:p1:q2@r3@h/d", nil,
			"p1:q2@r3 p1 q2 r3", "xxxxx xxxxx xxxxx xxxxx",
		},
		{
			pg, "postgres://alice@h/d?lock_timeout=postgres://u:12:%2541b9@h/d", nil,
			"12:%41b9 12:Ab9", "xxxxx xxxxx",
		},
		{
			pg, "postgres://alice@h/d?work_mem=alpha%3A%2F%2Fu%3As%2523cret99%40h%2Fd", nil,
			"s#cret99 s%23cret99", "xxxxx xxxxx",
		},
		{pg, "postgres://alice:sales@db.example/sales", nil, "sales", "sales"},
		{
			pg, `host=db.example user=alice password='it\'s1' dbname=sales`, nil,
			`it's1 it\'s1 alice`, "xxxxx xxxxx alice",
		},
		{pg, "postgres://alice:h1,h2@h1,h2:1/d", nil, "h1,h2", "h1,h2"},
		{pg, "host=h1,h2 user=alice password=h2 dbname=sales", nil, "h1 h2 alice", "h1 h2 alice"},
		{pg, "postgres://alice:h2@h1%2Ch2/d", nil, "h2", "h2"},
		{pg, "host=h1,h2 user=alice password=h1,h2 dbname=sales", nil, "h1,h2", "h1,h2"},
		{pg, "postgres://h/d?user=alice&password=alice", nil, "alice", "alice"},
		{pg, "postgres://alice@h/d?dbname=sales&password=sales", nil, "sales", "sales"},
		{pg, "postgres://alice:123@h/d", nil, "123", "xxxxx"},
		{pg, "postgres://alice@h/d?password=123", nil, "123", "xxxxx"},
		{pg, "postgres://alice@h/d?jit=TRUE&x=Off&y=123", nil, "TRUE Off 123", "TRUE Off 123"},
		{pg, "postgres://alice@h/d?x=yes&y=no", nil, "yes no", "yes no"},
		{pg, "postgres://alice@h/d?jit=off", []string{"off"}, "off", "off"},
		{pg, "postgres://alice@h/d?x=.&options=-c%20a.b%3D-", nil, "127.0.0.1 a-b", "127.0.0.1 a-b"},
		{pg, "postgres://alice@h/d?application_name=my%20app", []string{" my app "}, "my app", "my app"},
		{pg, "postgres://alice@h/d?application_name=my%20app", []string{"my%20app"}, "my%20app", "my%20app"},
		// A safe setting can still have a login in it.
		{
			pg, `postgres://alice@h/d?options=-c%20search_path%3Dx://u:alpha9%5C%20beta9@h2`, nil,
			`"x://u:alpha9 beta9@h2"`, `"x://u:xxxxx@h2"`,
		},
		// The placeholder is the whole location. A password that's also the user, or the word
		// "postgres", isn't masked.
		{
			pg, "postgres://alice:alice@h/d",
			[]string{"postgres://alice:alice@h/d"},
			"alice postgres", "alice postgres",
		},
		{
			pg, "postgres://alice:postgres@h/d",
			[]string{"postgres://alice:postgres@h/d"},
			"alice postgres", "alice postgres",
		},
		{
			pg, "postgres://alice:p%40ss1@h/d",
			[]string{"postgres://alice:p%40ss1@h/d"},
			"p@ss1 p%40ss1 p", "xxxxx xxxxx p",
		},
		// The "@" in the param isn't the end of the password.
		{
			pg, "postgres://alice:pw12@h.example:5444/sales?application_name=me@x",
			[]string{"postgres://alice:pw12@h.example:5444/sales?application_name=me@x"},
			"pw12 h.example:5444 sales me", "xxxxx h.example:5444 sales me",
		},
		{
			pg, "postgres://alice@h.example:5444/sales?application_name=me@x",
			[]string{"postgres://alice@h.example:5444/sales?application_name=me@x"},
			"h.example:5444 sales me", "h.example:5444 sales me",
		},

		// Ambiguous.
		{
			pg, "postgres://alice:2024/Winter9@db.example/sales", nil,
			"alice 2024 Winter9@db.example/sales Winter9", "xxxxx xxxxx xxxxx@xxxxx/xxxxx xxxxx",
		},
		{pg, "postgres://alice:2024/Winter9@h/d", nil, "alice:2024/Winter9@h/d", "xxxxx"},
		{pg, "postgres://alice:123/x@h/d", []string{"123"}, "123", "xxxxx"},
		{pg, "postgres://alice:2024/%41bc9@h/d", nil, "%41bc9 Abc9", "xxxxx xxxxx"},
		// It's the name of a param, but there's no "=" after it.
		{pg, "postgres://alice:2024/service@h/d", nil, "service", "xxxxx"},
		{pg, `host=h;user=alice;password=hun1\ter2`, nil, "hun1ter2", "xxxxx"},
		{
			pg, `postgres://alice:2024/a1#b1:c1;d1,e1'f1"g1%20h1@h/d`, nil,
			"a1 b1 c1 d1 e1 f1 g1 h1", "xxxxx xxxxx xxxxx xxxxx xxxxx xxxxx xxxxx xxxxx",
		},
		{
			pg, "postgres://db.example?user=alice&password=hun1@ter2", nil,
			"db.example?user=alice&password=hun1 ter2 password sslmode",
			"xxxxx?user=xxxxx&password=xxxxx xxxxx password sslmode",
		},
		{
			pg, "postgres://h:hunter2/d",
			[]string{"postgres://h:hunter2/d"},
			"postgres://h:hunter2/d hunter2", "xxxxx xxxxx",
		},
		{
			pg, "postgres://alice:2024/Winter9@h/postgres?sslmode=disable&connect_timeout=10&jit=on", nil,
			"postgres sslmode connect_timeout=10 on", "postgres sslmode connect_timeout=10 on",
		},
		{
			pg, "postgres://alice:h%zz/p%2523ss9@h/d", nil,
			"p%2523ss9 p%23ss9", "xxxxx xxxxx",
		},
		// Punctuation on its own isn't masked.
		{
			pg, "postgres://alice:20/x9@[::1]:3306/d", nil,
			"[a] b arr[0] 2026-12-28T10:00:00.123", "[a] b arr[0] 2026-12-28T10:00:00.123",
		},
		{
			pg, "postgres://alice:20/-:.@h/d", nil,
			"[a] b arr[0] 2026-12-28T10:00:00.123", "[a] b arr[0] 2026-12-28T10:00:00.123",
		},
		// pgx rejects this.
		{pg, "postgres://alice@h/d?hunter2", nil, `"hunter2"`, `"xxxxx"`},

		// Drivers with no grammar.
		{
			drivertype.MySQL, "mysql://alice:p%40ss1@db.example/sales",
			[]string{"p@ss1"},
			"alice p@ss1 db.example sales", "alice xxxxx db.example sales",
		},
		{
			drivertype.MSSQL, "server=db.example;user id=alice;password=p@ss1",
			[]string{"p@ss1"},
			"alice p@ss1 db.example", "alice xxxxx db.example",
		},
		{
			drivertype.MSSQL, "server=db.example;port=1444;user id=alice;password=p@ss1",
			[]string{"db.example", "1444", "alice", "p@ss1"},
			"db.example:1444 alice p@ss1", "db.example:1444 alice xxxxx",
		},
		{
			drivertype.MySQL, "mysql://u:p%40hunter2pass!@h.example/d", nil,
			"p%40hunter2pass! p@hunter2pass!", "xxxxx xxxxx",
		},
		{drivertype.MySQL, "mysql://alice:pass9:1@h/d", nil, "pass9:1 1 row", "xxxxx 1 row"},
		{
			drivertype.MySQL, "mysql://alice:2024/Winter9x%40db.example/sales", nil,
			"'Winter9x@db.example/sales'", "'xxxxx@xxxxx/xxxxx'",
		},
		{
			drivertype.DuckDB, "duckdb:///x/postgres:/u:hunter2pass@h.example/d",
			[]string{"postgres://u:hunter2pass@h.example/d"},
			"/x/postgres:/u:hunter2pass@h.example/d", "/x/postgres:/u:xxxxx@h.example/d",
		},
		{
			drivertype.SQLite, "sqlite3:///data/x/app.db?_auth_pass=k3y",
			[]string{"/data/x", "k3y"},
			"/data/x/app.db k3y", "/data/x/app.db xxxxx",
		},
		// ParseFields finds the database "Winter9" in this.
		{
			drivertype.MySQL, "mysql://alice:2024/Winter9#x@db.example/sales", nil,
			"mysql: unknown database 'Winter9'", "mysql: unknown database 'xxxxx'",
		},
		{drivertype.CSV, "/data/x/a.csv", []string{"/data/x"}, "/data/x/a.csv", "/data/x/a.csv"},
		{
			drivertype.CSV, "https://alice:hunter2@h.example/a.csv?token=tok12345", nil,
			"alice hunter2 tok12345 a.csv", "alice xxxxx xxxxx a.csv",
		},
		{
			drivertype.CSV, "https://h.example/a.csv?token=p%40tok!123", nil,
			"token=p%40tok!123", "token=xxxxx",
		},
		{drivertype.MySQL, "mysql://alice:sales@h/sales", nil, "sales mysql", "sales mysql"},
		{drivertype.MySQL, "mysql://alice:alice@h/d", nil, "alice", "alice"},
		{drivertype.MySQL, "mysql://alice:h1@h1/d", nil, "h1", "h1"},
		{drivertype.MySQL, "mysql://alice:mysql@h/d", nil, "mysql", "mysql"},
		{
			drivertype.MySQL, "mysql://alice:p1:q2@h/d",
			[]string{"mysql://alice:p1:q2@h/d"},
			"p1 q2", "xxxxx xxxxx",
		},
		// A login in a file path.
		{
			drivertype.CSV, "token:dapi12345678@h/sql/x", nil,
			"open /me/token:dapi12345678@h/sql/x", "open /me/token:xxxxx@h/sql/x",
		},
		{drivertype.CSV, "token:a1b2c3@h/u:d4e5f6@x", nil, "a1b2c3 d4e5f6", "xxxxx xxxxx"},
		{
			drivertype.DuckDB, "duckdb:///x/postgres:/u:hunter2pass@h/d", nil,
			"/x/postgres:/u:hunter2pass@h/d", "/x/postgres:/u:xxxxx@h/d",
		},
		{
			drivertype.DuckDB, "duckdb:///x/postgres:/u:a%2Fb1@h/d",
			[]string{"postgres://u:a%2Fb1@h/d"},
			"u:a%2Fb1@h", "u:xxxxx@h",
		},
		{
			drivertype.BigQuery, "bigquery://example.com:proj/ds1?credentials_file=/home/me@x/c.json",
			[]string{"bigquery://example.com:proj/ds1?credentials_file=/home/me@x/c.json"},
			"example.com:proj ds1 me", "example.com:proj ds1 me",
		},
		// It looks like a login, but Display shows it.
		{drivertype.SQLite, "sqlite3:exports/batch:2026@team.db", nil, "2026-12-28", "2026-12-28"},
		{drivertype.CSV, "https://h.example/photos/a:beta@v2/x.csv", nil, "beta", "beta"},
		{drivertype.CSV, "https://h.example/photos/a:béta@v2/x.csv", nil, "béta", "béta"},
		{drivertype.CSV, "https://h.example/photos/a:p%40b9@v2/x.csv", nil, "p%40b9", "p%40b9"},
		// Display shows the same text, but not as the password of a login.
		{drivertype.MySQL, "mysql://alice:pw9@h/d?x=a:pw9&y=pw9@b", nil, "pw9", "xxxxx"},
		// An "&" that isn't encoded ends the value, so the rest of it is a param of its own.
		{
			drivertype.Oracle, "oracle://alice@h:1521/svc?wallet password=hun1&ter2x", nil,
			"unknown URL option: ter2x hun1", "unknown URL option: xxxxx xxxxx",
		},
		{
			drivertype.DuckDB, "duckdb:///x/a.duckdb?motherduck_token=hun1&ter2x", nil,
			"hun1 ter2x", "xxxxx xxxxx",
		},
		{drivertype.CSV, "https://h.example/a.csv?hunter2", nil, "hunter2", "xxxxx"},
		{drivertype.CSV, "https://h.example/a.csv?1", nil, "1 row", "1 row"},
		// Decoded, all but the last of these are ordinary.
		{drivertype.CSV, "https://h.example/a.csv?%2E", nil, "dial tcp 127.0.0.1:1", "dial tcp 127.0.0.1:1"},
		{drivertype.CSV, "https://h.example/a.csv?%31", nil, "1 row", "1 row"},
		{drivertype.CSV, "https://h.example/a.csv?1+", nil, "1 row", "1 row"},
		{drivertype.CSV, "https://h.example/a.csv?o%66f", nil, "off", "off"},
		{drivertype.CSV, "https://h.example/a.csv?hunter%32", nil, "hunter%32 hunter2", "xxxxx xxxxx"},
		// The name of a param that sq knows, with no value.
		{
			drivertype.Cassandra, "cassandra://alice:pw9@h/ks?tls&T%4CS_ca&tlsx", nil,
			"param {tls}: pw9, T%4CS_ca TLS_ca tlsx", "param {tls}: xxxxx, T%4CS_ca TLS_ca xxxxx",
		},
		{drivertype.MSSQL, "sqlserver://h.example:1433?user+id", nil, "user id", "user id"},
		{drivertype.Rqlite, "rqlite://127.0.0.1:1?password=123", nil, "123", "xxxxx"},
		// The "?" is part of a file's name.
		{drivertype.CSV, "/data/what?me.csv", nil, "me.csv", "me.csv"},
		// A URL in a param.
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=http://bob:a1/p%41b9@proxy.example", nil,
			"a1/p%41b9 a1/pAb9 p%41b9", "xxxxx xxxxx xxxxx",
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=http://bob:s3cret1@proxy.example", nil,
			`"http://bob:s3cret1@proxy.example" s3cret1`, `"xxxxx" xxxxx`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?x=http%3A%2F%2Fbob:s3cret1%40proxy.example", nil,
			`"http://bob:s3cret1@proxy.example" s3cret1`, `"xxxxx" xxxxx`,
		},
		{
			drivertype.CSV, "https://h.example/a.csv?X-Amz-Date=20261228&X-Amz-Signature=abc123", nil,
			"20261228 abc123", "20261228 xxxxx",
		},
		{drivertype.CSV, "https://h.example/a.csv?%74oken=a+b9", nil, "a b9", "xxxxx"},
		{drivertype.CSV, "https://h.example/a.csv?token=p%40tok!1%zz", nil, "p@tok!1%zz", "xxxxx"},
		// The value of a param ends at the "#", or doesn't, depending on who reads it.
		{
			drivertype.CSV, "https://h.example/a.csv?token=tok12#x9", nil,
			"tok12 tok12#x9", "xxxxx xxxxx",
		},
		// net/url rejects these two.
		{
			drivertype.CSV, "ftp://alice:hunter2%zz@h.example/a.csv", nil,
			"open ftp://alice:hunter2%zz@h.example/a.csv", "open ftp://alice:xxxxx@h.example/a.csv",
		},
		{
			drivertype.SQLite, `sqlite3://C:\data\app.db?_auth_pass=k3y`, nil,
			`C:\data\app.db k3y`, `C:\data\app.db xxxxx`,
		},
		// There's no "@", so the password is in place of the port.
		{drivertype.MySQL, "mysql://alice:hunter2/sales", nil, "alice hunter2", "alice xxxxx"},
		{drivertype.MySQL, "mysql://alice:20%2F24/Win9@h/d", nil, "20%2F24", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:20?c9@h/d", nil, "c9", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:20/c9@h/d", nil, "20/c9", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:20/c9%40h/d", nil, "20/c9", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:20/c%219%40h/d", nil, "20/c%219", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:1/2?3#4@h/d", nil, "1 2 3 4", "xxxxx xxxxx xxxxx xxxxx"},
		{drivertype.MySQL, "mysql://alice:20/mysql@h/d", nil, "mysql", "mysql"},
		{drivertype.MySQL, "mysql://alice:20/x9@h/d?token=a+b9", nil, "a b9", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:20/é@h/d", nil, "é", "xxxxx"},
		{
			drivertype.MySQL, "mysql://alice:20/x9@[::1]:3306/d", nil,
			"[a] b arr[0] 2026-12-28T10:00:00.123", "[a] b arr[0] 2026-12-28T10:00:00.123",
		},
		{
			drivertype.MySQL, "mysql://alice:20/-:.@h/d", nil,
			"[a] b arr[0] 2026-12-28T10:00:00.123", "[a] b arr[0] 2026-12-28T10:00:00.123",
		},
		// Not ambiguous, so the password is masked even if it's only punctuation. The value of any
		// other placeholder isn't.
		{drivertype.MySQL, "mysql://alice:!!$$@h/d", nil, "!!$$", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:!!$$@h/d", []string{"!!$$"}, "!!$$", "xxxxx"},
		{pg, "postgres://alice:!!$$@h/d", []string{"!!$$"}, "!!$$", "xxxxx"},
		{drivertype.SQLite, "sqlite3:///x/mydb", []string{"."}, "dial tcp 127.0.0.1:1", "dial tcp 127.0.0.1:1"},
		// The names of params that sq knows aren't masked.
		{
			drivertype.Rqlite, "rqlite://127.0.0.1:1?timeout=Winter9x@h/d", nil,
			`invalid timeout value "Winter9x@h/d"`, `invalid timeout value "xxxxx@xxxxx/xxxxx"`,
		},
		{
			drivertype.MSSQL, "sqlserver://h.example:1433?database=sales&user id=me@corp.com", nil,
			`Login failed for user 'x', column "id" of database does not exist, me@corp.com sales`,
			`Login failed for user 'x', column "id" of database does not exist, xxxxx@xxxxx xxxxx`,
		},
		{
			drivertype.MSSQL, "sqlserver://h.example:1433?User%20ID=me@x9&app+name=y9", nil,
			"User%20ID app+name me x9 y9", "User%20ID app+name xxxxx xxxxx xxxxx",
		},
		{
			drivertype.MSSQL, "sqlserver://h.example:1433?user id=me@corp.com",
			[]string{"sqlserver://h.example:1433?user id=me@corp.com"},
			"user id me", "user id xxxxx",
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=http://bob:a1?uid=x9@proxy", nil,
			"uid a1 x9", "uid xxxxx xxxxx",
		},
		{
			drivertype.MSSQL, "sqlserver://h.example:1433?USER=a1&userid=b2&uid=c3&username=d4" +
				"&password=e5&pwd=f6&server=g7&fedauth=h8@h", nil,
			"USER userid uid username password pwd server fedauth",
			"USER userid uid username password pwd server fedauth",
		},
		{
			drivertype.ClickHouse, "http://ch.example:8123/default?username=alice&password=p%40ss2024", nil,
			"Missing columns: 'username', p@ss2024", "Missing columns: 'username', xxxxx",
		},
		// A name that sq doesn't know can be part of the password. So can one that isn't
		// between a "?" or "&" and a "=".
		{drivertype.MySQL, "mysql://alice:pa?ss=word@h/d", nil, "ss word", "xxxxx xxxxx"},
		{drivertype.MySQL, "mysql://alice:pa?uid@h/d", nil, "uid", "xxxxx"},
		{drivertype.MySQL, "mysql://alice:pa/uid=word@h/d", nil, "uid", "xxxxx"},
		// For each driver, sq knows the names of its own params only.
		{drivertype.MySQL, "mysql://alice:20/x#host=abc@h/d", nil, "host abc", "xxxxx xxxxx"},
		{drivertype.MySQL, "mysql://alice:20/x?sslmode=abc@h/d", nil, "sslmode", "xxxxx"},
		{pg, "postgres://alice:2024/x?uid=word@h/d", nil, "uid", "xxxxx"},
		{pg, "postgres://alice@h/d?x=http://u:2024?uid%3Dword@h", nil, "uid", "xxxxx"},
		// The login in the header of an HTTP request: "alice:p@?" and "alice:hunter2".
		{
			drivertype.Rqlite, "rqlite://alice:p%40%3F@h", nil,
			"Authorization: Basic YWxpY2U6cEA/", "Authorization: Basic xxxxx",
		},
		{
			drivertype.CSV, "https://alice:hunter2@h.example/a.csv", nil,
			"Authorization: Basic YWxpY2U6aHVudGVyMg==", "Authorization: Basic xxxxx",
		},
		// "alice:", which has no password. For a file, the username can be a token.
		{drivertype.Rqlite, "rqlite://alice@h", nil, "Basic YWxpY2U6", "Basic YWxpY2U6"},
		{drivertype.ClickHouse, "http://alice@h:8123/d", nil, "Basic YWxpY2U6", "Basic YWxpY2U6"},
		{drivertype.CSV, "https://alice@h.example/a.csv", nil, "Basic YWxpY2U6", "Basic xxxxx"},
		{drivertype.None, "HTTPS://alice@h.example/a.csv", nil, "Basic YWxpY2U6", "Basic xxxxx"},
		// ":", because there's no login.
		{drivertype.CSV, "https://h.example/a.csv", nil, "Basic Og==", "Basic Og=="},
		{drivertype.ClickHouse, "http://h:8123/d", nil, "Basic Og==", "Basic Og=="},
		// The login of a proxy: "bob:p@ss1", and "bob:" with no password.
		{
			drivertype.ClickHouse, "http://h:8123/d?http_proxy=http%3A%2F%2Fbob%3Ap%2540ss1%40proxy", nil,
			"Proxy-Authorization: Basic Ym9iOnBAc3Mx", "Proxy-Authorization: Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://h:8123/d?http_proxy=http://bob:p%2540ss1@proxy:3128/x@y", nil,
			"Proxy-Authorization: Basic Ym9iOnBAc3Mx", "Proxy-Authorization: Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://h:8123/d?http_proxy=http://bob@proxy", nil,
			"Proxy-Authorization: Basic Ym9iOg==", "Proxy-Authorization: Basic xxxxx",
		},
		// ClickHouse's params take precedence over the login before the "@", each on its own:
		// "carol:p@ss2", "alice:p@ss2" and "carol:pw1".
		{
			drivertype.ClickHouse, "http://alice:pw1@h:8123/d?username=carol&password=p%40ss2", nil,
			"Basic Y2Fyb2w6cEBzczI=", "Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://alice:pw1@h:8123/d?password=p%40ss2", nil,
			"Basic YWxpY2U6cEBzczI=", "Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://alice:pw1@h:8123/d?username=carol", nil,
			"Basic Y2Fyb2w6cHcx", "Basic xxxxx",
		},
		// "default:p@ss2". If there's no username, ClickHouse's library sends "default".
		{
			drivertype.ClickHouse, "http://h:8123/d?password=p%40ss2", nil,
			"Basic ZGVmYXVsdDpwQHNzMg==", "Basic xxxxx",
		},
		// An empty param replaces the login before the "@" too: "default:pw1" and "alice:".
		{
			drivertype.ClickHouse, "http://alice:pw1@h:8123/d?username=", nil,
			"Basic ZGVmYXVsdDpwdzE=", "Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://alice:pw1@h:8123/d?password=", nil,
			"Basic YWxpY2U6cHcx Basic YWxpY2U6", "Basic YWxpY2U6cHcx Basic YWxpY2U6",
		},
		// If a param is repeated, the library reads the first: "carol:pw2" and "bob:pw1".
		{
			drivertype.ClickHouse, "http://h:8123/d?username=carol&username=dave&password=pw2&password=pw3", nil,
			"Basic Y2Fyb2w6cHcy", "Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://h:8123/d?http_proxy=http://bob:pw1@p1&http_proxy=http://bob:pw2@p2", nil,
			"Basic Ym9iOnB3MQ==", "Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://h:8123/d?http_proxy=&http_proxy=http://bob:pw1@p1", nil,
			"Basic Ym9iOnB3MQ==", "Basic Ym9iOnB3MQ==",
		},
		// DuckDB's proxy logins: "bob:p@ss1", "bob:pw2", and "bob:" with no password.
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?HTTP_PROXY_USERNAME=bob&http_proxy_password=p%40ss1", nil,
			"Proxy-Authorization: Basic Ym9iOnBAc3Mx", "Proxy-Authorization: Basic xxxxx",
		},
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?azure_proxy_user_name=bob&azure_proxy_password=pw2", nil,
			"Proxy-Authorization: Basic Ym9iOnB3Mg==", "Proxy-Authorization: Basic xxxxx",
		},
		{
			drivertype.DuckDB, "duckdb:///x.duckdb?http_proxy_username=bob", nil,
			"Proxy-Authorization: Basic Ym9iOg==", "Proxy-Authorization: Basic Ym9iOg==",
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.loc), func(t *testing.T) {
			s := &secret.Scrubber{}
			location.ParseLiteral(tc.typ, tc.loc).RegisterSecrets(s, tc.refs)
			require.Equal(t, tc.want, s.Scrub(tc.in))
		})
	}
}

// FuzzRegisterSecrets checks that if pgx accepts a location, no part of its password is
// in text that quotes what pgx read, unless Display shows it too.
func FuzzRegisterSecrets(f *testing.F) {
	templates := []string{
		"postgres://alice:PW@db.example/sakila",
		"postgres://PW@db.example/sakila",
		"postgres://db.example?user=alice&password=PW",
		"postgres://db.example:5432?user=alice&password=PW",
		"postgres://alice@db.example/sakila?PW",
		"postgres://alice@db.example/sakila?statement_timeout=postgres://u:PW@h/d",
		"postgres://alice@db.example/sakila?options=-c%20app.token%3DPW",
		"postgres://alice@db.example/sakila?options=-c%20app.token%3Dx%5C%20PW",
		"host=db.example user=alice password=PW dbname=sakila",
		"host=db.example user=alice password='PW' dbname=sakila",
		"host=db.example;user=alice;password=PW;dbname=sakila",
		"postgres://alice/PW@db.example/sakila",
	}
	for i := range templates {
		for _, pw := range []string{
			"hunter2", "hun1/ter2", "hun1@ter2", "hun1?x=ter2", "hun1#ter2", "hun1%40ter2", `hun1\ter2`,
			"0\n00A0", "\u200a00A0", "0xxx", "A000:000",
		} {
			f.Add(uint8(i), pw)
		}
	}
	loccorpus.Setup(f)

	f.Fuzz(func(t *testing.T, i uint8, pw string) {
		if len(pw) > 100 {
			return
		}
		text := strings.ReplaceAll(templates[int(i)%len(templates)], "PW", pw)
		cfg, err := pgconn.ParseConfig(text)
		if err != nil {
			return
		}

		loc := location.ParseLiteral(drivertype.Pg, text)
		s := &secret.Scrubber{}
		loc.RegisterSecrets(s, nil)
		got, shown := s.Scrub(quotePostgresConfig(cfg, text)), loc.Display()

		words := strings.FieldsFunc(pw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		for _, word := range words {
			if len(word) < 4 || !strings.ContainsFunc(word, unicode.IsLetter) ||
				!strings.ContainsFunc(word, unicode.IsDigit) || strings.Contains(shown, word) {
				continue
			}
			// Without the masks, whose "x" can be next to the start of the word.
			require.False(t, secret.HasWord(strings.ReplaceAll(got, "xxxxx", " "), word),
				"%q is in %q, from %q, shown as %q", word, got, text, shown)
		}
	})
}

// quotePostgresConfig returns text that quotes loc, and each part of it that pgx read, in
// the ways that an error can.
func quotePostgresConfig(cfg *pgconn.Config, loc string) string {
	values := []string{loc, cfg.Password, cfg.User, cfg.Host, cfg.Database}
	for _, fallback := range cfg.Fallbacks {
		values = append(values, fallback.Host)
	}
	for name, value := range cfg.RuntimeParams {
		values = append(values, name, value)
	}

	var sb strings.Builder
	for _, v := range values {
		fmt.Fprintf(&sb, "a %s b, %q, `%s`, (%s), %s.\n", v, v, v, url.QueryEscape(v), url.PathEscape(v))
	}
	return sb.String()
}

func TestLoc_HasSecret(t *testing.T) {
	testCases := []struct {
		typ  drivertype.Type
		text string
		want bool
	}{
		{drivertype.Pg, "postgres://alice:hunter2@h/d", true},
		{drivertype.Pg, "postgres://alice@h/d?password=hunter2", true},
		{drivertype.Pg, "host=h user=alice password=hunter2", true},
		{drivertype.Pg, "postgres://alice@h/d?sslmode=require", false},
		{drivertype.None, "postgres://alice@h/d?password=hunter2", true},
		{drivertype.MSSQL, "server=h;user id=alice;password=hunter2", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?s3_secret_access_key=hunter2", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?access_mode=read_only", false},
		{drivertype.CSV, "https://h/x.csv?token=hunter2", true},
		{drivertype.CSV, "https://h/x.csv?page=2", false},
		{drivertype.CSV, "/data/x.csv", false},
		{drivertype.None, "", false},

		// Display masks part of this, but it's the path of a file.
		{drivertype.CSV, "/data/10:30@home.csv", false},
		{drivertype.SQLite, "sqlite3:///data/10:30@home.db", false},
		{drivertype.SQLite, "/data/x.db?_auth_pass=hunter2", true},
		// Display escapes the space.
		{drivertype.CSV, "https://h/my data.csv", false},
		// The username of an HTTP URL can be a token.
		{drivertype.CSV, "https://hunter2@h/x.csv", true},
		{drivertype.Pg, "postgres://alice:@h/d", false},

		// A placeholder isn't a secret, but the rest of the location can have one.
		{drivertype.Pg, "${keyring:x}", false},
		{drivertype.Pg, "postgres://alice:${env:PW}@h/d", false},
		{drivertype.Pg, "postgres://alice:${env:A}${env:B}@h/d", false},
		{drivertype.Pg, "postgres://alice:hunter${env:PW}@h/d", true},
		{drivertype.Pg, "postgres://${env:ORG}_admin@h:${env:PORT}/d", false},
		{drivertype.Pg, "host=h password=${env:PW}", false},
		{drivertype.MySQL, "mysql://alice:${env:PW}@h/d", false},
		{drivertype.MySQL, "mysql://alice:${env:A}${env:B}@h:${env:PORT}/d", false},
		{drivertype.MySQL, "mysql://alice:hunter${env:PW}@h/d", true},
		{drivertype.MySQL, "mysql://alice:${env:PW}@h/d?token=hunter2", true},
		{drivertype.MSSQL, "server=h;user id=alice;password=${env:PW}", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?s3_secret_access_key=${env:KEY}", false},
		{drivertype.CSV, "https://${env:TOKEN}@h/x.csv", false},
		{drivertype.CSV, "https://h/x.csv?token=${env:TOKEN}", false},
		{drivertype.Pg, "postgres://alice@${env:H}/d", false},
		{drivertype.Pg, "postgres://alice:hunter2@${env:H}/d", true},
		{drivertype.MySQL, "mysql://alice:hunter2@${env:H}/d", true},

		// For Postgres, Display masks all that follows a placeholder at the start.
		{drivertype.Pg, "${env:BASE}/d", false},
		{drivertype.Pg, "${env:BASE}/d?sslmode=require", false},
		{drivertype.Pg, "${env:LOGIN}@h/d", false},
		{drivertype.Pg, "${env:BASE}?user=alice&password=hunter2", true},
		{drivertype.Pg, "${env:USER}:hunter2@h/d", true},
		{drivertype.Pg, "${env:BASE} password=hunter2", true},
		{drivertype.Pg, "${env:SCHEME}://alice:hunter2@h/d", true},
		{drivertype.Pg, "${env:BASE} user=alice", false},
		{drivertype.Pg, "${env:BASE}user=alice", true},
		{drivertype.Pg, "${env:BASE}&sslmode=require", false},
		{drivertype.Pg, "${env:BASE}&password=hunter2", true},

		// An empty password isn't a secret.
		{drivertype.MySQL, "mysql://root:@h/d", false},
		{drivertype.MySQL, "mysql://root:@${env:H}/d", false},
		{drivertype.MySQL, "mysql://root:@h/d?token=hunter2", true},
		{drivertype.MySQL, "mysql://alice:hunter2:@h/d", true},
		{drivertype.MySQL, "mysql://root:@h/d?x=a@b", false},
		// The password starts with "@", or is only that.
		{drivertype.MySQL, "mysql://alice:@hunter2@h/d", true},
		{drivertype.MSSQL, "sqlserver://alice:@hunter2@h?database=d", true},
		{drivertype.MySQL, "mysql://alice:@@h/d", true},
		{drivertype.MSSQL, "server=h;user id=alice;password=;database=d", false},
		{drivertype.CSV, "https://hunter2:@h/x.csv", true},

		// If the password is a placeholder, the username isn't a token.
		{drivertype.CSV, "https://alice:${env:PW}@h/x.csv", false},
		{drivertype.CSV, "https://${env:USER}:${env:PW}@h/x.csv", false},
		{drivertype.CSV, "https://alice:hunter2:${env:PW}@h/x.csv", true},
		{drivertype.CSV, "https://alice:${env:PW}@h/x.csv?token=hunter2", true},

		// The rest of the password follows the placeholder.
		{drivertype.MySQL, "mysql://alice:${env:A}@hunter2@h/d", true},
		{drivertype.MySQL, "alice:${env:PW}@tcp(h:3306)/d", false},
		{drivertype.MSSQL, "sqlserver://alice:${env:PW}@h?app name=a@b", false},

		// A placeholder in quotes.
		{drivertype.Pg, "host=h password='${env:PW}'", false},
		{drivertype.MSSQL, "server=h;password={${env:PW}};database=d", false},
		{drivertype.MSSQL, `server=h;password="${env:PW}";database=d`, false},
		{drivertype.MSSQL, "server=h;password={${env:PW}hunter2};database=d", true},

		// The secret has the text that masks a secret.
		{drivertype.CSV, "https://h/x.csv?token=xxxxx", true},
		{drivertype.CSV, "https://h/x.csv?token=xxxxxhunter2", true},
		{drivertype.MySQL, "mysql://alice:xxxxx@h/d", true},
		{drivertype.MySQL, "mysql://xxxxx@h/d", false},

		// Only the path of a file can have a login in it. A server's keyword string can start
		// with "/", because "sq add" takes it for a path.
		{drivertype.CSV, "./data:10@home.csv", false},
		{drivertype.CSV, "/data/what?token=summary.csv", false},
		{drivertype.None, "/data/10:30@home.csv", false},
		{drivertype.None, "sqlite3:x:1@home.db", false},
		{drivertype.XLSX, `C:\data\10:30@home.xlsx`, false},
		{drivertype.DuckDB, "./x.duckdb?s3_secret_access_key=hunter2", true},
		{drivertype.SQLite, "x:1@home.db", false},
		{drivertype.MSSQL, "/home/alice/server=h;user id=alice;password=hunter2", true},
		{drivertype.None, "./x.duckdb?s3_secret_access_key=hunter2", true},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.typ, tc.text), func(t *testing.T) {
			require.Equal(t, tc.want, location.Parse(tc.typ, tc.text).HasSecret())
		})
	}
}

// TestLoc_HasSecret_Resolved verifies that text shaped like a placeholder is a secret if the
// location is resolved.
func TestLoc_HasSecret_Resolved(t *testing.T) {
	const text = "mysql://alice:${env:PW}@h/d"
	require.False(t, location.Parse(drivertype.MySQL, text).HasSecret())
	require.True(t, location.ParseLiteral(drivertype.MySQL, text).HasSecret())
	require.False(t, location.ParseLiteral(drivertype.MySQL, "mysql://alice@h/d").HasSecret())
}

// TestLoc_HasSecret_Corpus verifies that there's a secret only if Display masks something, and
// that there is one if it does, for a location that has no placeholder.
func TestLoc_HasSecret_Corpus(t *testing.T) {
	for _, tc := range loccorpus.Cases() {
		// Display shows this as it is if it isn't a secret.
		tc.Location = strings.ReplaceAll(tc.Location, "xxxxx", "yyyyy")
		loc := location.Parse(tc.Type, tc.Location)
		masked := strings.Contains(loc.Display(), "xxxxx")
		if loc.HasSecret() {
			require.True(t, masked, "%s: %s", tc.Name, tc.Location)
		} else if tc.Core && !strings.Contains(tc.Location, "${") {
			require.False(t, masked, "%s: %s", tc.Name, tc.Location)
		}
	}
}
