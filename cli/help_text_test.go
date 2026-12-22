package cli_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdHelp_color(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv(config.EnvarConfig, tu.TempDir(t))
	t.Setenv(config.EnvarLogEnabled, "false")
	help := func(args string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		err := cli.Execute(t.Context(), nil, &out, &stderr, strings.Fields(args))
		require.NoError(t, err, stderr.String())
		require.Empty(t, stderr.String())
		return out.String()
	}

	pr := output.NewPrinting()
	root := help("help")
	require.Contains(t, root, pr.Header.Sprint("Available Commands:")+"\n  "+pr.Name.Sprint("add")+" ")
	require.Contains(t, root, pr.Muted.Sprint("# Ping a data source.")+"\n  "+
		pr.Muted.Sprint("$")+" "+pr.Name.Sprint("sq")+" ping @sakila_pg")
	require.Contains(t, root, pr.Name.Sprint("-j")+", "+pr.Name.Sprint("--json")+pr.Muted.Sprint("[=true|false]"))
	require.Contains(t, root, pr.Name.Sprint("--format.decimal")+pr.Muted.Sprint(" string"))
	require.Contains(t, root, "Specify output format"+pr.Hint.Sprint(" (default \"text\")"))
	require.Contains(t, help("inspect --help"), pr.Header.Sprint("Global Flags:"))
	require.Contains(t, help("config set conn.max-open --help --theme default"),
		pr.Name.Sprint("sq")+" config set conn.max-open 0")

	for _, args := range []string{
		"help", "--help", "inspect --help", "help config theme", "config theme",
		"config set conn.max-open --help", "completion bash --help", "help --format text",
		"inspect --jsonschema --help", "jsonschema",
	} {
		colored := help(args)
		require.Contains(t, colored, pr.Header.Sprint("Usage:"), args)
		mono := help(args + " -M")
		require.NotContains(t, mono, "\x1b", args)
		require.Equal(t, mono, string(colorz.Strip([]byte(colored))), args)
	}

	require.Equal(t, root, help("--help"))
	require.Equal(t, help("help inspect"), help("inspect --help"))
	require.Equal(t, help("help config theme"), help("config theme --help"))
	plain := help("help -M")
	t.Setenv("NO_COLOR", "1")
	require.Equal(t, plain, help("help"))
	require.Equal(t, plain, help("--help"))
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	require.Equal(t, plain, help("--help"))
}

func TestCmdHelp_theme(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("COLORFGBG", "")
	t.Setenv(config.EnvarConfig, tu.TempDir(t))
	for _, args := range []string{"help", "--help", "help inspect", "inspect --help"} {
		tr := testrun.New(t.Context(), t, nil).Hush().UseColorEnv()
		writeUserTheme(t, tr, "mine", "styles:\n  header: { fg: red }\n")
		tr.Run.Config.Options[cli.OptTheme.Key()] = "mine"
		tr.Run.Config.Options[cli.OptFormat.Key()] = "raw"
		require.NoError(t, tr.Exec(strings.Fields(args)...))
		require.Contains(t, tr.Out.String(), "\x1b[31mUsage:", args)
	}

	for _, args := range []string{"--help", "help", "help --format text", "inspect --jsonschema --help"} {
		tr := testrun.New(t.Context(), t, nil).Hush().UseColorEnv()
		require.NoError(t, tr.Exec(strings.Fields(args+" --theme contrast")...))
		require.Contains(t, tr.Out.String(), "\x1b[1;4;94mUsage:", args)

		tr = testrun.New(t.Context(), t, nil).Hush().UseColorEnv()
		require.ErrorContains(t, tr.Exec(strings.Fields(args+" --theme nosuch -M")...), "theme nosuch: not found")
		require.Empty(t, tr.Out.String())
	}
}

func TestCmdHelp_early(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	t.Setenv(config.EnvarLogEnabled, "false")
	dest := filepath.Join(dir, "out")
	var out, stderr bytes.Buffer
	require.NoError(t, cli.Execute(t.Context(), nil, &out, &stderr,
		[]string{"--help", "--input", filepath.Join(dir, "missing"), "--output", dest}))
	require.Contains(t, out.String(), "\x1b[")
	require.NoFileExists(t, dest)

	for _, args := range []string{"help", "--help", "help --format text"} {
		err := cli.Execute(t.Context(), nil, shortSchemaWriter{}, &stderr, strings.Fields(args))
		require.ErrorIs(t, err, io.ErrShortWrite, args)
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "sq.yml"), []byte("invalid: [\n"), 0o600))
	out.Reset()
	require.NoError(t, cli.Execute(t.Context(), nil, &out, &stderr, []string{"help", "inspect", "--format", "text"}))
	require.Contains(t, out.String(), "\x1b[")
}

func TestCmdHelp_invalidThemeName(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	tr := testrun.New(t.Context(), t, nil).Hush().UseColorEnv()
	err := tr.Exec("inspect", "--help", "--theme", "bad.yml", "-M", "--error.format=json")
	require.ErrorContains(t, err, "is a file name")
	require.Empty(t, tr.Out.String())
	require.JSONEq(t, `{"error":"\"bad.yml\" is a file name, not a theme name"}`, tr.ErrOut.String())
}
