//nolint:lll
package mysql

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

// Export for testing.
var (
	KindFromDBTypeName     = kindFromDBTypeName
	GetTableRowCountsBatch = getTableRowCountsBatch
)

func TestPlaceholders(t *testing.T) {
	testCases := []struct {
		numCols int
		numRows int
		want    string
	}{
		{numCols: 0, numRows: 0, want: ""},
		{numCols: 1, numRows: 1, want: "(?)"},
		{numCols: 2, numRows: 1, want: "(?, ?)"},
		{numCols: 1, numRows: 2, want: "(?), (?)"},
		{numCols: 2, numRows: 2, want: "(?, ?), (?, ?)"},
	}

	for _, tc := range testCases {
		got := placeholders(tc.numCols, tc.numRows)
		require.Equal(t, tc.want, got)
	}
}

func TestHasErrCode(t *testing.T) {
	var err error
	err = &mysql.MySQLError{
		Number:  1146,
		Message: "I'm not here",
	}

	require.True(t, hasErrCode(err, errNumTableNotExist))

	// Test that a wrapped error works
	err = errw(err)
	require.True(t, hasErrCode(err, errNumTableNotExist))
}

func TestDSNFromLocation(t *testing.T) {
	testCases := []struct {
		loc       string
		parseTime bool
		wantDSN   string
		wantErr   bool
	}{
		{
			loc:     "mysql://sakila:p_ssW0rd@localhost:3306/sqtest",
			wantDSN: "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest",
		},
		{
			loc:       "mysql://sakila:p_ssW0rd@localhost:3306/sqtest",
			wantDSN:   "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?parseTime=true",
			parseTime: true,
		},
		{
			loc:       "mysql://sakila:p_ssW0rd@localhost:3306/sqtest?parseTime=true",
			wantDSN:   "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?parseTime=true",
			parseTime: true,
		},
		{
			loc:     "mysql://sakila:p_ssW0rd@localhost:3306/sqtest?allowOldPasswords=true",
			wantDSN: "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?allowOldPasswords=true",
		},
		{
			loc:       "mysql://sakila:p_ssW0rd@localhost:3306/sqtest?allowOldPasswords=true",
			wantDSN:   "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?allowOldPasswords=true&parseTime=true",
			parseTime: true,
		},
		{
			loc:     "mysql://sakila:p_ssW0rd@localhost:3306/sqtest?allowOldPasswords=true",
			wantDSN: "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?allowOldPasswords=true",
		},
		{
			loc:     "mysql://sakila:p_ssW0rd@localhost:3306/sqtest?allowCleartextPasswords=true&allowOldPasswords=true",
			wantDSN: "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?allowCleartextPasswords=true&allowOldPasswords=true",
		},
		{
			loc:       "mysql://sakila:p_ssW0rd@localhost:3306/sqtest?parseTime=true&allowCleartextPasswords=true&allowOldPasswords=true",
			wantDSN:   "sakila:p_ssW0rd@tcp(localhost:3306)/sqtest?allowCleartextPasswords=true&allowOldPasswords=true&parseTime=true",
			parseTime: true,
		},
		{
			// Wrong scheme: not a mysql:// location.
			loc:     "postgres://sakila:p_ssW0rd@localhost:5432/sqtest",
			wantErr: true,
		},
		{
			// Too short: prefix matches but there's nothing after it.
			loc:     "mysql://",
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc, tc.parseTime), func(t *testing.T) {
			src := &source.Source{
				Handle:   "@testhandle",
				Type:     drivertype.MySQL,
				Location: tc.loc,
			}

			gotDSN, gotErr := dsnFromLocation(src, tc.parseTime)
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.NoError(t, gotErr)
			require.Equal(t, tc.wantDSN, gotDSN)
		})
	}
}

func TestParseServerVersion(t *testing.T) {
	testCases := []struct {
		raw         string
		want        string
		wantMariaDB bool
		wantErr     bool
	}{
		{raw: "8.0.36-0ubuntu0.22.04.1", want: "v8.0.36"},
		{raw: "5.7.44", want: "v5.7.44"},
		{raw: "5.7", want: "v5.7.0"},
		{raw: "8.4.0", want: "v8.4.0"},
		{raw: "9.7.1", want: "v9.7.1"},
		{raw: "5.5.5-10.6.4-MariaDB", want: "v10.6.4", wantMariaDB: true},                     // MariaDB replication sentinel
		{raw: "10.11.2-MariaDB-1:10.11.2+maria~ubu2204", want: "v10.11.2", wantMariaDB: true}, // modern MariaDB, no sentinel
		{raw: "12.3.4-MariaDB-ubu2404", want: "v12.3.4", wantMariaDB: true},
		{raw: "5.5.5-0ubuntu0.14.04.1", want: "v5.5.5"}, // real MySQL 5.5.5: sentinel NOT stripped (no "MariaDB")
		{raw: "5.5.5-log", want: "v5.5.5"},              // real MySQL 5.5.5 with suffix
		{raw: "10.0.0", want: "v10.0.0"},                // a future MySQL 10: not MariaDB
		{raw: "12.1.0-log", want: "v12.1.0"},            // a future MySQL 12: not MariaDB
		{raw: "not-a-version", wantErr: true},
		{raw: "", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.raw, func(t *testing.T) {
			require.Equal(t, tc.wantMariaDB, IsMariaDB(tc.raw))
			got, err := parseServerVersion(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, serverVersion{semver: tc.want, mariaDB: tc.wantMariaDB}, got)
		})
	}
}

func TestSupportsCastAsDouble(t *testing.T) {
	testCases := []struct {
		v    string
		want bool
	}{
		{v: "", want: false},         // version unknown -> safe fallback
		{v: "bogus", want: false},    // invalid -> safe fallback
		{v: "v5.6.51", want: false},  // MySQL, pre-8.0.17
		{v: "v5.7.44", want: false},  // MySQL, pre-8.0.17
		{v: "v8.0.16", want: false},  // MySQL, just below threshold
		{v: "v8.0.17", want: true},   // MySQL, at threshold
		{v: "v8.0.36", want: true},   // MySQL
		{v: "v9.0.0", want: true},    // MySQL
		{v: "v10.3.39", want: false}, // MariaDB, pre-10.4.0
		{v: "v10.4.0", want: true},   // MariaDB, at threshold
		{v: "v10.6.4", want: true},   // MariaDB
		{v: "v11.2.2", want: true},   // MariaDB
	}

	for _, tc := range testCases {
		t.Run(tc.v, func(t *testing.T) {
			require.Equal(t, tc.want, supportsCastAsDouble(tc.v))
		})
	}
}

func TestSupportsRenameColumn(t *testing.T) {
	my := func(v string) serverVersion { return serverVersion{semver: v} }
	maria := func(v string) serverVersion { return serverVersion{semver: v, mariaDB: true} }
	testCases := []struct {
		srv  serverVersion
		want bool
	}{
		{srv: serverVersion{}, want: false}, // version unknown -> safe fallback
		{srv: my("bogus"), want: false},     // invalid -> safe fallback
		{srv: my("v5.6.51"), want: false},
		{srv: my("v5.7.44"), want: false},
		{srv: my("v8.0.0"), want: true}, // MySQL, at threshold
		{srv: my("v8.0.36"), want: true},
		{srv: my("v9.0.0"), want: true},
		{srv: my("v10.3.0"), want: true}, // a future MySQL 10, not MariaDB
		{srv: maria(""), want: false},    // MariaDB, version unknown
		{srv: maria("v10.3.39"), want: false},
		{srv: maria("v10.5.1"), want: false}, // MariaDB, just below threshold
		{srv: maria("v10.5.2"), want: true},  // MariaDB, at threshold
		{srv: maria("v10.6.4"), want: true},
		{srv: maria("v11.2.2"), want: true},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("%s_mariadb=%v", tc.srv.semver, tc.srv.mariaDB), func(t *testing.T) {
			require.Equal(t, tc.want, supportsRenameColumn(tc.srv))
		})
	}
}

func TestColumnDefault(t *testing.T) {
	str := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	my := serverVersion{semver: "v9.7.1"}
	maria := serverVersion{semver: "v12.3.4", mariaDB: true}
	testCases := []struct {
		name string
		def  sql.NullString
		srv  serverVersion
		want string
	}{
		{name: "mysql_no_default", def: sql.NullString{}, srv: my, want: ""},
		// On MySQL, a string default of 'NULL' is reported unquoted.
		{name: "mysql_string_NULL", def: str("NULL"), srv: my, want: "NULL"},
		{name: "mysql_literal", def: str("7"), srv: my, want: "7"},
		// A future MySQL 10 is still MySQL: its version string doesn't name MariaDB.
		{name: "mysql_10_string_NULL", def: str("NULL"), srv: serverVersion{semver: "v10.0.0"}, want: "NULL"},
		{name: "mariadb_no_default_not_null", def: sql.NullString{}, srv: maria, want: ""},
		{name: "mariadb_no_default_nullable", def: str("NULL"), srv: maria, want: ""},
		{
			name: "mariadb_10_no_default_nullable", def: str("NULL"),
			srv: serverVersion{semver: "v10.11.20", mariaDB: true}, want: "",
		},
		{name: "mariadb_string_NULL", def: str("'NULL'"), srv: maria, want: "'NULL'"},
		{name: "mariadb_literal", def: str("7"), srv: maria, want: "7"},
		{name: "mariadb_expr", def: str("current_timestamp()"), srv: maria, want: "current_timestamp()"},
		// Before 10.2.7, MariaDB reports a string default unquoted, so NULL
		// is the string default 'NULL'.
		{
			name: "mariadb_10_2_6_string_NULL", def: str("NULL"),
			srv: serverVersion{semver: "v10.2.6", mariaDB: true}, want: "NULL",
		},
		{
			name: "mariadb_10_2_7_no_default_nullable", def: str("NULL"),
			srv: serverVersion{semver: "v10.2.7", mariaDB: true}, want: "",
		},
		{name: "unknown_version", def: str("NULL"), srv: serverVersion{}, want: "NULL"},
		{name: "mariadb_unknown_version", def: str("NULL"), srv: serverVersion{mariaDB: true}, want: "NULL"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, columnDefault(tc.def, tc.srv))
		})
	}
}
