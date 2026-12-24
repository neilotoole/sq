package explore

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/metadata"
)

func inventoryTables(count int) []string {
	names := []string{"fast"}
	for i := range count {
		names = append(names, fmt.Sprintf("inventory_%05d", i))
	}
	return append(names, "slow")
}

func TestSchemaTree_TableGroups(t *testing.T) {
	tr := newSchemaTree("@s")
	tr.setTableNames(inventoryTables(9))
	require.Equal(t, 11, tr.visibleCount())
	require.Nil(t, tr.table("inventory_00000").group)

	names := inventoryTables(10)
	names = append(names, "inventory_log", "inventory", "Inventory_00010", "inventory_1_old")
	for i := range 10 {
		names = append(names,
			fmt.Sprintf("events_%04d_%02d", 2020+i, i+1),
			fmt.Sprintf("sales_202501%02d", i+1),
			fmt.Sprintf("月-2026-02-%02d", i+1),
			fmt.Sprintf("tag%d_code", i),
			strconv.Itoa(i))
	}
	tr.setTableNames(names)
	var labels []string
	for _, n := range tr.visible {
		labels = append(labels, n.label)
	}
	require.Len(t, labels, 30)
	require.Equal(t, []string{
		"fast", "inventory_*", "slow", "inventory_log", "inventory", "Inventory_00010", "inventory_1_old",
		"events_*", "sales_*", "月-*", "tag0_code", "0",
	}, labels[:12])
	require.Len(t, tr.tables, len(names))
	require.True(t, tr.selectTable("events_2024_05"))
	require.Equal(t, "events_2024_05", tr.selectedTableName())
	require.Equal(t, 40, tr.visibleCount())
	require.True(t, tr.collapseGroup())
	require.Equal(t, "events_*", tr.selectedNode().label)
}

func TestModel_TableGroup(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: inventoryTables(2400)})
	require.Contains(t, m.content(), "TABLES AND VIEWS (2402)")
	require.Contains(t, m.content(), "inventory_* (2,400)")
	press(m, "enter")
	m.fetcher = &fakeFetcher{}
	m.previewFn = func(context.Context, func(any), string, string, int) {}
	m.copyFn = func(string) error { t.Fatal("copied a group"); return nil }
	require.Nil(t, press(m, "j"))
	require.Empty(t, m.currentAddress())
	require.Equal(t, 3, m.schema.visibleCount())
	for _, color := range []bool{false, true} {
		m.cfg.Pr.EnableColor(color)
		for _, width := range []int{60, 80, 180} {
			resize(m, width, 12)
			screen := ansi.Strip(m.content())
			for _, want := range []string{
				"▸ inventory_* (2,400) ▸", "Tables:       2,400", "First:        inventory_00000",
				"Last:         inventory_02399", "Press enter to expand",
			} {
				require.Contains(t, screen, want)
			}
			for _, unwanted := range []string{"Loading", "preview rows", "copy handle", "inventory_00001"} {
				require.NotContains(t, screen, unwanted)
			}
			for line := range strings.SplitSeq(screen, "\n") {
				require.LessOrEqual(t, ansi.StringWidth(line), width)
			}
		}
	}
	require.Contains(t, ansi.Strip(m.content()), "2402 tables and views")
	require.Nil(t, press(m, "r"))
	require.Nil(t, m.preview)
	press(m, "y")
	require.Nil(t, press(m, " "))
	require.Contains(t, ansi.Strip(m.content()), "inventory_* (2,400) ▾")
	require.Contains(t, ansi.Strip(m.content()), "Press enter to collapse")
	require.Equal(t, 2403, m.schema.visibleCount())
	require.Nil(t, press(m, "enter"))
	require.Equal(t, 3, m.schema.visibleCount())
	require.NotNil(t, press(m, "q"))
	require.Empty(t, m.finalHandle)
}

func TestModel_TableGroupFilter(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: inventoryTables(2400)})
	press(m, "enter", "/", "0", "2", "3", "8", "5", "enter")
	require.Equal(t, "@test.inventory_02385", m.currentAddress())
	require.Contains(t, m.content(), "▸ inventory_02385")
	require.NotContains(t, m.content(), "inventory_*")
	require.Equal(t, 1, m.schema.visibleCount())

	// Select a column while the filter is active, then clear the filter.
	tbl := &metadata.Table{Name: "inventory_02385", Columns: []*metadata.Column{{Name: "id"}}}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: tbl.Name, meta: tbl})
	press(m, "enter", "j", "enter", "j", "esc")
	require.Contains(t, m.content(), "@test.inventory_02385.id")
	require.Contains(t, m.content(), "esc collapse group")
	require.Contains(t, m.content(), "▸       id")
	press(m, "esc")
	require.Contains(t, m.content(), "▸ inventory_* (2,400) ▸")
	require.Equal(t, 3, m.schema.visibleCount())
	press(m, "j")
	require.Equal(t, "@test.slow", m.currentAddress())
}

func TestModel_TableGroupAddress(t *testing.T) {
	src := mkSources("@demo")[0]
	m, err := NewModel(Config{FocusedSrc: src, FocusedTable: "inventory_02385"})
	require.NoError(t, err)
	m.fetcher = &fakeFetcher{}
	resize(m, 80, 24)
	names := tableNamesLoadedMsg{handle: "@demo", names: inventoryTables(2400)}
	_, load := m.Update(names)
	require.NotNil(t, load)
	require.Contains(t, m.content(), "▸   inventory_02385")
	require.Equal(t, "@demo.inventory_02385", m.currentAddress())
	resize(m, 60, 12)
	require.Contains(t, m.content(), "esc collapse")
	press(m, "esc")
	require.Nil(t, load(), "collapsing cancels the pending metadata request")
	require.Equal(t, "inventory_*", m.schema.selectedNode().label)

	press(m, "R")
	require.Empty(t, m.currentAddress())
	_, load = m.Update(names)
	require.Nil(t, load, "reloading a group should not select a different table")
	require.Contains(t, m.content(), "▸ inventory_* (2,400) ▸")
	press(m, "right")
	require.Equal(t, paneDetail, m.focused)
	require.Contains(t, m.content(), "▸ inventory_*")
	require.Empty(t, m.currentAddress())
	press(m, "esc")
	press(m, "enter", "j")
	require.Equal(t, "@demo.inventory_00000", m.currentAddress())
	press(m, "R")
	m.Update(names)
	require.Contains(t, m.content(), "▸   inventory_00000")
	var copied string
	m.copyFn = func(s string) error { copied = s; return nil }
	press(m, "y")
	require.Equal(t, "@demo.inventory_00000", copied)
	press(m, "q")
	require.Equal(t, copied, m.finalHandle)
}
