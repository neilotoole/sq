package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/schemagen"
)

func inspectContract(t *testing.T, mode string) schemagen.Contract {
	t.Helper()
	contracts, err := OutputContracts()
	require.NoError(t, err)
	for _, c := range contracts {
		if c.Command == "inspect" && c.Mode == mode {
			return c
		}
	}
	t.Fatalf("missing inspect contract for %s", mode)
	return schemagen.Contract{}
}

func TestJSONSchemaDiscovery(t *testing.T) {
	all, err := OutputContracts()
	require.NoError(t, err)
	var paths []string
	for _, c := range all {
		paths = append(paths, c.Path())
		var warnings bytes.Buffer
		_, err = c.Schema("dev", &warnings)
		require.NoError(t, err)
		require.NotContains(t, warnings.String(), "unused JSON Schema definition", c.Path())
	}
	require.Equal(t, []string{
		"cmd/add/add.schema.json",
		"cmd/cache/cache-location.schema.json",
		"cmd/cache/cache-stat.schema.json",
		"cmd/config/config-get.schema.json",
		"cmd/config/config-location.schema.json",
		"cmd/config/config-ls.schema.json",
		"cmd/config/config-theme-ls.schema.json",
		"cmd/config/config-theme-show.schema.json",
		"cmd/driver/driver-ls.schema.json",
		"cmd/group/group.schema.json",
		"cmd/help/help.schema.json",
		"cmd/inspect/inspect--catalogs.schema.json",
		"cmd/inspect/inspect--dbprops.schema.json",
		"cmd/inspect/inspect--overview.schema.json",
		"cmd/inspect/inspect--schemata.schema.json",
		"cmd/inspect/inspect--source.schema.json",
		"cmd/inspect/inspect--table.schema.json",
		"cmd/ls/ls--group.schema.json",
		"cmd/ls/ls.schema.json",
		"cmd/mv/mv--group.schema.json",
		"cmd/mv/mv--source.schema.json",
		"cmd/rm/rm.schema.json",
		"cmd/src/src.schema.json",
		"cmd/tbl/tbl-copy.schema.json",
		"cmd/tbl/tbl-truncate.schema.json",
		"cmd/version/version.schema.json",
		"config.schema.json",
		"error.schema.json",
		"theme.schema.json",
	}, paths)
}

func TestConfigOptionSchemaProperties(t *testing.T) {
	contract := srcContracts()[0]
	data, err := contract.Schema("dev", io.Discard)
	require.NoError(t, err)
	var src struct {
		Defs map[string]struct {
			Properties map[string]schemagen.Property
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(data, &src))
	sourceProps := src.Defs["SourceOptions"].Properties
	configProps := configValuesSchema("").Properties
	for _, tc := range []struct {
		key, typ string
		source   bool
	}{
		{"conn.max-open", "integer", true},
		{"conn.max-idle-time", "string", true},
		{"driver.csv.empty-as-null", "boolean", true},
		{"driver.csv.delim", "string", true},
		{"format", "string", false},
		{"tuning.scan-buffer-limit", "string", false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			p, ok := configProps.Get(tc.key)
			require.True(t, ok)
			require.NotEmpty(t, p.Description)
			require.Equal(t, []string{tc.typ, "null"}, p.Extras["type"])
			if tc.source {
				require.Equal(t, schemagen.Property{Type: tc.typ, Description: p.Description}, sourceProps[tc.key])
			} else {
				require.NotContains(t, sourceProps, tc.key)
			}
		})
	}
}

func TestJSONSchemaRegistration(t *testing.T) {
	schemas := make(commandRegistry)
	root := &cobra.Command{Use: "sq"}
	parent := &cobra.Command{Use: "parent"}
	cmd := &cobra.Command{Use: "child", Aliases: []string{"alias"}}
	calls := 0
	declarations := []schemagen.Contract{{Root: schemagen.RootOf[string]()}}
	schemas.add(cmd, func() []schemagen.Contract {
		calls++
		return declarations
	}, nil)
	require.NotNil(t, cmd.Flags().Lookup(flag.JSONSchema))
	parent.AddCommand(cmd)
	root.AddCommand(parent)
	require.Zero(t, calls)

	// Attach parents after registration, and resolve aliases to canonical names.
	found, args, err := root.Find([]string{"parent", "alias"})
	require.NoError(t, err)
	got, err := schemas.lookup(found, args)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, "cmd/parent/parent-child.schema.json", got.Path())
	require.Empty(t, declarations[0].Command)
	require.Nil(t, declarations[0].FieldDocs)
	_, err = schemas.lookup(parent, nil)
	require.ErrorContains(t, err, "no JSON Schema registered")

	// The registration belongs to this tree alone.
	_, other := newCommandTree(&run.Run{Out: io.Discard, ErrOut: io.Discard})
	_, err = other.lookup(cmd, nil)
	require.ErrorContains(t, err, "no JSON Schema registered")
}

func TestJSONSchemaInvalidRegistration(t *testing.T) {
	named := schemagen.Contract{Mode: "first"}
	selectMode := func(*cobra.Command, []string) (string, error) { return "missing", nil }
	for _, tc := range []struct {
		msg      string
		entries  []schemagen.Contract
		selector func(*cobra.Command, []string) (string, error)
	}{
		{"no output contracts", nil, nil},
		{"needs a schema mode selector", []schemagen.Contract{named}, nil},
		{"duplicate JSON Schema mode", []schemagen.Contract{named, named}, selectMode},
		{"no JSON Schema for", []schemagen.Contract{named}, selectMode},
	} {
		schemas := make(commandRegistry)
		cmd := &cobra.Command{Use: "test"}
		schemas.add(cmd, func() []schemagen.Contract { return tc.entries }, tc.selector)
		_, err := schemas.lookup(cmd, nil)
		require.ErrorContains(t, err, tc.msg)
	}
}

func TestJSONSchemaRevision(t *testing.T) {
	t.Parallel()
	all, err := OutputContracts()
	require.NoError(t, err)
	for _, c := range all {
		t.Run(c.Path(), func(t *testing.T) {
			t.Parallel()
			numbered, err := c.Schema("rev1", io.Discard)
			require.NoError(t, err)
			dev, err := c.Schema("dev", io.Discard)
			require.NoError(t, err)
			require.Contains(t, string(numbered), c.URL("rev1"))
			require.Equal(t, strings.Replace(string(numbered), c.URL("rev1"), c.URL("dev"), 1), string(dev))
		})
	}
}
