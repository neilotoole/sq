package output_test

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"testing"

	goccy "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// reANSI matches any ANSI color/reset escape sequence.
var reANSI = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// reInteger matches a JSON number with no fraction or exponent.
var reInteger = regexp.MustCompile(`^-?[0-9]+$`)

func p64(v int64) *int64 { return &v }

// typeFieldsTable returns a table whose columns exercise the type fields
// (type_params, type_schema, underlying_type). Each column models a real engine
// type, except "everything", which sets every TypeParams field. See #1365.
func typeFieldsTable() *metadata.Table {
	return &metadata.Table{
		Name: "film",
		Columns: []*metadata.Column{
			{Name: "notes", BaseType: "CLOB", ColumnType: "CLOB"},
			{
				Name: "rating", BaseType: "text", ColumnType: "text",
				TypeParams: &sqlz.TypeParams{}, // Non-nil but empty.
			},
			{
				Name: "qty", BaseType: "NUMBER", ColumnType: "NUMBER(5,0)",
				TypeParams: &sqlz.TypeParams{Precision: p64(5), Scale: p64(0)},
			},
			{
				Name: "rounded", BaseType: "NUMBER", ColumnType: "NUMBER(5,-2)",
				TypeParams: &sqlz.TypeParams{Precision: p64(5), Scale: p64(-2)},
			},
			{
				Name: "created", BaseType: "timestamp", ColumnType: "timestamp(3) with time zone",
				TypeParams: &sqlz.TypeParams{DatetimePrecision: p64(3), TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone}},
			},
			{
				Name: "logged", BaseType: "DateTime64", ColumnType: "DateTime64(3, 'UTC')",
				TypeParams: &sqlz.TypeParams{DatetimePrecision: p64(3), TimeZone: sqlz.TimeZone{Name: "UTC"}},
			},
			{
				Name: "created0", BaseType: "timestamp", ColumnType: "timestamp(0) without time zone",
				TypeParams: &sqlz.TypeParams{DatetimePrecision: p64(0)},
			},
			{
				Name: "settled_at", BaseType: "event_time", TypeSchema: "public", ColumnType: "public.event_time",
				UnderlyingType: &sqlz.TypeInfo{
					BaseType: "timestamp", ColumnType: "timestamp with time zone",
					TypeParams: &sqlz.TypeParams{TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone}},
				},
			},
			{
				Name: "release_year", BaseType: "year", TypeSchema: "public", ColumnType: "public.year",
				UnderlyingType: &sqlz.TypeInfo{
					BaseType: "integer", ColumnType: "integer",
					TypeParams: &sqlz.TypeParams{}, // Non-nil but empty.
				},
			},
			{
				Name: "ssn", BaseType: "ssn", TypeSchema: "dbo", ColumnType: "dbo.ssn",
				UnderlyingType: &sqlz.TypeInfo{
					BaseType: "varchar", ColumnType: "varchar(11)",
					TypeParams: &sqlz.TypeParams{Length: p64(11)},
				},
			},
			{
				Name: "everything", BaseType: "x", ColumnType: "x",
				TypeParams: &sqlz.TypeParams{
					Length:            p64(1),
					LengthMax:         true,
					Precision:         p64(2),
					PrecisionMax:      true,
					Scale:             p64(-3),
					DisplayWidth:      p64(4),
					DatetimePrecision: p64(5),
					BinaryPrecision:   p64(6),
					Unsigned:          true,
					Zerofill:          true,
					LowCardinality:    true,
					LengthUnit:        "char",
					TimeZone:          sqlz.TimeZone{Clause: sqlz.WithLocalTimeZone},
				},
			},
			{
				// Every numeric field set to 0, which must be kept, not omitted.
				Name: "zeros", BaseType: "x", ColumnType: "x",
				TypeParams: &sqlz.TypeParams{
					Length:            p64(0),
					Precision:         p64(0),
					Scale:             p64(0),
					DisplayWidth:      p64(0),
					DatetimePrecision: p64(0),
					BinaryPrecision:   p64(0),
				},
			},
		},
	}
}

// TestMetadataWriter_TableMetadata_TypeFields writes typeFieldsTable through
// the JSON and YAML table and source writers in each output mode, and
// checks the decoded output: an empty type_params is omitted, an explicit 0 is
// kept, numbers are integers, and each key has the spec's name. It decodes
// into generic maps, not metadata.Table, so that a renamed key or a value of
// the wrong type can't hide behind the same struct tags.
func TestMetadataWriter_TableMetadata_TypeFields(t *testing.T) {
	decodeJSON := func(t *testing.T, b []byte) map[string]any {
		t.Helper()
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var m map[string]any
		require.NoError(t, dec.Decode(&m))
		return m
	}
	decodeYAML := func(t *testing.T, b []byte) map[string]any {
		t.Helper()
		var m map[string]any
		require.NoError(t, goccy.Unmarshal(b, &m))
		return m
	}

	testCases := []struct {
		name    string
		color   bool
		compact bool
		newW    func(io.Writer, *output.Printing) output.MetadataWriter
		decode  func(*testing.T, []byte) map[string]any
	}{
		{"json/pretty", false, false, jsonw.NewMetadataWriter, decodeJSON},
		{"json/pretty/color", true, false, jsonw.NewMetadataWriter, decodeJSON},
		{"json/compact", false, true, jsonw.NewMetadataWriter, decodeJSON},
		{"json/compact/color", true, true, jsonw.NewMetadataWriter, decodeJSON},
		{"yaml", false, false, yamlw.NewMetadataWriter, decodeYAML},
		{"yaml/color", true, false, yamlw.NewMetadataWriter, decodeYAML},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			pr := output.NewPrinting()
			pr.EnableColor(tc.color)
			pr.Compact = tc.compact

			buf := &bytes.Buffer{}
			require.NoError(t, tc.newW(buf, pr).TableMetadata(typeFieldsTable()))
			// Escape codes appear exactly when color is on, so a monochrome
			// mode can't pass by having its color stripped below.
			require.Equal(t, tc.color, reANSI.Match(buf.Bytes()), "ANSI escape codes present")
			// The new keys and their values get their own color codes, so they
			// can't be left uncolored while the rest of the output is colored.
			// The YAML printer can color indentation along with a nested key.
			for _, s := range []string{
				"type_params", "type_schema", "underlying_type", "time_zone", "clause",
				"with_time_zone", "with_local_time_zone", "UTC", "public",
			} {
				re := regexp.MustCompile(`\x1b\[[0-9;]*m *"?` + regexp.QuoteMeta(s) + `"?\x1b\[[0-9;]*m`)
				require.Equal(t, tc.color, re.Match(buf.Bytes()), "%s colored", s)
			}
			out := reANSI.ReplaceAll(buf.Bytes(), nil)

			table := tc.decode(t, out)
			cols := columnsByName(t, table)

			buf.Reset()
			src := &metadata.Source{Tables: []*metadata.Table{typeFieldsTable()}}
			require.NoError(t, tc.newW(buf, pr).SourceMetadata(src, true))
			doc := tc.decode(t, reANSI.ReplaceAll(buf.Bytes(), nil))
			require.Equal(t, []any{table}, doc["tables"])
			require.NotContains(t, cols["settled_at"], "type_params")

			for _, name := range []string{"notes", "rating"} {
				for _, key := range []string{"type_params", "type_schema", "underlying_type"} {
					require.NotContains(t, cols[name], key, name)
				}
			}

			wantParams := map[string]string{
				"qty":      `{"precision":5,"scale":0}`,
				"rounded":  `{"precision":5,"scale":-2}`,
				"created":  `{"datetime_precision":3,"time_zone":{"clause":"with_time_zone"}}`,
				"logged":   `{"datetime_precision":3,"time_zone":{"name":"UTC"}}`,
				"created0": `{"datetime_precision":0}`,
				"zeros": `{
					"length": 0,
					"precision": 0,
					"scale": 0,
					"display_width": 0,
					"datetime_precision": 0,
					"binary_precision": 0
				}`,
				"everything": `{
					"length": 1,
					"length_max": true,
					"precision": 2,
					"precision_max": true,
					"scale": -3,
					"display_width": 4,
					"datetime_precision": 5,
					"binary_precision": 6,
					"unsigned": true,
					"zerofill": true,
					"low_cardinality": true,
					"length_unit": "char",
					"time_zone": {"clause":"with_local_time_zone"}
				}`,
			}
			for name, want := range wantParams {
				requireJSONEq(t, want, cols[name]["type_params"], name)
				requireIntegers(t, cols[name]["type_params"], name)
			}

			wantUnderlyingType := map[string]string{
				"settled_at": `{
					"base_type":"timestamp", "column_type":"timestamp with time zone",
					"type_params":{"time_zone":{"clause":"with_time_zone"}}
				}`,
				"release_year": `{"base_type":"integer","column_type":"integer"}`,
				"ssn":          `{"base_type":"varchar","column_type":"varchar(11)","type_params":{"length":11}}`,
			}
			for name, want := range wantUnderlyingType {
				requireJSONEq(t, want, cols[name]["underlying_type"], name)
				u, ok := cols[name]["underlying_type"].(map[string]any)
				require.True(t, ok, name)
				if tp, ok := u["type_params"]; ok {
					requireIntegers(t, tp, name)
				}
			}

			require.Equal(t, "public", cols["release_year"]["type_schema"], "release_year")
			require.Equal(t, "dbo", cols["ssn"]["type_schema"], "ssn")
		})
	}
}

// columnsByName returns the decoded table's columns, keyed by name.
func columnsByName(t *testing.T, tbl map[string]any) map[string]map[string]any {
	t.Helper()
	list, ok := tbl["columns"].([]any)
	require.True(t, ok, "columns is not a list")
	cols := make(map[string]map[string]any, len(list))
	for _, c := range list {
		col, ok := c.(map[string]any)
		require.True(t, ok, "column is not an object")
		name, ok := col["name"].(string)
		require.True(t, ok, "column has no name")
		cols[name] = col
	}
	require.Len(t, cols, len(typeFieldsTable().Columns))
	return cols
}

// requireJSONEq marshals the decoded value got with encoding/json, which
// evens out the decoders' number types, and compares it to want.
func requireJSONEq(t *testing.T, want string, got any, col string) {
	t.Helper()
	require.NotNil(t, got, col)
	b, err := json.Marshal(got)
	require.NoError(t, err, col)
	require.JSONEq(t, want, string(b), col)
}

// requireIntegers fails if a number in the decoded object m is not an
// integer. JSONEq alone would accept 0.0 for 0.
func requireIntegers(t *testing.T, m any, col string) {
	t.Helper()
	obj, ok := m.(map[string]any)
	require.True(t, ok, "%s: type_params is not an object", col)
	for k, v := range obj {
		switch v := v.(type) {
		case json.Number:
			require.Regexp(t, reInteger, v.String(), "%s: %s", col, k)
		case float32, float64:
			require.Failf(t, "number is not an integer", "%s: %s: %v", col, k, v)
		default:
		}
	}
}
