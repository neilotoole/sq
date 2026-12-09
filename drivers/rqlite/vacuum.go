package rqlite

import (
	"strings"
	"unicode"
)

// firstSQLKeyword returns the first keyword after whitespace and SQL comments,
// in upper case. It's a cheap check before parsing a statement as VACUUM.
func firstSQLKeyword(sql string) string {
	rest := sql
	for {
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		switch {
		case strings.HasPrefix(rest, "--"):
			i := strings.IndexByte(rest, '\n')
			if i < 0 {
				return ""
			}
			rest = rest[i+1:]
		case strings.HasPrefix(rest, "/*"):
			i := strings.Index(rest[2:], "*/")
			if i < 0 {
				return ""
			}
			// Skip the opener, the body up to the closer, and the closer.
			rest = rest[2+i+2:]
		default:
			word := rest
			if i := strings.IndexFunc(rest, func(r rune) bool {
				return !unicode.IsLetter(r) && r != '_'
			}); i >= 0 {
				word = rest[:i]
			}
			return strings.ToUpper(word)
		}
	}
}
