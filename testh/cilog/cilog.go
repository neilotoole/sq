// Package cilog writes test results to a public CI log, without the secrets
// that test output can contain.
package cilog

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

var (
	// anyURLRe matches a URL, up to whitespace, a double quote or an angle
	// bracket. A single quote is legal in a URL, so it doesn't end the match:
	// the rest of the URL could hold a signature.
	anyURLRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"<>]+`)

	// emailRe matches an email address. Its last part must be letters, so
	// that a module version, such as testify@v1.11.1, isn't a match.
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@(?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,}\b`)
)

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

// testState is what WriteFailures knows of a test that hasn't finished.
type testState struct {
	pkg, test string

	// text is the error text so far.
	text strings.Builder

	// paused is true while a parallel test waits for its turn to run.
	paused bool
}

// WriteFailures reads "go test -json" output from r, and writes to w the
// name, elapsed time and error text of each failed test. The error text is
// what the test passed to Error or Fatal, which includes testify's
// assertion messages. Other output, such as log lines and panics, is never
// written.
//
// When a test binary times out or exits early, go test reports no result for
// the tests that were running. WriteFailures writes each of those as
// UNFINISHED, with its error text, if any, but no elapsed time.
//
// Names and error text are passed through redact, which replaces the caller's
// secrets. In error text, every URL and email address is replaced too, since a
// URL can be signed. Names keep theirs: they come from the test source, and some
// tests differ only by the URL in their name. If redact is nil, no error text
// is written.
func WriteFailures(w io.Writer, r io.Reader, redact func(string) string) error {
	type key struct{ pkg, test string }
	states := map[key]*testState{}
	var order []*testState // In the order the tests started.
	withText := redact != nil
	clean := func(s string) string {
		if withText {
			s = redact(s)
		}
		// GitHub Actions accepts "##[" anywhere in a line as the start of a
		// workflow command.
		return strings.ReplaceAll(s, "##[", "## [")
	}

	br := bufio.NewReader(r)
	for eof := false; !eof; {
		// The last line may have no newline: ReadBytes returns it with EOF.
		line, err := br.ReadBytes('\n')
		if eof = errors.Is(err, io.EOF); err != nil && !eof {
			return errz.Wrap(err, "read test output")
		}

		// Skip package and build events, which name no test, and any line
		// that isn't JSON.
		var ev testEvent
		if json.Unmarshal(line, &ev) != nil || ev.Test == "" {
			continue
		}
		k := key{pkg: ev.Package, test: ev.Test}
		st := states[k]
		if st == nil {
			st = &testState{pkg: ev.Package, test: ev.Test}
			states[k] = st
			order = append(order, st)
		}

		switch ev.Action {
		case "output":
			if withText && (ev.OutputType == "error" || ev.OutputType == "error-continue") {
				st.text.WriteString(ev.Output)
			}
		case "pause":
			st.paused = true
		case "cont":
			st.paused = false
		case "fail":
			if _, err = fmt.Fprintf(w, "FAIL %s (%.2fs)\n%s",
				clean(ev.Package+" "+ev.Test), ev.Elapsed, failureText(clean, st.text.String())); err != nil {
				return errz.Err(err)
			}
			delete(states, k)
		case "pass", "skip", "bench":
			delete(states, k)
		default:
		}
	}

	for _, st := range order {
		if states[key{pkg: st.pkg, test: st.test}] != st || (st.paused && st.text.Len() == 0) {
			continue
		}
		if _, err := fmt.Fprintf(w, "UNFINISHED %s\n%s",
			clean(st.pkg+" "+st.test), failureText(clean, st.text.String())); err != nil {
			return errz.Err(err)
		}
	}
	return nil
}

// RedactAddrs replaces every URL and email address in s.
func RedactAddrs(s string) string {
	s = anyURLRe.ReplaceAllString(s, "[url]")
	return emailRe.ReplaceAllString(s, "[email]")
}

// failureText returns a test's error text s, cleaned with clean, with URLs and
// email addresses replaced too, and capped at maxFailureText bytes. The
// caller passes the whole text, since go test can split a long line, and so a
// secret, between two events. Each line gets a prefix, so that none begins
// with "::", which starts a GitHub Actions workflow command.
func failureText(clean func(string) string, s string) string {
	s = clean(RedactAddrs(s))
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
