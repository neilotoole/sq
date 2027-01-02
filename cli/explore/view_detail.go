package explore

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// details aligns the short facts above the table or preview. All driver
// text goes through Printable before styling or measuring it.
type details struct {
	pr    *output.Printing
	lines []string
	width int
}

func (d *details) field(label, value string, style *colorz.Style) {
	if value == "" {
		return
	}
	indent := 14
	labelStyle := browse.Restyle(d.pr, d.pr.Muted, colorz.AttrBold, 0)
	val := browse.Quiet(d.pr, style)
	prefix := labelStyle(pad(label+":", indent))
	// On a narrow screen put the value under the label.
	if d.width-indent < 8 {
		d.lines = append(d.lines, labelStyle(label+":"))
		indent, prefix = 0, ""
	}
	for _, line := range browse.WrapPath(stringz.Printable(value), d.width-indent) {
		d.lines = append(d.lines, prefix+val(line))
		prefix = strings.Repeat(" ", indent)
	}
}

func (d *details) section(title string) {
	if len(d.lines) > 0 {
		d.lines = append(d.lines, "")
	}
	d.lines = append(d.lines, browse.Subheading(d.pr, title), "")
}

func (d *details) problem(err error) {
	text := ansi.Wrap(stringz.Printable(d.pr.ErrText(err)), d.width, "")
	for _, line := range strings.Split(text, "\n") {
		d.lines = append(d.lines, d.pr.Error.Sprint(line))
	}
	d.lines = append(d.lines, "", "R"+d.pr.Muted.Sprint(" reload metadata"))
}

func (d *details) source(m *Model) {
	s := m.focusedSrc
	d.field("Driver", string(s.Type()), d.pr.Name)
	d.field("Location", s.Location.Display(), d.pr.Location)
	if m.namesErr != nil {
		d.problem(m.namesErr)
		return
	}
	if md := m.overview; md != nil {
		// Document drivers may report the scratch database's metadata.
		if md.DBDriver == "" || md.Driver == md.DBDriver {
			d.field("Database", md.DBProduct, d.pr.Muted)
			d.field("Catalog", md.Catalog, d.pr.Name)
			d.field("Schema", md.Schema, d.pr.Name)
		}
		if md.Size != nil {
			d.field("Size", stringz.FormatSize(md.Size), d.pr.Number)
		}
	} else if m.overviewErr != nil {
		d.problem(m.overviewErr)
	}
	if !m.schema.loaded {
		d.lines = append(d.lines, "", d.pr.Hint.Sprint("Loading tables…"))
		return
	}
	if len(m.schema.tables) == 0 {
		d.lines = append(d.lines, "", d.pr.Hint.Sprint("No tables or views."))
		return
	}
	d.section(fmt.Sprintf("TABLES AND VIEWS (%d)", len(m.schema.tables)))
	for _, n := range m.schema.entries {
		line := d.pr.Name.Sprint(stringz.Printable(n.label))
		if n.kind == nodeTableGroup {
			line += d.pr.Muted.Sprint(" (" + n.groupCount() + ")")
		}
		d.lines = append(d.lines, line)
	}
}

func (d *details) tableGroup(g *schemaNode) {
	d.field("Tables", g.groupCount(), d.pr.Number)
	d.field("First", g.children[0].tableName, d.pr.Name)
	d.field("Last", g.children[len(g.children)-1].tableName, d.pr.Name)
}

func (d *details) column(c *metadata.Column) {
	d.field("Position", strconv.FormatInt(c.Position, 10), d.pr.Number)
	d.field("Column type", c.ColumnType, d.pr.Name)
	d.field("Base type", c.BaseType, d.pr.Name)
	d.field("Kind", fmt.Sprint(c.Kind), d.pr.Name)
	d.field("Nullable", strconv.FormatBool(c.Nullable), d.pr.Bool)
	if c.PrimaryKey {
		d.field("Primary key", "yes", d.pr.Tag)
	}
	d.field("Default", c.DefaultValue, d.pr.String)
	d.field("Comment", c.Comment, d.pr.Muted)
}

func (d *details) tableFacts(t *metadata.Table) {
	pr := d.pr
	if t.Comment != "" {
		d.lines = append(d.lines, strings.Split(ansi.Wrap(stringz.Printable(t.Comment), d.width, ""), "\n")...)
		d.lines = append(d.lines, "")
	}
	d.field("Type", t.TableType, pr.Name)
	d.field("Error", t.Error, pr.Error)
	if t.RowCount != nil {
		d.field("Rows", strconv.FormatInt(*t.RowCount, 10), pr.Number)
	}
	if t.Size != nil {
		d.field("Size", stringz.FormatSize(t.Size), pr.Number)
	}
}

func (d *details) columns(columns []*metadata.Column) {
	pr := d.pr
	d.section(fmt.Sprintf("COLUMNS (%d)", len(columns)))
	types := make([]string, len(columns))
	var names, typeWidth int
	for i, c := range columns {
		names = max(names, ansi.StringWidth(stringz.Printable(c.Name)))
		if typ := cmp.Or(c.ColumnType, c.BaseType); typ != "" {
			types[i] = pr.String.Sprint(stringz.Printable(typ))
		} else if c.Kind != kind.Unknown {
			types[i] = pr.String.Sprint(c.Kind.String()) + pr.Muted.Sprint(" (inferred)")
		}
		typeWidth = max(typeWidth, ansi.StringWidth(types[i]))
	}
	for i, c := range columns {
		var tags []string
		if c.PrimaryKey {
			tags = append(tags, pr.Tag.Sprint("PK"))
		}
		if !c.Nullable {
			tags = append(tags, pr.Muted.Sprint("NOT NULL"))
		}
		// Give the type only as much padding as will fit beside its tags.
		flags := strings.Join(tags, "  ")
		typ := types[i]
		if flags != "" {
			space := max(0, d.width-names-4-ansi.StringWidth(flags))
			typ = pad(typ, min(typeWidth, space)) + "  " + flags
		}
		d.lines = append(d.lines, pad(pr.Name.Sprint(stringz.Printable(c.Name)), names)+"  "+typ)
	}
}

func (d *details) table(t *metadata.Table, node *schemaNode) {
	pr := d.pr
	name := func(s string) string { return pr.Name.Sprint(stringz.Printable(s)) }
	cols := func(s []string) string { return name(strings.Join(s, ", ")) }
	all := node.kind == nodeTable
	if all {
		d.tableFacts(t)
	}
	if len(t.Columns) > 0 && (all || node.kind == nodeGroupColumns) {
		d.columns(t.Columns)
	}
	if all && strings.TrimSpace(t.ViewDefinition) != "" {
		d.section("VIEW DEFINITION")
		// Preserve SQL line breaks and indentation before escaping terminal controls.
		for line := range strings.SplitSeq(strings.Trim(t.ViewDefinition, "\r\n"), "\n") {
			line = strings.ReplaceAll(strings.TrimSuffix(line, "\r"), "\t", "    ")
			d.lines = append(d.lines, strings.Split(ansi.Wrap(stringz.Printable(line), d.width, ""), "\n")...)
		}
	}
	if len(t.Indexes) > 0 && (all || node.kind == nodeGroupIndexes || node.kind == nodeIndex) {
		d.section("INDEXES")
		for i, idx := range t.Indexes {
			if node.kind == nodeIndex && i != node.member {
				continue
			}
			tag := ""
			if idx.Primary {
				tag = pr.Tag.Sprint("  PK")
			} else if idx.Unique {
				tag = pr.Tag.Sprint("  UNIQUE")
			}
			d.lines = append(d.lines, name(idx.Name)+"  ("+cols(idx.Columns)+")"+tag)
		}
	}
	if t.FK != nil && len(t.FK.Outgoing)+len(t.FK.Incoming) > 0 &&
		(all || node.kind == nodeGroupFK || node.kind == nodeFK) {
		d.section("FOREIGN KEYS")
		for i, fk := range t.FK.Outgoing {
			if node.kind == nodeFK && i != node.member {
				continue
			}
			d.lines = append(d.lines, cols(fk.Columns)+" → "+name(fkRefName(fk))+"."+cols(fk.RefColumns))
		}
		for i, fk := range t.FK.Incoming {
			if node.kind == nodeFK && len(t.FK.Outgoing)+i != node.member {
				continue
			}
			d.lines = append(d.lines, cols(fk.RefColumns)+" ← "+name(fk.Table)+"."+cols(fk.Columns))
		}
	}
	if len(t.UniqueConstraints) > 0 && (all || node.kind == nodeGroupUniques || node.kind == nodeUnique) {
		d.section("UNIQUE CONSTRAINTS")
		for i, uc := range t.UniqueConstraints {
			if node.kind == nodeUnique && i != node.member {
				continue
			}
			d.lines = append(d.lines, name(uc.Name)+"  ("+cols(uc.Columns)+")")
		}
	}
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func (m *Model) scrollDetail(msg tea.KeyPressMsg) tea.Cmd {
	k := m.keys
	step := max(1, m.width/4)
	switch {
	case key.Matches(msg, k.Up):
		m.scroll--
	case key.Matches(msg, k.Down):
		m.scroll++
	case key.Matches(msg, k.Top):
		m.scroll = 0
	case key.Matches(msg, k.Bottom):
		m.scroll = math.MaxInt
	case key.Matches(msg, k.Left):
		if m.pan == 0 {
			return m.focus(paneSchema)
		}
		m.pan -= step
	case key.Matches(msg, k.Right):
		m.pan += step
	case key.Matches(msg, k.Enter, k.Space):
		return m.focus(paneSchema)
	case msg.Code == tea.KeyPgUp:
		m.scroll -= max(1, m.height-9)
	case msg.Code == tea.KeyPgDown:
		m.scroll += max(1, m.height-9)
	}
	return nil
}

func (m *Model) detailView(width, height int) []string {
	pr := m.cfg.Pr
	d := details{pr: pr, width: width}
	n := m.schema.selectedNode()
	switch {
	case m.sources.selectedSource() == nil:
		d.lines = []string{pr.Hint.Sprint("No matching sources. Press esc to clear.")}
	case m.focused == paneSources:
		d.source(m)
	case m.preview != nil:
		return m.previewView(width, height)
	case m.namesErr != nil:
		d.problem(m.namesErr)
	case m.tableErr != nil:
		d.problem(m.tableErr)
	case n != nil && n.kind == nodeTableGroup:
		d.tableGroup(n)
		if m.focused == paneSchema {
			d.lines = append(d.lines, "", pr.Hint.Sprint("Press enter to "+n.expandAction()))
		}
	case m.schema.loaded && m.schema.restoreGroup != "" && m.schema.filter == "":
		d.lines = []string{pr.Warning.Sprint("Group no longer exists.")}
		if len(m.schema.visible) > 0 {
			d.lines = append(d.lines, "", pr.Hint.Sprint("Select a table with ↑/↓."))
		} else {
			d.lines = append(d.lines, "", pr.Hint.Sprint("No tables or views."))
		}
	case m.schema.loaded && n == nil:
		text := "No tables or views."
		if m.schema.filter != "" {
			text = "No matches. Press esc to clear."
		}
		d.lines = []string{pr.Hint.Sprint(text)}
	default:
		tbl, col := m.schema.selectedDetail()
		switch {
		case col != nil:
			d.column(col)
		case tbl != nil:
			d.table(tbl, n)
		default:
			d.lines = []string{pr.Hint.Sprint("Loading…")}
		}
	}
	return m.viewport(d.lines, width, height)
}

// viewport scrolls the metadata pane and marks clipped lines.
func (m *Model) viewport(lines []string, width, height int) []string {
	pr := m.cfg.Pr
	widest := 0
	for _, s := range lines {
		widest = max(widest, ansi.StringWidth(s))
	}
	m.pan = max(0, min(m.pan, widest-width))
	var out []string
	write := func(s string) {
		if m.pan > 0 {
			s = ansi.TruncateLeft(s, m.pan, "")
		}
		out = append(out, ansi.Truncate(strings.TrimRight(s, " "), width, "…"))
	}
	top := 0
	if m.scroll > 0 && len(lines) > height && height >= 3 {
		top = 1
	}
	m.scroll = max(0, min(m.scroll, len(lines)-height+top))
	if top == 1 {
		out = append(out, pr.Muted.Sprintf("↑ %d more", m.scroll))
	}
	n := height - top
	more := len(lines)-m.scroll > n && n > 1
	if more {
		n--
	}
	end := min(m.scroll+n, len(lines))
	for _, line := range lines[m.scroll:end] {
		write(line)
	}
	if more {
		out = append(out, pr.Muted.Sprintf("↓ %d more", len(lines)-end))
	}
	return out
}
