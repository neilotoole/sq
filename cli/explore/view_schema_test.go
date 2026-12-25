package explore

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestSchemaTree_Empty(t *testing.T) {
	tr := newSchemaTree("@s")
	require.Equal(t, "@s", tr.handle)
	require.False(t, tr.loaded)
}

func TestSchemaTree_SetTableNames(t *testing.T) {
	tr := newSchemaTree("@s")
	tr.setTableNames([]string{"a", "b", "c"})
	require.Equal(t, 3, tr.visibleCount())
	require.Equal(t, "a", tr.selectedTable().tableName)
}

func TestSchemaTree_SetTableMeta(t *testing.T) {
	tr := newSchemaTree("@s")
	tr.setTableNames([]string{"film"})
	require.Equal(t, "film", tr.selectedTable().tableName)

	// Set the table's metadata (simulating tableMetaLoadedMsg arrival).
	tr.setTableMeta("film", &metadata.Table{
		Name:    "film",
		Columns: []*metadata.Column{{Name: "id"}, {Name: "title"}},
	})

	tr.toggleExpand() // expand "film"
	// "film", "columns (2)": 2 visible.
	require.Equal(t, 2, tr.visibleCount())

	tr.move(1)        // selected = columns
	tr.toggleExpand() // expand "columns"
	// "film", "columns (2)", "id", "title": 4.
	require.Equal(t, 4, tr.visibleCount())
}

func TestSchemaTree_SetFilter_ClampsSelection(t *testing.T) {
	tr := newSchemaTree("@x")
	tr.setTableNames([]string{"actor", "film", "city", "country"})
	// Park the cursor on the last visible row.
	tr.selected = tr.visibleCount() - 1
	require.Positive(t, tr.selected)

	// Filtering to a single match must clamp the cursor into range so
	// the view still has a highlighted row.
	tr.setFilter("actor")
	require.Less(t, tr.selected, tr.visibleCount())
	require.NotNil(t, tr.selectedNode())
}

func TestSchemaTree_FilteredTableShowsAllColumns(t *testing.T) {
	tr := newSchemaTree("@s")
	tr.setTableNames([]string{"actor", "film"})
	tr.setFilter("film")
	tr.setTableMeta("film", &metadata.Table{Name: "film", Columns: []*metadata.Column{{Name: "film_id"}, {Name: "title"}}})
	tr.toggleExpand()
	tr.move(1)
	tr.toggleExpand()
	tr.move(2)
	require.Equal(t, "title", tr.selectedNode().label)
	tr.setFilter("")
	require.Equal(t, "title", tr.selectedNode().label)
}

func TestSchemaTree_DuplicateNames(t *testing.T) {
	tr := newSchemaTree("@s")
	names := inventoryTables(9)
	tr.setTableNames(append(names, "inventory_00000", "fast"))
	require.Len(t, tr.visible, len(names))
	require.Same(t, tr.table("fast"), tr.selectedNode())
	tr.setTableMeta("fast", &metadata.Table{Name: "fast", Columns: []*metadata.Column{{Name: "id"}}})
	tr.toggleExpand()
	require.Equal(t, "columns (1)", tr.visible[1].label)
}

func TestModel_EmptyTableName(t *testing.T) {
	m := newTestModel(t)
	m.fetcher = &fakeFetcher{}
	m.Update(tableNamesLoadedMsg{handle: "@test", names: append([]string{""}, inventoryTables(10)[1:]...)})
	load := press(m, "enter")
	require.NotNil(t, load)
	require.Empty(t, m.currentAddress())
	press(m, "j")
	require.Nil(t, load(), "moving to a heading must cancel the request")
	require.Equal(t, "inventory_*", m.schema.groupLabel())
	require.NotNil(t, press(m, "k"))
	m.Update(tableMetaLoadedMsg{handle: "@test", meta: &metadata.Table{Columns: []*metadata.Column{{Name: "id"}}}})
	press(m, "enter")
	require.Contains(t, m.content(), "columns (1)")
	require.Contains(t, m.content(), "id")
	require.NotContains(t, m.content(), "Loading")
}
