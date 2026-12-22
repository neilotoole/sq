package colorz

// Hyperlink returns text as a terminal hyperlink to uri (OSC 8): in a
// terminal that supports it, the text is clickable; others show the text as
// it is. text may itself contain styling escape codes.
func Hyperlink(uri, text string) string {
	return "\x1b]8;;" + uri + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}
