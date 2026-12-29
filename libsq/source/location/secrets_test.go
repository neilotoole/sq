package location_test

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"
	"unicode"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/sijms/go-ora/v2/configurations"
	"github.com/stretchr/testify/require"
	"github.com/xo/dburl"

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
			// A list of hosts, from a placeholder.
			pg, "postgres://db1.example:5432,db2.example:5433/sakila",
			[]string{"postgres://db1.example:5432,db2.example:5433/sakila"},
			"dial db2.example:5433 and db1.example port 5432", "dial db2.example:5433 and db1.example port 5432",
		},
		{
			pg, "postgres://h/d?x=postgres://db1.example:5432,db2.example:5433,[::1]:5434/sakila", nil,
			"dial db2.example:5433, [::1]:5434 and db1.example port 5432",
			"dial db2.example:5433, [::1]:5434 and db1.example port 5432",
		},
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
			"/x/postgres:/u:hunter2pass@h.example/d", "/xxxxx@xxxxx/xxxxx",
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
			"alice hunter2 tok12345 a.csv", "xxxxx xxxxx xxxxx a.csv",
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
			"/x/postgres:/u:hunter2pass@h/d", "/xxxxx@xxxxx/xxxxx",
		},
		{
			drivertype.DuckDB, "duckdb:///x/postgres:/u:a%2Fb1@h/d",
			[]string{"postgres://u:a%2Fb1@h/d"},
			"u:a%2Fb1@h", "xxxxx@xxxxx",
		},
		{
			drivertype.BigQuery, "bigquery://example.com:proj/ds1?credentials_file=/home/me@x/c.json",
			[]string{"bigquery://example.com:proj/ds1?credentials_file=/home/me@x/c.json"},
			"example.com:proj ds1 me", "example.com:proj ds1 me",
		},
		{
			drivertype.BigQuery, "bigquery://p/d?token=hunter2&x9zz", nil,
			"p d hunter2 x9zz token", "p d xxxxx xxxxx token",
		},
		// An ambiguous location: the first word after the scheme isn't masked.
		{
			drivertype.BigQuery, "bigquery://alice:hunter2/sakila", nil,
			"alice hunter2 sakila bigquery", "alice xxxxx xxxxx bigquery",
		},
		{
			drivertype.BigQuery, "bigquery://user.name:hunter2/d?x@h9", nil,
			"user.name hunter2 h9", "user.name xxxxx xxxxx",
		},
		{
			drivertype.BigQuery, "bigquery://p/d?credentials_file=/keys/env=prod/k.json", nil,
			"open /keys/env=prod/k.json: env prod", "open /keys/env=prod/k.json: env prod",
		},
		{
			drivertype.BigQuery,
			`bigquery://p/d?credentials_file={"client_id":"x1","client_secret":"hunter2"}`, nil,
			"open: hunter2 x1", "open: xxxxx xxxxx",
		},
		{
			drivertype.BigQuery,
			"bigquery://p/d?credentials_file=%7B%22client_secret%22%3A%22hunter2%22%7D", nil,
			"open: hunter2", "open: xxxxx",
		},
		// Display masks what looks like a login in the path of a file.
		{drivertype.SQLite, "sqlite3:exports/batch:2026@team.db", nil, "2026-12-28", "xxxxx-12-28"},
		// It looks like a login, but Display shows it.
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
		{
			drivertype.CSV, "https://h.example/a.csv?format=csv&year=2024&sig=x9&q=longervalue", nil,
			"csv 2024 x9 longervalue", "csv 2024 xxxxx xxxxx",
		},
		{drivertype.CSV, "https://h.example/a.csv?page=", nil, "page", "page"},
		{drivertype.CSV, "https://h.example/a.csv?c2VjcmV0==", nil, "c2VjcmV0==", "xxxxx"},
		{drivertype.CSV, "https://h.example/a.csv#fr4gment", nil, "fr4gment", "xxxxx"},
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
		{drivertype.Rqlite, "rqlite://h?Auth%5FToken=on&foo=123", nil, "on 123", "xxxxx 123"},
		{drivertype.ClickHouse, "http://h:1/d?sig=123&foo=456", nil, "123 456", "xxxxx 456"},
		{drivertype.MSSQL, "server=h;app_token=123;foo=456", nil, "123 456", "xxxxx 456"},
		{drivertype.Databricks, "databricks://token:pw@h:443/sql?accessToken=123", nil, "123", "xxxxx"},
		// With no password, the user is probably the token.
		{drivertype.Databricks, "databricks://dapi1@h:443/sql", nil, "dapi1 h", "xxxxx h"},
		{drivertype.Databricks, "databricks://dapi%2D1:@h:443/sql", nil, "dapi%2D1 dapi-1 h", "xxxxx xxxxx h"},
		{drivertype.Databricks, "databricks://alice:pw9@h:443/sql", nil, "alice pw9", "alice xxxxx"},
		{drivertype.Databricks, "databricks://token@h:443/sql", nil, "token h", "token h"},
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
			"20261228 abc123", "xxxxx xxxxx",
		},
		{drivertype.CSV, "https://h.example/a.csv?%74oken=a+b9", nil, "a b9", "xxxxx"},
		{drivertype.CSV, "https://h.example/a.csv?token=p%40tok!1%zz", nil, "p@tok!1%zz", "xxxxx@xxxxx"},
		// The value of a param ends at the "#", or doesn't, depending on who reads it.
		{
			drivertype.CSV, "https://h.example/a.csv?token=tok12#x9", nil,
			"tok12 tok12#x9", "xxxxx xxxxx#xxxxx",
		},
		// net/url rejects these two.
		{
			drivertype.CSV, "ftp://alice:hunter2%zz@h.example/a.csv", nil,
			"open ftp://alice:hunter2%zz@h.example/a.csv", "open ftp://alice:xxxxx@xxxxx/xxxxx",
		},
		// It isn't an HTTP URL, so sq can't tell where the password ends.
		{
			drivertype.CSV, "sftp://u:hun/ter2@h/a.csv", nil,
			"open sftp:/u:hun/ter2@h: no hun or ter2", "open sftp:/u:xxxxx@xxxxx: no xxxxx or xxxxx",
		},
		// DuckDB's error has the decoded value.
		{
			drivertype.DuckDB,
			"duckdb:///tmp/x.duckdb?allowed_directories=%5B'https%3A%2F%2Fu%3Ahunter2%40b.example%2Fy'%5D", nil,
			"config: allowed_directories=['https://u:hunter2@b.example/y']: hunter2",
			"config: allowed_directories=xxxxx: xxxxx",
		},
		{
			drivertype.DuckDB, "duckdb:///x/a.duckdb?threads=4&temp_directory=/t/hunter2&foo=true", nil,
			"/x/a.duckdb a 4 /t/hunter2 true", "/x/a.duckdb a 4 /t/hunter2 true",
		},
		{
			drivertype.SQLite, "sqlite3:x.db?_auth_pass=p%40ss1&foo=hunter33#hunter4", nil,
			"x.db p@ss1 p%40ss1 hunter33 hunter4", "x.db xxxxx xxxxx xxxxx xxxxx",
		},
		// The value of a param that sq doesn't know can be an ordinary word, unless it's long.
		{
			drivertype.DuckDB, "duckdb:///x/a.duckdb?schema=main&allowed_paths=/tmp/abc", nil,
			"table main.t in /tmp/abc", "table main.t in xxxxx",
		},
		{
			drivertype.SQLite, "sqlite3:x.db?key=k3y&_key=word&k4y&foo=u:h2@h", nil,
			"k3y word k4y h2 u:h2@h", "xxxxx word xxxxx xxxxx xxxxx",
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
		// go-sql-driver reads params in the path, and decodes them again.
		{
			drivertype.MySQL, "mysql://alice@h/sales%3Fapp_token%3Dt0ken", nil,
			"alice sales?app_token=t0ken t0ken", "alice xxxxx?xxxxx xxxxx",
		},
		{
			drivertype.MySQL, "mysql://alice@h/sales%3Fapp_token%3Dt0k%2565n%2Bx9", nil,
			"alice t0ken x9", "alice xxxxx xxxxx",
		},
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
			drivertype.MySQL, "mysql://alice:hun[ter]2xyz", nil,
			`parse "mysql://alice:hun[ter]2xyz": invalid port "2xyz" after host`,
			`parse "mysql://alice:xxxxx": invalid port "xxxxx" after host`,
		},
		{
			drivertype.MySQL, "mysql://alice:pw@[hunter2]/d", nil,
			`parse "mysql://alice:pw@[hunter2]/d": ParseAddr("hunter2"): unable to parse IP`,
			`parse "mysql://alice:xxxxx@xxxxx/xxxxx": ParseAddr("xxxxx"): unable to parse IP`,
		},
		// go-mssqldb changes the value of "encrypt" to lower case.
		{
			drivertype.MSSQL, "sqlserver://alice@h?database=sakila&encrypt=true password=Hunter2x", nil,
			"invalid encrypt 'true password=hunter2x'", "invalid encrypt 'xxxxx'",
		},
		{
			drivertype.MSSQL, "sqlserver://alice:1?encrypt=Hunter2x@db1", nil,
			"invalid encrypt 'hunter2x@db1'", "invalid encrypt 'xxxxx@xxxxx'",
		},
		{
			// An error can still name the user.
			drivertype.MSSQL, "sqlserver://hunter2:Hunter2@h", nil,
			"login failed for user 'hunter2': Hunter2", "login failed for user 'hunter2': xxxxx",
		},
		// A proxy with no scheme.
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=//bob:hunter2", nil,
			`parse "//bob:hunter2": invalid port ":hunter2" after host`,
			`parse "xxxxx": invalid port ":xxxxx" after host`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=//bob:hunter2/x", nil,
			`invalid port ":hunter2" after host`, `invalid port ":xxxxx" after host`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=//bob:,hunter2", nil,
			`invalid port ":,hunter2" after host`, `invalid port ":xxxxx" after host`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=//bob:12,hunter2", nil,
			`invalid port ":12,hunter2" after host`, `invalid port ":xxxxx" after host`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=//proxy:3128", nil,
			"dial tcp proxy:3128", "dial tcp proxy:3128",
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?foo=bob:hunter2@p/?u=http://x", nil,
			"bob hunter2 p", "bob xxxxx p",
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?foo=proxy:3128", nil,
			"dial tcp proxy:3128 port 3128", "dial tcp xxxxx port 3128",
		},
		{
			// The proxy has no host.
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=http://bob:hunter2", nil,
			`parse "http://bob:hunter2": invalid port ":hunter2" after host`,
			`parse "xxxxx": invalid port ":xxxxx" after host`,
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=http://proxy:3128", nil,
			"dial tcp proxy:3128", "dial tcp proxy:3128",
		},
		{
			drivertype.Pg, "postgres://h1:5432,h2:5433/d",
			[]string{"postgres://h1:5432,h2:5433/d"},
			"dial tcp h2:5433", "dial tcp h2:5433",
		},
		{
			drivertype.ClickHouse, "clickhouse://alice@h:9000/d?http_proxy=http://bob:a1?secure=x9@proxy", nil,
			"secure a1 x9", "secure xxxxx xxxxx",
		},
		{
			drivertype.MSSQL, "sqlserver://h.example:1433?USER=a1&userid=b2&uid=c3&username=d4" +
				"&password=e5&pwd=f6&server=g7&fedauth=h8@h", nil,
			"USER userid uid username password pwd server fedauth", // Two aren't SQL Server's.
			"USER xxxxx uid xxxxx password pwd server fedauth",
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
		// The URLs of SQL Server, MySQL, ClickHouse and Oracle. If one is ambiguous, an error can
		// still have the first word after the "://".
		{
			drivertype.MSSQL, "sqlserver://db1:1433?user id=me@corp", nil,
			`dial tcp: lookup db1: no such host; user id "me@corp"`,
			`dial tcp: lookup db1: no such host; user id "xxxxx@xxxxx"`,
		},
		{drivertype.MySQL, "mysql://alice/hunter2@h/d", nil, "alice hunter2 h d", "alice xxxxx xxxxx xxxxx"},
		{drivertype.MySQL, "mysql://:hunter2/d", nil, "hunter2 d", "xxxxx xxxxx"},
		{
			drivertype.MSSQL, "sqlserver://alice%3Ahunter2@h", nil,
			"'alice:hunter2' alice%3Ahunter2 alice", "'alice:xxxxx' alice%xxxxx alice",
		},
		{drivertype.MySQL, "mysql://a1%3Ab2:c3@h/d", nil, "a1 b2 c3 b2:c3", "a1 xxxxx xxxxx xxxxx"},
		// The path is the instance.
		{
			drivertype.MSSQL, "sqlserver://alice:/bunter2@h", nil,
			"no instance matching 'BUNTER2@H' returned from host 'alice'",
			"no instance matching 'xxxxx@xxxxx' returned from host 'alice'",
		},
		{drivertype.MSSQL, "sqlserver://alice:/a%2fbunter2@h", nil, "'A/BUNTER2@H'", "'xxxxx/xxxxx@xxxxx'"},
		{drivertype.MySQL, "mysql://alice:/bunter2@h", nil, "bunter2 BUNTER2", "xxxxx BUNTER2"},
		{
			drivertype.Oracle, "oracle://alice:12?hunter2@127.0.0.1:1/db", nil,
			"unknown URL option: hunter2@127.0.0.1:1/db", "unknown URL option: xxxxx",
		},
		// With no "://", the first word isn't left out.
		{
			drivertype.ClickHouse, "clickhouse:/alice:hunter2@localhost:1/db", nil,
			"clickhouse Database `alice:hunter2@localhost:1/db` does not exist",
			"clickhouse Database `xxxxx@xxxxx/xxxxx` does not exist",
		},
		{
			drivertype.MySQL, "alice:hun/ter2@tcp(db1:3306)/sakila", nil,
			"alice hun ter2 hun/ter2 sakila", "xxxxx xxxxx xxxxx xxxxx/xxxxx xxxxx",
		},
		{
			drivertype.MySQL, "hunter2://alice@h/d", nil,
			"unknown scheme hunter2", "unknown scheme xxxxx",
		},
		{drivertype.ClickHouse, "//alice:hunter2/d", nil, "alice hunter2", "alice xxxxx"},
		{drivertype.Oracle, "//alice:12?hunter2@h:1/d", nil, "alice hunter2", "alice xxxxx"},
		{drivertype.ClickHouse, "//alice:p%40ss1@h:1/d?x=y9", nil, "alice p@ss1 p%40ss1 y9 d", "alice xxxxx xxxxx xxxxx d"},
		// SQL Server's keyword strings. The value of a field can be in quotes or braces.
		{
			drivertype.MSSQL, `server=db1;user id=alice;password="hun;ter2";database=d1`, nil,
			"Login failed for user 'alice': hun;ter2", "Login failed for user 'alice': xxxxx",
		},
		{
			drivertype.MSSQL, `server=db1;password="hun""ter2"`, nil,
			`password="hun""ter2", hun"ter2`, `password="xxxxx", xxxxx`,
		},
		{
			drivertype.MSSQL, "odbc:server=db1;user id=alice;password={hun;t}}er2};database=d1", nil,
			"hun;t}er2 hun;t}}er2 alice db1 d1 server odbc", "xxxxx xxxxx alice db1 d1 server odbc",
		},
		{
			drivertype.MSSQL, "server=db1;PWD=hun1;ter2;change password=hun3;foo=hun4;=hun5;wallet;log;x=on", nil,
			"hun1 ter2 hun3 hun4 hun5 wallet log on", "xxxxx xxxxx xxxxx xxxxx xxxxx xxxxx log on",
		},
		{drivertype.MSSQL, "server=db1;password=12", nil, "12", "xxxxx"},
		// An error can name the user, database, host and instance.
		{
			drivertype.MSSQL, `Data Source=tcp:db1\inst1,1433;Initial Catalog=d1;UID=a1;password=db1`,
			[]string{"db1", "inst1", "d1", "a1"},
			"db1 inst1 d1 a1", "db1 inst1 d1 a1",
		},
		{drivertype.MSSQL, `server=tcp:db1\inst1,1433;password=inst1`, nil, "inst1", "inst1"},
		{
			drivertype.MSSQL,
			"Data Source=db1;Initial Catalog=d1;User ID=alice;Password=hun1;Multiple Active Result Sets=True;Command Timeout=30",
			nil,
			`Cannot open database "d1" requested by the login 'alice' on db1: hun1`,
			`Cannot open database "d1" requested by the login 'alice' on db1: xxxxx`,
		},
		{drivertype.MSSQL, "server=db1;user id=a1;password=a1", nil, "a1", "a1"},
		// The port is masked, so the rest of the field is too. For ODBC, the library reads all of it as
		// the host and instance, and changes the instance to upper case.
		{
			drivertype.MSSQL, "server=db1,hunter2;database=d1", nil,
			"invalid tcp port 'hunter2': d1", "invalid tcp port 'xxxxx': d1",
		},
		{
			drivertype.MSSQL, `odbc:server=db1\inst1,hunter2`, nil,
			`no instance matching 'INST1,HUNTER2' returned from host 'db1'`,
			`no instance matching 'xxxxx' returned from host 'xxxxx'`,
		},
		// go-mssqldb changes the value of "encrypt" to lower case.
		{
			drivertype.MSSQL, "server=db1;encrypt=true password=Hunter2x", nil,
			"invalid encrypt 'true password=hunter2x'", "invalid encrypt 'xxxxx'",
		},
		{
			drivertype.MSSQL, "server=db1;encrypt=http://Hunter2x", nil,
			"invalid encrypt 'http://hunter2x'", "invalid encrypt 'xxxxx'",
		},
		// Ambiguous, so each word is masked, other than the names of params that sq knows.
		{
			drivertype.MSSQL, "server=db1;user id=alice;pass word=hun1;app name=sq1", nil,
			"db1 alice pass word hun1 sq1 server user id app name",
			"xxxxx xxxxx xxxxx xxxxx xxxxx xxxxx server user id app name",
		},
		{
			drivertype.MSSQL, `server=alice:hun1\ter2@db1;password=12`, nil,
			"no instance matching 'TER2@DB1' returned from host 'alice:hun1' 12",
			"no instance matching 'xxxxx' returned from host 'xxxxx' xxxxx",
		},
		// A short number can be the host, instance or port that go-mssqldb takes from a login.
		{
			drivertype.MSSQL, "server=alice:hun,42@db1", nil,
			`invalid tcp port '42@db1': strconv.ParseUint: parsing "42@db1": invalid syntax`,
			`invalid tcp port 'xxxxx': strconv.ParseUint: parsing "xxxxx": invalid syntax`,
		},
		{
			drivertype.MSSQL, `server=alice:x\12@db1`, nil,
			"no instance matching '12@DB1' returned from host 'alice:x'",
			"no instance matching 'xxxxx' returned from host 'xxxxx'",
		},
		{
			drivertype.MSSQL, `odbc:server=tcp:alice:12,13\14,15@db1`, nil,
			"no instance matching '14,15@DB1' returned from host 'tcp:alice:12,13'",
			"no instance matching 'xxxxx' returned from host 'xxxxx'",
		},
		{
			drivertype.MSSQL, "server=tcp:alice:12,13,14", nil,
			"unable to connect to 'alice:12,13,14:1433'", "unable to connect to 'xxxxx:1433'",
		},
		{
			drivertype.MSSQL, "server=tcp:admin:7@db1", nil,
			"unable to connect to '7@db1:1434'", "unable to connect to 'xxxxx:1434'",
		},
		{
			drivertype.MSSQL, `odbc:server=db1\12,x3`, nil,
			"no instance matching '12,X3' returned from host 'db1'",
			"no instance matching 'xxxxx' returned from host 'xxxxx'",
		},
		{
			drivertype.MSSQL, `server=db1\12;pass word=hun1`, nil,
			"no instance matching '12' returned from host 'db1'",
			"no instance matching 'xxxxx' returned from host 'xxxxx'",
		},
		// The user is what's ambiguous here, so the port is shown.
		{drivertype.MSSQL, "server=db1,1;user id=alice:hun1", nil, "hun1 1", "xxxxx 1"},
		{
			drivertype.MSSQL, "server=alice/hun1@db1", nil,
			"lookup alice/hun1@db1: no such host", "lookup xxxxx: no such host",
		},
		{
			drivertype.MSSQL, "odbc:server=db1;password={hun1}ter2;database=d1", nil,
			"odbc hun1 ter2 db1 d1", "odbc xxxxx xxxxx xxxxx xxxxx",
		},
		// The value of a secret param is masked even if it's a short number.
		{
			drivertype.ClickHouse, "clickhouse://h:1/d?password=12&x=34&username=me@corp", nil,
			"12 34", "xxxxx 34",
		},
		// What's masked: a param that sq doesn't know, one that net/url drops, and the fragment.
		{
			drivertype.MySQL, "mysql://alice@h/d?foo=b+9&readTimeout=c9&database=d9&user=e9", nil,
			"'b 9' b+9 c9 d9 e9", "'xxxxx' xxxxx c9 xxxxx xxxxx",
		},
		{
			drivertype.MySQL, "mysql://alice@h/d?hunter%32&a=b;c=d9&e+f%zz&off#frag%41", nil,
			"hunter%32 hunter2 'a=b;c=d9' 'e f%zz' off frag%41 fragA",
			"xxxxx xxxxx 'xxxxx' 'xxxxx' off xxxxx xxxxx",
		},
		{
			drivertype.MSSQL, "sqlserver://alice@h?database=d;password=x9#a&pwd=y9", nil,
			"database password x9 pwd y9 alice h", "database password xxxxx pwd xxxxx alice h",
		},
		{drivertype.MySQL, "mysql://alice@h/d#1", nil, "1 row", "1 row"},
		// The name of a param that sq knows isn't a secret, or a user, host or database.
		{
			drivertype.MSSQL, "sqlserver://alice:database@h?Password&database", nil,
			"Password: database", "Password: xxxxx",
		},
		// A secret that's the same as a name.
		{
			drivertype.MSSQL, "sqlserver://alice:d1@h/i1?database=d1&password=i1", nil,
			"d1 i1", "d1 i1",
		},
		{
			drivertype.ClickHouse, "clickhouse://alice:h3@h1:1,h2:2/d?alt_hosts=h3:1,h4&password=h2", nil,
			"h3 h2", "xxxxx h2",
		},
		{drivertype.Oracle, "oracle://alice:s1@h:1/d?service+name=s1&foo=sid&sid=x1", nil, "s1 sid x1", "s1 xxxxx x1"},
		{drivertype.None, "oracle://alice:oracle@h:1/d", nil, "oracle", "oracle"},
		{
			drivertype.Databricks, "databricks://token:main@h.example:443/sql?catalog=main", nil,
			"no such catalog: main", "no such catalog: main",
		},
		{
			drivertype.Rqlite, "rqlite://alice:pw9@h.example?foo=hunter2x&level=strong", nil,
			"foo hunter2x level strong", "foo xxxxx level strong",
		},
		// A Databricks location that isn't in sq's own form.
		{
			drivertype.Databricks, "jdbc:databricks://h.example:443/default;UID=token;PWD=dapi%2D1", nil,
			"databricks: PWD=dapi%2D1 dapi-1", "databricks: xxxxx=xxxxx xxxxx",
		},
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
		// "alice:p@ss1", for each host of a list, and if any part can be the password.
		{
			drivertype.ClickHouse, "http://alice:p%40ss1@h1:8123,h2:8123/d", nil,
			"Basic YWxpY2U6cEBzczE=", "Basic xxxxx",
		},
		{
			drivertype.ClickHouse, "http://alice:p%40ss1@h:8123/d@e", nil,
			"Basic YWxpY2U6cEBzczE=", "Basic xxxxx",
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

		values := []string{text, cfg.Password, cfg.User, cfg.Host, cfg.Database}
		for _, fallback := range cfg.Fallbacks {
			values = append(values, fallback.Host)
		}
		for name, value := range cfg.RuntimeParams {
			values = append(values, name, value)
		}
		checkScrubbed(t, drivertype.Pg, text, pw, quoteValues(values))
	})
}

// quoteValues returns text that quotes each of values in the ways that an error can.
func quoteValues(values []string) string {
	var sb strings.Builder
	for _, v := range values {
		fmt.Fprintf(&sb, "a %s b, %q, `%s`, (%s), %s.\n", v, v, v, url.QueryEscape(v), url.PathEscape(v))
	}
	return sb.String()
}

// checkScrubbed checks that no part of pw is in quoted after it's scrubbed, unless Display
// shows it too. The location is text, of driver typ, and pw is the password in it.
func checkScrubbed(t *testing.T, typ drivertype.Type, text, pw, quoted string) {
	t.Helper()
	loc := location.ParseLiteral(typ, text)
	s := &secret.Scrubber{}
	loc.RegisterSecrets(s, nil)
	got, shown := s.Scrub(quoted), loc.Display()
	if typ == drivertype.MSSQL { // go-mssqldb changes the case of some values before it quotes them.
		got, shown, pw = strings.ToLower(got), strings.ToLower(shown), strings.ToLower(pw)
	}

	words := strings.FieldsFunc(pw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, word := range words {
		decoded := word
		if strings.Contains(pw, "%"+word) { // It starts with the end of an escape, as "0A00" does in "%0A00".
			decoded = word[min(2, len(word)):]
		}
		if len(decoded) < 4 || !strings.ContainsFunc(decoded, unicode.IsLetter) ||
			!strings.ContainsFunc(decoded, unicode.IsDigit) || strings.Contains(shown, word) {
			continue
		}
		// Without the masks, whose "x" can be next to the start of the word.
		require.False(t, secret.HasWord(strings.ReplaceAll(got, "xxxxx", " "), word),
			"%q is in %q, from %q, shown as %q", word, got, text, shown)
	}
}

// FuzzRegisterSecrets_URL is like FuzzRegisterSecrets, for the drivers whose URLs net/url
// parses, and for the keyword strings of SQL Server.
func FuzzRegisterSecrets_URL(f *testing.F) {
	schemes := []struct {
		typ                       drivertype.Type
		scheme, userParam, secret string
	}{
		{drivertype.MSSQL, "sqlserver://", "user+id", "password"},
		{drivertype.MySQL, "mysql://", "user", "password"},
		{drivertype.ClickHouse, "clickhouse://", "username", "http_proxy"},
		{drivertype.ClickHouse, "http://", "username", "password"},
		{drivertype.ClickHouse, "//", "username", "password"},
		{drivertype.Oracle, "oracle://", "user", "wallet+password"},
		{drivertype.Oracle, "//", "user", "wallet+password"},
		{drivertype.Rqlite, "rqlite://", "user", "password"},
		{drivertype.Cassandra, "cassandra://", "user", "password"},
		{drivertype.Databricks, "databricks://", "clientId", "accessToken"},
	}
	templates := []string{
		"alice:PW@db.example/sakila",
		"alice:PW",
		"alice:PW/sakila",
		"alice/PW@db.example/sakila",
		"alice:/PW@db.example/sakila",
		"alice:12?PW@db.example/sakila",
		"alice:12#PW@db.example/sakila",
		"alice:12:PW@db.example/sakila",
		"db.example:1?USER=alice&SECRET=PW",
		"alice@db.example/sakila?app_token=PW",
		"alice@db.example/sakila?SECRET=PW",
		"alice@db.example/sakila?SECRET=http://u:PW@h/d",
		"alice@db.example/sakila?app_token=http://u:PW@h/d",
		"alice@db.example/sakila?USER=alice;SECRET=PW",
		"alice@db.example/sakila?PW",
		"alice@db.example/sakila#PW",
		// The library changes, or quotes on its own, a value or part of one.
		"alice@db.example/sakila?encrypt=true password=PW",
		"alice:1?encrypt=PW@db.example",
		"alice@db.example/sakila?SECRET=//u:PW",
		"alice@db.example/sakila?SECRET=//u:PW@h/d",
		"alice@db.example/sakila?SECRET=u:PW@h/d",
		"alice@db.example/sakila?http_path=PW",
		"alice@db.example/sakila%3Fapp_token%3DPW",
		// A Databricks URL must have a port.
		"token:PW@db.example:443/sql?catalog=sakila",
		"token:pw@db.example:443/sql?SECRET=PW",
		"token:pw@db.example:443/sql?catalog=sakila;SECRET=PW",
		"token:pw@db.example:443/sql;SECRET=PW",
		"token:pw@db.example:443/sql?PW",
		"token:pw@db.example:443/sql#PW",
	}
	keywordTemplates := []string{
		"server=db.example;user id=alice;password=PW;database=sakila",
		`Data Source=db.example;UID=alice;PWD="PW";Initial Catalog=sakila`,
		`server=db.example;password="PW;database=sakila`,
		"server=db.example;change password=PW",
		"server=db.example;PW;database=sakila",
		"server=db.example;app_token=PW;database=sakila",
		"server=db.example;pass word=PW;database=sakila",
		"server=db.example;encrypt=true password=PW",
		"server=db.example;app name=http://u:PW@h/d",
		"server=alice:PW@db.example;database=sakila",
		"server=alice/PW@db.example;database=sakila",
		"odbc:server={PW@db.example};database=sakila",
		"server=tcp:db.example,PW;database=sakila",
		`server=db.example\sql,PW,1433;database=sakila`,
		`server=alice:x\PW;database=sakila`,
		"server=db.example;user id=alice:PW;database=sakila",
		"sqlserver:/alice:PW@db.example/sakila",
		"odbc:server=db.example;user id=alice;password=PW;database=sakila",
		"odbc:server=db.example;user id=alice;pwd={PW};database=sakila",
		"odbc:server=db.example;PW;database=sakila",
		"odbc:server=db.example;app_token={PW};database=sakila",
		"odbc:server=db.example;app name={x;password=PW};database=sakila",
		"odbc:server={alice:PW@db.example};database=sakila",
		`odbc:server=db.example\sql,PW;database=sakila`,
	}
	for i := range len(schemes) + 1 {
		for j := range max(len(templates), len(keywordTemplates)) {
			for _, pw := range []string{
				"hunter2", "hun1/ter2", "hun1@ter2", "hun1?x=ter2", "hun1#ter2", "hun1%40ter2", `hun1\ter2`,
				"hun1 ter2", "hun1+ter2", "hun1;ter2", "hun1&ter2=x", "0xxx", "A000:000", "Hun1 Ter2",
				`hun1"ter2`, `hun1"";ter2`, "hun1}ter2", "hun1}};ter2", "hun1,ter2",
			} {
				f.Add(uint8(i), uint8(j), pw)
			}
		}
	}
	loccorpus.Setup(f)

	f.Fuzz(func(t *testing.T, i, j uint8, pw string) {
		if len(pw) > 100 {
			return
		}
		n := int(i) % (len(schemes) + 1)
		if n == len(schemes) {
			text := strings.ReplaceAll(keywordTemplates[int(j)%len(keywordTemplates)], "PW", pw)
			checkScrubbed(t, drivertype.MSSQL, text, pw, quoteValues([]string{text})+quoteURL(drivertype.MSSQL, text))
			return
		}
		scheme, template := schemes[n], templates[int(j)%len(templates)]
		if strings.HasSuffix(template, "//u:PW") && strings.Contains(pw, "@") {
			return // What follows the "@" is the proxy's host, which an error can name.
		}
		text := scheme.scheme + strings.NewReplacer("USER", scheme.userParam, "SECRET", scheme.secret, "PW", pw).
			Replace(template)
		checkScrubbed(t, scheme.typ, text, pw, quoteValues([]string{text})+quoteURL(scheme.typ, text))
	})
}

// quoteURL returns text that quotes what the library of driver typ reads from text, a URL or, for
// SQL Server, a keyword string, or the library's error.
func quoteURL(typ drivertype.Type, text string) string {
	var values []string
	switch typ { //nolint:exhaustive
	case drivertype.MSSQL:
		cfg, err := msdsn.Parse(text)
		if err != nil {
			return err.Error()
		}
		values = []string{cfg.Host, cfg.User, cfg.Password, cfg.Database, strings.ToUpper(cfg.Instance)}
		for name, value := range cfg.Parameters {
			values = append(values, name, value)
		}
		return quoteValues(values)

	case drivertype.MySQL:
		u, err := dburl.Parse(text)
		if err != nil {
			return err.Error()
		}
		if strings.Contains(u.DSN, "strict") {
			return u.DSN // The library panics if there's a param named "strict".
		}
		cfg, err := mysql.ParseDSN(u.DSN)
		if err != nil {
			return u.DSN + "\n" + err.Error()
		}
		names := slices.Collect(maps.Keys(cfg.Params)) // They're still encoded.
		values = slices.AppendSeq([]string{cfg.User, cfg.Passwd, cfg.Addr, cfg.DBName}, maps.Values(cfg.Params))
		return u.DSN + "\n" + strings.Join(names, "\n") + "\n" + quoteValues(values)

	case drivertype.ClickHouse:
		opts, err := clickhouse.ParseDSN(text)
		if err != nil {
			if strings.Contains(err.Error(), "http_proxy: ") && strings.Contains(err.Error(), ":xxxxx@") {
				return "" // The library masked the password in http_proxy. The rest is the proxy's host.
			}
			return err.Error()
		}
		values = append([]string{opts.Auth.Username, opts.Auth.Password, opts.Auth.Database}, opts.Addr...)
		for name, value := range opts.Settings {
			values = append(values, name, fmt.Sprint(value))
		}
		path := url.URL{Host: "h", Path: opts.HttpUrlPath}
		return path.String() + "\n" + quoteValues(values)

	case drivertype.Rqlite, drivertype.Cassandra, drivertype.Databricks:
		u, err := url.Parse(text)
		if err != nil {
			return err.Error()
		}
		password, _ := u.User.Password()
		values = []string{u.User.Username(), password, u.Host, u.Path}
		for param := range strings.SplitSeq(u.RawQuery, "&") { // As the Databricks driver reads it.
			name, value, _ := strings.Cut(param, "=")
			for _, v := range []string{name, value} {
				if decoded, err := url.QueryUnescape(v); err == nil {
					values = append(values, decoded)
				}
			}
		}
		u.Fragment, u.RawFragment = "", "" // The drivers don't use it.
		return u.String() + "\n" + quoteValues(values)

	default:
		// The library reads the file that "wallet" names, and "connstr" replaces the rest.
		if u, err := url.Parse(text); err == nil &&
			(len(paramValues(u.Query(), "WALLET")) > 0 || len(paramValues(u.Query(), "CONNSTR")) > 0) {
			return ""
		}
		cfg, err := configurations.ParseConfig(text)
		if err != nil {
			return err.Error()
		}
		values = []string{cfg.UserID, cfg.Password, cfg.ServiceName, cfg.SID}
		for _, server := range cfg.Servers {
			values = append(values, server.Addr)
		}
		return quoteValues(values)
	}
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
		{drivertype.CSV, "https://h/x.csv?format=longervalue", false},
		{drivertype.CSV, "https://h/x.csv?filter=a%3D1", false},
		{drivertype.CSV, "https://h/x.csv?sig=x9", true},
		{drivertype.CSV, "https://h/x.csv?hunter2", true},
		{drivertype.CSV, "https://h/x.csv?page=", false},
		{drivertype.CSV, "https://alice:12/hunter2@h/x.csv", true},
		{drivertype.CSV, "/data/x.csv", false},
		{drivertype.BigQuery, "bigquery://p/d?credentials_file=/k.json", false},
		{drivertype.BigQuery, "bigquery://p/d?token=hunter2", true},
		{drivertype.BigQuery, "bigquery://p/d?credentials_file=/keys/env=prod/k.json", false},
		{drivertype.BigQuery, "bigquery://p/d?credentials_file=/keys/env%3Dprod/k.json", false},
		{drivertype.BigQuery, `bigquery://p/d?credentials_file={"client_secret":"hunter2"}`, true},
		{drivertype.Cassandra, "cassandra://h/ks?tls_ca=/k/env=prod/ca.pem", false},
		{drivertype.BigQuery, "bigquery://alice:hunter2/d", true},
		{drivertype.BigQuery, "${env:BASE}/d", false},
		{drivertype.BigQuery, "${env:BASE}-proj/d", false},
		{drivertype.BigQuery, "${env:BASE}?billing_project=b", false},
		{drivertype.BigQuery, "${env:BASE}&billing_project=${file:/a/b}", false},
		{drivertype.BigQuery, "${env:BASE}?token=hunter2", true},
		{drivertype.None, "", false},

		// Display masks part of this, but it's the path of a file.
		{drivertype.CSV, "/data/10:30@home.csv", false},
		{drivertype.SQLite, "sqlite3:///data/10:30@home.db", false},
		{drivertype.SQLite, "/data/x.db?_auth_pass=hunter2", true},
		{drivertype.SQLite, "sqlite3:///x?mode=ro", false},
		{drivertype.SQLite, "sqlite3:///data/x.db?_auth_user=alice&_auth_pass=hunter2&mode=ro", true},
		{drivertype.SQLite, "sqlite3:///data/x.db?_auth_user=alice&mode=ro", false},
		{drivertype.SQLite, "sqlite3:///data/x.db?_auth_pass=${env:PW}", false},
		{drivertype.SQLite, "sqlite3://file:/data/a@b.db?mode=ro", false},
		{drivertype.SQLite, "sqlite3://C:/data/x.db", false},
		{drivertype.SQLite, ":memory:", false},
		{drivertype.DuckDB, "duckdb://:memory:?threads=2", false},
		{drivertype.DuckDB, "duckdb:///a#b.duckdb?threads=2", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?motherduck_token=x", true},
		{drivertype.DuckDB, "${env:DIR}/me@corp/x.duckdb?motherduck_token=hunter2", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?motherduck_token=${env:T}", false},

		// Display masks the value of a param that sq doesn't know, but it isn't counted unless its
		// name is one for a secret, or there's a login in it.
		{drivertype.DuckDB, "duckdb:///x.duckdb?allowed_paths=a", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?schema=main", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?s3_region=us-east-1", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?threads=4&custom_user_agent=x", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?allowed_paths=https%3A%2F%2Fh%2Fx", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?s3_access_key_id=${env:ID}&foo=${env:X}", false},
		{drivertype.SQLite, "sqlite3:///x.db?_pragma=foreign_keys(1)", false},
		{drivertype.SQLite, "sqlite3:///x.db?_key=x", false},
		{drivertype.DuckDB, "duckdb:///x.duckdb?user=alice", false},
		{drivertype.SQLite, "sqlite3:///x.db?key=x", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?my_token=x", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?EXTRA_HTTP_HEADERS=x", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?allowed_directories=%5B'https%3A%2F%2Fu%3Ahunter2%40h%2Fy'%5D", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?allowed_paths=https%3A%2F%2Fhunter2%40h%2Fy", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?threads=2%3Bpassword%3Dhunter2", false},
		{drivertype.SQLite, "sqlite3:///x.db?_pragma=journal_mode=WAL", false},
		{drivertype.SQLite, "sqlite3:///x.db?_auth_user=alice:hunter2", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?threads=2;schema=main", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?schema=%zz", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?hunter2", true},
		{drivertype.DuckDB, "duckdb:///x.duckdb?threads=2#x", true},
		{drivertype.CSV, "${env:URL}/a.csv?u=https%3A%2F%2Fu%3Ahunter2%40h", true},
		{drivertype.DuckDB, "duckdb://https://h/x.duckdb", false},
		{drivertype.DuckDB, "${env:DIR}/x.duckdb?threads=2", false},
		{drivertype.DuckDB, "${env:DIR}/x.duckdb?motherduck_token=hunter2", true},
		{drivertype.CSV, "/data/a=b?c#d.csv", false},
		{drivertype.CSV, "${env:DIR}/actor.csv", false},
		{drivertype.CSV, "${env:DIR}/me@corp/actor.csv", false},
		{drivertype.CSV, "@stdin", false},
		// Display masks all of these, because of the path.
		{drivertype.DuckDB, "duckdb://alice:hun/ter2@h/d", false},
		{drivertype.CSV, "/data/sftp://u:hun/ter2@h/a.csv", false},
		{drivertype.CSV, "${env:BASE}ter2@h/a.csv", false},
		{drivertype.CSV, "/data/host=db password=hunter2", false},
		// These are the URLs of something else.
		{drivertype.CSV, "sftp://u:hunter2@h/a.csv", true},
		{drivertype.DuckDB, "postgres://u:hunter2@h/d", true},
		// The placeholder can be the start of an HTTP URL, whose ordinary params don't count.
		{drivertype.CSV, "${env:URL}/a.csv?page=2", false},
		{drivertype.CSV, "${env:URL}&page=2", false},
		{drivertype.CSV, "${env:URL}/a.csv?sig=hunter2", true},
		{drivertype.CSV, "${env:URL}/a.csv?hunter2", true},
		{drivertype.CSV, "${env:URL}/a@b/${env:", true}, // It's malformed.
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

		// Display masks all that follows a placeholder at the start.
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

		// It's the same for the other drivers that have a grammar.
		{drivertype.MySQL, "${env:BASE}/d", false},
		{drivertype.MySQL, "${env:BASE}/d?tls=true", false},
		{drivertype.MySQL, "${env:BASE}&tls=true", false},
		{drivertype.MySQL, "${env:BASE}&password=hunter2", true},
		{drivertype.MySQL, "${env:USER}:hunter2@h/d", true},
		{drivertype.MySQL, "${env:SCHEME}://alice:hunter2@h/d", true},
		{drivertype.ClickHouse, "${env:HOST}:9000/d?secure=true", false},
		{drivertype.ClickHouse, "${env:BASE}?password=hunter2", true},
		{drivertype.Oracle, "${env:BASE}/d", false},
		{drivertype.Oracle, "${env:HOST}.example:1521/d", false},
		{drivertype.Oracle, "${env:LOGIN}@h:1521/d", false},
		{drivertype.Oracle, "${env:BASE}?SSL=true", false},
		{drivertype.Oracle, "${env:BASE}/d?OS+PASS=hunter2", true},
		{drivertype.Oracle, "${env:USER}:hunter2@h:1521/d", true},
		{drivertype.MSSQL, "${env:BASE}?database=d", false},
		{drivertype.MSSQL, "${env:BASE}?password=hunter2", true},
		{drivertype.MSSQL, "${env:BASE};database=d", false},
		{drivertype.MSSQL, "${env:BASE};password=hunter2", true},
		{drivertype.MSSQL, "${env:BASE};password=${env:PW}", false},

		{drivertype.Rqlite, "${env:HOST}:4001?level=strong", false},
		{drivertype.Rqlite, "rqlite://h?level=strong", false},
		{drivertype.Rqlite, "rqlite://h?foo=hunter2", true},
		{drivertype.Cassandra, "${env:HOSTS}/ks?tls=true", false},
		{drivertype.Databricks, "${env:BASE}/sql?catalog=main", false},
		{drivertype.Databricks, "databricks://token:${env:PW}@h:443/sql?catalog=main", false},
		{drivertype.Databricks, "databricks://token@h:443/sql", false},
		{drivertype.Databricks, "databricks://token:@h:443/sql", false},
		{drivertype.Databricks, "databricks://${env:U}@h:443/sql", false},
		{drivertype.Databricks, "databricks://dapi1@h:443/sql", true},
		{drivertype.Databricks, "databricks://dapi1:@h:443/sql", true},
		{drivertype.Databricks, "databricks://dapi${env:U}@h:443/sql", true},
		{drivertype.Databricks, "databricks://alice:${env:PW}@h:443/sql", false},

		// An empty password isn't a secret.
		{drivertype.MySQL, "mysql://root:@h/d", false},
		{drivertype.MySQL, "mysql://root:@${env:H}/d", false},
		{drivertype.MySQL, "mysql://root:@h/d?token=hunter2", true},
		{drivertype.MySQL, "mysql://alice:hunter2:@h/d", true},
		{drivertype.MySQL, "mysql://root:@h/d?collation=a@b", false},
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
		{drivertype.MySQL, "alice:${env:PW}@tcp(h:3306)/d", true}, // It isn't valid, so sq can't tell.
		{drivertype.MSSQL, "sqlserver://alice:${env:PW}@h?app name=a@b", false},

		// A placeholder in quotes.
		{drivertype.Pg, "host=h password='${env:PW}'", false},
		{drivertype.MSSQL, "odbc:server=h;password={${env:PW}};database=d", false},
		{drivertype.MSSQL, `server=h;password="${env:PW}";database=d`, false},
		{drivertype.MSSQL, "odbc:server=h;password={${env:PW}hunter2};database=d", true},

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
		} else if tc.Core && !strings.Contains(tc.Location, "${") && !strings.HasPrefix(tc.Name, "dk_fileuri") {
			// DuckDB has no param "mode", so that's masked, but it isn't counted as a secret.
			require.False(t, masked, "%s: %s", tc.Name, tc.Location)
		}
	}
}
