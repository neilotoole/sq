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
			"pg escaped whitespace", drivertype.Pg,
			`host=/tmp/socket password=synthetic\ tail dbname=sq`,
			"synthetic tail", `host=/tmp/socket password=xxxxx dbname=sq`,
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
			}
		})
	}
}
