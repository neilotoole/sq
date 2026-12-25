package stringz

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Printable returns s with characters that would change a terminal rather
// than print shown as visible ones: a tab as "→", and other control
// characters and invalid UTF-8 as "·". Text that sq doesn't control, such
// as from a user's theme file, goes through it before it's printed, so
// that it can't move the cursor, change colors or send other escape codes.
func Printable(s string) string {
	ok := true
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) {
			ok = false
			break
		}
	}
	if ok {
		return s
	}
	var sb strings.Builder
	for i, r := range s {
		_, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '\t':
			sb.WriteString("→")
		case r == utf8.RuneError && size == 1, unicode.IsControl(r):
			sb.WriteString("·")
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
