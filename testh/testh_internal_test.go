package testh

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/bigquery/bqfixture"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/drivers/postgres"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/proj"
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
				Location: location.Parse(drivertype.MySQL, "mysql://sakila:p_ssW0rd@localhost:1/sakila"),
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

// skipRecorder is a testing.TB that records the message of its last Skipf
// call, so that a test can tell which check skipped a subtest.
type skipRecorder struct {
	testing.TB
	msg string
}

// Skipf records the message, then skips via the wrapped TB.
func (r *skipRecorder) Skipf(format string, args ...any) {
	r.msg = fmt.Sprintf(format, args...)
	r.TB.Skipf(format, args...)
}

// writeHelpers returns each of Helper's write helpers, by name, as a func
// that writes to src.
func writeHelpers() map[string]func(h *Helper, src *source.Source) {
	tblDef := schema.NewTable("t", []string{"c"}, []kind.Kind{kind.Int})
	return map[string]func(h *Helper, src *source.Source){
		"CreateTable": func(h *Helper, src *source.Source) { h.CreateTable(true, src, tblDef, []any{1}) },
		"Insert":      func(h *Helper, src *source.Source) { h.Insert(src, "t", []string{"c"}, []any{1}) },
		"CopyTable": func(h *Helper, src *source.Source) {
			h.CopyTable(true, src, tablefq.From(sakila.TblActor), tablefq.T{}, true)
		},
		"DropTable":        func(h *Helper, src *source.Source) { h.DropTable(src, tablefq.From("t")) },
		"InsertDefaultRow": func(h *Helper, src *source.Source) { h.InsertDefaultRow(src, "t") },
		"TruncateTable":    func(h *Helper, src *source.Source) { h.TruncateTable(src, "t") },
	}
}

// requireHelpersSkip runs each of helpers in a subtest, with a Helper made
// by newHelper and the source returned by getSrc, and requires that the
// helper skips the subtest with a message containing wantMsg. Nothing must
// reach src: its location names a closed port, so a helper that called the
// driver would fail the subtest rather than skip it.
func requireHelpersSkip(t *testing.T, helpers map[string]func(h *Helper, src *source.Source),
	getSrc func(h *Helper) *source.Source, wantMsg string,
) {
	t.Helper()
	for name, write := range helpers {
		rec := &skipRecorder{}
		var subT *testing.T
		t.Run(name, func(t *testing.T) {
			subT, rec.TB = t, t
			h := New(rec)
			write(h, getSrc(h))
		})
		require.False(t, subT.Failed(), name)
		require.True(t, subT.Skipped(), name)
		require.Contains(t, rec.msg, wantMsg, name)
	}
}

// enableExternalSource sets a source's envar to loc, and turns -short off,
// so that Helper.Source doesn't skip the test. It also turns off DiffDB and the
// sweep, which would connect to the source.
func enableExternalSource(t *testing.T, envar, loc string) {
	t.Helper()
	t.Setenv(envar, loc)
	t.Setenv(proj.EnvTestConfigFile, "")
	t.Setenv(envDiffDB, "false")
	t.Setenv(envScratchSweep, "false")
	wasShort := testing.Short()
	require.NoError(t, flag.Set("test.short", "false"))
	t.Cleanup(func() { require.NoError(t, flag.Set("test.short", strconv.FormatBool(wasShort))) })
}

// TestHelper_WritesNeedRunCatalog verifies that each of Helper's write
// helpers, and ExecSQL, skips the test, before it calls the driver, unless
// sakila.DBX connects to the run catalog that the fixture built: not when
// the fixture's catalog isn't a run catalog, such as a developer's pinned
// catalog, nor when the source's own catalog overrides it at connect. The
// test never connects to Databricks: it fakes the loaded sakila.DBX source
// and its catalog.
func TestHelper_WritesNeedRunCatalog(t *testing.T) {
	const dbxLoc = "databricks://token:fake@localhost:1/sql/1.0/warehouses/fake"
	const pinned, run, otherRun = "sq_test_pinned", "sq_test_run_a1", "sq_test_run_b2"
	require.False(t, dbxfixture.IsRunCatalog(pinned))
	require.True(t, dbxfixture.IsRunCatalog(run))
	require.True(t, dbxfixture.IsRunCatalog(otherRun))

	enableExternalSource(t, "SQ_TEST_SRC__SAKILA_DBX", dbxLoc)

	helpers := writeHelpers()
	helpers["ExecSQL"] = func(h *Helper, src *source.Source) { h.ExecSQL(src, "DELETE FROM t") }

	testCases := []struct {
		name string

		// ensured is the catalog that the fixture returned, locCatalog the
		// location's catalog parameter, and srcCatalog the source's own
		// Catalog field.
		ensured, locCatalog, srcCatalog string
		wantMsg                         string
	}{
		{name: "pinned", ensured: pinned, locCatalog: pinned, wantMsg: "isn't a run catalog"},
		{
			name: "source_catalog_pinned", ensured: run, locCatalog: run, srcCatalog: pinned,
			wantMsg: "connects to catalog {" + pinned + "}, which isn't a run catalog",
		},
		{
			name: "location_catalog_pinned", ensured: run, locCatalog: pinned,
			wantMsg: "connects to catalog {" + pinned + "}, which isn't a run catalog",
		},
		{
			name: "source_catalog_other_run", ensured: run, locCatalog: run, srcCatalog: otherRun,
			wantMsg: "connects to catalog {" + otherRun + "}, not the run catalog {" + run + "}",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// fakeDBX makes h hold sakila.DBX as already loaded, so that
			// h.Source doesn't call dbxfixture.Ensure.
			fakeDBX := func(h *Helper) *source.Source {
				h.mu.Lock()
				h.init()
				h.coll = mustLoadCollection(h.Context, h.T)
				h.srcCache = map[string]*source.Source{
					sakila.DBX: {
						Handle:   sakila.DBX,
						Type:     drivertype.Databricks,
						Location: location.Parse(drivertype.Databricks, dbxLoc+"?catalog="+tc.locCatalog),
						Catalog:  tc.srcCatalog,
					},
				}
				h.dbxCatalog = tc.ensured
				h.mu.Unlock()
				return h.Source(sakila.DBX)
			}

			requireHelpersSkip(t, helpers, fakeDBX, tc.wantMsg)
		})
	}
}

// TestHelper_WritesNeedRunDataset verifies that each of Helper's write helpers,
// and ExecSQL, skips the test, before it calls the driver, unless sakila.BQ
// connects to the run dataset that the fixture built. The test never connects
// to BigQuery: it fakes the loaded sakila.BQ source.
func TestHelper_WritesNeedRunDataset(t *testing.T) {
	const pinned, run = "bigquery://p/sq_test_dev_a", "bigquery://p/sq_test_run_a"
	enableExternalSource(t, bqfixture.EnvVar, pinned)

	helpers := writeHelpers()
	helpers["ExecSQL"] = func(h *Helper, src *source.Source) { h.ExecSQL(src, "DELETE FROM t WHERE TRUE") }

	testCases := []struct {
		name string

		// ensured is the location that the fixture returned, and schema the
		// source's own Schema field.
		ensured, schema string
		wantMsg         string
	}{
		{name: "pinned", ensured: pinned, wantMsg: "{p.sq_test_dev_a}, which isn't a run dataset"},
		{
			name: "source_schema_pinned", ensured: run, schema: "sq_test_dev_a",
			wantMsg: "{p.sq_test_dev_a}, which isn't a run dataset",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// fakeBQ makes h hold sakila.BQ as already loaded, so that h.Source
			// doesn't call bqfixture.Ensure.
			fakeBQ := func(h *Helper) *source.Source {
				h.mu.Lock()
				h.init()
				h.coll = mustLoadCollection(h.Context, h.T)
				h.srcCache = map[string]*source.Source{
					sakila.BQ: {
						Handle:   sakila.BQ,
						Type:     drivertype.BigQuery,
						Location: location.Parse(drivertype.BigQuery, tc.ensured),
						Schema:   tc.schema,
					},
				}
				h.bqLocation = tc.ensured
				h.mu.Unlock()
				return h.Source(sakila.BQ)
			}
			requireHelpersSkip(t, helpers, fakeBQ, tc.wantMsg)
		})
	}
}

// TestHelper_WritesSkipReadOnly verifies that each of Helper's write helpers
// skips the test, before it calls the driver, when the source's driver is
// read-only.
func TestHelper_WritesSkipReadOnly(t *testing.T) {
	roSrc := func(h *Helper) *source.Source {
		h.Registry().AddProvider(ReadOnlyType, &ReadOnlyProvider{
			Inner:     &postgres.Provider{Log: h.Log()},
			InnerType: drivertype.Pg,
		})
		return &source.Source{
			Handle:   "@ro",
			Type:     ReadOnlyType,
			Location: location.Parse(ReadOnlyType, "postgres://sakila:p_ssW0rd@localhost:1/sakila"),
		}
	}

	requireHelpersSkip(t, writeHelpers(), roSrc, "is read-only")
}

// TestDBXNotWritable verifies the catalog check behind Helper.DBXWritable:
// a write may go ahead only when sakila.DBX connects to the run catalog that
// the fixture built, whether the location or the source's own catalog names
// it.
func TestDBXNotWritable(t *testing.T) {
	const dbxLoc = "databricks://token:fake@localhost:1/sql/1.0/warehouses/fake"
	const pinned, run, otherRun = "sq_test_pinned", "sq_test_run_5515c87b_445019570", "sq_test_run_b2"

	testCases := []struct {
		name                   string
		locCatalog, srcCatalog string
		wantMsg                string // Empty if the write may go ahead.
	}{
		{name: "location_run", locCatalog: run},
		{name: "source_run", locCatalog: pinned, srcCatalog: run},
		{name: "location_pinned", locCatalog: pinned, wantMsg: "{" + pinned + "}, which isn't a run catalog"},
		{name: "source_pinned", locCatalog: run, srcCatalog: pinned, wantMsg: "which isn't a run catalog"},
		{name: "source_other_run", locCatalog: run, srcCatalog: otherRun, wantMsg: "not the run catalog"},
		{name: "no_catalog", wantMsg: "{}, which isn't a run catalog"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			loc := dbxLoc
			if tc.locCatalog != "" {
				loc += "?catalog=" + tc.locCatalog
			}
			src := &source.Source{
				Handle:   sakila.DBX,
				Type:     drivertype.Databricks,
				Location: location.Parse(drivertype.Databricks, loc),
				Catalog:  tc.srcCatalog,
			}
			got := dbxNotWritable(src, run)
			if tc.wantMsg == "" {
				require.Empty(t, got)
				return
			}
			require.Contains(t, got, tc.wantMsg)
			require.NotContains(t, got, "fake", "the message must not echo the location")
		})
	}
}

// TestBQNotWritable verifies the check behind Helper.BQWritable: a write may go
// ahead only when sakila.BQ connects to the run dataset that the fixture built,
// whether the location or the source's own catalog and schema name it.
func TestBQNotWritable(t *testing.T) {
	const pinned, run, otherRun = "sq_test_dev_a", "sq_test_run_5515c87b_445019570", "sq_test_run_b"
	const ensured = "bigquery://p/" + run

	testCases := []struct {
		name            string
		location        string
		catalog, schema string
		wantMsg         string // Empty if the write may go ahead.
	}{
		{name: "location_run", location: ensured},
		{name: "params", location: ensured + "?credentials_file=/s3cret"},
		{name: "source_run", location: "bigquery://p/" + pinned, schema: run},
		{name: "source_catalog_run", location: "bigquery://other/" + pinned, catalog: "p", schema: run},
		{
			name: "location_pinned", location: "bigquery://p/" + pinned,
			wantMsg: "{p." + pinned + "}, which isn't a run dataset",
		},
		{name: "source_pinned", location: ensured, schema: pinned, wantMsg: "{p." + pinned + "}, which isn't a run dataset"},
		{name: "source_other_run", location: ensured, schema: otherRun, wantMsg: "not the run dataset {p." + run + "}"},
		{
			name: "other_project", location: ensured, catalog: "other", schema: run,
			wantMsg: "not the run dataset {p." + run + "}",
		},
		{name: "catalog_only", location: ensured, catalog: "p", wantMsg: "{p.}, which isn't a run dataset"},
		{name: "invalid", location: "s3cret", wantMsg: "invalid location"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{
				Handle:   sakila.BQ,
				Type:     drivertype.BigQuery,
				Location: location.Parse(drivertype.BigQuery, tc.location),
				Catalog:  tc.catalog,
				Schema:   tc.schema,
			}
			got := bqNotWritable(src, ensured)
			if tc.wantMsg == "" {
				require.Empty(t, got)
				return
			}
			require.Contains(t, got, tc.wantMsg)
			require.NotContains(t, got, "s3cret", "the message must not echo the location")
		})
	}
}
