package bqfixture

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/sakila"
)

func TestLoadSakila(t *testing.T) {
	sak, err := loadSakila()
	require.NoError(t, err)
	require.Equal(t, sakila.AllTbls(), created(t, "TABLE", sak.tables))
	require.Equal(t, sakila.AllViews(), created(t, "VIEW", sak.views))
	require.Equal(t, sakila.AllTbls(), slices.Sorted(maps.Keys(sak.data)))

	rows := 0
	for _, gz := range sak.data {
		rows += strings.Count(gunzip(t, gz), "\n")
	}
	require.Equal(t, 47273, rows)

	for _, s := range sak.tables {
		require.Contains(t, s, "PRIMARY KEY (")
		require.Contains(t, s, ") NOT ENFORCED\n")
	}
	fks := strings.Join(sak.constraints, "\n")
	require.Equal(t, 22, strings.Count(fks, "FOREIGN KEY"))
	require.Equal(t, 22, strings.Count(fks, "NOT ENFORCED"))
}

func TestLoadSakila_Hash(t *testing.T) {
	first, err := loadSakila()
	require.NoError(t, err)
	second, err := loadSakila()
	require.NoError(t, err)
	require.Regexp(t, `^[0-9a-f]{8}$`, first.hash)
	require.Equal(t, first.hash, second.hash)
}

// created returns the names of the tables or views that stmts create, sorted.
func created(t *testing.T, typ string, stmts []string) []string {
	t.Helper()
	re := regexp.MustCompile(`^CREATE ` + typ + ` (\w+) `)
	var names []string
	for _, s := range stmts {
		m := re.FindStringSubmatch(s)
		require.NotNil(t, m, s)
		names = append(names, m[1])
	}
	slices.Sort(names)
	return names
}
