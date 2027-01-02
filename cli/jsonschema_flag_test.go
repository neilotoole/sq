package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/tu"
)

func TestJSONSchemaFlag(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	// Exercise the public CLI entry point, including the decision to skip bootstrap.
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	cfg := filepath.Join(dir, "sq.yml")
	invalid := []byte("invalid: [\n")
	require.NoError(t, os.WriteFile(cfg, invalid, 0o600))

	for _, tc := range []struct {
		path string
		args string
	}{
		{"add/add", "add ./nonexistent.csv --jsonschema"},
		{"add/add", "add ${env:SQ_MISSING_DSN} --handle @db --jsonschema"},
		{"add/add", "add --store keyring -p postgres://demo@localhost/db --jsonschema"},
		{"add/add", "add --driver databricks --store keyring " +
			"token:EXAMPLE@h.cloud.databricks.com:443/sql/1.0/warehouses/abc --jsonschema"},
		{"add/add", "add --driver mydriver foo://h/d --jsonschema"},
		{"mv/mv--source", "mv @old @new --jsonschema"},
		{"mv/mv--source", "mv @old prod --jsonschema"},
		{"mv/mv--source", "mv @old/db / --jsonschema"},
		{"mv/mv--group", "mv prod staging --jsonschema"},
		{"mv/mv--group", "mv prod / --jsonschema"},
		{"rm/rm", "rm @old staging --jsonschema"},
		{"rm/rm", "rm / --verbose --jsonschema"},
		{"driver/driver-ls", "driver ls --jsonschema"},
		{"cache/cache-location", "cache location --jsonschema"},
		{"cache/cache-stat", "cache stat --jsonschema"},
		{"config/config-location", "config location --jsonschema"},
		{"config/config-get", "config get format --jsonschema"},
		{"config/config-ls", "config ls --src @absent --jsonschema"},
		{"config/config-theme-ls", "config theme ls --jsonschema"},
		{"config/config-theme-show", "config theme show --jsonschema missing --mode light"},
		{"tbl/tbl-copy", "tbl copy @absent.actor --jsonschema"},
		{"tbl/tbl-copy", "tbl copy --jsonschema .actor .actor2 --data=false"},
		{"tbl/tbl-truncate", "tbl truncate @absent.actor .film --jsonschema"},
		{"version/version", "version --jsonschema"},
		{"config", "jsonschema config -M"},
		{"error", "jsonschema error -M"},
		{"theme", "jsonschema theme -M"},
		{"help/help", "help --jsonschema"},
		{"help/help", "help driver ls --jsonschema"},
		{"group/group", "group unknown --jsonschema"},
		{"ls/ls", "ls missing --jsonschema"},
		{"ls/ls", "ls --group=false --jsonschema"},
		{"ls/ls--group", "ls -g missing --jsonschema"},
		{"src/src", "src @absent --jsonschema"},
		{"src/src", "src --jsonschema"},
		{"driver/driver-ls", "driver ls -j --compact=false --jsonschema=true"},
		{"inspect/inspect--source", "inspect --jsonschema"},
		{"inspect/inspect--source", "inspect @missing --jsonschema --expand --reveal"},
		{"inspect/inspect--source", "inspect --overview=false --jsonschema -f json"},
		{"inspect/inspect--table", "inspect @sakila/pg.actor --jsonschema --verbose --src.schema foo.bar"},
		{"inspect/inspect--table", "inspect --jsonschema .actor"},
		{"inspect/inspect--overview", "inspect @sakila/pg --overview --jsonschema"},
		{"inspect/inspect--overview", "inspect -OjM --jsonschema -- @missing"},
		{"inspect/inspect--catalogs", "inspect --catalogs --jsonschema"},
		{"inspect/inspect--schemata", "inspect @missing --schemata --jsonschema"},
		{"inspect/inspect--dbprops", "inspect --jsonschema @missing -p"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(tc.args))
			require.NoError(t, err, stderr.String())
			require.Empty(t, stderr.String())
			requireSchemaFile(t, tc.path, out.Bytes())
		})
	}
	data, err := os.ReadFile(cfg)
	require.NoError(t, err)
	require.Equal(t, invalid, data)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
}

func TestJSONSchemaFlagCompact(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	for _, tc := range []struct {
		args  string
		path  string
		force string
		color bool
	}{
		{"jsonschema error -Mc", "error", "1", false},
		{"jsonschema config -Mc", "config", "1", false},
		{"jsonschema theme -Mc", "theme", "1", false},
		{"config theme ls --jsonschema -Mc", "config/config-theme-ls", "1", false},
		{"config theme show --jsonschema -Mc", "config/config-theme-show", "1", false},
		{"driver ls -j --compact --jsonschema", "driver/driver-ls", "", false},
		{"inspect @missing --jsonschema -c", "inspect/inspect--source", "1", true},
		{"inspect @missing.actor -Mc --jsonschema", "inspect/inspect--table", "1", false},
	} {
		t.Run(tc.args, func(t *testing.T) {
			t.Setenv("FORCE_COLOR", tc.force)
			var out, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(tc.args))
			require.NoError(t, err, stderr.String())
			require.Empty(t, stderr.String())
			require.Equal(t, tc.color, bytes.Contains(out.Bytes(), []byte("\x1b[")))

			var want bytes.Buffer
			require.NoError(t, json.Compact(&want, schemaFile(t, tc.path)))
			require.Equal(t, want.String()+"\n", string(colorz.Strip(out.Bytes())))
		})
	}

	var out, stderr bytes.Buffer
	err := cli.Execute(t.Context(), nil, nil, &out, &stderr, []string{"inspect", "invalid", "--jsonschema", "-Mc"})
	require.ErrorContains(t, err, "invalid input")
	require.Empty(t, out.String())
	require.True(t, json.Valid(stderr.Bytes()))
	require.Equal(t, 1, bytes.Count(stderr.Bytes(), []byte("\n")))
}

func TestJSONSchemaVerboseErrors(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	for _, args := range []string{
		"inspect invalid --jsonschema --error.format=json",
		"help missing --json",
		"jsonschema error extra",
	} {
		for _, verbose := range []bool{false, true} {
			argv := strings.Fields(args)
			if verbose {
				argv = append(argv, "--verbose")
			}
			var out, stderr bytes.Buffer
			require.Error(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, argv))
			require.Empty(t, out.String())
			var detail struct {
				Error string
				Stack []json.RawMessage
			}
			require.NoError(t, json.Unmarshal(stderr.Bytes(), &detail))
			require.NotEmpty(t, detail.Error)
			require.Equal(t, verbose, len(detail.Stack) > 0, "args %v", argv)
		}
	}
}

func TestJSONSchemaFlagColor(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	for _, tc := range []struct {
		args  string
		path  string
		color bool
	}{
		{"driver ls --jsonschema", "driver/driver-ls", true},
		{"driver ls -M --jsonschema", "driver/driver-ls", false},
		{"inspect @missing --jsonschema", "inspect/inspect--source", true},
		{"inspect @missing.actor --jsonschema --monochrome", "inspect/inspect--table", false},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(tc.args))
			require.NoError(t, err, stderr.String())
			require.Empty(t, stderr.String())
			require.Equal(t, tc.color, bytes.Contains(out.Bytes(), []byte("\x1b[")))
			requireSchemaFile(t, tc.path, colorz.Strip(out.Bytes()))
		})
	}

	t.Setenv("NO_COLOR", "1")
	var out, stderr bytes.Buffer
	require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, []string{"driver", "ls", "--jsonschema"}))
	requireSchemaFile(t, "driver/driver-ls", out.Bytes())
}

func schemaTestPath(name string) string {
	if strings.Contains(name, "/") {
		name = "cmd/" + name
	}
	return filepath.Join(proj.Dir(), "jsonschema", name+".schema.json")
}

func TestJSONSchemaGlobal(t *testing.T) {
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	t.Setenv("FORCE_COLOR", "")
	for _, args := range []string{"jsonschema", "jsonschema --help", "jsonschema error --help"} {
		var out, stderr bytes.Buffer
		require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(args)))
		require.Contains(t, out.String(), "sq jsonschema error")
		require.Empty(t, stderr.String())
	}
	for _, args := range []string{
		"jsonschema config extra", "jsonschema config --jsonschema",
		"jsonschema theme extra", "jsonschema theme --jsonschema", "jsonschema unknown",
		"jsonschema error extra", "jsonschema error --jsonschema",
	} {
		var out, stderr bytes.Buffer
		require.Error(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(args)), args)
		require.Empty(t, out.String())
		require.True(t, json.Valid(stderr.Bytes()), stderr.String())
	}
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func schemaFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(schemaTestPath(path))
	require.NoError(t, err)
	return data
}

func requireSchemaFile(t *testing.T, path string, got []byte) {
	t.Helper()
	require.Equal(t, string(schemaFile(t, path)), string(got))
}

func TestJSONSchemaFlagValidation(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	for _, tc := range []struct{ args, message string }{
		{"add", "accepts 1"},
		{"add ./demo.db --handle bad", "invalid handle"},
		{"add ./demo.db --handle @in", "handle reserved"},
		{"add ./demo.db --store unsupported", "invalid --store"},
		{"add ./demo.db --store keyring", "requires a password"},
		{"add postgres://localhost/db --store keyring", "requires a password"},
		{"add op://vault/item --store inline", "placeholder"},
		{"add ${env:BAD", "parse placeholders"},
		{
			"add jdbc:databricks://h.cloud.databricks.com:443;httpPath=/sql/1.0/warehouses/abc;" +
				"UID=token;PWD=${env:P};ConnCatalog=${bad",
			"parse placeholders",
		},
		{"mv @one", "accepts 2"},
		{"mv @one @active", "handle reserved"},
		{"mv @one @stdin/archive", "handle reserved"},
		{"mv @one stdin", "handle reserved for system use: @stdin/one"},
		{"mv @prod/one in/x", "handle reserved for system use: @in/x/one"},
		{"mv prod stdin/archive", "handle reserved"},
		{"mv @prod/active /", "handle reserved for system use: @active"},
		{"mv @bad-name @new", "first arg"},
		{"mv @old bad-name", "second arg"},
		{"mv old @new", "cannot move group"},
		{"mv / new", "cannot rename root group"},
		{"rm", "requires at least 1"},
		{"rm @good @bad-name", "invalid arg"},
		{"rm @old --yaml", "incompatible"},
		{"inspect invalid", "invalid input"},
		{"inspect @x.", "invalid input"},
		{"inspect @x @y", "at most 1"},
		{"driver ls @x", "unknown command"},
		{"inspect @x.actor --overview", "not valid when inspecting a table"},
		{"inspect .actor -p", "not valid when inspecting a table"},
		{"inspect --catalogs --schemata", "none of the others"},
		{"inspect -hH", "none of the others"},
		{"inspect --unknown", "unknown flag"},
		{"inspect --src.schema=", "schema is empty"},
		{"inspect --src.schema foo.bar.baz", "invalid active schema"},
		{"inspect --format invalid", "unknown output format"},
		{"inspect -f yaml", "requires JSON"},
		{"inspect -j --format text", "requires JSON"},
		{"inspect -j --yaml", "incompatible"},
		{"inspect --html", "incompatible"},
		{"driver ls -t", "incompatible"},
		{"ping", "unknown flag"},
		{"tbl copy", "one or two table args"},
		{"tbl copy .a .b .c", "one or two table args"},
		{"tbl copy @sakila", "arg[0] {@sakila} doesn't specify a table"},
		{"tbl copy .actor bad-name", "invalid"},
		{"tbl copy .actor --text", "incompatible"},
		{"tbl truncate", "invalid args"},
		{"tbl truncate .actor @sakila", "arg[1] {@sakila} doesn't specify a table"},
		{"tbl drop .actor", "unknown flag"},
		{"ls @invalid", "invalid"},
		{"help unknown", "unknown help topic"},
		{"help driver ls extra", "unknown help topic"},
		{"version extra", "unknown command"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, &out, &stderr, append(strings.Fields(tc.args), "--jsonschema"))
			require.ErrorContains(t, err, tc.message)
			require.Empty(t, out.String())
			require.True(t, json.Valid(stderr.Bytes()), stderr.String())
			require.Contains(t, stderr.String(), tc.message)
		})
	}
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestJSONSchemaFlagNoIO(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	dir := tu.TempDir(t)
	dest := filepath.Join(dir, "output")
	require.NoError(t, os.WriteFile(dest, []byte("keep"), 0o600))
	stdin, err := os.Open(dest)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, stdin.Close()) })

	args := []string{
		"--config", filepath.Join(dir, "config"), "inspect", "--jsonschema",
		"--log", "--log.file", filepath.Join(dir, "log"),
	}
	var out, stderr bytes.Buffer
	require.NoError(t, cli.Execute(t.Context(), nil, stdin, &out, &stderr, args))
	requireSchemaFile(t, "inspect/inspect--source", out.Bytes())
	// Even add -p must not consume a password, create a file or open a keyring.
	for _, addArgs := range [][]string{
		{"add", "--password", "--store", "keyring", "postgres://user@localhost/demo"},
		{"add", "--driver", "sqlite3", filepath.Join(dir, "new.db")},
		{"add", "--store", "keyring", "--driver", "duckdb", "./x.duckdb?s3_secret_access_key=hunter2"},
		{"add", "--store", "keyring", "sqlite3:./x.db?_auth_pass=hunter2"},
		{"add", "--store", "keyring", "postgres://alice:hunter2@h1:5432,h2/sakila"},
	} {
		out.Reset()
		addArgs = append(addArgs, "--config", filepath.Join(dir, "config"), "--jsonschema")
		require.NoError(t, cli.Execute(t.Context(), nil, stdin, &out, &stderr, addArgs))
		requireSchemaFile(t, "add/add", out.Bytes())
	}
	pos, err := stdin.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.Zero(t, pos)
	require.NoError(t, cli.Execute(t.Context(), nil, nil, io.Discard, &stderr,
		append(args, "--input", filepath.Join(dir, "nonexistent"))))
	require.Empty(t, stderr.String())

	out.Reset()
	err = cli.Execute(t.Context(), nil, nil, &out, &stderr, append(args, "-o", dest))
	require.ErrorContains(t, err, "stdout only")
	require.Empty(t, out.String())
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "keep", string(data))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
}

func TestJSONSchemaFlagExecuteWith(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	// No config, drivers, secrets or writers. A normal run would need all of them.
	var out, stderr bytes.Buffer
	var closed, logClosed bool
	ru := &run.Run{
		Stdout: &out, Stderr: &stderr, Cleanup: cleanup.New(),
		LogCloser: func() error { logClosed = true; return nil },
	}
	ru.Cleanup.Add(func() { closed = true })
	require.NoError(t, cli.ExecuteWith(t.Context(), ru, []string{"inspect", "@missing", "--jsonschema", "-O"}))
	requireSchemaFile(t, "inspect/inspect--overview", out.Bytes())
	require.True(t, closed)
	require.True(t, logClosed)
	require.Nil(t, ru.SecretRegistry)
	require.Nil(t, ru.Grips)
	require.Nil(t, ru.Cmd)
}

type shortSchemaWriter struct{}

func (shortSchemaWriter) Write([]byte) (int, error) { return 1, nil }

func TestJSONSchemaFlagWriteError(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	for _, force := range []string{"0", "1"} {
		t.Setenv("FORCE_COLOR", force)
		for _, args := range [][]string{{"driver", "ls", "--jsonschema"}, {"help", "--json"}} {
			t.Run(strings.Join(args, " ")+"/color="+force, func(t *testing.T) {
				var stderr bytes.Buffer
				err := cli.Execute(t.Context(), nil, nil, shortSchemaWriter{}, &stderr, args)
				require.ErrorIs(t, err, io.ErrShortWrite)
				require.Equal(t, force == "1", bytes.Contains(stderr.Bytes(), []byte("\x1b[")))
				require.True(t, json.Valid(colorz.Strip(stderr.Bytes())))
			})
		}
	}
}

func TestJSONSchemaFlagPosition(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	for _, args := range []string{
		"--jsonschema driver ls",
		"--jsonschema inspect",
		"driver --jsonschema ls",
		"--jsonschema=true driver ls",
		"--jsonschema=true inspect",
		"driver --jsonschema=true ls",
		"--config driver --jsonschema driver ls",
		"--jsonschema=false rm @src",
	} {
		t.Run(args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(args))
			require.ErrorContains(t, err, "after the full command path")
			require.Empty(t, out.String())
			require.True(t, json.Valid(stderr.Bytes()), stderr.String())
		})
	}

	// Both forms of a global flag value must be ignored for placement.
	for _, args := range []string{
		"--config --jsonschema driver ls --jsonschema",
		"driver --config=--jsonschema ls --jsonschema=true",
		"--config driver driver -M ls --jsonschema",
	} {
		var out, stderr bytes.Buffer
		require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(args)))
		requireSchemaFile(t, "driver/driver-ls", out.Bytes())
		require.Empty(t, stderr.String())
	}
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestDiscoveryErrorRouting(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	for _, line := range []string{
		"--arg bad-name help $x --error.format=text",
		"@a.b --arg jsonschema",
		"--arg bad-name --jsonschema $x",
		"inspect --jsonschema=false --bogus",
		"inspect --jsonschema=true --jsonschema=false --bogus",
		"inspect --jsonschema --bogus --jsonschema=0",
		"inspect --bogus --jsonschema=0",
		"inspect --src.schema --jsonschema --bogus",
		"inspect --bogus -- --jsonschema",
	} {
		t.Run(line, func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush()
			require.Error(t, tr.Exec(strings.Fields(line)...))
			require.Empty(t, tr.Out.String())
			require.True(t, strings.HasPrefix(tr.ErrOut.String(), "sq: "), tr.ErrOut.String())
		})
	}

	// An invalid config would mask these errors if preview ran the bootstrap.
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	cfg := filepath.Join(dir, "sq.yml")
	require.NoError(t, os.WriteFile(cfg, []byte("invalid: ["), 0o600))
	for _, line := range []string{
		"rm @x --bogus --jsonschema",
		"rm @x --jsonschema=false --bogus --jsonschema=true",
		"rm @x --jsonschema --bogus -- --jsonschema=false",
		"inspect --jsonschema --src.schema --jsonschema=false --bogus",
		"rm @x --jsonschema=invalid --jsonschema=false",
		"rm @x --jsonschema=invalid",
	} {
		t.Run(line, func(t *testing.T) {
			var out, stderr bytes.Buffer
			require.Error(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(line)))
			require.Empty(t, out.String())
			require.True(t, json.Valid(stderr.Bytes()), stderr.String())
			require.NotContains(t, stderr.String(), "sq.yml")
		})
	}
}

func TestJSONSchemaFlagParsing(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil).Hush()
	require.NoError(t, tr.Exec("driver", "ls", "--jsonschema=false", "-j"))
	var drivers []any
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &drivers))
	require.NotEmpty(t, drivers)

	tr = tr.Reset().Hush()
	require.NoError(t, tr.Exec("inspect", "--jsonschema", "--help"))
	require.Contains(t, tr.Out.String(), "--jsonschema")
	require.NotContains(t, tr.Out.String(), `"$schema"`)

	tr = tr.Reset().Hush()
	require.ErrorContains(t, tr.Exec("inspect", "--", "--jsonschema"), "invalid input")
	tr = tr.Reset().Hush()
	require.ErrorContains(t, tr.Exec("inspect", "@missing", "--src.schema", "--jsonschema"), "@missing")
	tr = tr.Reset().Hush()
	require.NoError(t, tr.Exec("--arg", "label", "--jsonschema", "$label", "-j"))
	require.Contains(t, tr.Out.String(), "--jsonschema")
	for _, fm := range []string{"text", "table"} {
		tr = tr.Reset().Hush()
		require.ErrorContains(t, tr.Exec("inspect", "invalid", "--jsonschema", "--error.format="+fm), "invalid input")
		require.Contains(t, tr.ErrOut.String(), "sq: invalid input")
	}
}

// TestJSONSchemaDiscoveryTheme checks that JSON Schema and JSON help output,
// which is written before config is loaded, uses a theme named by --theme,
// including a user theme and its json scope, and that a theme that can't be
// loaded fails the command, as it does for any other command.
func TestJSONSchemaDiscoveryTheme(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")
	dir := tu.TempDir(t)
	t.Setenv(config.EnvarConfig, dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "themes"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "themes", "red.yml"),
		[]byte("styles:\n  json.key: { fg: \"#ff0000\" }\n"), 0o600))
	const red = "\x1b[38;2;255;0;0m"

	for _, args := range []string{"driver ls --jsonschema", "help --json", "jsonschema error"} {
		t.Run(args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(args)), stderr.String())
			require.NotContains(t, out.String(), red)

			out.Reset()
			require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr,
				strings.Fields(args+" --theme red")), stderr.String())
			require.Contains(t, out.String(), red)
		})
	}

	t.Run("error output", func(t *testing.T) {
		var out, stderr bytes.Buffer
		err := cli.Execute(t.Context(), nil, nil, &out, &stderr,
			strings.Fields("driver ls --jsonschema --theme red extra"))
		require.Error(t, err)
		require.Contains(t, stderr.String(), red)
	})

	t.Run("config flag", func(t *testing.T) {
		// --config wins over the envar, and an empty --config counts as unset.
		other := tu.TempDir(t)
		require.NoError(t, os.MkdirAll(filepath.Join(other, "themes"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(other, "themes", "other.yml"),
			[]byte("styles:\n  json.key: { fg: \"#ff0000\" }\n"), 0o600))
		for _, args := range [][]string{
			{"driver", "ls", "--jsonschema", "--config", other, "--theme", "other"},
			{"driver", "ls", "--jsonschema", "--config", "", "--theme", "red"},
		} {
			var out, stderr bytes.Buffer
			require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr, args), stderr.String())
			require.Contains(t, out.String(), red)
		}
	})

	t.Run("background", func(t *testing.T) {
		// The terminal isn't queried: COLORFGBG decides, defaulting to dark.
		require.NoError(t, os.WriteFile(filepath.Join(dir, "themes", "bg.yml"), []byte(
			"dark:\n  styles:\n    json.key: { fg: \"#ff0000\" }\n"+
				"light:\n  styles:\n    json.key: { fg: \"#0000ff\" }\n",
		), 0o600))
		const blue = "\x1b[38;2;0;0;255m"
		for _, tc := range []struct{ colorfgbg, want string }{{"", red}, {"0;15", blue}, {"15;0", red}} {
			t.Setenv("COLORFGBG", tc.colorfgbg)
			var out, stderr bytes.Buffer
			require.NoError(t, cli.Execute(t.Context(), nil, nil, &out, &stderr,
				strings.Fields("driver ls --jsonschema --theme bg")), stderr.String())
			require.Contains(t, out.String(), tc.want, "COLORFGBG=%q", tc.colorfgbg)
		}
	})

	for _, args := range []string{
		"driver ls --jsonschema --theme nosuch",
		"help --json --theme nosuch -M",
		"jsonschema error --theme nosuch",
	} {
		t.Run(args, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, nil, &out, &stderr, strings.Fields(args))
			require.Error(t, err)
			require.Empty(t, out.String())
			require.Contains(t, stderr.String(), "theme nosuch: not found")
		})
	}
}
