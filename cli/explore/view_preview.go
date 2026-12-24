package explore

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// A query that returns exactly the limit tells us nothing about the
// existence of another row. Report the limit without guessing a total.
func (p *previewBuffer) summary(limit, width int) string {
	n := len(p.rows)
	unit := "rows"
	if n == 1 {
		unit = "row"
	}
	count := fmt.Sprintf("%d %s", n, unit)
	switch {
	case n >= limit:
		full := count + " (limit reached)"
		if len(full) > width {
			return fmt.Sprintf("limit reached · %d", n)
		}
		return full
	case !p.done:
		return count + " loaded"
	case n == 1:
		return count
	default:
		return "all " + count
	}
}

// previewGrid keeps the header and cells separate so the viewport can
// move by column. Widths include every fetched row, even those off screen.
type previewGrid struct {
	rowStyle *colorz.Style
	header   []string
	widths   []int
	rows     [][]string
}

// Keep the data colors readable on the selected row. On a 16-color
// terminal the palette has no reliable shade close to the background.
func previewRowStyle(pr *output.Printing) *colorz.Style {
	if pr.IsMonochrome() {
		return nil
	}
	palette := pr.Theme()
	if palette.Depth() == colorz.Depth16 {
		return colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrUnderline})
	}
	bg := colorz.RGBColor(59, 66, 82)
	if palette.Background() == theme.Light {
		bg = colorz.RGBColor(230, 236, 244)
	}
	return colorz.NewStyle(colorz.Spec{Bg: bg}.ForDepth(palette.Depth()))
}

var typeHints = map[kind.Kind]string{
	kind.Unknown: "?", kind.Null: "∅", kind.Text: "s", kind.Int: "#",
	kind.Float: "≈", kind.Decimal: "#.", kind.Bool: "T/F", kind.Bytes: "0x",
	kind.Datetime: "DT", kind.Date: "D", kind.Time: "T", kind.UUID: "id",
}

// Format each batch once. Keep the original values in the preview buffer.
func (p *previewBuffer) format(pr *output.Printing) {
	g := &p.grid
	if len(g.rows) == len(p.rows) {
		return
	}
	pr = pr.Scoped(theme.ScopeTable)
	if g.header == nil {
		g.rowStyle = previewRowStyle(pr)
		g.header = make([]string, len(p.meta))
		g.widths = make([]int, len(p.meta))
		for i, f := range p.meta {
			g.header[i] = pr.Header.Sprint(stringz.Printable(f.MungedName()))
			switch p.hints {
			case 1:
				g.header[i] += pr.Muted.Sprint(" " + typeHints[f.Kind()])
			case 2:
				g.header[i] += pr.Muted.Sprint(" " + f.Kind().String())
			}
			g.widths[i] = max(1, ansi.StringWidth(g.header[i]))
		}
	}
	for _, rec := range p.rows[len(g.rows):] {
		row := make([]string, len(p.meta))
		for j, v := range rec {
			k := p.meta[j].Kind()
			if isNull(v) {
				v = nil
			} else if f, ok := v.(float64); ok {
				v, k = previewFloat(f), kind.Float
			}
			if s, ok := v.(string); ok && k != kind.Bytes {
				v = ansi.Truncate(stringz.Printable(s), 40, "…")
			}
			row[j] = tablew.RenderCell(pr, k, v)
			g.widths[j] = max(g.widths[j], ansi.StringWidth(row[j]))
		}
		g.rows = append(g.rows, row)
	}
}

// previewWindow displays columns [0, frozen) and [first, end).
type previewWindow struct {
	frozenWidths       []int
	frozen, first, end int
	lastWidth          int
}

const (
	columnGap      = " "
	freezeRule     = " │ "
	minScrollWidth = 8
)

// window keeps at least one scrollable column. When the terminal shrinks,
// temporarily freeze fewer columns and restore them when space permits.
func (g *previewGrid) window(width, frozen, col int) previewWindow {
	n := len(g.widths)
	if n == 0 {
		return previewWindow{}
	}
	var w previewWindow
	// Every column reserves the same two spaces for the moving marker.
	markerWidth := len(marker(false))
	gap := len(columnGap) + markerWidth
	free := width - markerWidth
	for w.frozen < min(frozen, n-1) {
		sep := gap
		if w.frozen == 0 {
			sep = ansi.StringWidth(freezeRule) + markerWidth
		}
		full := g.widths[w.frozen]
		// Shorten a long key before dropping it altogether.
		size := min(full, free-sep-minScrollWidth)
		if size < min(full, minScrollWidth) {
			break
		}
		free -= size + sep
		w.frozenWidths = append(w.frozenWidths, size)
		w.frozen++
	}

	// Stop panning once the last column fits, including after a resize.
	lastStart := n - 1
	used := g.widths[lastStart]
	for lastStart > w.frozen && used+gap+g.widths[lastStart-1] <= free {
		lastStart--
		used += gap + g.widths[lastStart]
	}
	w.first = min(max(w.frozen, col), lastStart)
	w.end = w.first + 1
	used = g.widths[w.first]
	for w.end < n && used+gap+g.widths[w.end] <= free {
		used += gap + g.widths[w.end]
		w.end++
	}
	w.lastWidth = min(g.widths[w.end-1], max(0, free))
	// Use any substantial space left over for part of the next column.
	if left := free - used - gap; w.end < n && left >= minScrollWidth {
		w.lastWidth = left
		w.end++
	}
	return w
}

func (g *previewGrid) line(pr *output.Printing, w previewWindow, row []string, width, selected int) string {
	var b strings.Builder
	focused := selected >= 0 && g.rowStyle != nil
	for j := 0; j < w.end; j++ {
		if j == w.frozen {
			j = w.first
		}
		prefix := marker(j == selected)
		if j == selected {
			prefix = pr.Header.Sprint(prefix)
		}
		if b.Len() > 0 {
			sep := columnGap
			if j == w.first && w.frozen > 0 {
				sep = pr.Muted.Sprint(freezeRule)
			}
			prefix = sep + prefix
			if focused {
				prefix = g.rowStyle.Sprint(prefix)
			}
		}
		b.WriteString(prefix)
		value, size := row[j], g.widths[j]
		if j < w.frozen {
			size = w.frozenWidths[j]
		} else if j+1 == w.end {
			size = w.lastWidth
		}
		if size < g.widths[j] {
			value = ansi.Truncate(value, size, "…")
		}
		if j+1 < w.end || focused {
			value = pad(value, size)
		}
		if focused {
			value = g.rowStyle.Sprint(value)
		}
		b.WriteString(value)
	}
	return ansi.Truncate(b.String(), width, "…")
}

func previewRange(start, end, total int) string {
	if end == start+1 {
		return fmt.Sprintf("%d/%d", end, total)
	}
	return fmt.Sprintf("%d-%d/%d", start+1, end, total)
}

func (w previewWindow) status(start, end, rows, cols, width int) string {
	rowRange := previewRange(start, end, rows)
	colRange := previewRange(w.first, w.end, cols)
	var frozen string
	if w.frozen > 0 {
		frozen = fmt.Sprintf("   %d frozen", w.frozen)
	}
	s := "Rows " + rowRange + "   Cols " + colRange + frozen
	if len(s) > width {
		s = "R" + rowRange + "  C" + colRange + frozen
	}
	if len(s) > width {
		s = "R" + rowRange + " C" + colRange
		if w.frozen > 0 {
			s += fmt.Sprintf(" F%d", w.frozen)
		}
	}
	return ansi.Truncate(s, width, "…")
}

func (m *Model) previewView(width, height int) []string {
	p, pr := m.preview, m.cfg.Pr
	if width < 1 || height < 1 {
		return nil
	}
	if p.err != nil {
		return []string{pr.Error.Sprint(ansi.Truncate(stringz.Printable(p.err.Error()), width, "…"))}
	}
	if len(p.rows) == 0 || len(p.meta) == 0 {
		msg := "Loading rows…"
		if p.done {
			msg = "No rows."
		}
		return []string{pr.Hint.Sprint(ansi.Truncate(msg, width, "…"))}
	}

	if p.inspecting {
		return m.valueView(width, height)
	}
	p.format(pr)
	g := &p.grid
	w := g.window(width, p.frozen, p.col)
	var lines []string
	if height >= 2 {
		lines = append(lines, g.line(pr, w, g.header, width, -1))
	}
	p.page = max(1, height-2)
	p.top = max(0, p.row-p.page+1, min(p.top, p.row, len(g.rows)-p.page))
	end := min(p.top+p.page, len(g.rows))
	for i := p.top; i < end; i++ {
		selected := -1
		if i == p.row {
			selected = p.col
		}
		lines = append(lines, g.line(pr, w, g.rows[p.sourceRow(i)], width, selected))
	}
	if height >= 3 {
		status := w.status(p.top, end, len(g.rows), len(g.header), width)
		lines = append(lines, pr.Muted.Sprint(status))
	}
	return lines
}

func (m *Model) valueView(width, height int) []string {
	p, pr := m.preview, m.cfg.Pr
	f := p.meta[p.col]
	name := stringz.Printable(f.MungedName())
	raw := p.rows[p.sourceRow(p.row)][p.col]
	value := p.value(p.row, p.col)
	label := f.Kind().String()
	_, binary := raw.([]byte)
	_, text := raw.(string)
	switch {
	case isNull(raw):
		label = "NULL"
	case binary || f.Kind() == kind.Bytes:
		label += ", base64"
	case text:
		value = strconv.Quote(value)
	}
	lines := strings.Split(ansi.Hardwrap(value, width, true), "\n")
	p.page = max(1, height-2)
	p.valueOffset = max(0, min(p.valueOffset, len(lines)-p.page))
	end := min(p.valueOffset+p.page, len(lines))
	var out []string
	if height >= 2 {
		title := fmt.Sprintf("%s (%s) · row %d", name, label, p.row+1)
		out = append(out, pr.Header.Sprint(ansi.Truncate(title, width, "…")))
	}
	for _, line := range lines[p.valueOffset:end] {
		out = append(out, ansi.Truncate(line, width, "…"))
	}
	if height >= 3 {
		status := "Lines " + previewRange(p.valueOffset, end, len(lines))
		out = append(out, pr.Muted.Sprint(ansi.Truncate(status, width, "…")))
	}
	return out
}

func (p *previewBuffer) notice(width int) string {
	if p.err != nil {
		return ""
	}
	if p.waiting {
		return "Wait for the preview to finish loading"
	}
	if p.mode == previewCopy {
		choice := func(full, compact string) string {
			if len(full) <= width {
				return full
			}
			return compact
		}
		switch p.copyTarget {
		case "":
			return choice("Copy   v cell   r row   c column", "v cell  r row  c col")
		case "cell":
			return choice("Copy cell   enter plain text   c CSV   t TSV", "enter text c CSV t TSV")
		default:
			return choice("Copy "+p.copyTarget+"   c CSV   t TSV", "c CSV  t TSV")
		}
	}
	var parts []string
	if p.mode == previewFind || p.query != "" {
		s := "/" + stringz.Printable(p.query)
		if p.mode == previewFind {
			s += "▏"
		}
		if p.query != "" {
			i, hit := p.matchIndex()
			switch {
			case len(p.matches) == 0:
				s += "  no matches"
			case hit:
				s += fmt.Sprintf("  %d/%d", i+1, len(p.matches))
			default:
				s += fmt.Sprintf("  %d matches", len(p.matches))
			}
			if p.mode != previewFind {
				s += "  n/N"
			}
		}
		parts = append(parts, s)
	}
	if p.order != nil {
		dir := "↑"
		if p.descending {
			dir = "↓"
		}
		parts = append(parts, dir+" "+stringz.Printable(p.meta[p.sortCol].MungedName())+"  u undo")
	}
	if len(parts) == 0 {
		return ""
	}
	return "Preview only   " + strings.Join(parts, "   ")
}
