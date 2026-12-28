package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func TestOpens(t *testing.T) {
	const (
		slow  = "ok after 4000ms: token-exchange 3900ms (reply 3900ms); bigquery 100ms (reply 100ms)"
		stall = "timeout after 10001ms: token-exchange 10001ms (connect 10001ms)"
	)
	var in bytes.Buffer
	in.WriteString("not JSON\n")
	enc := json.NewEncoder(&in)
	for _, ev := range []map[string]string{
		{
			"Time": "2026-12-28T10:00:01.5+01:00", "Action": "output", "Package": "p/a", "Test": "T",
			"Output": `s3cret open_steps="ok after 300ms: token-exchange 100ms (reply 100ms); ` +
				`bigquery 200ms (tls 50ms, reply 150ms)" s3cret` + "\n",
		},
		{
			"Time": "2026-12-28T11:00:02+01:00", "Action": "output", "Package": "p/a", "Test": "T",
			"Output": `open_steps="` + slow + `" s3cret` + "\n",
		},
		{
			"Time": "2026-12-28T10:00:03.25Z", "Action": "output", "Package": "p/b", "Test": "T/s3cret",
			"Output": `s3cret open_steps="` + stall + `"` + "\n",
		},
		{
			"Time": "2026-12-28T10:00:04Z", "Action": "output", "Package": "::s3cret",
			"Output": "failed after 1ms: no requests",
		},
		{"Action": "output", "Package": "p/b", "Output": "timeout after 1ms: s3cret 1ms (reply 1ms)"},
		{"Action": "run", "Package": "p/b", "Output": "timeout after 1ms: no requests"},
	} {
		require.NoError(t, enc.Encode(ev))
	}
	file := filepath.Join(tu.TempDir(t), "test.json")
	require.NoError(t, os.WriteFile(file, in.Bytes(), 0o600))
	code, stdout, stderr := runCmd(t, newFixture, "opens", file)
	require.Equal(t, 0, code)
	require.Empty(t, stderr)
	require.Equal(t, `OPEN 10:00:02.000 p/a `+slow+`
OPEN 10:00:03.250 p/b `+stall+`
OPEN 10:00:04.000 ? failed after 1ms: no requests
4 opens, of which 3 failed or took over 3s
  bigquery         n=2 median=200ms p99=200ms max=200ms
  token-exchange   n=2 median=3900ms p99=3900ms max=3900ms
  total            n=2 median=4000ms p99=4000ms max=4000ms
`, stdout)

	code, _, stderr = runCmd(t, newFixture, "opens", file+"x")
	require.Equal(t, 1, code)
	require.Contains(t, stderr, "test.jsonx")
}
