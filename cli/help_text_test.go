package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
		err := cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(args))
		require.NoError(t, err, stderr.String())
		require.Empty(t, stderr.String())
		return out.String()
	}

	pr := output.NewPrinting()
	// hint returns a default value hint: the value has its type's color,
	// and the attributes of the hint.
	hint := func(style *colorz.Style, value string) string {
		spec := style.Spec()
		spec.Attrs |= pr.Hint.Spec().Attrs
		return pr.Hint.Sprint(" (default ") + colorz.NewStyle(spec).Sprint(value) + pr.Hint.Sprint(")")
	}
	root := help("help")
	require.Contains(t, root, pr.Header.Sprint("Commands:"))
	require.Contains(t, root, pr.Name.Sprint("-j")+", "+pr.Name.Sprint("--json"))
	require.Contains(t, root, pr.Name.Sprint("sq help flags"))
	full := help("help --all")
	require.Contains(t, full, pr.Header.Sprint("Available Commands:")+"\n  "+pr.Name.Sprint("add")+" ")
	require.Contains(t, full, pr.Muted.Sprint("# Ping a data source.")+"\n  "+
		pr.Muted.Sprint("$")+" "+pr.Name.Sprint("sq")+" ping @sakila_pg")
	require.Contains(t, full, pr.Name.Sprint("--format.decimal")+pr.Muted.Sprint(" TYPE"))
	require.Contains(t, full, pr.Header.Sprint("Exit codes:")+"\n  "+pr.Name.Sprint("0")+"    Success")
	require.Contains(t, full, "Specify output format"+hint(pr.String, `"text"`))
	// The default is styled the same when it follows wrapped description text.
	require.Contains(t, full, "values"+hint(pr.String, `"yyyy-mm-dd"`))
	require.Contains(t, full, "Print header row"+hint(pr.Bool, "true"))
	require.Contains(t, full, "for a query"+hint(pr.Number, "10737418240"))
	require.Contains(t, help("help ping --all"), "timeout duration"+hint(pr.Duration, "10s"))
	for line := range strings.Lines(full) {
		if strings.Contains(line, "(default ") {
			require.Regexp(t, `\x1b\[[\d;]*m ?\(default `, line)
		}
	}
	require.Contains(t, help("inspect --help"), pr.Header.Sprint("Inspection flags:"))
	require.Contains(t, help("inspect --help"), pr.Name.Sprint("--output")+pr.Muted.Sprint(" FILE"))
	require.Contains(t, help("help inspect --all"), pr.Header.Sprint("Global flags:"))
	require.Contains(t, help("config set conn.max-open --help --theme default"),
		pr.Name.Sprint("sq")+" config set conn.max-open 0")

	for _, args := range []string{
		"help", "--help", "help --all", "help inspect --all", "inspect --help", "help config theme", "config theme",
		"config set conn.max-open --help", "completion bash --help", "help --format text",
		"inspect --jsonschema --help", "jsonschema",
	} {
		colored := help(args)
		require.Contains(t, colored, pr.Header.Sprint("Usage:"), args)
		mono := help(args + " -M")
		require.NotContains(t, mono, "\x1b", args)
		require.Equal(t, mono, string(colorz.Strip([]byte(colored))), args)
	}

	for _, topic := range []string{"flags", "examples", "inspect flags", "config theme examples"} {
		colored := help("help " + topic)
		require.Contains(t, colored, "\x1b[")
		require.Equal(t, help("help "+topic+" -M"), string(colorz.Strip([]byte(colored))))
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

	// A default value keeps its own attributes, as well as the hint's.
	tr := testrun.New(t.Context(), t, nil).Hush().UseColorEnv()
	writeUserTheme(t, tr, "mine", "styles:\n  number: { fg: red, attrs: [bold] }\n  hint: { attrs: [italic] }\n")
	tr.Run.Config.Options[cli.OptTheme.Key()] = "mine"
	require.NoError(t, tr.Exec("help", "--all"))
	require.Contains(t, tr.Out.String(), "\x1b[1;3;31m10737418240\x1b[")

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
	require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr,
		[]string{"--help", "--input", filepath.Join(dir, "missing"), "--output", dest}))
	require.Contains(t, out.String(), "\x1b[")
	require.NoFileExists(t, dest)

	for _, args := range []string{"help", "--help", "help --format text"} {
		err := cli.Execute(t.Context(), nil, nil, shortSchemaWriter{}, &stderr, strings.Fields(args))
		require.ErrorIs(t, err, io.ErrShortWrite, args)
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "sq.yml"), []byte("invalid: [\n"), 0o600))
	out.Reset()
	require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, []string{"help", "inspect", "--format", "text"}))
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

func TestCmdHelp_overview(t *testing.T) {
	t.Parallel()

	run := func(args ...string) string {
		t.Helper()
		tr := testrun.New(t.Context(), t, nil).Hush()
		require.NoError(t, tr.Exec(append([]string{"help", "-M"}, args...)...))
		return tr.Out.String()
	}

	const exitCodes = `
Exit codes:
  0    Success, including a query that finds no rows
  1    Error. Also, a failed "sq ping", or a difference found by "sq diff"
  2    Any error in "sq diff"
  Any  If sq runs a program that fails, such as an editor, that program's code
`
	overview := run()
	require.LessOrEqual(t, strings.Count(overview, "\n"), 41)
	for line := range strings.Lines(overview) {
		require.LessOrEqual(t, len(strings.TrimSuffix(line, "\n")), 80, line)
	}
	require.Contains(t, overview, "sq [flags] QUERY")
	require.Contains(t, overview, "sq help --all")
	require.Contains(t, overview, "sq help --json")
	require.Contains(t, overview, exitCodes)
	require.NotContains(t, overview, "--debug.pprof")
	require.NotContains(t, overview, "[=true|false]")
	require.Equal(t, overview, run("--all=false"))
	require.Equal(t, overview, run("--format", "text"))

	full := run("--all")
	flags := run("flags")
	examples := run("examples")
	require.Equal(t, full, run("--all", "--format", "text"))
	require.Equal(t, flags, run("flags", "--format", "text"))
	require.Contains(t, full, exitCodes)
	require.Contains(t, full, examples)
	require.Contains(t, full, flags)
	require.Contains(t, examples, "sq tbl copy")
	require.NotContains(t, examples, " flags:")
	require.Contains(t, flags, "--arg NAME VALUE")
	require.Contains(t, flags, "--argjson NAME VALUE")
	require.NotContains(t, flags, "[=true|false]")
	require.NotContains(t, flags, "--input ")

	// Compare with the live command inventory so a new command or flag
	// can't silently disappear from text help.
	var inventory struct {
		Commands map[string]struct {
			Subcommands []string
			Flags       map[string]json.RawMessage
		}
	}
	require.NoError(t, json.Unmarshal([]byte(run("--json")), &inventory))
	require.Contains(t, inventory.Commands["help"].Flags, "all")
	require.NotContains(t, inventory.Commands, "flags")
	require.NotContains(t, inventory.Commands, "examples")
	_, commands, ok := strings.Cut(overview, "Commands:\n")
	require.True(t, ok)
	commands, _, _ = strings.Cut(commands, "\n\n")
	var names []string
	for line := range strings.Lines(commands) {
		names = append(names, strings.Fields(line)[1:]...)
	}
	require.ElementsMatch(t, inventory.Commands["sq"].Subcommands, names)

	label := regexp.MustCompile(`(?m)^  (?:-\w, |    )--([\w.-]+)`)
	for key, cmd := range inventory.Commands {
		page := flags
		if key != "sq" {
			args := append([]string{"help", "--format=text", "-M"}, strings.Fields(key)...)
			var out, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, &out, &stderr, append(args, "flags"))
			require.NoError(t, err, "%s: %s", key, stderr.String())
			page = out.String()
		}
		var printed []string
		require.Contains(t, page, "Boolean flags accept =true or =false.", key)
		for _, match := range label.FindAllStringSubmatch(page, -1) {
			printed = append(printed, match[1])
		}
		var registered []string
		for name := range cmd.Flags {
			registered = append(registered, name)
		}
		require.ElementsMatch(t, registered, printed, key)
	}
}

func TestCmdHelp_textTopics(t *testing.T) {
	t.Parallel()

	for _, arg := range []string{"--json", "--jsonschema", "--format=json"} {
		tr := testrun.New(t.Context(), t, nil).Hush()
		require.ErrorContains(t, tr.Exec("help", "inspect", "--all", arg), "--all requires text help")
		require.Empty(t, tr.Out.String())

		tr = testrun.New(t.Context(), t, nil).Hush()
		require.NoError(t, tr.Exec("help", "inspect", "--all=false", arg))
		require.True(t, json.Valid(tr.Out.Bytes()))
	}

	for _, topic := range []string{"flags", "examples"} {
		for _, arg := range []string{"--all", "--json", "--jsonschema", "unknown"} {
			tr := testrun.New(t.Context(), t, nil).Hush()
			require.Error(t, tr.Exec("help", topic, arg))
			require.Empty(t, tr.Out.String())
		}
		for _, arg := range []string{"--all", "--json", "--jsonschema", "--format=json"} {
			tr := testrun.New(t.Context(), t, nil).Hush()
			require.Error(t, tr.Exec("help", "inspect", topic, arg))
			require.Empty(t, tr.Out.String())
		}
		require.Contains(t, testComplete(t, nil, "help", topic[:2]).stdout, topic)
		require.NotContains(t, testComplete(t, nil, "help", "--json", topic[:2]).stdout, topic)
		require.Contains(t, testComplete(t, nil, "help", "config", "theme", topic[:2]).stdout, topic)
		require.NotContains(t, testComplete(t, nil, "help", "config", "-j", topic[:2]).stdout, topic)
		require.NotContains(t, testComplete(t, nil, "help", "inspect", "--all", topic[:2]).stdout, topic)
	}
}

func TestCmdHelp_subcommands(t *testing.T) {
	t.Parallel()

	run := func(args string) string {
		t.Helper()
		tr := testrun.New(t.Context(), t, nil).Hush()
		require.NoError(t, tr.Exec(strings.Fields(args+" -M")...))
		return tr.Out.String()
	}
	for _, key := range []string{
		"inspect", "explore", "add", "sql", "diff", "config theme", "config keyring migrate", "skill",
	} {
		brief := run("help " + key)
		require.Equal(t, brief, run(key+" --help"), key)
		require.Equal(t, brief, run("help "+key+" --format text"), key)
		require.LessOrEqual(t, strings.Count(brief, "\n"), 34, key)
		require.Contains(t, brief, "sq help "+key+" --all", key)
		require.NotContains(t, brief, "--log.file", key)
		require.NotContains(t, brief, "[=true|false]", key)
		full := run("help " + key + " --all")
		require.Equal(t, full, run("help "+key+" --all --format text"), key)
		flags := run("help " + key + " flags")
		require.Contains(t, flags, "--log.file", key)
		require.Contains(t, full, flags, key)
		require.Contains(t, full, run("help "+key+" examples"), key)
	}

	inspect := run("inspect --help")
	require.Contains(t, inspect, "--overview -v --yaml")
	require.Contains(t, run("help inspect --all"), "table_list")
	require.Contains(t, run("help inspect examples"), "--overview -v --yaml")
	require.Contains(t, inspect, "-C, --catalogs")
	require.NotContains(t, inspect, "--csv")
	require.Less(t, strings.Index(inspect, "Inspection flags:"), strings.Index(inspect, "Output flags:"))
	require.Contains(t, run("sql --help"), "-C, --csv")
	require.Equal(t, run("config theme ls --help"), run("help config theme list"))
	require.Equal(t, run("diff --help"), run("diff --all --help"))
	require.Equal(t, run("config keyring migrate --help"), run("config keyring migrate --all --help"))
	require.Contains(t, run("help skill"), "sq skill [TOPIC|FILE]")
	require.Contains(t, run("help skill"), "sq skill COMMAND")
	require.Contains(t, run("help completion zsh --all"), "compinit")
	require.NotContains(t, run("help add"), "user:pass")
	require.Contains(t, run("help config export"), "credentials")
	require.Contains(t, run("help config set"), "sq config set OPTION --help")
}
