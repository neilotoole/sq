package headerdetect

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDetect verifies cases that the rules and the model once got wrong.
func TestDetect(t *testing.T) {
	blanks := strings.Repeat(",", 43)
	textNames := strings.Repeat("name,", 40)
	textValues := strings.Repeat("abc,", 40)

	testCases := []struct {
		name string
		csv  string
		want bool
	}{
		{"counts_that_look_like_years", "North,2023,2024\nSouth,1230,670\nEast,876,532\nWest,1232,181", false},
		{"null_marker_above_money", "Al,N/A\nBo,$5\nCy,$10\nDi,$23.45", false},
		{"null_marker_above_ints", "Al,N/A\nBo,5\nCy,10\nDi,23", false},
		{"null_marker_above_text", "NULL,$120\nPO-1001,$85\nPO-1002,$40", false},
		{"null_marker_next_to_name", "id,NULL\n1,x\n2,y\n3,z", true},
		{"blank_id_before_2", ",al@x.com\n2,bo@y.org\n3,cy@z.net", false},
		{
			"blank_columns_first",
			blanks + "id,age\n" + blanks + "70,28\n" + blanks + "71,45\n" + blanks + "72,36", true,
		},
		{
			"number_column_after_40",
			textNames + "id\n" + textValues + "70\n" + textValues + "71\n" + textValues + "72", true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var rows [][]string
			for line := range strings.SplitSeq(tc.csv, "\n") {
				rows = append(rows, strings.Split(line, ","))
			}
			got, err := Detect(rows)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestDetect_YearNames verifies that a column per year is enough for a header,
// however many there are, and whatever the other columns hold.
func TestDetect_YearNames(t *testing.T) {
	for _, tc := range []struct{ name, id string }{{"store", "1"}, {"ID", "A-1"}, {"x", "2.5"}, {"2014", "7"}} {
		for years := minYearNames; years <= 25; years++ {
			rows := [][]string{{tc.name}, {tc.id}, {tc.id + "1"}, {tc.id + "2"}}
			for y := range years {
				rows[0] = append(rows[0], strconv.Itoa(2000+y))
				for i := range rows[1:] {
					rows[i+1] = append(rows[i+1], strconv.Itoa(98+y*(3*i+7)))
				}
			}
			got, err := Detect(rows)
			require.NoError(t, err)
			require.True(t, got, "%s with %d years", tc.name, years)
		}
	}
}

// TestDetect_TimeNames checks names that mention a month, a number or a time,
// above a small table of text.
func TestDetect_TimeNames(t *testing.T) {
	testCases := []struct {
		name string
		want bool
	}{
		{"Jan 3 15:04 Failover Status", true},
		{"09:00 UTC (Orders)", true},
		{"2024-01-02 10:00 (Orders)", true},
		{"2024 May 10-12", true},
		{"May", true},
		{"March 2024", true},
		{"Jan 2024 Sales", true},
		{"1 Jan 2024 Sales", true},
		{"Mark 1 2024", true},
		{"Decision 1 2024", true},
		{"2024-01-02 balance", true},
		{"date", true},
		{"3 PM", true},
		// Known limit: the model reads some names with a date or an hour, as in
		// a timetable, as data when there's so little below them.
		{"2024-01-02 10:00 to 11:00", false},
		{"2 janvier 2024", false},
		{"Q1 2024", false},
		{"10:00 open", false},
		{"9am", false},
		{"Mon 9 AM", false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Detect([][]string{{tc.name, "web"}, {"foo", "db"}, {"bar", "api"}})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
