package bigquery

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/drivers/bigquery/internal/opentrace"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/devlog"
)

// loginSteps are the requests that an open makes in CI, in order.
var loginSteps = []string{
	opentrace.StepGitHubToken, opentrace.StepTokenExchange, opentrace.StepServiceAccount, opentrace.StepBigQuery,
}

// loginChain is a fake of every server that an open needs in CI: GitHub's, two
// of Google's login servers, and BigQuery.
type loginChain struct {
	// cfg has the credentials file.
	cfg config

	// urls has the URL of each step's server.
	urls map[string]string

	// hits counts the requests for each step.
	hits map[string]int

	// stall is the step whose requests get no response, if any.
	stall string

	// stalled is closed when stall's first request arrives.
	stalled chan struct{}

	// lis is the listener of the server whose handshakes stall. See newLoginChainTLS.
	lis *stallListener

	mu sync.Mutex
}

// newLoginChain starts the servers. Requests for step stall get no response.
func newLoginChain(t *testing.T, stall string) *loginChain {
	t.Helper()
	return startLoginChain(t, stall, func(_ *loginChain, _ string, srv *httptest.Server) {
		srv.Start()
		t.Cleanup(srv.Close)
	})
}

// newLoginChainTLS starts the servers with TLS. For the server of step stall, the TLS
// handshakes of the first n connections get no response. See trustTestServers.
func newLoginChainTLS(t *testing.T, stall string, n int) *loginChain {
	t.Helper()
	return startLoginChain(t, "", func(lc *loginChain, step string, srv *httptest.Server) {
		if step == stall {
			lc.lis = startStallTLS(t, srv, n)
			return
		}
		startStallTLS(t, srv, 0)
	})
}

// startLoginChain starts the servers by calling start for each. Requests for step stall get
// no response.
func startLoginChain(t *testing.T, stall string, start func(lc *loginChain, step string, srv *httptest.Server),
) *loginChain {
	t.Helper()
	lc := &loginChain{stall: stall, stalled: make(chan struct{}), urls: map[string]string{}, hits: map[string]int{}}
	bodies := map[string]string{
		opentrace.StepGitHubToken:   `{"value": "` + subjectToken + `"}`,
		opentrace.StepTokenExchange: `{"access_token": "sts-t0ken", "token_type": "Bearer", "expires_in": 3600}`,
		opentrace.StepServiceAccount: `{"accessToken": "sa-t0ken", "expireTime": "` +
			time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`,
		opentrace.StepBigQuery: `{"location": "US"}`,
	}
	for _, step := range loginSteps {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The server detects that the client went away only once the body is read.
			_, _ = io.Copy(io.Discard, r.Body)
			if lc.hit(step) {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(bodies[step]))
		}))
		start(lc, step, srv)
		lc.urls[step] = srv.URL
	}

	lc.cfg = testConfig()
	lc.cfg.CredentialsFile = writeExternalAccount(t, lc.urls[opentrace.StepTokenExchange],
		lc.urls[opentrace.StepServiceAccount]+"/v1/projects/-/serviceAccounts/sa@example.com:generateAccessToken",
		map[string]any{
			"url":    lc.urls[opentrace.StepGitHubToken],
			"format": map[string]any{"type": "json", "subject_token_field_name": "value"},
		})
	return lc
}

// hit counts a request for step. It returns true if the request must stall.
func (lc *loginChain) hit(step string) bool {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.hits[step]++
	if step != lc.stall {
		return false
	}
	if lc.hits[step] == 1 {
		close(lc.stalled)
	}
	return true
}

// connector returns a connector that uses the servers.
func (lc *loginChain) connector() *connector {
	c := newConnector(lc.cfg, option.WithEndpoint(lc.urls[opentrace.StepBigQuery]))
	c.stepOf = func(addr string) string {
		for step, u := range lc.urls {
			if parsed, err := url.Parse(u); err == nil && parsed.Host == addr {
				return step
			}
		}
		return opentrace.StepOther
	}
	return c
}

// deadlineCtx is a context whose deadline passes when expired is closed, so
// that a test needs no time limit that a busy computer could exceed.
type deadlineCtx struct {
	context.Context
	expired <-chan struct{}
}

func (c deadlineCtx) Done() <-chan struct{} { return c.expired }

func (c deadlineCtx) Err() error {
	select {
	case <-c.expired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// logCtx is logContext with debug logging, in the format of the test log that
// "bqfixture opens" reads.
func logCtx(t *testing.T) (context.Context, *logBuf) {
	t.Helper()
	buf := &logBuf{}
	return lg.NewContext(t.Context(), slog.New(devlog.NewHandler(buf, slog.LevelDebug))), buf
}

// openSummary returns the summary of the only open that's in log.
func openSummary(t *testing.T, log *logBuf) opentrace.Summary {
	t.Helper()
	sum, ok := opentrace.Parse(log.String())
	require.True(t, ok, log.String())
	return sum
}

// stepNames returns the names of the steps in sum.
func stepNames(sum opentrace.Summary) []string {
	var names []string
	for _, st := range sum.Steps {
		names = append(names, st.Name)
	}
	return names
}

func TestOpenSteps(t *testing.T) {
	lc := newLoginChain(t, "")
	ctx, log := logCtx(t)
	_, err := lc.connector().open(ctx)
	require.NoError(t, err)
	sum := openSummary(t, log)
	require.Equal(t, opentrace.ResultOK, sum.Result)
	require.Equal(t, loginSteps, stepNames(sum))
}

// TestOpenSteps_Stall verifies that the log names the request that stalled. The
// error is the same for all of them, so it can't tell them apart.
func TestOpenSteps_Stall(t *testing.T) {
	for i, step := range loginSteps {
		t.Run(step, func(t *testing.T) {
			lc := newLoginChain(t, step)
			ctx, log := logCtx(t)
			_, err := lc.connector().open(deadlineCtx{Context: ctx, expired: lc.stalled})
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Equal(t,
				"open @bq with credentials file {"+lc.cfg.CredentialsFile+"}: context deadline exceeded", err.Error())

			sum := openSummary(t, log)
			require.Equal(t, opentrace.ResultTimeout, sum.Result)
			require.Equal(t, loginSteps[:i+1], stepNames(sum))
			last := sum.Steps[i].Phases
			require.Contains(t, []string{"send", "reply"}, last[len(last)-1].Name)
			require.Equal(t, 1, lc.hits[step], "a stalled request isn't tried again")
			for _, secret := range []string{subjectToken, "t0ken", "sa@example.com", "127.0.0.1"} {
				require.NotContains(t, log.String(), secret)
			}
		})
	}
}

// TestOpenSteps_StallTLS is TestOpenSteps_Stall for a server that accepts the
// connection, but doesn't answer the TLS handshake.
func TestOpenSteps_StallTLS(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() })
	stalled := make(chan struct{})
	go func() {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Read(make([]byte, 1)) // The client has started the handshake.
		close(stalled)
		<-t.Context().Done()
	}()

	c := newConnector(testConfig(), option.WithEndpoint("https://"+lis.Addr().String()), option.WithoutAuthentication())
	c.stepOf = func(string) string { return opentrace.StepBigQuery }
	ctx, log := logCtx(t)
	_, err = c.open(deadlineCtx{Context: ctx, expired: stalled})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	sum := openSummary(t, log)
	require.Equal(t, []string{opentrace.StepBigQuery}, stepNames(sum))
	last := sum.Steps[0].Phases
	require.Equal(t, "tls", last[len(last)-1].Name)
}

// TestOpenSteps_HTTP2 verifies that a request over HTTP/2, as BigQuery uses, is
// one step.
func TestOpenSteps_HTTP2(t *testing.T) {
	f := newFakeBQ(t)
	f.useHTTP2()
	c := newConnector(testConfig(), f.clientOpts()...)
	c.stepOf = func(string) string { return opentrace.StepBigQuery }
	ctx, log := logCtx(t)
	_, err := c.open(ctx)
	require.NoError(t, err)
	sum := openSummary(t, log)
	require.Equal(t, []string{opentrace.StepBigQuery}, stepNames(sum))
	require.True(t, slices.ContainsFunc(sum.Steps[0].Phases, func(p opentrace.Phase) bool { return p.Name == "read" }))
}
