package dbxfixture

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// failuresLoc is a location whose token has escaped forms that differ from
// the token itself.
const failuresLoc = "databricks://token:dapi%2Fs3cret%2B1@dbc-test.cloud.databricks.com:443/sql/1.0/warehouses/abc123"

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
	cfg, err := ParseLocation(failuresLoc)
	require.NoError(t, err)

	in := "not JSON\n" + testJSON(
		t,
		testEvent{Action: "build-output", Output: "a.go:1:1: a compile error\n"},
		testEvent{Action: "run", Package: pkg, Test: "TestA/dbx"},
		testEvent{Action: "output", Package: pkg, Test: "TestA/dbx", Output: "    a.go:1: a log line\n"},
		testEvent{
			Action: "output", Package: pkg, Test: "TestA/dbx", OutputType: "error",
			Output: "    a.go:2: \n",
		},
		// Another test's output is interleaved.
		testEvent{
			Action: "output", Package: pkg, Test: "TestB", OutputType: "error",
			Output: "    b.go:1: from B\n",
		},
		testEvent{
			Action: "output", Package: pkg, Test: "TestA/dbx", OutputType: "error-continue",
			Output: "        \tError:      \topen ping: context deadline exceeded\n",
		},
		testEvent{Action: "fail", Package: pkg, Test: "TestA/dbx", Elapsed: 10.02},
		testEvent{Action: "fail", Package: pkg, Test: "TestA", Elapsed: 12},
		testEvent{Action: "pass", Package: pkg, Test: "TestB", Elapsed: 1},
		testEvent{Action: "fail", Package: pkg, Elapsed: 13},
	)

	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), cfg))
	require.Equal(t, `FAIL `+pkg+` TestA/dbx (10.02s)
  |     a.go:2:
  |         	Error:      	open ping: context deadline exceeded
FAIL `+pkg+` TestA (12.00s)
`, out.String())
}

// TestWriteFailures_Redact verifies that no form of the token, nor the
// workspace host, the warehouse ID, or any URL is written, including when
// go test splits a long line between two events.
func TestWriteFailures_Redact(t *testing.T) {
	cfg, err := ParseLocation(failuresLoc)
	require.NoError(t, err)
	tok := cfg.Token
	require.Equal(t, "dapi/s3cret+1", tok)

	errEvent := func(s string) testEvent {
		return testEvent{Action: "output", Package: "p", Test: "T", OutputType: "error", Output: s}
	}
	in := testJSON(
		t,
		errEvent("raw "+tok+" path "+url.PathEscape(tok)+" query "+url.QueryEscape(tok)+"\n"),
		errEvent("split "+tok[:6]), errEvent(tok[6:]+" end\n"),
		errEvent("host="+cfg.Host+" upper="+strings.ToUpper(cfg.Host)+" httpPath=/sql/1.0/warehouses/abc123\n"),
		errEvent(`Get "https://bucket.example.com/key?X-Amz-Signature=PRESIGNED": EOF`+"\n"),
		errEvent("::add-mask::x\n"),
		testEvent{Action: "fail", Package: "p", Test: "T"},
	)

	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), cfg))
	got := out.String()
	for _, secret := range []string{
		tok, url.PathEscape(tok), url.QueryEscape(tok), "s3cret", "dbc-test", "DBC-TEST", "abc123",
		"bucket.example.com", "PRESIGNED",
	} {
		require.NotContains(t, got, secret)
	}
	require.Contains(t, got, `": EOF`, "the text around a URL is kept")
	// A line that begins with "::" would be a GitHub Actions command.
	require.Contains(t, got, "\n  | ::add-mask::x\n")
}

// TestWriteFailures_RedactPatterns covers patterns in error text, and the
// configured values in a location with a routing suffix.
func TestWriteFailures_RedactPatterns(t *testing.T) {
	const routed = "databricks://token:dapis3cret@dbc-test.cloud.databricks.com:443" +
		"/sql/1.0/warehouses/abc123%3Fo=7474000000000001"
	cfg, err := ParseLocation(routed)
	require.NoError(t, err)
	require.Equal(t, "abc123", cfg.WarehouseID)

	testCases := []struct {
		name, in, want string
	}{
		{name: "url_quote", in: `Get "https://b.example/a'b?sig=S": EOF`, want: `Get "[url]": EOF`},
		{name: "url_backtick", in: "Get \"https://b.example/a`b?sig=S\": EOF", want: `Get "[url]": EOF`},
		{name: "email", in: "User `some.one+x@example.co.uk` can't", want: "User `[email]` can't"},
		{name: "not_email", in: "testify@v1.11.1/a.go @sakila_dbx", want: "testify@v1.11.1/a.go @sakila_dbx"},
		{name: "workflow_command", in: "x ##[error]y", want: "x ## [error]y"},
		{name: "routed", in: "warehouses/abc123?o=7474000000000001: x", want: "warehouses/xxxxx: x"},
		{name: "routed_encoded", in: "warehouses/ABC123%3Fo%3D7474000000000001: x", want: "warehouses/xxxxx: x"},
		{name: "workspace_id", in: "org 7474000000000001 x", want: "org xxxxx x"},
		{name: "token", in: "a dapis3cret b", want: "a xxxxx b"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			in := testJSON(
				t,
				testEvent{Action: "output", Package: "p", Test: "T", OutputType: "error", Output: tc.in + "\n"},
				testEvent{Action: "fail", Package: "p", Test: "T"},
			)
			var out bytes.Buffer
			require.NoError(t, WriteFailures(&out, strings.NewReader(in), cfg))
			require.Equal(t, "FAIL p T (0.00s)\n  | "+tc.want+"\n", out.String())
		})
	}
}

// TestWriteFailures_RedactNames verifies that a test name is redacted of the
// configured values, but keeps a URL, which can be all that tells two
// subtests apart.
func TestWriteFailures_RedactNames(t *testing.T) {
	cfg, err := ParseLocation(testLoc)
	require.NoError(t, err)
	in := testJSON(
		t,
		testEvent{Action: "fail", Package: "p", Test: "T/https://h.example/x?a=1"},
		testEvent{Action: "fail", Package: "p", Test: "T/" + testLoc + "?a=2"},
		testEvent{Action: "fail", Package: "p", Test: "T/##[error]x"},
	)
	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), cfg))
	require.Equal(t, "FAIL p T/https://h.example/x?a=1 (0.00s)\n"+
		"FAIL p T/databricks://token:xxxxx@xxxxx:443/sql/1.0/warehouses/xxxxx?a=2 (0.00s)\n"+
		"FAIL p T/## [error]x (0.00s)\n", out.String())
}

// TestWriteFailures_Unfinished verifies the output for tests that have no
// result because the test binary timed out.
func TestWriteFailures_Unfinished(t *testing.T) {
	cfg, err := ParseLocation(failuresLoc)
	require.NoError(t, err)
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
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), cfg))
	require.Equal(t, "UNFINISHED p TestResumed\nUNFINISHED p TestHang\n  |     a.go:1: before the hang\n", out.String())
}

// TestWriteFailures_NoConfig verifies that without a config, whose token it
// couldn't redact, WriteFailures writes only names and times.
func TestWriteFailures_NoConfig(t *testing.T) {
	in := testJSON(
		t,
		testEvent{Action: "output", Package: "p", Test: "T", OutputType: "error", Output: "s3cret\n"},
		testEvent{Action: "fail", Package: "p", Test: "T", Elapsed: 1},
	)
	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), nil))
	require.Equal(t, "FAIL p T (1.00s)\n", out.String())
}

func TestWriteFailures_Truncate(t *testing.T) {
	cfg, err := ParseLocation(failuresLoc)
	require.NoError(t, err)
	in := testJSON(
		t,
		testEvent{
			Action: "output", Package: "p", Test: "T", OutputType: "error",
			Output: strings.Repeat("é\n", maxFailureText),
		},
		testEvent{Action: "fail", Package: "p", Test: "T"},
	)
	var out bytes.Buffer
	require.NoError(t, WriteFailures(&out, strings.NewReader(in), cfg))
	require.True(t, strings.HasSuffix(out.String(), "\n  | [truncated]\n"))
	require.NotContains(t, out.String(), "\uFFFD")
	require.Equal(t, strings.ToValidUTF8(out.String(), ""), out.String())
}
