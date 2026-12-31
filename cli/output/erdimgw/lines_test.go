package erdimgw_test

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/erdimgw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// TestSVG_linesAvoidTables verifies that the line of a foreign key doesn't cut
// through a table. The schema has tall and short tables side by side, where
// lines between the centers of the tables do.
func TestSVG_linesAvoidTables(t *testing.T) {
	src := &metadata.Source{Handle: "@test"}
	addTable := func(name string, numCols int, refs ...string) {
		tbl := &metadata.Table{Name: name, TableType: "table", FK: &metadata.FKGroup{}}
		for i := range numCols {
			tbl.Columns = append(tbl.Columns, &metadata.Column{
				Name: fmt.Sprintf("col%d", i), PrimaryKey: i == 0, ColumnType: "INTEGER", Kind: kind.Int,
			})
		}
		for i, ref := range refs {
			tbl.FK.Outgoing = append(tbl.FK.Outgoing, &metadata.ForeignKey{
				Name: "fk_" + name + "_" + ref, Table: name, Columns: []string{fmt.Sprintf("col%d", i+1)},
				RefTable: ref, RefColumns: []string{"col0"},
			})
		}
		src.Tables = append(src.Tables, tbl)
	}
	addTable("tall1", 20)
	addTable("short1", 2)
	addTable("tall2", 20)
	addTable("child1", 3, "tall1", "tall2")
	addTable("child2", 12, "short1", "tall1")
	addTable("child3", 3, "tall2", "short1")

	buf := &bytes.Buffer{}
	w := erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting())
	require.NoError(t, w.SourceMetadata(src, true))

	tables, lines := svgTables(t, buf.String()), svgLines(t, buf.String())
	require.Len(t, tables, 6)
	require.Len(t, lines, 6)
	for i, line := range lines {
		for _, p := range line {
			for _, tbl := range tables {
				require.False(t, tbl.contains(p), "line %d is in a table at %v", i, p)
			}
		}
	}
}

// TestSVG_mixedCardinality verifies that the ends of a required and an optional
// foreign key to the same column are apart. If the end of the optional one were
// drawn on top of the other, both keys would look optional.
func TestSVG_mixedCardinality(t *testing.T) {
	column := func(name string, nullable bool) *metadata.Column {
		return &metadata.Column{Name: name, ColumnType: "INTEGER", Kind: kind.Int, Nullable: nullable}
	}
	src := &metadata.Source{Handle: "@test", Tables: []*metadata.Table{
		{Name: "language", Columns: []*metadata.Column{column("language_id", false), column("name", false)}},
		{
			Name:    "film",
			Columns: []*metadata.Column{column("language_id", false), column("original_language_id", true)},
			FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{
				{Table: "film", Columns: []string{"language_id"}, RefTable: "language", RefColumns: []string{"language_id"}},
				{
					Table: "film", Columns: []string{"original_language_id"},
					RefTable: "language", RefColumns: []string{"language_id"},
				},
			}},
		},
	}}

	check := func(t *testing.T, draw func(w output.MetadataWriter) error) {
		t.Helper()
		buf := &bytes.Buffer{}
		require.NoError(t, draw(erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting())))

		lines := svgLines(t, buf.String())
		require.Len(t, lines, 2)
		for _, line := range lines {
			for i := range len(line) - 1 {
				require.LessOrEqual(t, line[i].x, line[i+1].x+0.1, "the line doubles back")
			}
		}
		start0, start1 := lines[0][0], lines[1][0]
		require.InDelta(t, start0.x, start1.x, 1)
		const arrowheadHeight = 8.8
		require.Greater(t, math.Abs(start0.y-start1.y), arrowheadHeight)
	}
	t.Run("source", func(t *testing.T) {
		check(t, func(w output.MetadataWriter) error { return w.SourceMetadata(src, true) })
	})
	t.Run("table", func(t *testing.T) { // Here, language is just a name.
		check(t, func(w output.MetadataWriter) error { return w.TableMetadata(src.Table("film")) })
	})
}

// TestSVG_threeArrowheads verifies that three different arrowheads at the same
// side of a column don't overlap.
func TestSVG_threeArrowheads(t *testing.T) {
	column := func(name string, nullable bool) *metadata.Column {
		return &metadata.Column{Name: name, ColumnType: "INTEGER", Kind: kind.Int, Nullable: nullable}
	}
	src := &metadata.Source{Handle: "@test", Tables: []*metadata.Table{
		{
			Name: "a", Columns: []*metadata.Column{column("id", false)},
			FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{
				{Table: "a", Columns: []string{"id"}, RefTable: "b", RefColumns: []string{"id"}},
			}},
		},
		{
			Name: "b", Columns: []*metadata.Column{column("id", false), column("x", false), column("y", true)},
			FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{
				{Table: "b", Columns: []string{"x"}, RefTable: "a", RefColumns: []string{"id"}},
				{Table: "b", Columns: []string{"y"}, RefTable: "a", RefColumns: []string{"id"}},
			}},
		},
	}}
	buf := &bytes.Buffer{}
	w := erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting())
	require.NoError(t, w.SourceMetadata(src, true))

	tables, lines := svgTables(t, buf.String()), svgLines(t, buf.String())
	require.Len(t, tables, 2)
	require.Len(t, lines, 3)
	var ends []float64 // The y of each line at table a.
	for _, line := range lines {
		for _, p := range []point{line[0], line[len(line)-1]} {
			if math.Abs(p.x-tables[0].max.x) < math.Abs(p.x-tables[1].min.x) {
				ends = append(ends, p.y)
			}
		}
	}
	require.Len(t, ends, 3)
	slices.Sort(ends)
	const arrowheadHeight = 8.8
	require.Greater(t, ends[1]-ends[0], arrowheadHeight)
	require.Greater(t, ends[2]-ends[1], arrowheadHeight)
}

// TestSVG_selfReferences verifies that each foreign key from a table to itself
// has its own loop above the table, and that one label with all of their names
// is centered just above the loops.
func TestSVG_selfReferences(t *testing.T) {
	for _, tableName := range []string{"emp", strings.Repeat("long_name", 8)} {
		for numLoops := range 5 {
			numLoops++
			t.Run(fmt.Sprintf("%.3s_%d", tableName, numLoops), func(t *testing.T) {
				testSelfReferences(t, tableName, numLoops)
			})
		}
	}
}

func testSelfReferences(t *testing.T, tableName string, numLoops int) {
	t.Helper()
	tbl := &metadata.Table{Name: tableName, FK: &metadata.FKGroup{}}
	for i := range numLoops + 1 {
		name := fmt.Sprintf("c%d", i)
		tbl.Columns = append(tbl.Columns, &metadata.Column{
			Name: name, ColumnType: "INT", Kind: kind.Int, PrimaryKey: i == 0, Nullable: i == 1,
		})
		if i > 0 {
			tbl.FK.Outgoing = append(tbl.FK.Outgoing, &metadata.ForeignKey{
				Name: "customer_order_previous_version_" + name + "_fkey", Table: tableName, Columns: []string{name},
				RefTable: tableName, RefColumns: []string{"c0"},
			})
		}
	}

	buf := &bytes.Buffer{}
	w := erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting())
	require.NoError(t, w.TableMetadata(tbl))
	tables, lines := svgTables(t, buf.String()), svgLines(t, buf.String())
	require.Len(t, tables, 1)
	require.Len(t, lines, numLoops)
	const arrowheadWidth = 8.8
	prev, top := tables[0].min.x, tables[0].min.y
	for i, line := range lines {
		start, end := line[0], line[len(line)-1]
		require.Greater(t, start.x-prev, arrowheadWidth/2, "loop %d", i)
		require.Greater(t, end.x-start.x, arrowheadWidth, "loop %d", i)
		prev = end.x
		for _, p := range line {
			require.False(t, tables[0].contains(p), "loop %d", i)
			top = min(top, p.y)
		}
	}
	require.Less(t, prev, tables[0].max.x)

	var labels []rect
	for _, m := range svgLabelRegex.FindAllStringSubmatch(buf.String(), -1) {
		x, y := parseFloat(t, m[1]), parseFloat(t, m[2])
		labels = append(labels, rect{point{x, y}, point{x + parseFloat(t, m[3]), y + parseFloat(t, m[4])}})
	}
	require.Len(t, labels, 1, "the loops share a label")
	require.InDelta(t, tables[0].min.x+tables[0].max.x, labels[0].min.x+labels[0].max.x, 2, "the label is centered")
	require.Less(t, labels[0].max.y, top, "the label covers a loop")
	require.Greater(t, labels[0].max.y, top-20, "the label is far from the loops")
	for i := range numLoops {
		require.Contains(t, buf.String(), fmt.Sprintf(">customer_order_previous_version_c%d_fkey</text>", i+1))
	}
}

type point struct{ x, y float64 }

// rect is the area between two corners.
type rect struct{ min, max point }

// contains reports whether p is in r, and not just on its border.
func (r rect) contains(p point) bool {
	const border = 1
	return p.x > r.min.x+border && p.x < r.max.x-border && p.y > r.min.y+border && p.y < r.max.y-border
}

var (
	svgCellRegex = regexp.MustCompile(
		`<rect x="([0-9.]+)" y="([0-9.]+)" width="([0-9.]+)" height="([0-9.]+)" fill="(#dbe8f8|transparent)"`,
	)
	svgLabelRegex = regexp.MustCompile(
		`<rect x="([0-9.]+)" y="([0-9.]+)" width="([0-9.]+)" height="([0-9.]+)" fill="white"`,
	)
	svgLineRegex  = regexp.MustCompile(`<path [^>]*\bd="M([^"]+)" fill="none" stroke="#5f6f84"`)
	svgPointRegex = regexp.MustCompile(`([CL]?)(-?[0-9.]+),(-?[0-9.]+)`)
)

func parseFloat(tb testing.TB, s string) float64 {
	tb.Helper()
	f, err := strconv.ParseFloat(s, 64)
	require.NoError(tb, err)
	return f
}

// svgTables returns the area of each table in svg. A table is a header cell
// followed by the cells of its columns.
func svgTables(tb testing.TB, svg string) []rect {
	tb.Helper()
	var tables []rect
	for _, m := range svgCellRegex.FindAllStringSubmatch(svg, -1) {
		x, y := parseFloat(tb, m[1]), parseFloat(tb, m[2])
		cell := rect{point{x, y}, point{x + parseFloat(tb, m[3]), y + parseFloat(tb, m[4])}}
		if m[5] != "transparent" {
			tables = append(tables, cell)
			continue
		}
		require.NotEmpty(tb, tables)
		last := &tables[len(tables)-1]
		last.max.y = max(last.max.y, cell.max.y)
	}
	return tables
}

// svgLines returns points along each foreign key line in svg. A line is a path
// of straight segments and cubic Bézier curves.
func svgLines(tb testing.TB, svg string) [][]point {
	tb.Helper()
	const steps = 50
	var lines [][]point
	for _, m := range svgLineRegex.FindAllStringSubmatch(svg, -1) {
		var line, ctrl []point
		var pos point
		var isCurve bool
		for i, pm := range svgPointRegex.FindAllStringSubmatch(m[1], -1) {
			p := point{parseFloat(tb, pm[2]), parseFloat(tb, pm[3])}
			if i == 0 {
				pos = p
				continue
			}
			if pm[1] != "" {
				isCurve = pm[1] == "C"
			}
			ctrl = append(ctrl, p)
			if isCurve && len(ctrl) < 3 {
				continue
			}
			if !isCurve {
				ctrl = []point{pos, p, p}
			}
			for step := range steps + 1 {
				b := float64(step) / steps
				a := 1 - b
				at := func(p0, p1, p2, p3 float64) float64 {
					return a*a*a*p0 + 3*a*a*b*p1 + 3*a*b*b*p2 + b*b*b*p3
				}
				line = append(line, point{
					at(pos.x, ctrl[0].x, ctrl[1].x, ctrl[2].x),
					at(pos.y, ctrl[0].y, ctrl[1].y, ctrl[2].y),
				})
			}
			pos, ctrl = p, nil
		}
		require.NotEmpty(tb, line, "the path has no segments")
		lines = append(lines, line)
	}
	return lines
}
