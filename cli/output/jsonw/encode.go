package jsonw

import (
	"encoding/base64"
	"math"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw/internal"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// monoEncoder provides methods for encoding JSON values
// without colorization (that is, in monochrome).
type monoEncoder struct {
	formatDatetime         func(time.Time) string
	formatDate             func(time.Time) string
	formatTime             func(time.Time) string
	formatDatetimeAsNumber bool
	formatDateAsNumber     bool
	formatTimeAsNumber     bool
	decimalAsNumber        bool
}

func (e monoEncoder) encodeTime(b []byte, v any) ([]byte, error) {
	return e.doEncodeTime(b, v, e.formatTime, e.formatTimeAsNumber)
}

func (e monoEncoder) encodeDatetime(b []byte, v any) ([]byte, error) {
	return e.doEncodeTime(b, v, e.formatDatetime, e.formatDatetimeAsNumber)
}

func (e monoEncoder) encodeDate(b []byte, v any) ([]byte, error) {
	return e.doEncodeTime(b, v, e.formatDate, e.formatDateAsNumber)
}

func (e monoEncoder) doEncodeTime(b []byte, v any, fn func(time.Time) string, asNumber bool) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return append(b, "null"...), nil
	case time.Time:
		s := fn(v)
		if asNumber {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				b = strconv.AppendInt(b, i, 10)
				return b, nil
			}
		}
		// A custom format can have any characters in it, such as a quote.
		return encodeString(b, s, false)
	case string:
		// If we've got a string, assume it's in the correct format
		return encodeString(b, v, false)
	default:
		return b, errz.Errorf("unsupported time type %T: %v", v, v)
	}
}

func (e monoEncoder) encodeAny(b []byte, v any) ([]byte, error) {
	switch v := v.(type) {
	default:
		return b, errz.Errorf("unexpected record field type %T: %#v", v, v)

	case nil:
		return append(b, "null"...), nil

	case int64:
		return strconv.AppendInt(b, v, 10), nil

	case float64:
		if !isFinite(v) {
			return append(b, "null"...), nil
		}
		return append(b, stringz.FormatFloat(v)...), nil

	case bool:
		return strconv.AppendBool(b, v), nil

	case []byte:
		var err error
		b, err = encodeBytes(b, v)
		if err != nil {
			return b, errz.Err(err)
		}
		return b, nil

	case string:
		var err error
		b, err = encodeString(b, v, false)
		if err != nil {
			return b, errz.Err(err)
		}
		return b, nil

	case decimal.Decimal:
		if e.decimalAsNumber {
			return append(b, stringz.FormatDecimal(v)...), nil
		}
		var err error
		b, err = encodeString(b, stringz.FormatDecimal(v), false)
		if err != nil {
			return b, errz.Err(err)
		}
		return b, nil

	case time.Time:
		// We really shouldn't be hitting this path? Instead should
		// hit encodeTime.
		return e.doEncodeTime(b, v, e.formatDatetime, e.formatDatetimeAsNumber)
	}
}

// colorEncoder provides methods for encoding JSON values
// with color.
type colorEncoder struct {
	formatDatetime func(time.Time) string
	formatDate     func(time.Time) string
	formatTime     func(time.Time) string

	// kindClr, if non-nil, is the color for the column's kind, used for
	// every non-null value. If nil (a column of unknown kind), the value's
	// runtime type picks the color.
	kindClr *internal.Color

	clrs                   internal.Colors
	formatDatetimeAsNumber bool
	formatDateAsNumber     bool
	formatTimeAsNumber     bool
	decimalAsNumber        bool
}

func (e *colorEncoder) encodeTime(b []byte, v any) ([]byte, error) {
	return e.doEncodeTime(b, v, e.formatTime, e.formatTimeAsNumber)
}

func (e *colorEncoder) encodeDatetime(b []byte, v any) ([]byte, error) {
	return e.doEncodeTime(b, v, e.formatDatetime, e.formatDatetimeAsNumber)
}

func (e *colorEncoder) encodeDate(b []byte, v any) ([]byte, error) {
	return e.doEncodeTime(b, v, e.formatDate, e.formatDateAsNumber)
}

// clr returns the color for a non-null value whose runtime type has color
// def: the column kind's color if known, else def.
func (e *colorEncoder) clr(def internal.Color) internal.Color {
	if e.kindClr != nil {
		return *e.kindClr
	}
	return def
}

func (e *colorEncoder) doEncodeTime(b []byte, v any, fn func(time.Time) string, asNumber bool) ([]byte, error) {
	start := len(b)
	clr := e.clr(e.clrs.Time)

	switch v := v.(type) {
	case nil:
		return e.clrs.AppendNull(b), nil
	case time.Time:
		b = append(b, clr.Prefix...)
		s := fn(v)

		if asNumber {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				b = strconv.AppendInt(b, i, 10)
				b = append(b, clr.Suffix...)
				return b, nil
			}
		}

		// A custom format can have any characters in it, such as a quote.
		var err error
		b, err = encodeString(b, s, false)
		if err != nil {
			return b[0:start], err
		}
		b = append(b, clr.Suffix...)
		return b, nil

	case string:
		// If we've got a string, assume it's in the correct format
		b = append(b, clr.Prefix...)
		var err error
		b, err = encodeString(b, v, false)
		if err != nil {
			return b[0:start], err
		}
		b = append(b, clr.Suffix...)
		return b, nil
	default:
		return b, errz.Errorf("unsupported time type %T: %v", v, v)
	}
}

func (e *colorEncoder) encodeAny(b []byte, v any) ([]byte, error) {
	switch v := v.(type) {
	default:
		return b, errz.Errorf("unexpected record field type %T: %#v", v, v)

	case nil:
		return e.clrs.AppendNull(b), nil

	case int64:
		b = append(b, e.clr(e.clrs.Int).Prefix...)
		b = strconv.AppendInt(b, v, 10)
		return append(b, e.clr(e.clrs.Int).Suffix...), nil

	case float64:
		if !isFinite(v) {
			return e.clrs.AppendNull(b), nil
		}
		b = append(b, e.clr(e.clrs.Float).Prefix...)
		b = append(b, stringz.FormatFloat(v)...)
		return append(b, e.clr(e.clrs.Float).Suffix...), nil

	case bool:
		b = append(b, e.clr(e.clrs.Bool).Prefix...)
		b = strconv.AppendBool(b, v)
		return append(b, e.clr(e.clrs.Bool).Suffix...), nil

	case []byte:
		var err error
		b = append(b, e.clr(e.clrs.Bytes).Prefix...)
		b, err = encodeBytes(b, v)
		if err != nil {
			return b, errz.Err(err)
		}
		b = append(b, e.clr(e.clrs.Bytes).Suffix...)
		return b, nil

	case string:
		b = append(b, e.clr(e.clrs.String).Prefix...)
		var err error
		b, err = encodeString(b, v, false)
		if err != nil {
			return b, errz.Err(err)
		}
		return append(b, e.clr(e.clrs.String).Suffix...), nil

	case decimal.Decimal:
		b = append(b, e.clr(e.clrs.Decimal).Prefix...)
		if e.decimalAsNumber {
			b = append(b, stringz.FormatDecimal(v)...)
			return append(b, e.clr(e.clrs.Decimal).Suffix...), nil
		}
		var err error
		b, err = encodeString(b, stringz.FormatDecimal(v), false)
		if err != nil {
			return b, errz.Err(err)
		}
		return append(b, e.clr(e.clrs.Decimal).Suffix...), nil

	case time.Time:
		// We really shouldn't be hitting this path? Instead should
		// hit encodeTime.
		return e.doEncodeTime(b, v, e.formatDatetime, e.formatDatetimeAsNumber)
	}
}

// punc holds the byte values of JSON punctuation chars
// like left bracket "[", right brace "}" etc. When
// colorizing, these values will include the terminal color codes.
type punc struct {
	comma    []byte
	colon    []byte
	lBrace   []byte
	rBrace   []byte
	lBracket []byte
	rBracket []byte
	// null is also included in punc just for convenience
	null []byte
}

func newPunc(pr *output.Printing) punc {
	var p punc

	if pr == nil || pr.IsMonochrome() || pr.Compact {
		p.comma = append(p.comma, ',')
		p.colon = append(p.colon, ':')
		p.lBrace = append(p.lBrace, '{')
		p.rBrace = append(p.rBrace, '}')
		p.lBracket = append(p.lBracket, '[')
		p.rBracket = append(p.rBracket, ']')
		p.null = append(p.null, "null"...)
		return p
	}

	clrs := internal.NewColors(pr)
	p.comma = clrs.AppendPunc(p.comma, ',')
	p.colon = clrs.AppendPunc(p.colon, ':')
	p.lBrace = clrs.AppendPunc(p.lBrace, '{')
	p.rBrace = clrs.AppendPunc(p.rBrace, '}')
	p.lBracket = clrs.AppendPunc(p.lBracket, '[')
	p.rBracket = clrs.AppendPunc(p.rBracket, ']')
	p.null = clrs.AppendNull(p.null)
	return p
}

func getFieldEncoders(recMeta record.Meta, pr *output.Printing) []func(b []byte, v any) ([]byte, error) {
	encodeFns := make([]func(b []byte, v any) ([]byte, error), len(recMeta))

	if pr.IsMonochrome() {
		enc := monoEncoder{
			formatDatetime:         pr.FormatDatetime,
			formatDatetimeAsNumber: pr.FormatDatetimeAsNumber,
			formatDate:             pr.FormatDate,
			formatDateAsNumber:     pr.FormatDateAsNumber,
			formatTime:             pr.FormatTime,
			formatTimeAsNumber:     pr.FormatTimeAsNumber,
			decimalAsNumber:        pr.DecimalAsNumber,
		}

		for i := range recMeta {
			switch recMeta[i].Kind() { //nolint:exhaustive
			case kind.Time:
				encodeFns[i] = func(b []byte, v any) ([]byte, error) {
					return enc.encodeTime(b, pr.TimeValue(kind.Time, v))
				}
			case kind.Date:
				encodeFns[i] = enc.encodeDate
			case kind.Datetime:
				encodeFns[i] = enc.encodeDatetime
			default:
				encodeFns[i] = enc.encodeAny
			}
		}

		return encodeFns
	}

	clrs := internal.NewColors(pr)

	// Else, we want color encoders
	enc := colorEncoder{
		clrs:                   clrs,
		formatDatetime:         pr.FormatDatetime,
		formatDatetimeAsNumber: pr.FormatDatetimeAsNumber,
		formatDate:             pr.FormatDate,
		formatDateAsNumber:     pr.FormatDateAsNumber,
		formatTime:             pr.FormatTime,
		formatTimeAsNumber:     pr.FormatTimeAsNumber,
		decimalAsNumber:        pr.DecimalAsNumber,
	}
	for i := range recMeta {
		// Each column gets its own encoder, carrying the color for the
		// column's kind. An actual null is always colored as null.
		colEnc := enc
		colEnc.kindClr = kindColor(clrs, recMeta[i].Kind())
		switch recMeta[i].Kind() { //nolint:exhaustive
		case kind.Time:
			encodeFns[i] = func(b []byte, v any) ([]byte, error) {
				return colEnc.encodeTime(b, pr.TimeValue(kind.Time, v))
			}
		case kind.Date:
			encodeFns[i] = colEnc.encodeDate
		case kind.Datetime:
			encodeFns[i] = colEnc.encodeDatetime
		default:
			encodeFns[i] = colEnc.encodeAny
		}
	}

	return encodeFns
}

// kindColor returns the color for values of kind k, or nil for kind.Unknown
// (and kind.Null), whose values are colored by their runtime type.
func kindColor(clrs internal.Colors, k kind.Kind) *internal.Color {
	var c internal.Color
	switch k { //nolint:exhaustive // Unknown and Null use the value's runtime type.
	case kind.Text:
		c = clrs.String
	case kind.UUID:
		c = clrs.UUID
	case kind.Int:
		c = clrs.Int
	case kind.Float:
		c = clrs.Float
	case kind.Decimal:
		c = clrs.Decimal
	case kind.Bool:
		c = clrs.Bool
	case kind.Bytes:
		c = clrs.Bytes
	case kind.Datetime:
		c = clrs.Time
	case kind.Date:
		c = clrs.Date
	case kind.Time:
		c = clrs.TimeOfDay
	default:
		return nil
	}
	return &c
}

// encodeString encodes s, appending to b and returning
// the resulting []byte.
func encodeString(b []byte, s string, escapeHTML bool) ([]byte, error) { //nolint:unparam
	// This function is copied from the segment.io JSON encoder.
	const hex = "0123456789abcdef"

	i := 0
	j := 0

	b = append(b, '"')

	for j < len(s) {
		c := s[j]

		if c >= 0x20 && c <= 0x7f && c != '\\' && c != '"' && (!escapeHTML || (c != '<' && c != '>' && c != '&')) {
			// fast path: most of the time, printable ascii characters are used
			j++
			continue
		}

		switch c {
		case '\\', '"':
			b = append(b, s[i:j]...)
			b = append(b, '\\', c)
			i = j + 1
			j++
			continue

		case '\n':
			b = append(b, s[i:j]...)
			b = append(b, '\\', 'n')
			i = j + 1
			j++
			continue

		case '\r':
			b = append(b, s[i:j]...)
			b = append(b, '\\', 'r')
			i = j + 1
			j++
			continue

		case '\t':
			b = append(b, s[i:j]...)
			b = append(b, '\\', 't')
			i = j + 1
			j++
			continue

		case '\b':
			b = append(b, s[i:j]...)
			b = append(b, '\\', 'b')
			i = j + 1
			j++
			continue

		case '\f':
			b = append(b, s[i:j]...)
			b = append(b, '\\', 'f')
			i = j + 1
			j++
			continue

		case '<', '>', '&':
			b = append(b, s[i:j]...)
			b = append(b, `\u00`...)
			b = append(b, hex[c>>4], hex[c&0xF])
			i = j + 1
			j++
			continue
		}

		// This encodes bytes < 0x20 except for \b, \f, \t, \n and \r.
		if c < 0x20 {
			b = append(b, s[i:j]...)
			b = append(b, `\u00`...)
			b = append(b, hex[c>>4], hex[c&0xF])
			i = j + 1
			j++
			continue
		}

		r, size := utf8.DecodeRuneInString(s[j:])

		if r == utf8.RuneError && size == 1 {
			b = append(b, s[i:j]...)
			// Write the replacement character itself, not the escape, as
			// Go 1.27's encoding/json and jsoncolor do.
			b = append(b, "\ufffd"...)
			i = j + size
			j += size
			continue
		}

		switch r {
		case '\u2028', '\u2029':
			// U+2028 is LINE SEPARATOR.
			// U+2029 is PARAGRAPH SEPARATOR.
			// They are both technically valid characters in JSON strings,
			// but don't work in JSONP, which has to be evaluated as JavaScript,
			// and can lead to security holes there. It is valid JSON to
			// escape them, so we do so unconditionally.
			// See http://timelessrepo.com/json-isnt-a-javascript-subset for discussion.
			b = append(b, s[i:j]...)
			b = append(b, `\u202`...)
			b = append(b, hex[r&0xF])
			i = j + size
			j += size
			continue
		}

		j += size
	}

	b = append(b, s[i:]...)
	b = append(b, '"')
	return b, nil
}

// encodeBytes encodes v in base64 and appends to b, returning
// the resulting slice.
func encodeBytes(b, v []byte) ([]byte, error) { //nolint:unparam
	// This function is copied from the segment.io JSON encoder.

	if v == nil {
		return append(b, "null"...), nil
	}

	n := base64.StdEncoding.EncodedLen(len(v)) + 2

	if avail := cap(b) - len(b); avail < n {
		newB := make([]byte, cap(b)+(n-avail))
		copy(newB, b)
		b = newB[:len(b)]
	}

	i := len(b)
	j := len(b) + n

	b = b[:j]
	b[i] = '"'
	base64.StdEncoding.Encode(b[i+1:j-1], v)
	b[j-1] = '"'
	return b, nil
}

// isFinite reports whether f is neither NaN nor an infinity. JSON has no
// literal for NaN or ±Inf, so the record writers print a non-finite float as
// null, as JavaScript's JSON.stringify does, keeping every result valid JSON.
func isFinite(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}
