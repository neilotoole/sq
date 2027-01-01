package sqlsplit

import (
	"strings"
)

// ClickHouse returns the rules for ClickHouse. No statement has semicolons in its
// body.
func ClickHouse() *Rules {
	return &Rules{
		ExtraSpace:          isClickHouseSpace,
		ASCIIWords:          true,
		BacktickQuotes:      true,
		BackslashEscapes:    true,
		BackslashInBacktick: true,
		CurlyQuotes:         true,
		DollarQuotes:        true,
		DollarTagDigits:     true,
		NestedComments:      true,
		HashComments:        true,
		HashNeedsSpace:      true,
		SlashComments:       true,
		InsertData:          true,
		OnlyQueryAfterWith:  true,
		ExecuteAs:           true,
	}
}

// ClickHouseVerb is [FirstVerb] for ClickHouse.
func ClickHouseVerb(sql string) (string, error) {
	return FirstVerb(sql, ClickHouse())
}

// IsClickHouseString returns true if tok, from Tokens, is a string, and not a quoted
// name. It can be in dollar quotes, but "$" can also be in a name.
func IsClickHouseString(tok string) bool {
	return strings.HasPrefix(tok, "'") || strings.HasPrefix(tok, "‘") ||
		(len(tok) > 1 && strings.HasPrefix(tok, "$") && strings.HasSuffix(tok, "$"))
}

// isClickHouseSpace implements Rules.ExtraSpace. The characters aren't the same
// as those of unicode.IsSpace.
func isClickHouseSpace(r rune) bool {
	switch r {
	case '\v', '\u0085', '\u00a0', '\u180e', '\u2028', '\u2029', '\u202f', '\u205f', '\u2060', '\u3000', '\ufeff':
		return true
	default:
		return r >= '\u2000' && r <= '\u200d'
	}
}
