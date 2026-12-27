// Package loccorpus is a corpus of source locations, for the golden tests
// that record what sq stores, shows and connects with for each of them.
//
// It doesn't import testh, so that packages which testh imports can use it.
package loccorpus

import (
	"context"
	_ "embed" // For corpus.txt.
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	_ "time/tzdata" // As in the sq binary, for a zone that the OS doesn't have.

	"github.com/xo/dburl"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/env"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/tu"
)

//go:embed corpus.txt
var corpus string

// Case is a location in the corpus.
type Case struct {
	// Name is unique, and is a valid handle with an "@" in front.
	Name string

	// Type is the driver type, or drivertype.None.
	Type drivertype.Type

	// Location is the location, as a source stores it.
	Location string

	// Core is true for a case of the smaller set, which has each form of
	// location.
	Core bool
}

// Cases returns the corpus.
func Cases() []Case {
	var cases []Case
	names := map[string]bool{}
	for line := range strings.Lines(corpus) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			panic("loccorpus: malformed line: " + line)
		}
		loc, err := strconv.Unquote(fields[3])
		if err != nil {
			panic("loccorpus: malformed location: " + line)
		}

		if names[fields[0]] {
			panic("loccorpus: duplicate name: " + fields[0])
		}
		names[fields[0]] = true

		typ := drivertype.Type(fields[1])
		if typ == "-" {
			typ = drivertype.None
		}
		cases = append(cases, Case{Name: fields[0], Type: typ, Core: fields[2] == "core", Location: loc})
	}
	return cases
}

// envars holds the value of each envar that a placeholder in the corpus names.
var envars = map[string]string{ //nolint:gosec // Made-up passwords.
	// Values that supply syntax.
	"LOC_AT":        "@db.example:5432",
	"LOC_BQ":        "bigquery://my-project/sakila?credentials_file=/keys/sa.json",
	"LOC_CA":        "cassandra://alice:s3cret@h1.example,h2.example:9042/sakila",
	"LOC_CH":        "clickhouse://alice:s3cret@db.example/sakila",
	"LOC_DBX_DSN":   "token:dapiSECRET@dbc-1.cloud.databricks.com:443/sql/1.0/warehouses/abc123",
	"LOC_DBX_HTTPS": "https://token:dapiSECRET@dbc-1.cloud.databricks.com/sql/1.0/warehouses/abc123",
	"LOC_JDBC": "jdbc:databricks://dbc-1.cloud.databricks.com:443/default;" +
		"httpPath=/sql/1.0/warehouses/abc123;AuthMech=3;UID=token;PWD=dapiSECRET",
	"LOC_MS":     "sqlserver://alice:s3cret@db.example?database=sakila",
	"LOC_MY":     "mysql://alice:s3cret@db.example:3306/sakila",
	"LOC_ORA":    "oracle://alice:s3cret@db.example:1521/ORCLPDB1",
	"LOC_PARAMS": "sslmode=disable&application_name=sq",
	"LOC_PATH":   "/data/sakila.db",
	"LOC_PG":     "postgres://alice:s3cret@db.example/sakila",
	"LOC_RQ":     "rqlite://alice:s3cret@db.example",
	"LOC_SCHEME": "postgres",

	// Values that are hard to carry through.
	"LOC_DOLLARS": "pa$$word",
	"LOC_NEWLINE": "pa\nword",
	"LOC_PW":      "s3cret",
	"LOC_QUOTE":   `pa"wo'rd`,
	"LOC_REF":     "pa${a:b}word",
	"LOC_SPACE":   "pa word",

	// Values for the placeholders in the design doc and the existing tests.
	"A":                        "a1",
	"ACCESS_TOKEN":             "s3cret",
	"APP":                      "sq",
	"AT":                       "@db.example",
	"AUTH":                     "user=alice password=s3cret",
	"B":                        "b2",
	"BASE":                     "postgres://alice:s3cret@db.example",
	"BQ":                       "bigquery://my-project/sakila",
	"BQ_CREDS":                 "/keys/sa.json",
	"BRACED_TOKEN":             "s3cret",
	"C":                        "c3",
	"CAT":                      "main",
	"CATALOG":                  "main",
	"CREDS":                    "/keys/sa.json",
	"DATABASE_URL":             "postgres://alice:s3cret@db.example/sakila",
	"DB":                       "sakila",
	"DBPASS":                   "s3cret",
	"DBX":                      "databricks://token:dapiSECRET@dbc-1.cloud.databricks.com:443/sql/1.0/warehouses/a1",
	"DBX_HOST":                 "dbc-1.cloud.databricks.com",
	"DB_HOST":                  "db.example",
	"DB_NAME":                  "sakila",
	"DB_PASS":                  "s3cret",
	"DB_PATH":                  "/data/sakila.db",
	"DB_TOKEN":                 "s3cret",
	"DIR":                      "/data",
	"DOMAIN":                   "example.com",
	"DS":                       "sakila",
	"DSN":                      "postgres://alice:s3cret@db.example/sakila",
	"H":                        "h.example",
	"HEX":                      "41",
	"HOST":                     "@db.example",
	"HOSTPORT":                 "db.example:5432",
	"LOC":                      "postgres://alice:s3cret@db.example/sakila",
	"ODBC_DSN":                 "server=db.example;user id=alice;password=s3cret",
	"ORIGIN":                   "https://files.example",
	"P":                        "s3cret",
	"PARAMS":                   "sslmode=disable&connect_timeout=5",
	"PAT":                      "dapiSECRET",
	"PGHOST":                   "pghost.example",
	"PGOPTS":                   "port=5433 sslmode=disable",
	"PGPASS":                   "s3cret",
	"PGPW":                     "s3cret",
	"PG_DSN":                   "host=db.example user=alice password=s3cret dbname=sakila",
	"PORT":                     "5432",
	"PROJ":                     "my-project",
	"PROXY":                    "http://bob:s3cret@proxy.example:3128",
	"PW":                       "s3cret",
	"REGION":                   "eu",
	"RQ_PW":                    "s3cret",
	"SCHEME":                   "https",
	"SIGNATURE":                "s3cret",
	"SQ_DB_PATH":               "/data/sakila.db",
	"SQ_TEST_GH798_DB_PATH":    "/data/sakila.db",
	"SQ_TEST_SQLITE_VALUE":     "s3cret",
	"SYNTHETIC_MSSQL_PASSWORD": "s3cret",
	"SYNTHETIC_PG_PASSWORD":    "s3cret",
	"TEST_LITERAL_PASSWORD":    "s3cret",
	"TOKEN":                    "s3cret",
	"U":                        "token",
	"URL":                      "https://files.example/data.csv",
	"USER":                     "alice",
	"USR":                      "alice",
	"WH":                       "abc123",
	"X":                        "xyz",
	"Y":                        "y1",
}

// Setup prepares t to read the locations of the corpus, with the same results
// on every machine, and returns a registry that resolves their ${env:NAME}
// placeholders. It has no other resolver, so a location with another kind of
// placeholder fails to resolve, rather than reading the developer's files,
// keyring or 1Password.
//
// The golden files hold Unix paths, so Setup skips the test on Windows.
func Setup(tb testing.TB) *secret.Registry {
	tb.Helper()
	if runtime.GOOS == "windows" {
		tb.Skip("the golden files hold Unix paths")
	}

	// pgx reads these, and the files under the home directory.
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "PG") {
			tb.Setenv(name, "") // Restores the envar when the test ends.
			if err := os.Unsetenv(name); err != nil {
				tb.Fatal(err)
			}
		}
	}
	dir := tu.TempDir(tb)
	tb.Setenv("HOME", dir)
	for _, name := range []string{"PGPASSFILE", "PGSERVICEFILE"} {
		fpath := filepath.Join(dir, strings.ToLower(name))
		if err := os.WriteFile(fpath, nil, 0o600); err != nil {
			tb.Fatal(err)
		}
		tb.Setenv(name, fpath)
	}
	// Otherwise pgx uses the OS username, and whichever socket directory exists.
	tb.Setenv("PGUSER", "pguser")

	for name, val := range envars {
		tb.Setenv(name, val)
	}
	tb.Setenv("PGHOST", envars["PGHOST"])

	// For a location with no host, such as "mysql:///tmp/mysql.sock/db", dburl
	// looks for a socket, so the result would depend on the machine.
	stat := dburl.Stat
	tb.Cleanup(func() { dburl.Stat = stat })
	dburl.Stat = func(name string) (fs.FileInfo, error) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}

	reg := secret.NewRegistry()
	reg.Register("env", env.NewResolver())
	return reg
}

// ResolveFunc is the signature of driver.ResolveSourceSecrets. Package
// loccorpus takes it as an argument, because package driver imports packages
// whose tests use loccorpus.
type ResolveFunc func(context.Context, *secret.Registry, *source.Source) (*source.Source, error)

// Connect returns the entries of a driver's golden test. For each case of type
// typ, it resolves the placeholders of the case's source, and records what
// record returns for the resolved source, or the error from resolving.
func Connect(tb testing.TB, typ drivertype.Type, resolve ResolveFunc,
	record func(src *source.Source) string,
) map[string]string {
	tb.Helper()
	reg := Setup(tb)

	got := map[string]string{}
	for _, c := range Cases() {
		if c.Type != typ {
			continue
		}
		src := &source.Source{Handle: "@" + c.Name, Type: c.Type, Location: location.Parse(c.Type, c.Location)}
		src, err := resolve(context.Background(), reg, src)
		if err != nil {
			got[c.Name] = golden.ErrText(err)
			continue
		}
		got[c.Name] = record(src)
	}
	return got
}
