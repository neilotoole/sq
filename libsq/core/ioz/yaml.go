package ioz

import (
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// YAMLNeedsQuotes returns true if s must be double-quoted in YAML, and the
// goccy/go-yaml encoder can't be relied on to do so. Without quotes, the YAML
// is invalid, or s is different when it's read back. A false result doesn't mean
// that s can be written without quotes: the encoder quotes other strings itself.
func YAMLNeedsQuotes(s string) bool {
	switch s {
	case "":
		return false
	case "?",
		".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF", "-.inf", "-.Inf", "-.INF",
		".nan", ".NaN", ".NAN":
		// YAML reads a "?" as the start of an explicit key, and the others as
		// numbers.
		return true
	}

	// goccy can leave controls in plain or block scalars. CR must also
	// be escaped to keep YAML's line-break normalization from changing it.
	// A block that has only line breaks can decode as empty, or be invalid.
	return strings.HasPrefix(s, "? ") || strings.Trim(s, "\n") == "" ||
		strings.ContainsFunc(s, needsYAMLEscape) || isLiteralUnsafe(s) ||
		isYAMLNumber(s) || IsYAMLTimestamp(s)
}

// yamlNumberRegex matches text that yaml.v3 reads as a number if it has no
// underscores. It includes what goccy doesn't quote, because goccy reads it as
// text: an exponent without a decimal point ("1e3"), a leading zero in a number
// that isn't octal ("08540"), "0X1", and a sign after a prefix ("0b-1").
var yamlNumberRegex = regexp.MustCompile(
	`^[-+]?(0[xX][0-9a-fA-F]+|0[oO][-+]?[0-7]+|0[bB][-+]?[01]+|` +
		`(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?)$`,
)

// isYAMLNumber returns true if a YAML parser could read s as a number.
func isYAMLNumber(s string) bool {
	if s == "" || s[0] == '_' || !strings.ContainsAny(s, "0123456789") {
		return false
	}
	return yamlNumberRegex.MatchString(strings.ReplaceAll(s, "_", ""))
}

// yamlTimestampRegex matches the formats at http://yaml.org/type/timestamp.html,
// and the variants that yaml.v3 accepts: no leading zeros, and a comma before
// the fraction. It doesn't match a tab, which the YAML type allows as a space,
// because text with a tab always needs quotes.
var yamlTimestampRegex = regexp.MustCompile(
	`^[0-9]{4}-[0-9]{1,2}-[0-9]{1,2}` +
		`(([Tt]| +)[0-9]{1,2}:[0-9]{1,2}:[0-9]{1,2}(\.[0-9]*|,[0-9]+)?( *(Z|[-+][0-9]{1,2}(:?[0-9]{2})?))?)?$`,
)

// IsYAMLTimestamp returns true if a YAML parser could read s as a date, or a
// date and time, and s is valid YAML without quotes.
func IsYAMLTimestamp(s string) bool {
	return yamlTimestampRegex.MatchString(s)
}

// IsYAMLTimeNode returns true if n, from the goccy encoder, is a [time.Time] and
// not text. The encoder writes a time in this format without quotes, and always
// quotes text in this format.
func IsYAMLTimeNode(n *ast.StringNode) bool {
	_, err := time.Parse(time.RFC3339Nano, n.Value)
	return err == nil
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
	// If the last line that isn't empty ends in spaces, goccy can trim them.
	return strings.HasSuffix(strings.TrimRight(s, "\n"), " ")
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

// yamlQuoter is an [ast.Visitor] that double-quotes each string for which
// [YAMLNeedsQuotes] returns true, and each mapping key that has a line break.
type yamlQuoter struct{}

// Visit implements [ast.Visitor].
func (q yamlQuoter) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.MappingValueNode:
		// A key can't be a literal block.
		if key, ok := n.Key.(*ast.StringNode); ok && strings.ContainsRune(key.Value, '\n') {
			quoteYAMLNode(key)
		}
	case *ast.StringNode:
		// A string that the encoder has quoted starts with a quote, and has no
		// characters that need to be escaped.
		if !IsYAMLTimeNode(n) && YAMLNeedsQuotes(n.Value) {
			quoteYAMLNode(n)
		}
	}
	return q
}

func quoteYAMLNode(n *ast.StringNode) {
	// Replace malformed UTF-8, which a quoted string would have as a hex
	// escape, and YAML reads that as a different character.
	n.Value = string([]rune(n.Value))
	n.Token.Type = token.DoubleQuoteType
}
