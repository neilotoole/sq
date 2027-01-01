package oracle

import (
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.QueryWriteDetector = (*driveri)(nil)

// QueryMayWrite implements driver.QueryWriteDetector. It doesn't yet say anything about a
// PL/SQL block that's canceled before it returns its first result, although the block can
// have a COMMIT.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	return started && mayWrite(query)
}

// mayWrite returns true if query isn't known to only read. It doesn't know what a function
// does. The first word is enough: Oracle has WITH only in front of a query, and runs one
// statement at a time.
func mayWrite(query string) bool {
	// If there's an error, it's for what follows the tokens.
	toks, err := sqlsplit.Tokens(query, sqlsplit.Oracle())
	if len(toks) == 0 {
		return err != nil
	}
	return !slices.Contains([]string{"SELECT", "WITH", "("}, strings.ToUpper(toks[0]))
}
