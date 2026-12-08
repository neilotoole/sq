package render

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestUnquoteLiteral(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		in      string
		wantVal string
		wantOk  bool
		wantErr string
	}{
		// Unquoted: returned verbatim with ok=false.
		{in: ``, wantVal: ``, wantOk: false},
		{in: `42`, wantVal: `42`, wantOk: false},

		// Quoted plain literals.
		{in: `""`, wantVal: ``, wantOk: true},
		{in: `"foo"`, wantVal: `foo`, wantOk: true},
		{in: `"O'Brien"`, wantVal: `O'Brien`, wantOk: true},

		// JSON-style escapes per grammar/SLQ.g4 STRING/ESC.
		{in: `"a\nb"`, wantVal: "a\nb", wantOk: true},
		{in: `"a\tb"`, wantVal: "a\tb", wantOk: true},
		{in: `"a\rb"`, wantVal: "a\rb", wantOk: true},
		{in: `"a\bb"`, wantVal: "a\bb", wantOk: true},
		{in: `"a\fb"`, wantVal: "a\fb", wantOk: true},
		{in: `"\""`, wantVal: `"`, wantOk: true},
		{in: `"\\"`, wantVal: `\`, wantOk: true},
		{in: `"\/"`, wantVal: `/`, wantOk: true},
		{in: `"aéb"`, wantVal: "aéb", wantOk: true}, // é = U+00E9
		{in: `"你好"`, wantVal: "你好", wantOk: true},

		// UTF-16 surrogate pairs (JSON semantics): a high+low pair combines
		// into one astral codepoint; an unpaired surrogate decodes to U+FFFD.
		{in: `"\uD83D\uDE00"`, wantVal: "\U0001F600", wantOk: true}, // 😀 via surrogate pair
		{in: `"\uD834\uDD1E"`, wantVal: "\U0001D11E", wantOk: true}, // 𝄞 via surrogate pair
		{in: `"\uD800"`, wantVal: "�", wantOk: true},                // lone high surrogate
		{in: `"\uDC00"`, wantVal: "�", wantOk: true},                // lone low surrogate
		{in: `"\uD800x"`, wantVal: "�x", wantOk: true},              // high surrogate, no pair follows
		{in: `"\uD83DA"`, wantVal: "�A", wantOk: true},              // high surrogate + non-low-surrogate escape

		// Malformed.
		{in: `"abc`, wantErr: "malformed literal"},
		{in: `"\"`, wantErr: "dangling backslash"},
		{in: `"\x"`, wantErr: `invalid escape \x`},
		{in: `"\u12"`, wantErr: `short \u escape`},
		{in: `"\uZZZZ"`, wantErr: `invalid \u escape`},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			gotVal, gotOk, gotErr := unquoteLiteral(tc.in)
			if tc.wantErr != "" {
				require.ErrorContains(t, gotErr, tc.wantErr)
				return
			}
			require.NoError(t, gotErr)
			require.Equal(t, tc.wantVal, gotVal)
			require.Equal(t, tc.wantOk, gotOk)
		})
	}
}

func TestRenderQuotedEscapedSelectorsAndAliases(t *testing.T) {
	t.Parallel()

	log := lgt.New(t)
	rc := &Context{
		Renderer: NewDefaultRenderer(),
		Dialect:  dialect.Dialect{Enquote: stringz.DoubleQuote},
	}

	parsed, err := ast.Parse(log, `@q."t\"1" | ."a\"b", ."c\\d", .plain:"c\\d" | order_by(."a\"b")`)
	require.NoError(t, err)

	insp := ast.NewInspector(parsed)
	tbls := ast.FindNodes[*ast.TblSelectorNode](parsed)
	require.Len(t, tbls, 1)
	fromSQL, err := rc.Renderer.FromTable(rc, tbls[0])
	require.NoError(t, err)
	require.Equal(t, `FROM "t""1"`, fromSQL)

	seg, err := insp.FindColExprSegment()
	require.NoError(t, err)
	require.NotNil(t, seg)
	var cols []ast.ResultColumn
	for _, ch := range seg.Children() {
		cols = append(cols, ch.(ast.ResultColumn))
	}
	colsSQL, err := rc.Renderer.SelectCols(rc, cols)
	require.NoError(t, err)
	require.Equal(t, `"a""b", "c\d", "plain" AS "c\d"`, colsSQL)

	ob, err := insp.FindOrderByNode()
	require.NoError(t, err)
	require.NotNil(t, ob)
	orderSQL, err := rc.Renderer.OrderBy(rc, ob)
	require.NoError(t, err)
	require.Equal(t, `ORDER BY "a""b"`, orderSQL)
}

// TestWriteExprFragment verifies that writeExprFragment separates a "-" at
// the end of the builder from a fragment that starts with "-", since "--"
// starts a SQL comment. See #1530.
func TestWriteExprFragment(t *testing.T) {
	testCases := []struct {
		fragments []string
		want      string
	}{
		{fragments: []string{`"v"`, "-", "-1"}, want: `"v"- -1`},
		{fragments: []string{`"v"`, "-", "1"}, want: `"v"-1`},
		{fragments: []string{`"v"`, "+", "-1"}, want: `"v"+-1`},
		{fragments: []string{`"v"`, "*", "-1"}, want: `"v"*-1`},
		{fragments: []string{"-1"}, want: "-1"},
		{fragments: []string{"2", "-", "-1", "-", "-1"}, want: "2- -1- -1"},
		{fragments: []string{`'x-'`, "-", "-1"}, want: `'x-'- -1`},
		{fragments: []string{"-", "-(x)"}, want: "- -(x)"},
		{fragments: []string{"-", "+1"}, want: "-+1"},
	}

	for _, tc := range testCases {
		t.Run(strings.Join(tc.fragments, " "), func(t *testing.T) {
			var sb strings.Builder
			for _, frag := range tc.fragments {
				writeExprFragment(&sb, frag)
			}
			require.Equal(t, tc.want, sb.String())
		})
	}
}
