package oracle

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// trimColumnDefault removes catalog padding while keeping a line ending when
// a final SQL line comment would otherwise consume the rest of a replayed
// column definition.
func trimColumnDefault(expr string) string {
	trimmed := strings.TrimRightFunc(expr, unicode.IsSpace)
	if !strings.Contains(trimmed, "--") || !endsInLineComment(trimmed) {
		return trimmed
	}

	padding := expr[len(trimmed):]
	if i := strings.IndexByte(padding, '\n'); i > 0 && padding[i-1] == '\r' {
		return trimmed + "\r\n"
	}
	return trimmed + "\n"
}

// endsInLineComment checks for a line comment that reaches the end of s. It
// skips quoted text and block comments, whose contents may also contain --.
func endsInLineComment(s string) bool {
	for s != "" {
		var end string
		switch {
		case strings.HasPrefix(s, "--"):
			// Oracle terminates a line comment at LF, including CRLF.
			_, rest, found := strings.Cut(s, "\n")
			if !found {
				return true
			}
			s = rest
			continue
		case strings.HasPrefix(s, "/*"):
			end, s = "*/", s[2:]
		case s[0] == '\'' || s[0] == '"':
			// Doubled delimiters are scanned as adjacent quoted spans.
			end, s = s[:1], s[1:]
		case len(s) > 2 && (s[0] == 'q' || s[0] == 'Q') && s[1] == '\'':
			// Oracle alternative quoting, including q'[text]' and q'!text!'.
			delim, width := utf8.DecodeRuneInString(s[2:])
			if i := strings.IndexRune("[{(<", delim); i >= 0 {
				delim = rune("]})>"[i])
			}
			end, s = string(delim)+"'", s[2+width:]
		default:
			s = s[1:]
			continue
		}
		_, s, _ = strings.Cut(s, end)
	}
	return false
}
