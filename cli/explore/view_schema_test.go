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
	require.Equal(t, "a", tr.selectedTableName())
}

func TestSchemaTree_SetTableMeta(t *testing.T) {
	tr := newSchemaTree("@s")
	tr.setTableNames([]string{"film"})
	require.Equal(t, "film", tr.selectedTableName())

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
