package tablew

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
)

var _ output.ThemeWriter = (*themeWriter)(nil)

// themeWriter is the text/table implementation of output.ThemeWriter.
type themeWriter struct {
	tbl *table
	out io.Writer
	pr  *output.Printing
}

// NewThemeWriter returns a text/table output.ThemeWriter.
func NewThemeWriter(out io.Writer, pr *output.Printing) output.ThemeWriter {
	pr = pr.Scoped(theme.ScopeTable)
	tbl := &table{out: out, pr: pr, header: pr.ShowHeader}
	tbl.reset()
	return &themeWriter{tbl: tbl, out: out, pr: pr}
}

// List implements output.ThemeWriter.
func (w *themeWriter) List(themes []output.ThemeInfo, term output.ThemeTerminal) error {
	pr := w.pr
	rows := make([][]string, 0, len(themes))
	for _, t := range themes {
		name := pr.Name.Sprint(t.Name)
		if t.Active {
			name = pr.Active.Sprint(t.Name) + pr.Muted.Sprint("*")
		}

		source := pr.Muted.Sprint("built-in")
		if !t.Builtin {
			source = pr.Location.Sprint(t.Path)
			if t.Shadows {
				source += " " + pr.Hint.Sprint("(replaces the built-in)")
			}
		}

		var coverage, colors string
		switch {
		case t.Skipped != "":
			coverage = pr.Warning.Sprint(t.Skipped)
		case t.Broken != "":
			coverage = pr.Error.Sprint("broken")
		default:
			coverage = coverageText(pr, t.Coverage)
			colors = depthText(pr, t.MinDepth, t.FullDepth, false)
		}
		rows = append(rows, []string{name, source, coverage, colors})
	}

	w.tbl.tblImpl.SetHeader([]string{"NAME", "SOURCE", "DARK/LIGHT", "COLORS"})
	if err := w.tbl.appendRowsAndRenderAll(context.TODO(), rows); err != nil {
		return err
	}

	if !pr.Verbose {
		return nil
	}
	_, err := fmt.Fprintln(w.out)
	if err != nil {
		return errz.Err(err)
	}
	w.printTerminal(term)
	return nil
}

// depthText describes a theme's color requirement, e.g. "256 (truecolor
// for full fidelity)", with the numbers styled as numbers. For a theme that
// uses only the 16 named colors it's "16", or if long, "16 (the terminal's
// own palette)".
func depthText(pr *output.Printing, minDepth, full string, long bool) string {
	depth := pr.Number.Sprint
	switch {
	case minDepth == "" || minDepth == "16":
		// The theme uses only the 16 named colors, which come from the
		// terminal's own palette.
		if long {
			return depth("16") + pr.Muted.Sprint(" (the terminal's own palette)")
		}
		return depth("16")
	case full != "" && full != minDepth:
		return depth(minDepth) + pr.Muted.Sprint(" (") + depth(full) + pr.Muted.Sprint(" for full fidelity)")
	default:
		return depth(minDepth)
	}
}

// coverageText returns a theme's coverage for the ls table, such as
// "separate". The usual cases are muted; a theme for one background stands
// out.
func coverageText(pr *output.Printing, coverage string) string {
	switch theme.Coverage(coverage) {
	case theme.CoverageDarkOnly, theme.CoverageLightOnly:
		return coverage
	case theme.CoverageSame, theme.CoverageSeparate:
		return pr.Muted.Sprint(coverage)
	default:
		return coverage
	}
}

// describeCoverage returns a theme's coverage as a phrase for show, such as
// "separate dark and light colors", styled as coverageText
// styles the short form.
func describeCoverage(pr *output.Printing, coverage string) string {
	d := theme.Coverage(coverage).Describe()
	switch theme.Coverage(coverage) {
	case theme.CoverageSame, theme.CoverageSeparate:
		return pr.Muted.Sprint(d)
	case theme.CoverageDarkOnly, theme.CoverageLightOnly:
		return d
	default:
		return d
	}
}

// printTerminal prints the terminal's background and color depth.
func (w *themeWriter) printTerminal(term output.ThemeTerminal) {
	pr := w.pr
	pr.Label.Fprint(w.out, "Terminal:     ")
	source := backgroundSourceText(term.BackgroundSource)
	if term.Skipped != "" && term.BackgroundSource == "default" {
		// Without this, "the default" reads as if the terminal was asked.
		source = "not detected: " + term.Skipped
	}
	s := term.Background + " background (" + source + "), " + term.Colors()
	if term.TimedOut {
		s += "; background detection timed out"
	}
	pr.Muted.Fprintln(w.out, s)
}

// backgroundSourceText describes how the background was determined, for
// text output.
func backgroundSourceText(source string) string {
	switch source {
	case "option":
		return "theme.background option"
	case "flag":
		return "--background flag"
	case "pinned":
		return "the theme has colors for one background only"
	case "osc11":
		return "detected"
	case "colorfgbg":
		return "COLORFGBG"
	case "default":
		return "the default"
	default:
		return source
	}
}

// Show implements output.ThemeWriter.
func (w *themeWriter) Show(info output.ThemeInfo, elements []output.ThemeElement,
	term output.ThemeTerminal, sample *output.Printing,
) error {
	pr := w.pr
	label := func(l, v string) {
		if v == "" {
			return
		}
		pr.Label.Fprint(w.out, fmt.Sprintf("%-14s", l+":"))
		fmt.Fprintln(w.out, v)
	}

	label("Theme", pr.Name.Sprint(info.Name))
	label("Title", info.Title)
	label("Description", info.Description)
	url := info.URL
	if url != "" && !pr.IsMonochrome() {
		url = colorz.Hyperlink(url, url)
	}
	label("URL", url)
	source := "built-in"
	if !info.Builtin {
		source = info.Path
		if info.Shadows {
			source += " (replaces the built-in)"
		}
	}
	label("Source", pr.Location.Sprint(source))
	if len(info.Extends) > 0 {
		label("Extends", strings.Join(info.Extends, " → "))
	}
	if info.Broken != "" {
		label("Broken", pr.Error.Sprint(info.Broken))
		return nil
	}
	label("Dark/light", describeCoverage(pr, info.Coverage))
	label("Colors", depthText(pr, info.MinDepth, info.FullDepth, true))
	w.printTerminal(term)

	if len(info.Problems) > 0 {
		fmt.Fprintln(w.out)
		pr.Label.Fprintln(w.out, "Problems:")
		for _, p := range info.Problems {
			fmt.Fprintln(w.out, "  "+pr.Warning.Sprint(p))
		}
	}

	fmt.Fprintln(w.out)
	w.tbl.reset()
	rows := make([][]string, 0, len(elements))
	for _, el := range elements {
		key := el.Key
		if el.Style != nil {
			key = el.Style.Sprint(el.Key)
		}
		from := originText(el, info)
		if from != "" {
			from = pr.Hint.Sprint(from)
		}
		rows = append(rows, []string{key, from, pr.Muted.Sprint(describeElement(el))})
	}
	w.tbl.tblImpl.SetHeader([]string{"ELEMENT", "FROM", "STYLE"})
	if err := w.tbl.appendRowsAndRenderAll(context.TODO(), rows); err != nil {
		return err
	}

	if sample == nil || sample.IsMonochrome() {
		return nil
	}
	fmt.Fprintln(w.out)
	pr.Label.Fprintln(w.out, "Sample:")
	return writeSample(w.out, sample)
}

// originText says where el's style came from, relative to the theme being
// shown: empty when the theme sets el itself, "via muted" for a fallback in the
// theme, "nord" for el inherited from a parent, and "muted in nord" for both.
// A parent that's the built-in theme a user theme shadows is "nord (built-in)".
func originText(el output.ThemeElement, info output.ThemeInfo) string {
	if el.FromTheme == "" {
		return ""
	}
	sameKey := el.FromKey == "" || el.FromKey == el.Key
	sameName := el.FromTheme == info.Name
	sameTheme := sameName && el.FromBuiltin == info.Builtin
	from := el.FromTheme
	if sameName && !sameTheme && el.FromBuiltin {
		from += " (built-in)"
	}
	switch {
	case sameKey && sameTheme:
		return ""
	case sameTheme:
		return "via " + el.FromKey
	case sameKey:
		return from
	default:
		return el.FromKey + " in " + from
	}
}

// describeElement returns the element's style in a compact form, e.g.
// "fg:bright-blue attrs:bold", or "{}" for no style.
func describeElement(el output.ThemeElement) string {
	var parts []string
	if el.Fg != "" {
		parts = append(parts, "fg:"+el.Fg)
	}
	if el.Bg != "" {
		parts = append(parts, "bg:"+el.Bg)
	}
	if len(el.Attrs) > 0 {
		parts = append(parts, "attrs:"+strings.Join(el.Attrs, ","))
	}
	if len(parts) == 0 {
		return "{}"
	}
	return strings.Join(parts, " ")
}

// SampleRecords returns a few records of sample query output, and their
// metadata, for showing a theme applied to real output.
func SampleRecords() (record.Meta, []record.Record) {
	field := func(name string, k kind.Kind) *record.FieldMeta {
		return record.NewFieldMeta(&record.ColumnTypeData{Name: name, Kind: k, Nullable: true}, "")
	}
	// Short names and a date keep the table under 50 columns, so it fits
	// beside the theme browser's list in an 80-column terminal.
	meta := record.Meta{
		field("id", kind.Int),
		field("name", kind.Text),
		field("rating", kind.Decimal),
		field("active", kind.Bool),
		field("updated", kind.Date),
		field("notes", kind.Text),
	}
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	recs := []record.Record{
		{int64(1), "PENELOPE", decimal.RequireFromString("4.99"), true, day, nil},
		{int64(2), "NICK", decimal.RequireFromString("2.99"), false, day, "Comedy"},
	}
	return meta, recs
}

// writeSample writes SampleRecords to out as a table, styled by pr.
func writeSample(out io.Writer, pr *output.Printing) error {
	meta, recs := SampleRecords()
	pr = pr.Clone()
	pr.ShowHeader = true
	w := NewRecordWriter(out, pr)
	ctx := context.Background()
	if err := w.Open(ctx, meta); err != nil {
		return err
	}
	if err := w.WriteRecords(ctx, recs); err != nil {
		return err
	}
	return w.Close(ctx)
}
