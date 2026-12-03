package testh

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
)

// TestScratchTableNamePatterns verifies the name patterns that DiffDB and the
// stale scratch-table sweep rely on. The sweep drops tables, so it is vital
// that staleScratchTableNameRe matches only harness-generated names: it must
// match every stringz.UniqTableName result, and must never match a sakila
// table or view name.
func TestScratchTableNamePatterns(t *testing.T) {
	for i := 0; i < 100; i++ {
		name := stringz.UniqTableName("actor")
		require.True(t, isScratchTableName(name), "UniqTableName %q", name)
		require.True(t, staleScratchTableNameRe.MatchString(name), "UniqTableName %q", name)

		// Oracle stores unquoted identifiers upper-case.
		upper := strings.ToUpper(name)
		require.True(t, isScratchTableName(upper), "upper-cased %q", upper)
		require.True(t, staleScratchTableNameRe.MatchString(upper), "upper-cased %q", upper)

		// UniqSuffix names (single underscore) are matched by the broad
		// DiffDB pattern, but deliberately NOT by the sweep pattern.
		suffixed := stringz.UniqSuffix("test_tbl")
		require.True(t, isScratchTableName(suffixed), "UniqSuffix %q", suffixed)
		require.False(t, staleScratchTableNameRe.MatchString(suffixed), "UniqSuffix %q", suffixed)
	}

	// Uniq8 guarantees a leading letter, so a digit-leading suffix is not
	// harness-generated and must not match either pattern.
	digitLeading := []string{"actor__2abcdefg", "actor_23456892", "ACTOR__2ABCDEFG"}
	for _, name := range digitLeading {
		require.False(t, isScratchTableName(name), "digit-leading %q", name)
		require.False(t, staleScratchTableNameRe.MatchString(name), "digit-leading %q", name)
	}

	stable := sakila.AllTblsViews()
	stable = append(stable, "sales_by_film_category", "actor_info", "type_test")
	for _, name := range stable {
		require.False(t, isScratchTableName(name), "stable name %q", name)
		require.False(t, staleScratchTableNameRe.MatchString(name), "stable name %q", name)
		upper := strings.ToUpper(name)
		require.False(t, isScratchTableName(upper), "stable name %q", upper)
		require.False(t, staleScratchTableNameRe.MatchString(upper), "stable name %q", upper)
	}
}

// TestIsSakilaDB verifies the check that stops the stale scratch-table
// sweep from dropping tables in a database that isn't a sakila fixture.
func TestIsSakilaDB(t *testing.T) {
	testCases := []struct {
		handle string
		want   bool
	}{
		{handle: sakila.SL3, want: true},
		{handle: sakila.Duck, want: true},
		// misc.db is a copy of sakila with extra tables.
		{handle: testsrc.MiscDB, want: true},
		{handle: testsrc.EmptyDB, want: false},
		{handle: testsrc.BlobDB, want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			th := New(t)
			src := th.Source(tc.handle)
			got, err := isSakilaDB(th.Context, th.SQLDriverFor(src), th.OpenDB(src))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestSweepStaleScratchTables_OffByDefault verifies that the sweep does
// nothing unless SQ_TEST_SCRATCH_SWEEP is true. The source is never
// opened: with the sweep off, sweepStaleScratchTables returns before it
// registers the handle in scratchSweeps.
func TestSweepStaleScratchTables_OffByDefault(t *testing.T) {
	for _, val := range []string{"", "false", "0", "not-a-bool"} {
		t.Run("envar="+val, func(t *testing.T) {
			t.Setenv(envScratchSweep, val)
			th := New(t)
			src := &source.Source{
				Handle:   "@sweep_off_" + stringz.Uniq8(),
				Type:     drivertype.MySQL,
				Location: "mysql://sakila:p_ssW0rd@localhost:1/sakila",
			}
			th.sweepStaleScratchTables(src)
			_, registered := scratchSweeps.Load(src.Handle)
			require.False(t, registered, "sweep ran with %s=%q", envScratchSweep, val)
		})
	}
}

// TestSweepDropsSelected verifies the Go-side check that keeps the Oracle
// sweep from passing a lower-case name to Oracle's upper-casing DropTable,
// which would drop a different table. Other backends drop the name as given.
func TestSweepDropsSelected(t *testing.T) {
	testCases := []struct {
		typ  drivertype.Type
		name string
		want bool
	}{
		{typ: drivertype.Oracle, name: "ACTOR__ABCDEFGH", want: true},
		{typ: drivertype.Oracle, name: "actor__abcdefgh", want: false},
		{typ: drivertype.Oracle, name: "Actor__ABCDEFGH", want: false},
		{typ: drivertype.MySQL, name: "actor__abcdefgh", want: true},
		{typ: drivertype.MySQL, name: "ACTOR__ABCDEFGH", want: true},
		{typ: drivertype.MSSQL, name: "actor__abcdefgh", want: true},
		{typ: drivertype.ClickHouse, name: "actor__abcdefgh", want: true},
	}

	for _, tc := range testCases {
		t.Run(string(tc.typ)+"/"+tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sweepDropsSelected(tc.typ, tc.name))
		})
	}
}
