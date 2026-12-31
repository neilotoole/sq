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
// rendered as edges with crow's-foot arrowheads.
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
	var edges []erdmodel.Edge
	for _, tbl := range tables {
		if tbl.FK == nil {
			continue
		}
		for _, fk := range tbl.FK.Outgoing {
			if e, ok := erdmodel.Resolve(fk, byName); ok {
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
	var edges []erdmodel.Edge
	if tbl.FK != nil {
		for _, fk := range tbl.FK.Outgoing {
			if e, ok := erdmodel.Resolve(fk, cardIndex); ok {
				edges = append(edges, e)
			}
		}
		for _, fk := range tbl.FK.Incoming {
			if e, ok := erdmodel.Resolve(fk, cardIndex); ok {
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

// render builds the DOT source: an entity node per table in entities that
// has columns, then a node with just a name for each other table that an edge
// refers to, followed by edges. The node IDs are generated: a table's name is
// only ever a label, so there's just one way that names are escaped. Returns
// "" when there is neither an entity node nor an edge to draw.
func render(entities []*metadata.Table, edges []erdmodel.Edge) string {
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
	// Set Graphviz's default colors, sizes and margin, because the renderer's
	// own defaults differ.
	buf.WriteString(`    node [shape=plaintext, fontname="Helvetica", fontsize=14, fontcolor="black", ` +
		`margin="0.11,0.055"];` + "\n")
	buf.WriteString(`    edge [fontname="Helvetica", fontsize=10, color="black", fontcolor="black"];` + "\n")

	var nodes int
	ids := make(map[string]string, len(withCols))
	newID := func(table string) string {
		nodes++
		id := fmt.Sprintf("t%d", nodes)
		ids[table] = id
		return id
	}
	for _, t := range withCols {
		writeEntity(buf, newID(t.Name), t)
	}
	for _, e := range edges {
		// A related table that's not in entities is just a name.
		for _, name := range []string{e.Parent, e.Child} {
			if _, ok := ids[name]; !ok {
				fmt.Fprintf(buf, "    %s [label=<%s>];\n", newID(name), escapeLabel(name))
			}
		}
	}
	for _, e := range edges {
		writeEdge(buf, ids, e)
	}
	buf.WriteString("}\n")
	return buf.String()
}

// writeEntity writes a single table, whose node ID is id, as a Graphviz
// HTML-like table label: a header row with the table name, then one row per
// column showing the column name and its type with any PK/FK marker. The label
// is emitted across multiple lines (Graphviz ignores whitespace between
// HTML-like elements) so the generated DOT stays readable.
func writeEntity(buf *strings.Builder, id string, t *metadata.Table) {
	fkCols := erdmodel.FKColumnSet(t)
	fmt.Fprintf(buf, "    %s [label=<\n", id)
	buf.WriteString("        <table color=\"black\" border=\"0\" cellborder=\"1\" cellspacing=\"0\" cellpadding=\"4\">\n")
	fmt.Fprintf(buf,
		"            <tr><td bgcolor=\"#e8e8e8\" colspan=\"2\"><b><font color=\"black\">%s</font></b></td></tr>\n",
		escapeLabel(t.Name))
	for _, col := range t.Columns {
		typ := escapeLabel(col.ColumnType)
		if marker := erdmodel.KeyMarker(col, fkCols); marker != "" {
			typ += " " + marker
		}
		fmt.Fprintf(buf,
			"            <tr><td align=\"left\">%s</td><td align=\"left\">%s</td></tr>\n",
			escapeLabel(col.Name), typ)
	}
	buf.WriteString("        </table>\n")
	buf.WriteString("    >];\n")
}

// writeEdge writes a single foreign-key relationship as a DOT edge from the
// parent (referenced/PK) table to the child (referencing/FK) table, with
// crow's-foot arrowheads encoding the cardinality and the constraint name
// as the edge label. ids maps each table's name to its node ID.
func writeEdge(buf *strings.Builder, ids map[string]string, e erdmodel.Edge) {
	tail, head := arrowTokens(e.Card)
	fmt.Fprintf(buf, "    %s -> %s [dir=both, arrowtail=%s, arrowhead=%s",
		ids[e.Parent], ids[e.Child], tail, head)
	if e.Label != "" {
		fmt.Fprintf(buf, ", label=<%s>", escapeLabel(e.Label))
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
func sortDedupEdges(edges []erdmodel.Edge) []erdmodel.Edge {
	slices.SortFunc(edges, func(a, b erdmodel.Edge) int {
		if c := cmp.Compare(a.Child, b.Child); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Parent, b.Parent); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Label, b.Label); c != 0 {
			return c
		}
		if c := cmp.Compare(boolRank(a.Card.ParentOptional), boolRank(b.Card.ParentOptional)); c != 0 {
			return c
		}
		return cmp.Compare(boolRank(a.Card.ChildUnique), boolRank(b.Card.ChildUnique))
	})
	return slices.CompactFunc(edges, func(a, b erdmodel.Edge) bool { return a == b })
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
