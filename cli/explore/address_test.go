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
