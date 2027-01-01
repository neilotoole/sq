package yamlw_test

import (
	"bytes"
	"context"
	"testing"

	goccy "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

// renderTextRecordYAML writes a single record of text fields.
func renderTextRecordYAML(t *testing.T, enableColor bool, names []string, vals ...string) string {
	t.Helper()

	kinds := make([]kind.Kind, len(names))
	rec := make(record.Record, len(vals))
	for i := range vals {
		kinds[i] = kind.Text
		rec[i] = vals[i]
	}

	pr := output.NewPrinting()
	pr.EnableColor(enableColor)
	buf := &bytes.Buffer{}
	ctx := context.Background()
	w := yamlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, testh.NewRecordMeta(names, kinds)))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{rec}))
	require.NoError(t, w.Close(ctx))
	return buf.String()
}

// TestRecordWriter_Multiline verifies that the lines of a multiline string are
// indented under their key.
func TestRecordWriter_Multiline(t *testing.T) {
	got := renderTextRecordYAML(t, false, []string{"a", "b"}, "l1\nl2", "z")
	require.Equal(t, `- a: |-
    l1
    l2
  b: z
`, got)
}

// TestRecordWriter_ExplicitKey verifies that a column name is quoted if YAML
// would otherwise read it as the start of an explicit key.
func TestRecordWriter_ExplicitKey(t *testing.T) {
	got := renderTextRecordYAML(t, false, []string{"? a", "?", "?b"}, "x", "y", "z")
	require.Equal(t, `- "? a": x
  "?": "y"
  ?b: z
`, got)

	var recs []map[string]string
	require.NoError(t, yamlv3.Unmarshal([]byte(got), &recs))
	require.Equal(t, []map[string]string{{"? a": "x", "?": "y", "?b": "z"}}, recs)
}

// TestRecordWriter_StringRoundTrip verifies that strings containing line breaks
// or control characters decode to their original value.
func TestRecordWriter_StringRoundTrip(t *testing.T) {
	testCases := []struct {
		name string
		val  string
	}{
		{"lf", "l1\nl2"},
		{"lf_only", "\n"},
		{"lf_lf_only", "\n\n"},
		{"trailing_lf", "l1\nl2\n"},
		{"trailing_lf_lf", "l1\nl2\n\n"},
		{"leading_lf", "\nl1\nl2"},
		{"empty_line", "l1\n\nl2"},
		{"leading_space", "  l1\nl2"},
		{"leading_lf_space", "\n  l1\nl2"},
		{"indented_second_line", "l1\n  l2"},
		{"space_only_lines", " \n  "},
		{"space_only_last_line", "l1\n  \n"},
		{"trailing_space_lf", "l1    \n"},
		{"trailing_space_lf_lf", "l1\nl2    \n\n"},
		{"crlf", "l1\r\nl2\r\n"},
		{"mixed_line_breaks", "l1\r\nl2\nl3\rl4"},
		{"yaml_like", "k: v\n- item\n# comment"},
		{"document_marker", "---\nl2"},
		{"explicit_key", "? 2020"},
		{"explicit_key_only", "?"},
		{"explicit_key_multiline", "? l1\nl2"},
		{"infinity", ".inf"},
		{"not_a_number", ".NaN"},
		{"quotes", "\"l1\"\n'l2'"},
		{"control_char", "a\x01f"},
		{"tab", "\tl1\n\tl2"},
	}

	unmarshalers := map[string]func([]byte, any) error{
		"goccy":   goccy.Unmarshal,
		"yaml_v3": yamlv3.Unmarshal,
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Use the string as a value in the first and last fields, and
			// as a field name.
			names := []string{"first", "k" + tc.val, "last"}
			got := renderTextRecordYAML(t, false, names, tc.val, "x", tc.val)

			for name, unmarshal := range unmarshalers {
				var recs []map[string]string
				require.NoError(t, unmarshal([]byte(got), &recs), "%s:\n%s", name, got)
				require.Equal(t, []map[string]string{{
					"first": tc.val, "k" + tc.val: "x", "last": tc.val,
				}}, recs, "%s:\n%s", name, got)
			}

			colored := renderTextRecordYAML(t, true, names, tc.val, "x", tc.val)
			require.Equal(t, got, string(colorz.Strip([]byte(colored))))
		})
	}
}
