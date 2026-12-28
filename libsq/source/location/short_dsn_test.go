package location_test

import (
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// Check boundaries against the parsers used to connect. These calls parse
// synthetic connection strings locally and never open a database.
func TestShortForDriver_Password(t *testing.T) {
	// Keep pgx independent of the developer's connection settings.
	for _, entry := range os.Environ() {
		if name, _, ok := strings.Cut(entry, "="); ok && strings.HasPrefix(name, "PG") {
			t.Setenv(name, "")
		}
	}
	tests := []struct {
		name                string
		typ                 drivertype.Type
		loc, password, want string
	}{
		{
			"pg punctuation", drivertype.Pg,
			`application_name=report;batch=nightly host=db password=synthetic;tail&more=1`,
			"synthetic;tail&more=1", `application_name=report;batch=nightly host=db password=xxxxx`,
		},
		{
			"pg adjacent", drivertype.Pg,
			`host=db dbname='reports'password='synthetic\'/part'`,
			"synthetic'/part", `host=db dbname='reports'password=xxxxx`,
		},
		{
			"pg double quote", drivertype.Pg,
			`host=db application_name="report password=synthetic"`,
			`synthetic"`, `host=db application_name="report password=xxxxx`,
		},
		{
			"pg double quote before database", drivertype.Pg,
			`host=db password="synthetic dbname=reports application_name=worker"`,
			`"synthetic`, `host=db password=xxxxx dbname=reports application_name=worker"`,
		},
		{
			"pg escaped whitespace", drivertype.Pg,
			`host=/tmp/socket password=synthetic\ tail dbname=sq`,
			"synthetic tail", `host=/tmp/socket password=xxxxx dbname=sq`,
		},
		{
			"pg ipv6 host and at-slash user", drivertype.Pg,
			`host=::1 user=alice@/db password='synthetic horse' dbname=sakila`,
			"synthetic horse", `host=::1 user=alice@/db password=xxxxx dbname=sakila`,
		},
		{
			"pg host port and at-tcp application name", drivertype.Pg,
			`host=db.example:5432 application_name=x@tcp/y password='synthetic horse' dbname=sakila`,
			"synthetic horse", `host=db.example:5432 application_name=x@tcp/y password=xxxxx dbname=sakila`,
		},
		{
			"ado server with at-slash before quoted password", drivertype.MSSQL,
			`Server=tcp:db.example@/foo;Password="synthetic;horse";Database=sakila`,
			"synthetic;horse", `Server=tcp:xxxxx@/foo;Password=xxxxx;Database=sakila`,
		},
		{
			"ado single quote", drivertype.MSSQL,
			`Server=db;App Name='report;Password=synthetic'`,
			"synthetic'", `Server=db;App Name='report;Password=xxxxx`,
		},
		{
			"ado double quote", drivertype.MSSQL,
			`Server=db;App Name="report;Password=preview";Pwd="synthetic"";tail"`,
			`synthetic";tail`, `Server=db;App Name="report;Password=preview";Pwd=xxxxx`,
		},
		{
			"ado brace before encryption setting", drivertype.MSSQL,
			`Server=db;Password={synthetic;Encrypt=disable;App Name=demo};Database=sq`,
			"{synthetic", `Server=db;Password=xxxxx;Encrypt=disable;App Name=demo};Database=sq`,
		},
		{
			"ado named instance", drivertype.MSSQL,
			`Server=db\SQLEXPRESS;Password=synthetic;Database=reports`,
			"synthetic", `Server=db\SQLEXPRESS;Password=xxxxx;Database=reports`,
		},
		{
			"odbc braces", drivertype.MSSQL,
			`odbc:server=db;App Name={report;Password=preview};Password={synthetic}};tail}`,
			"synthetic};tail", `odbc:server=db;App Name={report;Password=preview};Password=xxxxx`,
		},
		{
			"mysql slash", drivertype.MySQL,
			`reader:synthetic/part@tcp(localhost:3306)/reports?token=hidden`,
			"synthetic/part", `reader:xxxxx@tcp(localhost:3306)/reports?token=xxxxx`,
		},
		{
			"mysql email username", drivertype.MySQL,
			`alice@example.com:synthetic/part@tcp(db:3306)/reports`,
			"synthetic/part", `alice@example.com:xxxxx@tcp(db:3306)/reports`,
		},
		{
			"mysql keyword username", drivertype.MySQL,
			`corp;user=alice:synthetic@tcp(db:3306)/reports`,
			"synthetic", `corp;user=alice:xxxxx@tcp(db:3306)/reports`,
		},
		{
			"odbc bare key", drivertype.MSSQL,
			`odbc:Server=db;Database=sq;Trusted_Connection`,
			"", `odbc:Server=db;Database=sq;Trusted_Connection`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.typ { //nolint:exhaustive // Other types fail the test.
			case drivertype.Pg:
				cfg, err := pgconn.ParseConfig("sslmode=disable " + tc.loc)
				require.NoError(t, err)
				require.Equal(t, tc.password, cfg.Password)
			case drivertype.MSSQL:
				cfg, err := msdsn.Parse(tc.loc)
				require.NoError(t, err)
				require.Equal(t, tc.password, cfg.Password)
			case drivertype.MySQL:
				cfg, err := mysql.ParseDSN(tc.loc)
				require.NoError(t, err)
				require.Equal(t, tc.password, cfg.Passwd)
			default:
				t.Fatalf("no test parser for %s", tc.typ)
			}
			for _, literal := range []bool{false, true} {
				require.Equal(t, tc.want, location.ShortForDriver(tc.loc, tc.typ, literal))
				require.NotContains(t, location.ShortForDriver(tc.loc, drivertype.None, literal), "synthetic")
				require.Equal(t, tc.want, location.RedactForDriver(tc.loc, tc.typ, literal))
				require.NotContains(t, location.RedactForDriver(tc.loc, drivertype.None, literal), "synthetic")
			}
			require.NotContains(t, location.StripSecrets(tc.loc), "synthetic")
		})
	}
}

func TestShortForDriver_Template(t *testing.T) {
	tests := []struct {
		name      string
		typ       drivertype.Type
		loc, want string
	}{
		{
			"pg leading fragment", drivertype.Pg,
			`${env:PG_DSN} sslmode=disable`, `${env:PG_DSN} sslmode=disable`,
		},
		{
			"pg trailing fragment", drivertype.Pg,
			`host=${env:PGHOST} ${env:PGOPTS}`, `host=${env:PGHOST} ${env:PGOPTS}`,
		},
		{
			"pg fragment before password", drivertype.Pg,
			`host=db ${env:PGOPTS} password=synthetic`, `host=db ${env:PGOPTS} password=xxxxx`,
		},
		{
			"pg URL with query", drivertype.Pg,
			`${env:DATABASE_URL}?sslmode=require&password=synthetic`,
			`${env:DATABASE_URL}?sslmode=require&password=xxxxx`,
		},
		{
			"odbc fragment", drivertype.MSSQL,
			`odbc:${env:ODBC_DSN}`, `odbc:${env:ODBC_DSN}`,
		},
		{
			"odbc fragment before password", drivertype.MSSQL,
			`odbc:${env:ODBC_DSN};Password=synthetic`, `odbc:${env:ODBC_DSN};Password=xxxxx`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, location.ShortForDriver(tc.loc, tc.typ, false))
		})
	}
}
