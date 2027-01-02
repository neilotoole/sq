package ast

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
)

// TestParse_CountFunc verifies the FuncNode that each form of count and
// count_unique produces. The '*' of count(*) mustn't become a child: count(*)
// is the same as count().
func TestParse_CountFunc(t *testing.T) {
	testCases := []struct {
		input     string
		wantName  string
		wantAlias string
		wantKids  int
	}{
		{input: `@q.a | count`, wantName: FuncNameCount, wantAlias: "count"},
		{input: `@q.a | count()`, wantName: FuncNameCount, wantAlias: "count"},
		{input: `@q.a | count(*)`, wantName: FuncNameCount, wantAlias: "count"},
		{input: `@q.a | count( * )`, wantName: FuncNameCount, wantAlias: "count"},
		{input: `@q.a | count(*):n`, wantName: FuncNameCount, wantAlias: "n"},
		{input: `@q.a | count:n`, wantName: FuncNameCount, wantAlias: "n"},
		{input: `@q.a | count(.v)`, wantName: FuncNameCount, wantKids: 1},
		{input: `@q.a | count(.v):n`, wantName: FuncNameCount, wantAlias: "n", wantKids: 1},
		{
			input: `@q.a | count_unique(.v)`, wantName: FuncNameCountUnique,
			wantAlias: "count_unique(.v)", wantKids: 1,
		},
		{input: `@q.a | count_unique(.v):n`, wantName: FuncNameCountUnique, wantAlias: "n", wantKids: 1},
		{
			input: `@q.a | count_unique(.v):count_unique`, wantName: FuncNameCountUnique,
			wantAlias: "count_unique", wantKids: 1,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), tc.input)
			require.NoError(t, err)

			fns := FindNodes[*FuncNode](a)
			require.Len(t, fns, 1)
			require.Equal(t, tc.wantName, fns[0].FuncName())
			require.Equal(t, tc.wantAlias, fns[0].Alias())
			require.Len(t, fns[0].Children(), tc.wantKids)
		})
	}
}

// TestParse_CountKeywordColumns verifies that a column named after the count
// or count_unique keyword is still a selector.
func TestParse_CountKeywordColumns(t *testing.T) {
	for _, input := range []string{
		`@q.a | .count`,
		`@q.a | .count_unique`,
		`@q.a | .count, .count_unique`,
		`@q.a | count_unique(.count_unique)`,
	} {
		t.Run(input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), input)
			require.NoError(t, err)
			require.NotEmpty(t, FindNodes[*ColSelectorNode](a))
		})
	}
}

// TestParse_FuncStarArg verifies that '*' is an error as the argument of
// count_unique, or of a portable function such as sum, but not of a
// proprietary function such as _count.
func TestParse_FuncStarArg(t *testing.T) {
	for _, input := range []string{
		`@q.a | _count(*)`,
		`@q.a | _count(*):n`,
	} {
		t.Run(input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), input)
			require.NoError(t, err)
		})
	}

	testCases := []struct {
		input string
		start int
	}{
		{input: `@q.a | sum(*)`, start: 11},
		{input: `@q.a | max(*):m`, start: 11},
		{input: `@q.a | where(contains(*))`, start: 22},
		{input: `@q.a | count_unique(*)`, start: 20},
	}
	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			require.Equal(t, "unexpected '*'", pe.First().Msg)
			require.Equal(t, &Span{Start: tc.start, Stop: tc.start}, pe.First().Span)
		})
	}
}

// TestParse_CountInExpr verifies that count and count_unique with parentheses
// are accepted wherever an expression is, and that the bare count isn't.
func TestParse_CountInExpr(t *testing.T) {
	for _, input := range []string{
		`@q.a | .v, count | group_by(.v) | having(count(.v) > 3)`,
		`@q.a | .v, count | group_by(.v) | having(count() > 3)`,
		`@q.a | .v, count | group_by(.v) | having(count(*) > 3)`,
		`@q.a | .v, count | group_by(.v) | having(count_unique(.v) > 1)`,
		`@q.a | where(count(.v) > 3)`,
		`@q.a | count(.v) + 1`,
		`@q.a | 1 + count(*):n`,
		`@q.a | -count_unique(.v)`,
		`@q.a | _coalesce(count(.v), 0)`,
	} {
		t.Run(input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), input)
			require.NoError(t, err)

			fns := FindNodes[*FuncNode](a)
			require.NotEmpty(t, fns)
			for _, fn := range fns {
				for _, child := range fn.Children() {
					_, isOp := child.(*OperatorNode)
					require.False(t, isOp, "the * of count(*) is not an operator")
				}
			}
		})
	}

	for _, input := range []string{
		`@q.a | count + 1`,
		`@q.a | .v | group_by(.v) | having(count > 3)`,
		`@q.a | count_unique(*) + 1`,
		`@q.a | count_unique(.v, .w) + 1`,
		`@q.a | count(.v:n) + 1`,
	} {
		t.Run(input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), input)
			require.Error(t, err)
		})
	}
}
