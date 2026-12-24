package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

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
			code, stdout, stderr := runCmd(t, append([]string{"check-env"}, tc.args...))
			require.Equal(t, tc.want, code)
			require.Empty(t, stdout)
			require.Contains(t, stderr, tc.wantErr)
		})
	}

	t.Run("ok", func(t *testing.T) {
		t.Setenv(bqfixture.EnvVar, "bigquery://p/sq_test_run_gh1_1")
		t.Setenv(envCredentials, missing)
		code, stdout, stderr := runCmd(t, []string{"check-env"}, option.WithoutAuthentication())
		require.Equal(t, 0, code)
		require.Equal(t, "ok\n", stdout)
		require.Empty(t, stderr)
	})
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"drop"}, {"drop", "a", "b"}, {"sweep", "x"}} {
		code, stdout, stderr := runCmd(t, args)
		require.Equal(t, 2, code, "%q", args)
		require.Empty(t, stdout)
		require.Contains(t, stderr, "usage:")
	}
}

// TestSweepDrop verifies the output and exit code of the commands that delete
// datasets. Package bqfixture tests what they delete.
func TestSweepDrop(t *testing.T) {
	const old = `{"labels":{"sq_test_fixture":"building"},"creationTime":"1000"}`
	const list = `{"datasets":[{"datasetReference":{"projectId":"p","datasetId":"sq_test_run_a"}}]}`

	testCases := []struct {
		name       string
		args       []string
		list       string // The project's datasets. If empty, listing fails.
		get        string // The dataset. If empty, it doesn't exist.
		deleteCode int
		want       int
		wantOut    string
		wantErr    string
	}{
		{
			name: "sweep", args: []string{"sweep"},
			list: list, get: old, deleteCode: 204, wantOut: "deleted sq_test_run_a\n",
		},
		{name: "sweep_none", args: []string{"sweep"}, list: `{}`, wantOut: "no old datasets to delete\n"},
		{name: "sweep_list_fails", args: []string{"sweep"}, want: 1, wantErr: "bqfixture: list datasets: "},
		{
			name: "sweep_delete_fails", args: []string{"sweep"}, list: list, get: old, deleteCode: 403,
			want: 1, wantErr: "bqfixture: delete dataset {sq_test_run_a}: ",
		},
		{
			name: "drop", args: []string{"drop", "sq_test_dev_a"},
			get: old, deleteCode: 204, wantOut: "deleted sq_test_dev_a\n",
		},
		{name: "drop_missing", args: []string{"drop", "sq_test_dev_a"}, wantOut: "sq_test_dev_a doesn't exist\n"},
		{
			name: "drop_not_ours", args: []string{"drop", "sq_test_dev_a"},
			get: `{}`, want: 1, wantErr: "isn't a fixture dataset",
		},
		{
			name: "drop_bad_name", args: []string{"drop", "prod"},
			get: old, deleteCode: 204, want: 1, wantErr: "invalid fixture dataset name",
		},
		{
			name: "drop_fails", args: []string{"drop", "sq_test_dev_a"},
			get: old, deleteCode: 403, want: 1, wantErr: "accessDenied",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(bqfixture.EnvVar, "bigquery://p")
			t.Setenv(envCredentials, "unused")
			respond := func(code int, body string) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if body == "" {
						b, _ := json.Marshal(map[string]any{"error": map[string]any{
							"code": code, "message": http.StatusText(code), "errors": []any{map[string]any{"reason": "accessDenied"}},
						}})
						body = string(b)
					}
					w.WriteHeader(code)
					if code != http.StatusNoContent {
						_, _ = w.Write([]byte(body))
					}
				}
			}
			code := func(body string, missing int) int {
				if body == "" {
					return missing
				}
				return http.StatusOK
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /projects/p/datasets", respond(code(tc.list, http.StatusForbidden), tc.list))
			mux.HandleFunc("GET /projects/p/datasets/{ds}", respond(code(tc.get, http.StatusNotFound), tc.get))
			mux.HandleFunc("DELETE /projects/p/datasets/{ds}", respond(max(tc.deleteCode, 200), ""))
			srv := httptest.NewServer(mux)
			defer srv.Close()

			gotCode, stdout, stderr := runCmd(t, tc.args, option.WithEndpoint(srv.URL), option.WithoutAuthentication())
			require.Equal(t, tc.want, gotCode, stderr)
			require.Equal(t, tc.wantOut, stdout)
			if tc.wantErr == "" {
				require.Empty(t, stderr)
			}
			require.Contains(t, stderr, tc.wantErr)
		})
	}
}

// runCmd returns the exit code and output of the command with args.
func runCmd(t *testing.T, args []string, opts ...option.ClientOption) (code int, stdout, stderr string) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	code = run(t.Context(), args, &outBuf, &errBuf, opts...)
	return code, outBuf.String(), errBuf.String()
}
