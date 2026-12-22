package jsonw

import (
	"io"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

var _ output.ThemeWriter = (*themeWriter)(nil)

// themeWriter implements output.ThemeWriter for JSON.
type themeWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewThemeWriter returns a JSON output.ThemeWriter.
func NewThemeWriter(out io.Writer, pr *output.Printing) output.ThemeWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &themeWriter{out: out, pr: pr}
}

// List implements output.ThemeWriter.
func (w *themeWriter) List(themes []output.ThemeInfo, term output.ThemeTerminal) error {
	if themes == nil {
		themes = []output.ThemeInfo{}
	}
	return writeJSON(w.out, w.pr, struct {
		Themes   []output.ThemeInfo   `json:"themes"`
		Terminal output.ThemeTerminal `json:"terminal"`
	}{Themes: themes, Terminal: term})
}

// Show implements output.ThemeWriter.
func (w *themeWriter) Show(info output.ThemeInfo, elements []output.ThemeElement,
	term output.ThemeTerminal, _ *output.Printing,
) error {
	if elements == nil {
		elements = []output.ThemeElement{}
	}
	return writeJSON(w.out, w.pr, struct { //nolint:govet // declaration order is the JSON output order
		output.ThemeInfo
		Terminal output.ThemeTerminal  `json:"terminal"`
		Elements []output.ThemeElement `json:"elements"`
	}{ThemeInfo: info, Terminal: term, Elements: elements})
}
