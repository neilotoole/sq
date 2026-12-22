package yamlw

import (
	"io"

	"github.com/goccy/go-yaml/printer"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

var _ output.ThemeWriter = (*themeWriter)(nil)

// themeWriter implements output.ThemeWriter for YAML.
type themeWriter struct {
	out io.Writer
	p   *printer.Printer
}

// NewThemeWriter returns a YAML output.ThemeWriter.
func NewThemeWriter(out io.Writer, pr *output.Printing) output.ThemeWriter {
	pr = pr.Scoped(theme.ScopeYAML)
	return &themeWriter{out: out, p: newPrinter(pr)}
}

// List implements output.ThemeWriter.
func (w *themeWriter) List(themes []output.ThemeInfo, term output.ThemeTerminal) error {
	if themes == nil {
		themes = []output.ThemeInfo{}
	}
	return writeYAML(w.out, w.p, struct {
		Themes   []output.ThemeInfo   `json:"themes" yaml:"themes"`
		Terminal output.ThemeTerminal `json:"terminal" yaml:"terminal"`
	}{Themes: themes, Terminal: term})
}

// Show implements output.ThemeWriter.
func (w *themeWriter) Show(info output.ThemeInfo, elements []output.ThemeElement,
	term output.ThemeTerminal, _ *output.Printing,
) error {
	if elements == nil {
		elements = []output.ThemeElement{}
	}
	return writeYAML(w.out, w.p, struct { //nolint:govet // declaration order is the YAML output order
		output.ThemeInfo `yaml:",inline"`
		Terminal         output.ThemeTerminal  `json:"terminal" yaml:"terminal"`
		Elements         []output.ThemeElement `json:"elements" yaml:"elements"`
	}{ThemeInfo: info, Terminal: term, Elements: elements})
}
