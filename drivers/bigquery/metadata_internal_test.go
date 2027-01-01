package bigquery

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// handleTables makes f serve tables as the content of every dataset. The list
// has two tables to a page. Each table needs a TableReference with a TableId.
func (f *fakeBQ) handleTables(tables ...*bq.Table) {
	f.handle(routeTables, func(r *fakeReq) fakeResp {
		start := 0
		if tok := r.Query.Get("pageToken"); tok != "" {
			start = slices.IndexFunc(tables, func(tbl *bq.Table) bool { return tbl.TableReference.TableId == tok })
		}
		list := &bq.TableList{}
		for i, tbl := range tables[start:] {
			if i == 2 {
				list.NextPageToken = tbl.TableReference.TableId
				break
			}
			list.Tables = append(list.Tables, &bq.TableListTables{TableReference: tbl.TableReference, Type: tbl.Type})
		}
		return respOK(list)
	})
	f.handle(routeTableGet, func(r *fakeReq) fakeResp {
		for _, tbl := range tables {
			if tbl.TableReference.TableId == r.ID {
				return respOK(tbl)
			}
		}
		return respErr(http.StatusNotFound, "notFound", "Not found: Table proj:ds."+r.ID)
	})
}

// fakeTable returns a table of the given type, which has a column "id".
func fakeTable(name, typ string) *bq.Table {
	return &bq.Table{
		TableReference: tableRef(name),
		Type:           typ,
		Schema:         schemaOf(col("id", "INTEGER")),
	}
}

// fakeSakila returns some tables of Sakila, not in the order of their names.
func fakeSakila() []*bq.Table {
	language := fakeTable("language", "TABLE")
	film := fakeTable("film", "TABLE")
	film.TableConstraints = &bq.TableConstraints{ForeignKeys: []*bq.TableConstraintsForeignKeys{
		{
			Name: "fk1",
			ReferencedTable: &bq.TableConstraintsForeignKeysReferencedTable{
				ProjectId: "proj", DatasetId: "ds", TableId: "language",
			},
			ColumnReferences: []*bq.TableConstraintsForeignKeysColumnReferences{
				{ReferencingColumn: "id", ReferencedColumn: "id"},
			},
		},
	}}
	return []*bq.Table{
		language, film, fakeTable("film_list", "VIEW"), fakeTable("sales", "MATERIALIZED_VIEW"), fakeTable("actor", "TABLE"),
	}
}

// openGrip returns a grip for src that uses f.
func openGrip(t *testing.T, f *fakeBQ, src *source.Source) driver.Grip {
	t.Helper()
	grip, err := newTestDriver(f).Open(t.Context(), src, driver.ModeReadOnly)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })
	return grip
}

func TestTableMetadata(t *testing.T) {
	id := col("id", "INTEGER")
	id.Mode, id.Description = "REQUIRED", "The ID"
	price := col("price", "NUMERIC")
	price.Precision, price.Scale, price.DefaultValueExpression = 5, 2, "4.99"
	big := col("big", "BIGNUMERIC")
	big.Precision = 10
	code := col("code", "STRING")
	code.MaxLength, code.Collation = 10, "und:ci"
	tags := repeated(col("tags", "STRING"))
	tags.MaxLength = 5

	tbl := fakeTable("film", "TABLE")
	tbl.Description = "Films"
	tbl.NumRows, tbl.NumBytes = 1000, 2048
	tbl.Schema = schemaOf(id, price, big, code, tags, col("info", "RECORD", col("x", "INTEGER"), col("y", "FLOAT")),
		rangeCol("span", "DATE"), col(encodeName("sum(.x)"), "BOOLEAN"))
	tbl.TableConstraints = &bq.TableConstraints{
		PrimaryKey: &bq.TableConstraintsPrimaryKey{Columns: []string{"id", "code"}},
		ForeignKeys: []*bq.TableConstraintsForeignKeys{
			{
				Name:            "fk1",
				ReferencedTable: &bq.TableConstraintsForeignKeysReferencedTable{ProjectId: "proj", DatasetId: "ds", TableId: "a"},
				ColumnReferences: []*bq.TableConstraintsForeignKeysColumnReferences{
					{ReferencingColumn: "id", ReferencedColumn: "a1"},
					{ReferencingColumn: "code", ReferencedColumn: "a2"},
				},
			},
			{
				Name:            "fk2",
				ReferencedTable: &bq.TableConstraintsForeignKeysReferencedTable{ProjectId: "p2", DatasetId: "ds", TableId: "b"},
				ColumnReferences: []*bq.TableConstraintsForeignKeysColumnReferences{
					{ReferencingColumn: "price", ReferencedColumn: "b1"},
				},
			},
		},
	}
	f := newFakeBQ(t)
	f.handleTables(tbl)

	got, err := openGrip(t, f, testSource()).TableMetadata(t.Context(), "film", driver.MetadataOpts{})
	require.NoError(t, err)
	size := int64(2048)
	n := func(i int64) *int64 { return &i }
	require.Equal(t, &metadata.Table{
		Name: "film", FQName: "proj.ds.film", TableType: sqlz.TableTypeTable, DBTableType: "TABLE",
		RowCount: 1000, Size: &size, Comment: "Films",
		Columns: []*metadata.Column{
			{
				Name: "id", Position: 1, PrimaryKey: true, BaseType: "INT64", ColumnType: "INT64", Kind: kind.Int,
				Comment: "The ID",
			},
			{
				Name: "price", Position: 2, BaseType: "NUMERIC", ColumnType: "NUMERIC(5,2)", Kind: kind.Decimal,
				TypeParams: &sqlz.TypeParams{Precision: n(5), Scale: n(2)}, Nullable: true, DefaultValue: "4.99",
			},
			{
				Name: "big", Position: 3, BaseType: "BIGNUMERIC", ColumnType: "BIGNUMERIC(10,0)", Kind: kind.Decimal,
				TypeParams: &sqlz.TypeParams{Precision: n(10), Scale: n(0)}, Nullable: true,
			},
			{
				Name: "code", Position: 4, PrimaryKey: true, BaseType: "STRING", ColumnType: "STRING(10)", Kind: kind.Text,
				TypeParams: &sqlz.TypeParams{Length: n(10)}, Nullable: true, Collation: "und:ci",
			},
			// The length is that of an element.
			{Name: "tags", Position: 5, BaseType: "ARRAY", ColumnType: "ARRAY<STRING(5)>", Kind: kind.Text},
			{
				Name: "info", Position: 6, BaseType: "STRUCT", ColumnType: "STRUCT<x INT64, y FLOAT64>", Kind: kind.Text,
				Nullable: true,
			},
			{Name: "span", Position: 7, BaseType: "RANGE", ColumnType: "RANGE<DATE>", Kind: kind.Text, Nullable: true},
			{Name: "sum(.x)", Position: 8, BaseType: "BOOL", ColumnType: "BOOL", Kind: kind.Bool, Nullable: true},
		},
		FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{
			{Name: "fk1", Table: "film", Columns: []string{"id", "code"}, RefTable: "a", RefColumns: []string{"a1", "a2"}},
			{
				Name: "fk2", Table: "film", Columns: []string{"price"},
				RefCatalog: "p2", RefSchema: "ds", RefTable: "b", RefColumns: []string{"b1"},
			},
		}},
	}, got)
	require.Len(t, f.requests(routeTableGet), 1)
	require.Contains(t, f.requests(routeTableGet)[0].Path, "projects/proj/datasets/ds/tables/film")
}

func TestTableMetadata_Types(t *testing.T) {
	const query = "SELECT 1 AS id"
	size := int64(80)
	testCases := []struct {
		name     string
		typ      string
		wantType string
		wantRows int64
		wantSize *int64
		wantView string
	}{
		{name: "table", typ: "TABLE", wantType: sqlz.TableTypeTable, wantRows: 10, wantSize: &size},
		{name: "snapshot", typ: "SNAPSHOT", wantType: sqlz.TableTypeTable, wantRows: 10, wantSize: &size},
		// BigQuery reports 0 rows and bytes for these, which would be wrong.
		{name: "external", typ: "EXTERNAL", wantType: sqlz.TableTypeTable, wantRows: -1},
		{name: "view", typ: "VIEW", wantType: sqlz.TableTypeView, wantRows: -1, wantView: query},
		{name: "mat_view", typ: "MATERIALIZED_VIEW", wantType: sqlz.TableTypeMaterializedView, wantRows: -1, wantView: query},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tbl := fakeTable(tc.name, tc.typ)
			switch tc.typ {
			case "TABLE", "SNAPSHOT":
				tbl.NumRows, tbl.NumBytes = 10, 80
			case "VIEW":
				tbl.View = &bq.ViewDefinition{Query: query}
			case "MATERIALIZED_VIEW":
				tbl.MaterializedView = &bq.MaterializedViewDefinition{Query: query}
			}
			f := newFakeBQ(t)
			f.handleTables(tbl)

			got, err := openGrip(t, f, testSource()).TableMetadata(t.Context(), tc.name, driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, tc.wantType, got.TableType)
			require.Equal(t, tc.typ, got.DBTableType)
			require.Equal(t, tc.wantRows, got.RowCount)
			require.Equal(t, tc.wantSize, got.Size)
			require.Equal(t, tc.wantView, got.ViewDefinition)
			require.Len(t, got.Columns, 1)

			noCounts, err := openGrip(t, f, testSource()).
				TableMetadata(t.Context(), tc.name, driver.MetadataOpts{SkipRowCounts: true})
			require.NoError(t, err)
			got.RowCount = -1
			require.Equal(t, got, noCounts)
		})
	}

	// An empty table's size and row count are known.
	f := newFakeBQ(t)
	f.handleTables(fakeTable("empty", "TABLE"))
	got, err := openGrip(t, f, testSource()).TableMetadata(t.Context(), "empty", driver.MetadataOpts{})
	require.NoError(t, err)
	require.Zero(t, got.RowCount)
	require.NotNil(t, got.Size)
	require.Zero(t, *got.Size)
}

func TestTableMetadata_NotFound(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables()
	_, err := openGrip(t, f, testSource()).TableMetadata(t.Context(), "nope", driver.MetadataOpts{})
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	require.EqualError(t, err, "bigquery: Not found: Table proj:ds.nope")
}

func TestSourceMetadata(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables(fakeSakila()...)
	src := testSource()

	got, err := openGrip(t, f, src).SourceMetadata(t.Context(), false, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, []string{"actor", "film", "film_list", "language", "sales"}, got.TableNames())
	require.EqualValues(t, 3, got.TableCount)
	require.EqualValues(t, 2, got.ViewCount)

	fks := got.Table("film").FK.Outgoing
	require.Len(t, fks, 1)
	require.Equal(t, fks, got.Table("language").FK.Incoming)

	noCounts, err := openGrip(t, f, src).SourceMetadata(t.Context(), false, driver.MetadataOpts{SkipRowCounts: true})
	require.NoError(t, err)
	require.Equal(t, got.TableNames(), noCounts.TableNames())
	for _, tbl := range noCounts.Tables {
		require.EqualValues(t, -1, tbl.RowCount, tbl.Name)
	}

	noFKs, err := openGrip(t, f, src).SourceMetadata(t.Context(), false, driver.MetadataOpts{SkipForeignKeys: true})
	require.NoError(t, err)
	require.Equal(t, got.TableNames(), noFKs.TableNames())
	for _, tbl := range noFKs.Tables {
		require.Nil(t, tbl.FK, tbl.Name)
	}
	film, err := openGrip(t, f, src).TableMetadata(t.Context(), "film", driver.MetadataOpts{SkipForeignKeys: true})
	require.NoError(t, err)
	require.Equal(t, noFKs.Table("film"), film)
	require.Equal(t, got.Table("film").Columns, film.Columns)

	overview, err := openGrip(t, f, src).SourceMetadata(t.Context(), true, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Nil(t, overview.Tables)

	got.Tables, got.TableCount, got.ViewCount = nil, 0, 0
	require.Equal(t, got, overview)
	require.Equal(t, &metadata.Source{
		Handle: "@bq", Location: src.Location, Driver: Type, DBDriver: Type, DBProduct: "BigQuery",
		Name: "proj", FQName: "proj.ds", Catalog: "proj", Schema: "ds",
	}, overview)
}

func TestSourceMetadata_Empty(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables()
	got, err := openGrip(t, f, testSource()).SourceMetadata(t.Context(), false, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, got.Tables, "an empty source has an empty array in JSON")
	require.Empty(t, got.Tables)
}

// TestSourceMetadata_Concurrency checks how many tables are read at once.
func TestSourceMetadata_Concurrency(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts options.Options
		want int
	}{
		{name: "default", want: 16},
		{name: "option", opts: options.Options{tuning.OptErrgroupLimit.Key(): 3}, want: 3},
		{name: "zero", opts: options.Options{tuning.OptErrgroupLimit.Key(): 0}, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tables []*bq.Table
			for i := range 40 {
				tables = append(tables, fakeTable("t"+strings.Repeat("x", i), "TABLE"))
			}
			f := newFakeBQ(t)
			f.handleTables(tables...)
			get := f.handlers[routeTableGet]

			var (
				mu        sync.Mutex
				busy, top int
				full      = make(chan struct{})
			)
			f.handle(routeTableGet, func(r *fakeReq) fakeResp {
				mu.Lock()
				busy++
				top = max(top, busy)
				if r.N == tc.want {
					close(full)
				}
				mu.Unlock()

				// Wait until the limit is reached, and give a request over the limit
				// the time to arrive. If the limit is too low, don't wait forever.
				select {
				case <-full:
					time.Sleep(10 * time.Millisecond)
				case <-time.After(time.Second):
				}

				mu.Lock()
				busy--
				mu.Unlock()
				return get(r)
			})

			src := testSource()
			src.Options = tc.opts
			got, err := openGrip(t, f, src).SourceMetadata(t.Context(), false, driver.MetadataOpts{})
			require.NoError(t, err)
			require.Len(t, got.Tables, len(tables))
			require.Equal(t, tc.want, top)
		})
	}
}

// TestSourceMetadata_TableDeleted checks a table that's deleted after the
// tables are listed.
func TestSourceMetadata_TableDeleted(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables(fakeSakila()...)
	get := f.handlers[routeTableGet]
	f.handle(routeTableGet, func(r *fakeReq) fakeResp {
		if r.ID == "film" {
			return respErr(http.StatusNotFound, "notFound", "Not found: Table proj:ds.film")
		}
		return get(r)
	})
	grip := openGrip(t, f, testSource())
	got, err := grip.SourceMetadata(t.Context(), false, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, []string{"actor", "film_list", "language", "sales"}, got.TableNames())
	require.EqualValues(t, 2, got.TableCount)

	// Any other failure is an error.
	f.handle(routeTableGet, func(*fakeReq) fakeResp {
		return respErr(http.StatusForbidden, "accessDenied", "Access Denied")
	})
	_, err = grip.SourceMetadata(t.Context(), false, driver.MetadataOpts{})
	require.ErrorContains(t, err, "Access Denied")
}

// TestSourceMetadata_DatasetDeleted checks a dataset that's deleted after its
// tables are listed, which mustn't look like an empty one.
func TestSourceMetadata_DatasetDeleted(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables(fakeSakila()...)
	grip := openGrip(t, f, testSource())
	notFound := func(*fakeReq) fakeResp {
		return respErr(http.StatusNotFound, "notFound", "Not found: Dataset proj:ds")
	}
	f.handle(routeTableGet, notFound)
	f.handle(routeDatasetGet, notFound)

	n := len(f.requests(routeDatasetGet))
	_, err := grip.SourceMetadata(t.Context(), false, driver.MetadataOpts{})
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	require.EqualError(t, err, "schema {ds} doesn't exist or not referenceable")
	require.Len(t, f.requests(routeDatasetGet), n+1)
}

// TestMetadata_MissingDataset checks a source whose dataset doesn't exist, which
// opens without an error.
func TestMetadata_MissingDataset(t *testing.T) {
	notFound := func(*fakeReq) fakeResp {
		return respErr(http.StatusNotFound, "notFound", "Not found: Dataset proj:ds")
	}
	f := newFakeBQ(t)
	for _, route := range []string{routeDatasetGet, routeTables, routeTableGet} {
		f.handle(route, notFound)
	}
	grip := openGrip(t, f, testSource())
	db, err := grip.DB(t.Context())
	require.NoError(t, err)

	requireMissing := func(name string, err error) {
		t.Helper()
		require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
		require.EqualError(t, err, "schema {"+name+"} doesn't exist or not referenceable")
	}
	for _, noSchema := range []bool{true, false} {
		_, err = grip.SourceMetadata(t.Context(), noSchema, driver.MetadataOpts{})
		requireMissing("ds", err)
	}
	_, err = grip.SQLDriver().ListTableNames(t.Context(), db, "", true, true)
	requireMissing("ds", err)
	_, err = grip.SQLDriver().ListTableNames(t.Context(), db, "ds2", true, true)
	requireMissing("ds2", err)

	exists, err := grip.SQLDriver().TableExists(t.Context(), db, "actor")
	require.NoError(t, err)
	require.False(t, exists)
	_, err = grip.TableMetadata(t.Context(), "actor", driver.MetadataOpts{})
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	require.ErrorContains(t, err, "Not found: Dataset proj:ds")
}

// TestMetadata_NoDataset checks a source with a project alone, which has no
// tables of its own.
func TestMetadata_NoDataset(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
	f.handleTables(fakeSakila()...)
	src := testSource()
	src.Catalog = "proj2"
	grip := openGrip(t, f, src)
	drvr := grip.SQLDriver()
	db, err := grip.DB(t.Context())
	require.NoError(t, err)

	overview, err := grip.SourceMetadata(t.Context(), true, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, "proj2", overview.FQName)
	require.Equal(t, "proj2", overview.Catalog)
	require.Empty(t, overview.Schema)

	const want = "bigquery: no dataset is selected in project {proj2}"
	_, err = grip.SourceMetadata(t.Context(), false, driver.MetadataOpts{})
	require.EqualError(t, err, want)
	_, err = grip.TableMetadata(t.Context(), "actor", driver.MetadataOpts{})
	require.EqualError(t, err, want)
	_, err = drvr.TableExists(t.Context(), db, "actor")
	require.EqualError(t, err, want)
	_, err = drvr.ListTableNames(t.Context(), db, "", true, true)
	require.EqualError(t, err, want)

	names, err := drvr.ListTableNames(t.Context(), db, "ds2", true, false)
	require.NoError(t, err)
	require.Equal(t, []string{"actor", "film", "language"}, names)
}

func TestListTableNames(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables(append(fakeSakila(), fakeTable("ext", "EXTERNAL"), fakeTable("snap", "SNAPSHOT"))...)
	db, _ := openFake(t, f, testConfig())
	d := newTestDriver(f)

	tables, views := []string{"actor", "ext", "film", "language", "snap"}, []string{"film_list", "sales"}
	both := append(slices.Clone(tables), views...)
	slices.Sort(both)
	for _, tc := range []struct {
		want          []string
		tables, views bool
	}{
		{tables: true, views: true, want: both},
		{tables: true, want: tables},
		{views: true, want: views},
	} {
		got, err := d.ListTableNames(t.Context(), db, "", tc.tables, tc.views)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}

	n := len(f.requests())
	got, err := d.ListTableNames(t.Context(), db, "", false, false)
	require.NoError(t, err)
	require.Equal(t, []string{}, got)
	require.Len(t, f.requests(), n)

	_, err = d.ListTableNames(t.Context(), db, "ds2", true, true)
	require.NoError(t, err)
	require.Contains(t, f.requests()[n].Path, "projects/proj/datasets/ds2/tables")
}

// TestListTableNames_Retry checks that a passing failure is retried, as it is in
// the requests that go through Google's client.
func TestListTableNames_Retry(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables(fakeSakila()...)
	list := f.handlers[routeTables]
	f.handle(routeTables, func(r *fakeReq) fakeResp {
		if r.N == 2 {
			return respErr(http.StatusServiceUnavailable, "backendError", "try again")
		}
		return list(r)
	})
	db, _ := openFake(t, f, testConfig())
	got, err := newTestDriver(f).ListTableNames(t.Context(), db, "", true, true)
	require.NoError(t, err)
	require.Len(t, got, 5)
}

func TestTableExists(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables(fakeSakila()...)
	db, _ := openFake(t, f, testConfig())
	d := newTestDriver(f)

	// Names are case-sensitive.
	for name, want := range map[string]bool{"actor": true, "film_list": true, "ACTOR": false, "nope": false} {
		got, err := d.TableExists(t.Context(), db, name)
		require.NoError(t, err)
		require.Equal(t, want, got, name)
	}

	n := len(f.requests())
	got, err := d.TableExists(t.Context(), db, "")
	require.NoError(t, err)
	require.False(t, got)
	require.Len(t, f.requests(), n)

	f.handle(routeTableGet, func(*fakeReq) fakeResp {
		return respErr(http.StatusForbidden, "accessDenied", "Access Denied")
	})
	_, err = d.TableExists(t.Context(), db, "actor")
	require.ErrorContains(t, err, "Access Denied")
}

func TestListSchemas(t *testing.T) {
	f := newFakeBQ(t)
	dataset := func(name string) *bq.DatasetListDatasets {
		return &bq.DatasetListDatasets{DatasetReference: &bq.DatasetReference{ProjectId: "other", DatasetId: name}}
	}
	f.handle(routeDatasets, func(r *fakeReq) fakeResp {
		if r.Query.Get("pageToken") == "" {
			return respOK(&bq.DatasetList{Datasets: []*bq.DatasetListDatasets{dataset("b"), dataset("c")}, NextPageToken: "2"})
		}
		return respOK(&bq.DatasetList{Datasets: []*bq.DatasetListDatasets{dataset("a")}})
	})
	cfg := testConfig()
	cfg.Project = "other"
	db, _ := openFake(t, f, cfg)
	d := newTestDriver(f)

	names, err := d.ListSchemas(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "c"}, names)
	require.Contains(t, f.requests(routeDatasets)[0].Path, "projects/other/datasets")

	schemas, err := d.ListSchemaMetadata(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, []*metadata.Schema{
		{Name: "a", Catalog: "other"}, {Name: "b", Catalog: "other"}, {Name: "c", Catalog: "other"},
	}, schemas)

	// Only the current project is listed.
	catalogs, err := d.ListCatalogs(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, []string{"other"}, catalogs)

	f.handle(routeDatasets, func(*fakeReq) fakeResp {
		return respErr(http.StatusForbidden, "accessDenied", "Access Denied")
	})
	_, err = d.ListSchemas(t.Context(), db)
	require.ErrorContains(t, err, "Access Denied")
}

// TestMetadata_NoQueries checks that inspecting and listing start no job, since
// a query is billed.
func TestMetadata_NoQueries(t *testing.T) {
	f := newFakeBQ(t)
	f.handleTables(fakeSakila()...)
	f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
	ctx := t.Context()
	grip := openGrip(t, f, testSource())
	d := grip.SQLDriver()
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	for name, fn := range map[string]func() error{
		"SourceMetadata": func() error {
			_, err := grip.SourceMetadata(ctx, false, driver.MetadataOpts{})
			return err
		},
		"TableMetadata": func() error {
			_, err := grip.TableMetadata(ctx, "film_list", driver.MetadataOpts{})
			return err
		},
		"ListCatalogs": func() error {
			_, err := d.ListCatalogs(ctx, db)
			return err
		},
		"ListSchemas": func() error {
			_, err := d.ListSchemas(ctx, db)
			return err
		},
		"ListSchemaMetadata": func() error {
			_, err := d.ListSchemaMetadata(ctx, db)
			return err
		},
		"ListTableNames": func() error {
			_, err := d.ListTableNames(ctx, db, "", true, true)
			return err
		},
		"TableExists": func() error {
			_, err := d.TableExists(ctx, db, "actor")
			return err
		},
		"SchemaExists": func() error {
			_, err := d.SchemaExists(ctx, db, "ds")
			return err
		},
		"CatalogExists": func() error {
			_, err := d.CatalogExists(ctx, db, "proj")
			return err
		},
	} {
		require.NoError(t, fn(), name)
	}
	for _, r := range f.requests() {
		require.False(t, strings.HasPrefix(r.Route, "jobs."), r.Route)
	}
}
