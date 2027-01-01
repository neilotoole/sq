package yamlw_test

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	goccy "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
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

// TestRecordWriter_LongKey verifies that a column name whose YAML is longer than
// 1024 characters, the limit for an ordinary key, is written as an explicit key.
func TestRecordWriter_LongKey(t *testing.T) {
	for name, isLong := range map[string]bool{
		"1e" + strings.Repeat("9", 1020): false, // 1024 characters with quotes.
		"1e" + strings.Repeat("9", 1021): true,
		strings.Repeat("a", 1024):        false,
		strings.Repeat("a", 1025):        true,
		strings.Repeat("é", 1024):        false,
		strings.Repeat("é", 1025):        true,
	} {
		for _, val := range []string{"x", "a\nb\n", "1e3"} {
			t.Run(name[:2]+strconv.Itoa(len(name))+val[:1], func(t *testing.T) {
				want := []map[string]any{{"first": val, name: val, "z": "end"}}
				got := renderTextRecordYAML(t, false, []string{"first", name, "z"}, val, val, "end")
				require.Equal(t, isLong, strings.Contains(got, "\n  ? "), "explicit key")
				for _, decode := range yamlDecoders {
					var recs []map[string]any
					require.NoError(t, decode([]byte(got), &recs))
					require.Equal(t, want, recs)
				}

				// The long name can also be the first key of the record.
				want = []map[string]any{{name: val, "z": "end"}}
				got = renderTextRecordYAML(t, false, []string{name, "z"}, val, "end")
				colored := renderTextRecordYAML(t, true, []string{name, "z"}, val, "end")
				require.Equal(t, got, string(colorz.Strip([]byte(colored))))
				for _, decode := range yamlDecoders {
					var recs []map[string]any
					require.NoError(t, decode([]byte(got), &recs))
					require.Equal(t, want, recs)
				}
			})
		}
	}
}

// TestRecordWriter_LongKey_Time verifies that a formatted date or time that has
// a line break can be read back if its column name is an explicit key.
func TestRecordWriter_LongKey_Time(t *testing.T) {
	ctx := context.Background()
	tm := time.Date(2020, time.November, 9, 13, 14, 15, 0, time.UTC)
	for _, name := range []string{"ts", "1e" + strings.Repeat("9", 1021), strings.Repeat("a", 1025)} {
		for _, layout := range []string{"%Y%n%m", "%H%n%M%n", "%d/%m"} {
			t.Run(strconv.Itoa(len(name))+layout, func(t *testing.T) {
				pr := output.NewPrinting()
				pr.EnableColor(false)
				pr.FormatDatetime = timez.FormatFunc(layout)
				buf := &bytes.Buffer{}
				w := yamlw.NewRecordWriter(buf, pr)
				recMeta := testh.NewRecordMeta([]string{name, "z"}, []kind.Kind{kind.Datetime, kind.Text})
				require.NoError(t, w.Open(ctx, recMeta))
				require.NoError(t, w.WriteRecords(ctx, []record.Record{{tm, "end"}}))
				require.NoError(t, w.Close(ctx))

				for _, decode := range yamlDecoders {
					var recs []map[string]any
					require.NoError(t, decode(buf.Bytes(), &recs))
					require.Equal(t, []map[string]any{{name: pr.FormatDatetime(tm), "z": "end"}}, recs)
				}
			})
		}
	}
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

// TestRecordWriter_NumberLikeText verifies that text is still text, in a field
// and in its name, when a parser with looser rules than goccy's reads it.
func TestRecordWriter_NumberLikeText(t *testing.T) {
	quoted := []string{
		"1e3", "1E5", "1e+3", "-1e3", "08540", "-08", "+08", "0_8", "8_", "0X1", "0X1F", "0b-1", "0o+1",
		"2020-1-1", "2020-01-1", "2020-1-01", "2020-1-1 1:2:3", "2020-1-1T1:2:3Z", "2020-1-1t1:2:3.5+01:00",
		"2020-01-01 01:02:03.5 +1", "2020-1-1 1:2:3,5", "2020-01-01T01:02:03,5Z",
	}
	// This text isn't ambiguous, so it isn't quoted.
	plain := []string{
		"1e", "e3", "1e3x", "0854a", "_8", "0xg", "1-2", "1.2.3", "2020-1", "2020-11-09 13:14:15,", "2020-1-1a", "2020-1-1 a",
		"20200-1-1", "v2020-1-1", "192.168.0.1",
	}

	test := func(text string, isQuoted bool) {
		t.Run(text, func(t *testing.T) {
			got := renderTextRecordYAML(t, false, []string{text, "z"}, text, "end")
			want := text
			if isQuoted {
				want = strconv.Quote(text)
			}
			require.Equal(t, "- "+want+": "+want+"\n  z: end\n", got)

			var recs []map[any]any
			require.NoError(t, yamlv3.Unmarshal([]byte(got), &recs))
			require.Equal(t, []map[any]any{{text: text, "z": "end"}}, recs)
		})
	}
	for _, text := range quoted {
		test(text, true)
	}
	for _, text := range plain {
		test(text, false)
	}
}

// TestRecordWriter_NumbersNotQuoted verifies that a number isn't quoted, even
// if it's written in a form that is quoted in text.
func TestRecordWriter_NumbersNotQuoted(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	buf := &bytes.Buffer{}
	ctx := context.Background()
	w := yamlw.NewRecordWriter(buf, pr)
	recMeta := testh.NewRecordMeta([]string{"f", "g", "i"}, []kind.Kind{kind.Float, kind.Float, kind.Int})
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{1e300, 1e-9, int64(1000)}}))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, "- f: 1e+300\n  g: 1e-09\n  i: 1000\n", buf.String())
}
