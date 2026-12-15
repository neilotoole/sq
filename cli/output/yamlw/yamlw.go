// Package yamlw implements output writers for YAML.
package yamlw

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fatih/color"
	goccy "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/printer"
	"github.com/goccy/go-yaml/token"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// newDecimalMarshaler returns a goccy encode option that renders decimal values.
// In number mode the value is emitted as a bare YAML number; otherwise it is
// emitted as a quoted string (precision-safe). goccy re-parses the returned
// bytes as a YAML document, so quote-wrapping yields a string node. See #846.
func newDecimalMarshaler(asNumber bool) goccy.EncodeOption {
	return goccy.CustomMarshaler[decimal.Decimal](func(d decimal.Decimal) ([]byte, error) {
		s := stringz.FormatDecimal(d)
		if asNumber {
			return []byte(s), nil
		}
		return []byte(strconv.Quote(s)), nil
	})
}

// MarshalToString renders v to a string.
func MarshalToString(pr *output.Printing, v any) (string, error) {
	p := newPrinter(pr)
	buf := &bytes.Buffer{}
	if err := writeYAML(buf, p, v); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// writeYAML prints a YAML representation of v to out, optionally colorized by p.
// It always marshals decimal values as quoted strings. The record writer
// handles option-aware decimal rendering separately.
func writeYAML(out io.Writer, p *printer.Printer, v any) error {
	node, err := goccy.ValueToNode(v, newDecimalMarshaler(false))
	if err != nil {
		return errz.Err(err)
	}

	ast.Walk(scalarQuoter{}, node)
	var plain printer.Printer
	b := plain.PrintNode(node)
	if !utf8.Valid(b) {
		// Match the lexer's replacement of each malformed UTF-8 byte with U+FFFD.
		b = []byte(string(bytes.Runes(b)))
	}
	if p != nil {
		b = colorizeYAML(p, b)
	}

	_, err = out.Write(b)
	return errz.Err(err)
}

type scalarQuoter struct{}

func (q scalarQuoter) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.MappingValueNode:
		// A multiline key cannot use the literal style in a simple mapping.
		if key, ok := n.Key.(*ast.StringNode); ok && strings.ContainsRune(key.Value, '\n') {
			key.Token.Type = token.DoubleQuoteType
		}
	case *ast.StringNode:
		// goccy can leave controls in plain or block scalars. CR must also
		// be escaped to keep YAML's line-break normalization from changing it.
		if strings.ContainsFunc(n.Value, needsYAMLEscape) {
			n.Token.Type = token.DoubleQuoteType
		}
	}
	return q
}

func needsYAMLEscape(r rune) bool {
	switch r {
	case '\n':
		return false
	case '\u2028', '\u2029', '\ufeff', '\ufffe', '\uffff':
		return true
	default:
		return unicode.IsControl(r)
	}
}

func colorizeYAML(p *printer.Printer, b []byte) []byte {
	tokens := lexer.Tokenize(string(b))
	if colored := printYAMLColors(p, tokens, b); colored != nil {
		return colored
	}
	// The lexer decodes hex escapes correctly but can drop their digits from
	// Origin. Reconstruct double-quoted tokens from their decoded value.
	for _, tk := range tokens {
		if tk.Type == token.DoubleQuoteType {
			if prefix, _, ok := strings.Cut(tk.Origin, `"`); ok {
				tk.Origin = prefix + strconv.Quote(tk.Value)
			}
		}
	}
	if colored := printYAMLColors(p, tokens, b); colored != nil {
		return colored
	}
	return b
}

func printYAMLColors(p *printer.Printer, tokens token.Tokens, b []byte) []byte {
	// Accept styling only when the original bytes can be recovered exactly.
	colored := []byte(p.PrintTokens(tokens))
	plain := colorz.Strip(colored)
	if bytes.Equal(plain, b) {
		return colored
	}
	if withoutNewline, ok := bytes.CutSuffix(b, []byte("\n")); ok && bytes.Equal(plain, withoutNewline) {
		return append(colored, '\n')
	}
	return nil
}

func newPrinter(pr *output.Printing) *printer.Printer {
	if pr.IsMonochrome() {
		return nil
	}

	p := &printer.Printer{}
	p.Bool = func() *printer.Property {
		return &printer.Property{
			Prefix: formatColor(pr.Bool),
			Suffix: reset,
		}
	}
	p.Number = func() *printer.Property {
		return &printer.Property{
			Prefix: formatColor(pr.Number),
			Suffix: reset,
		}
	}
	p.MapKey = func() *printer.Property {
		return &printer.Property{
			Prefix: formatColor(pr.Key),
			Suffix: reset,
		}
	}
	p.Anchor = func() *printer.Property {
		return &printer.Property{
			Prefix: formatColor(pr.Faint),
			Suffix: reset,
		}
	}
	p.Alias = func() *printer.Property {
		return &printer.Property{
			Prefix: formatColor(pr.Faint),
			Suffix: reset,
		}
	}
	p.String = func() *printer.Property {
		return &printer.Property{
			Prefix: formatColor(pr.String),
			Suffix: reset,
		}
	}
	return p
}

const reset = "\x1b[0m"

// formatColor is a hack to extract the escape chars from
// a color.
func formatColor(c *color.Color) string {
	if c == nil {
		return ""
	}

	// Make a copy because the pkg-level color.NoColor could be false.
	c2 := *c
	c2.EnableColor()

	b := []byte(c2.Sprint(" "))
	i := bytes.IndexByte(b, ' ')
	if i <= 0 {
		// Shouldn't happen
		return ""
	}

	return string(b[:i])
}
