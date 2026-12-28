package ast

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/lgt"
)

func TestSegment(t *testing.T) {
	const q1 = `@mydb1 | .user  | join(.address, .user.uid == .address.uid) | .uid, .username, .country`
	ast := mustParse(t, q1)

	segs := ast.Segments()
	assert.Equal(t, 4, len(segs))

	assert.Nil(t, ast.Segments()[0].Prev(), "first segment should not have a parent")
	assert.Equal(t, ast.Segments()[0], ast.Segments()[1].Prev())
	assert.Equal(t, ast.Segments()[1], ast.Segments()[2].Prev())

	assert.IsType(t, (*HandleNode)(nil), segs[0].Children()[0])
	assert.IsType(t, (*TblSelectorNode)(nil), segs[1].Children()[0])
	assert.IsType(t, (*JoinNode)(nil), segs[2].Children()[0])
	assert.IsType(t, (*ColSelectorNode)(nil), segs[3].Children()[0])
}

// TestParse_allRowsBeforeTable verifies that a table after the row range ".[]",
// which has no node, is an error, and doesn't cause a panic.
func TestParse_allRowsBeforeTable(t *testing.T) {
	for _, input := range []string{`@q | .[] | .a`, `.[] | .a`} {
		_, err := Parse(lgt.New(t), input)
		require.EqualError(t, err, "no selectable segments", input)
	}
}

// TestParse_Segments verifies that a query with an element that sq can't use is
// an error, rather than the element being ignored.
func TestParse_Segments(t *testing.T) {
	const notAtStart = " isn't at the start of the query"

	for _, tc := range []struct {
		input string
		// wantErr is empty if the query is valid.
		wantErr string
	}{
		{input: `.a`},
		{input: `@q.a`},
		{input: `@q | .a`},
		{input: `@q | @q.a`},
		// These have two handles that might name the same source. Package libsq
		// checks that: see checkStartSource.
		{input: `@active | @q.a`},
		{input: `@q | @o.a`},
		{input: `@q | schema(), catalog()`},
		{input: `@q | count`},
		{input: `.a, .b | join(.b, .v)`},
		{input: `@q | .a, .b | join(.b, .v)`},
		{input: `.a, @o.b | join(@o.b, .v)`},
		{input: `@q | .a, @o.b | join(@o.b, .v)`},
		{input: `@q | @q.a, @o.b | join(@o.b, .v)`},
		{input: `.a | .v, count | .v`},
		{input: `.a | .v, count | group_by(.v) | having(.v > 1)`},
		{input: `.a | .v, .a.w, count, sum(.v):s, .v + 1, "x", $x`},
		{input: `.a | where(.v > 1) | order_by(.v-) | unique | .[0:3]`},

		// Clauses.
		{input: `.a, where(.v > 1)`, wantErr: `{where(.v>1)} can't share a segment with {.a}`},
		{input: `.a, order_by(.v)`, wantErr: `{order_by(.v)} can't share a segment with {.a}`},
		{input: `.a, group_by(.v)`, wantErr: `{group_by(.v)} can't share a segment with {.a}`},
		{input: `.a, unique`, wantErr: `{unique} can't share a segment with {.a}`},
		{input: `.a, .[0:3]`, wantErr: `{.[0:3]} can't share a segment with {.a}`},
		{input: `.a, join(.b, .v)`, wantErr: `{join(.b,.v)} can't share a segment with {.a}`},
		{input: `.a, .b, join(.b, .v)`, wantErr: `{join(.b,.v)} can't share a segment with {.a}`},
		{input: `@q.a, unique | .v`, wantErr: `{unique} can't share a segment with {@q.a}`},
		{
			input:   `.a | where(.v > 1), order_by(.v-)`,
			wantErr: `{order_by(.v-)} can't share a segment with {where(.v>1)}`,
		},
		{input: `.a | where(.v > 1), where(.w > 1)`, wantErr: `{where(.w>1)} can't share a segment with {where(.v>1)}`},
		{input: `.a | unique, .v`, wantErr: `{.v} can't share a segment with {unique}`},
		{input: `.a | .v, unique`, wantErr: `{unique} can't share a segment with {.v}`},
		{input: `.a | join(.b, .v), .a.v`, wantErr: `{.a.v} can't share a segment with {join(.b,.v)}`},

		// The range ".[]" has no node.
		{input: `.a | .[]`},
		{input: `@q | .a | .[]`},
		{input: `.a, .[]`, wantErr: `{.[]} can't share a segment with {.a}`},
		{input: `.[], .a`, wantErr: `{.a} can't share a segment with {.[]}`},
		{input: `.[], .[]`, wantErr: `{.[]} can't share a segment with {.[]}`},
		{input: `@q, .[] | .a`, wantErr: `{.[]} can't share a segment with {@q}`},
		{input: `.a | .v, .w, .[]`, wantErr: `{.[]} can't share a segment with {.v}`},
		{input: `.a | where(.v > 1), .[]`, wantErr: `{.[]} can't share a segment with {where(.v>1)}`},
		{input: `@q | .[] | @o.a`, wantErr: `{@o.a}` + notAtStart},
		{input: `@q | .[] | @q.a`, wantErr: `{@q.a}` + notAtStart},
		{
			input:   `.a | group_by(.v) | .[] | having(.v > 1)`,
			wantErr: `{having(.v>1)} isn't directly after group_by()`,
		},

		// The text of an element includes its alias.
		{input: `@q.a:x, unique`, wantErr: `{unique} can't share a segment with {@q.a:x}`},
		{input: `.a:"x y", unique`, wantErr: `{unique} can't share a segment with {.a:"x y"}`},
		{input: `.a | unique, .v:x`, wantErr: `{.v:x} can't share a segment with {unique}`},
		{input: `.a | unique, count:n`, wantErr: `{count:n} can't share a segment with {unique}`},

		// Having.
		{
			input:   `.a | .v, count | group_by(.v), having(.v > 1)`,
			wantErr: `{having(.v>1)} can't share a segment with {group_by(.v)}`,
		},
		{input: `.a | having(.v > 1)`, wantErr: `{having(.v>1)} isn't directly after group_by()`},
		{input: `having(.v > 1)`, wantErr: `{having(.v>1)} isn't directly after group_by()`},
		{
			input:   `.a | group_by(.v) | where(.v > 1) | having(.v > 1)`,
			wantErr: `{having(.v>1)} isn't directly after group_by()`,
		},

		// Tables and columns.
		{input: `.a, count`, wantErr: `{count} can't share a segment with {.a}`},
		{input: `.a, .v + 1`, wantErr: `{.v+1} can't share a segment with {.a}`},
		{input: `.a, 1`, wantErr: `{1} can't share a segment with {.a}`},
		{input: `@q | .a, sum(.v)`, wantErr: `{sum(.v)} can't share a segment with {.a}`},
		{input: `@q | count, .a`, wantErr: `{.a} can't share a segment with {count}`},

		// Sources and tables that aren't at the start.
		{input: `@q, .a`, wantErr: `{.a} can't share a segment with {@q}`},
		{input: `@q, @o | .a`, wantErr: `{@o} can't share a segment with {@q}`},
		{input: `.a, @o`, wantErr: `{@o} can't share a segment with {.a}`},
		{input: `@q | @o | .a`, wantErr: `{@o}` + notAtStart},
		{input: `.a | @o`, wantErr: `{@o}` + notAtStart},
		{input: `.a | @o.b`, wantErr: `{@o.b}` + notAtStart},
		{input: `.a | .v, @o.b`, wantErr: `{@o.b}` + notAtStart},
		{input: `@q.a | @q.a`, wantErr: `{@q.a}` + notAtStart},
		{input: `@q | .a | @q.b:x`, wantErr: `{@q.b:x}` + notAtStart},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lgt.New(t), tc.input)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, "invalid query: "+tc.wantErr)
		})
	}
}
