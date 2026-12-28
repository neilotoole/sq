package sqlsplit

// DuckDB returns the rules for DuckDB. No statement has semicolons in its body:
// the action of a CREATE TRIGGER is a single statement, and the statements of a
// MACRO are queries.
func DuckDB() *Rules {
	return &Rules{
		ExtraSpace:     isDuckDBSpace,
		BacktickQuotes: true,
		DollarQuotes:   true,
		EscapeStrings:  true,
		NestedComments: true,
		CREndsComment:  true,
		DotCommands:    true,
	}
}

// isDuckDBSpace implements Rules.ExtraSpace. The characters aren't the same as
// those of unicode.IsSpace.
func isDuckDBSpace(r rune) bool {
	switch r {
	case '\v', '\u00a0', '\u202f', '\u205f', '\u2060', '\u3000', '\ufeff':
		return true
	default:
		return r >= '\u2000' && r <= '\u200b'
	}
}
