package dbxfixture

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMySQLConfig(t *testing.T) {
	const base = "mysql://sakila:p_ssW0rd@localhost:3306/sakila"

	cfg, err := MySQLConfig("X", base)
	require.NoError(t, err)
	require.Equal(t, "sakila", cfg.User)
	require.Equal(t, "p_ssW0rd", cfg.Passwd)
	require.Equal(t, "localhost:3306", cfg.Addr)
	require.Equal(t, "sakila", cfg.DBName)
	require.Equal(t, "'+00:00'", cfg.Params["time_zone"])

	for _, loc := range []string{
		base + "?tls=true", // Would otherwise be silently dropped.
		base + "?",
		base + "#x",
		"mysql://sakila:3306?secret-suffix@localhost/sakila", // An unescaped "?" in the password.
		"postgres://sakila:p_ssW0rd@localhost/sakila",
	} {
		_, err = MySQLConfig("X", loc)
		require.Error(t, err, loc)
		require.NotContains(t, err.Error(), "p_ssW0rd", loc)
		require.NotContains(t, err.Error(), "secret", loc)
	}
}
