package metadata_test

import (
	"encoding/json"
	"testing"

	goccy "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/metadata"
)

// newTestLayout returns a Layout with every field set.
func newTestLayout() *metadata.Layout {
	return &metadata.Layout{
		SortOrder: []*metadata.SortKeyPart{
			{Column: "user_id", Direction: metadata.SortAsc},
			{Expr: "toDate(ts)", Direction: metadata.SortDesc, Nulls: metadata.NullsLast},
		},
		Partitioning: &metadata.Partitioning{
			Method: metadata.PartitionRange,
			Keys:   []*metadata.KeyPart{{Column: "invoice_date"}},
			Subpartitioning: &metadata.Partitioning{
				Method: metadata.PartitionHash,
				Count:  4,
				Keys:   []*metadata.KeyPart{{Expr: "mod(customer_id, 7)"}},
			},
		},
	}
}

func TestLayout_Clone(t *testing.T) {
	var nilLayout *metadata.Layout
	require.Nil(t, nilLayout.Clone())

	orig := newTestLayout()
	got := orig.Clone()
	require.Equal(t, orig, got)

	// No pointer is shared at any depth.
	require.NotSame(t, orig, got)
	for i := range orig.SortOrder {
		require.NotSame(t, orig.SortOrder[i], got.SortOrder[i])
	}
	require.NotSame(t, orig.Partitioning, got.Partitioning)
	require.NotSame(t, orig.Partitioning.Keys[0], got.Partitioning.Keys[0])
	require.NotSame(t, orig.Partitioning.Subpartitioning, got.Partitioning.Subpartitioning)
	require.NotSame(t, orig.Partitioning.Subpartitioning.Keys[0], got.Partitioning.Subpartitioning.Keys[0])

	// Changing the clone leaves the original alone.
	got.SortOrder[0].Column = "changed"
	got.Partitioning.Subpartitioning.Keys[0].Expr = "changed"
	require.Equal(t, newTestLayout(), orig)

	// Empty slices and nil members stay as they are.
	require.Equal(t, &metadata.Layout{}, (&metadata.Layout{}).Clone())
	require.Equal(t, &metadata.Layout{SortOrder: []*metadata.SortKeyPart{}},
		(&metadata.Layout{SortOrder: []*metadata.SortKeyPart{}}).Clone())
}

func TestTable_Clone_Layout(t *testing.T) {
	tbl := &metadata.Table{Name: "invoices", Layout: newTestLayout()}
	got := tbl.Clone()
	require.Equal(t, tbl.Layout, got.Layout)
	require.NotSame(t, tbl.Layout, got.Layout)

	require.Nil(t, (&metadata.Table{Name: "t"}).Clone().Layout)
}

// TestLayout_Marshal verifies the JSON and YAML shape of a layout: the
// embedded KeyPart's fields sit alongside a sort key's direction, and empty
// fields are omitted.
func TestLayout_Marshal(t *testing.T) {
	layout := newTestLayout()

	const wantJSON = `{
  "sort_order": [
    {"column": "user_id", "direction": "asc"},
    {"expr": "toDate(ts)", "direction": "desc", "nulls": "last"}
  ],
  "partitioning": {
    "method": "range",
    "keys": [{"column": "invoice_date"}],
    "subpartitioning": {
      "method": "hash",
      "count": 4,
      "keys": [{"expr": "mod(customer_id, 7)"}]
    }
  }
}`
	gotJSON, err := json.Marshal(layout)
	require.NoError(t, err)
	require.JSONEq(t, wantJSON, string(gotJSON))

	const wantYAML = `sort_order:
- column: user_id
  direction: asc
- expr: toDate(ts)
  direction: desc
  nulls: last
partitioning:
  method: range
  keys:
  - column: invoice_date
  subpartitioning:
    method: hash
    count: 4
    keys:
    - expr: mod(customer_id, 7)
`
	gotYAML, err := goccy.Marshal(layout)
	require.NoError(t, err)
	require.Equal(t, wantYAML, string(gotYAML))

	// A table without a layout has no layout key.
	b, err := json.Marshal(&metadata.Table{Name: "t"})
	require.NoError(t, err)
	require.NotContains(t, string(b), "layout")
	b, err = goccy.Marshal(&metadata.Table{Name: "t"})
	require.NoError(t, err)
	require.NotContains(t, string(b), "layout")
}
