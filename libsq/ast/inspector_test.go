package ast

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInspector_findTableSegments(t *testing.T) {
	const q1 = `@mydb1 | .user | .uid, .username`

	ast, err := buildInitialAST(t, q1)
	require.Nil(t, err)
	err = NewWalker(ast).AddVisitor(typeSelectorNode, narrowTblSel).Walk()
	require.Nil(t, err)

	insp := NewInspector(ast)

	segs := ast.Segments()
	require.Equal(t, 3, len(segs))

	selSegs := insp.FindTableSegments()
	require.Equal(t, 1, len(selSegs), "should be 1 table segment: the tbl sel segment")
	finalSelSeg, err := insp.FindFinalTableSegment()
	require.Nil(t, err)
	require.Equal(t, selSegs[0], finalSelSeg)
}

// TestInspector_FindInputHandles verifies which sources a query reads,
// given @active as the active source.
func TestInspector_FindInputHandles(t *testing.T) {
	const active = "@active"
	testCases := []struct {
		input string
		want  []string
	}{
		{input: "@sakila.actor", want: []string{"@sakila"}},
		{input: "@sakila | .actor", want: []string{"@sakila"}},
		{input: ".actor", want: []string{active}},
		{input: ".actor | .first_name", want: []string{active}},
		{input: "1+2", want: []string{active}},
		{input: "@b.actor | join(@a.film_actor, .actor_id)", want: []string{"@b", "@a"}},
		{input: "@x.actor | join(.film_actor, .actor_id)", want: []string{"@x"}},
		{input: ".actor | join(@nope.film, .actor_id)", want: []string{"@nope", active}},
		{input: "@active.actor", want: []string{active}},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			a := mustParse(t, tc.input)
			require.Equal(t, tc.want, NewInspector(a).FindInputHandles(active))
			require.Equal(t, NewInspector(a).FindHandles(), NewInspector(a).FindInputHandles(""))
		})
	}
}

func TestInspector_FindHandles(t *testing.T) {
	testCases := []struct {
		input string
		want  []string
	}{
		{input: "@sakila | .actor", want: []string{"@sakila"}},
		{input: "@sakila.actor", want: []string{"@sakila"}},
		{input: "@missing_first.actor | @missing_later", want: []string{"@missing_first", "@missing_later"}},
		{input: "@b.actor | join(@a.film_actor, .actor_id)", want: []string{"@b", "@a"}},
		{input: ".actor | join(@nope.film, .actor_id)", want: []string{"@nope"}},
		{input: "@sakila | @sakila.actor", want: []string{"@sakila"}},
		{input: "@x.actor | join(.film_actor, .actor_id)", want: []string{"@x"}},
		{input: ".actor | .first_name", want: nil},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			a := mustParse(t, tc.input)
			got := NewInspector(a).FindHandles()
			if len(tc.want) == 0 {
				require.Empty(t, got)
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}
