package cassandra

import (
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// rowsAffectedUnknown is the affected count of every statement.
const rowsAffectedUnknown = dialect.RowsAffectedUnsupported

// execModeFor is the driver's dialect.Dialect.ExecModeFor. A write with a
// condition, such as INSERT ... IF NOT EXISTS, returns a row that says whether
// it was applied, so it's a query.
func execModeFor(cql string) (dialect.ExecMode, error) {
	words := keywords(cql)
	if len(words) == 0 {
		return "", errz.New("CQL string is empty, or contains only comments")
	}
	switch words[0] {
	case "SELECT", "LIST", "DESCRIBE", "DESC":
		return dialect.ExecModeQuery, nil
	case "INSERT", "UPDATE", "DELETE", "BEGIN":
		for _, word := range words {
			if word == "IF" {
				return dialect.ExecModeQuery, nil
			}
		}
	}
	return dialect.ExecModeExec, nil
}

// isRead returns true if cql is a SELECT, which can be sent again if it fails.
func isRead(cql string) bool {
	words := keywords(cql)
	return len(words) > 0 && words[0] == "SELECT"
}

// countsTable returns true if cql is a SELECT that counts rows, and may have to
// read a whole table to do so: it has no WHERE, or it says ALLOW FILTERING.
func countsTable(cql string) bool {
	words := keywords(cql)
	return isRead(cql) && slices.Contains(words, "COUNT") &&
		(!slices.Contains(words, "WHERE") || slices.Contains(words, "FILTERING"))
}

// keywords returns the unquoted words of cql, in upper case. It skips comments,
// strings and quoted names.
func keywords(cql string) []string {
	var words []string
	// skip returns the text after the first end in s, or "".
	skip := func(s, end string) string {
		_, rest, _ := strings.Cut(s, end)
		return rest
	}
	for cql != "" {
		switch {
		case strings.HasPrefix(cql, "--"), strings.HasPrefix(cql, "//"):
			cql = skip(cql, "\n")
		case strings.HasPrefix(cql, "/*"):
			cql = skip(cql[2:], "*/")
		case strings.HasPrefix(cql, "$$"):
			cql = skip(cql[2:], "$$")
		case cql[0] == '\'', cql[0] == '"':
			// A doubled quote reads as two strings, which is as good.
			cql = skip(cql[1:], cql[:1])
		case isWordByte(cql[0]):
			n := 1
			for n < len(cql) && isWordByte(cql[n]) {
				n++
			}
			words = append(words, strings.ToUpper(cql[:n]))
			cql = cql[n:]
		default:
			cql = cql[1:]
		}
	}
	return words
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
