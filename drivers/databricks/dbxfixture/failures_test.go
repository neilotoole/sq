package dbxfixture

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// failuresLoc is a location whose token has escaped forms that differ from
// the token itself.
const failuresLoc = "databricks://token:dapi%2Fs3cret%2B1@dbc-test.cloud.databricks.com:443/sql/1.0/warehouses/abc123"

// testEvent is an event of "go test -json" output.
type testEvent struct {
	Action, Package, Test, OutputType, Output string
	Elapsed                                   float64
}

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

func TestRedactForLog(t *testing.T) {
	const host = "dbc-test.cloud.databricks.com"
	t.Setenv(EnvVar, testLoc)
	cfg, _, err := LoadConfig()
	require.NoError(t, err)
	require.Equal(t, host, cfg.Host)

	err = errz.Wrap(errors.New(`Post "https://`+host+`:443/api": dial tcp: lookup `+host+": no such host"), "spend")
	require.Equal(t, `spend: Post "[url]": dial tcp: lookup xxxxx: no such host`, RedactForLog(err))
	require.Equal(t, "xxxxx on xxxxx", RedactForLog(errors.New(cfg.Token+" on "+cfg.WarehouseID)))
	require.Equal(t, "3 usage records have no price: SKU_A AWS DBU",
		RedactForLog(errors.New("3 usage records have no price: SKU_A AWS DBU")))

	t.Setenv(EnvVar, "")
	require.Equal(t, "Get [url]", RedactForLog(errors.New("Get https://"+host+"/x")))
}
