package opentrace

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStepOf(t *testing.T) {
	for addr, want := range map[string]string{
		"run-actions-1-azure-eastus.actions.githubusercontent.com:443": StepGitHubToken,
		"sts.googleapis.com:443":            StepTokenExchange,
		"sts.mtls.googleapis.com:443":       StepTokenExchange,
		"iamcredentials.googleapis.com:443": StepServiceAccount,
		"oauth2.googleapis.com:443":         StepLogin,
		"accounts.google.com:443":           StepLogin,
		"169.254.169.254:80":                StepMetadataServer,
		"metadata.google.internal:80":       StepMetadataServer,
		"bigquery.googleapis.com:443":       StepBigQuery,
		"example.com:443":                   StepOther,
		"example.com":                       StepOther,
		"":                                  StepOther,
	} {
		require.Equal(t, want, StepOf(addr), addr)
	}
}

func TestSummary(t *testing.T) {
	now := time.Now()
	at := func(ms int) time.Time { return now.Add(time.Duration(ms) * time.Millisecond) }
	tr := &Trace{start: at(-10_000), steps: []*step{
		{name: StepTokenExchange, phases: []phase{
			{name: phaseConn, start: at(-10_000)},
			{name: phaseTLS, start: at(-10_000)},
			{name: phaseReply, start: at(-9_980)},
		}},
		{name: StepBigQuery, phases: []phase{{name: phaseConn, start: at(-9_905)}, {name: phaseConnect, start: at(-9_905)}}},
	}}

	sum := tr.Summary(fmt.Errorf("x: %w", context.DeadlineExceeded))
	require.Equal(t, ResultTimeout, sum.Result)
	require.Len(t, sum.Steps, 2)
	require.Equal(t, 95*time.Millisecond, sum.Steps[0].Time)
	require.GreaterOrEqual(t, sum.Steps[1].Time, 9_905*time.Millisecond)

	require.Equal(t, ResultOK, tr.Summary(nil).Result)
	require.Equal(t, ResultFailed, tr.Summary(errors.New("x")).Result)
	require.Equal(t, ResultFailed, tr.Summary(context.Canceled).Result)

	_, empty := New(t.Context(), StepOf)
	require.Contains(t, empty.Summary(nil).String(), "ms: no requests")
}

func TestTrace_Phases(t *testing.T) {
	_, tr := New(t.Context(), StepOf)
	tr.enter(phaseTLS) // No step yet.
	tr.begin("sts.googleapis.com:443")
	tr.enter(phaseConnect)
	tr.enter(phaseTLS)
	tr.enter(phaseConnect) // A second address.
	tr.enter(phaseSend)
	var names []string
	for _, p := range tr.Summary(nil).Steps[0].Phases {
		names = append(names, p.Name)
	}
	require.Equal(t, []string{phaseConn, phaseConnect, phaseTLS, phaseSend}, names)
}

func TestParse(t *testing.T) {
	const text = "timeout after 10000ms: token-exchange 95ms (tls 20ms, reply 75ms); bigquery 9905ms (connect 9905ms)"
	sum, ok := Parse(`10:00:00 DBG s3cret open_steps="` + text + `" user=s3cret`)
	require.True(t, ok)
	require.Equal(t, text, sum.String())
	require.Equal(t, 10*time.Second, sum.Total)

	sum, ok = Parse("failed after 0ms: no requests")
	require.True(t, ok)
	require.Equal(t, "failed after 0ms: no requests", sum.String())

	for _, line := range []string{
		"",
		"timeout after 1ms: s3cret 1ms (tls 1ms)",
		"timeout after 1ms: bigquery 1ms (s3cret 1ms)",
		"timeout after 1ms: bigquery 1ms ()",
		"s3cret after 1ms: no requests",
	} {
		_, ok = Parse(line)
		require.False(t, ok, line)
	}

	// Anything after the part that String writes is dropped.
	sum, ok = Parse("ok after 1ms: bigquery 1ms (tls 1ms); s3cret 1ms (tls 1ms)")
	require.True(t, ok)
	require.Equal(t, "ok after 1ms: bigquery 1ms (tls 1ms)", sum.String())
}
