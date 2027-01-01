package ast

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
)

// TestParse_JoinCol verifies the join condition that's parsed from only a
// column, with or without its table name. It checks the last join.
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
		{"join(.c, .id) | join(.b, .a.id)", "a.id == b.id"},
		{"join(.c, .id) | join(.b, .c.id)", "c.id == b.id"},
		// A name that's an earlier table's is that table, even if the joined
		// table has the same one.
		{"join(@h.a, .a.id)", "a.id == a.id"},
		{"join(.c, .id) | join(@h.a, .a.id)", "a.id == a.id"},
		{"join(.c:b, .id) | join(@h.b, .b.id)", "b.id == b.id"},
		// An exact match comes before one that ignores case.
		{"join(.b:A, .a.id)", "a.id == A.id"},
		{"join(.b:A, .A.id)", "id"},
		{"join(.b, .A.id)", "A.id == b.id"},
	} {
		t.Run(tc.join, func(t *testing.T) {
			a, err := Parse(lg.Discard(), "@q | .a | "+tc.join)
			require.NoError(t, err)
			joins := FindNodes[*JoinNode](a)
			require.NotEmpty(t, joins)
			pred := joins[len(joins)-1].Predicate()

			var got []string
			for _, child := range pred.Children() {
				require.Equal(t, pred, child.Parent())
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
