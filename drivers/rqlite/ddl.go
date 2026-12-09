package rqlite

import (
	"database/sql/driver"
	"strings"
	"unicode"
)

// isDDLStmt reports whether sql is a DDL statement: its first keyword, after
// any leading whitespace and SQL comments, is CREATE, DROP or ALTER.
//
// This exists because rqlite reports rows_affected as SQLite's changes()
// value, which DDL does not reset. The count the server returns for a DDL
// statement is therefore the row count of the most recent INSERT, UPDATE or
// DELETE on the server's connection, which may belong to another client
// (gh1592). The count is only used to decide what to report; the statement
// itself is unaffected.
//
// A first-keyword check is a heuristic, not a parse: a statement whose text
// is a comment followed by DDL is handled, but a statement that begins with
// something else and reaches DDL through a path this function cannot see
// (a CTE, say) is not. SQLite has no such DDL form, so the check is exact in
// practice for the statements sq's CLI passes through.
func isDDLStmt(sql string) bool {
	switch firstSQLKeyword(sql) {
	case "CREATE", "DROP", "ALTER":
		return true
	default:
		return false
	}
}

// firstSQLKeyword returns the first keyword after whitespace and SQL comments.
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

// ddlResult is a driver.Result that reports zero rows affected, and otherwise
// defers to the result the rqlite server returned. It is what sqStmt returns
// for a DDL statement; see isDDLStmt.
type ddlResult struct {
	driver.Result
}

// RowsAffected implements driver.Result. A DDL statement changes no rows, and
// the server's count for it is a leftover from an earlier write (gh1592), so
// it is reported as zero rather than passed through.
func (ddlResult) RowsAffected() (int64, error) {
	return 0, nil
}
