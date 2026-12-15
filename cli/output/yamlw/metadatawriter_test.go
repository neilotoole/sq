package yamlw_test

import (
	"bytes"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestMetadataWriter_DefaultValue(t *testing.T) {
	testCases := []struct {
		name string
		want string
	}{
		{"611a66", "'a\x1af'"},
		{"611a63", "'a\x1ac'"},
		{"610166", "'a\x01f'"},
		{"ordinary", "'hello'"},
		{"backslashes", `'a\x1af\cf'`},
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
				Columns: []*metadata.Column{{Name: "c", DefaultValue: tc.want}},
			}
			t.Run(mode.name+"/"+tc.name+"/table", func(t *testing.T) {
				var buf bytes.Buffer
				w := yamlw.NewMetadataWriter(&buf, pr)
				require.NoError(t, w.TableMetadata(tbl))
				var got metadata.Table
				require.NoError(t, ioz.UnmarshallYAML(colorz.Strip(buf.Bytes()), &got), "YAML: %q", buf.String())
				require.Len(t, got.Columns, 1)
				checkDefaultValue(t, tc.want, got.Columns[0].DefaultValue, buf.String())
			})
			t.Run(mode.name+"/"+tc.name+"/source", func(t *testing.T) {
				var buf bytes.Buffer
				w := yamlw.NewMetadataWriter(&buf, pr)
				require.NoError(t, w.SourceMetadata(&metadata.Source{Tables: []*metadata.Table{tbl}}, true))
				var got metadata.Source
				require.NoError(t, ioz.UnmarshallYAML(colorz.Strip(buf.Bytes()), &got), "YAML: %q", buf.String())
				require.Len(t, got.Tables, 1)
				require.Len(t, got.Tables[0].Columns, 1)
				checkDefaultValue(t, tc.want, got.Tables[0].Columns[0].DefaultValue, buf.String())
			})
		}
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
				require.Regexp(t, `\x1b\[[0-9;]+mamount\x1b\[0m:`, buf.String())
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
	require.Regexp(t, `\x1b\[[0-9;]+mdetails\x1b\[0m:`, buf.String())
	var got map[string]string
	require.NoError(t, ioz.UnmarshallYAML(plain, &got))
	require.Equal(t, details, got["details"])
}

func TestMetadataWriter_DBProperties_TrailingCarriageReturns(t *testing.T) {
	var buf bytes.Buffer
	pr := output.NewPrinting()
	pr.EnableColor(false)
	w := yamlw.NewMetadataWriter(&buf, pr)
	require.NoError(t, w.DBProperties(map[string]any{"details": "first line\r\r"}))
	var got map[string]string
	require.NoError(t, ioz.UnmarshallYAML(buf.Bytes(), &got))
	// YAML normalizes line endings. Both line breaks belong to the scalar.
	require.Equal(t, "first line\n\n", got["details"])
}
