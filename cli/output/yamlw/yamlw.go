// Package yamlw implements output writers for YAML.
package yamlw

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	goccy "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/printer"
	"github.com/goccy/go-yaml/token"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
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

	var quoter scalarQuoter
	ast.Walk(&quoter, node)
	if quoter.err != nil {
		return quoter.err
	}
	var plain printer.Printer
	b := plain.PrintNode(node)
	if !utf8.Valid(b) {
		// Repair malformed UTF-8 outside string scalars as well.
		b = []byte(string(bytes.Runes(b)))
	}
	if p != nil {
		b = colorizeYAML(p, b)
	}

	_, err = out.Write(b)
	return errz.Err(err)
}

type scalarQuoter struct {
	err error
}

const maxImplicitKeyRunes = 1024

func (q *scalarQuoter) Visit(node ast.Node) ast.Visitor {
	if q.err != nil {
		return nil
	}
	switch n := node.(type) {
	case *ast.MappingNode:
		q.err = checkNormalizedKeys(n)
	case *ast.MappingValueNode:
		if key, ok := n.Key.(*ast.StringNode); ok {
			// A multiline key cannot use the literal style in a simple mapping.
			quoteScalar(key, strings.ContainsRune(key.Value, '\n'))
			if utf8.RuneCountInString(key.String()) > maxImplicitKeyRunes {
				n.Key = explicitKey{key}
				// goccy uses the column of the quoted key to detect the
				// indentation of a literal value after an explicit key.
				if value, ok := n.Value.(*ast.StringNode); ok && strings.ContainsRune(value.Value, '\n') {
					value.Token.Type = token.DoubleQuoteType
				}
			}
		}
	case *ast.StringNode:
		quoteScalar(n, false)
	}
	return q
}

func checkNormalizedKeys(n *ast.MappingNode) error {
	keys := make(map[string]string, len(n.Values))
	for _, entry := range n.Values {
		if key, ok := entry.Key.(*ast.StringNode); ok {
			value, _ := scalarText(key)
			normalized := normalizeUTF8(value)
			if original, exists := keys[normalized]; exists && original != value {
				return errz.New("duplicate YAML mapping key after UTF-8 normalization")
			}
			keys[normalized] = value
		}
	}
	return nil
}

// scalarText unwraps strings the encoder has already quoted using strconv.Quote.
// Parsed YAML double-quoted nodes already hold the decoded value.
func scalarText(n *ast.StringNode) (value string, prequoted bool) {
	if n.Token.Type == token.StringType && strings.HasPrefix(n.Value, `"`) {
		if value, err := strconv.Unquote(n.Value); err == nil {
			return value, true
		}
	}
	return n.Value, false
}

// normalizeUTF8 replaces each malformed byte before quoting can turn it into
// a hex escape that YAML decodes as a different character.
func normalizeUTF8(s string) string {
	if !utf8.ValidString(s) {
		return string([]rune(s))
	}
	return s
}

func quoteScalar(n *ast.StringNode, forceQuote bool) {
	value, prequoted := scalarText(n)
	n.Value = normalizeUTF8(value)
	// goccy can leave controls in plain or block scalars. CR must also
	// be escaped to keep YAML's line-break normalization from changing it.
	// A single LF needs quotes because an empty clipped block decodes as empty.
	// goccy doesn't quote a "?" that YAML reads as the start of an explicit key.
	if prequoted || forceQuote || n.Value == "\n" || strings.ContainsFunc(n.Value, needsYAMLEscape) ||
		isLiteralUnsafe(n.Value) || n.Value == "?" || strings.HasPrefix(n.Value, "? ") {
		n.Token.Type = token.DoubleQuoteType
	}
}

// isLiteralUnsafe returns true if s is a multiline string that goccy's literal
// style doesn't preserve.
func isLiteralUnsafe(s string) bool {
	if !strings.ContainsRune(s, '\n') {
		return false
	}
	// YAML detects a literal block's indentation from its first non-empty line.
	// If that line starts with a space, the block needs an explicit indentation
	// indicator, which goccy doesn't write.
	if strings.HasPrefix(strings.TrimLeft(s, "\n"), " ") {
		return true
	}
	// goccy can trim the spaces from a final line that has only spaces.
	s = strings.TrimRight(s, "\n")
	return strings.HasSuffix(strings.TrimRight(s, " "), "\n")
}

// explicitKey moves the delimiter that goccy appends onto its own line.
type explicitKey struct{ *ast.StringNode }

func (k explicitKey) String() string {
	indent := strings.Repeat(" ", k.Token.Position.Column-1)
	return "? " + k.StringNode.String() + "\n" + indent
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

// Colorize returns the YAML text b colored with pr's YAML styles, as in
// sq's YAML output. If pr is monochrome, or b can't be colored without
// changing its text, b is returned as is.
func Colorize(pr *output.Printing, b []byte) []byte {
	p := newPrinter(pr.Scoped(theme.ScopeYAML))
	if p == nil {
		return b
	}
	return colorizeYAML(p, b)
}

func colorizeYAML(p *printer.Printer, b []byte) []byte {
	source := string(b)
	tokens := lexer.Tokenize(source)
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
	restoreMappingWhitespace(tokens, source)
	if colored := printYAMLColors(p, tokens, b); colored != nil {
		return colored
	}
	return b
}

// restoreMappingWhitespace replaces line breaks and indentation that the
// lexer can omit before the indicators of an explicit mapping entry.
func restoreMappingWhitespace(tokens token.Tokens, source string) {
	for _, tk := range tokens {
		if tk.Type == token.MappingKeyType || tk.Type == token.MappingValueType {
			afterSpace := strings.TrimLeft(source, " \t\n")
			if strings.HasPrefix(afterSpace, tk.Origin) {
				tk.Origin = source[:len(source)-len(afterSpace)+len(tk.Origin)]
			}
		}
		rest, ok := strings.CutPrefix(source, tk.Origin)
		if !ok {
			return
		}
		source = rest
	}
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
	p.Bool = property(pr.Bool)
	p.Number = property(pr.Number)
	p.MapKey = property(pr.Key)
	p.Anchor = property(pr.Anchor)
	p.Alias = property(pr.Alias)
	p.String = property(pr.String)
	return p
}

// property returns a goccy printer property func for style s. A style with
// no effect yields empty prefix and suffix, so it writes zero bytes.
func property(s *colorz.Style) func() *printer.Property {
	seqs := s.RawSeqs()
	return func() *printer.Property {
		return &printer.Property{Prefix: string(seqs.Prefix), Suffix: string(seqs.Suffix)}
	}
}
