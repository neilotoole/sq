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

// TestDetectHeaderRow verifies how the CSV and XLSX drivers detect a header
// row. These tables are clear to a person, unless a comment says otherwise. If
// a change to the rules or the model breaks one, that isn't always wrong, but it
// needs a reason. See #2078 and #2458.
func TestDetectHeaderRow(t *testing.T) {
	const (
		uuid1 = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		uuid2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	)

	// A number too large for float64 makes the column below the first row
	// text, but sampling "1e3" first rules out decimal, so the whole column
	// reads as float.
	huge := "17976931348623158079" + strings.Repeat("0", 289)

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
		{"uuid_over_text", [][]string{{uuid1}, {"freeform"}, {"other"}}, false},
		{"two_rows_number_text", [][]string{{"1"}, {"foo"}}, false},
		{"zero_rows", nil, false},
		{"one_row", [][]string{{"a", "b"}}, false},
		{"all_blank_col", [][]string{{"", "x"}, {"", "y"}, {"", "z"}}, false},
		{"number_over_text_by_sample_order", [][]string{{"1e3"}, {huge}, {"1e3"}}, false},
		{"first_row_wider", [][]string{{"Alice", "1"}, {"Bob"}, {"Cara"}}, false},
		{"empty_second_row_only", [][]string{{"id"}, {}}, false},
		{"empty_first_row", [][]string{{}, {"1"}}, false},

		{"date_over_datetimes", [][]string{{"2024-01-01"}, {"2024-01-02T10:00:00Z"}, {"2024-01-03T10:00:00Z"}}, false},
		{"record_over_record", [][]string{{"1", "web"}, {"2", "db"}}, false},
		{"money_over_money", [][]string{{"$1,234.50", "12%"}, {"$5", "7%"}, {"$23,045", "8.5%"}}, false},

		// Known limit: still taken for a header, as before #2078.
		{"true_over_ones_zeros", [][]string{{"true"}, {"1"}, {"0"}}, true},

		// Header: only the first name is blank, over row numbers.
		{"pandas_index", [][]string{{"", "name", "city"}, {"0", "Alice", "Paris"}, {"1", "Bob", "Oslo"}}, true},
		{"r_index", [][]string{{"", "mpg", "cyl"}, {"1", "21", "6"}, {"2", "22.8", "4"}}, true},
		{"spaces_index", [][]string{{"  ", "x"}, {"1", "a"}, {"2", "b"}}, true},

		// Header: these names fit the columns below them.
		{"bool_name_over_text", [][]string{{"no", "name"}, {"A1", "Alice"}, {"A2", "Bob"}}, true},
		{"year_over_text", [][]string{{"2024", "2025"}, {"open", "closed"}, {"pending", "open"}}, true},
		{"year_over_ints", [][]string{{"2023", "2024"}, {"5", "7"}, {"11", "3"}}, true},
		{"year_name_over_blank_col", [][]string{{"2024", "name"}, {"", "Alice"}, {"", "Bob"}}, true},

		{"text_over_ints_and_spaces", [][]string{{"id", "2024"}, {"12", "open"}, {" ", "pending"}}, true},

		// Header: the first row doesn't fit some column below it.
		{"text_over_ints", [][]string{{"id", "name"}, {"1", "Alice"}, {"2", "Bob"}}, true},
		{"text_over_mixed_numeric", [][]string{{"x"}, {"3"}, {"1.5"}}, true},
		{"multi_col_header", [][]string{{"", "name", "age"}, {"x", "Alice", "30"}, {"y", "Bob", "40"}}, true},
		{"two_rows_header", [][]string{{"a", "b"}, {"1", "2"}}, true},
		{"ragged_rows", [][]string{{"id"}, {"1", "extra"}, {"2"}}, true},
		{"empty_second_row", [][]string{{"id"}, nil, {"1"}}, true},
		{"text_over_uuids", [][]string{{"local-key"}, {uuid1}, {uuid2}}, true},
		{"text_over_money", [][]string{{"price"}, {"$1,234.50"}, {"$5"}}, true},
		{"text_over_percents", [][]string{{"share"}, {"12%"}, {"7.5 %"}}, true},

		// All text: a header.
		{"text_header", [][]string{{"name", "city"}, {"alice", "Paris"}, {"bob", "Oslo"}}, true},
		{"text_header_title_case", [][]string{{"First Name", "City"}, {"Alice", "Paris"}, {"Bob", "Oslo"}}, true},
		{"text_header_one_data_row", [][]string{{"name", "city"}, {"alice", "Paris"}}, true},
		{"text_header_dup_names", [][]string{{"name", "city", "name"}, {"alice", "Paris", "bob"}}, true},
		{"text_header_over_blank_col", [][]string{{"name", "notes"}, {"alice", ""}, {"bob", ""}}, true},
		{"text_header_over_uuids", [][]string{{"id", "name"}, {uuid1, "Alice"}, {uuid2, "Bob"}}, true},
		{"text_header_spanish", [][]string{{"nombre", "ciudad"}, {"Ana", "Madrid"}, {"Luis", "Sevilla"}}, true},
		{"text_header_arabic", [][]string{{"الاسم", "المدينة"}, {"أحمد علي", "القاهرة"}, {"سارة حسن", "بيروت"}}, true},
		{"text_header_trailing_delim", [][]string{{"name", "city", ""}, {"alice", "Paris", ""}}, true},

		// All text: data.
		{"text_headerless_plain", [][]string{{"Afghanistan"}, {"Algeria"}, {"Angola"}}, false},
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
		{"text_long", [][]string{{strings.Repeat("x", 101)}, {"alice"}, {"bob"}}, false},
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

		// Known limit: a header isn't detected in some tiny tables of text.
		{"text_header_one_word", [][]string{{"fruit"}, {"apple"}}, false},
		{"text_header_letters", [][]string{{"k", "v"}, {"a", "b"}}, false},
		{"text_header_japanese", [][]string{{"名前", "都市"}, {"山田太郎", "東京"}, {"鈴木花子", "大阪"}}, false},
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
