package bigquery

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// nameEscape stands for an encoded byte, together with the two hex digits
	// that follow it. It's U+01C3, a letter that BigQuery accepts in a name.
	nameEscape = "ǃ"

	// nameMarker is the start of an encoded name.
	nameMarker = "ǃǃ"

	// maxNameLen is BigQuery's limit on the length of a column's name or alias,
	// in characters.
	maxNameLen = 300
)

// nameEscapeRe matches an encoded byte.
var nameEscapeRe = regexp.MustCompile(nameEscape + `[0-9a-f]{2}`)

// domainProjectRe matches a domain-scoped project, such as
// "example.com:my-proj".
var domainProjectRe = regexp.MustCompile(`^[a-z0-9-]+(?:\.[a-z0-9-]+)+:[a-z](?:[a-z0-9-]*[a-z0-9])?$`)

// legalNameRune returns true if BigQuery accepts r in the name of a column or
// an alias.
func legalNameRune(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.Pd, unicode.Pc) ||
		strings.ContainsRune(" #%&'+/:<=>|", r)
}

// enquote returns s as a quoted identifier. If s has a character that BigQuery
// rejects, the identifier is an encoded form of s: see encodeName.
func enquote(s string) string { return "`" + encodeName(s) + "`" }

// encodeName returns the form of s that's used in SQL. A name that BigQuery
// accepts is returned as is, including that of a wildcard table, such as
// "events_*", or of a domain-scoped project. Any other name is encoded: it
// starts with nameMarker, and has nameEscape and two hex digits for each byte
// of a character that BigQuery rejects. So "sum(.x)" becomes "ǃǃsumǃ28ǃ2exǃ29".
//
// A name that already starts with nameMarker is encoded too, so that
// decodeName is exact.
func encodeName(s string) string {
	if !strings.HasPrefix(s, nameMarker) {
		illegal := func(r rune) bool { return !legalNameRune(r) }
		if !strings.ContainsFunc(strings.TrimSuffix(s, "*"), illegal) || domainProjectRe.MatchString(s) {
			return s
		}
	}

	var sb strings.Builder
	sb.WriteString(nameMarker)
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		char := s[:size]
		s = s[size:]
		if legalNameRune(r) && char != nameEscape {
			sb.WriteString(char)
			continue
		}
		for _, b := range []byte(char) {
			fmt.Fprintf(&sb, "%s%02x", nameEscape, b)
		}
	}
	return sb.String()
}

// decodeName returns the name that s encodes. If s isn't exactly what
// encodeName returns for some name, it's a name in its own right, and is
// returned as is.
func decodeName(s string) string {
	encoded, ok := strings.CutPrefix(s, nameMarker)
	if !ok {
		return s
	}
	name := nameEscapeRe.ReplaceAllStringFunc(encoded, func(esc string) string {
		b, _ := strconv.ParseUint(esc[len(nameEscape):], 16, 8) // The regexp ensures that it's valid.
		return string([]byte{byte(b)})
	})
	if !utf8.ValidString(name) || encodeName(name) != s {
		return s
	}
	return name
}

// quotedNameRe matches text in quotes or backticks that may be an encoded name.
// A name can have a single quote, so one that's followed by a letter or digit,
// as in "it's", isn't taken for the end.
var quotedNameRe = regexp.MustCompile("`" + nameMarker + "[^`]*`" +
	`|"` + nameMarker + `[^"]*"` +
	`|'` + nameMarker + `[^']*'\B`)

// decodeQuotedNames returns msg, a message from BigQuery, with each encoded name
// that's in quotes or backticks decoded. Any other encoded name is left as is:
// a name can have spaces, so it isn't certain where it ends.
func decodeQuotedNames(msg string) string {
	return quotedNameRe.ReplaceAllStringFunc(msg, func(quoted string) string {
		last := len(quoted) - 1
		return quoted[:1] + decodeName(quoted[1:last]) + quoted[last:]
	})
}
