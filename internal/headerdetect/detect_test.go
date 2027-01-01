package headerdetect

import (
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

// TestDetect_TimeNames checks names that mention a month, a number or a time,
// above a small table of text.
func TestDetect_TimeNames(t *testing.T) {
	testCases := []struct {
		name string
		want bool
	}{
		{"2024-01-02 10:00 to 11:00", true},
		{"Jan 3 15:04 Failover Status", true},
		{"09:00 UTC (Orders)", true},
		{"2024-01-02 10:00 (Orders)", true},
		{"2024 May 10-12", true},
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
		// Known limit: the model reads some names with an hour, as in a
		// timetable, as data when there's so little below them.
		{"10:00 open", false},
		{"9am", false},
		{"3 PM", false},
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
