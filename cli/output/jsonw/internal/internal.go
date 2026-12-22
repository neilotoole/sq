package internal

import (
	"strconv"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

// Colors encapsulates colorization of JSON output.
type Colors struct {
	Null   Color
	Bool   Color
	Number Color
	String Color
	Key    Color
	Bytes  Color
	Time   Color
	Punc   Color

	// The styles below are for record output, which sq encodes itself, so
	// it can color by column kind and punctuation mark. The jsoncolor
	// palette (see JSONPalette) has only the fields above.

	// UUID is for values of the uuid kind.
	UUID Color

	// Int is for values of the int kind.
	Int Color

	// Float is for values of the float kind.
	Float Color

	// Decimal is for values of the decimal kind.
	Decimal Color

	// Date is for values of the date kind.
	Date Color

	// TimeOfDay is for values of the time kind. (Time is for datetime.)
	TimeOfDay Color

	// Comma, Colon, Brace and Bracket are the punctuation variants.
	Comma   Color
	Colon   Color
	Brace   Color
	Bracket Color
}

// AppendNull appends a colorized "null" to b.
func (c Colors) AppendNull(b []byte) []byte {
	b = append(b, c.Null.Prefix...)
	b = append(b, "null"...)
	return append(b, c.Null.Suffix...)
}

// AppendBool appends the colorized bool v to b.
func (c Colors) AppendBool(b []byte, v bool) []byte {
	b = append(b, c.Bool.Prefix...)

	if v {
		b = append(b, "true"...)
	} else {
		b = append(b, "false"...)
	}

	return append(b, c.Bool.Suffix...)
}

// AppendKey appends the colorized key v to b.
func (c Colors) AppendKey(b, v []byte) []byte {
	b = append(b, c.Key.Prefix...)
	b = append(b, v...)
	return append(b, c.Key.Suffix...)
}

// AppendInt64 appends the colorized int64 v to b.
func (c Colors) AppendInt64(b []byte, v int64) []byte {
	b = append(b, c.Number.Prefix...)
	b = strconv.AppendInt(b, v, 10)
	return append(b, c.Number.Suffix...)
}

// AppendUint64 appends the colorized uint64 v to b.
func (c Colors) AppendUint64(b []byte, v uint64) []byte {
	b = append(b, c.Number.Prefix...)
	b = strconv.AppendUint(b, v, 10)
	return append(b, c.Number.Suffix...)
}

// AppendPunc appends the colorized punctuation mark v to b, using the style
// of v's punctuation variant: comma, colon, brace or bracket.
func (c Colors) AppendPunc(b []byte, v byte) []byte {
	clr := c.Punc
	switch v {
	case ',':
		clr = c.Comma
	case ':':
		clr = c.Colon
	case '{', '}':
		clr = c.Brace
	case '[', ']':
		clr = c.Bracket
	}
	b = append(b, clr.Prefix...)
	b = append(b, v)
	return append(b, clr.Suffix...)
}

// Color is used to render terminal colors. The Prefix
// value is written, then the actual value, then the suffix.
type Color struct {
	// Prefix is the terminal color code prefix to print before the value (may be empty).
	Prefix []byte

	// Suffix is the terminal color code suffix to print after the value (may be empty).
	Suffix []byte
}

// newColor creates a Color instance from a style. The sequences are taken
// even if the style is disabled: NewColors checks for monochrome itself.
func newColor(s *colorz.Style) Color {
	seqs := s.RawSeqs()
	return Color{Prefix: seqs.Prefix, Suffix: seqs.Suffix}
}

// NewColors builds a Colors instance from a Printing instance.
func NewColors(pr *output.Printing) Colors {
	if pr == nil || pr.IsMonochrome() {
		return Colors{}
	}

	return Colors{
		Null:      newColor(pr.Null),
		Bool:      newColor(pr.Bool),
		Bytes:     newColor(pr.Bytes),
		Number:    newColor(pr.Number),
		String:    newColor(pr.String),
		Time:      newColor(pr.Datetime),
		Key:       newColor(pr.Key),
		Punc:      newColor(pr.Punc),
		UUID:      newColor(pr.StringUUID),
		Int:       newColor(pr.NumberInt),
		Float:     newColor(pr.NumberFloat),
		Decimal:   newColor(pr.NumberDecimal),
		Date:      newColor(pr.DatetimeDate),
		TimeOfDay: newColor(pr.DatetimeTime),
		Comma:     newColor(pr.PuncComma),
		Colon:     newColor(pr.PuncColon),
		Brace:     newColor(pr.PuncBrace),
		Bracket:   newColor(pr.PuncBracket),
	}
}
