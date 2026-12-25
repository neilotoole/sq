package sakila_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestSQLEmbedded verifies that the embedded SQL handles are exactly SQLite and
// DuckDB, and that IsSQLEmbedded agrees with both SQLEmbedded and
// SQLAllExternal.
func TestSQLEmbedded(t *testing.T) {
	t.Parallel()

	require.Equal(t, []string{sakila.SL3, sakila.Duck}, sakila.SQLEmbedded())

	for _, h := range sakila.SQLEmbedded() {
		assert.True(t, sakila.IsSQLEmbedded(h), "%s should be embedded", h)
	}
	// Every external SQL source (including rqlite, which is SQLite-backed but
	// reached over the network) must NOT be classified as embedded.
	for _, h := range sakila.SQLAllExternal() {
		assert.False(t, sakila.IsSQLEmbedded(h), "%s should not be embedded", h)
	}
	assert.False(t, sakila.IsSQLEmbedded(sakila.RQ), "rqlite is external, not embedded")
	// A non-SQL embedded source (CSV) is file-based but not a SQL driver, so it
	// is not an embedded SQL source.
	assert.False(t, sakila.IsSQLEmbedded(sakila.CSVActor), "CSV is not a SQL source")
}

// TestSQLPartition guards that SQLEmbedded and SQLAllExternal exactly partition
// SQLAll. Adding an engine to SQLAll without classifying it in one of the two
// partition lists is then caught here instead of silently misclassifying it.
func TestSQLPartition(t *testing.T) {
	t.Parallel()

	partition := append(append([]string{}, sakila.SQLEmbedded()...), sakila.SQLAllExternal()...)
	require.ElementsMatch(t, sakila.SQLAll(), partition,
		"SQLEmbedded() + SQLAllExternal() must partition SQLAll()")
}

// TestVersionless pins the handles whose engine has no server version. The
// shared tests require a valid version for every other handle, so adding one
// here turns those checks off for it.
func TestVersionless(t *testing.T) {
	t.Parallel()

	require.Equal(t, []string{sakila.BQ}, sakila.Versionless())
}

// TestCrossSourceDests asserts the cross-source pairing invariants that keep
// the test matrix at {embedded}x{target} + self-inserts (see gh #964).
func TestCrossSourceDests(t *testing.T) {
	t.Parallel()

	// Embedded origins pair with every engine.
	for _, origin := range sakila.SQLEmbedded() {
		assert.Equal(t, sakila.SQLAll(), sakila.CrossSourceDests(origin),
			"embedded origin %s should pair with all of SQLAll", origin)
	}

	// External origins pair with exactly the embedded sources plus themselves.
	for _, origin := range sakila.SQLAll() {
		if sakila.IsSQLEmbedded(origin) {
			continue
		}
		dests := sakila.CrossSourceDests(origin)
		assert.ElementsMatch(t, append(sakila.SQLEmbedded(), origin), dests,
			"external origin %s should pair with embedded sources + itself", origin)
	}

	// Whole-matrix invariants over SQLAll x CrossSourceDests.
	var sawExternalAsOrigin, sawExternalAsDest bool
	for _, origin := range sakila.SQLAll() {
		for _, dest := range sakila.CrossSourceDests(origin) {
			// No external x external CROSS pair (the O(N^2) cells #964 drops).
			if !sakila.IsSQLEmbedded(origin) && !sakila.IsSQLEmbedded(dest) {
				assert.Equal(t, origin, dest,
					"external pair %s->%s must be a self-insert, not a cross pair", origin, dest)
			}
			// Every external engine is exercised against an embedded source in
			// both directions (origin and dest), preserving per-engine coverage.
			if !sakila.IsSQLEmbedded(origin) && sakila.IsSQLEmbedded(dest) {
				sawExternalAsOrigin = true
			}
			if sakila.IsSQLEmbedded(origin) && !sakila.IsSQLEmbedded(dest) {
				sawExternalAsDest = true
			}
		}
	}
	assert.True(t, sawExternalAsOrigin, "external engines should appear as origin paired with embedded")
	assert.True(t, sawExternalAsDest, "external engines should appear as dest paired with embedded")

	// The external self-insert diagonal is retained for every external engine.
	for _, h := range sakila.SQLAll() {
		if sakila.IsSQLEmbedded(h) {
			continue
		}
		assert.True(t, slices.Contains(sakila.CrossSourceDests(h), h),
			"external self-insert %s->%s should be retained", h, h)
	}
}

// TestSakila_SQL is a sanity check for Sakila SQL test sources.
func TestSakila_SQL(t *testing.T) { //nolint:tparallel
	// Verify that the latest-version aliases are as expected
	require.Equal(t, "@sakila_pg", sakila.Pg)
	require.Equal(t, "@sakila_my", sakila.My)
	require.Equal(t, "@sakila_maria", sakila.Maria)
	require.Equal(t, "@sakila_ms", sakila.MS)
	require.Equal(t, "@sakila_ch", sakila.CH)
	require.Equal(t, "@sakila_or", sakila.Ora)
	require.Equal(t, "@sakila_rq", sakila.RQ)
	require.Equal(t, "@sakila_bq", sakila.BQ)

	handles := sakila.SQLAll()
	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			sink, err := th.QuerySQL(src, nil, "SELECT * FROM actor")
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))
		})
	}
}

// TestSakila_XLSX is a sanity check for Sakila XLSX test sources.
func TestSakila_XLSX(t *testing.T) {
	handles := []string{sakila.XLSXSubset, sakila.XLSX}

	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM actor")
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))
		})
	}
}

// TestSakila_CSV is a sanity check for Sakila CSV/TSV test sources.
func TestSakila_CSV(t *testing.T) {
	t.Parallel()

	handles := []string{sakila.CSVActor, sakila.CSVActorNoHeader, sakila.TSVActor, sakila.TSVActorNoHeader}
	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			// Note table "data" instead of "actor", because CSV is monotable
			sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))
		})
	}
}
