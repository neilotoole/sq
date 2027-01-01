package xlsxw

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// escapeText returns s as it must be stored in an XLSX file. In the file's text,
// _xHHHH_ stands for the character with that hex code: it's how a file has a
// character that XML can't. So such characters are escaped, and so is text that
// already looks like an escape, such as "_x0041_", which Excel would show as "A".
//
// excelize escapes the latter itself when it writes a cell, but as of v2.11.1 it
// then stores the text that isn't escaped. It uses the escaped text only as the key
// to find an equal string, so that's stored once. Its escape for "_x0041_" is
// "_x005F_x0041_", which escapes the underscore. escapeText escapes the x instead,
// as in "__x0078_0041_". If both used the same escape, the key for one string could
// be another's escaped text, and a cell would get the wrong string.
func escapeText(s string) string {
	var sb strings.Builder
	var done int // s[:done] is in sb.
	for i, r := range s {
		if !isNotXML(r) && (r != 'x' || !isEscapeAt(s, i)) {
			continue
		}
		sb.WriteString(s[done:i])
		fmt.Fprintf(&sb, "_x%04X_", r)
		done = i + utf8.RuneLen(r)
	}
	if done == 0 {
		return s
	}
	sb.WriteString(s[done:])
	return sb.String()
}

// isEscapeAt returns true if the x at s[i] would be read as part of an escape once s
// is escaped.
func isEscapeAt(s string, i int) bool {
	const numDigits = 4
	if i == 0 || s[i-1] != '_' {
		return false
	}
	s = s[i+1:]
	if len(s) <= numDigits {
		return false
	}
	for _, c := range []byte(s[:numDigits]) {
		if !strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
			return false
		}
	}
	// The escape for the next character would start with an underscore.
	next, _ := utf8.DecodeRuneInString(s[numDigits:])
	return next == '_' || isNotXML(next)
}

// isNotXML returns true if an XML document can't have r, even as a character
// reference. All such characters have four hex digits at most.
func isNotXML(r rune) bool {
	return r < ' ' && r != '\t' && r != '\n' && r != '\r' || r == '\ufffe' || r == '\uffff'
}
