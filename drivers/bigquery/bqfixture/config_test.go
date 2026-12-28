package bqfixture

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func TestLoadConfig(t *testing.T) {
	const adc = "/adc/creds.json"
	run := thisRunDataset()

	testCases := []struct {
		name string
		val  string
		adc  string // The value of GOOGLE_APPLICATION_CREDENTIALS.

		want     Config
		wantSkip string
		wantErr  string
	}{
		{name: "unset", adc: adc, wantSkip: "envar {SQ_TEST_SRC__SAKILA_BQ} is not set"},
		{name: "blank", val: " \n", adc: adc, wantSkip: "envar {SQ_TEST_SRC__SAKILA_BQ} is not set"},
		{
			name: "project", val: "bigquery://proj", adc: adc,
			want: Config{
				Project: "proj", BillingProject: "proj", Dataset: run, CredentialsFile: adc,
				Location: "bigquery://proj/" + run,
			},
		},
		{
			name: "project_with_params", val: "bigquery://proj?billing_project=bill&credentials_file=/a%20b/c.json", adc: adc,
			want: Config{
				Project: "proj", BillingProject: "bill", Dataset: run, CredentialsFile: "/a b/c.json",
				Location: "bigquery://proj/" + run + "?billing_project=bill&credentials_file=/a%20b/c.json",
			},
		},
		{
			name: "param_with_slash", val: "bigquery://proj?credentials_file=/c.json",
			want: Config{
				Project: "proj", BillingProject: "proj", Dataset: run, CredentialsFile: "/c.json",
				Location: "bigquery://proj/" + run + "?credentials_file=/c.json",
			},
		},
		{
			name: "domain_project", val: "bigquery://example.com:proj/sq_test_dev_a", adc: adc,
			want: Config{
				Project: "example.com:proj", BillingProject: "example.com:proj", Dataset: "sq_test_dev_a",
				CredentialsFile: adc, Location: "bigquery://example.com:proj/sq_test_dev_a",
			},
		},
		{
			name: "pinned", val: " bigquery://proj/sq_test_dev_a\n", adc: adc,
			want: Config{
				Project: "proj", BillingProject: "proj", Dataset: "sq_test_dev_a", CredentialsFile: adc,
				Location: "bigquery://proj/sq_test_dev_a",
			},
		},
		{
			name: "named_run", val: "bigquery://proj/sq_test_run_gh12_1", adc: adc,
			want: Config{
				Project: "proj", BillingProject: "proj", Dataset: "sq_test_run_gh12_1", CredentialsFile: adc,
				Location: "bigquery://proj/sq_test_run_gh12_1",
			},
		},
		{name: "no_credentials", val: "bigquery://proj", wantErr: "the default Google login isn't used"},
		{name: "scheme", val: "postgres://proj", adc: adc, wantErr: "location doesn't start with"},
		{name: "no_project", val: "bigquery://", adc: adc, wantErr: "missing project"},
		{name: "trailing_slash", val: "bigquery://proj/", adc: adc, wantErr: "missing dataset"},
		{name: "other_dataset", val: "bigquery://proj/prod", adc: adc, wantErr: "invalid fixture dataset name"},
		{name: "other_test_dataset", val: "bigquery://proj/sq_test_x", adc: adc, wantErr: "invalid fixture dataset name"},
		{name: "dev_no_name", val: "bigquery://proj/sq_test_dev_", adc: adc, wantErr: "invalid fixture dataset name"},
		{name: "upper", val: "bigquery://proj/sq_test_dev_A", adc: adc, wantErr: "invalid fixture dataset name"},
		{name: "unknown_param", val: "bigquery://proj?dataset=x", adc: adc, wantErr: "unknown param"},
		{name: "repeated_param", val: "bigquery://proj?billing_project=a&billing_project=b", adc: adc, wantErr: "param"},
		{name: "empty_param", val: "bigquery://proj?credentials_file=", adc: adc, wantErr: "param"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvVar, tc.val)
			t.Setenv(envCredentials, tc.adc)

			cfg, skip, err := LoadConfig()
			require.Equal(t, tc.wantSkip, skip)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.ErrorContains(t, err, EnvVar)
				require.Nil(t, cfg)
				return
			}
			require.NoError(t, err)
			if tc.wantSkip != "" {
				require.Nil(t, cfg)
				return
			}
			require.Equal(t, tc.want, *cfg)
		})
	}
}

func TestIsRunDataset(t *testing.T) {
	require.True(t, IsRunDataset("sq_test_run_gh1_1"))
	require.True(t, IsRunDataset(thisRunDataset()))
	require.False(t, IsRunDataset("sq_test_dev_run"))
	require.False(t, IsRunDataset("sq_test_running"))
	require.False(t, IsRunDataset("my_sq_test_run_1"))
	require.False(t, IsRunDataset("sq_test_run_"))
}

func TestRunDatasetName(t *testing.T) {
	start := time.Unix(1700000000, 0)
	testCases := []struct {
		name string
		exe  string
		want string
	}{
		{"go_test", "/tmp/go-build123/b001/bigquery.test", "sq_test_run_abcd1234_123"},
		{"go_test_other_pkg", "/tmp/go-build123/b456/cli.test", "sq_test_run_abcd1234_123"},
		{"windows", `C:\Temp\go-build123\b001\bigquery.test.exe`, "sq_test_run_abcd1234_123"},
		{"go_test_c", "/work/bigquery.test", "sq_test_run_abcd1234_p42t1700000000"},
		{"saved_in_build_dir", "/tmp/go-build123/bigquery.test", "sq_test_run_abcd1234_p42t1700000000"},
		{"enclosing_build_dir", "/tmp/go-build9/tmp/go-build123/b001/x.test", "sq_test_run_abcd1234_123"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := runDatasetName("abcd1234", tc.exe, 42, start)
			require.Equal(t, tc.want, got)
			require.True(t, IsRunDataset(got))
		})
	}
	require.Equal(t, thisRunDataset(), thisRunDataset())
}

// TestNew_CredentialsFile verifies that a bad credentials file gives an error
// that doesn't include the file's content.
func TestNew_CredentialsFile(t *testing.T) {
	const canary = "canary"
	dir := tu.TempDir(t)
	newErr := func(file string) error {
		_, err := New(t.Context(), &Config{Project: "p", BillingProject: "p", CredentialsFile: file})
		return err
	}
	for name, content := range map[string]string{
		"not_json":     canary + " someone@example.com",
		"truncated":    `{"type":"authorized_user","refresh_token":"` + canary,
		"unknown_type": `{"type":"` + canary + `","client_email":"someone@example.com"}`,
		"bad_field":    `{"type":"service_account","private_key":"` + canary + `","client_email":["someone@example.com"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			writeFile(t, path, content)
			err := newErr(path)
			require.ErrorContains(t, err, path)
			require.NotContains(t, err.Error(), canary)
			require.NotContains(t, err.Error(), "example.com")
		})
	}

	path := filepath.Join(dir, "missing")
	require.ErrorContains(t, newErr(path), path)
}
