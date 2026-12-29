package ast

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/testh/tu"
)

// TestRowRange tests the row range mechanism.
//
//	[]       select all rows (no range)
//	[1]      select row[1]
//	[10:15]  select rows 10 thru 15
//	[0:15]   select rows 0 thru 15
//	[:15]    same as above (0 thru 15)
//	[10:]    select all rows from 10 onwards
func TestRowRange(t *testing.T) {
	testCases := []struct {
		in           string
		wantRowRange bool
		wantOffset   int
		wantLimit    int
	}{
		{".actor | .[]", false, 0, 0},
		{".actor | .[2]", true, 2, 1},
		{".actor | .[1:3]", true, 1, 2},
		{".actor | .[0:3]", true, 0, 3},
		{".actor | .[:3]", true, 0, 3},
		{".actor | .[2:]", true, 2, -1},
		// A range that ends before it starts has no rows.
		{".actor | .[2:2]", true, 2, 0},
		{".actor | .[2:1]", true, 2, 0},
		{".actor | .[5:2]", true, 5, 0},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			ast := mustParse(t, tc.in)
			insp := NewInspector(ast)
			nodes := insp.FindNodes(typeRowRangeNode)

			if !tc.wantRowRange {
				require.Empty(t, nodes)
				return
			}

			require.Len(t, nodes, 1)
			rr, ok := nodes[0].(*RowRangeNode)
			require.True(t, ok)

			require.Equal(t, tc.wantOffset, rr.Offset)
			require.Equal(t, tc.wantLimit, rr.Limit)
		})
	}
}

// TestRowRange_LeadingZeros verifies that a row range number with a leading
// zero, such as 01, is an error.
func TestRowRange_LeadingZeros(t *testing.T) {
	testCases := []struct {
		in      string
		wantMsg string
	}{
		{in: ".actor | .[01]", wantMsg: "unexpected '01'"},
		{in: ".actor | .[01:002]", wantMsg: "unexpected '01'"},
		{in: ".actor | .[1:02]", wantMsg: "unexpected '02'"},
		{in: ".actor | .[:02]", wantMsg: "unexpected '02'"},
		{in: ".actor | .[00]", wantMsg: "unexpected '00'"},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.in)
			require.Error(t, err)
			var pe *ParseError
			require.ErrorAs(t, err, &pe)
			require.Equal(t, tc.wantMsg, pe.First().Msg)
		})
	}
}

// TestRowRange_Args verifies that a query variable can be any bound of a row
// range, and that Resolve sets the offset and limit from its value.
func TestRowRange_Args(t *testing.T) {
	testCases := []struct {
		in         string
		wantOffset int
		wantLimit  int
	}{
		{".actor | .[$two]", 2, 1},
		{".actor | .[$two:]", 2, -1},
		{".actor | .[:$two]", 0, 2},
		{".actor | .[$two:$five]", 2, 3},
		{".actor | .[1:$five]", 1, 4},
		{".actor | .[$two:3]", 2, 1},
		{".actor | .[ $two : $five ]", 2, 3},
		{".actor | .[$five:$two]", 5, 0},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			rrs := FindNodes[*RowRangeNode](mustParse(t, tc.in))
			require.Len(t, rrs, 1)
			require.NoError(t, rrs[0].Resolve(func(arg *ArgNode) (int, error) {
				return map[string]int{"two": 2, "five": 5}[arg.Key()], nil
			}))
			require.Equal(t, tc.wantOffset, rrs[0].Offset)
			require.Equal(t, tc.wantLimit, rrs[0].Limit)
		})
	}

	_, err := Parse(lg.Discard(), ".actor | .[$two+1]")
	require.ErrorContains(t, err, "unexpected '+'")
}
