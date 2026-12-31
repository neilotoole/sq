package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/schematest"
	"github.com/neilotoole/sq/testh/tu"
)

func TestConfigSchema(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	check := schematest.Sourcemeta(t, root)
	path := filepath.Join(root, "jsonschema", "config.schema.json")
	const base = "config.version: v0.54.0\n"
	const sources = base + "collection:\n  sources:\n  - "
	const csv = sources + "handle: '@sales'\n    driver: csv\n    location: /data/sales.csv\n    options:\n"
	for _, tc := range []struct {
		name, doc string
		valid     bool
	}{
		{"minimal", base, true},
		{"old version", "config.version: v0.34.0", true},
		{"development version", "config.version: v0.0.0-dev.3+abc.1", true},
		{"different drivers", base + "options: {driver.csv.delim: tab, driver.mysql.tinyint1-as: int}", true},
		{"stored diff format", base + "options: {diff.data.format: raw}", true},
		{"byte counts", base + "options:\n  tuning.scan-buffer-limit: 4096\n" +
			"  tuning.buffer-spill-limit: 0\n  tuning.output-flush-threshold: 1024", true},
		{"commented defaults", base + "options:\n  #header: true", true},
		{"commented options", csv + "      #ingest.header: false", true},
		{"csv", csv + "      driver.csv.empty-as-null: false", true},
		{"tsv", sources + `{handle: "@g/tsv", driver: tsv, location: /data/orders, options: {driver.csv.delim: tab}}`, true},
		{"custom", sources + `{handle: "@feed", driver: rss, location: feed.xml, options: {ingest.header: true}}`, true},
		{"placeholder", sources + `{handle: "@db", driver: postgres, location: "${env:TEST_DSN}", schema: public}`, true},
		{"keyring", sources +
			`{handle: "@db", driver: mysql, location: "${keyring:demo}", options: {driver.mysql.tinyint1-as: bool}}`, true},
		{"databricks", sources +
			`{handle: "@db", driver: databricks, location: example, options: {driver.databricks.ansi-mode: false}}`, true},
		{"cassandra", sources +
			`{handle: "@db", driver: cassandra, location: example, options: {driver.cassandra.allow-full-scan: true}}`, true},
		{"bigquery", sources +
			`{handle: "@db", driver: bigquery, location: example, options: {driver.bigquery.max-bytes-billed: 0}}`, true},
		{"missing version", "options: {}", false},
		{"invalid version", "config.version: v01.2.3", false},
		{"invalid prerelease", "config.version: v1.2.3-01", false},
		{"unknown field", base + "header: true", false},
		{"unknown option", base + "options: {conn.max-opeen: 3}", false},
		{"wrong type", base + "options: {conn.max-open: '3'}", false},
		{"negative bytes", base + "options: {tuning.scan-buffer-limit: -1}", false},
		{"fractional bytes", base + "options: {tuning.buffer-spill-limit: 1.5}", false},
		{"boolean byte size", base + "options: {tuning.output-flush-threshold: true}", false},
		{"invalid format", base + "options: {format: bogus}", false},
		{"invalid group", base + "collection: {active.group: 'bad//group'}", false},
		{"invalid handle", sources + `{handle: sales, driver: csv, location: test.csv}`, false},
		{"empty driver", sources + `{handle: "@db", driver: "", location: test.csv}`, false},
		{"missing location", sources + `{handle: "@db", driver: csv}`, false},
		{"blank location", sources + `{handle: "@db", driver: csv, location: " "}`, false},
		{"unknown source option", csv + "      ingest.heder: true", false},
		{"base only", csv + "      format: json", false},
		{"base only byte count", csv + "      tuning.scan-buffer-limit: 4096", false},
		{"wrong driver", csv + "      driver.mysql.tinyint1-as: int", false},
		{"wrong value", csv + "      driver.csv.empty-as-null: 0", false},
		{"custom driver scope", sources +
			`{handle: "@x", driver: rss, location: x, options: {driver.csv.delim: tab}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := yaml.YAMLToJSON([]byte(tc.doc))
			require.NoError(t, err)
			checkInstance(t, check, path, input, tc.valid)
		})
	}
}

// Check both sides of every driver condition against the CLI registries.
// A new driver with its own options must not silently get only the common ones.
func TestConfigSchemaSourceOptions(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(root, "jsonschema", "config.schema.json"))
	require.NoError(t, err)
	schema, err := compileSchema(bytes.NewReader(data))
	require.NoError(t, err)
	item := schema.Properties["collection"].Properties["sources"].Items2020

	ru := testrun.New(t.Context(), t, nil).Run
	opts := ru.OptionsRegistry.Opts()
	// Use the YAML representation of defaults such as durations and byte sizes.
	defaults := options.Options{}
	for _, opt := range opts {
		defaults[opt.Key()] = opt.DefaultAny()
	}
	raw, err := ioz.MarshalYAML(defaults)
	require.NoError(t, err)
	input, err := yaml.YAMLToJSON(raw)
	require.NoError(t, err)
	var values map[string]any
	require.NoError(t, json.Unmarshal(input, &values))

	drivers := ru.DriverRegistry.DriversMetadata()
	require.NotEmpty(t, drivers)
	for _, md := range drivers {
		t.Run(string(md.Type), func(t *testing.T) {
			src := map[string]any{"handle": "@data", "driver": string(md.Type), "location": "example"}
			for _, opt := range opts {
				key := opt.Key()
				src["options"] = map[string]any{key: values[key]}
				allowed := opt.HasTag(options.TagSource) &&
					(!strings.HasPrefix(key, "driver.") || opt.HasTag(string(md.Type)))
				if allowed {
					require.NoError(t, item.Validate(src), key)
				} else {
					require.Error(t, item.Validate(src), key)
				}
			}
		})
	}
}

func TestSavedConfigSchema(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	check := schematest.Sourcemeta(t, root)
	schema := filepath.Join(root, "jsonschema", "config.schema.json")
	reg := &options.Registry{}
	cli.RegisterDefaultOpts(reg)
	store := &yamlstore.Store{Path: filepath.Join(tu.TempDir(t), "sq.yml"), OptionsRegistry: reg}
	cfg := config.New()
	save := func() {
		t.Helper()
		require.NoError(t, store.Save(t.Context(), cfg))
		data, readErr := os.ReadFile(store.Path)
		require.NoError(t, readErr)
		input, convertErr := yaml.YAMLToJSON(data)
		require.NoError(t, convertErr)
		checkInstance(t, check, schema, input, true)
	}
	save()
	// The schema leaves out the hidden options.
	for _, opt := range reg.VisibleOpts(nil) {
		cfg.Options[opt.Key()] = opt.DefaultAny()
	}
	require.NoError(t, cfg.Collection.Add(&source.Source{
		Handle: "@work/orders", Location: location.Parse(drivertype.CSV, "/data/orders.csv"),
		Options: options.Options{"ingest.header": false, "conn.max-open": 0},
	}))
	save()
}

// Select the same fragments as the editor without fetching a remote schema.
// Keep $defs at the document root so nested references still resolve.
func TestConfigEditorSchemas(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(root, "jsonschema", "config.schema.json"))
	require.NoError(t, err)
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &doc))
	check := schematest.Sourcemeta(t, root)
	for _, tc := range []struct {
		name, valid, invalid string
	}{
		{
			"Options", "format: json\nconn.max-open: 0\ntuning.scan-buffer-limit: 4096\ntuning.buffer-spill-limit: 4KB",
			"options: {format: json}",
		},
		{
			"Source", "handle: '@db'\ndriver: csv\nlocation: file.csv\noptions:\n  #ingest.header: true",
			"handle: '@db'\ndriver: mysql\nlocation: example\noptions:\n  driver.csv.delim: tab",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema, marshalErr := json.Marshal(map[string]any{
				"$schema": doc["$schema"], "$defs": doc["$defs"], "$ref": "#/$defs/" + tc.name,
			})
			require.NoError(t, marshalErr)
			path := filepath.Join(tu.TempDir(t), "edit.schema.json")
			require.NoError(t, os.WriteFile(path, schema, 0o600))
			for valid, input := range map[bool]string{true: tc.valid, false: tc.invalid} {
				v, convertErr := yaml.YAMLToJSON([]byte(input))
				require.NoError(t, convertErr)
				checkInstance(t, check, path, v, valid)
			}
		})
	}
}
