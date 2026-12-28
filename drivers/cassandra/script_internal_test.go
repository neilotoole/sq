package cassandra

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUseKeyspace(t *testing.T) {
	for cql, want := range map[string]string{
		"USE shop":                       "shop",
		"use Shop;":                      "shop",
		"-- a\nUSE /* b */ shop -- c\n;": "shop",
		`USE "Shop";;`:                   "Shop",
		`USE "a;""b"`:                    `a;"b`,

		"USE":                       "",
		"USE a b":                   "",
		"USE a; USE b":              "",
		"USE 'a'":                   "",
		"USE ?":                     "",
		`USE ""`:                    "",
		`USE "a`:                    "",
		"USER a":                    "",
		"SELECT use FROM t":         "",
		"INSERT INTO use VALUES ()": "",
		"":                          "",
	} {
		got, ok := useKeyspace(cql)
		require.Equal(t, want != "", ok, cql)
		if ok {
			require.Equal(t, want, got, cql)
		}
	}
}
