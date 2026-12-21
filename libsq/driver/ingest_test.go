package driver_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestHeaderDetectKind verifies the kinds that header row detection counts
// as the same kind. See #1760.
func TestHeaderDetectKind(t *testing.T) {
	testCases := []struct {
		in   kind.Kind
		want kind.Kind
	}{
		{kind.UUID, kind.Text},
		{kind.Text, kind.Text},
		{kind.Int, kind.Float},
		{kind.Decimal, kind.Float},
		{kind.Float, kind.Float},
		{kind.Bool, kind.Bool},
		{kind.Datetime, kind.Datetime},
		{kind.Date, kind.Date},
		{kind.Time, kind.Time},
		{kind.Bytes, kind.Bytes},
		{kind.Null, kind.Null},
		{kind.Unknown, kind.Unknown},
	}

	for _, tc := range testCases {
		t.Run(tc.in.String(), func(t *testing.T) {
			require.Equal(t, tc.want, driver.HeaderDetectKind(tc.in))
		})
	}
}

// TestDetectHeaderRow verifies the header row rule that the CSV and XLSX
// drivers share: the first row is a header only if, in some column, its
// value is a different kind from the values below it and doesn't fit them.
// See #2078.
func TestDetectHeaderRow(t *testing.T) {
	const (
		uuid1 = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		uuid2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	)

	testCases := []struct {
		name string
		rows [][]string
		want bool
	}{
		// Headerless: the first row fits the column below it.
		{"number_over_text", [][]string{{"42"}, {"Alice"}, {"Bob"}}, false},
		{"blank_over_ints", [][]string{{"", "1"}, {"2", "3"}, {"4", "5"}}, false},
		{"bool_over_text", [][]string{{"true", "x"}, {"false", "y"}, {"hello", "z"}}, false},
		{"date_over_text", [][]string{{"2024-01-02", "a"}, {"foo", "b"}, {"bar", "c"}}, false},
		{"one_over_bools", [][]string{{"1"}, {"true"}, {"false"}}, false},
		{"mixed_date_layouts", [][]string{{"2024/01/01"}, {"2024-01-02"}, {"2024-01-03"}}, false},
		{"typed_over_blanks", [][]string{{"1", "Alice"}, {"", "Bob"}, {"", "Cara"}}, false},
		{"int_over_decimal", [][]string{{"3", "1"}, {"4", "1.5"}, {"5", "2.25"}}, false},
		{"decimal_over_int", [][]string{{"3", "1.5"}, {"4", "1"}, {"5", "2"}}, false},
		{"text_over_uuids", [][]string{{"local-key"}, {uuid1}, {uuid2}}, false},
		{"uuid_over_text", [][]string{{uuid1}, {"freeform"}, {"other"}}, false},
		{"two_rows_number_text", [][]string{{"1"}, {"foo"}}, false},
		{"zero_rows", nil, false},
		{"one_row", [][]string{{"a", "b"}}, false},
		{"all_blank_col", [][]string{{"", "x"}, {"", "y"}, {"", "z"}}, false},
		{"first_row_wider", [][]string{{"Alice", "1"}, {"Bob"}, {"Cara"}}, false},
		{"empty_second_row_only", [][]string{{"id"}, {}}, false},
		{"empty_first_row", [][]string{{}, {"1"}}, false},

		// Known cost: a real header whose values fit the columns below
		// isn't detected. Use --ingest.header for these.
		{"pandas_index", [][]string{{"", "name", "city"}, {"0", "Alice", "Paris"}, {"1", "Bob", "Oslo"}}, false},
		{"bool_name_over_text", [][]string{{"no", "name"}, {"A1", "Alice"}, {"A2", "Bob"}}, false},
		{"year_over_text", [][]string{{"2024", "2025"}, {"open", "closed"}, {"pending", "open"}}, false},
		{"year_name_over_blank_col", [][]string{{"2024", "name"}, {"", "Alice"}, {"", "Bob"}}, false},

		// Known limit: still taken for a header, as before #2078.
		{"date_over_datetimes", [][]string{{"2024-01-01"}, {"2024-01-02T10:00:00Z"}, {"2024-01-03T10:00:00Z"}}, true},
		{"true_over_ones_zeros", [][]string{{"true"}, {"1"}, {"0"}}, true},

		// Header: the first row doesn't fit some column below it.
		{"text_over_ints", [][]string{{"id", "name"}, {"1", "Alice"}, {"2", "Bob"}}, true},
		{"text_over_mixed_numeric", [][]string{{"x"}, {"3"}, {"1.5"}}, true},
		{"multi_col_header", [][]string{{"", "name", "age"}, {"x", "Alice", "30"}, {"y", "Bob", "40"}}, true},
		{"two_rows_header", [][]string{{"a", "b"}, {"1", "2"}}, true},
		{"ragged_rows", [][]string{{"id"}, {"1", "extra"}, {"2"}}, true},
		{"empty_second_row", [][]string{{"id"}, nil, {"1"}}, true},
	}

	// A number too large for float64 makes the column below the first row
	// text, but sampling "1e3" first rules out decimal, so the whole column
	// reads as float. Nothing fails to fit a text column, so "1e3" is data.
	huge := "17976931348623158079" + strings.Repeat("0", 289)
	testCases = append(testCases, struct {
		name string
		rows [][]string
		want bool
	}{"number_over_text_by_sample_order", [][]string{{"1e3"}, {huge}, {"1e3"}}, false})

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := driver.DetectHeaderRow(tc.rows)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
