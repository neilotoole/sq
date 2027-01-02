package headerdetect

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestIsSureData verifies that a date or time in the first row marks it as data
// when every column is text, including in layouts that sq doesn't ingest as a
// date, while names that merely mention a month or a number don't.
func TestIsSureData(t *testing.T) {
	testCases := []struct {
		val  string
		want bool
	}{
		{"01/02/2024 3:04 PM", true},
		{"1/2/2024 3:04:05 PM", true},
		{"2024-01-02 10:00:00 UTC", true},
		{"2.1.2024 10:00 CET", true},
		{"1 Jan 2024", true},
		{"1-Jan-24", true},
		{"1 Jan 2024 10:00:00 UTC", true},
		{"2nd January 2024", true},
		{"10/Oct/2023:13:55:36 +0000", true},
		{"Jan 2 2024", true},
		{"January 2, 2024", true},
		{"Sept. 2, 2024", true},
		{"Wed Jan 3 2024", true},
		{"Wednesday, January 3, 2024", true},
		{"Wed, 03 Jan 2024 15:04:05 GMT", true},
		{"Wed Jan  3 15:04:05 UTC 2024", true},
		{"Jan  3 15:04:05", true},
		{"3:04 PM", true},
		{"3:04\u202fPM", true}, // Narrow no-break space, as some locales use.
		{"3:04:05 pm", true},
		{"3:04 p.m.", true},
		{"15:04 UTC", true},
		{"1/2/24 3 PM", true},
		{"Tue, 01/02/2024", true},
		{"Wednesday 3 January 2024", true},
		{"02JAN2024", true},
		{"02.Jan.2024", true},
		{"2024-Jan-02", true},
		{"2024 Jan 2", true},
		{"Jan-02-24", true},
		{"Jan 2, 24", true},
		{"02-JAN-24 10.30.00.000000 AM", true},
		{"02-JAN-2024 10.30.00 AM", true},
		{"Jan  2 2024 10:30:00:000AM", true},
		{"20240102T100000Z", true},
		{"2024-01-02 10:00:00 +0000 UTC", true}, // As time.Time.String formats it.
		{"2 Jan 2024 10:00:00 +0000 UTC", true},
		{"2024-01-02 10:00:00 America/New_York", true},
		{"2024-01-02T10:00:00+01:00[Europe/Paris]", true},
		{"2024-01-02 10:00:00 BRT", true},
		{"2024-01-02 10:00:00 INFO started", true},
		{"2024-01-02 10:00 +0000 UTC", true},
		{"2024-01-02 10:00 America/New_York", true},
		{"2024-01-02 10:00 BRT", true},
		{"Jan 2, 2024 at 3:04 PM", true},
		{"January 2, 2024 at 3:04:05 PM GMT+1", true},
		{"Wed Jan 03 2024 15:04:05 GMT+0000 (Coordinated Universal Time)", true},

		{"2024-01-02 10:00 to 11:00", false},
		{"Jan 3 15:04 Failover Status", false},
		{"10:00 open", false},
		{"09:00 UTC (Orders)", false},
		{"2024-01-02 10:00 (Orders)", false},
		{"9am", false}, // A bare hour, as in a timetable.
		{"3 PM", false},
		{"Mon 9 AM", false},
		{"2024 May 10-12", false},
		// Known limit: only English month names are recognized.
		{"2 janvier 2024", false},
		{"May", false},
		{"March 2024", false},
		{"Jan 2024 Sales", false},
		{"1 Jan 2024 Sales", false},
		{"Mark 1 2024", false},
		{"Decision 1 2024", false},
		{"Q1 2024", false},
		{"2024-01-02 balance", false},
		{"date", false},

		{"1e309", true},
		{"a@x.com ", true},
		{"https://x.com/1", true},
		{"NULL", true},
		{"n/a", true},
		{`\N`, true},
		{"n/a ", true},
		{"nullable", false},
		{"Null", false}, // A column name in what DESCRIBE prints in MySQL.
	}

	for _, tc := range testCases {
		t.Run(tc.val, func(t *testing.T) {
			require.Equal(t, tc.want, isSureData(tc.val))
			if !tc.want {
				return
			}
			got, err := Detect([][]string{{tc.val, "name"}, {"foo", "db"}, {"bar", "api"}})
			require.NoError(t, err)
			require.False(t, got)
		})
	}
}

// TestHeaderEvidence verifies what the model is told about the first row.
func TestHeaderEvidence(t *testing.T) {
	testCases := []struct {
		name string
		rows [][]string
		want Evidence
	}{
		{"text_over_ints", [][]string{{"id", "name"}, {"1", "Alice"}}, OtherKind},
		{"text_over_money", [][]string{{"price"}, {"$1,234.50"}}, OtherKind},
		{"percent_over_ints", [][]string{{"25%", "50%"}, {"1", "2"}}, OtherKind},
		{"percent_over_percents", [][]string{{"25%", "50%"}, {"1", "2%"}, {"3%", "4"}}, SameKinds},
		{"int_over_ints", [][]string{{"1", "Alice"}, {"2", "Bob"}}, SameKinds},
		{"int_over_text", [][]string{{"1", "x"}, {"foo", "2"}}, OtherKind},
		{"blank_over_ints", [][]string{{"", "name"}, {"1", "Alice"}}, SameKinds},
		{"narrower_first_row", [][]string{{"a"}, {"b", "c"}}, SameKinds},

		{"names", [][]string{{"name", "city"}, {"Alice", "Paris"}}, AllText},
		{"duplicate_names", [][]string{{"name", "name"}, {"Alice", "Bob"}}, AllText},
		{"names_over_blanks", [][]string{{"name", "note"}, {"Alice", ""}}, AllText},
		{"repeated", [][]string{{"Paris"}, {"Oslo"}, {"Paris"}}, Repeats},
		{"repeated_with_spaces", [][]string{{"Paris "}, {"Oslo"}, {" Paris"}}, Repeats},
		{"blank_name", [][]string{{"name", " "}, {"Alice", "Paris"}}, OddName},
		{"no_letters", [][]string{{"name", "#"}, {"Alice", "Paris"}}, OddName},
		{"bool_name", [][]string{{"name", "no"}, {"Alice", "Paris"}}, OddName},
		{"len_100", [][]string{{strings.Repeat("é", 100)}, {"Alice"}}, AllText},
		{"len_101", [][]string{{strings.Repeat("é", 101)}, {"Alice"}}, OddName},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := headerEvidence(tc.rows)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestPlainNumber(t *testing.T) {
	testCases := []struct{ in, want string }{
		{"23,045", "23045"},
		{"$5", "5"},
		{"-$1,234.50", "-1234.50"},
		{"12 %", "12"},
		{"$\t5", "5"},
		{"5%\n", "5"},
		{".5%", ".5"},
		{"5", "5"},
		{"", ""},
		{"$", "$"},
		{"1,2", "1,2"},
		{"1,2345", "1,2345"},
		{"5 apples", "5 apples"},
		{"1 234", "1 234"},
	}
	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, plainNumber(tc.in))
		})
	}
}

func TestHasRowNumbers(t *testing.T) {
	testCases := []struct {
		name string
		rows [][]string
		want bool
	}{
		{"from_0", [][]string{{"", "a"}, {"0", "x"}, {"1", "y"}}, true},
		{"from_1", [][]string{{" ", "a"}, {"1", "x"}, {"2", "y"}, {"3", "z"}}, true},
		{"from_2", [][]string{{"", "a"}, {"2", "x"}, {"3", "y"}}, false},
		{"from_7", [][]string{{" ", "a"}, {"7", "x"}, {"8", "y"}, {"9", "z"}}, false},
		{"gap", [][]string{{"", "a"}, {"0", "x"}, {"2", "y"}}, false},
		{"not_numbers", [][]string{{"", "a"}, {"x", "x"}, {"y", "y"}}, false},
		{"two_blank_names", [][]string{{"", "a", ""}, {"0", "x", "p"}, {"1", "y", "q"}}, false},
		{"no_blank_name", [][]string{{"n", "a"}, {"0", "x"}, {"1", "y"}}, false},
		{"one_column", [][]string{{""}, {"0"}, {"1"}}, false},
		{"one_data_row", [][]string{{"", "a"}, {"0", "x"}}, false},
		{"empty_row", [][]string{{"", "a"}, {"0", "x"}, {}}, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, hasRowNumbers(tc.rows))
		})
	}
}

func TestHasPercentNames(t *testing.T) {
	testCases := []struct {
		name string
		rows [][]string
		want bool
	}{
		{"quartiles", [][]string{{"25%", "50%"}, {"1.5", "2.5"}, {"3.5", "4.5"}}, true},
		{"after_name", [][]string{{"city", "25%", "50%"}, {"Oslo", "1", "2"}}, true},
		{"words", [][]string{{"Growth in %", "Share %"}, {"1.5", "2"}}, true},
		{"some_blank_below", [][]string{{"25%", "50%"}, {"", "2"}, {"3", ""}}, true},
		{"one", [][]string{{"city", "25%"}, {"Oslo", "1"}}, false},
		{"percentages_below", [][]string{{"25%", "50%"}, {"1%", "2%"}, {"3", "4"}}, false},
		{"over_text", [][]string{{"25%", "50%"}, {"low", "high"}}, false},
		{"over_blanks", [][]string{{"25%", "50%"}, {"", ""}}, false},
		{"ragged", [][]string{{"25%", "50%"}, {"1"}, {"2"}}, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, hasPercentNames(tc.rows))
		})
	}
}

func TestHasDateNames(t *testing.T) {
	testCases := []struct {
		name string
		rows string
		want bool
	}{
		{"days", "store|2024-01-01|2024-01-02;A|800.26|163.07;B|696.14|256.03", true},
		{"days_us", "01/02/2024|01/03/2024;8|16;6|25", true},
		{"days_words", "store|1 Jan 2024|2 Jan 2024;A|8|16", true},
		{"hours", "store|09:00|10:00;A|8|16", true},
		{"timestamps", "store|2024-01-01 09:00:00|2024-01-01 10:00:00;A|8|16", true},
		{"months", "store|2024-01|2024-02;A|8|16", true},
		{"months_year_last", "store|01/2024|02/2024;A|8|16", true},
		{"months_words", "store|Jan 2024|Feb-24;A|8|16", true},
		{"months_two_digits", "store|7/13|8/13;A|8|16", true},
		{"no_year", "store|1/30|1/31;A|8|16", true},
		{"apart", "store|2024-01-01|note|2024-01-02;A|8|x|16", true},
		{"over_money", "store|2024-01-01|2024-01-02;A|$8.50|1,163", true},
		{"one", "store|2024-01-01|total;A|8|16", false},
		{"one_over_text", "store|2024-01-01|2024-01-02;A|8|x", false},
		{"over_dates", "1|2024-01-01|2024-01-02;2|2024-01-03|2024-01-04", false},
		{"over_blanks", "1|2024-01-01|2024-01-02;2||", false},
		{"numbers", "store|4.54|5.25|20240102;A|8|16|9", false},
		{"not_dates", "store|2024-13|13/2024|1899-01|May|0/5|45/2;A|8|16|9|7|3|4", false},
		{"ranges", "state|0-17|18-25|65+;A|8|16|9", false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var rows [][]string
			for row := range strings.SplitSeq(tc.rows, ";") {
				rows = append(rows, strings.Split(row, "|"))
			}
			require.Equal(t, tc.want, hasDateNames(rows))
		})
	}
}

func TestHasStepNames(t *testing.T) {
	testCases := []struct {
		names string
		want  bool
	}{
		{"store,1,2,3", true},
		{"store,0,5,10", true},
		{"1,2,3,total", true},
		{"store, 1 , 2 , 3 ", true},
		{"1,2,3", true},
		{"store,7,1,2,3", false}, // Another number, so the run can be chance.
		{"store,1,2,3,7", false},
		{"store,1,2,3,4.54", false},
		{"store,1,2", false},
		{"store,1,2,total,3", false},
		{"store,1,2,4,5,7", false},
		{"store,3,2,1", false},
		{"store,5,5,5", false},
		{"store,1.5,2.5,3.5", false},
	}
	for _, tc := range testCases {
		t.Run(tc.names, func(t *testing.T) {
			require.Equal(t, tc.want, hasStepNames([][]string{strings.Split(tc.names, ",")}))
		})
	}
}

func TestHasYearNames(t *testing.T) {
	testCases := []struct {
		name string
		rows [][]string
		want bool
	}{
		{"up", [][]string{{"state", "2022", "2023", "2024"}, {"NY", "1", "2", "3"}}, true},
		{"down", [][]string{{"2024", "2023", "2022"}, {"1.5", "2", "3"}}, true},
		{"pair", [][]string{{"state", "2023", "2024"}, {"NY", "1", "2"}}, false},
		{"turns_around", [][]string{{"2023", "2024", "2023", "2022"}, {"1", "2", "3", "4"}}, true},
		{"back_and_forth", [][]string{{"2023", "2024", "2023"}, {"1", "2", "3"}}, false},
		{"over_years", [][]string{{"2022", "2023", "2024"}, {"2021", "2022", "2023"}, {"2020", "2021", "2022"}}, false},
		{"over_blanks", [][]string{{"2022", "2023", "2024"}, {"", "", ""}}, false},
		{"signed", [][]string{{"+2022", "+2023", "+2024"}, {"+1200", "+900", "+800"}}, false},
		{"gap", [][]string{{"2020", "2022", "2024"}, {"1", "2", "3"}}, false},
		{"not_years", [][]string{{"1", "2", "3"}, {"30", "40", "50"}}, false},
		{"one_year", [][]string{{"state", "2024"}, {"NY", "1"}}, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, hasYearNames(tc.rows))
		})
	}
}
