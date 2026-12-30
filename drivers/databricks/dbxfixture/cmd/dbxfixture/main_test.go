package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/testh/tu"
)

const (
	testToken = "dapiSECRET0123456789"
	testLoc   = "databricks://token:" + testToken + "@dbc-test.cloud.databricks.com:443/sql/1.0/warehouses/abc123"
)

func TestCheckEnv(t *testing.T) {
	// Valid locations whose masked text would not be the token sent.
	upperScheme := "DATABRICKS" + strings.TrimPrefix(testLoc, "databricks")
	encodedToken := strings.Replace(testLoc, "token:d", "token:%64", 1)

	testCases := []struct {
		name     string
		val      string
		args     []string
		wantCode int
	}{
		{name: "blank", val: "", args: []string{"check-env"}, wantCode: 1},
		{name: "malformed", val: "databricks://token:" + testToken + "@h/x", args: []string{"check-env"}, wantCode: 1},
		{name: "valid", val: testLoc, args: []string{"check-env"}, wantCode: 0},
		{name: "valid_pinned", val: testLoc + "?catalog=sq_test_dev_x", args: []string{"check-env"}, wantCode: 0},
		{name: "ci_valid", val: testLoc, args: []string{"check-env", "--ci"}, wantCode: 0},
		{name: "ci_query", val: testLoc + "?schema=default", args: []string{"check-env", "--ci"}, wantCode: 1},
		{name: "ci_bare_query", val: testLoc + "?", args: []string{"check-env", "--ci"}, wantCode: 1},
		{name: "ci_bare_fragment", val: testLoc + "#", args: []string{"check-env", "--ci"}, wantCode: 1},
		{name: "ci_trailing_newline", val: testLoc + "\n", args: []string{"check-env", "--ci"}, wantCode: 1},
		{name: "ci_leading_space", val: " " + testLoc, args: []string{"check-env", "--ci"}, wantCode: 1},
		{name: "ci_upper_scheme", val: upperScheme, args: []string{"check-env", "--ci"}, wantCode: 1},
		{name: "ci_encoded_token", val: encodedToken, args: []string{"check-env", "--ci"}, wantCode: 1},
		{name: "encoded_token", val: encodedToken, args: []string{"check-env"}, wantCode: 0},
		{name: "extra_arg", val: testLoc, args: []string{"check-env", "x"}, wantCode: 2},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(dbxfixture.EnvVar, tc.val)
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), tc.args, &stdout, &stderr)
			require.Equal(t, tc.wantCode, code, "stderr: %s", stderr.String())
			require.NotContains(t, stdout.String(), testToken)
			require.NotContains(t, stderr.String(), testToken)
			if tc.wantCode == 0 {
				require.Equal(t, "ok\n", stdout.String())
			}
		})
	}
}

func TestFailures(t *testing.T) {
	file := filepath.Join(tu.TempDir(t), "test.json")
	const events = `{"Action":"output","Package":"p","Test":"T","OutputType":"error","Output":"bad ` + testToken + `\n"}
{"Action":"fail","Package":"p","Test":"T","Elapsed":10.5}
`
	require.NoError(t, os.WriteFile(file, []byte(events), 0o600))

	const (
		namesOnly = "FAIL p T (10.50s)\n"
		withText  = namesOnly + "  | bad xxxxx\n"
		malformed = "databricks://token:" + testToken + "@h/x"
	)
	testCases := []struct {
		name     string
		val      string
		file     string
		wantOut  string
		wantCode int
	}{
		{name: "valid", val: testLoc, file: file, wantOut: withText},
		{name: "run_catalog", val: testLoc + "?catalog=sq_test_run_gh1_1", file: file, wantOut: withText},
		{name: "blank", val: "", file: file, wantOut: namesOnly},
		{name: "malformed", val: malformed, file: file, wantOut: namesOnly, wantCode: 1},
		{name: "missing_file", val: testLoc, file: file + ".nope", wantCode: 1},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(dbxfixture.EnvVar, tc.val)
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"failures", tc.file}, &stdout, &stderr)
			require.Equal(t, tc.wantCode, code, "stderr: %s", stderr.String())
			require.Equal(t, tc.wantOut, stdout.String())
			require.NotContains(t, stderr.String(), testToken)
		})
	}
}

func TestUsage(t *testing.T) {
	t.Setenv(dbxfixture.EnvVar, "")
	for _, args := range [][]string{nil, {"bogus"}, {"drop"}, {"ensure", "x"}, {"sweep", "x"}, {"failures"}} {
		var stdout, stderr bytes.Buffer
		require.Equal(t, 2, run(context.Background(), args, &stdout, &stderr), "%v", args)
	}

	// A command that needs the workspace fails cleanly when it is not
	// configured.
	var stdout, stderr bytes.Buffer
	require.Equal(t, 1, run(context.Background(), []string{"sweep"}, &stdout, &stderr))
	require.Contains(t, stderr.String(), dbxfixture.EnvVar)
}

func TestSpendUsage(t *testing.T) {
	t.Setenv(dbxfixture.EnvVar, testLoc)
	for _, args := range [][]string{
		{"spend"},
		{"spend", "--max-usd", "0"},
		{"spend", "--max-usd", "-1"},
		{"spend", "--max-usd", "NaN"},
		{"spend", "--max-usd", "x"},
		{"spend", "--max-usd", "20", "x"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			require.Equal(t, 2, run(context.Background(), args, &stdout, &stderr))
			require.Empty(t, stdout.String())
		})
	}
}

func TestSpendStatus(t *testing.T) {
	const unpriced = "2 usage records have no price: SKU_A AWS DBU"
	testCases := []struct {
		usd      float64
		unpriced int64
		want     string
		wantErr  bool
	}{
		{usd: 0, want: "under"},
		{usd: 19.99, want: "under"},
		{usd: 20, want: "over"},
		{usd: 160.65, want: "over"},
		{usd: 0, unpriced: 2, wantErr: true},
		{usd: 19.99, unpriced: 2, wantErr: true},
		{usd: 20, unpriced: 2, want: "over"},
		{usd: 160.65, unpriced: 2, want: "over"},
	}
	for _, tc := range testCases {
		t.Run(fmt.Sprintf("%v_unpriced_%d", tc.usd, tc.unpriced), func(t *testing.T) {
			spend := dbxfixture.Spend{USD: tc.usd, Unpriced: tc.unpriced}
			if tc.unpriced != 0 {
				spend.UnpricedSKUs = "SKU_A AWS DBU"
			}
			var stderr bytes.Buffer
			got, err := spendStatus(&stderr, spend, 20)
			require.Equal(t, tc.want, got)
			if tc.wantErr {
				require.ErrorContains(t, err, unpriced)
				require.Empty(t, stderr.String(), "run prints the error")
				return
			}
			require.NoError(t, err)
			if tc.unpriced == 0 {
				require.Empty(t, stderr.String())
				return
			}
			require.Equal(t, "dbxfixture: "+unpriced+"\n", stderr.String())
		})
	}
}

// TestError_Redacted tests that a failed request doesn't print the workspace's
// host or warehouse ID, because CI logs are public.
func TestError_Redacted(t *testing.T) {
	// Nothing listens on port 1.
	t.Setenv(dbxfixture.EnvVar, "databricks://token:"+testToken+"@127.0.0.1:1/sql/1.0/warehouses/abc123")
	for _, args := range [][]string{
		{"spend", "--max-usd", "20"},
		{"sweep"},
		{"drop", "sq_test_run_gh1_1"},
	} {
		t.Run(args[0], func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			require.Equal(t, 1, run(context.Background(), args, &stdout, &stderr))
			require.Empty(t, stdout.String())
			got := stderr.String()
			require.Contains(t, got, "[url]")
			for _, secret := range []string{testToken, "127.0.0.1", "abc123"} {
				require.NotContains(t, got, secret)
			}
		})
	}
}
