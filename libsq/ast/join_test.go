package ast

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
)

// TestParse_JoinCol verifies the join condition that's parsed from only a
// column, with or without its table name.
func TestParse_JoinCol(t *testing.T) {
	for _, tc := range []struct {
		join string
		want string // Each selector as table.column, and operators as they are.
	}{
		{"join(.b, .id)", "id"},
		{"join(.b, ((.id)))", "id"},
		{"join(.b, .b.id)", "id"},
		{"join(.b, .B.id)", "id"},
		{"join(.b, (.b.id))", "id"},
		{"join(.b:x, .x.id)", "id"},
		{"join(.b, .a.id)", "a.id == b.id"},
		{"join(.b, ((.a.id)))", "a.id == b.id"},
		// The alias replaces the table's name, so .b isn't the joined table.
		{"join(.b:x, .b.id)", "b.id == x.id"},
		{`join(@h.b, .a."my id")`, "a.my id == b.my id"},
		{"join(.b, .a.id == .b.a_id)", "a.id == b.a_id"},
		{"join(.b, !.b.id)", "! b.id"},
	} {
		t.Run(tc.join, func(t *testing.T) {
			a, err := Parse(lg.Discard(), "@q | .a | "+tc.join)
			require.NoError(t, err)
			joins := FindNodes[*JoinNode](a)
			require.Len(t, joins, 1)

			var got []string
			for _, child := range joins[0].Predicate().Children() {
				require.Equal(t, joins[0].Predicate(), child.Parent())
				switch child := child.(type) {
				case *TblColSelectorNode:
					got = append(got, child.TblName()+"."+child.ColName())
				case *ColSelectorNode:
					got = append(got, child.ColName())
				default:
					got = append(got, child.Text())
				}
			}
			require.Equal(t, tc.want, strings.Join(got, " "))
		})
	}
}
