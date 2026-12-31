// Package opentrace records how long each step of opening a BigQuery source
// takes. Opening one can make several requests in a row, most of them to sign
// in. If one of them stalls, Google's client reports only that the time limit
// passed, and not which request it was.
//
// A trace has only the names and times of steps, so it's safe to print in a
// public log. It never has a URL, a host, an account or a token.
package opentrace

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The steps of opening a source. Each is a request, or one try of it: if the driver gives up
// on a stalled TLS handshake, the next try is another step.
const (
	// StepGitHubToken gets the job's ID token from GitHub, in a workflow.
	StepGitHubToken = "github-token"
	// StepTokenExchange exchanges another provider's token for Google's.
	StepTokenExchange = "token-exchange"
	// StepServiceAccount gets a token to act as a service account.
	StepServiceAccount = "service-account"
	// StepLogin gets a token for a user's login, or a service account's key.
	StepLogin = "login"
	// StepMetadataServer is a request to the metadata server of a Google VM.
	StepMetadataServer = "metadata-server"
	// StepBigQuery is the request to BigQuery itself.
	StepBigQuery = "bigquery"
	// StepOther is a request to any other host.
	StepOther = "other"
)

// phases are the parts of a step, in order. A step can skip some of them: one
// that reuses a connection has no dns, connect or tls.
var phases = []string{
	phaseConn, phaseDNS, phaseConnect, phaseTLS, phaseSend, phaseReply, phaseRead,
}

const (
	phaseConn    = "conn"    // Before the other phases of getting a connection.
	phaseDNS     = "dns"     // Looking up the host.
	phaseConnect = "connect" // Making the TCP connection.
	phaseTLS     = "tls"     // The TLS handshake, and any wait after it.
	phaseSend    = "send"    // Sending the request.
	phaseReply   = "reply"   // Waiting for the first byte of the response.
	phaseRead    = "read"    // From that byte until the next step, including any pause before a retry.
)

// StepOf returns the name of the step that makes a request to addr, which is a
// host and port.
func StepOf(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	switch first, _, _ := strings.Cut(host, "."); {
	case strings.HasSuffix(host, ".actions.githubusercontent.com"):
		return StepGitHubToken
	case host == "169.254.169.254", first == "metadata":
		return StepMetadataServer
	case first == "sts":
		return StepTokenExchange
	case first == "iamcredentials":
		return StepServiceAccount
	case first == "oauth2", first == "accounts":
		return StepLogin
	case first == "bigquery":
		return StepBigQuery
	default:
		return StepOther
	}
}

// Trace records the requests made with the context that New returns. It's safe
// for concurrent use, but it expects the requests to be made one at a time.
type Trace struct {
	start  time.Time
	stepOf func(addr string) string
	steps  []*step
	mu     sync.Mutex
}

// step is a request, or one try of it.
type step struct {
	name   string
	phases []phase
}

// phase is a part of a step. It lasts until the next one starts.
type phase struct {
	start time.Time
	name  string
}

// New returns a trace, and a context that makes it record requests. The stepOf
// func names a request's step, given its host and port. It's usually StepOf.
func New(ctx context.Context, stepOf func(addr string) string) (context.Context, *Trace) {
	t := &Trace{start: time.Now(), stepOf: stepOf}
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn:              t.begin,
		DNSStart:             func(httptrace.DNSStartInfo) { t.enter(phaseDNS) },
		ConnectStart:         func(string, string) { t.enter(phaseConnect) },
		TLSHandshakeStart:    func() { t.enter(phaseTLS) },
		GotConn:              func(httptrace.GotConnInfo) { t.enter(phaseSend) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { t.enter(phaseReply) },
		GotFirstResponseByte: func() { t.enter(phaseRead) },
	}), t
}

// begin starts a step.
func (t *Trace) begin(addr string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.steps = append(t.steps, &step{
		name: t.stepOf(addr), phases: []phase{{name: phaseConn, start: time.Now()}},
	})
}

// enter starts a phase of the current step. It does nothing if the step is
// already past that phase, as it can be if it tries two addresses of a host.
func (t *Trace) enter(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.steps) == 0 {
		return
	}
	s := t.steps[len(t.steps)-1]
	if slices.Index(phases, name) > slices.Index(phases, s.phases[len(s.phases)-1].name) {
		s.phases = append(s.phases, phase{name: name, start: time.Now()})
	}
}

// Summary returns the steps so far. The err is that of the open, or nil if it
// succeeded.
func (t *Trace) Summary(err error) Summary {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	sum := Summary{Result: ResultOK, Total: now.Sub(t.start)}
	switch {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded):
		sum.Result = ResultTimeout
	default:
		sum.Result = ResultFailed
	}
	for i, s := range t.steps {
		end := now
		if i+1 < len(t.steps) {
			end = t.steps[i+1].phases[0].start
		}
		got := Step{Name: s.name, Time: end.Sub(s.phases[0].start)}
		for j, p := range s.phases {
			phaseEnd := end
			if j+1 < len(s.phases) {
				phaseEnd = s.phases[j+1].start
			}
			got.Phases = append(got.Phases, Phase{Name: p.name, Time: phaseEnd.Sub(p.start)})
		}
		sum.Steps = append(sum.Steps, got)
	}
	return sum
}

// The results of an open.
const (
	ResultOK      = "ok"
	ResultTimeout = "timeout"
	ResultFailed  = "failed"
)

// Summary says what an open did. If it timed out, the last phase of the last
// step is the one that was unfinished.
type Summary struct {
	Result string
	Steps  []Step
	Total  time.Duration
}

// Step is a request, or one try of it.
type Step struct {
	Name   string
	Phases []Phase
	Time   time.Duration
}

// Phase is a part of a request.
type Phase struct {
	Name string
	Time time.Duration
}

// String returns s in the form that Parse accepts, such as
// "timeout after 10000ms: token-exchange 95ms (tls 20ms, reply 75ms); bigquery 9905ms (connect 9905ms)".
// Phases that took under a millisecond are left out, except for a step's last.
func (s Summary) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s after %dms: ", s.Result, s.Total.Milliseconds())
	if len(s.Steps) == 0 {
		sb.WriteString(noRequests)
	}
	for i, st := range s.Steps {
		if i > 0 {
			sb.WriteString("; ")
		}
		fmt.Fprintf(&sb, "%s %dms (", st.Name, st.Time.Milliseconds())
		sep := ""
		for j, p := range st.Phases {
			if p.Time >= time.Millisecond || j == len(st.Phases)-1 {
				fmt.Fprintf(&sb, "%s%s %dms", sep, p.Name, p.Time.Milliseconds())
				sep = ", "
			}
		}
		sb.WriteByte(')')
	}
	return sb.String()
}

const noRequests = "no requests"

var (
	stepNames = []string{
		StepGitHubToken, StepTokenExchange, StepServiceAccount, StepLogin, StepMetadataServer, StepBigQuery, StepOther,
	}

	phasePat = `(?:` + strings.Join(phases, "|") + `) \d{1,9}ms`
	stepPat  = `(?:` + strings.Join(stepNames, "|") + `) \d{1,9}ms \(` + phasePat + `(?:, ` + phasePat + `)*\)`

	summaryRe = regexp.MustCompile(`\b(` + ResultOK + `|` + ResultTimeout + `|` + ResultFailed + `) after (\d{1,9})ms: (` +
		noRequests + `|` + stepPat + `(?:; ` + stepPat + `)*)`)
	stepRe  = regexp.MustCompile(`([a-z-]+) (\d+)ms \(([^)]*)\)`)
	phaseRe = regexp.MustCompile(`([a-z]+) (\d+)ms`)
)

// Parse returns the first summary in line, such as a line of a log. It accepts
// only what String writes, with known names, so the summary has nothing else
// from the line.
func Parse(line string) (sum Summary, ok bool) {
	m := summaryRe.FindStringSubmatch(line)
	if m == nil {
		return Summary{}, false
	}
	sum = Summary{Result: m[1], Total: millis(m[2])}
	for _, sm := range stepRe.FindAllStringSubmatch(m[3], -1) {
		st := Step{Name: sm[1], Time: millis(sm[2])}
		for _, pm := range phaseRe.FindAllStringSubmatch(sm[3], -1) {
			st.Phases = append(st.Phases, Phase{Name: pm[1], Time: millis(pm[2])})
		}
		sum.Steps = append(sum.Steps, st)
	}
	return sum, true
}

// millis returns the duration of s, which is a number of milliseconds.
func millis(s string) time.Duration {
	n, _ := strconv.Atoi(s) // The caller's regexp allows only digits.
	return time.Duration(n) * time.Millisecond
}
