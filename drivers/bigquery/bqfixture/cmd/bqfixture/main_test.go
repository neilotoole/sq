package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/bigquery/bqfixture"
	"github.com/neilotoole/sq/testh/tu"
)

const envCredentials = "GOOGLE_APPLICATION_CREDENTIALS"

func TestCheckEnv(t *testing.T) {
	missing := filepath.Join(tu.TempDir(t), "missing.json")
	testCases := []struct {
		name    string
		val     string
		adc     string
		args    []string
		want    int
		wantOut string
		wantErr string
	}{
		{name: "unset", want: 1, wantErr: "envar {SQ_TEST_SRC__SAKILA_BQ} is not set"},
		{name: "malformed", val: "bigquery://p/prod", want: 1, wantErr: "invalid fixture dataset name"},
		{name: "no_credentials", val: "bigquery://p", want: 1, wantErr: "the default Google login isn't used"},
		{name: "missing_file", val: "bigquery://p", adc: missing, want: 1, wantErr: "missing.json"},
		{name: "extra_arg", val: "bigquery://p", args: []string{"x"}, want: 2, wantErr: "usage:"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(bqfixture.EnvVar, tc.val)
			t.Setenv(envCredentials, tc.adc)
			code, stdout, stderr := runCmd(t, newFixture, append([]string{"check-env"}, tc.args...)...)
			require.Equal(t, tc.want, code)
			require.Empty(t, stdout)
			require.Contains(t, stderr, tc.wantErr)
		})
	}

	t.Run("ok", func(t *testing.T) {
		file := filepath.Join(tu.TempDir(t), "creds.json")
		const creds = `{"type":"authorized_user","client_id":"x","client_secret":"x","refresh_token":"x"}`
		require.NoError(t, os.WriteFile(file, []byte(creds), 0o600))
		t.Setenv(bqfixture.EnvVar, "bigquery://p/sq_test_run_gh1_1")
		t.Setenv(envCredentials, file)
		code, stdout, stderr := runCmd(t, newFixture, "check-env")
		require.Equal(t, 0, code)
		require.Equal(t, "ok\n", stdout)
		require.Empty(t, stderr)
	})
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"drop"}, {"drop", "a", "b"}, {"sweep", "x"}, {"failures"}} {
		code, stdout, stderr := runCmd(t, newFixture, args...)
		require.Equal(t, 2, code, "%q", args)
		require.Empty(t, stdout)
		require.Contains(t, stderr, "usage:")
	}
}

// TestSweepDrop verifies the output and exit code of the commands that delete
// datasets. Package bqfixture tests what they delete.
func TestSweepDrop(t *testing.T) {
	const name = "sq_test_dev_a"
	errFake := errors.New("fake failure")

	testCases := []struct {
		name    string
		args    []string
		fx      fakeFixture
		want    int
		wantOut string
		wantErr string
	}{
		{
			name: "sweep", args: []string{"sweep"}, fx: fakeFixture{swept: []string{"a", "b"}},
			wantOut: "deleted a\ndeleted b\n",
		},
		{name: "sweep_none", args: []string{"sweep"}, wantOut: "no old datasets to delete\n"},
		{
			name: "sweep_fails", args: []string{"sweep"}, fx: fakeFixture{err: errFake},
			want: 1, wantErr: "bqfixture: fake failure\n",
		},
		{
			name: "sweep_fails_in_part", args: []string{"sweep"}, fx: fakeFixture{swept: []string{"a"}, err: errFake},
			want: 1, wantOut: "deleted a\n", wantErr: "bqfixture: fake failure\n",
		},
		{name: "drop", args: []string{"drop", name}, fx: fakeFixture{exists: true}, wantOut: "deleted sq_test_dev_a\n"},
		{name: "drop_missing", args: []string{"drop", name}, wantOut: "sq_test_dev_a doesn't exist\n"},
		{
			name: "drop_fails", args: []string{"drop", name}, fx: fakeFixture{exists: true, err: errFake},
			want: 1, wantErr: "bqfixture: fake failure\n",
		},
		{
			name: "login_fails", args: []string{"sweep"},
			fx:   fakeFixture{err: errors.New(`Get "https://h.example/x": status code 401: ` + tokensText)},
			want: 1, wantErr: `bqfixture: Get "[url]": status code 401: ` + tokensRedacted + "\n",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(bqfixture.EnvVar, "bigquery://p")
			t.Setenv(envCredentials, "unused")
			newFake := func(context.Context, *bqfixture.Config) (fixture, error) { return &tc.fx, nil }

			code, stdout, stderr := runCmd(t, newFake, tc.args...)
			require.Equal(t, tc.want, code)
			require.Equal(t, tc.wantOut, stdout)
			require.Equal(t, tc.wantErr, stderr)
			require.ElementsMatch(t, tc.args[1:], tc.fx.dropped)
			require.True(t, tc.fx.closed)
		})
	}
}

// tokensText has a token of each kind, and tokensRedacted is the same text
// without them.
const (
	tokensText = `{"a": "Bearer abc.DEF-1", "b": "ya29.d.c0AY_x-1", "c": "eyJhbGci.eyJzdWIi.c2ln-_x"} ` +
		`Bearer x\n sa@p.iam.gserviceaccount.com eyJust`
	tokensRedacted = `{"a": "[token]", "b": "[token]", "c": "[token]"} [token]\n [email] eyJust`
)

func TestFailures(t *testing.T) {
	// Package cilog tests the rest. The command needs no envar.
	t.Setenv(bqfixture.EnvVar, "")
	output, err := json.Marshal(tokensText)
	require.NoError(t, err)
	file := filepath.Join(tu.TempDir(t), "test.json")
	in := `{"Action":"output","Package":"p","Test":"T","OutputType":"error","Output":` + string(output) + `}
{"Action":"fail","Package":"p","Test":"T","Elapsed":1.5}
`
	require.NoError(t, os.WriteFile(file, []byte(in), 0o600))
	code, stdout, stderr := runCmd(t, newFixture, "failures", file)
	require.Equal(t, 0, code)
	require.Equal(t, "FAIL p T (1.50s)\n  | "+tokensRedacted+"\n", stdout)
	require.Empty(t, stderr)

	code, stdout, stderr = runCmd(t, newFixture, "failures", file+"x")
	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "test.jsonx")
}

// fakeFixture is a fixture whose methods return its fields.
type fakeFixture struct {
	err     error
	swept   []string
	dropped []string // The args of Drop.
	exists  bool
	closed  bool
}

func (f *fakeFixture) Sweep(context.Context) ([]string, error) {
	return f.swept, f.err
}

func (f *fakeFixture) Drop(_ context.Context, name string) (bool, error) {
	f.dropped = append(f.dropped, name)
	return f.exists && f.err == nil, f.err
}

func (f *fakeFixture) Close() error {
	f.closed = true
	return nil
}

// runCmd returns the exit code and output of the command with args.
func runCmd(t *testing.T, newFx newFixtureFunc, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	code = run(t.Context(), args, &outBuf, &errBuf, newFx)
	return code, outBuf.String(), errBuf.String()
}
