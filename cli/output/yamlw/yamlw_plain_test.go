package yamlw_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

// TestMetadataWriter_DBProperties_Time verifies that a time isn't quoted, but
// that text that looks like a time is.
func TestMetadataWriter_DBProperties_Time(t *testing.T) {
	tm := time.Date(2020, time.November, 9, 13, 14, 15, 500, time.UTC)
	props := map[string]any{
		"list":  []any{tm, "2020-11-09"},
		"ptr":   &tm,
		"text":  tm.Format(time.RFC3339Nano),
		"value": tm,
	}
	const want = `list:
- 2020-11-09T13:14:15.0000005Z
- "2020-11-09"
ptr: 2020-11-09T13:14:15.0000005Z
text: "2020-11-09T13:14:15.0000005Z"
value: 2020-11-09T13:14:15.0000005Z
`

	for _, color := range []bool{false, true} {
		pr := output.NewPrinting()
		pr.EnableColor(color)
		buf := &bytes.Buffer{}
		require.NoError(t, yamlw.NewMetadataWriter(buf, pr).DBProperties(props))
		require.Equal(t, want, string(colorz.Strip(buf.Bytes())))
	}
}

// TestMarshalToString_Number verifies that a [yamlw.Number] is written as is,
// wherever it is in the value.
func TestMarshalToString_Number(t *testing.T) {
	const big = yamlw.Number("123456789012345678901234567890")
	testCases := []struct {
		name string
		val  any
		want string
	}{
		{"root", yamlw.Number("1e3"), "1e3\n"},
		{"map", map[string]any{"a": big}, "a: " + string(big) + "\n"},
		{"slice", []any{yamlw.Number("1e3"), "1e3", big}, "- 1e3\n- \"1e3\"\n- " + string(big) + "\n"},
		{"nested", map[string]any{"a": []any{map[string]any{"b": yamlw.Number("-1.5")}}}, "a:\n- b: -1.5\n"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			pr := output.NewPrinting()
			pr.EnableColor(false)
			got, err := yamlw.MarshalToString(pr, tc.val)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestMarshalToString_Number_Invalid verifies that a [yamlw.Number] can't be
// used to write anything else.
func TestMarshalToString_Number_Invalid(t *testing.T) {
	for _, n := range []yamlw.Number{"", "a", "true", "[1]", "1\nb: 2", " 1", "1 ", `"1"`} {
		_, err := yamlw.MarshalToString(output.NewPrinting(), map[string]any{"a": n})
		require.Error(t, err, "%q", string(n))
	}
}
