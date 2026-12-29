package location_test

import (
	"context"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
	"github.com/neilotoole/sq/testh/tu"
)

// moveStore is a store for MoveSecrets. The placeholder of its first entry is "${mock:0}".
type moveStore []string

func (s *moveStore) put(value string) (string, error) {
	*s = append(*s, value)
	return "${mock:" + strconv.Itoa(len(*s)-1) + "}", nil
}

// Resolve implements secret.Resolver.
func (s *moveStore) Resolve(_ context.Context, path string) (string, error) {
	i, err := strconv.Atoi(path)
	if err != nil || i >= len(*s) {
		return "", secret.ErrNotFound
	}
	return (*s)[i], nil
}

func TestLoc_MoveSecrets(t *testing.T) {
	dir := "/data" // This has to be an absolute path.
	if runtime.GOOS == "windows" {
		dir = "C:/data"
	}
	testCases := []struct {
		typ     drivertype.Type
		text    string
		want    string
		entries []string
	}{
		{drivertype.Pg, "postgres://alice:hunter2@h/d", "postgres://alice:${mock:0}@h/d", []string{"hunter2"}},
		// The user and password of a URL are decoded.
		{drivertype.Pg, "postgres://alice:p%40ss@h/d", "postgres://alice:${mock:0}@h/d", []string{"p@ss"}},
		{drivertype.MySQL, "mysql://alice:p%2Bs+@h/d", "mysql://alice:${mock:0}@h/d", []string{"p+s+"}},
		{drivertype.Pg, "postgres://alice:p$$w%24@h/d", "postgres://alice:${mock:0}@h/d", []string{"p$w$"}},
		// But net/url can't parse this, so the password is as it's typed.
		{
			drivertype.Pg, "postgres://alice:p%40ss@h1:5432,h2/d",
			"postgres://alice:${mock:0}@h1:5432,h2/d",
			[]string{"p%40ss"},
		},
		{
			drivertype.Pg, "postgres://alice:p%40ss@%2Fvar%2Frun/d",
			"postgres://alice:${mock:0}@%2Fvar%2Frun/d",
			[]string{"p%40ss"},
		},
		{
			drivertype.Pg, "postgres://al^ice:p%40ss@h/d",
			"postgres://al^ice:${mock:0}@h/d",
			[]string{"p%40ss"},
		},
		{
			drivertype.Pg, "postgres://alice:p%40ss@h1,h2/d", "postgres://alice:${mock:0}@h1,h2/d",
			[]string{"p@ss"},
		},
		// The value of a param is as it's typed.
		{
			drivertype.Pg, "postgres://alice@h/d?password=p%40$$s&sslmode=require",
			"postgres://alice@h/d?password=${mock:0}&sslmode=require",
			[]string{"p%40$s"},
		},
		{
			drivertype.MySQL, "mysql://alice:hunter2@h/d?token=x9&tls=true",
			"mysql://alice:${mock:0}@h/d?token=${mock:1}&tls=true",
			[]string{"hunter2", "x9"},
		},
		{
			drivertype.Pg, "host=h user=alice password=hunter2", "host=h user=alice password=${mock:0}",
			[]string{"hunter2"},
		},
		// Quotes stay where they are, and what's in them is as it's typed.
		{
			drivertype.Pg, `host=h password='it\'s it' user=alice`, "host=h password='${mock:0}' user=alice",
			[]string{`it\'s it`},
		},
		{
			drivertype.MSSQL, `server=h;user id=alice;password="a;""b";database=d`,
			`server=h;user id=alice;password="${mock:0}";database=d`,
			[]string{`a;""b`},
		},
		{
			drivertype.MSSQL, "odbc:server=h;uid=alice;pwd={a;}}b};database=d",
			"odbc:server=h;uid=alice;pwd={${mock:0}};database=d",
			[]string{"a;}}b"},
		},
		{
			drivertype.MSSQL, "sqlserver://alice:p%2Fw@h/inst?database=d",
			"sqlserver://alice:${mock:0}@h/inst?database=d",
			[]string{"p/w"},
		},
		{
			drivertype.ClickHouse, "clickhouse://alice:hunter2@h1:9000,h2:9000/d",
			"clickhouse://alice:${mock:0}@h1:9000,h2:9000/d",
			[]string{"hunter2"},
		},
		{drivertype.Oracle, "oracle://alice:hunter2@h:1521/d", "oracle://alice:${mock:0}@h:1521/d", []string{"hunter2"}},
		{drivertype.Rqlite, "rqlite://alice:hunter2@h:4001", "rqlite://alice:${mock:0}@h:4001", []string{"hunter2"}},
		{
			drivertype.Cassandra, "cassandra://alice:hunter2@h1,h2:9042/ks",
			"cassandra://alice:${mock:0}@h1,h2:9042/ks",
			[]string{"hunter2"},
		},
		{
			drivertype.Databricks, "databricks://token:dapi1@h:443/sql?catalog=main",
			"databricks://token:${mock:0}@h:443/sql?catalog=main",
			[]string{"dapi1"},
		},
		{drivertype.BigQuery, "bigquery://p/d?token=hunter2", "bigquery://p/d?token=${mock:0}", []string{"hunter2"}},
		{
			drivertype.SQLite, "sqlite3://" + dir + "/x.db?_auth_user=alice&_auth_pass=hunter2&mode=ro",
			"sqlite3://" + dir + "/x.db?_auth_user=alice&_auth_pass=${mock:0}&mode=ro",
			[]string{"hunter2"},
		},
		{
			drivertype.DuckDB, "duckdb://" + dir + "/x.duckdb?motherduck_token=hunter2&schema=main",
			"duckdb://" + dir + "/x.duckdb?motherduck_token=${mock:0}&schema=main",
			[]string{"hunter2"},
		},
		{
			drivertype.DuckDB, "duckdb://:memory:?motherduck_token=hunter2",
			"duckdb://:memory:?motherduck_token=${mock:0}",
			[]string{"hunter2"},
		},
		{
			drivertype.CSV, "https://h/x.csv?token=hunter2&page=2",
			"https://h/x.csv?token=${mock:0}&page=2",
			[]string{"hunter2"},
		},
		{
			drivertype.CSV, "https://h/x.csv?auth=hunter2&token=x9&page=2",
			"https://h/x.csv?auth=${mock:0}&token=${mock:1}&page=2",
			[]string{"hunter2", "x9"},
		},
		// Either can be the token.
		{
			drivertype.CSV, "https://alice:hunter2@h/x.csv",
			"https://${mock:0}:${mock:1}@h/x.csv",
			[]string{"alice", "hunter2"},
		},
		{drivertype.CSV, "https://hunter2@h/x.csv", "https://${mock:0}@h/x.csv", []string{"hunter2"}},
		{drivertype.CSV, "https://h/x.csv?hunter2", "https://h/x.csv?${mock:0}", []string{"hunter2"}},
		{"mydriver", "https://h/x.xml?token=hunter2", "https://h/x.xml?token=${mock:0}", []string{"hunter2"}},

		// A placeholder that's there already stays.
		{
			drivertype.Pg, "postgres://alice:hunter2@${env:H}:${env:P}/d",
			"postgres://alice:${mock:0}@${env:H}:${env:P}/d",
			[]string{"hunter2"},
		},
		{
			drivertype.Pg, "postgres://alice:hunter$$${env:PW}@h/d", "postgres://alice:${mock:0}${env:PW}@h/d",
			[]string{"hunter$"},
		},
		{
			drivertype.MySQL, "mysql://alice:a${env:A}b${env:B}@h/d?token=${env:T}",
			"mysql://alice:${mock:0}${env:A}${mock:1}${env:B}@h/d?token=${env:T}",
			[]string{"a", "b"},
		},
		{
			drivertype.MSSQL, "odbc:server=h;password={${env:PW}hunter2};database=d",
			"odbc:server=h;password={${env:PW}${mock:0}};database=d",
			[]string{"hunter2"},
		},
		{
			drivertype.DuckDB, "${env:DIR}/x.duckdb?motherduck_token=hunter2",
			"${env:DIR}/x.duckdb?motherduck_token=${mock:0}",
			[]string{"hunter2"},
		},
		// What starts the location isn't known, but what follows it can be read.
		{
			drivertype.Pg, "${env:BASE}?user=alice&password=hunter2", "${env:BASE}?user=alice&password=${mock:0}",
			[]string{"hunter2"},
		},
		{drivertype.Pg, "${env:BASE} password=hunter2", "${env:BASE} password=${mock:0}", []string{"hunter2"}},
		{drivertype.MSSQL, "${env:BASE};password=hunter2", "${env:BASE};password=${mock:0}", []string{"hunter2"}},
		{drivertype.MySQL, "${env:A}${env:B}&password=hunter2", "${env:A}${env:B}&password=${mock:0}", []string{"hunter2"}},
		{drivertype.Pg, "${env:LOGIN}:hunter2@h/d", "${env:LOGIN}:${mock:0}@h/d", []string{"hunter2"}},
		{drivertype.Databricks, "${env:LOGIN}@h:443/sql", "${env:LOGIN}@h:443/sql", nil},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.typ, tc.text), func(t *testing.T) {
			var store moveStore
			loc := location.Parse(tc.typ, tc.text)
			got, err := loc.MoveSecrets(store.put)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.Reveal())
			require.Equal(t, tc.entries, []string(store))
			require.Equal(t, tc.typ, got.Type())
			requireMoved(t, loc, got, &store)
		})
	}
}

// requireMoved verifies that got, the result of loc.MoveSecrets, has the same value as loc once it's
// resolved, and that it has no secret.
func requireMoved(tb testing.TB, loc, got location.Loc, store *moveStore) {
	tb.Helper()
	reg := secret.NewRegistry()
	reg.Register("mock", store)
	refs, err := loc.Refs()
	require.NoError(tb, err)
	for _, ref := range refs {
		reg.Register(ref.Scheme, digitResolver{})
	}
	// As driver.ResolveSourceSecrets does.
	resolve := func(template string) string {
		text, err := reg.Expand(context.Background(), template)
		require.NoError(tb, err)
		if text != template {
			text, err = location.MungeForDriver(loc.Type(), text)
			require.NoError(tb, err)
		}
		return text
	}
	want, resolved := resolve(loc.Reveal()), resolve(got.Reveal())

	typ := loc.Type()
	if typ == "mydriver" {
		typ = drivertype.CSV // A driver that the user defines has no grammar.
	}
	// The texts can differ, because Expand and the user can encode different characters.
	wantLoc, resolvedLoc := location.ParseLiteral(typ, want), location.ParseLiteral(typ, resolved)
	require.Equal(tb, location.PartValues(wantLoc), location.PartValues(resolvedLoc))

	again, err := got.MoveSecrets(func(string) (string, error) {
		return "", errz.New("there's a secret left")
	})
	require.NoError(tb, err)
	require.True(tb, got.Equal(again))
}

// digitResolver is a secret.Resolver that has the value "7" for any placeholder.
type digitResolver struct{}

func (digitResolver) Resolve(context.Context, string) (string, error) { return "7", nil }

func TestLoc_MoveSecrets_Error(t *testing.T) {
	const (
		cantTell = "can't tell if the location has a secret, or which part it is"
		differs  = "the location would be read differently with a placeholder for its secret"
	)
	testCases := []struct {
		typ     drivertype.Type
		text    string
		wantErr string
	}{
		{drivertype.Pg, "postgres://alice:p@ss/hunter2@h/d", ""},
		{drivertype.Pg, "postgres://alice:hunter2@h:5432x/d", ""},
		{drivertype.Pg, "postgres://alice:${env:PW", "malformed placeholder"},
		{drivertype.MySQL, "mysql://alice:12/hunter2@h/d", ""},
		{drivertype.MSSQL, "/home/alice/server=h;user id=alice;password=hunter2", cantTell},
		{drivertype.CSV, "https://alice:12/hunter2@h/x.csv", cantTell},
		{drivertype.CSV, "sftp://u:hunter2@h/a.csv", "unsupported scheme"},
		{drivertype.DuckDB, "duckdb://alice:hun/ter2@h/d?s3_secret_access_key=hunter2", cantTell},
		{drivertype.Pg, "${env:SCHEME}://alice:hunter2@h/d", ""},
		{drivertype.Pg, "${env:BASE}user=alice", ""},
		// The user has to be "token", so sq rejects this.
		{drivertype.Databricks, "databricks://dapi1@h:443/sql", differs},
		// A path that's read from the keyring is made absolute, which changes these.
		{drivertype.SQLite, "sqlite3://file:/data/x.db?_auth_pass=hunter2", differs},
		{drivertype.SQLite, "sqlite3:///data/link/../x.db?_auth_pass=hunter2", differs},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.typ, tc.text), func(t *testing.T) {
			var store moveStore
			loc := location.Parse(tc.typ, tc.text)
			got, err := loc.MoveSecrets(store.put)
			require.ErrorContains(t, err, tc.wantErr)
			require.NotContains(t, err.Error(), "hunter2")
			require.Empty(t, store)
			require.True(t, loc.Equal(got))
		})
	}

	// It can't be stored.
	loc := location.Parse(drivertype.Pg, "postgres://alice:hunter2@h/d")
	storeErr := errz.New("no keyring")
	got, err := loc.MoveSecrets(func(string) (string, error) { return "", storeErr })
	require.ErrorIs(t, err, storeErr)
	require.True(t, loc.Equal(got))

	_, err = location.ParseLiteral(drivertype.Pg, "postgres://alice:hunter2@h/d").MoveSecrets(nil)
	require.Error(t, err)
}

// TestLoc_MoveSecrets_Which verifies which locations have a secret. If sq can't tell which part it
// is, that's an error.
func TestLoc_MoveSecrets_Which(t *testing.T) {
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
		{drivertype.CSV, "https://h/x.csv?code=x9", true},
		{drivertype.CSV, "https://h/x.csv?auth=x9", true},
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
			var store moveStore
			_, err := location.Parse(tc.typ, tc.text).MoveSecrets(store.put)
			require.Equal(t, tc.want, err != nil || len(store) > 0, "%v", err)
		})
	}
}

// TestLoc_MoveSecrets_Corpus verifies that each location either can't be changed, or is the same
// once it's resolved, and that a location has no secret only if Display shows all of it.
func TestLoc_MoveSecrets_Corpus(t *testing.T) {
	for _, tc := range loccorpus.Cases() {
		// Display shows this as it is if it isn't a secret.
		tc.Location = strings.ReplaceAll(tc.Location, "xxxxx", "yyyyy")
		loc := location.Parse(tc.Type, tc.Location)
		t.Run(tu.Name(tc.Name, tc.Location), func(t *testing.T) {
			var store moveStore
			got, err := loc.MoveSecrets(store.put)
			if err != nil {
				require.Empty(t, store)
				return
			}
			masked := strings.Contains(loc.Display(), "xxxxx")
			if len(store) > 0 {
				requireMoved(t, loc, got, &store)
				require.True(t, masked)
			} else if tc.Core && !strings.Contains(tc.Location, "${") && !strings.HasPrefix(tc.Name, "dk_fileuri") {
				// DuckDB has no param "mode", so that's masked, but it isn't counted as a secret.
				require.False(t, masked)
			}
		})
	}
}

func FuzzMoveSecrets(f *testing.F) {
	types := []drivertype.Type{
		drivertype.Pg, drivertype.MSSQL, drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
		drivertype.Rqlite, drivertype.Cassandra, drivertype.Databricks, drivertype.BigQuery,
		drivertype.SQLite, drivertype.DuckDB, drivertype.CSV, "mydriver",
	}
	for _, tc := range loccorpus.Cases() {
		for i, typ := range types {
			if typ == tc.Type {
				f.Add(i, tc.Location)
			}
		}
	}
	f.Fuzz(func(t *testing.T, i int, text string) {
		loc := location.Parse(types[uint(i)%uint(len(types))], text)
		if strings.Contains(text, "${mock:") {
			return
		}
		var store moveStore
		got, err := loc.MoveSecrets(store.put)
		if err != nil {
			require.Empty(t, store)
			return
		}
		if len(store) == 0 {
			require.True(t, loc.Equal(got))
			return
		}
		requireMoved(t, loc, got, &store)
	})
}
