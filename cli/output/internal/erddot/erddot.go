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
	var fks []*metadata.ForeignKey
	for _, tbl := range tables {
		if tbl.FK != nil {
			fks = append(fks, tbl.FK.Outgoing...)
		}
	}
	return render(tables, newEdges(fks, byName))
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
	var fks []*metadata.ForeignKey
	if tbl.FK != nil {
		fks = slices.Concat(tbl.FK.Outgoing, tbl.FK.Incoming)
	}
	return render([]*metadata.Table{tbl}, newEdges(fks, cardIndex))
}

// Index returns a name→table lookup, for use as TableDiagram's cardIndex.
func Index(tables []*metadata.Table) map[string]*metadata.Table {
	return erdmodel.Index(tables)
}

// edge is a foreign key to draw.
type edge struct {
	fk *metadata.ForeignKey

	// parentCol and childCol are the columns that the edge joins. They're empty
	// if the foreign key doesn't say.
	parentCol, childCol string

	erdmodel.Edge
}

// isLoop reports whether e joins a table to itself.
func (e edge) isLoop() bool {
	return e.Parent == e.Child
}

// newEdges returns the edges for fks, sorted and without duplicates. It leaves
// out each foreign key that isn't drawn: see [erdmodel.Resolve].
func newEdges(fks []*metadata.ForeignKey, byName map[string]*metadata.Table) []edge {
	var edges []edge
	for _, fk := range fks {
		if e, ok := erdmodel.Resolve(fk, byName); ok {
			edges = append(edges, edge{fk: fk, Edge: e})
		}
	}
	edges = sortDedupEdges(edges)

	// An edge joins one column of each table, even for a composite key. Prefer a
	// column that no other foreign key of the child has: if several keys start
	// with tenant_id, that column doesn't tell them apart.
	type column struct{ table, name string }
	numKeys := map[column]int{}
	for _, e := range edges {
		for _, col := range e.fk.Columns {
			numKeys[column{e.Child, strings.ToLower(col)}]++
		}
	}
	for i := range edges {
		e := &edges[i]
		// Only consider the columns that are paired with one of the parent.
		cols := e.fk.Columns[:min(len(e.fk.Columns), len(e.fk.RefColumns))]
		n := max(0, slices.IndexFunc(cols, func(col string) bool {
			return numKeys[column{e.Child, strings.ToLower(col)}] == 1
		}))
		if n < len(e.fk.Columns) {
			e.childCol = e.fk.Columns[n]
		}
		if n < len(e.fk.RefColumns) {
			e.parentCol = e.fk.RefColumns[n]
		}
	}
	return edges
}

// node is a table in the diagram. The IDs and port names are generated, because
// the names in a schema can contain any character.
type node struct {
	// arrows holds the kinds of arrowhead that edges have at each column, by
	// index in cols. For the table as a whole, the index is -1.
	arrows map[int][]string

	id   string
	cols []*metadata.Column // Empty if the table is just a name.

	// loops are the edges from the table to itself.
	loops []edge
}

// tablePort is the port of a table as a whole, at its name. An edge ends there
// if its column isn't in the diagram.
const tablePort = "t"

// column returns the index in n.cols of the column with the given name, or -1.
// Some databases report a foreign key's columns as they were typed, so the case
// can differ. An empty name means that the database didn't say which column.
func (n *node) column(name string) int {
	if name == "" {
		return -1
	}
	i := slices.IndexFunc(n.cols, func(c *metadata.Column) bool { return c.Name == name })
	if i >= 0 {
		return i
	}
	equalFold := func(c *metadata.Column) bool { return strings.EqualFold(c.Name, name) }
	i = slices.IndexFunc(n.cols, equalFold)
	if i >= 0 && slices.ContainsFunc(n.cols[i+1:], equalFold) {
		return -1 // More than one: don't guess.
	}
	return i
}

// addArrow records that an edge has the given arrowhead at column col.
func (n *node) addArrow(col, arrow string) {
	i := n.column(col)
	if slices.Contains(n.arrows[i], arrow) {
		return
	}
	if n.arrows == nil {
		n.arrows = map[int][]string{}
	}
	n.arrows[i] = append(n.arrows[i], arrow)
	slices.Sort(n.arrows[i])
}

// port returns the name of the port at the i'th column for an edge with the
// given arrowhead. If i is -1, it's the port of the whole table.
//
// If the edges at a column have different arrowheads, each kind has its own
// port. Otherwise, they'd be drawn on top of each other, and "exactly one" would
// look like "zero or one".
func (n *node) port(i int, arrow string) string {
	port := tablePort
	if i >= 0 {
		port = fmt.Sprintf("c%d", i+1)
	}
	if len(n.arrows[i]) > 1 {
		port += "_" + arrow
	}
	return port
}

// end returns the end of an edge with the given arrowhead at column col.
//
// Every end has a port, because an edge to a port leaves the table on the side
// that faces the other table. Without a port, zuzu aims the edge at the center
// of the table, and it can then cut through the table above or below.
func (n *node) end(col, arrow string) string {
	return n.id + ":" + n.port(n.column(col), arrow)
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
	if !slices.ContainsFunc(edges, func(e edge) bool { return e.Label != "" && !e.isLoop() }) {
		// If an edge has a label, the renderer makes the gaps between tables half as
		// wide, but each edge spans at least two, with a bend between them. Without
		// that bend, edges can cut through the corner of a table, or double back if
		// they're between the same two tables. So, do the same if there are no labels.
		buf.WriteString("    ranksep=0.25;\n")
		buf.WriteString("    edge [minlen=2];\n")
	}
	// Set Graphviz's default sizes and margin, because the renderer's own
	// defaults differ.
	buf.WriteString(`    node [shape=plaintext, fontname="Helvetica", fontsize=14, fontcolor="` + colorText +
		`", margin="0.11,0.055"];` + "\n")
	buf.WriteString(`    edge [fontname="Helvetica", fontsize=10, color="` + colorMuted +
		`", fontcolor="` + colorMuted + `"];` + "\n")

	var allNodes []*node // First the nodes for withCols, in order.
	nodes := make(map[string]*node, len(withCols))
	newNode := func(name string, cols []*metadata.Column) {
		n := &node{id: fmt.Sprintf("t%d", len(allNodes)+1), cols: cols}
		allNodes = append(allNodes, n)
		nodes[name] = n
	}
	for _, t := range withCols {
		newNode(t.Name, t.Columns)
	}
	// A related table that's not in entities is just a name.
	var nameOnly []string
	for _, e := range edges {
		for _, name := range []string{e.Parent, e.Child} {
			if _, ok := nodes[name]; !ok {
				newNode(name, nil)
				nameOnly = append(nameOnly, name)
			}
		}
		if e.isLoop() {
			n := nodes[e.Parent] // Its ends have their own ports.
			n.loops = append(n.loops, e)
			continue
		}
		tail, head := arrowTokens(e.Card)
		nodes[e.Parent].addArrow(e.parentCol, tail)
		nodes[e.Child].addArrow(e.childCol, head)
	}

	for i, t := range withCols {
		writeEntity(buf, allNodes[i], t)
	}
	for _, name := range nameOnly {
		writeName(buf, nodes[name], name)
	}
	for _, e := range edges {
		if !e.isLoop() {
			writeEdge(buf, nodes, e)
		}
	}
	for _, n := range allNodes {
		writeLoops(buf, n)
	}
	buf.WriteString("}\n")
	return buf.String()
}

// writeEntity writes a single table, whose node is n, as a Graphviz HTML-like
// table label: a header row with the table name, then one row per column showing
// the column name and its type with any PK/FK marker. The label is emitted
// across multiple lines (Graphviz ignores whitespace between HTML-like
// elements) so the generated DOT stays readable.
func writeEntity(buf *strings.Builder, n *node, t *metadata.Table) {
	fkCols := erdmodel.FKColumnSet(t)
	fmt.Fprintf(buf, "    %s [label=<\n", n.id)
	buf.WriteString("        <table color=\"" + colorBorder + "\" border=\"0\" " +
		"cellborder=\"1\" cellspacing=\"0\" cellpadding=\"4\">\n")
	fmt.Fprintf(buf, "            <tr>%s</tr>\n", titleCell(n,
		`<b><font color="`+colorText+`">`+escapeLabel(t.Name)+`</font></b>`, ` bgcolor="`+colorHeader+`" colspan="2"`))
	for i, col := range t.Columns {
		typ := typeLabel(col.ColumnType, erdmodel.KeyMarker(col, fkCols))
		fmt.Fprintf(buf, "            <tr>%s<td align=\"left\">%s</td></tr>\n",
			portCell(n, i, escapeLabel(col.Name), ` align="left"`), typ)
	}
	buf.WriteString("        </table>\n")
	buf.WriteString("    >];\n")
}

// plainTable starts a table that's only for layout.
const plainTable = `<table border="0" cellborder="0" cellspacing="0" cellpadding="0">`

// titleCell returns the cell with the name of n's table, which is the port of
// the table as a whole. The label and attrs are as for portCell. If the table
// has loops, there's a pair of empty cells for each above the name. The top
// sides of these cells are the ports of the loop's ends.
func titleCell(n *node, label, attrs string) string {
	if len(n.loops) == 0 {
		return portCell(n, -1, label, attrs)
	}

	buf := &strings.Builder{}
	buf.WriteString(`<td` + attrs + ` cellpadding="0"><table border="0" cellborder="0" cellspacing="0" ` +
		`cellpadding="4"><tr><td cellpadding="0">` + plainTable + `<tr>`)
	for i := range n.loops {
		parent, child := loopPorts(i)
		fmt.Fprintf(buf, `<td port="%s" width="24"></td><td port="%s" width="24"></td>`, parent, child)
	}
	buf.WriteString(`</tr></table></td></tr><tr>` + portCell(n, -1, label, "") + `</tr></table></td>`)
	return buf.String()
}

// loopPorts returns the names of the ports of a table's i'th loop.
func loopPorts(i int) (parent, child string) {
	return fmt.Sprintf("p%d", i+1), fmt.Sprintf("q%d", i+1)
}

// portCell returns the cell with the name of the i'th column of n, or of the
// table itself if i is -1. The label is the escaped name, and attrs are
// attributes for the cell, other than its padding. The cell is also the port. If
// there are several ports, they're empty cells one above the other, beside the
// name, and high enough that the arrowheads don't overlap.
func portCell(n *node, i int, label, attrs string) string {
	arrows := n.arrows[i]
	if len(arrows) < 2 {
		return fmt.Sprintf(`<td port="%s"%s>%s</td>`, n.port(i, ""), attrs, label)
	}

	buf := &strings.Builder{}
	fmt.Fprintf(buf, `<td%s cellpadding="0">%s<tr><td rowspan="%d" cellpadding="4" align="left">%s</td>`,
		attrs, plainTable, len(arrows), label)
	for j, arrow := range arrows {
		if j > 0 {
			buf.WriteString("<tr>")
		}
		fmt.Fprintf(buf, `<td port="%s" height="10"></td></tr>`, n.port(i, arrow))
	}
	buf.WriteString("</table></td>")
	return buf.String()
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

// writeName writes a table that's shown as just its name, and whose node is n.
func writeName(buf *strings.Builder, n *node, name string) {
	fmt.Fprintf(buf, "    %s [label=<%s<tr>%s</tr></table>>];\n", n.id, plainTable, titleCell(n, escapeLabel(name), ""))
}

// writeEdge writes a single foreign-key relationship as a DOT edge from the
// parent (referenced/PK) table to the child (referencing/FK) table, with
// crow's-foot arrowheads encoding the cardinality and the constraint name
// as the edge label. nodes is keyed by table name.
func writeEdge(buf *strings.Builder, nodes map[string]*node, e edge) {
	tail, head := arrowTokens(e.Card)
	fmt.Fprintf(buf, "    %s -> %s [dir=both, arrowtail=%s, arrowhead=%s%s];\n",
		nodes[e.Parent].end(e.parentCol, tail), nodes[e.Child].end(e.childCol, head), tail, head, edgeLabel(e.Label))
}

// writeLoops writes the edges from table n to itself.
//
// The loops are side by side above the table, where the renderer makes room for
// them. At the side of the table, their labels could cover other edges. A label
// is often wider than its loop, so labels for each loop would overlap. Instead,
// there's one label with all of them, one above the other.
//
// The renderer moves a loop's label away from the center of the table, and
// further if the label is wide. So the label has to be on a loop at the center.
// If there's an even number of loops, that's an invisible one between the two
// in the middle.
func writeLoops(buf *strings.Builder, n *node) {
	var labels []string
	for _, e := range n.loops {
		if e.Label != "" {
			labels = append(labels, e.Label)
		}
	}
	allLabels := edgeLabel(labels...)
	middle := len(n.loops) / 2
	isEven := len(n.loops)%2 == 0
	if isEven && allLabels != "" {
		_, left := loopPorts(middle - 1)
		right, _ := loopPorts(middle)
		fmt.Fprintf(buf, "    %s:%s:n -> %s:%s:n [dir=none, color=\"transparent\"%s];\n",
			n.id, left, n.id, right, allLabels)
	}
	for i, e := range n.loops {
		var label string
		if i == middle && !isEven {
			label = allLabels
		}
		tail, head := arrowTokens(e.Card)
		parent, child := loopPorts(i)
		fmt.Fprintf(buf, "    %s:%s:n -> %s:%s:n [dir=both, arrowtail=%s, arrowhead=%s%s];\n",
			n.id, parent, n.id, child, tail, head, label)
	}
}

// edgeLabel returns the DOT attribute for an edge's label, with a line for each
// of lines. It returns "" if there are none, or if the only one is empty.
//
// The renderer puts the label on the edge, so the label has a background to
// hide the edge behind it. The renderer's own background is translucent.
func edgeLabel(lines ...string) string {
	if len(lines) == 0 || len(lines) == 1 && lines[0] == "" {
		return ""
	}
	buf := &strings.Builder{}
	buf.WriteString(`, label=<<table border="0" cellborder="0" cellspacing="0" cellpadding="2" bgcolor="white">`)
	for _, line := range lines {
		fmt.Fprintf(buf, `<tr><td><font color="%s">%s</font></td></tr>`, colorMuted, escapeLabel(line))
	}
	buf.WriteString("</table>>")
	return buf.String()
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
		if c := slices.Compare(a.fk.Columns, b.fk.Columns); c != 0 {
			return c
		}
		if c := slices.Compare(a.fk.RefColumns, b.fk.RefColumns); c != 0 {
			return c
		}
		if c := cmp.Compare(boolRank(a.Card.ParentOptional), boolRank(b.Card.ParentOptional)); c != 0 {
			return c
		}
		return cmp.Compare(boolRank(a.Card.ChildUnique), boolRank(b.Card.ChildUnique))
	})
	return slices.CompactFunc(edges, func(a, b edge) bool {
		return a.Edge == b.Edge && slices.Equal(a.fk.Columns, b.fk.Columns) &&
			slices.Equal(a.fk.RefColumns, b.fk.RefColumns)
	})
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
