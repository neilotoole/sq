package explore

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAddress(t *testing.T) {
	for _, handle := range []string{"@group/sakila", ""} {
		for _, table := range []string{"actor", "0", "007bond", "odd name", "a.b", `a"b\c`, " 表 ", "a\tb"} {
			addr := Address(handle, table)
			h, name, err := ParseAddress(addr)
			require.NoError(t, err, addr)
			require.Equal(t, handle, h)
			require.Equal(t, table, name)
		}
	}
	for _, arg := range []string{"", "actor", "@src.", "@src.a.b", "bad.actor", `.""`, `."a"."b"`, `."\q"`, ".a | .b"} {
		_, _, err := ParseAddress(arg)
		require.Error(t, err, arg)
	}
}

// TestParseAddress_OmitsPassword checks that an error doesn't show the password of a location that's
// typed in place of a table. A period in the password doesn't matter.
func TestParseAddress_OmitsPassword(t *testing.T) {
	for _, arg := range []string{
		"@h.alice:hunter2@db",
		"postgres://alice:hunter2@db.example.com/d",
		"postgres://alice:hunter2.x@db/d",
		"alice:hunter2@db.example.com/d",
		"x.duckdb?s3_secret_access_key=hunter2",
	} {
		_, _, err := ParseAddress(arg)
		require.ErrorContains(t, err, "must be a name, not a location", arg)
		require.NotContains(t, err.Error(), "hunter2", arg)
	}

	_, _, err := ParseAddress("@src.a.b")
	require.EqualError(t, err, `invalid table selector: "a.b"`)
	_, table, err := ParseAddress(`@src."alice:x@h"`)
	require.NoError(t, err)
	require.Equal(t, "alice:x@h", table)
}
