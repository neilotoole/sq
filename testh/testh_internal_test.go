package testh

import (
	"flag"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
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

// TestExternalSkipReason verifies that an external test source is unavailable
// under -short even when its envar is set, so that go test -short never
// reaches the container-backed databases. See gh #1596.
func TestExternalSkipReason(t *testing.T) {
	const envar = "SQ_TEST_SRC__SAKILA_PG"

	t.Setenv(envar, "postgres://sakila:p_ssW0rd@localhost:1/sakila")
	require.Empty(t, externalSkipReason(sakila.Pg, false))
	require.Contains(t, externalSkipReason(sakila.Pg, true), "-short")

	t.Setenv(envar, " ")
	require.Contains(t, externalSkipReason(sakila.Pg, false), envar)
	require.Contains(t, externalSkipReason(sakila.Pg, true), "-short")

	// Embedded and file-based sources are always available.
	for _, handle := range []string{sakila.SL3, sakila.Duck, sakila.CSVActor} {
		require.Empty(t, externalSkipReason(handle, false), handle)
		require.Empty(t, externalSkipReason(handle, true), handle)
	}
}

// TestHelper_Short verifies that Helper.Source, Helper.SourceConfigured and
// Helper.SourceSkipReason treat an external source as unavailable under
// -short, even when its envar is set, and that Helper.Source skips the test.
// See gh #1596.
func TestHelper_Short(t *testing.T) {
	// Configure @sakila_pg. The test never connects to it, so the DSN only
	// needs to be non-empty; the closed port 1 keeps it from reaching a real
	// database if that ever changes.
	t.Setenv("SQ_TEST_SRC__SAKILA_PG", "postgres://sakila:p_ssW0rd@localhost:1/sakila")
	// Use the in-repo test config, which defines @sakila_pg: a custom config
	// named by the envar might not.
	t.Setenv(proj.EnvTestConfigFile, "")
	// Helper.Source would otherwise connect to the source.
	t.Setenv(envDiffDB, "false")
	t.Setenv(envScratchSweep, "false")

	setShort := func(v bool) {
		require.NoError(t, flag.Set("test.short", strconv.FormatBool(v)))
	}
	wasShort := testing.Short()
	t.Cleanup(func() { setShort(wasShort) })

	// sourceSkipped reports whether Helper.Source skipped the test for handle.
	// It runs in a subtest because Helper.Source skips via t.Skipf.
	sourceSkipped := func(handle string) bool {
		var subT *testing.T
		t.Run(handle, func(t *testing.T) {
			subT = t
			src := New(t).Source(handle)
			require.Equal(t, handle, src.Handle)
		})
		require.False(t, subT.Failed())
		return subT.Skipped()
	}

	th := New(t)

	setShort(false)
	require.True(t, th.SourceConfigured(sakila.Pg))
	require.Empty(t, th.SourceSkipReason(sakila.Pg))
	require.False(t, sourceSkipped(sakila.Pg))

	setShort(true)
	require.False(t, th.SourceConfigured(sakila.Pg))
	require.Contains(t, th.SourceSkipReason(sakila.Pg), "-short")
	require.True(t, sourceSkipped(sakila.Pg))
	require.True(t, th.SourceConfigured(sakila.SL3))
	require.False(t, sourceSkipped(sakila.SL3))
}

// TestStaleScratchTableQuery_Databricks checks that the Databricks sweep
// query runs on @sakila_dbx. The sweep logs its errors rather than failing,
// so a broken query would otherwise go unnoticed.
func TestStaleScratchTableQuery_Databricks(t *testing.T) {
	th := New(t)
	src := th.Source(sakila.DBX)
	query := staleScratchTableQuery(drivertype.Databricks)
	require.NotEmpty(t, query)

	rows, err := th.OpenDB(src).QueryContext(th.Context, query)
	require.NoError(t, dbxfixture.Redact(err))
	t.Cleanup(func() { require.NoError(t, rows.Close()) })
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
	}
	require.NoError(t, dbxfixture.Redact(rows.Err()))
}

func TestIsDBXRunCatalog(t *testing.T) {
	testCases := []struct {
		catalog string
		want    bool
	}{
		{catalog: "sq_test_run_1a2b3c4d_123", want: true},
		{catalog: "sq_test_run_gh12345_1", want: true},
		{catalog: "sq_test_dev_alice", want: false},
		{catalog: "sq_test_runner", want: false},
		{catalog: "main", want: false},
		{catalog: "", want: false},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.catalog, tc.want), func(t *testing.T) {
			require.Equal(t, tc.want, isDBXRunCatalog(tc.catalog))
		})
	}
}
