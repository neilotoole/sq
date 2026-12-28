package sqlw

import (
	"encoding/json"
	"io"
	"unicode/utf8"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// NewYAMLWriter returns an output.SQLWriter that emits an SQLPayload as
// YAML. Output is colorized via yamlw to match sq's other YAML output.
func NewYAMLWriter(out io.Writer, pr *output.Printing) *YAMLWriter {
	pr = pr.Scoped(theme.ScopeYAML)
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
	if len(p.Args) > 0 {
		args := make(map[string]any, len(p.Args))
		for name, value := range p.Args {
			name = validUTF8(name)
			if _, exists := args[name]; exists {
				return errz.New("duplicate SQL argument name after UTF-8 normalization")
			}
			switch v := value.(type) {
			case string:
				value = validUTF8(v)
			case json.Number:
				value = yamlNumber(v)
			}
			args[name] = value
		}
		p.Args = args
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

// yamlNumber is a number that marshals to YAML as is, keeping all of its
// digits. A json.Number would marshal as a string.
type yamlNumber string

// MarshalYAML implements goccy's BytesMarshaler.
func (n yamlNumber) MarshalYAML() ([]byte, error) { return []byte(n), nil }

func validUTF8(s string) string {
	if !utf8.ValidString(s) {
		return string([]rune(s))
	}
	return s
}
