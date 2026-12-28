package cilog

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// noSecrets is a redact func for text that has no secrets.
func noSecrets(s string) string { return s }

// testJSON returns events as "go test -json" output.
func testJSON(t *testing.T, events ...testEvent) string {
	t.Helper()
	var sb strings.Builder
	for _, ev := range events {
		b, err := json.Marshal(ev)
		require.NoError(t, err)
		sb.Write(b)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func TestWriteFailures(t *testing.T) {
	const pkg = "github.com/neilotoole/sq/libsq"

	in := "not JSON\n" + testJSON(
		t,
		testEvent{Action: "build-output", Output: "a.go:1:1: a compile error\n"},
		testEvent{Action: "run", Package: pkg, Test: "TestA/x"},
		testEvent{Action: "output", Package: pkg, Test: "TestA/x", Output: "    a.go:1: a log line\n"},
		testEvent{
			Action: "output", Package: pkg, Test: "TestA/x", OutputType: "error",
			Output: "    a.go:2: \n",
		},
		// Another test's output is interleaved.
		testEvent{
			Action: "output", Package: pkg, Test: "TestB", OutputType: "error",
			Output: "    b.go:1: from B\n",
		},
		testEvent{
			Action: "output", Package: pkg, Test: "TestA/x", OutputType: "error-continue",
			Output: "        \tError:      \topen ping: context deadline exceeded\n",
		},
		testEvent{Action: "fail", Package: pkg, Test: "TestA/x", Elapsed: 10.02},
		testEvent{Action: "fail", Package: pkg, Test: "TestA", Elapsed: 12},
		testEvent{Action: "pass", Package: pkg, Test: "TestB", Elapsed: 1},
		testEvent{Action: "fail", Package: pkg, Elapsed: 13},
	)

	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), noSecrets))
	require.Equal(t, `FAIL `+pkg+` TestA/x (10.02s)
  |     a.go:2:
  |         	Error:      	open ping: context deadline exceeded
FAIL `+pkg+` TestA (12.00s)
`, out.String())
}

// TestWriteFailures_Unfinished verifies the output for tests that have no
// result because the test binary timed out.
func TestWriteFailures_Unfinished(t *testing.T) {
	in := testJSON(
		t,
		testEvent{Action: "run", Package: "p", Test: "TestDone"},
		testEvent{Action: "pass", Package: "p", Test: "TestDone"},
		testEvent{Action: "bench", Package: "p", Test: "BenchmarkDone"},
		testEvent{Action: "run", Package: "p", Test: "TestPaused"},
		testEvent{Action: "pause", Package: "p", Test: "TestPaused"},
		testEvent{Action: "run", Package: "p", Test: "TestResumed"},
		testEvent{Action: "pause", Package: "p", Test: "TestResumed"},
		testEvent{Action: "cont", Package: "p", Test: "TestResumed"},
		testEvent{Action: "run", Package: "p", Test: "TestHang"},
		testEvent{
			Action: "output", Package: "p", Test: "TestHang", OutputType: "error",
			Output: "    a.go:1: before the hang\n",
		},
		testEvent{Action: "output", Package: "p", Test: "TestHang", Output: "panic: test timed out after 4s\n"},
		testEvent{Action: "fail", Package: "p", Elapsed: 4},
	)
	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), noSecrets))
	require.Equal(t, "UNFINISHED p TestResumed\nUNFINISHED p TestHang\n  |     a.go:1: before the hang\n", out.String())
}

func TestWriteFailures_Truncate(t *testing.T) {
	in := testJSON(
		t,
		testEvent{
			Action: "output", Package: "p", Test: "T", OutputType: "error",
			Output: strings.Repeat("é\n", maxFailureText),
		},
		testEvent{Action: "fail", Package: "p", Test: "T"},
	)
	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), noSecrets))
	require.True(t, strings.HasSuffix(out.String(), "\n  | [truncated]\n"))
	require.NotContains(t, out.String(), "\uFFFD")
	require.Equal(t, strings.ToValidUTF8(out.String(), ""), out.String())
}

// TestWriteFailures_Redact verifies that redact gets a test's whole error text,
// although go test can split a long line between two events, and that URLs and
// email addresses are replaced only in error text.
func TestWriteFailures_Redact(t *testing.T) {
	in := testJSON(
		t,
		testEvent{Action: "output", Package: "p", Test: "T/s3cret", OutputType: "error", Output: "a s3c"},
		testEvent{Action: "output", Package: "p", Test: "T/s3cret", OutputType: "error", Output: "ret b\n"},
		testEvent{
			Action: "output", Package: "p", Test: "T/s3cret", OutputType: "error",
			Output: "::error::Get \"https://h.example/x?sig=S\": some.one@example.com ##[error]\n",
		},
		testEvent{Action: "fail", Package: "p", Test: "T/s3cret"},
		testEvent{Action: "fail", Package: "p", Test: "T/https://h.example/x"},
	)
	redact := func(s string) string { return strings.ReplaceAll(s, "s3cret", "xxxxx") }

	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), redact))
	require.Equal(t, `FAIL p T/xxxxx (0.00s)
  | a xxxxx b
  | ::error::Get "[url]": [email] ## [error]
FAIL p T/https://h.example/x (0.00s)
`, out.String())

	out.Reset()
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), nil))
	require.Equal(t, "FAIL p T/s3cret (0.00s)\nFAIL p T/https://h.example/x (0.00s)\n", out.String())
}
