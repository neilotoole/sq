package explore

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

type fkFetcher struct {
	fakeFetcher
	target *metadata.Table
}

func (f *fkFetcher) FetchTableMeta(_ context.Context, _, table string) (*metadata.Table, error) {
	if table != f.target.Name {
		return nil, context.DeadlineExceeded
	}
	return f.target, nil
}

func TestModel_FollowForeignKey(t *testing.T) {
	m := newTestModel(t)
	resize(m, 60, 12)
	names := inventoryTables(20)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: names})
	key := &metadata.ForeignKey{
		Table: "inventory_00019", Columns: []string{"part"}, RefTable: "fast", RefColumns: []string{"code"},
	}
	origin := &metadata.Table{
		Name: key.Table, Columns: []*metadata.Column{{Name: "part"}},
		FK: metadata.NewFKGroup([]*metadata.ForeignKey{
			{Columns: []string{"id"}, RefTable: "fast", RefColumns: []string{"id"}},
			key,
		}, nil),
	}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: origin.Name, meta: origin})
	press(m, "enter", "/", "i", "n", "v", "enter", "G")
	require.Contains(t, m.content(), "f FKs")
	press(m, "f", "j")
	before := m.content()
	require.Contains(t, before, "enter follow")
	require.Contains(t, before, "part → fast.code")
	require.Contains(t, before, "Filter  /inv")
	require.Positive(t, m.schema.offset)
	require.False(t, m.schema.selectedTable().group.expanded)

	// The two outgoing keys have the same label. Follow the second.
	m.fetcher = &fkFetcher{target: &metadata.Table{
		Name: "fast", Columns: []*metadata.Column{{Name: "id"}, {Name: "code"}},
		FK: metadata.NewFKGroup(nil, []*metadata.ForeignKey{key}),
	}}
	load := press(m, "enter")
	require.NotNil(t, load)
	require.Empty(t, m.filter())
	require.Equal(t, "@test.fast", m.currentAddress())
	require.Contains(t, m.content(), "b back")
	m.Update(load())
	require.Contains(t, m.content(), "@test.fast.code")
	require.Equal(t, nodeColumn, m.schema.selectedNode().kind)
	require.Equal(t, "@test.fast", m.currentAddress())

	// Follow the incoming key into a collapsed table group, using cached metadata.
	press(m, "f")
	middle := m.content()
	require.Contains(t, middle, "code ← inventory_00019.part")
	require.Nil(t, press(m, "enter"))
	require.True(t, m.schema.selectedTable().group.expanded)
	require.Equal(t, "part", m.schema.selectedNode().label)
	require.Equal(t, "@test.inventory_00019", m.currentAddress())
	press(m, "esc")
	require.Equal(t, "inventory_*", m.schema.groupLabel())
	press(m, "b")
	require.Equal(t, middle, m.content())
	press(m, "b")
	require.Equal(t, before, m.content())
	require.False(t, m.schema.selectedTable().group.expanded)
	// The target's new incoming key also matches /inv. Returning must
	// restore the old filter results without evicting the cached metadata.
	require.Nil(t, press(m, "enter"))
	require.Contains(t, m.content(), "@test.fast.code")
	require.Equal(t, "@test.fast", m.currentAddress())
}

func foreignKeyModel(t *testing.T) *Model {
	t.Helper()
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"source", "target"}})
	origin := &metadata.Table{Name: "source", FK: metadata.NewFKGroup([]*metadata.ForeignKey{
		{Columns: []string{"target_id"}, RefTable: "target", RefColumns: []string{"id"}},
	}, nil)}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: origin.Name, meta: origin})
	m.fetcher = &fkFetcher{target: &metadata.Table{Name: "target", Columns: []*metadata.Column{{Name: "id"}}}}
	press(m, "enter", "enter", "j", "enter", "j")
	require.Equal(t, nodeFK, m.schema.selectedNode().kind)
	return m
}

func TestModel_ForeignKeyLateReply(t *testing.T) {
	m := foreignKeyModel(t)
	before := m.content()
	load := press(m, "enter")
	require.NotNil(t, load)
	old := load()
	press(m, "b")
	require.Equal(t, before, m.content())
	load = press(m, "enter")
	require.NotNil(t, load)
	m.Update(old)
	require.Contains(t, m.content(), "Loading")
	press(m, "enter") // Manually expand while the target is loading.
	m.Update(load())
	require.Equal(t, nodeTable, m.schema.selectedNode().kind)
	require.Contains(t, m.content(), "columns (1)")
	press(m, "b")
	require.Equal(t, before, m.content())
}

func TestModel_ForeignKeyNavigationModes(t *testing.T) {
	m := foreignKeyModel(t)
	load := press(m, "enter")
	require.NotNil(t, load)
	m.Update(load())
	press(m, "/", "b", "f")
	require.Equal(t, "bf", m.filter())
	press(m, "esc", "b")
	require.Equal(t, "@test.source", m.currentAddress())
	press(m, "enter", "?")
	require.Contains(t, m.content(), "Follow the selected foreign key")
	press(m, "b")
	require.False(t, m.help)
	require.Equal(t, "@test.target", m.currentAddress())
	m.previewFn = func(context.Context, func(any), string, string, int) {}
	press(m, "r", "b", "f")
	require.NotNil(t, m.preview)
	require.Equal(t, "@test.target", m.currentAddress())
	press(m, "esc", "b")
	require.Equal(t, "@test.source", m.currentAddress())
	press(m, "enter", "R")
	require.Empty(t, m.schema.history)
	require.Nil(t, m.schema.pending)
}

func TestModel_ForeignKeySelfReference(t *testing.T) {
	m := newTestModel(t)
	resize(m, 60, 12)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"people"}})
	parent := strings.Repeat("parent_", 10) + "id"
	key := &metadata.ForeignKey{Table: "people", Columns: []string{parent}, RefTable: "people", RefColumns: []string{"id"}}
	tbl := &metadata.Table{
		Name: "people", Columns: []*metadata.Column{{Name: "id"}, {Name: parent}},
		FK: metadata.NewFKGroup([]*metadata.ForeignKey{key}, []*metadata.ForeignKey{key}),
	}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: tbl.Name, meta: tbl})
	press(m, "enter", "f", "right", "right")
	before := m.content()
	require.Positive(t, m.pan)
	require.Contains(t, before, "enter follow")
	press(m, "enter")
	require.Equal(t, "id", m.schema.selectedNode().label)
	require.Equal(t, paneSchema, m.focused)
	require.Zero(t, m.pan)
	press(m, "b")
	require.Equal(t, paneDetail, m.focused)
	require.Equal(t, before, m.content())
	press(m, "left", "esc", "j", "enter")
	require.Equal(t, parent, m.schema.selectedNode().label)
}

func TestModel_ForeignKeyTargets(t *testing.T) {
	m := newTestModel(t)
	m.focusedSrc.Type = drivertype.SQLite
	m.focusedSrc.Location = m.focusedSrc.Location.WithType(drivertype.SQLite)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"child", "parent.one"}})
	tbl := &metadata.Table{Name: "child", FK: metadata.NewFKGroup([]*metadata.ForeignKey{
		{RefTable: "parent.one", RefSchema: "other", RefCatalog: "db"},
		{RefTable: "missing\nname"},
		{RefTable: "parent.one", RefColumns: []string{"id", "code"}},
		{RefTable: "parent.one", RefColumns: []string{"unknown"}},
		{RefTable: "PARENT.one", RefColumns: []string{"ID"}},
	}, nil)}
	parent := &metadata.Table{Name: "parent.one", Columns: []*metadata.Column{{Name: "id"}, {Name: "code"}}}
	for _, md := range []*metadata.Table{tbl, parent} {
		m.Update(tableMetaLoadedMsg{handle: "@test", tableName: md.Name, meta: md})
	}
	press(m, "enter", "f", "enter")
	require.Contains(t, m.content(), "db.other.parent.one")
	require.Contains(t, m.notice, "outside")
	require.Equal(t, "@test.child", m.currentAddress())
	press(m, "j", "enter")
	require.Contains(t, m.notice, "Table not found")
	require.NotContains(t, m.notice, "\n")
	require.Empty(t, m.schema.history)
	press(m, "j", "enter")
	require.Equal(t, nodeTable, m.schema.selectedNode().kind)
	require.Equal(t, "@test.\"parent.one\"", m.currentAddress())
	press(m, "b", "j", "enter")
	require.Equal(t, nodeTable, m.schema.selectedNode().kind)
	require.Contains(t, m.notice, "Column not found")
	press(m, "b", "j", "enter")
	require.Equal(t, "id", m.schema.selectedNode().label)
	require.Equal(t, "@test.\"parent.one\"", m.currentAddress())
}

func TestModel_ForeignKeyIncomingSchema(t *testing.T) {
	for _, cached := range []bool{false, true} {
		m := incomingKeyModel(t, "parent", "child")
		m.focusedSrc.Type = drivertype.Pg
		m.focusedSrc.Location = m.focusedSrc.Location.WithType(drivertype.Pg)
		local := &metadata.Table{Name: "child", Columns: []*metadata.Column{{Name: "pid"}}}
		m.fetcher = &fkFetcher{target: local}
		if cached {
			m.Update(tableMetaLoadedMsg{handle: "@test", tableName: local.Name, meta: local})
		}
		press(m, "enter", "/", "p", "enter", "f")
		key := m.schema.selectedNode()
		load := press(m, "enter")
		if cached {
			require.Nil(t, load)
		} else {
			require.NotNil(t, load)
			require.Equal(t, "@test.parent", m.currentAddress())
			m.Update(load())
		}
		require.Equal(t, "@test.parent", m.currentAddress())
		require.Same(t, key, m.schema.selectedNode())
		require.Equal(t, "p", m.filter())
		require.Contains(t, m.notice, "current schema")
		require.Empty(t, m.schema.history)
	}
}

func TestModel_ForeignKeyShortcut(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film", "language"}})
	m.fetcher = &fkFetcher{target: &metadata.Table{
		Name:    "film",
		Columns: []*metadata.Column{{Name: "original_id"}, {Name: "title"}},
		FK: metadata.NewFKGroup([]*metadata.ForeignKey{
			{Columns: []string{"id"}, RefTable: "language", RefColumns: []string{"id"}},
			{Columns: []string{"original_id"}, RefTable: "language", RefColumns: []string{"id"}},
		}, nil),
	}}
	load := press(m, "enter")
	require.NotNil(t, load)
	press(m, "f")
	m.Update(load())
	require.True(t, m.schema.onForeignKey())
	require.Zero(t, m.schema.selectedNode().member)

	press(m, "g", "j", "enter", "j")
	require.Equal(t, "original_id", m.schema.selectedNode().label)
	press(m, "f")
	require.Contains(t, m.content(), "original_id → language.id")
	require.Equal(t, 1, m.schema.selectedNode().member)
	press(m, "/", "t", "i", "t", "enter", "f")
	require.Contains(t, m.notice, "hidden by filter")
	require.Equal(t, "tit", m.filter())
}

func TestModel_ForeignKeyFailedLoad(t *testing.T) {
	m := foreignKeyModel(t)
	m.fetcher = &fkFetcher{target: &metadata.Table{Name: "unavailable"}}
	load := press(m, "enter")
	require.NotNil(t, load)
	m.Update(load())
	require.Contains(t, m.content(), context.DeadlineExceeded.Error())
	require.Contains(t, m.content(), "b back")
	press(m, "b")
	require.Nil(t, m.tableErr)
	require.True(t, m.schema.onForeignKey())
	press(m, "enter", "left", "j")
	require.Equal(t, "@other", m.currentAddress())
	require.Empty(t, m.schema.history)
	require.Nil(t, m.schema.pending)
}

func TestModel_ForeignKeyTableRenamed(t *testing.T) {
	m := newTestModel(t)
	m.focusedSrc.Type = drivertype.SQLite
	m.focusedSrc.Location = m.focusedSrc.Location.WithType(drivertype.SQLite)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"child", "parent"}})
	// SQLite can return the new spelling of a table listed before a rename.
	child := &metadata.Table{Name: "CHILD", FK: metadata.NewFKGroup([]*metadata.ForeignKey{{RefTable: "parent"}}, nil)}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "child", meta: child})
	press(m, "enter", "f")
	require.Equal(t, "@test.child", m.currentAddress())
	press(m, "enter")
	require.Equal(t, "@test.parent", m.currentAddress())
	press(m, "b")
	require.True(t, m.schema.onForeignKey())
	require.Equal(t, "@test.child", m.currentAddress())
}

func TestModel_ForeignKeyColumnMatch(t *testing.T) {
	for _, driver := range []drivertype.Type{drivertype.DuckDB, drivertype.Pg} {
		t.Run(driver.String(), func(t *testing.T) {
			m := newTestModel(t)
			m.focusedSrc.Type = driver
			m.focusedSrc.Location = m.focusedSrc.Location.WithType(driver)
			m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"child", "p1", "p2"}})
			child := &metadata.Table{
				Name: "child", Columns: []*metadata.Column{{Name: "b"}},
				FK: metadata.NewFKGroup([]*metadata.ForeignKey{
					{Columns: []string{"a"}, RefTable: "p1"},
					{Columns: []string{"B"}, RefTable: "p2"},
				}, nil),
			}
			m.Update(tableMetaLoadedMsg{handle: "@test", tableName: child.Name, meta: child})
			press(m, "enter", "enter", "j", "enter", "j", "f")
			require.True(t, m.schema.onForeignKey())
			if driver == drivertype.DuckDB {
				require.Equal(t, "↗ p2", m.schema.selectedNode().label)
			} else {
				// On Postgres, b has no key. Start at the first visible key.
				require.Equal(t, "↗ p1", m.schema.selectedNode().label)
			}
		})
	}
}

func TestModel_ForeignKeySQLiteBytes(t *testing.T) {
	m := newTestModel(t)
	m.focusedSrc.Type = drivertype.SQLite
	m.focusedSrc.Location = m.focusedSrc.Location.WithType(drivertype.SQLite)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"child", "P\xfe", "P\xff"}})
	child := &metadata.Table{Name: "child", FK: metadata.NewFKGroup([]*metadata.ForeignKey{
		{RefTable: "p\xff", RefColumns: []string{"c\xff"}},
	}, nil)}
	parent := &metadata.Table{Name: "P\xff", Columns: []*metadata.Column{{Name: "C\xfe"}, {Name: "C\xff"}}}
	for _, md := range []*metadata.Table{child, parent} {
		m.Update(tableMetaLoadedMsg{handle: "@test", tableName: md.Name, meta: md})
	}
	press(m, "enter", "f", "enter")
	require.Equal(t, parent.Name, m.focusedTbl)
	require.Equal(t, "C\xff", m.schema.selectedNode().label)
}

func TestModel_ForeignKeyColumnFiltered(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"child"}})
	child := &metadata.Table{
		Name: "child", Columns: []*metadata.Column{{Name: "a_id"}, {Name: "other"}},
		FK: metadata.NewFKGroup([]*metadata.ForeignKey{
			{Columns: []string{"a_id"}, RefTable: "parent"},
			{Columns: []string{"other"}, RefTable: "a_id_archive"},
		}, nil),
	}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: child.Name, meta: child})
	press(m, "enter", "enter", "j", "enter", "j", "/", "a", "_", "i", "d", "enter")
	require.Equal(t, "a_id", m.schema.selectedNode().label)
	press(m, "f")
	require.Equal(t, "a_id", m.schema.selectedNode().label)
	require.Contains(t, m.notice, "hidden by filter")
	press(m, "esc", "f")
	require.Equal(t, "↗ parent", m.schema.selectedNode().label)
}

func incomingKeyModel(t *testing.T, names ...string) *Model {
	t.Helper()
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: names})
	key := &metadata.ForeignKey{Table: "child", Columns: []string{"pid"}, RefTable: "parent", RefColumns: []string{"id"}}
	parent := &metadata.Table{Name: "parent", FK: metadata.NewFKGroup(nil, []*metadata.ForeignKey{key})}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: parent.Name, meta: parent})
	m.fetcher = &fkFetcher{target: &metadata.Table{
		Name: "child", Columns: []*metadata.Column{{Name: "pid"}, {Name: "cid"}},
		FK: metadata.NewFKGroup([]*metadata.ForeignKey{{Columns: []string{"cid"}, RefTable: "country"}, key}, nil),
	}}
	return m
}

func TestModel_ForeignKeyIncomingPending(t *testing.T) {
	for _, action := range []string{"r", "b", "esc", "right", "enter", "fail"} {
		t.Run(action, func(t *testing.T) {
			m := incomingKeyModel(t, "parent", "child")
			m.focusedSrc.Type = drivertype.Pg
			m.focusedSrc.Location = m.focusedSrc.Location.WithType(drivertype.Pg)
			var preview string
			m.previewFn = func(_ context.Context, _ func(any), _, table string, _ int) { preview = table }
			if action == "fail" {
				m.fetcher = &fkFetcher{target: &metadata.Table{Name: "unavailable"}}
			}
			load := press(m, "enter", "f", "enter")
			require.NotNil(t, load)
			reply := load()
			require.Equal(t, "@test.parent", m.currentAddress())
			require.Empty(t, m.schema.history)
			_, label := m.loading()
			require.Equal(t, "Checking foreign key", label)
			if action != "fail" {
				if cmd := press(m, action); cmd != nil {
					cmd()
				}
			}
			m.Update(reply)
			switch action {
			case "enter":
				require.Equal(t, "pid", m.schema.selectedNode().label)
				require.Len(t, m.schema.history, 1)
			default:
				if action == "r" {
					require.Equal(t, "parent", preview)
				}
				if action == "fail" {
					require.Contains(t, m.notice, context.DeadlineExceeded.Error())
				}
				require.True(t, m.schema.onForeignKey())
				require.Equal(t, "@test.parent", m.currentAddress())
				require.Empty(t, m.schema.history)
			}
			require.Nil(t, m.stopTable)
			require.Nil(t, m.schema.pending)
		})
	}
}

func TestModel_ForeignKeyQueuedShortcut(t *testing.T) {
	for _, pg := range []bool{false, true} {
		m := incomingKeyModel(t, "parent", "child")
		if pg {
			m.focusedSrc.Type = drivertype.Pg
			m.focusedSrc.Location = m.focusedSrc.Location.WithType(drivertype.Pg)
		}
		load := press(m, "enter", "f", "enter")
		require.NotNil(t, load)
		press(m, "f")
		m.Update(load())
		require.True(t, m.schema.onForeignKey())
		require.Equal(t, "↗ parent", m.schema.selectedNode().label)
		press(m, "b", "enter", "f")
		require.Equal(t, "↗ parent", m.schema.selectedNode().label)
	}
}

func TestModel_ForeignKeyUnboundKey(t *testing.T) {
	m := foreignKeyModel(t)
	load := press(m, "enter")
	require.NotNil(t, load)
	press(m, "z")
	m.Update(load())
	require.Equal(t, "id", m.schema.selectedNode().label)
}

func TestModel_ForeignKeyDelayedBack(t *testing.T) {
	m := incomingKeyModel(t, "child", "parent")
	resize(m, 80, 12)
	// Leave the child expanded with its metadata load canceled.
	press(m, "enter", "enter", "j", "/", "p", "a", "r", "enter", "f")
	require.True(t, m.schema.onForeignKey())
	before := m.content()
	load := press(m, "enter")
	require.NotNil(t, load)
	m.Update(load())
	press(m, "b")
	require.Equal(t, before, m.content())
	// Returning to the expanded child should reuse the metadata.
	require.Nil(t, press(m, "esc", "g"))
	require.Contains(t, m.content(), "columns (2)")
}

func TestModel_ForeignKeyNarrowFooter(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: inventoryTables(10)[1:]})
	name := "inventory_00000"
	tbl := &metadata.Table{Name: name, FK: metadata.NewFKGroup([]*metadata.ForeignKey{{RefTable: name}}, nil)}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: name, meta: tbl})
	press(m, "enter", "enter", "j", "f", "enter")
	for _, hint := range []string{"f FKs", "enter follow"} {
		for width := 60; width <= 96; width++ {
			resize(m, width, 12)
			line := strings.Split(m.content(), "\n")[11]
			for _, want := range []string{hint, "b back", "esc collapse", "r rows"} {
				require.Contains(t, line, want, width)
			}
		}
		press(m, "f")
	}
}
