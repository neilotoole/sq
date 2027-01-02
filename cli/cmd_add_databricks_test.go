package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

const (
	// dbxTestPAT is a fake personal access token.
	dbxTestPAT    = "dapiFAKE0123456789"
	dbxTestHost   = "dbc-1a2b3c4d-5e6f.cloud.databricks.com"
	dbxTestWH     = "/sql/1.0/warehouses/0123456789abcdef"
	dbxTestCanon  = "databricks://token:" + dbxTestPAT + "@" + dbxTestHost + ":443" + dbxTestWH
	dbxTestNoCred = "databricks://" + dbxTestHost + ":443" + dbxTestWH
	dbxTestHandle = "@dbc_1a2b3c4d_5e6f"
)

// requireNoDBXSecret fails the test if tr's output contains the PAT or
// the "SENTINEL" marker.
func requireNoDBXSecret(t *testing.T, tr *testrun.TestRun) {
	t.Helper()
	for _, s := range []string{tr.Out.String(), tr.ErrOut.String()} {
		require.NotContains(t, s, dbxTestPAT)
		require.NotContains(t, s, "SENTINEL")
	}
}

func TestCmdAdd_DatabricksRejectsQueryToken(t *testing.T) {
	const loc = "databricks://h.cloud.databricks.com:443/sql/1.0/warehouses/abc?accessToken=SENTINEL"

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil)
	err := tr.Exec("add", loc, "--handle", "@x")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "SENTINEL")
	require.NotContains(t, tr.Out.String(), "SENTINEL")
	require.NotContains(t, tr.ErrOut.String(), "SENTINEL")

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.NotContains(t, tr.Out.String(), "@x")
}

// TestCmdAdd_DatabricksForms verifies that sq add stores each accepted
// Databricks location form in canonical form, with the expected handle.
func TestCmdAdd_DatabricksForms(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		in         string
		wantLoc    string
		wantHandle string
	}{
		{name: "canonical", in: dbxTestCanon, wantLoc: dbxTestCanon, wantHandle: dbxTestHandle},
		{
			name: "canonical_no_port", in: "databricks://token:" + dbxTestPAT + "@" + dbxTestHost + dbxTestWH,
			wantLoc: dbxTestCanon, wantHandle: dbxTestHandle,
		},
		{
			name: "raw", in: "token:" + dbxTestPAT + "@" + dbxTestHost + ":443" + dbxTestWH,
			wantLoc: dbxTestCanon, wantHandle: dbxTestHandle,
		},
		{
			name: "raw_no_port", in: "token:" + dbxTestPAT + "@" + dbxTestHost + dbxTestWH + "?catalog=cat1",
			wantLoc: dbxTestCanon + "?catalog=cat1", wantHandle: "@cat1",
		},
		{
			name: "raw_o", in: "token:" + dbxTestPAT + "@" + dbxTestHost + dbxTestWH + "?o=7474651956624955",
			wantLoc: dbxTestCanon + "%3Fo%3D7474651956624955", wantHandle: dbxTestHandle,
		},
		{
			name: "https", in: "https://token:" + dbxTestPAT + "@" + dbxTestHost + dbxTestWH,
			wantLoc: dbxTestCanon, wantHandle: dbxTestHandle,
		},
		{
			name: "jdbc",
			in: "jdbc:databricks://" + dbxTestHost + ":443/default;transportMode=http;ssl=1;AuthMech=3;" +
				"httpPath=" + dbxTestWH + ";UID=token;PWD=" + dbxTestPAT,
			wantLoc: dbxTestCanon + "?schema=default", wantHandle: dbxTestHandle,
		},
		{
			name: "jdbc_spark",
			in: "jdbc:spark://" + dbxTestHost + ":443/default;AuthMech=3;httpPath=" + dbxTestWH +
				";ConnCatalog=cat1;UID=token;PWD=" + dbxTestPAT,
			wantLoc: dbxTestCanon + "?catalog=cat1&schema=default", wantHandle: "@cat1",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tr := testrun.New(context.Background(), t, nil)
			require.NoError(t, tr.Exec("add", tc.in, "--skip-verify"))
			requireNoDBXSecret(t, tr)

			src, err := tr.Run.Config.Collection.Get(tc.wantHandle)
			require.NoError(t, err)
			require.Equal(t, drivertype.Databricks, src.Type())
			require.Equal(t, tc.wantLoc, src.Location.Reveal())
		})
	}
}

// TestCmdAdd_DatabricksAnsiModeOption verifies that the
// driver.databricks.ansi-mode flag on sq add is stored as a source option,
// and that sq config set can set it on a Databricks source.
func TestCmdAdd_DatabricksAnsiModeOption(t *testing.T) {
	ctx := context.Background()
	key := databricks.OptAnsiMode.Key()

	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Exec("add", dbxTestCanon+"?catalog=c", "--handle", "@dbx", "--skip-verify",
		"--"+key+"=false"))
	src, err := tr.Run.Config.Collection.Get("@dbx")
	require.NoError(t, err)
	require.True(t, databricks.OptAnsiMode.IsSet(src.Options))
	require.False(t, databricks.OptAnsiMode.Get(src.Options))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--src", "@dbx", key, "true"))
	src, err = tr.Run.Config.Collection.Get("@dbx")
	require.NoError(t, err)
	require.True(t, databricks.OptAnsiMode.IsSet(src.Options))
	require.True(t, databricks.OptAnsiMode.Get(src.Options))
}

// TestCmdAdd_DatabricksPlaceholderHandle verifies that sq add infers the
// handle of a Databricks location whose token is a ${...} placeholder,
// which net/url rejects in the userinfo, and stores the placeholder as is.
func TestCmdAdd_DatabricksPlaceholderHandle(t *testing.T) {
	t.Setenv("SQ_TEST_DBX_PAT", dbxTestPAT)

	testCases := []struct {
		name       string
		in         string
		wantLoc    string
		wantHandle string
	}{
		{
			name:       "catalog",
			in:         "databricks://token:${env:SQ_TEST_DBX_PAT}@h:443/sql/1.0/warehouses/abc?catalog=c",
			wantLoc:    "databricks://token:${env:SQ_TEST_DBX_PAT}@h:443/sql/1.0/warehouses/abc?catalog=c",
			wantHandle: "@c",
		},
		{
			name:       "no_catalog",
			in:         "databricks://token:${env:SQ_TEST_DBX_PAT}@" + dbxTestHost + dbxTestWH,
			wantLoc:    "databricks://token:${env:SQ_TEST_DBX_PAT}@" + dbxTestHost + ":443" + dbxTestWH,
			wantHandle: dbxTestHandle,
		},
		{
			// An escaped "$" before the placeholder stays escaped, so it can't
			// form "$$" with the placeholder's "$". See #2163.
			name:       "escaped_dollar",
			in:         "databricks://token:%24${env:SQ_TEST_DBX_PAT}@" + dbxTestHost + dbxTestWH,
			wantLoc:    "databricks://token:%24${env:SQ_TEST_DBX_PAT}@" + dbxTestHost + ":443" + dbxTestWH,
			wantHandle: dbxTestHandle,
		},
		{
			name:       "escaped_dollar_raw",
			in:         "token:%24${env:SQ_TEST_DBX_PAT}@" + dbxTestHost + dbxTestWH,
			wantLoc:    "databricks://token:%24${env:SQ_TEST_DBX_PAT}@" + dbxTestHost + ":443" + dbxTestWH,
			wantHandle: dbxTestHandle,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil)
			require.NoError(t, tr.Exec("add", tc.in, "--skip-verify"))
			requireNoDBXSecret(t, tr)

			src, err := tr.Run.Config.Collection.Get(tc.wantHandle)
			require.NoError(t, err)
			require.Equal(t, drivertype.Databricks, src.Type())
			require.Equal(t, tc.wantLoc, src.Location.Reveal())
		})
	}
}

// TestCmdAdd_DatabricksMalformedPlaceholder verifies that sq add rejects a
// Databricks location with a malformed placeholder, as it does for other
// drivers, instead of storing its placeholders percent-encoded. See #2096.
func TestCmdAdd_DatabricksMalformedPlaceholder(t *testing.T) {
	testCases := []struct {
		name string
		in   string
	}{
		{
			name: "jdbc",
			in: "jdbc:databricks://" + dbxTestHost + ":443;httpPath=" + dbxTestWH +
				";UID=token;PWD=${env:P};ConnCatalog=${bad",
		},
		{
			name: "raw",
			in:   "token:${env:P}@" + dbxTestHost + dbxTestWH + "?catalog=${bad",
		},
		{
			name: "canonical",
			in:   "databricks://token:${env:P}@" + dbxTestHost + ":443" + dbxTestWH + "?catalog=${bad",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tr := testrun.New(ctx, t, nil)
			err := tr.Exec("add", tc.in, "--skip-verify", "--handle", "@dbx_mal")
			require.ErrorContains(t, err, "parse placeholders in location")
			require.Empty(t, tr.Run.Config.Collection.Sources())
		})
	}
}

// TestCmdAdd_DatabricksPrecedence verifies the order in which sq add
// decides what an input is: an explicit other --driver, then an existing
// local file, then the Databricks classifier; and that --driver databricks
// classifies strictly, even over an existing file.
func TestCmdAdd_DatabricksPrecedence(t *testing.T) {
	ctx := context.Background()

	t.Run("existing_file", func(t *testing.T) {
		tu.Chdir(t, tu.TempDir(t))
		rel := "token@" + dbxTestHost + "/sql/1.0/warehouses/abc.csv"
		require.NoError(t, os.MkdirAll(filepath.Dir(rel), 0o700))
		require.NoError(t, os.WriteFile(rel, []byte("a,b\n1,2\n"), 0o600))
		abs, err := filepath.Abs(rel)
		require.NoError(t, err)

		tr := testrun.New(ctx, t, nil)
		require.NoError(t, tr.Exec("add", rel, "--handle", "@file", "--skip-verify"))
		src, err := tr.Run.Config.Collection.Get("@file")
		require.NoError(t, err)
		require.Equal(t, drivertype.CSV, src.Type())
		require.Equal(t, abs, src.Location.Reveal())

		// An explicit --driver databricks wins over the existing file.
		tr = testrun.New(ctx, t, tr)
		tr.PipeStdin(dbxTestPAT + "\n")
		require.NoError(t, tr.Exec("add", rel, "--handle", "@dbx", "--driver", "databricks",
			"-p", "--skip-verify"))
		requireNoDBXSecret(t, tr)
		src, err = tr.Run.Config.Collection.Get("@dbx")
		require.NoError(t, err)
		require.Equal(t, drivertype.Databricks, src.Type())
		require.Equal(t, "databricks://token:"+dbxTestPAT+"@"+dbxTestHost+":443/sql/1.0/warehouses/abc.csv",
			src.Location.Reveal())
	})

	t.Run("driver_databricks_strict", func(t *testing.T) {
		for _, in := range []string{
			"postgres://alice:SENTINEL@localhost/sakila",
			"alice:SENTINEL@example.com/db",
			"https://alice:SENTINEL@example.com/data.csv",
		} {
			tr := testrun.New(ctx, t, nil)
			err := tr.Exec("add", in, "--handle", "@x", "--driver", "databricks", "--skip-verify")
			require.Error(t, err)
			require.NotContains(t, err.Error(), "SENTINEL")
			requireNoDBXSecret(t, tr)
		}
	})

	t.Run("driver_other_skips_classifier", func(t *testing.T) {
		const in = "https://token:" + dbxTestPAT + "@" + dbxTestHost + dbxTestWH
		tr := testrun.New(ctx, t, nil)
		require.NoError(t, tr.Exec("add", in, "--handle", "@csv", "--driver", "csv", "--skip-verify"))
		src, err := tr.Run.Config.Collection.Get("@csv")
		require.NoError(t, err)
		require.Equal(t, drivertype.CSV, src.Type())
		require.Equal(t, in, src.Location.Reveal())
	})

	t.Run("invalid_form", func(t *testing.T) {
		const in = "jdbc:databricks://" + dbxTestHost + ":443;AuthMech=11;httpPath=" + dbxTestWH +
			";OAuth2Secret=SENTINEL"
		tr := testrun.New(ctx, t, nil)
		err := tr.Exec("add", in, "--handle", "@x", "--skip-verify")
		require.Error(t, err)
		require.Contains(t, err.Error(), "only personal access token (PAT) authentication is supported")
		require.NotContains(t, err.Error(), "SENTINEL")
		requireNoDBXSecret(t, tr)
	})
}

// TestCmdAdd_DatabricksPasswordPrompt verifies that sq add -p on a
// Databricks location without credentials sets the user to "token" and the
// password to the PAT, and validates the result.
func TestCmdAdd_DatabricksPasswordPrompt(t *testing.T) {
	inputs := []string{
		dbxTestNoCred,
		"databricks://token@" + dbxTestHost + ":443" + dbxTestWH,
		dbxTestHost + dbxTestWH,
		"jdbc:databricks://" + dbxTestHost + ":443;AuthMech=3;httpPath=" + dbxTestWH + ";UID=token",
	}
	for i, in := range inputs {
		t.Run(tu.Name(i), func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil)
			tr.PipeStdin(dbxTestPAT + "\n")
			require.NoError(t, tr.Exec("add", in, "--handle", "@dbx", "-p", "--skip-verify"))
			requireNoDBXSecret(t, tr)

			src, err := tr.Run.Config.Collection.Get("@dbx")
			require.NoError(t, err)
			require.Equal(t, drivertype.Databricks, src.Type())
			require.Equal(t, dbxTestCanon, src.Location.Reveal())
		})
	}

	// The location classifies, so -p prompts, and the completed location
	// is then rejected by the driver's ValidateSource: a parameter outside
	// the allowlist. Nothing is stored, and nothing is echoed.
	const rejectedLoc = "databricks://" + dbxTestHost + ":443" + dbxTestWH + "?notAllowed=SENTINEL"

	t.Run("validated_after_prompt", func(t *testing.T) {
		tr := testrun.New(context.Background(), t, nil)
		tr.PipeStdin(dbxTestPAT + "\n")
		err := tr.Exec("add", rejectedLoc, "--handle", "@dbx", "-p", "--skip-verify")
		require.Error(t, err)
		require.Contains(t, err.Error(), "unknown parameter")
		require.NotContains(t, err.Error(), dbxTestPAT)
		require.NotContains(t, err.Error(), "SENTINEL")
		requireNoDBXSecret(t, tr)
		require.False(t, tr.Run.Config.Collection.IsExistingSource("@dbx"))
	})

	t.Run("validated_after_prompt_keyring", func(t *testing.T) {
		// The keyring path stores a bare placeholder, which ValidateSource
		// can't see into, so applyKeyring validates before storing.
		gokeyring.MockInit()
		tr := testrun.New(context.Background(), t, nil)
		tr.PipeStdin(dbxTestPAT + "\n")
		err := tr.Exec("add", rejectedLoc, "--handle", "@dbx", "-p", "--store", "keyring", "--skip-verify")
		require.Error(t, err)
		require.Contains(t, err.Error(), "unknown parameter")
		require.NotContains(t, err.Error(), dbxTestPAT)
		require.NotContains(t, err.Error(), "SENTINEL")
		requireNoDBXSecret(t, tr)
		require.False(t, tr.Run.Config.Collection.IsExistingSource("@dbx"))
	})

	t.Run("validated_keyring_no_prompt", func(t *testing.T) {
		// The token is in the location, so there's no prompt, and
		// applyKeyring still validates before storing.
		gokeyring.MockInit()
		const in = "databricks://token:" + dbxTestPAT + "@" + dbxTestHost + ":443" + dbxTestWH +
			"?notAllowed=SENTINEL"
		tr := testrun.New(context.Background(), t, nil)
		err := tr.Exec("add", in, "--handle", "@dbx", "--store", "keyring", "--skip-verify")
		require.Error(t, err)
		require.Contains(t, err.Error(), "unknown parameter")
		require.False(t, strings.Contains(err.Error(), dbxTestPAT), "error contains the token")
		require.False(t, strings.Contains(err.Error(), "SENTINEL"), "error contains the parameter value")
		requireNoDBXSecret(t, tr)
		require.False(t, tr.Run.Config.Collection.IsExistingSource("@dbx"))
	})

	t.Run("keyring", func(t *testing.T) {
		gokeyring.MockInit()
		tr := testrun.New(context.Background(), t, nil)
		tr.PipeStdin(dbxTestPAT + "\n")
		require.NoError(t, tr.Exec("add", dbxTestNoCred, "--handle", "@dbx", "-p", "--store", "keyring",
			"--skip-verify"))
		requireNoDBXSecret(t, tr)
		src, err := tr.Run.Config.Collection.Get("@dbx")
		require.NoError(t, err)
		got, values := keyringValues(t, src.Location.Reveal())
		require.Equal(t, strings.Replace(dbxTestCanon, dbxTestPAT, "${keyring:ID}", 1), got)
		require.Equal(t, []string{dbxTestPAT}, values)
	})
}

// TestCompleteAddLocation_Databricks verifies completion of the canonical
// form, and that the raw forms, which sq add rewrites, get no candidates.
func TestCompleteAddLocation_Databricks(t *testing.T) {
	tu.Chdir(t, tu.TempDir(t))

	testCases := []struct {
		arg        string
		want       []string
		wantResult cobra.ShellCompDirective
	}{
		{arg: "databricks:", want: []string{"databricks://"}, wantResult: stdDirective},
		{
			// Databricks is a hosted service, so localhost isn't offered, and
			// the shell mustn't complete filenames instead (gh2451).
			arg:        "databricks://token@",
			want:       nil,
			wantResult: stdDirective | cobra.ShellCompDirectiveNoFileComp,
		},
		{
			arg:        "databricks://token@l",
			want:       []string{"databricks://token@l/", "databricks://token@l:443/"},
			wantResult: stdDirective,
		},
		{
			// The HTTP path is required, so "?" isn't offered after the host.
			arg: "databricks://token@h.cloud.databricks.com",
			want: []string{
				"databricks://token@h.cloud.databricks.com/",
				"databricks://token@h.cloud.databricks.com:443/",
			},
			wantResult: stdDirective,
		},
		{
			arg: "databricks://token@h:443/sql/1.0/warehouses/abc?a",
			want: []string{
				"databricks://token@h:443/sql/1.0/warehouses/abc?ansi_mode=",
			},
			wantResult: stdDirective,
		},
		{
			arg: "databricks://token@h:443/sql/1.0/warehouses/abc?ansi_mode=",
			want: []string{
				"databricks://token@h:443/sql/1.0/warehouses/abc?ansi_mode=true",
				"databricks://token@h:443/sql/1.0/warehouses/abc?ansi_mode=false",
			},
			wantResult: stdDirective,
		},
	}
	// Raw forms get no candidates.
	for _, arg := range []string{
		"jdbc:databricks://h.cloud.databricks.com:443/default;AuthMech=3",
		"jdbc:spark://h.cloud.databricks.com",
		"token:" + dbxTestPAT + "@h.cloud.databricks.com",
		"token@h.cloud.databricks.com/sql/1.0/warehouses/abc",
		"h.cloud.databricks.com/sql/1.0/warehouses/abc",
		"https://h.cloud.databricks.com/sql/1.0/warehouses/abc",
		"https://token:" + dbxTestPAT + "@h.cloud.databricks.com",
	} {
		testCases = append(testCases, struct {
			arg        string
			want       []string
			wantResult cobra.ShellCompDirective
		}{arg: arg, want: nil, wantResult: cobra.ShellCompDirectiveNoFileComp})
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.arg), func(t *testing.T) {
			got := testComplete(t, nil, "add", tc.arg)
			require.Equal(t, tc.wantResult, got.result, got.directives)
			if tc.want == nil {
				require.Empty(t, got.values)
				return
			}
			require.Equal(t, tc.want, got.values)
		})
	}
}

// TestCompleteAddLocation_DatabricksHistory verifies that an existing
// Databricks source contributes completion candidates (via the
// parseSourceLoc bypass), without its PAT.
func TestCompleteAddLocation_DatabricksHistory(t *testing.T) {
	tu.Chdir(t, tu.TempDir(t))
	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("add", dbxTestCanon+"?catalog=cat1", "--skip-verify"))

	got := testComplete(t, tr, "add", "databricks://token@")
	require.Equal(t, stdDirective, got.result, got.directives)
	for _, v := range got.values {
		require.NotContains(t, v, dbxTestPAT)
		require.NotContains(t, v, "localhost") // Databricks is a hosted service (gh2451).
	}
	require.True(t, slicesContainsPrefix(got.values, "databricks://token@"+dbxTestHost), got.values)
}

// slicesContainsPrefix reports whether any element of vals has the given
// prefix.
func slicesContainsPrefix(vals []string, prefix string) bool {
	for _, v := range vals {
		if strings.HasPrefix(v, prefix) {
			return true
		}
	}
	return false
}
