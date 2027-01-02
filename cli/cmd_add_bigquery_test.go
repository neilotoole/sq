package cli_test

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdAdd_BigQuery verifies that sq add stores a BigQuery location with an
// absolute credentials_file path, and otherwise as typed.
func TestCmdAdd_BigQuery(t *testing.T) {
	tu.Chdir(t, tu.TempDir(t))
	cwd, err := os.Getwd()
	require.NoError(t, err)
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	testCases := []struct {
		name       string
		loc        string
		wantHandle string

		// wantLoc is the start of the stored location.
		wantLoc string

		// wantFile is the credentials_file that follows wantLoc.
		wantFile string
	}{
		{
			name: "no_params", loc: "bigquery://my-proj/sakila",
			wantHandle: "@sakila", wantLoc: "bigquery://my-proj/sakila",
		},
		{
			name: "home", loc: "bigquery://my-proj/sakila?billing_project=b&credentials_file=~/k.json",
			wantHandle: "@sakila", wantLoc: "bigquery://my-proj/sakila?billing_project=b&credentials_file=",
			wantFile: filepath.Join(home, "k.json"),
		},
		{
			name: "relative", loc: "bigquery://my-proj/sakila?credentials_file=keys/k.json",
			wantHandle: "@sakila", wantLoc: "bigquery://my-proj/sakila?credentials_file=",
			wantFile: filepath.Join(cwd, "keys", "k.json"),
		},
		{
			name: "domain_scoped", loc: "bigquery://example.com:my-proj/sakila?credentials_file=~/k.json",
			wantHandle: "@sakila", wantLoc: "bigquery://example.com:my-proj/sakila?credentials_file=",
			wantFile: filepath.Join(home, "k.json"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil)
			require.NoError(t, tr.Exec("add", tc.loc, "--skip-verify"))

			src, err := tr.Run.Config.Collection.Get(tc.wantHandle)
			require.NoError(t, err)
			require.Equal(t, drivertype.BigQuery, src.Type())
			gotFile, ok := strings.CutPrefix(src.Location.Reveal(), tc.wantLoc)
			require.True(t, ok, src.Location.Reveal())
			gotFile, err = url.QueryUnescape(gotFile)
			require.NoError(t, err)
			require.Equal(t, tc.wantFile, gotFile)
		})
	}
}

// TestCmdAdd_BigQueryUnknownParam verifies that sq add rejects an unknown
// location parameter before it connects. The credentials file doesn't exist, so
// connecting would fail with an error that names it.
func TestCmdAdd_BigQueryUnknownParam(t *testing.T) {
	missing := filepath.ToSlash(filepath.Join(tu.TempDir(t), "missing.json"))
	loc := "bigquery://my-proj/sakila?credentials_file=" + url.QueryEscape(missing)

	tr := testrun.New(context.Background(), t, nil)
	require.ErrorContains(t, tr.Exec("add", loc), "missing.json")

	tr = testrun.New(context.Background(), t, nil)
	require.EqualError(t, tr.Exec("add", loc+"&location=EU"), "bigquery: invalid location: unknown param")
	require.Empty(t, tr.Run.Config.Collection.Sources())
}

// TestCompleteAddLocation_BigQuery verifies completion of a BigQuery location,
// including one whose project is domain-scoped, which net/url can't parse.
func TestCompleteAddLocation_BigQuery(t *testing.T) {
	tu.Chdir(t, tu.TempDir(t))
	tr := testrun.New(context.Background(), t, nil)
	tr.Add(
		source.Source{
			Handle:   "@plain",
			Location: location.Parse(drivertype.BigQuery, "bigquery://my-proj/sakila?billing_project=b"),
		},
		source.Source{
			Handle:   "@scoped",
			Location: location.Parse(drivertype.BigQuery, "bigquery://example.com:my-proj/sales?credentials_file=/keys/k.json"),
		},
	)

	testCases := []struct {
		arg  string
		want []string
	}{
		{arg: "bigq", want: []string{"bigquery://"}},
		{
			// Empty project with existing BigQuery sources suggests their
			// projects and tails, never localhost (gh2451).
			arg: "bigquery://",
			want: []string{
				"bigquery://example.com:my-proj/sales?credentials_file=/keys/k.json",
				"bigquery://my-proj/sakila?billing_project=b",
				"bigquery://example.com:my-proj/",
				"bigquery://my-proj/",
			},
		},
		{arg: "bigquery://l", want: []string{"bigquery://l/"}},
		{
			arg: "bigquery://my",
			want: []string{
				"bigquery://my/",
				"bigquery://my-proj/sakila?billing_project=b",
				"bigquery://my-proj/",
			},
		},
		{
			arg: "bigquery://example.com:my",
			want: []string{
				"bigquery://example.com:my/",
				"bigquery://example.com:my-proj/sales?credentials_file=/keys/k.json",
				"bigquery://example.com:my-proj/",
			},
		},
		{
			arg: "bigquery://p/",
			want: []string{
				"bigquery://p/dataset",
				"bigquery://p/sakila",
				"bigquery://p/sales",
			},
		},
		{
			arg:  "bigquery://p/d?",
			want: []string{"bigquery://p/d?billing_project=", "bigquery://p/d?credentials_file="},
		},
		{
			arg:  "bigquery://p/d?billing_project=b&",
			want: []string{"bigquery://p/d?billing_project=b&credentials_file="},
		},
		{
			arg: "bigquery://example.com:my-proj/d?",
			want: []string{
				"bigquery://example.com:my-proj/d?billing_project=",
				"bigquery://example.com:my-proj/d?credentials_file=",
			},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.arg), func(t *testing.T) {
			got := testComplete(t, tr, "add", tc.arg)
			require.Equal(t, stdDirective, got.result, got.directives)
			require.Equal(t, tc.want, got.values)
		})
	}
}

// TestCompleteAddLocation_BigQuery_EmptyHistory verifies that with no existing
// BigQuery sources, completing "bigquery://" suggests no host (such as localhost),
// and that the shell doesn't complete filenames instead (gh2451).
func TestCompleteAddLocation_BigQuery_EmptyHistory(t *testing.T) {
	tu.Chdir(t, tu.TempDir(t))
	got := testComplete(t, nil, "add", "bigquery://")
	require.Equal(t, stdDirective|cobra.ShellCompDirectiveNoFileComp, got.result, got.directives)
	require.Empty(t, got.values)
}

// TestCmdAdd_BigQueryHelp verifies that the help of sq add covers BigQuery.
func TestCmdAdd_BigQueryHelp(t *testing.T) {
	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("help", "add", "--all"))
	out := tr.Out.String()
	require.Contains(t, out, "  bigquery   Google BigQuery (beta)\n")
	require.Contains(t, out, "$ sq add 'bigquery://")
	require.Contains(t, out, "billing_project=")
	require.Contains(t, out, "credentials_file=")
}

// TestCmdDriverLs_BigQuery verifies that sq driver ls lists BigQuery, and that
// the driver is writable.
func TestCmdDriverLs_BigQuery(t *testing.T) {
	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("driver", "ls", "--monochrome"))
	require.Regexp(t, `(?m)^bigquery +BigQuery *$`, tr.Out.String())

	drvr, err := tr.Run.DriverRegistry.DriverFor(drivertype.BigQuery)
	require.NoError(t, err)
	require.False(t, drvr.DriverMetadata().ReadOnly)
}
