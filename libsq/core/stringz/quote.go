package stringz

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// DoubleQuote double-quotes (and escapes) s.
//
//	hello "world"  -->  "hello ""world"""
func DoubleQuote(s string) string {
	const q = '"'
	sb := strings.Builder{}
	sb.WriteRune(q)
	for _, r := range s {
		if r == q {
			sb.WriteRune(q)
		}
		sb.WriteRune(r)
	}
	sb.WriteRune(q)
	return sb.String()
}

// StripDoubleQuote strips double quotes from s,
// or returns s unchanged if it is not correctly double-quoted.
func StripDoubleQuote(s string) string {
	if len(s) < 2 {
		return s
	}

	if s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

// BacktickQuote backtick-quotes (and escapes) s.
//
//	hello `world`  --> `hello ``world```
func BacktickQuote(s string) string {
	const q = '`'
	sb := strings.Builder{}
	sb.WriteRune(q)
	for _, r := range s {
		if r == q {
			sb.WriteRune(q)
		}
		sb.WriteRune(r)
	}
	sb.WriteRune(q)
	return sb.String()
}

// SingleQuote single-quotes (and escapes) s.
//
//	jessie's girl  -->  'jessie''s girl'
func SingleQuote(s string) string {
	const q = '\''
	sb := strings.Builder{}
	sb.WriteRune(q)
	for _, r := range s {
		if r == q {
			sb.WriteRune(q)
		}
		sb.WriteRune(r)
	}
	sb.WriteRune(q)
	return sb.String()
}

// EncodeStringLiteral returns s as a SLQ STRING token: double-quoted, with
// `"`, `\` and control characters backslash-escaped. It is the inverse of
// DecodeStringLiteralBody, and is the way to put an arbitrary name into a
// SLQ query, for example as a quoted selector:
//
//	path\name  -->  "path\\name"
//	a"b        -->  "a\"b"
//
// Iteration is byte-based because all escaped characters are ASCII;
// multi-byte UTF-8 sequences pass through unchanged.
func EncodeStringLiteral(s string) string {
	const hex = "0123456789abcdef"
	var b strings.Builder
	b.Grow(len(s) + 2)
	_ = b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"', '\\':
			_ = b.WriteByte('\\')
			_ = b.WriteByte(c)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				b.WriteString(`\u00`)
				_ = b.WriteByte(hex[c>>4])
				_ = b.WriteByte(hex[c&0xf])
				continue
			}
			_ = b.WriteByte(c)
		}
	}
	_ = b.WriteByte('"')
	return b.String()
}

// DecodeStringLiteralBody decodes the body of a SLQ STRING token (the
// characters between the surrounding double quotes), translating the
// backslash escapes permitted by grammar/SLQ.g4 (\", \\, \/, \b, \f, \n,
// \r, \t, \uXXXX) into their actual rune values. Unescaped characters are
// passed through verbatim. Iteration is byte-based because all escape
// characters are ASCII; multi-byte UTF-8 sequences outside escapes pass
// through byte-for-byte unchanged.
func DecodeStringLiteralBody(body string) (string, error) {
	if !strings.Contains(body, `\`) {
		return body, nil
	}
	var b strings.Builder
	b.Grow(len(body))
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' {
			_ = b.WriteByte(c)
			continue
		}
		i++
		if i >= len(body) {
			return "", errz.Errorf("malformed string literal: dangling backslash")
		}
		var decoded byte
		switch esc := body[i]; esc {
		case '"', '\\', '/':
			decoded = esc
		case 'b':
			decoded = '\b'
		case 'f':
			decoded = '\f'
		case 'n':
			decoded = '\n'
		case 'r':
			decoded = '\r'
		case 't':
			decoded = '\t'
		case 'u':
			if i+4 >= len(body) {
				return "", errz.Errorf(`malformed string literal: short \u escape`)
			}
			// 4 hex digits => value fits in uint16, so rune(v) is in range.
			v, err := strconv.ParseUint(body[i+1:i+5], 16, 16)
			if err != nil {
				return "", errz.Wrap(err, `malformed string literal: invalid \u escape`)
			}
			i += 4
			r := rune(v)
			if utf16.IsSurrogate(r) {
				// Combine a UTF-16 surrogate pair (e.g. 😀) into a
				// single astral codepoint, matching JSON decoding. A high
				// surrogate followed by a "\uXXXX" low surrogate yields the
				// combined rune; any unpaired surrogate decodes to U+FFFD, as
				// encoding/json does.
				if lo, ok := peekUnicodeEscape(body, i+1); ok {
					if combined := utf16.DecodeRune(r, lo); combined != unicode.ReplacementChar {
						b.WriteRune(combined)
						i += 6 // Consume the trailing \uXXXX low surrogate.
						continue
					}
				}
				b.WriteRune(unicode.ReplacementChar)
				continue
			}
			b.WriteRune(r)
			continue
		default:
			return "", errz.Errorf(`malformed string literal: invalid escape \%c`, esc)
		}
		_ = b.WriteByte(decoded)
	}
	return b.String(), nil
}

// peekUnicodeEscape reports whether body[i:] begins with a "\uXXXX" escape,
// returning the decoded 16-bit value as a rune when it does. It is used to
// look ahead for the low half of a UTF-16 surrogate pair.
func peekUnicodeEscape(body string, i int) (r rune, ok bool) {
	if i+6 > len(body) || body[i] != '\\' || body[i+1] != 'u' {
		return 0, false
	}
	v, err := strconv.ParseUint(body[i+2:i+6], 16, 16)
	if err != nil {
		return 0, false
	}
	return rune(v), true
}
