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

// mayWrite returns true if cql isn't known to only read.
func mayWrite(cql string) bool {
	words := keywords(cql)
	return len(words) > 0 && !slices.Contains([]string{"SELECT", "LIST", "DESCRIBE", "DESC", "USE"}, words[0])
}

// aggregatesTable returns true if cql is a SELECT that calls one of CQL's
// aggregate functions, and may have to read a whole table to do so: it has no
// WHERE, or it says ALLOW FILTERING. That excludes one with GROUP BY, which
// returns its groups in pages.
func aggregatesTable(cql string) bool {
	words := keywords(cql)
	if !isRead(cql) || hasGroupBy(words) ||
		(slices.Contains(words, "WHERE") && !slices.Contains(words, "FILTERING")) {
		return false
	}
	for i, word := range words[1:] {
		// A column can have the name of a function.
		if word == "(" && slices.Contains([]string{"COUNT", "MIN", "MAX", "SUM", "AVG"}, words[i]) {
			return true
		}
	}
	return false
}

// hasGroupBy returns true if words, from keywords, has a GROUP BY. GROUP alone
// can be the name of a table or a column.
func hasGroupBy(words []string) bool {
	for i, word := range words {
		if word == "BY" && i > 0 && words[i-1] == "GROUP" {
			return true
		}
	}
	return false
}

// keywords returns the unquoted words of cql, in upper case, each followed by
// "(" if that comes next in cql. It skips comments, strings and quoted names.
func keywords(cql string) []string {
	var words []string
	var afterWord bool // Only spaces and comments since the last word.
	// skip returns the text after the first end in s, or "".
	skip := func(s, end string) string {
		_, rest, _ := strings.Cut(s, end)
		return rest
	}
	for cql != "" {
		switch {
		case strings.HasPrefix(cql, "--"), strings.HasPrefix(cql, "//"):
			// A carriage return ends a comment too.
			n := strings.IndexAny(cql, "\r\n")
			if n < 0 {
				return words
			}
			cql = cql[n:]
		case strings.HasPrefix(cql, "/*"):
			cql = skip(cql[2:], "*/")
		case strings.HasPrefix(cql, "$$"):
			cql = skip(cql[2:], "$$")
		case cql[0] == '\'', cql[0] == '"':
			// A doubled quote reads as two strings, which is as good.
			afterWord = false
			cql = skip(cql[1:], cql[:1])
		case isWordByte(cql[0]):
			n := 1
			for n < len(cql) && isWordByte(cql[n]) {
				n++
			}
			words = append(words, strings.ToUpper(cql[:n]))
			cql = cql[n:]
			afterWord = true
		default:
			if afterWord && cql[0] == '(' {
				words = append(words, "(")
			}
			afterWord = afterWord && strings.IndexByte(" \t\r\n", cql[0]) >= 0
			cql = cql[1:]
		}
	}
	return words
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
