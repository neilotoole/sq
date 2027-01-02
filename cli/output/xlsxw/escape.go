package xlsxw

import (
	"fmt"
	"strings"
	"unicode/utf8"

	excelize "github.com/xuri/excelize/v2"
)

// In an XLSX file's text, _xHHHH_ stands for the character with that hex code: it's
// how a file has a character that XML can't. So such characters are escaped, and so is
// the underscore of text that already looks like an escape: "_x0041_", which would be
// read as "A", is stored as "_x005F_x0041_".
//
// As of v2.11.1, excelize's SetCellStr doesn't do that correctly. It works out the
// escaped text, but stores the original, and replaces control characters with U+FFFD.
// It uses the escaped text only as the key of the stored string, and looks up the key
// with the original text of each cell. So another cell with the text "_x005F_x0041_"
// would get the string "_x0041_", and an equal string wouldn't be found.
//
// So excelize gets text from hideEscapes, which has nothing to escape, and
// escapeSharedStrings puts the escaped text in the file before it's written.

// hiddenX stands for an x after an underscore in text from hideEscapes. It isn't valid
// UTF-8, so the text can't already have it.
const hiddenX = "\xff"

// hideEscapes returns s without anything that looks like an escape. Two strings have
// the same result only if they're equal, apart from bytes that aren't valid UTF-8.
// Those become U+FFFD, because XML can't have them. The result isn't longer than s, as
// Excel counts characters.
func hideEscapes(s string) string {
	if !utf8.ValidString(s) {
		s = string([]rune(s))
	}
	return strings.ReplaceAll(s, "_x", "_"+hiddenX)
}

// escapeSharedStrings escapes the text of all cells of xfile, which must be from
// hideEscapes. It must be called once, when no more cells will be set.
func escapeSharedStrings(xfile *excelize.File) {
	if xfile.SharedStrings == nil {
		return // No cell has text.
	}
	for _, item := range xfile.SharedStrings.SI {
		if item.T != nil {
			item.T.Val = escapeText(strings.ReplaceAll(item.T.Val, hiddenX, "x"))
		}
	}
}

// escapeText returns s as it must be stored in the file.
func escapeText(s string) string {
	var sb strings.Builder
	var done int // s[:done] is in sb.
	for i, r := range s {
		if !isNotXML(r) && (r != '_' || !isEscape(s[i:])) {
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

// isEscape returns true if s, which starts with an underscore, would be read as
// starting with an escape, once the rest of it is escaped.
func isEscape(s string) bool {
	const prefix, numDigits = "_x", 4
	s, ok := strings.CutPrefix(s, prefix)
	if !ok || len(s) <= numDigits {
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
