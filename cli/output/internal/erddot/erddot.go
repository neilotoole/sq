// Package erddot generates Graphviz DOT source describing an
// entity-relationship diagram from sq table metadata. It returns the bare
// DOT source (a "digraph") for a renderer to draw as SVG or PNG (see package
// erdimgw); it does not itself render an image.
//
// erddot is the Graphviz counterpart to package mermaid: both consume the
// same schema metadata and share foreign-key cardinality inference via
// package erdmodel, so the relationships they draw agree for a given
// schema. Entities are rendered as Graphviz HTML-like table labels (one row
// per column, with the column's type and PK/FK markers); foreign keys are
// rendered as edges with crow's-foot arrowheads, from key column to key column.
package erddot

import (
	"cmp"
	"fmt"
	"html"
	"slices"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/cli/output/internal/erdmodel"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// SourceDiagram returns the whole-source DOT diagram: an entity node for
// every table that has columns, plus an edge for every in-source outgoing
// foreign key. Returns "" when there is nothing to draw.
func SourceDiagram(tables []*metadata.Table) string {
	byName := erdmodel.Index(tables)
	var edges []edge
	for _, tbl := range tables {
		if tbl.FK == nil {
			continue
		}
		for _, fk := range tbl.FK.Outgoing {
			if e, ok := resolve(fk, byName); ok {
				edges = append(edges, e)
			}
		}
	}
	return render(tables, sortDedupEdges(edges))
}

// TableDiagram returns a focused DOT diagram for tbl: tbl's own entity node
// (its columns) plus an edge for every foreign key it participates in.
// Related tables are rendered as bare, column-less nodes — the edges point
// at just the neighbor's name. cardIndex, when non-nil, supplies neighbor
// tables for cardinality inference (pass Index(tables) in a whole-source
// context); pass nil for a single-table inspect, where only tbl is known.
// Returns "" when there is nothing to draw.
func TableDiagram(tbl *metadata.Table, cardIndex map[string]*metadata.Table) string {
	if cardIndex == nil {
		cardIndex = map[string]*metadata.Table{tbl.Name: tbl}
	}
	var edges []edge
	if tbl.FK != nil {
		for _, fk := range tbl.FK.Outgoing {
			if e, ok := resolve(fk, cardIndex); ok {
				edges = append(edges, e)
			}
		}
		for _, fk := range tbl.FK.Incoming {
			if e, ok := resolve(fk, cardIndex); ok {
				edges = append(edges, e)
			}
		}
	}
	return render([]*metadata.Table{tbl}, sortDedupEdges(edges))
}

// Index returns a name→table lookup, for use as TableDiagram's cardIndex.
func Index(tables []*metadata.Table) map[string]*metadata.Table {
	return erdmodel.Index(tables)
}

// edge is a foreign key to draw. The columns say which rows of the two tables
// the edge joins. For a composite key, that's the first column of the key.
type edge struct {
	parentCol, childCol string
	erdmodel.Edge
}

// resolve returns the edge for fk. It returns false if fk isn't drawn: see
// [erdmodel.Resolve].
func resolve(fk *metadata.ForeignKey, byName map[string]*metadata.Table) (edge, bool) {
	e, ok := erdmodel.Resolve(fk, byName)
	if !ok {
		return edge{}, false
	}
	res := edge{Edge: e}
	if len(fk.RefColumns) > 0 {
		res.parentCol = fk.RefColumns[0]
	}
	if len(fk.Columns) > 0 {
		res.childCol = fk.Columns[0]
	}
	return res, true
}

// node is a table in the diagram. The IDs and port names are generated, because
// the names in a schema can contain any character.
type node struct {
	ports map[string]string // Port of each column, by column name.
	id    string
}

// tablePort is the port of a whole table. An edge ends there if its column
// isn't in the diagram.
const tablePort = "t"

// end returns the end of an edge at column col of the table.
//
// Every end has a port, because an edge to a port leaves the table on the side
// that faces the other table. Without a port, zuzu aims the edge at the center
// of the table, and it can then cut through the table above or below.
func (n node) end(col string) string {
	return n.id + ":" + cmp.Or(n.ports[col], tablePort)
}

// The colors of a diagram. They're for a white background, and each text color
// has a contrast of at least 4.5 to 1 with it.
const (
	colorText   = "black"
	colorMuted  = "#5f6f84" // Types, lines and their labels.
	colorPK     = "#b45309"
	colorFK     = "#1d5fbf"
	colorBorder = "#9aa7b8"
	colorHeader = "#dbe8f8"
)

// render builds the DOT source: an entity node per table in entities that
// has columns, then a node with just a name for each other table that an edge
// refers to, followed by edges. The node IDs are generated: a table's name is
// only ever a label, so there's just one way that names are escaped. Returns
// "" when there is neither an entity node nor an edge to draw.
func render(entities []*metadata.Table, edges []edge) string {
	var withCols []*metadata.Table
	for _, t := range entities {
		if len(t.Columns) > 0 {
			withCols = append(withCols, t)
		}
	}
	if len(withCols) == 0 && len(edges) == 0 {
		return ""
	}

	buf := &strings.Builder{}
	buf.WriteString("digraph erd {\n")
	buf.WriteString("    rankdir=LR;\n")
	// Set Graphviz's default sizes and margin, because the renderer's own
	// defaults differ.
	buf.WriteString(`    node [shape=plaintext, fontname="Helvetica", fontsize=14, fontcolor="` + colorText +
		`", margin="0.11,0.055"];` + "\n")
	buf.WriteString(`    edge [fontname="Helvetica", fontsize=10, color="` + colorMuted +
		`", fontcolor="` + colorMuted + `"];` + "\n")

	nodes := make(map[string]node, len(withCols))
	for _, t := range withCols {
		nodes[t.Name] = writeEntity(buf, len(nodes)+1, t)
	}
	for _, e := range edges {
		// A related table that's not in entities is just a name.
		for _, name := range []string{e.Parent, e.Child} {
			if _, ok := nodes[name]; !ok {
				nodes[name] = writeName(buf, len(nodes)+1, name)
			}
		}
	}
	for _, e := range edges {
		writeEdge(buf, nodes, e)
	}
	buf.WriteString("}\n")
	return buf.String()
}

// writeEntity writes a single table, the num'th node, as a Graphviz HTML-like
// table label: a header row with the table name, then one row per column showing
// the column name and its type with any PK/FK marker. The label is emitted
// across multiple lines (Graphviz ignores whitespace between HTML-like
// elements) so the generated DOT stays readable.
func writeEntity(buf *strings.Builder, num int, t *metadata.Table) node {
	n := node{id: fmt.Sprintf("t%d", num), ports: make(map[string]string, len(t.Columns))}
	fkCols := erdmodel.FKColumnSet(t)
	fmt.Fprintf(buf, "    %s [label=<\n", n.id)
	buf.WriteString("        <table port=\"" + tablePort + "\" color=\"" + colorBorder + "\" border=\"0\" " +
		"cellborder=\"1\" cellspacing=\"0\" cellpadding=\"4\">\n")
	fmt.Fprintf(buf,
		"            <tr><td bgcolor=\"%s\" colspan=\"2\"><b><font color=\"%s\">%s</font></b></td></tr>\n",
		colorHeader, colorText, escapeLabel(t.Name))
	for i, col := range t.Columns {
		port := fmt.Sprintf("c%d", i+1)
		n.ports[col.Name] = port
		typ := typeLabel(col.ColumnType, erdmodel.KeyMarker(col, fkCols))
		fmt.Fprintf(buf,
			"            <tr><td port=\"%s\" align=\"left\">%s</td><td align=\"left\">%s</td></tr>\n",
			port, escapeLabel(col.Name), typ)
	}
	buf.WriteString("        </table>\n")
	buf.WriteString("    >];\n")
	return n
}

// typeLabel returns the label of a column's type, followed by marker, which is
// "PK", "FK", "PK,FK" or empty: see [erdmodel.KeyMarker].
func typeLabel(typ, marker string) string {
	var parts []string
	if typ != "" {
		parts = append(parts, fmt.Sprintf(`<font color="%s">%s</font>`, colorMuted, escapeLabel(typ)))
	}
	if marker != "" {
		parts = append(parts, markerReplacer.Replace(marker))
	}
	return strings.Join(parts, " ")
}

var markerReplacer = strings.NewReplacer(
	"PK", `<b><font color="`+colorPK+`">PK</font></b>`,
	"FK", `<b><font color="`+colorFK+`">FK</font></b>`,
	",", `<font color="`+colorMuted+`">,</font>`,
)

// writeName writes the num'th node, a table that's shown as just its name.
func writeName(buf *strings.Builder, num int, name string) node {
	n := node{id: fmt.Sprintf("t%d", num)}
	fmt.Fprintf(buf, "    %s [label=<<table port=\"%s\" border=\"0\" cellborder=\"0\" cellspacing=\"0\" "+
		"cellpadding=\"0\"><tr><td>%s</td></tr></table>>];\n", n.id, tablePort, escapeLabel(name))
	return n
}

// writeEdge writes a single foreign-key relationship as a DOT edge from the
// parent (referenced/PK) table to the child (referencing/FK) table, with
// crow's-foot arrowheads encoding the cardinality and the constraint name
// as the edge label. nodes is keyed by table name.
//
// The renderer puts the label on the edge, so the label has a background to
// hide the edge behind it. The renderer's own background is translucent.
func writeEdge(buf *strings.Builder, nodes map[string]node, e edge) {
	tail, head := arrowTokens(e.Card)
	fmt.Fprintf(buf, "    %s -> %s [dir=both, arrowtail=%s, arrowhead=%s",
		nodes[e.Parent].end(e.parentCol), nodes[e.Child].end(e.childCol), tail, head)
	if e.Label != "" {
		fmt.Fprintf(buf, ", label=<<table border=\"0\" cellborder=\"0\" cellspacing=\"0\" cellpadding=\"2\" "+
			"bgcolor=\"white\"><tr><td><font color=\"%s\">%s</font></td></tr></table>>",
			colorMuted, escapeLabel(e.Label))
	}
	buf.WriteString("];\n")
}

// arrowTokens maps a renderer-neutral cardinality to Graphviz crow's-foot
// arrow types. tail is drawn at the parent (referenced/PK) end, head at the
// child (referencing/FK) end:
//
//   - parent: "teeodot" (zero-or-one) when optional, else "tee" (exactly one)
//   - child: "tee" (one-to-one) when unique, else "crowodot" (zero-or-many)
func arrowTokens(c erdmodel.Cardinality) (tail, head string) {
	tail = "tee"
	if c.ParentOptional {
		tail = "teeodot"
	}
	head = "crowodot"
	if c.ChildUnique {
		head = "tee"
	}
	return tail, head
}

// sortDedupEdges sorts edges into a deterministic order and removes exact
// duplicates.
func sortDedupEdges(edges []edge) []edge {
	slices.SortFunc(edges, func(a, b edge) int {
		if c := cmp.Compare(a.Child, b.Child); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Parent, b.Parent); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Label, b.Label); c != 0 {
			return c
		}
		if c := cmp.Compare(a.childCol, b.childCol); c != 0 {
			return c
		}
		if c := cmp.Compare(a.parentCol, b.parentCol); c != 0 {
			return c
		}
		if c := cmp.Compare(boolRank(a.Card.ParentOptional), boolRank(b.Card.ParentOptional)); c != 0 {
			return c
		}
		return cmp.Compare(boolRank(a.Card.ChildUnique), boolRank(b.Card.ChildUnique))
	})
	return slices.CompactFunc(edges, func(a, b edge) bool { return a == b })
}

// boolRank maps false→0, true→1 for deterministic edge ordering.
func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// maxTextLen is the maximum length of a name or type in a diagram, in
// characters. Few databases allow a name as long as this, but SQLite has no
// limit, and drawing a PNG gets very slow for a text with tens of thousands of
// characters.
const maxTextLen = 1000

// escapeLabel renders s as text inside a Graphviz HTML-like label, escaping
// the XML metacharacters (&, <, >, ", '). Graphviz unescapes these when it
// parses the label, so the displayed text matches the original. A control
// character, which could split the label or be invalid in XML, becomes a
// space. If s is longer than maxTextLen, the end is replaced with an ellipsis.
func escapeLabel(s string) string {
	// There are at least as many bytes as characters, so this skips the
	// conversion for almost every s.
	if len(s) > maxTextLen {
		if chars := []rune(s); len(chars) > maxTextLen {
			s = string(chars[:maxTextLen-1]) + "…"
		}
	}

	return html.EscapeString(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case r == '\uFFFE', r == '\uFFFF': // Not valid in XML.
			return unicode.ReplacementChar
		default:
			return r
		}
	}, s))
}
