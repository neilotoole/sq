package erdimgw_test

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strconv"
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
		lines = append(lines, line)
	}
	return lines
}
