package dbxfixture

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMySQLConfig(t *testing.T) {
	const base = "mysql://sakila:p_ssW0rd@localhost:3306/sakila"

	cfg, err := MySQLConfig("X", base+"?tls=true&timeout=5s")
	require.NoError(t, err)
	require.Equal(t, "true", cfg.TLSConfig)
	require.Equal(t, 5*time.Second, cfg.Timeout)
	require.Equal(t, "'+00:00'", cfg.Params["time_zone"])
	require.Equal(t, "sakila", cfg.User)
	require.Equal(t, "p_ssW0rd", cfg.Passwd)
	require.Equal(t, "localhost:3306", cfg.Addr)
	require.Equal(t, "sakila", cfg.DBName)

	for _, loc := range []string{
		base + "?tinyInt1IsBool=true",                 // Changes how values are returned.
		base + "?tls=true&loc=America/Denver",         // Has a "/" that ParseDSN would split on.
		base + "?tls=true&connectionAttributes=a@/b",  // Could silently drop tls.
		base + "?tls=bogus",                           // Allowed, but invalid.
		"postgres://sakila:p_ssW0rd@localhost/sakila", // Not MySQL.
	} {
		_, err = MySQLConfig("X", loc)
		require.Error(t, err, loc)
		require.NotContains(t, err.Error(), "p_ssW0rd", loc)
	}
	_, err = MySQLConfig("X", base+"?tinyInt1IsBool=true")
	require.ErrorContains(t, err, "{tinyInt1IsBool}")
}
