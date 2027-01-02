package headerdetect

import (
	"strconv"
	"strings"
	"testing"
	"time"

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

// TestDetect_StepNames verifies that numbers that go up by the same step are
// names next to a name over numbers, such as one column per month.
func TestDetect_StepNames(t *testing.T) {
	for _, name := range []string{"store", "ID", "x", "region code"} {
		for _, step := range []int{1, 2, 5} {
			for count := minStepNames; count <= 24; count++ {
				rows := [][]string{{name}, {"101"}, {"102"}, {"103"}}
				for c := range count {
					rows[0] = append(rows[0], strconv.Itoa((c+1)*step))
					for i := range rows[1:] {
						rows[i+1] = append(rows[i+1], strconv.Itoa((c*389+i*271+17)%900))
					}
				}
				got, err := Detect(rows)
				require.NoError(t, err)
				require.True(t, got, "%s with %d names, each %d more", name, count, step)
			}
		}
	}

	// Without another sign, such numbers can be data.
	got, err := Detect([][]string{{"10", "1", "2", "3"}, {"11", "5", "9", "2"}, {"12", "8", "3", "7"}})
	require.NoError(t, err)
	require.False(t, got)
}

// TestDetect_DateNames verifies that dates, times and months above numbers are
// names, such as one column per day.
func TestDetect_DateNames(t *testing.T) {
	start := time.Date(2024, 1, 2, 9, 0, 0, 0, time.UTC)
	day := func(i int) time.Time { return start.AddDate(0, 0, i) }
	hour := func(i int) time.Time { return start.Add(time.Duration(i) * time.Hour) }
	month := func(i int) time.Time { return start.AddDate(0, i, 0) }
	testCases := []struct {
		layout string
		nth    func(int) time.Time
	}{
		{"2006-01-02", day},
		{"01/02/2006", day},
		{"2 Jan 2006", day},
		{"2006-01-02 15:04", hour},
		{time.RFC3339, hour},
		{"15:04", hour},
		{"3:04 PM", hour},
		{"2006-01", month},
		{"01/2006", month},
		{"Jan 2006", month},
		{"1/2", day},
		{"1/06", month},
	}
	for _, tc := range testCases {
		t.Run(tc.layout, func(t *testing.T) {
			for count := minDateNames; count <= 12; count++ {
				rows := [][]string{{"store"}, {"101"}, {"102"}, {"103"}}
				for c := range count {
					rows[0] = append(rows[0], tc.nth(c).Format(tc.layout))
					for i := range rows[1:] {
						rows[i+1] = append(rows[i+1], strconv.Itoa((c*389+i*271+17)%900)+".25")
					}
				}
				for n := 2; n <= len(rows); n++ {
					got, err := Detect(rows[:n])
					require.NoError(t, err)
					require.True(t, got, "%d names and %d rows", count, n)
				}
				// The same dates in a column of dates are data.
				got, err := Detect([][]string{{"101", rows[0][1]}, {"102", rows[0][2]}, {"103", rows[0][1]}})
				require.NoError(t, err)
				require.False(t, got)
			}
		})
	}
}

// TestDetect_Describe verifies that what DESCRIBE prints in MySQL has a header,
// although one of its columns is called Null.
func TestDetect_Describe(t *testing.T) {
	names := []string{"Field", "Type", "Null", "Key", "Default", "Extra"}
	columns := [][]string{
		{"actor_id", "smallint unsigned", "NO", "PRI", "NULL", "auto_increment"},
		{"first_name", "varchar(45)", "NO", "", "NULL", ""},
		{"last_name", "varchar(45)", "NO", "MUL", "NULL", ""},
		{"last_update", "timestamp", "NO", "", "CURRENT_TIMESTAMP", "on update CURRENT_TIMESTAMP"},
	}
	for n := 2; n <= len(columns); n++ {
		got, err := Detect(append([][]string{names}, columns[:n]...))
		require.NoError(t, err)
		require.True(t, got, "%d columns", n)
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
		{"March 2024", true},
		{"Jan 2024 Sales", true},
		{"1 Jan 2024 Sales", true},
		{"Mark 1 2024", true},
		{"Decision 1 2024", true},
		{"2024-01-02 balance", true},
		{"date", true},
		{"3 PM", true},
		{"2 janvier 2024", true},
		{"10:00 open", true},
		// Known limit: the model reads some names as data when there's so little
		// below them.
		{"2024-01-02 10:00 to 11:00", false},
		{"Q1 2024", false},
		{"Mon 9 AM", false},
		{"9am", false},
		{"May", false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Detect([][]string{{tc.name, "web"}, {"foo", "db"}, {"bar", "api"}})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
