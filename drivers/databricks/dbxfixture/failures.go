package dbxfixture

import (
	"io"
	"regexp"
	"strings"

	"github.com/neilotoole/sq/testh/cilog"
)

// WriteFailures reads "go test -json" output from r, and writes to w the
// name, elapsed time and error text of each failed or unfinished test. See
// [cilog.WriteFailures].
//
// Names and error text are redacted for a public CI log: the access token,
// host and warehouse ID of cfg are replaced, as is the workspace ID if cfg's
// HTTP path has one. If cfg is nil, its values aren't known, and no error text
// is written.
func WriteFailures(w io.Writer, r io.Reader, cfg *Config) error {
	if cfg == nil {
		return cilog.WriteFailures(w, r, nil)
	}
	return cilog.WriteFailures(w, r, newRedactor(cfg))
}

// RedactForLog returns err's message, redacted for a public CI log in the same
// way as the error text in [WriteFailures], using the location in envar
// SQ_TEST_SRC__SAKILA_DBX.
func RedactForLog(err error) string {
	s := err.Error()
	// If the envar is unset or invalid, no request was sent, so s can't have
	// the location's values.
	if cfg, _, _ := LoadConfig(); cfg != nil {
		s = newRedactor(cfg)(s)
	}
	return cilog.RedactAddrs(s)
}

// newRedactor returns a func that replaces the values of cfg that a public CI
// log mustn't show, as described at WriteFailures.
func newRedactor(cfg *Config) func(string) string {
	// The routing suffix, "?o=<workspace-id>", can follow the warehouse
	// ID, decoded or percent-encoded.
	res := []*regexp.Regexp{
		regexp.MustCompile(`(?i)` + regexp.QuoteMeta(cfg.WarehouseID) + `(?:(?:\?|%3f)o(?:=|%3d)[0-9]+)?`),
		regexp.MustCompile(`(?i)` + regexp.QuoteMeta(cfg.Host)),
	}
	if _, workspaceID, _ := strings.Cut(cfg.HTTPPath, "?o="); workspaceID != "" {
		res = append(res, regexp.MustCompile(regexp.QuoteMeta(workspaceID)))
	}

	return func(s string) string {
		s = cfg.Redact(s)
		for _, re := range res {
			s = re.ReplaceAllLiteralString(s, redactedToken)
		}
		return s
	}
}
