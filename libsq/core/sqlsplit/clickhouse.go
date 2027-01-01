package sqlsplit

import (
	"errors"
	"io"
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

// ClickHouseVerb returns the [Stmt.Verb] of the first statement of sql, or [io.EOF] if
// there's none. It reads no further than it needs to, and so it's fast even if the
// statement has a lot of data, as an INSERT can. It also doesn't see an error in what
// follows. It's only for ClickHouse: other databases have statements with semicolons
// in them, for example, which it doesn't handle.
func ClickHouseVerb(sql string) (string, error) {
	rules := ClickHouse()
	s := New(strings.NewReader(sql), rules)
	scan := verbScanner{rules: rules}
	for started := false; ; {
		start := len(s.buf)
		kind, err := s.token(started)
		if errors.Is(err, io.EOF) && started {
			return scan.verb, nil
		}
		if err != nil {
			return "", err
		}
		tok := string(s.buf[start:])
		switch {
		case kind == tokSpace:
			continue
		case tok == ";":
			if started {
				return scan.verb, nil
			}
			continue // It ends an empty statement.
		}
		started = true
		scan.token(kind, tok)
		if scan.done() {
			return scan.verb, nil
		}
	}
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
