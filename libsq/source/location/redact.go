package location

import (
	"regexp"
	"strings"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

var secretAssignment = regexp.MustCompile(`(?i)(?:^|[;&\s])` +
	`(?:password|passwd|pwd|token|secret|secret_access_key|access_key|` +
	`api_key|apikey|auth|credentials?)\s*=`)

// RedactQuery returns text with any location-like secrets masked, for use
// when echoing an input that was typed as a query but may be a location.
func RedactQuery(text string) string {
	s := strings.TrimSpace(text)
	if s == "" || !looksLikeLocation(s) {
		return text
	}
	typ := drivertype.Type("unknown")
	if IsSQL(s) {
		typ = drivertype.None
	}
	if shown := Parse(typ, s).String(); shown != s {
		return shown
	}
	return text
}

func looksLikeLocation(s string) bool {
	if strings.Contains(s, "://") {
		return true
	}
	if secretAssignment.MatchString(s) {
		return true
	}
	if strings.ContainsAny(s, "@?") {
		return true
	}
	if !strings.ContainsAny(s, " \t\r\n") {
		return strings.ContainsAny(s, ":=;,")
	}
	return false
}
