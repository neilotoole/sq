package yamlw_test

import (
	"bytes"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestMetadataWriter_DefaultValue(t *testing.T) {
	// Decode the fields under test without requiring yaml.v3 to support
	// goccy-specific struct tags on the metadata types.
	type decodedColumn struct {
		Name         string `yaml:"name"`
		DefaultValue string `yaml:"default_value"`
	}
	type decodedTable struct {
		Columns []decodedColumn `yaml:"columns"`
	}
	testCases := []struct {
		name string
		want string
	}{
		{"611a66", "'a\x1af'"},
		{"611a63", "'a\x1ac'"},
		{"610166", "'a\x01f'"},
		{"ordinary", "'hello'"},
		{"backslashes", `'a\x1af\cf'`},
		{"oracle_comment_lf", "7 -- seven\n"},
		{"oracle_comment_crlf", "7 -- seven\r\n"},
		{"oracle_comment_mixed", "7 -- seven\r continued\n"},
	}
	for _, mode := range []struct {
		name  string
		color bool
	}{{"monochrome", false}, {"color", true}} {
		pr := output.NewPrinting()
		pr.EnableColor(mode.color)
		for _, tc := range testCases {
			tbl := &metadata.Table{
				Name:    "defaults",
				Columns: []*metadata.Column{{Name: "a\x01f", DefaultValue: tc.want}},
			}
			t.Run(mode.name+"/"+tc.name+"/table", func(t *testing.T) {
				var buf bytes.Buffer
				w := yamlw.NewMetadataWriter(&buf, pr)
				require.NoError(t, w.TableMetadata(tbl))
				plain := colorz.Strip(buf.Bytes())
				for _, decode := range yamlDecoders {
					var got decodedTable
					require.NoError(t, decode(plain, &got), "YAML: %q", plain)
					require.Len(t, got.Columns, 1)
					require.Equal(t, "a\x01f", got.Columns[0].Name)
					checkDefaultValue(t, tc.want, got.Columns[0].DefaultValue, string(plain))
				}
			})
			t.Run(mode.name+"/"+tc.name+"/source", func(t *testing.T) {
				var buf bytes.Buffer
				w := yamlw.NewMetadataWriter(&buf, pr)
				require.NoError(t, w.SourceMetadata(&metadata.Source{Tables: []*metadata.Table{tbl}}, true))
				plain := colorz.Strip(buf.Bytes())
				for _, decode := range yamlDecoders {
					var got struct {
						Tables []decodedTable `yaml:"tables"`
					}
					require.NoError(t, decode(plain, &got), "YAML: %q", plain)
					require.Len(t, got.Tables, 1)
					require.Len(t, got.Tables[0].Columns, 1)
					require.Equal(t, "a\x01f", got.Tables[0].Columns[0].Name)
					checkDefaultValue(t, tc.want, got.Tables[0].Columns[0].DefaultValue, string(plain))
				}
			})
		}
	}
}

var yamlDecoders = []func([]byte, any) error{ioz.UnmarshallYAML, yamlv3.Unmarshal}

func TestMetadataWriter_DBProperties_MalformedUTF8(t *testing.T) {
	const inputKey = "a\xff\xfe\tz"
	const wantKey = "a\uFFFD\uFFFD\tz"
	const inputValue = "a\xff\tb\n"
	const wantValue = "a\uFFFD\tb\n"
	const quotedInput = "a\xff\tb # note"
	const quotedWant = "a\uFFFD\tb # note"
	props := map[string]any{inputKey: inputValue, quotedInput: quotedInput, "ordinary": "ok"}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	var monochrome bytes.Buffer
	require.NoError(t, yamlw.NewMetadataWriter(&monochrome, pr).DBProperties(props))

	pr.EnableColor(true)
	var colored bytes.Buffer
	require.NoError(t, yamlw.NewMetadataWriter(&colored, pr).DBProperties(props))
	stripped := colorz.Strip(colored.Bytes())
	require.Equal(t, monochrome.Bytes(), stripped)

	want := map[string]string{wantKey: wantValue, quotedWant: quotedWant, "ordinary": "ok"}
	for _, data := range [][]byte{monochrome.Bytes(), stripped} {
		for _, decode := range yamlDecoders {
			var got map[string]string
			require.NoError(t, decode(data, &got), "YAML: %q", data)
			require.Equal(t, want, got, "YAML: %q", data)
		}
	}
	require.Regexp(t, `\x1b\[[0-9;]+mordinary\x1b\[[0-9;]*m:`, colored.String())
}

func TestMetadataWriter_DBProperties_NormalizedKeyCollision(t *testing.T) {
	for _, tc := range []struct {
		name string
		base string
		key  string
	}{
		{"valid_key", "a\xff\tb", "a\uFFFD\tb"},
		{"malformed_key", "a\xff\tb", "a\xfe\tb"},
		{"quoted_key", "a\xff # note", "a\uFFFD # note"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			props := map[string]any{"nested": map[string]string{tc.base: "one", tc.key: "two"}}
			for _, color := range []bool{false, true} {
				var buf bytes.Buffer
				pr := output.NewPrinting()
				pr.EnableColor(color)
				err := yamlw.NewMetadataWriter(&buf, pr).DBProperties(props)
				require.ErrorContains(t, err, "duplicate YAML mapping key after UTF-8 normalization")
				require.Empty(t, buf.String())
			}
		})
	}
}

func checkDefaultValue(t *testing.T, want, got, rendered string) {
	t.Helper()
	require.Equal(t, want, got, "want bytes % x, got % x in YAML %q", want, got, rendered)
}

func TestMetadataWriter_DBProperties_Decimal(t *testing.T) {
	for _, mode := range []struct {
		name  string
		color bool
	}{{"monochrome", false}, {"color", true}} {
		t.Run(mode.name, func(t *testing.T) {
			const want = "12345678901234567890.12345"
			var buf bytes.Buffer
			pr := output.NewPrinting()
			pr.EnableColor(mode.color)
			pr.DecimalAsNumber = true
			w := yamlw.NewMetadataWriter(&buf, pr)
			require.NoError(t, w.DBProperties(map[string]any{"amount": decimal.RequireFromString(want)}))
			plain := colorz.Strip(buf.Bytes())
			require.Equal(t, "amount: \""+want+"\"\n", string(plain))
			var got map[string]any
			require.NoError(t, ioz.UnmarshallYAML(plain, &got))
			require.Equal(t, want, got["amount"])
			if mode.color {
				require.Regexp(t, `\x1b\[[0-9;]+mamount\x1b\[[0-9;]*m:`, buf.String())
				require.Contains(t, buf.String(), pr.String.Sprint(` "`+want+`"`))
			} else {
				require.Equal(t, plain, buf.Bytes())
			}
		})
	}
}

func TestMetadataWriter_DBProperties_BlockScalar(t *testing.T) {
	const details = "first line\nsecond line\n"
	var buf bytes.Buffer
	pr := output.NewPrinting()
	pr.EnableColor(true)
	w := yamlw.NewMetadataWriter(&buf, pr)
	require.NoError(t, w.DBProperties(map[string]any{"details": details}))
	plain := colorz.Strip(buf.Bytes())
	require.Equal(t, "details: |\n  first line\n  second line\n", string(plain))
	require.Regexp(t, `\x1b\[[0-9;]+mdetails\x1b\[[0-9;]*m:`, buf.String())
	var got map[string]string
	require.NoError(t, ioz.UnmarshallYAML(plain, &got))
	require.Equal(t, details, got["details"])
}

func TestMetadataWriter_DBProperties_ScalarFidelity(t *testing.T) {
	testCases := []struct {
		name  string
		value string
	}{
		{"plain_control", "a\x1af"},
		{"block_control", "hello\nworld\x00!\n"},
		{"trailing_tab", "hello\t"},
		{"cr", "a\r"},
		{"repeated_cr", "a\r\r"},
		{"single_lf", "\n"},
		{"lf", "a\nb\n\n"},
		{"crlf", "a\r\nb\r\n\r\n"},
		{"mixed", "a\nb\r\r"},
	}
	for _, tc := range testCases {
		for _, key := range []string{"a\x01f", "z\x01f"} {
			t.Run(tc.name+"/"+key[:1], func(t *testing.T) {
				props := map[string]any{key: tc.value, "ordinary": "ok", "two\nlines": "key"}
				var monochrome []byte
				for _, mode := range []struct {
					name  string
					color bool
				}{{"monochrome", false}, {"color", true}} {
					t.Run(mode.name, func(t *testing.T) {
						var buf bytes.Buffer
						pr := output.NewPrinting()
						pr.EnableColor(mode.color)
						w := yamlw.NewMetadataWriter(&buf, pr)
						require.NoError(t, w.DBProperties(props))
						plain := colorz.Strip(buf.Bytes())
						if mode.color {
							require.Equal(t, monochrome, plain, "ANSI-stripped YAML")
						} else {
							require.Equal(t, plain, buf.Bytes())
							monochrome = plain
						}
						for _, decode := range yamlDecoders {
							var got map[string]any
							require.NoError(t, decode(plain, &got), "YAML: %q", plain)
							require.Equal(t, props, got, "YAML: %q", plain)
						}
						if mode.color {
							require.Regexp(t, `\x1b\[[0-9;]+mordinary\x1b\[[0-9;]*m:`, buf.String())
						}
					})
				}
			})
		}
	}
}

func TestMetadataWriter_KeywordDSNRedaction(t *testing.T) {
	const kwLoc = "host=db.example user=alice password='${env:SYNTHETIC_PASSWORD}' dbname=sakila"

	pr := output.NewPrinting()
	pr.EnableColor(false)

	var buf bytes.Buffer
	require.NoError(t, yamlw.NewMetadataWriter(&buf, pr).SourceMetadata(&metadata.Source{
		Handle:   "@pg",
		Driver:   drivertype.Pg,
		Location: kwLoc,
	}, false))
	require.Contains(t, buf.String(), "${env:SYNTHETIC_PASSWORD}")

	buf.Reset()
	require.NoError(t, yamlw.NewMetadataWriter(&buf, pr).SourceMetadata(&metadata.Source{
		Handle:          "@pg",
		Driver:          drivertype.Pg,
		Location:        kwLoc,
		SecretsResolved: true,
	}, false))
	require.Contains(t, buf.String(), "host=db.example user=alice password=xxxxx dbname=sakila")
	require.NotContains(t, buf.String(), "SYNTHETIC_PASSWORD")
}
