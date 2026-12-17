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

	in := "# a build output line, not JSON\n" + testJSON(
		t,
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
