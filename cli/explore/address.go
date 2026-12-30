package explore

import (
	"regexp"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
)

// SLQ NAME accepts numeric and digit-prefixed names after a dot.
var (
	bareTable   = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
	quotedTable = regexp.MustCompile(`^"(?:[^"\\]|\\.)+"$`)
)

// Address returns an SLQ selector, quoting unusual table names.
func Address(handle, table string) string {
	if table == "" {
		return handle
	}
	if !bareTable.MatchString(table) {
		table = stringz.EncodeStringLiteral(table)
	}
	return handle + "." + table
}

// ParseAddress accepts a source handle or a single table selector. An
// omitted handle refers to the active source.
func ParseAddress(input string) (handle, table string, err error) {
	if handle, table, err = parseAddress(input); err == nil {
		return handle, table, nil
	}
	// Look at all of input, because a password can have a period in it.
	if shown := source.RedactArg(input); shown != input {
		err = errz.Errorf("invalid table selector: %q: must be a name, not a location", shown)
	}
	return "", "", err
}

func parseAddress(input string) (handle, table string, err error) {
	handle, table, hasTable := strings.Cut(strings.TrimSpace(input), ".")
	if handle != "" || !hasTable {
		if err = source.ValidHandle(handle); err != nil {
			return "", "", err
		}
	}
	if !hasTable || bareTable.MatchString(table) {
		return handle, table, nil
	}
	if !quotedTable.MatchString(table) {
		return "", "", errz.Errorf("invalid table selector: %q", table)
	}
	table, err = stringz.DecodeStringLiteralBody(table[1 : len(table)-1])
	return handle, table, err
}
