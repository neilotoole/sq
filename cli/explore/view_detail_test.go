package explore

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestDetails_Source(t *testing.T) {
	m := newTestModel(t)
	m.focusedSrc.Location = m.focusedSrc.Location.WithText("postgres://test:secret@localhost/db")
	m.focusedSrc.Location = m.focusedSrc.Location.WithType("postgres")
	size := int64(1024)
	m.Update(sourceOverviewLoadedMsg{handle: "@test", meta: &metadata.Source{
		DBProduct: "PostgreSQL 16", Location: location.Parse(drivertype.None, "sensitive"), Size: &size,
	}})
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"abc", "def"}})
	v := m.content()
	for _, want := range []string{"@test", "PostgreSQL 16", "1.0KB", "TABLES AND VIEWS (2)", "localhost"} {
		require.Contains(t, v, want)
	}
	require.NotContains(t, v, "secret")
	require.NotContains(t, v, "sensitive")
}

func TestDetails_NarrowField(t *testing.T) {
	m := newTestModel(t)
	d := details{pr: m.cfg.Pr, width: 14}
	d.field("Location", "/tmp/records/cities.csv", d.pr.Location)
	require.Equal(t, []string{"Location:", "/tmp/records/", "cities.csv"}, d.lines)
}

func TestDetails_ProblemScrubbed(t *testing.T) {
	m := newTestModel(t)
	scrubbing(m, "hunter2pass")
	// Narrow enough that wrapping would split the password, were it not masked first.
	d := details{pr: m.cfg.Pr, width: 8}
	d.problem(errors.New("cannot open hunter2pass"))
	got := strings.Join(d.lines, "\n")
	require.Contains(t, got, "xxxxx")
	require.NotContains(t, got, "hunter")
}

func TestDetails_Table(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
	tmd := &metadata.Table{Name: "film", RowCount: new(int64(1000)), TableType: "table", Columns: []*metadata.Column{
		{Name: "id", BaseType: "int", PrimaryKey: true}, {Name: "title", BaseType: "text"},
	}}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "film", meta: tmd})
	press(m, "enter")
	v := m.content()
	for _, want := range []string{"@test.film", "Rows:", "1000", "id", "title", "PK"} {
		require.Contains(t, v, want)
	}
	require.NotContains(t, v, "INDEXES")
	require.NotContains(t, v, "FOREIGN KEYS")
	require.NotContains(t, v, "VIEW DEFINITION")
	tmd.RowCount = nil
	require.NotContains(t, m.content(), "Rows:")
}

func TestDetails_View(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"slow"}})
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "slow", meta: &metadata.Table{
		Name: "slow", TableType: "view", RowCount: new(int64(1)),
		Columns:        []*metadata.Column{{Name: "total", Kind: kind.Int, Nullable: true}},
		ViewDefinition: "CREATE VIEW slow AS\r\n  SELECT sum(i) AS total FROM seq",
	}})
	press(m, "enter")
	detail := strings.Join(m.detailView(48, 20), "\n")
	require.Contains(t, detail, "COLUMNS (1)\n\ntotal  int (inferred)\n\n"+
		"VIEW DEFINITION\n\nCREATE VIEW slow AS\n  SELECT sum(i) AS total FROM seq")

	press(m, "enter", "j")
	require.Contains(t, m.content(), "total  int (inferred)")
	require.NotContains(t, m.content(), "VIEW DEFINITION")
	press(m, "enter", "j")
	require.Contains(t, m.content(), "Kind:")
	require.NotContains(t, m.content(), "CREATE VIEW")
}

func TestDetails_ColumnTypes(t *testing.T) {
	m := newTestModel(t)
	m.cfg.Pr.EnableColor(true)
	d := details{pr: m.cfg.Pr, width: 50}
	d.columns([]*metadata.Column{
		{Name: "price", ColumnType: "DECIMAL(5,2)", BaseType: "DECIMAL", Kind: kind.Decimal},
		{Name: "label", BaseType: "TEXT", Kind: kind.Text, Nullable: true},
		{Name: "total", Kind: kind.Int},
		{Name: "other", Kind: kind.Unknown, Nullable: true},
	})
	lines := ansi.Strip(strings.Join(d.lines, "\n"))
	require.Contains(t, lines, "price  DECIMAL(5,2)    NOT NULL")
	require.Contains(t, lines, "label  TEXT\n")
	require.Contains(t, lines, "total  int (inferred)  NOT NULL")
	require.Equal(t, 1, strings.Count(lines, "(inferred)"))
}

func TestDetails_ViewDefinition(t *testing.T) {
	m := newTestModel(t)
	d := details{pr: m.cfg.Pr, width: 16}
	tbl := &metadata.Table{
		TableType: "materialized view", RowCount: nil,
		ViewDefinition: "SELECT id, name FROM film\n\n\tWHERE id > 0\n-- \x1b[2J\n",
	}
	d.table(tbl, &schemaNode{kind: nodeTable})
	_, def, ok := strings.Cut(strings.Join(d.lines, "\n"), "VIEW DEFINITION\n\n")
	require.True(t, ok)
	require.Equal(t, "SELECT id, name\nFROM film\n\n    WHERE id > 0\n-- ·[2J", def)
}

func TestDetails_ForeignKeys(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "film", meta: &metadata.Table{
		Name: "film",
		FK: &metadata.FKGroup{
			Outgoing: []*metadata.ForeignKey{
				{Columns: []string{"language_id"}, RefTable: "lang", RefColumns: []string{"id"}},
				{Columns: []string{"original_id"}, RefTable: "lang", RefColumns: []string{"id"}},
			},
			Incoming: []*metadata.ForeignKey{
				{Table: "inventory", Columns: []string{"film_id"}, RefColumns: []string{"id"}},
			},
		},
	}})
	press(m, "enter", "enter", "j", "enter")
	require.Contains(t, m.content(), "language_id → lang.id")
	require.Contains(t, m.content(), "original_id → lang.id")

	// The outgoing keys share the same label in the tree.
	press(m, "j", "j")
	require.Contains(t, m.content(), "original_id → lang.id")
	require.NotContains(t, m.content(), "language_id → lang.id")
	press(m, "j")
	require.Contains(t, m.content(), "id ← inventory.film_id")
	require.NotContains(t, m.content(), "original_id → lang.id")
}

func TestPreviewLines(t *testing.T) {
	m := newTestModel(t)
	pr := m.cfg.Pr
	pr.EnableColor(true)
	meta, rows := tablew.SampleRecords()
	m.preview = &previewBuffer{meta: meta, rows: rows}
	lines := m.previewView(100, 12)
	require.Len(t, lines, 4)
	require.Contains(t, lines[1], "PENELOPE")
	require.Contains(t, lines[1], "NULL")
	require.NotEqual(t, ansi.Strip(lines[1]), lines[1])
	pr.EnableColor(false)
	text := "A\n\x1b[31m" + strings.Repeat("表", 60)
	m.preview = &previewBuffer{
		meta: record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "a\tname"}, "")},
		rows: []record.Record{{text}},
	}
	lines = m.previewView(100, 12)
	require.Len(t, lines, 3)
	require.NotContains(t, strings.Join(lines, ""), "\x1b")
	require.True(t, utf8.ValidString(lines[1]))
	require.Contains(t, lines[1], "…")
	require.True(t, strings.HasPrefix(lines[1], "▸ "))
	require.LessOrEqual(t, ansi.StringWidth(strings.TrimPrefix(lines[1], "▸ ")), 40)
	require.Equal(t, text, m.preview.rows[0][0])
}

func TestDetails_TableError(t *testing.T) {
	m := newTestModel(t)
	d := details{pr: m.cfg.Pr, width: 60}
	d.table(&metadata.Table{
		TableType: "virtual", RowCount: nil, Error: "no such module: sq_missing",
	}, &schemaNode{kind: nodeTable})
	require.Contains(t, strings.Join(d.lines, "\n"), "Error:        no such module: sq_missing")
}
