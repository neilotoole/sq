package diff

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestRenderSourceMeta2YAML_FieldCoverage(t *testing.T) {
	src := &metadata.Source{
		Handle: "@test", Location: location.Parse(drivertype.Pg, "postgres://alice@localhost/test"), Name: "test",
		FQName: "test.public", Schema: "public", Catalog: "test_catalog",
		Driver: "postgres", DBDriver: "sqlite3", DBProduct: "product", DBVersion: "1.2.3",
		DBSemver: "v1.2.3", DBDialect: &metadata.Dialect{Name: "SQLite", Semver: "v3.54.1"},
		User: "login", Size: new(int64(101)), TableCount: 17, ViewCount: 9,
		Tables: []*metadata.Table{{Name: "actor"}}, DBProperties: map[string]any{"key": "value"},
	}
	rendered, err := renderSourceMeta2YAML(src)
	require.NoError(t, err)
	src.Location = src.Location.MarshalAs(src.Location.Display())
	full, err := ioz.MarshalYAML(src)
	require.NoError(t, err)
	var want, got map[string]any
	require.NoError(t, ioz.UnmarshallYAML(full, &want))
	require.NoError(t, ioz.UnmarshallYAML([]byte(rendered), &got))
	for field := range reflect.TypeFor[metadata.Source]().Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		switch name {
		case "-":
			continue
		case "tables", "db_properties":
			require.NotContains(t, got, name)
		default:
			require.Contains(t, want, name, "populate %s in the test source", field.Name)
			require.Contains(t, got, name)
			require.Equal(t, want[name], got[name], name)
		}
	}
}

func TestRenderSourceMeta2YAML_DBSemver(t *testing.T) {
	// Present when set.
	got, err := renderSourceMeta2YAML(&metadata.Source{DBVersion: "8.0.36-x", DBSemver: "v8.0.36"})
	require.NoError(t, err)
	require.Contains(t, got, "db_semver: v8.0.36")

	// Omitted when empty (omitempty).
	got2, err := renderSourceMeta2YAML(&metadata.Source{DBVersion: "8.0.36-x"})
	require.NoError(t, err)
	require.NotContains(t, got2, "db_semver")
}

func TestRenderSourceMeta2YAML_LocationRedaction(t *testing.T) {
	const loc = "postgres://alice@localhost/db?password=${env:SYNTHETIC_PASSWORD}"

	t.Run("template", func(t *testing.T) {
		got, err := renderSourceMeta2YAML(&metadata.Source{Location: location.Parse(drivertype.None, loc)})
		require.NoError(t, err)
		require.Contains(t, got, "location: "+loc+"\n")
	})

	t.Run("resolved", func(t *testing.T) {
		got, err := renderSourceMeta2YAML(&metadata.Source{Location: location.ParseLiteral(drivertype.None, loc)})
		require.NoError(t, err)
		require.Contains(t, got, "location: postgres://alice@localhost/db?password=xxxxx\n")
		require.NotContains(t, got, "SYNTHETIC_PASSWORD")
	})
}

// TestDiff_UnknownRowCount checks that when either table of a pair has a row
// count of nil, which means unknown, row_count is omitted from both sides'
// renders, and that a known zero is kept.
func TestDiff_UnknownRowCount(t *testing.T) {
	newTbl := func(rowCount *int64) *metadata.Table {
		return &metadata.Table{
			Name: "actor", TableType: "table", RowCount: rowCount,
			Columns: []*metadata.Column{{Name: "a", ColumnType: "int"}},
		}
	}

	testCases := []struct {
		name       string
		md1, md2   *metadata.Table
		show       bool
		wantCounts bool
	}{
		{name: "left_unknown", md1: newTbl(nil), md2: newTbl(new(int64(200))), show: true, wantCounts: false},
		{name: "right_unknown", md1: newTbl(new(int64(200))), md2: newTbl(nil), show: true, wantCounts: false},
		{name: "both_unknown", md1: newTbl(nil), md2: newTbl(nil), show: true, wantCounts: false},
		{name: "known_zero", md1: newTbl(new(int64(0))), md2: newTbl(new(int64(200))), show: true, wantCounts: true},
		{name: "right_absent", md1: newTbl(new(int64(0))), md2: nil, show: true, wantCounts: true},
		{name: "left_absent_right_unknown", md1: nil, md2: newTbl(nil), show: true, wantCounts: false},
		{name: "counts_off", md1: newTbl(new(int64(0))), md2: newTbl(new(int64(200))), show: false, wantCounts: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			body1, body2, err := renderTableMetaPair2YAML(tc.show, tc.md1, tc.md2)
			require.NoError(t, err)
			for i, body := range []string{body1, body2} {
				if body == "" {
					continue // An absent table renders as empty.
				}
				require.NotContains(t, body, "row_count: null", "side %d", i+1)
				if tc.wantCounts {
					require.Contains(t, body, "row_count:", "side %d", i+1)
				} else {
					require.NotContains(t, body, "row_count", "side %d", i+1)
				}
			}
			if tc.wantCounts && tc.md1 != nil && *tc.md1.RowCount == 0 {
				require.Contains(t, body1, "row_count: 0")
			}
		})
	}
}
