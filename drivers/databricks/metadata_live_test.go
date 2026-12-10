package databricks_test

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// inspectTable runs "sq inspect" for tblName of @sakila_dbx, and returns the
// decoded table metadata.
func inspectTable(t *testing.T, tblName string) *metadata.Table {
	t.Helper()
	tr := newLiveRun(t)
	require.NoError(t, tr.Exec("inspect", sakila.DBX+"."+tblName, "--json"))
	tbl := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tbl))
	return tbl
}

// TestLive_InspectFK checks that single-table inspect of film reports its
// outgoing FK to language, and that language reports it as incoming.
func TestLive_InspectFK(t *testing.T) {
	film := inspectTable(t, sakila.TblFilm)
	require.NotNil(t, film.FK)

	var got *metadata.ForeignKey
	for _, fk := range film.FK.Outgoing {
		if slices.Equal(fk.Columns, []string{"language_id"}) {
			got = fk
		}
	}
	require.NotNil(t, got, "film.language_id outgoing FK")
	require.Equal(t, "fk_film_language", got.Name)
	require.Equal(t, sakila.TblFilm, got.Table)
	require.Equal(t, "language", got.RefTable)
	require.Equal(t, []string{"language_id"}, got.RefColumns)
	require.Empty(t, got.RefCatalog, "same-catalog reference")
	require.Empty(t, got.RefSchema, "same-schema reference")
	require.Len(t, film.FK.Outgoing, 2, "language_id and original_language_id")

	language := inspectTable(t, "language")
	require.NotNil(t, language.FK)
	require.Empty(t, language.FK.Outgoing)
	var incoming []string
	for _, fk := range language.FK.Incoming {
		incoming = append(incoming, fk.Name)
	}
	slices.Sort(incoming)
	require.Equal(t, []string{"fk_film_language", "fk_film_language_original"}, incoming)
}

// TestLive_InspectFKComposite checks film_actor, whose PK is composite, and
// which has two outgoing FKs.
func TestLive_InspectFKComposite(t *testing.T) {
	tbl := inspectTable(t, sakila.TblFilmActor)

	var pkNames []string
	for _, col := range tbl.PKCols() {
		pkNames = append(pkNames, col.Name)
	}
	require.Equal(t, []string{"actor_id", "film_id"}, pkNames)

	require.NotNil(t, tbl.FK)
	got := map[string]string{}
	for _, fk := range tbl.FK.Outgoing {
		require.Len(t, fk.Columns, 1, fk.Name)
		require.Len(t, fk.RefColumns, 1, fk.Name)
		got[fk.Name] = fk.Columns[0] + "->" + fk.RefTable + "." + fk.RefColumns[0]
	}
	require.Equal(t, map[string]string{
		"fk_film_actor_actor": "actor_id->actor.actor_id",
		"fk_film_actor_film":  "film_id->film.film_id",
	}, got)
}

// TestLive_DBProperties checks that the DB properties are the allowlisted
// session settings, plus the version.
func TestLive_DBProperties(t *testing.T) {
	tr := newLiveRun(t)
	require.NoError(t, tr.Exec("inspect", "--dbprops", sakila.DBX, "--json"))
	props := map[string]any{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &props))

	allowed := []string{
		"ansi_mode", "enable_photon", "statement_timeout", "use_cached_result", "timezone", "query_tags", "version",
	}
	for _, k := range slices.Sorted(maps.Keys(props)) {
		require.Contains(t, allowed, k)
	}
	require.NotEmpty(t, props["version"])
	require.NotEmpty(t, props["timezone"])
	require.NotEmpty(t, props["ansi_mode"])
}

// TestLive_ListSchemasHive checks that ListSchemas works on hive_metastore,
// where information_schema doesn't exist. It skips if the workspace doesn't
// have hive_metastore: a workspace with legacy Hive access turned off
// doesn't list it.
func TestLive_ListSchemasHive(t *testing.T) {
	const hive = "hive_metastore"
	th, _, drvr, _, db := testh.NewWith(t, sakila.DBX)
	catalogs, err := drvr.ListCatalogs(th.Context, db)
	require.NoError(t, dbxfixture.Redact(err))
	if !slices.Contains(catalogs, hive) {
		t.Skipf("the workspace has no catalog {%s}", hive)
	}

	conn, err := db.Conn(th.Context)
	require.NoError(t, dbxfixture.Redact(err))
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.ExecContext(th.Context, "USE CATALOG "+hive)
	require.NoError(t, dbxfixture.Redact(err))

	schemas, err := drvr.ListSchemas(th.Context, conn)
	require.NoError(t, dbxfixture.Redact(err))
	require.NotEmpty(t, schemas)
}

// TestDiff_DatabricksTableCase checks that a table diff matches table names
// ignoring case, as Databricks resolves them: Unity Catalog stores them in
// lower case.
func TestDiff_DatabricksTableCase(t *testing.T) {
	for _, args := range [][]string{
		{"diff", sakila.DBX + ".ACTOR", sakila.DBX + ".actor"},
		{"diff", "--data", sakila.DBX + ".Actor", sakila.DBX + ".actor"},
	} {
		tr := newLiveRun(t)
		err := tr.Exec(args...)
		require.NoError(t, dbxfixture.Redact(err), "args: %v\noutput:\n%s", args, tr.Out.String())
	}
}

// scratchGrip creates a schema in the run catalog of @sakila_dbx, which is
// dropped when the test ends, and returns a grip on it. It skips the test
// unless @sakila_dbx points at a run catalog.
func scratchGrip(t *testing.T) (th *testh.Helper, grip driver.Grip, db sqlz.DB) {
	t.Helper()
	tu.SkipShort(t, true)
	th = testh.New(t)
	src := th.Source(sakila.DBX)
	th.DBXWritable()

	baseDB, err := th.Open(src).DB(th.Context)
	require.NoError(t, err)

	schema := stringz.UniqTableName("sq_scratch")
	_, err = baseDB.ExecContext(th.Context, "CREATE SCHEMA "+stringz.BacktickQuote(schema))
	require.NoError(t, dbxfixture.Redact(err))
	t.Cleanup(func() {
		_, dropErr := baseDB.ExecContext(th.Context, "DROP SCHEMA IF EXISTS "+stringz.BacktickQuote(schema)+" CASCADE")
		require.NoError(t, dbxfixture.Redact(dropErr))
	})

	scratchSrc := src.Clone()
	scratchSrc.Schema = schema
	drvr := th.SQLDriverFor(scratchSrc)
	grip, err = drvr.Open(th.Context, scratchSrc, driver.ModeReadWrite)
	require.NoError(t, dbxfixture.Redact(err))
	t.Cleanup(func() { require.NoError(t, grip.Close()) })

	scratchDB, err := grip.DB(th.Context)
	require.NoError(t, err)
	return th, grip, scratchDB
}

// TestLive_InspectCheckConstraint checks that single-table inspect lists a
// CHECK constraint, and that source inspect omits it.
func TestLive_InspectCheckConstraint(t *testing.T) {
	th, grip, db := scratchGrip(t)
	for _, stmt := range []string{
		"CREATE TABLE checked (x INT)",
		"ALTER TABLE checked ADD CONSTRAINT c CHECK (x > 0)",
	} {
		_, err := db.ExecContext(th.Context, stmt)
		require.NoError(t, dbxfixture.Redact(err), stmt)
	}

	tbl, err := grip.TableMetadata(th.Context, "checked")
	require.NoError(t, dbxfixture.Redact(err))
	require.Len(t, tbl.CheckConstraints, 1)
	require.Equal(t, "c", tbl.CheckConstraints[0].Name)
	require.Equal(t, "checked", tbl.CheckConstraints[0].Table)
	require.Contains(t, tbl.CheckConstraints[0].Clause, "x > 0")

	md, err := grip.SourceMetadata(th.Context, false)
	require.NoError(t, dbxfixture.Redact(err))
	srcTbl := md.Table("checked")
	require.NotNil(t, srcTbl)
	require.Empty(t, srcTbl.CheckConstraints)
}

// TestLive_RowCountUnknown checks that a view, here one over a dropped
// table, gets a row count of -1, that source inspect still succeeds, and
// that a Delta table is counted.
func TestLive_RowCountUnknown(t *testing.T) {
	th, grip, db := scratchGrip(t)
	for _, stmt := range []string{
		"CREATE TABLE kept (x INT)",
		"INSERT INTO kept VALUES (1), (2)",
		"CREATE TABLE gone (x INT)",
		"CREATE VIEW broken AS SELECT x FROM gone",
		"DROP TABLE gone",
	} {
		_, err := db.ExecContext(th.Context, stmt)
		require.NoError(t, dbxfixture.Redact(err), stmt)
	}

	md, err := grip.SourceMetadata(th.Context, false)
	require.NoError(t, dbxfixture.Redact(err))
	require.Equal(t, int64(1), md.TableCount)
	require.Equal(t, int64(1), md.ViewCount)

	kept := md.Table("kept")
	require.NotNil(t, kept)
	require.Equal(t, int64(2), kept.RowCount)

	broken := md.Table("broken")
	require.NotNil(t, broken)
	require.Equal(t, sqlz.TableTypeView, broken.TableType)
	require.Equal(t, int64(-1), broken.RowCount)

	tbl, err := grip.TableMetadata(th.Context, "broken")
	require.NoError(t, dbxfixture.Redact(err))
	require.Equal(t, int64(-1), tbl.RowCount)

	tbl, err = grip.TableMetadata(th.Context, "KEPT")
	require.NoError(t, dbxfixture.Redact(err))
	require.Equal(t, "kept", tbl.Name)
	require.Equal(t, int64(2), tbl.RowCount)
}
