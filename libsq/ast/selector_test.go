package ast

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/testh/tu"
)

func TestParse_TableSegment(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  string
	}{
		{`@q | .a.zzz`, `.zzz`},
		{`@q | .main.a`, `.a`},
		{`.a."two words"`, `."two words"`},
		{`@q | .a, .b`, `.b`},
		{`@q.a, @q.b`, `.b`},
		{`.a, .b | join(.c, .v)`, `.b`},
		{`.a, .b, .b | join(.b, .v)`, `.b`},
		{`@q.a, @other.b | join(.b, .v)`, `.b`},
		{`.a, .b:x | join(.b:y, .v)`, `.b`},
		{`.a, .b, .c | join(.b, .v)`, `.c`},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lgt.New(t), tc.input)
			require.ErrorContains(t, err, tc.want)
		})
	}

	a := mustParse(t, `@q.a, .b, @other.c | join(.b, .v) | join(@other.c, .v) | .a.v, .b.v`)
	require.Equal(t, "a", NewInspector(a).FindFirstTableSelector().Table().Table)
	require.Len(t, FindNodes[*JoinNode](a), 2)
	require.Len(t, FindNodes[*TblColSelectorNode](a), 2)
}

func TestColumnAlias(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in          string
		wantErr     bool
		wantColName string
		wantAlias   string
	}{
		{
			in:          `@sakila | .actor | .first_name:given_name`,
			wantColName: "first_name",
			wantAlias:   "given_name",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			t.Parallel()

			log := lgt.New(t)

			ast, err := Parse(log, tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			insp := NewInspector(ast)
			nodes := insp.FindNodes(typeColSelectorNode)
			require.Equal(t, 1, len(nodes))
			colSel, ok := nodes[0].(*ColSelectorNode)
			require.True(t, ok)

			require.Equal(t, tc.wantColName, colSel.ColName())
			require.Equal(t, tc.wantAlias, colSel.Alias())
		})
	}
}

func TestQuotedSelectorUnescaping(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in         string
		wantTbl    string
		wantCol    string
		wantHandle string
		wantErr    bool
	}{
		{
			in:      `@sakila | .actor | ."a\"b"`,
			wantCol: `a"b`,
		},
		{
			in:      `@sakila | .actor | ."c\\d"`,
			wantCol: `c\d`,
		},
		{
			in:      `@sakila | .actor | ."a\tb\nc"`,
			wantCol: "a\tb\nc",
		},
		{
			in:      `@sakila | .actor | ."\u0061\uD83D\uDE00"`,
			wantCol: "a\U0001F600",
		},
		{
			in:      `@sakila | .actor | ."my\"tbl"."col\\name"`,
			wantTbl: `my"tbl`,
			wantCol: `col\name`,
		},
		{
			in:         `@sakila."my\"tbl" | .col`,
			wantTbl:    `my"tbl`,
			wantCol:    `col`,
			wantHandle: `@sakila`,
		},
		{
			in:      `@sakila | .actor | .""`,
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			t.Parallel()

			log := lgt.New(t)
			parsed, err := Parse(log, tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			insp := NewInspector(parsed)
			if tc.wantHandle != "" {
				tblNodes := insp.FindNodes(typeTblSelectorNode)
				require.Len(t, tblNodes, 1)
				tblSel := tblNodes[0].(*TblSelectorNode)
				require.Equal(t, tc.wantTbl, tblSel.Table().Table)
				require.Equal(t, tc.wantHandle, tblSel.Handle())
				return
			}
			if tc.wantTbl != "" {
				nodes := insp.FindNodes(typeTblColSelectorNode)
				require.Len(t, nodes, 1)
				sel := nodes[0].(*TblColSelectorNode)
				require.Equal(t, tc.wantTbl, sel.TblName())
				require.Equal(t, tc.wantCol, sel.ColName())
				return
			}

			nodes := insp.FindNodes(typeColSelectorNode)
			require.Len(t, nodes, 1)
			colSel := nodes[0].(*ColSelectorNode)
			require.Equal(t, tc.wantCol, colSel.ColName())
		})
	}
}
