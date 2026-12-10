package main

import (
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

func TestLiteral(t *testing.T) {
	ts := time.Date(2006, 2, 15, 4, 34, 33, 0, time.UTC)
	testCases := []struct {
		typ  string
		v    any
		want string
	}{
		{"INT", nil, "NULL"},
		{"ARRAY<STRING>", nil, "NULL"},
		{"BOOLEAN", true, "true"},
		{"BOOLEAN", false, "false"},
		{"INT", int64(16049), "16049"},
		{"SMALLINT", int64(-3), "-3"},
		{"DECIMAL(5,2)", "2.99", "2.99"},
		{"VARCHAR(45)", "PENELOPE", "'PENELOPE'"},
		{"VARCHAR(50)", "O'Brien", `'O\'Brien'`},
		{"STRING", `a\b`, `'a\\b'`},
		{"VARCHAR(50)", "A Coruña (La Coruña)", "'A Coruña (La Coruña)'"},
		{"VARCHAR(50)", "", "''"},
		{"CHAR(20)", "English", "'English'"},
		{"BINARY", []byte{0x89, 0x50, 0x4e}, "X'89504E'"},
		{"ARRAY<STRING>", "Deleted Scenes,Behind the Scenes", "split('Deleted Scenes,Behind the Scenes', ',')"},
		{"ARRAY<STRING>", "", "CAST(array() AS ARRAY<STRING>)"},
		{"TIMESTAMP_NTZ", ts, "TIMESTAMP_NTZ'2006-02-15 04:34:33'"},
		{"TIMESTAMP_NTZ", ts.Add(500 * time.Millisecond), "TIMESTAMP_NTZ'2006-02-15 04:34:33.5'"},
	}
	for _, tc := range testCases {
		got, err := literal(tc.typ, tc.v)
		require.NoError(t, err, "%s %v", tc.typ, tc.v)
		require.Equal(t, tc.want, got)
	}

	for _, bad := range []struct {
		typ string
		v   any
	}{
		{"INT", "12"},
		{"DECIMAL(5,2)", "1e5"},
		{"BOOLEAN", int64(1)},
		{"BINARY", "x"},
		{"MAP<STRING,STRING>", "x"},
	} {
		_, err := literal(bad.typ, bad.v)
		require.Error(t, err, "%s %v", bad.typ, bad.v)
	}
}

// TestMySQLDSN checks that the location's query parameters, such as tls,
// reach the DSN, and that the generator's own settings override them.
func TestMySQLDSN(t *testing.T) {
	dsn, err := mysqlDSN("mysql://sakila:p_ssW0rd@localhost:3306/sakila?tls=true&parseTime=false&time_zone=x")
	require.NoError(t, err)
	cfg, err := mysql.ParseDSN(dsn)
	require.NoError(t, err)
	require.Equal(t, "true", cfg.TLSConfig)
	require.True(t, cfg.ParseTime)
	require.Equal(t, time.UTC, cfg.Loc)
	require.Equal(t, "'+00:00'", cfg.Params["time_zone"])
	require.Equal(t, "localhost:3306", cfg.Addr)
	require.Equal(t, "sakila", cfg.DBName)

	_, err = mysqlDSN("mysql://sakila:p_ssW0rd@localhost:3306/sakila?tls=bogus")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "p_ssW0rd")
}
