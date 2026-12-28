package libsq

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
)

// TestWholeNumber checks that wholeNumber returns the exact value of a large
// number, whichever form it has. The other cases are in
// TestQuery_rowRange_argValue.
func TestWholeNumber(t *testing.T) {
	testCases := map[string]int{
		"9007199254740993":          9007199254740993,
		"9007199254740993.0":        9007199254740993,
		"9.007199254740993e15":      9007199254740993,
		"9007199254740993000E-3":    9007199254740993,
		"0.0009007199254740993e+19": 9007199254740993,
		"9223372036854775806":       math.MaxInt - 1,
		"9223372036854775807.0":     math.MaxInt,
		"9223372036854775808":       math.MaxInt,
		"9223372036854775808.0":     math.MaxInt,
	}
	for in, want := range testCases {
		t.Run(in, func(t *testing.T) {
			got, ok := wholeNumber(in)
			require.True(t, ok)
			require.Equal(t, want, got)
		})
	}
}

func TestRangeEnd(t *testing.T) {
	require.Equal(t, 7, rangeEnd(&ast.RowRangeNode{Offset: 5, Limit: 2}))
	require.Equal(t, math.MaxInt, rangeEnd(&ast.RowRangeNode{Offset: math.MaxInt - 1, Limit: 1}))
	require.Equal(t, math.MaxInt, rangeEnd(&ast.RowRangeNode{Offset: math.MaxInt, Limit: 1}))
	require.Equal(t, math.MaxInt, rangeEnd(&ast.RowRangeNode{Offset: 5, Limit: math.MaxInt}))
}
