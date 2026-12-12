package dbxfixture

import (
	"regexp"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMarkerRoundTrip(t *testing.T) {
	since := time.Unix(1796800000, 0).UTC()
	m := parseMarker(buildingComment(since))
	require.Equal(t, markerBuilding, m.state)
	require.True(t, since.Equal(m.since))
	require.Equal(t, "sq test fixture: building since=1796800000", buildingComment(since))

	m = parseMarker(completeComment("3fa9c2e1"))
	require.Equal(t, markerComplete, m.state)
	require.Equal(t, "3fa9c2e1", m.hash)
	require.Equal(t, "sq test fixture: complete sha256=3fa9c2e1", completeComment("3fa9c2e1"))
}

func TestParseMarkerNotOurs(t *testing.T) {
	for _, comment := range []string{
		"",
		"sq test fixture:",
		"sq test fixture: building",
		"sq test fixture: building since=",
		"sq test fixture: building since=abc",
		"sq test fixture: complete",
		"sq test fixture: complete sha256=XYZ",
		"sq test fixture: complete sha256=3FA9C2E1",
		"sq test fixture: complete sha256=3fa9c2e",
		"sq test fixture: complete sha256=3fa9c2e1 extra",
		"x sq test fixture: complete sha256=3fa9c2e1",
		"sq test fixture: complete sha256=3fa9c2e1\n",
		"Sakila, loaded by hand",
	} {
		require.Equal(t, markerNone, parseMarker(comment).state, "%q", comment)
	}
}

func TestSQLHash(t *testing.T) {
	names := []string{"b.sql", "a.sql"}
	fsys := fstest.MapFS{
		"a.sql": {Data: []byte("CREATE TABLE a (id INT);")},
		"b.sql": {Data: []byte("CREATE TABLE b (id INT);")},
	}

	h1, err := sqlHash(1, fsys, names)
	require.NoError(t, err)
	require.Regexp(t, regexp.MustCompile(`^[0-9a-f]{8}$`), h1)

	h2, err := sqlHash(1, fsys, []string{"a.sql", "b.sql"})
	require.NoError(t, err)
	require.Equal(t, h1, h2, "name order must not matter")

	hv, err := sqlHash(2, fsys, names)
	require.NoError(t, err)
	require.NotEqual(t, h1, hv, "version must change the hash")

	changed := fstest.MapFS{
		"a.sql": {Data: []byte("CREATE TABLE a (id BIGINT);")},
		"b.sql": fsys["b.sql"],
	}
	hc, err := sqlHash(1, changed, names)
	require.NoError(t, err)
	require.NotEqual(t, h1, hc, "content must change the hash")

	renamed := fstest.MapFS{
		"a2.sql": fsys["a.sql"],
		"b.sql":  fsys["b.sql"],
	}
	hr, err := sqlHash(1, renamed, []string{"a2.sql", "b.sql"})
	require.NoError(t, err)
	require.NotEqual(t, h1, hr, "a rename must change the hash")

	_, err = sqlHash(1, fsys, []string{"missing.sql"})
	require.Error(t, err)
}
