// Package dbprops converts database settings reported as strings.
package dbprops

import (
	"math"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// IsSecretURL reports whether a setting contains a URL that needs redaction.
// Drivers mask the entire setting, including the path and query.
func IsSecretURL(value string) bool {
	return strings.Contains(value, "://") && location.ParseLiteral(drivertype.None, value).Display() != value
}

// Integer returns the value as an int64, a uint64, or the original string.
func Integer(value string) any {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return n
	}
	if n, err := strconv.ParseUint(value, 10, 64); err == nil {
		return n
	}
	return value
}

// Float returns the value as a finite float64 or the original string.
func Float(value string) any {
	if n, err := strconv.ParseFloat(value, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
		return n
	}
	return value
}
