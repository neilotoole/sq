package browse

import (
	"math"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

// Subheading styles s as a subheading in the preview pane, well below the
// pane headers: chrome's header style, quieted (see Quiet).
func Subheading(chrome *output.Printing, s string) string {
	return Quiet(chrome, chrome.Header)(s)
}

// Quiet returns a function that prints with style's spec, without bold and
// de-emphasized the way pr's theme does it (see Deemphasis).
func Quiet(pr *output.Printing, style *colorz.Style) func(string) string {
	return Restyle(pr, style, Deemphasis(pr), colorz.AttrBold)
}

// Deemphasis returns the attribute that de-emphasizes text in pr's theme:
// faint, unless the theme avoids faint text, which it shows by giving its
// muted style an attribute and no color, as the contrast theme does with
// italic. Then it's that attribute.
func Deemphasis(pr *output.Printing) colorz.Attr {
	muted := pr.Muted.Spec()
	if muted.Attrs != 0 && muted.Attrs&colorz.AttrFaint == 0 && muted.Fg.IsZero() {
		return muted.Attrs &^ colorz.AttrBold
	}
	return colorz.AttrFaint
}

// Restyle returns a function that prints with style's spec, with the add
// attributes added and the remove attributes removed. If pr is monochrome,
// it prints plain text.
func Restyle(pr *output.Printing, style *colorz.Style, add, remove colorz.Attr) func(string) string {
	if pr.IsMonochrome() {
		return func(s string) string { return s }
	}
	spec := style.Spec()
	spec.Attrs = (spec.Attrs | add) &^ remove
	st := colorz.NewStyle(spec)
	return func(s string) string { return st.Sprint(s) }
}

// Shade returns a background color to mark one row of a dark or light terminal,
// such as the selected one. Text keeps its colors on it. Shade returns the zero
// Color if depth is 16 colors: that palette has no shade that's sure to be close
// to the terminal's background.
func Shade(bg theme.Background, depth colorz.Depth) colorz.Color {
	shade := colorz.RGBColor(59, 66, 82)
	if bg == theme.Light {
		shade = colorz.RGBColor(230, 236, 244)
	}
	return colorz.Spec{Bg: shade}.ForDepth(depth).Bg
}

// SoftShade returns a background color to set a block of text apart. Shade's
// color can be too heavy for that. It's also fixed, so how much it stands out
// depends on the terminal. SoftShade's color is instead term, the terminal's own
// background color, a little lighter, or a little darker if bg is light. If term
// is zero, because the terminal didn't report it, SoftShade is the same as Shade.
func SoftShade(term colorz.Color, bg theme.Background, depth colorz.Depth) colorz.Color {
	if term.IsZero() {
		return Shade(bg, depth)
	}
	toward := 255.0
	if bg == theme.Light {
		toward = 0
	}
	mix := func(ch uint8) uint8 { return uint8(math.Round(float64(ch) + 0.06*(toward-float64(ch)))) }
	return colorz.Spec{Bg: colorz.RGBColor(mix(term.R), mix(term.G), mix(term.B))}.ForDepth(depth).Bg
}

// WrapPath splits path into lines at most width columns wide, breaking
// after a path separator where it can, so that a long path can be shown in
// full rather than cut. A segment wider than width is broken within it.
func WrapPath(path string, width int) []string {
	if width < 1 || ansi.StringWidth(path) <= width {
		return []string{path}
	}
	var lines []string
	var line string
	for _, seg := range splitAfterSeparators(path) {
		for ansi.StringWidth(seg) > width {
			if line != "" {
				lines, line = append(lines, line), ""
			}
			head := ansi.Truncate(seg, width, "")
			if head == "" {
				// A character wider than width: take it anyway, so the
				// loop always makes progress.
				_, size := utf8.DecodeRuneInString(seg)
				head = seg[:size]
			}
			lines, seg = append(lines, head), seg[len(head):]
		}
		if ansi.StringWidth(line+seg) > width {
			lines, line = append(lines, line), ""
		}
		line += seg
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// splitAfterSeparators splits path after each slash or backslash, keeping them.
func splitAfterSeparators(path string) []string {
	var segs []string
	start := 0
	for i, r := range path {
		if r == '/' || r == '\\' {
			segs, start = append(segs, path[start:i+1]), i+1
		}
	}
	if start < len(path) {
		segs = append(segs, path[start:])
	}
	return segs
}
