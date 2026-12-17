package dbxfixture

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// maxFailureText caps how many bytes of one test's error text WriteFailures
// writes.
const maxFailureText = 8 << 10

// anyURLRe matches a URL, up to whitespace, a quote or an angle bracket.
var anyURLRe = regexp.MustCompile("[A-Za-z][A-Za-z0-9+.-]*://[^\\s\"'`<>]+")

// testEvent is the part of a "go test -json" event that WriteFailures uses.
// See "go doc test2json".
type testEvent struct {
	Action     string
	Package    string
	Test       string
	Output     string
	OutputType string
	Elapsed    float64
}

// WriteFailures reads "go test -json" output from r, and writes to w the
// name, elapsed time and error text of each failed test. The error text is
// what the test passed to Error or Fatal, which includes testify's
// assertion messages. Other output, such as log lines and panics, is never
// written.
//
// The error text is redacted for a public CI log: the access token, host and
// warehouse ID of cfg are replaced, as is every URL, since a Cloud Fetch URL
// is presigned. If cfg is nil, there's nothing to redact by, and only names
// and times are written.
func WriteFailures(w io.Writer, r io.Reader, cfg *Config) error {
	type key struct{ pkg, test string }
	texts := map[key]*strings.Builder{}

	br := bufio.NewReader(r)
	for eof := false; !eof; {
		// The last line may have no newline: ReadBytes returns it with EOF.
		line, err := br.ReadBytes('\n')
		if eof = errors.Is(err, io.EOF); err != nil && !eof {
			return errz.Wrap(err, "read test output")
		}

		// Build output is interleaved as non-JSON lines: skip them.
		var ev testEvent
		if json.Unmarshal(line, &ev) == nil && ev.Test != "" {
			k := key{pkg: ev.Package, test: ev.Test}
			switch ev.Action {
			case "output":
				if cfg != nil && (ev.OutputType == "error" || ev.OutputType == "error-continue") {
					if texts[k] == nil {
						texts[k] = &strings.Builder{}
					}
					texts[k].WriteString(ev.Output)
				}
			case "fail":
				var text string
				if sb := texts[k]; sb != nil {
					// Redact the joined text: go test can split a long line,
					// and so a secret, between two events.
					text = failureText(cfg, sb.String())
				}
				if _, err = fmt.Fprintf(w, "FAIL %s %s (%.2fs)\n%s", ev.Package, ev.Test, ev.Elapsed, text); err != nil {
					return errz.Err(err)
				}
				delete(texts, k)
			case "pass", "skip":
				delete(texts, k)
			default:
			}
		}
	}
	return nil
}

// failureText returns s redacted and capped at maxFailureText bytes. Each
// line has a prefix, so that none can be read as a GitHub Actions workflow
// command, which begins with "::".
func failureText(cfg *Config, s string) string {
	s = cfg.Redact(s)
	s = anyURLRe.ReplaceAllString(s, "[url]")
	for _, secret := range []string{cfg.Host, cfg.WarehouseID} {
		if secret != "" {
			s = regexp.MustCompile("(?i)"+regexp.QuoteMeta(secret)).ReplaceAllLiteralString(s, redactedToken)
		}
	}

	if len(s) > maxFailureText {
		s = strings.ToValidUTF8(s[:maxFailureText], "") + "\n[truncated]"
	}

	var sb strings.Builder
	// A bare carriage return could also start a new line in a log viewer.
	s = strings.ReplaceAll(s, "\r", "\n")
	for line := range strings.Lines(strings.TrimRight(s, "\n")) {
		sb.WriteString("  | ")
		sb.WriteString(strings.TrimRight(line, " \t\n"))
		sb.WriteByte('\n')
	}
	return sb.String()
}
