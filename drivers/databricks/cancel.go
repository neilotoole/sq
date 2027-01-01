package databricks

import (
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.QueryWriteDetector = (*driveri)(nil)

// QueryMayWrite implements driver.QueryWriteDetector. It doesn't say anything about a
// statement that's canceled before it returns its first row.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	return started && mayWrite(query)
}

// readVerbs are the verbs of the statements that only read, or that only change the
// session. For SET, see mayWrite.
var readVerbs = []string{"SELECT", "VALUES", "TABLE", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "LIST", "USE"}

// mayWrite returns true if stmt isn't known to only read. It doesn't know what a function
// does. Databricks runs one statement at a time.
func mayWrite(stmt string) bool {
	sc := &scanner{s: stmt}
	tok := sc.next()
	if tok.kind == tokEOF || tok.kind == tokOpen {
		return false // It's empty, or a query in parentheses.
	}
	switch verb := strings.ToUpper(tok.text); verb {
	case "WITH":
		rest, ok := sc.skipCTEs()
		return !ok || mayWrite(rest)
	case "FROM":
		// As in "FROM t INSERT INTO u SELECT a", or INSERT WITH SCHEMA EVOLUTION.
		for prev := tok; tok.kind != tokEOF; prev, tok = tok, sc.next() {
			if strings.EqualFold(prev.text, "INSERT") && tok.kind == tokWord &&
				slices.Contains([]string{"INTO", "OVERWRITE", "WITH"}, strings.ToUpper(tok.text)) {
				return true
			}
		}
		return false
	case "SET":
		// "SET TAG ON TABLE t a = b" saves something. The others change the session.
		return strings.EqualFold(sc.next().text, "TAG") && strings.EqualFold(sc.next().text, "ON")
	default:
		return !slices.Contains(readVerbs, verb)
	}
}
