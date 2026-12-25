package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/schematest"
	"github.com/neilotoole/sq/testh/tu"
)

func TestJSONSchema(t *testing.T) {
	tu.SkipShort(t, true)
	bin := filepath.Join(tu.TempDir(t), "jsonschemer")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	// Reuse the SQLite build from the parent test in make and CI.
	args := []string{"build", "-o", bin}
	if tags := os.Getenv("BUILD_TAGS"); tags != "" {
		args = append(args, "-tags", tags)
	}
	cmd := exec.CommandContext(t.Context(), "go", append(args, ".")...)
	cmd.Dir = filepath.Join(proj.Dir(), "tools", "jsonschemer")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	v := outputValidator{bin, schematest.Sourcemeta(t, proj.Dir())}
	t.Run("error", func(t *testing.T) {
		t.Setenv(config.EnvarConfig, tu.TempDir(t))
		for _, args := range [][]string{
			{"add"},
			{"src", "bad"},
			{"group", "@bad"},
			{"ls", "@bad"},
			{"rm", "@bad!"},
			{"inspect", "@missing"},
			{"inspect", "@missing", "--verbose"},
			{".actor | )"},
			{"inspect", "invalid", "--jsonschema"},
		} {
			var stdout, stderr bytes.Buffer
			args = append([]string{"-M", "--error.format=json"}, args...)
			require.Error(t, cli.Execute(t.Context(), nil, &stdout, &stderr, args))
			require.Empty(t, stdout.String())
			v.validate(t, "error", stderr.Bytes())
		}
	})
	t.Run("discovery", func(t *testing.T) {
		for _, tc := range []struct {
			schema string
			args   []string
		}{
			{"help/help", []string{"help"}},
			{"help/help", []string{"help", "inspect"}},
			{"help/help", []string{"help", "driver", "ls"}},
			{"cache/cache-location", []string{"cache", "location"}},
			{"cache/cache-stat", []string{"cache", "stat"}},
			{"config/config-location", []string{"config", "location"}},
			{"version/version", []string{"version"}},
			{"group/group", []string{"group"}},
			{"ls/ls", []string{"ls"}},
			{"ls/ls--group", []string{"ls", "--group"}},
			{"src/src", []string{"src"}},
		} {
			t.Run(tc.schema, func(t *testing.T) {
				tr := testrun.New(t.Context(), t, nil).Hush()
				args := append(slices.Clone(tc.args), "-jM")
				require.NoError(t, tr.Exec(args...))
				v.validate(t, tc.schema, tr.Out.Bytes())
				if tc.schema == "src/src" || tc.schema == "group/group" || tc.args[0] == "ls" {
					tr = testrun.New(t.Context(), t, nil).Hush().Add(source.Source{
						Handle: "@a/b/c", Type: drivertype.SQLite, Location: "sqlite3:///tmp/example.db",
					})
					require.NoError(t, tr.Exec(args...))
					v.validate(t, tc.schema, tr.Out.Bytes())
				}
			})
		}
	})
	t.Run("source-options", func(t *testing.T) {
		testSourceOptions(t, v)
	})
	t.Run("source-management", func(t *testing.T) {
		tr := testrun.New(t.Context(), t, nil).Hush()
		run := func(schema string, args ...string) {
			t.Helper()
			args = append(args, "-jM")
			require.NoError(t, tr.Exec(args...))
			v.validate(t, schema, tr.Out.Bytes())
			tr.Reset()
		}
		run("add/add", "add", "--handle", "@old", "--driver", "sqlite3", "--skip-verify",
			filepath.Join(tu.TempDir(t), "sample.db"))
		run("mv/mv--source", "mv", "@old", "@new")
		run("mv/mv--source", "mv", "@new", "staging")
		run("mv/mv--group", "mv", "staging", "prod")
		run("rm/rm", "rm", "prod", "--compact")
		run("rm/rm", "rm", "/")
	})
	t.Run("driver-ls", func(t *testing.T) {
		for _, opts := range [][]string{nil, {"--verbose"}, {"--compact"}} {
			tr := testrun.New(context.Background(), t, nil).Hush()
			require.NoError(t, tr.Exec(append([]string{"driver", "ls", "--json", "-M"}, opts...)...))
			require.NotContains(t, tr.Out.String(), `"read_only"`)
			v.validate(t, "driver/driver-ls", tr.Out.Bytes())
		}
	})
	t.Run("config-options", func(t *testing.T) { testConfigOptionSchemas(t, v) })
	t.Run("config-theme", func(t *testing.T) { testConfigThemeOutputSchemas(t, v) })
	for _, h := range append(sakila.AllHandles(), sakila.CSVActor, sakila.TSVActor) {
		t.Run(h, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(h)
			table := "actor"
			if h == sakila.CSVActor || h == sakila.TSVActor {
				table = source.MonotableName
			}
			for _, mode := range []string{"source", "table", "overview", "dbprops", "catalogs", "schemata"} {
				t.Run(mode, func(t *testing.T) {
					target := h
					if mode == "table" {
						target += "." + table
					}
					args := []string{"inspect", target, "-M", "--json", "--verbose=false"}
					if mode != "table" && mode != "source" {
						args = append(args, "--"+mode)
					}
					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
					err := tr.Exec(args...)
					withoutCatalogs := []string{sakila.SL3, sakila.RQ, sakila.CSVActor, sakila.TSVActor, sakila.XLSX}
					if mode == "catalogs" && slices.Contains(withoutCatalogs, h) {
						require.ErrorContains(t, err, "catalog")
						return
					}
					require.NoError(t, err)
					v.validate(t, "inspect/inspect--"+mode, tr.Out.Bytes())
					if mode == "overview" || mode == "source" {
						var fields map[string]any
						require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &fields))
						require.NotContains(t, fields, "db_properties")
					}
				})
			}
			if h == sakila.SL3 {
				tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
				require.NoError(t, tr.Exec("inspect", h, "-M", "--format", "json", "--compact", "--verbose"))
				require.Contains(t, tr.Out.String(), `"db_properties"`)
				v.validate(t, "inspect/inspect--source", tr.Out.Bytes())
			}
		})
	}
	t.Run("empty-source", func(t *testing.T) {
		th := testh.New(t)
		src := source.Source{Handle: "@empty", Type: drivertype.SQLite, Location: "sqlite3://" + tu.TempFile(t, "empty.db")}
		_, err := th.OpenDB(&src).ExecContext(th.Context, "CREATE TABLE empty(x); DROP TABLE empty")
		require.NoError(t, err)
		tr := testrun.New(th.Context, t, nil).Hush().Add(src)
		require.NoError(t, tr.Exec("inspect", src.Handle, "-jM"))
		var doc map[string]any
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &doc))
		require.Equal(t, []any{}, doc["tables"])
		v.validate(t, "inspect/inspect--source", tr.Out.Bytes())
	})
	t.Run("empty-properties", func(t *testing.T) {
		th := testh.New(t)
		src := source.Source{Handle: "@empty", Type: drivertype.SQLite, Location: "sqlite3://" + tu.TempFile(t, "empty.db")}
		_, err := th.OpenDB(&src).ExecContext(th.Context, "CREATE TABLE pragma_pragma_list(name)")
		require.NoError(t, err)
		tr := testrun.New(th.Context, t, nil).Hush().Add(src)
		require.NoError(t, tr.Exec("inspect", src.Handle, "--dbprops", "-jM"))
		require.JSONEq(t, "{}", tr.Out.String())
		v.validate(t, "inspect/inspect--dbprops", tr.Out.Bytes())
	})
	t.Run("zero-columns", func(t *testing.T) { checkZeroColumns(t, v) })
}

func checkZeroColumns(t *testing.T, v outputValidator) {
	t.Helper()
	th, src, _, _, db := testh.NewWith(t, sakila.Pg)
	schema := stringz.UniqTableName("schema_test")
	const name = "empty_table"
	_, err := db.ExecContext(th.Context, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	defer func() {
		_, dropErr := db.ExecContext(th.Context, "DROP SCHEMA "+schema)
		require.NoError(t, dropErr)
	}()
	_, err = db.ExecContext(th.Context, "CREATE TABLE "+schema+"."+name+" ()")
	require.NoError(t, err)
	defer func() {
		_, dropErr := db.ExecContext(th.Context, "DROP TABLE "+schema+"."+name)
		require.NoError(t, dropErr)
	}()
	for _, mode := range []string{"source", "table"} {
		tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
		target := src.Handle
		if mode == "table" {
			target += "." + name
		}
		require.NoError(t, tr.Exec("inspect", target, "--src.schema", schema, "-jM"))
		v.validate(t, "inspect/inspect--"+mode, tr.Out.Bytes())
		var doc map[string]any
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &doc))
		if mode == "source" {
			tables := doc["tables"].([]any)
			doc = nil
			for _, item := range tables {
				if item.(map[string]any)["name"] == name {
					doc = item.(map[string]any)
					break
				}
			}
		}
		require.Contains(t, doc, "columns")
		require.Equal(t, []any{}, doc["columns"])
	}
}

// A hand-edited option can be visible for repair even when it violates the
// schema. A valid integer written as a YAML string is normalized on load.
func testSourceOptions(t *testing.T, v outputValidator) {
	t.Helper()
	const configYAML = `collection:
  active.source: '@src'
  sources:
    - handle: '@src'
      driver: sqlite3
      location: sqlite3://test.db
      options:
        conn.max-open: `
	for _, tc := range []struct {
		value, wantJSON string
		valid           bool
	}{
		{"null", "null", false},
		{"nonsense", `"nonsense"`, false},
		{"'7'", "7", true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush()
			file := filepath.Join(tr.Run.ConfigStore.Location(), "sq.yml")
			cfg := []byte(configYAML + tc.value + "\n")
			require.NoError(t, os.WriteFile(file, cfg, 0o600))
			require.NoError(t, tr.Reset().Exec("src", "-jM"))
			var src struct {
				Options map[string]json.RawMessage `json:"options"`
			}
			tr.Bind(&src)
			require.JSONEq(t, tc.wantJSON, string(src.Options["conn.max-open"]))
			onDisk, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, cfg, onDisk)
			if tc.valid {
				v.validate(t, "src/src", tr.Out.Bytes())
				return
			}

			path := schemaTestPath("src/src")
			cmd := exec.CommandContext(t.Context(), v.bin, "validate", path)
			cmd.Stdin = bytes.NewReader(tr.Out.Bytes())
			msg, err := cmd.CombinedOutput()
			require.Error(t, err)
			require.Contains(t, string(msg), "/options/conn.max-open")
			v.check(t, path, tr.Out.Bytes(), false)

			// Saving the configuration drops nulls but refuses invalid values.
			err = tr.Reset().Exec("src", "@src", "-jM")
			if tc.value == "null" {
				require.NoError(t, err)
				require.NoError(t, tr.Reset().Exec("src", "-jM"))
				require.NotContains(t, tr.Out.String(), "conn.max-open")
				v.validate(t, "src/src", tr.Out.Bytes())
			} else {
				require.ErrorContains(t, err, "conn.max-open")
				onDisk, err = os.ReadFile(file)
				require.NoError(t, err)
				require.Equal(t, cfg, onDisk)
			}
		})
	}
}

type outputValidator struct {
	bin   string
	check schematest.Check
}

func (v outputValidator) validate(t *testing.T, name string, data []byte) {
	t.Helper()
	v.checkOutput(t, name, data, true)
}

func (v outputValidator) checkOutput(t *testing.T, name string, data []byte, valid bool) {
	t.Helper()
	path := schemaTestPath(name)
	cmd := exec.CommandContext(t.Context(), v.bin, "validate", path)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	v.check(t, path, data, valid)
	if valid {
		require.NoError(t, err, "%s: %s", name, out)
	} else {
		require.Error(t, err, "accepted by %s: %s", name, data)
		require.Contains(t, string(out), "validation failed")
	}
}
