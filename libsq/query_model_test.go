package libsq_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

// TestSLQ2SQL_source_catalog verifies that a source's catalog qualifies
// table names only when the source's driver supports catalogs in SQL. See
// https://github.com/neilotoole/sq/issues/1748.
func TestSLQ2SQL_source_catalog(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		handle  string
		catalog string
		schema  string
		wantSQL string
	}{
		// SQLite has no catalog concept: the catalog is dropped.
		{
			handle:  sakila.SL3,
			catalog: "fake_catalog",
			wantSQL: `SELECT * FROM "actor"`,
		},
		{
			handle:  sakila.SL3,
			catalog: "fake_catalog",
			schema:  "main",
			wantSQL: `SELECT * FROM "main"."actor"`,
		},
		// DuckDB supports catalogs: the catalog is kept.
		{
			handle:  sakila.Duck,
			catalog: "fake_catalog",
			schema:  "main",
			wantSQL: `SELECT * FROM "fake_catalog"."main"."actor"`,
		},
		// DuckDB stays in the source's database, so a catalog with no
		// schema is kept. The driver adds the default schema, because
		// DuckDB could take a two-part name to be schema.table.
		{
			handle:  sakila.Duck,
			catalog: "fake_catalog",
			wantSQL: `SELECT * FROM "fake_catalog"."main"."actor"`,
		},
		// Postgres and SQL Server connect to the catalog, where an
		// unqualified name is in its default schema, and would read a
		// two-part name as schema.table: a catalog with no schema is
		// dropped. See https://github.com/neilotoole/sq/issues/1840.
		{
			handle:  sakila.Pg,
			catalog: "sakila",
			wantSQL: `SELECT * FROM "actor"`,
		},
		{
			handle:  sakila.Pg,
			catalog: "sakila",
			schema:  "public",
			wantSQL: `SELECT * FROM "sakila"."public"."actor"`,
		},
		{
			handle:  sakila.MS,
			catalog: "sakila",
			wantSQL: `SELECT * FROM "actor"`,
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.handle, tc.catalog, tc.schema), func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			coll := th.NewCollection(tc.handle)
			src, err := coll.Get(tc.handle)
			require.NoError(t, err)
			src.Catalog = tc.catalog
			src.Schema = tc.schema

			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			res, err := libsq.SLQ2SQL(th.Context, qc, tc.handle+".actor")
			require.NoError(t, err)
			require.Equal(t, tc.wantSQL, res.SQL)
		})
	}
}

// TestQuery_documentSourceSchema verifies that a query of a document source
// ignores the source's schema and catalog. They don't apply to the database that
// the document is ingested into.
func TestQuery_documentSourceSchema(t *testing.T) {
	t.Parallel()

	jsonActor := &source.Source{
		Handle:   "@json_actor",
		Location: location.Parse(drivertype.JSON, proj.Abs("drivers/json/testdata/actor.json")),
	}

	for _, tc := range []struct {
		src         *source.Source // If nil, handle is that of a test source.
		handle, tbl string
		wantRecs    int
	}{
		{handle: sakila.CSVActor, tbl: "data", wantRecs: sakila.TblActorCount},
		{handle: jsonActor.Handle, src: jsonActor, tbl: "data", wantRecs: sakila.TblActorCount},
		{handle: sakila.XLSX, tbl: sakila.TblActor, wantRecs: sakila.TblActorCount},
		{handle: testsrc.PplUD, tbl: "person", wantRecs: 3},
	} {
		t.Run(tc.handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := tc.src
			if src == nil {
				src = th.Source(tc.handle)
			}
			src = src.Clone()
			src.Handle += "_schema"
			src.Catalog, src.Schema = "nope_catalog", "nope_schema"
			th.Add(src)

			sink, err := th.QuerySLQ(src.Handle+"."+tc.tbl, nil)
			require.NoError(t, err)
			require.Len(t, sink.Recs, tc.wantRecs)

			require.Equal(t, tablefq.New(tc.tbl), th.Open(src).QualifyTable(tc.tbl))
		})
	}
}

// TestSLQ2SQL_join_no_table_no_grips verifies that a join with no preceding
// table selector fails as invalid before the source's driver is looked up,
// so a QueryContext without Grips gets the error rather than a panic.
func TestSLQ2SQL_join_no_table_no_grips(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	coll := th.NewCollection(sakila.SL3)
	src, err := coll.Get(sakila.SL3)
	require.NoError(t, err)
	src.Catalog = "fake_catalog"

	qc := &libsq.QueryContext{Collection: coll}
	_, err = libsq.SLQ2SQL(th.Context, qc, "join("+sakila.SL3+".actor, .actor_id)")
	require.Error(t, err)
	require.Contains(t, err.Error(), "join doesn't have a preceding table selector")

	_, err = libsq.SLQ2SQL(th.Context, qc, "join("+sakila.SL3+".actor, .actor_id) | _total(.actor_id)")
	require.ErrorContains(t, err, "join doesn't have a preceding table selector")
}
