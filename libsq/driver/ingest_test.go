package driver_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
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
// drivers share. The first row is a header if, in some column, its value is
// a different kind from the values below it and doesn't fit them (#2078). It
// is also a header if every column is text, unless the first row looks like
// data (#2458).
func TestDetectHeaderRow(t *testing.T) {
	const (
		uuid1 = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		uuid2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	)

	// A number too large for float64 makes the column below the first row
	// text, but sampling "1e3" first rules out decimal, so the whole column
	// reads as float. Nothing fails to fit a text column, so "1e3" is data.
	huge := "17976931348623158079" + strings.Repeat("0", 289)

	long100, long101 := strings.Repeat("x", 100), strings.Repeat("x", 101)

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
		{
			"mixed_zones",
			[][]string{{"Thu, 02 Jan 2020 13:14:15 IST"}, {"Thu, 02 Jan 2020 13:14:15 EST"}},
			false,
		},
		{"typed_over_blanks", [][]string{{"1", "Alice"}, {"", "Bob"}, {"", "Cara"}}, false},
		{"int_over_decimal", [][]string{{"3", "1"}, {"4", "1.5"}, {"5", "2.25"}}, false},
		{"decimal_over_int", [][]string{{"3", "1.5"}, {"4", "1"}, {"5", "2"}}, false},
		{"uuid_over_text", [][]string{{uuid1}, {"freeform"}, {"other"}}, false},
		{"two_rows_number_text", [][]string{{"1"}, {"foo"}}, false},
		{"zero_rows", nil, false},
		{"one_row", [][]string{{"a", "b"}}, false},
		{"all_blank_col", [][]string{{"", "x"}, {"", "y"}, {"", "z"}}, false},
		{"number_over_text_by_sample_order", [][]string{{"1e3"}, {huge}, {"1e3"}}, false},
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

		// A cell with only spaces is blank, so it's no evidence.
		{"spaces_over_ints", [][]string{{"  ", "x"}, {"1", "a"}, {"2", "b"}}, false},
		{"text_over_ints_and_spaces", [][]string{{"id", "2024"}, {"12", "open"}, {" ", "pending"}}, true},

		// Header: the first row doesn't fit some column below it.
		{"text_over_ints", [][]string{{"id", "name"}, {"1", "Alice"}, {"2", "Bob"}}, true},
		{"text_over_mixed_numeric", [][]string{{"x"}, {"3"}, {"1.5"}}, true},
		{"multi_col_header", [][]string{{"", "name", "age"}, {"x", "Alice", "30"}, {"y", "Bob", "40"}}, true},
		{"two_rows_header", [][]string{{"a", "b"}, {"1", "2"}}, true},
		// The dates are ingested as text, because IST isn't a known time zone.
		{"text_over_unknown_zone", [][]string{{"no"}, {"Thu, 02 Jan 2020 13:14:15 IST"}}, true},
		{"ragged_rows", [][]string{{"id"}, {"1", "extra"}, {"2"}}, true},
		{"empty_second_row", [][]string{{"id"}, nil, {"1"}}, true},
		{"text_over_uuids", [][]string{{"local-key"}, {uuid1}, {uuid2}}, true},

		// All text: a header, unless the first row looks like data. See #2458.
		{"text_header", [][]string{{"name", "city"}, {"alice", "Paris"}, {"bob", "Oslo"}}, true},
		{"text_header_title_case", [][]string{{"First Name", "City"}, {"Alice", "Paris"}, {"Bob", "Oslo"}}, true},
		{"text_header_one_data_row", [][]string{{"name", "city"}, {"alice", "Paris"}}, true},
		{"text_header_dup_names", [][]string{{"name", "city", "name"}, {"alice", "Paris", "bob"}}, true},
		{"text_header_over_blank_col", [][]string{{"name", "notes"}, {"alice", ""}, {"bob", ""}}, true},
		{"text_header_over_uuids", [][]string{{"id", "name"}, {uuid1, "Alice"}, {uuid2, "Bob"}}, true},
		{"text_len_100", [][]string{{long100}, {"alice"}, {"bob"}}, true},
		{"text_len_100_multibyte", [][]string{{strings.Repeat("é", 100)}, {"alice"}, {"bob"}}, true},

		{"text_number_overflow", [][]string{{"1e309", "Alice"}, {"", "Bob"}, {"", "Carol"}}, false},
		{"text_padded_email", [][]string{{"a@x.com ", "Paris"}, {"b@x.com", "Oslo"}}, false},
		{"text_slash_date", [][]string{{"01/02/2024", "web"}, {"02/03/2024", "db"}}, false},
		{"text_thousands", [][]string{{"1,234", "web"}, {"5,678", "db"}}, false},
		{"text_phone", [][]string{{"555-1234", "Al"}, {"555-9876", "Bo"}}, false},
		{"text_null", [][]string{{"alice", "NULL"}, {"bob", "Oslo"}}, false},
		{"text_null_lower", [][]string{{"alice", "null"}, {"bob", "Oslo"}}, false},
		{"text_na", [][]string{{"alice", "n/a"}, {"bob", "Oslo"}}, false},
		{"text_backslash_n", [][]string{{"alice", `\N`}, {"bob", "Oslo"}}, false},
		{"text_repeat_padded", [][]string{{"France ", "Paris"}, {"Peru", "Lima"}, {"France", "Lyon"}}, false},
		{"text_repeat_padded_below", [][]string{{"France", "Paris"}, {"Peru", "Lima"}, {"France ", "Lyon"}}, false},
		{"text_only_spaces_below", [][]string{{"Alice", "Paris"}, {" ", " "}}, false},
		{"text_len_101", [][]string{{long101}, {"alice"}, {"bob"}}, false},
		{"text_blank", [][]string{{"alice", ""}, {"bob", "Oslo"}, {"carol", "Rome"}}, false},
		{"text_spaces", [][]string{{"alice", "  "}, {"bob", "Oslo"}, {"carol", "Rome"}}, false},
		{"text_missing_cell", [][]string{{"alice"}, {"bob", "Oslo"}, {"carol", "Rome"}}, false},
		{"text_repeat", [][]string{{"alice", "Paris"}, {"bob", "Oslo"}, {"carol", "Paris"}}, false},
		{"text_email", [][]string{{"a@x.com"}, {"b@x.com"}, {"c@x.com"}}, false},
		{"text_url", [][]string{{"https://x.com/1"}, {"https://x.com/2"}}, false},
		{"text_time", [][]string{{"11:30:00", "a"}, {"later", "b"}}, false},
		{"typed_col_fits", [][]string{{"alice", "1"}, {"bob", "2"}, {"carol", "3"}}, false},

		// Names that contain a null marker, or that are null below, are fine.
		{"text_header_null_name", [][]string{{"nullable", "city"}, {"yes please", "Oslo"}}, true},
		{"text_header_over_nulls", [][]string{{"name", "city"}, {"NULL", "Oslo"}, {"bob", "NULL"}}, true},

		// Known limits of the all-text rule.
		{"text_headerless_plain", [][]string{{"Afghanistan"}, {"Algeria"}, {"Angola"}}, true},
		{"text_header_trailing_delim", [][]string{{"name", "city", ""}, {"alice", "Paris", ""}}, false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := driver.DetectHeaderRow(tc.rows)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestMungeIngestColNames_Collision verifies that renaming a duplicate column
// doesn't produce a name that another column already has, which would make the
// ingest table invalid.
func TestMungeIngestColNames_Collision(t *testing.T) {
	testCases := []struct {
		name string
		tpl  string // zero value uses the default
		in   []string
		want []string
	}{
		{name: "no_dups", in: []string{"id", "name"}, want: []string{"id", "name"}},
		{name: "dups", in: []string{"id", "id", "id"}, want: []string{"id", "id_1", "id_2"}},
		{name: "later_name", in: []string{"id", "id", "id_1"}, want: []string{"id", "id_2", "id_1"}},
		{name: "earlier_name", in: []string{"id_1", "id", "id"}, want: []string{"id_1", "id", "id_2"}},
		{name: "later_dup", in: []string{"id", "id", "id_1", "id"}, want: []string{"id", "id_2", "id_1", "id_3"}},
		{name: "case_insensitive", in: []string{"id", "ID", "Id_1"}, want: []string{"id", "ID_2", "Id_1"}},
		{name: "tpl_no_recurrence", tpl: "{{.Name}}", in: []string{"id", "id"}, want: []string{"id", "id"}},
		{
			name: "tpl_same_render", tpl: "{{.Name | snakecase}}{{with .Recurrence}}_{{.}}{{end}}",
			in: []string{"First Name", "first_name"}, want: []string{"first_name", "first_name_1"},
		},
		{
			name: "tpl_custom_suffix", tpl: "{{.Name}}{{with .Recurrence}}-{{.}}{{end}}",
			in: []string{"id", "id", "id-1"}, want: []string{"id", "id-2", "id-1"},
		},
		{
			name: "tpl_last_try", tpl: "{{.Name}}{{if ge .Recurrence 3}}_{{.Recurrence}}{{end}}",
			in: []string{"id", "id"}, want: []string{"id", "id_3"},
		},
		{name: "tpl_alpha", tpl: "{{.Alpha}}", in: []string{"id", "id"}, want: []string{"A", "B"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.tpl != "" {
				ctx = options.NewContext(ctx, options.Options{driver.OptIngestColRename.Key(): tc.tpl})
			}
			got, err := driver.MungeIngestColNames(ctx, tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestDetectHeaderRow_TextDates verifies that a date or time in the first row
// marks it as data when every column is text, including in layouts that sq
// doesn't ingest as a date, while names that merely mention a month or a
// number stay a header.
func TestDetectHeaderRow_TextDates(t *testing.T) {
	testCases := []struct {
		val  string
		want bool
	}{
		{"01/02/2024 3:04 PM", false},
		{"1/2/2024 3:04:05 PM", false},
		{"2024-01-02 10:00:00 UTC", false},
		{"2.1.2024 10:00 CET", false},
		{"1 Jan 2024", false},
		{"1-Jan-24", false},
		{"1 Jan 2024 10:00:00 UTC", false},
		{"2nd January 2024", false},
		{"10/Oct/2023:13:55:36 +0000", false},
		{"Jan 2 2024", false},
		{"January 2, 2024", false},
		{"Sept. 2, 2024", false},
		{"Wed Jan 3 2024", false},
		{"Wednesday, January 3, 2024", false},
		{"Wed, 03 Jan 2024 15:04:05 GMT", false},
		{"Wed Jan  3 15:04:05 UTC 2024", false},
		{"Jan  3 15:04:05", false},
		{"3:04 PM", false},
		{"3:04\u202fPM", false}, // Narrow no-break space, as some locales use.
		{"3:04:05 pm", false},
		{"3:04 p.m.", false},
		{"15:04 UTC", false},
		{"1/2/24 3 PM", false},
		{"Tue, 01/02/2024", false},
		{"Wednesday 3 January 2024", false},
		{"02JAN2024", false},
		{"02.Jan.2024", false},
		{"2024-Jan-02", false},
		{"2024 Jan 2", false},
		{"Jan-02-24", false},
		{"Jan 2, 24", false},
		{"02-JAN-24 10.30.00.000000 AM", false},
		{"02-JAN-2024 10.30.00 AM", false},
		{"Jan  2 2024 10:30:00:000AM", false},
		{"20240102T100000Z", false},
		{"2024-01-02 10:00:00 +0000 UTC", false}, // As time.Time.String formats it.
		{"2 Jan 2024 10:00:00 +0000 UTC", false},
		{"2024-01-02 10:00:00 America/New_York", false},
		{"2024-01-02T10:00:00+01:00[Europe/Paris]", false},
		{"2024-01-02 10:00:00 BRT", false},
		{"2024-01-02 10:00:00 INFO started", false},
		{"2024-01-02 10:00 +0000 UTC", false},
		{"2024-01-02 10:00 America/New_York", false},
		{"2024-01-02 10:00 BRT", false},
		{"Jan 2, 2024 at 3:04 PM", false},
		{"January 2, 2024 at 3:04:05 PM GMT+1", false},
		{"Wed Jan 03 2024 15:04:05 GMT+0000 (Coordinated Universal Time)", false},

		{"2024-01-02 10:00 to 11:00", true},
		{"Jan 3 15:04 Failover Status", true},
		{"10:00 open", true},
		{"09:00 UTC (Orders)", true},
		{"2024-01-02 10:00 (Orders)", true},
		{"9am", true}, // A bare hour, as in a timetable.
		{"3 PM", true},
		{"Mon 9 AM", true},
		{"2024 May 10-12", true},
		// Known limit: only English month names are recognized.
		{"2 janvier 2024", true},
		{"May", true},
		{"March 2024", true},
		{"Jan 2024 Sales", true},
		{"1 Jan 2024 Sales", true},
		{"Mark 1 2024", true},
		{"Decision 1 2024", true},
		{"Q1 2024", true},
		{"2024-01-02 balance", true},
		{"date", true},
	}

	for _, tc := range testCases {
		t.Run(tc.val, func(t *testing.T) {
			got, err := driver.DetectHeaderRow([][]string{{tc.val, "web"}, {"foo", "db"}, {"bar", "api"}})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
