package sqlparser

import "strings"

// noSuchTable is the text of SQLite's error for a table or view that doesn't
// exist, as in "no such table: actor". rqlite returns the same text.
const noSuchTable = "no such table: "

// NoSuchTableName returns the name of the missing table in msg, a SQLite
// "no such table" error message. The ok return reports whether msg is such a
// message. The name is the text after "no such table: " to the end of that
// line.
//
// If that text is qualified, as in "main.gone", name is empty. SQLite reports
// a qualified name for a table that a view refers to, and a qualified name
// could be a table of the same name in another schema, so it doesn't say that
// the queried table itself is missing. A table name that contains a period
// also gets an empty name. See the Name field of driver.NotExistError.
func NoSuchTableName(msg string) (name string, ok bool) {
	_, after, found := strings.Cut(msg, noSuchTable)
	if !found {
		return "", false
	}
	name, _, _ = strings.Cut(after, "\n")
	name = strings.TrimSpace(name)
	if strings.Contains(name, ".") {
		return "", true
	}
	return name, true
}
