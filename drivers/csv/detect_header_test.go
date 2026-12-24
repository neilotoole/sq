package csv

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// Test_detectHeaderRow verifies header detection on the Sakila CSV and TSV
// fixtures: every headered table has a header row, and no headerless table
// does. Before #2078, the headerless address table lost its first record,
// whose blank postal code and phone sat over numeric values.
func Test_detectHeaderRow(t *testing.T) {
	type testCase struct {
		fp    string
		comma rune // zero value uses comma
		want  bool
	}

	var testCases []testCase
	for _, dir := range []struct {
		glob  string
		comma rune
		want  bool
	}{
		{"testdata/sakila-csv/*.csv", 0, true},
		{"testdata/sakila-tsv/*.tsv", '\t', true},
		{"testdata/sakila-csv-noheader/*.csv", 0, false},
		{"testdata/sakila-tsv-noheader/*.tsv", '\t', false},
	} {
		fps, err := filepath.Glob(dir.glob)
		require.NoError(t, err)
		require.NotEmpty(t, fps)
		for _, fp := range fps {
			testCases = append(testCases, testCase{fp: fp, comma: dir.comma, want: dir.want})
		}
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.fp), func(t *testing.T) {
			recs := readAllRecs(t, tc.comma, tc.fp)

			gotHasHeader, err := detectHeaderRow(recs)
			require.NoError(t, err)
			require.Equal(t, tc.want, gotHasHeader)
		})
	}
}

// Test_detectHeaderRow_UUID verifies that a UUID column doesn't make a
// headerless file look like it has a header. Header detection counts
// kind.UUID as kind.Text, as it did before kind.UUID existed, so a first
// row holding a UUID (or a blank) where later rows hold free text (or UUIDs)
// isn't taken for a header.
func Test_detectHeaderRow_UUID(t *testing.T) {
	const (
		u1 = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
		u2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	)

	testCases := []struct {
		name string
		recs [][]string
		want bool
	}{
		{
			name: "uuid_then_freeform",
			recs: [][]string{{u1, "Alice"}, {"freeform", "Bob"}},
			want: false,
		},
		{
			name: "blank_then_uuids",
			recs: [][]string{{"", "Alice"}, {u1, "Bob"}, {u2, "Carol"}},
			want: false,
		},
		{
			name: "all_uuids",
			recs: [][]string{{u1, "Alice"}, {u2, "Bob"}},
			want: false,
		},
		{
			// An int column still drives detection of a real header row.
			name: "header_with_int_col",
			recs: [][]string{{"id", "name", "age"}, {u1, "Alice", "30"}, {u2, "Bob", "40"}},
			want: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotHasHeader, err := detectHeaderRow(tc.recs)
			require.NoError(t, err)
			require.Equal(t, tc.want, gotHasHeader)
		})
	}
}

// Test_detectHeaderRow_Numeric verifies that mixing whole numbers, decimals,
// and scientific notation across the first row and remaining rows doesn't
// make headerless numeric data look like it has a header row. See #1760.
func Test_detectHeaderRow_Numeric(t *testing.T) {
	testCases := []struct {
		name string
		recs [][]string
		want bool
	}{
		{
			name: "int_then_decimal",
			recs: [][]string{{"3", "1"}, {"4", "1.5"}, {"5", "2.25"}},
			want: false,
		},
		{
			name: "decimal_then_int",
			recs: [][]string{{"3", "1.5"}, {"4", "1"}, {"5", "2"}},
			want: false,
		},
		{
			name: "int_then_scientific_float",
			recs: [][]string{{"3", "1"}, {"4", "1e5"}, {"5", "2e5"}},
			want: false,
		},
		{
			name: "scientific_float_then_decimal",
			recs: [][]string{{"3", "1e5"}, {"4", "1.5"}, {"5", "2.25"}},
			want: false,
		},
		{
			name: "negative_int_then_decimal",
			recs: [][]string{{"-3", "-1"}, {"-4", "-1.5"}, {"-5", "-2.25"}},
			want: false,
		},
		{
			name: "large_int_decimal_then_int",
			recs: [][]string{{"99999999999999999999"}, {"1"}, {"2"}},
			want: false,
		},
		{
			name: "text_and_int_then_decimal",
			recs: [][]string{{"Alice", "1"}, {"Bob", "1.5"}, {"Carol", "2.25"}},
			want: false,
		},
		{
			name: "single_col_int_then_decimal",
			recs: [][]string{{"1"}, {"1.5"}, {"2.25"}},
			want: false,
		},
		{
			name: "header_over_mixed_numeric",
			recs: [][]string{{"x", "y"}, {"3", "1"}, {"4", "1.5"}, {"5", "2.25"}},
			want: true,
		},
		{
			name: "header_over_text_and_numeric",
			recs: [][]string{{"name", "val"}, {"Alice", "1"}, {"Bob", "1.5"}},
			want: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotHasHeader, err := detectHeaderRow(tc.recs)
			require.NoError(t, err)
			require.Equal(t, tc.want, gotHasHeader)
		})
	}
}

func readAllRecs(t *testing.T, comma rune, fp string) [][]string {
	t.Helper()
	b, err := os.ReadFile(fp)
	require.NoError(t, err)

	cr := csv.NewReader(&crFilterReader{r: bytes.NewReader(b)})
	if comma != rune(0) {
		cr.Comma = comma
	}

	recs, err := cr.ReadAll()
	require.NoError(t, err)
	return recs
}
