package sqlw

import (
	"io"
	"maps"
	"unicode/utf8"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// NewYAMLWriter returns an output.SQLWriter that emits an SQLPayload as
// YAML. Output is colorized via yamlw to match sq's other YAML output.
func NewYAMLWriter(out io.Writer, pr *output.Printing) *YAMLWriter {
	return &YAMLWriter{out: out, pr: pr}
}

// YAMLWriter is the SQLWriter implementation for the yaml format.
type YAMLWriter struct {
	out io.Writer
	pr  *output.Printing
}

// Render implements output.SQLWriter.
func (w *YAMLWriter) Render(p output.SQLPayload) error {
	// Replace malformed input bytes before YAML quoting can turn them into
	// escapes that decode as different characters.
	p.Args = maps.Clone(p.Args)
	for name, value := range p.Args {
		p.Args[name] = validUTF8(value)
	}
	p.SLQ = validUTF8(p.SLQ)
	p.SQL = validUTF8(p.SQL)

	s, err := yamlw.MarshalToString(w.pr, p)
	if err != nil {
		return errz.Err(err)
	}
	_, err = io.WriteString(w.out, s)
	return errz.Err(err)
}

func validUTF8(s string) string {
	if !utf8.ValidString(s) {
		return string([]rune(s))
	}
	return s
}
