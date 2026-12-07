package render

import (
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

func TestNeedsTokenSep(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		prev byte
		next byte
		want bool
	}{
		{name: "double_minus", prev: '-', next: '-', want: true},
		{name: "double_plus", prev: '+', next: '+', want: true},
		{name: "slash_star", prev: '/', next: '*', want: true},
		{name: "star_slash", prev: '*', next: '/', want: true},
		{name: "minus_digit", prev: '-', next: '1', want: false},
		{name: "plus_minus", prev: '+', next: '-', want: false},
		{name: "paren_minus", prev: '(', next: '-', want: false},
		{name: "dquote_minus", prev: '"', next: '-', want: false},
		{name: "space_minus", prev: ' ', next: '-', want: false},
		{name: "star_minus", prev: '*', next: '-', want: false},
		{name: "slash_minus", prev: '/', next: '-', want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, needsTokenSep(tc.prev, tc.next))
		})
	}
}

func TestRenderExpr_TokenSeparation(t *testing.T) {
	t.Parallel()

	dialects := []struct {
		name    string
		enquote func(string) string
		col     string
	}{
		{name: "double_quote", enquote: stringz.DoubleQuote, col: `"v"`},
		{name: "backtick", enquote: stringz.BacktickQuote, col: "`v`"},
	}

	exprCases := []struct {
		expr string
		want func(col string) string
	}{
		{expr: `.v - -1`, want: func(col string) string { return col + `- -1` }},
		{expr: `1 - -1`, want: func(string) string { return `1- -1` }},
		{expr: `-1 - -1`, want: func(string) string { return `-1- -1` }},
		{expr: `.v - -1.5`, want: func(col string) string { return col + `- -1.5` }},
		{expr: `.v - -1e2`, want: func(col string) string { return col + `- -1e2` }},
		{expr: `.v - -1 * 2`, want: func(col string) string { return col + `- -1*2` }},
		{expr: `.v - -1 - -2`, want: func(col string) string { return col + `- -1- -2` }},
		{expr: `(.v - -1)`, want: func(col string) string { return `(` + col + `- -1)` }},
		{expr: `.v - (-1)`, want: func(col string) string { return col + `-(-1)` }},
		{expr: `.v - 1`, want: func(col string) string { return col + `-1` }},
		{expr: `1 + -1`, want: func(string) string { return `1+-1` }},
	}

	for _, d := range dialects {
		for _, tc := range exprCases {
			t.Run(d.name+"/"+tc.expr, func(t *testing.T) {
				t.Parallel()

				log := lgt.New(t)
				parsed, err := ast.Parse(log, `@q.a | `+tc.expr)
				require.NoError(t, err)

				insp := ast.NewInspector(parsed)
				seg, err := insp.FindColExprSegment()
				require.NoError(t, err)
				require.NotNil(t, seg)
				require.Len(t, seg.Children(), 1)

				elem, ok := seg.Children()[0].(*ast.ExprElementNode)
				require.True(t, ok)

				rc := &Context{
					Renderer: NewDefaultRenderer(),
					Dialect: dialect.Dialect{
						Enquote: d.enquote,
						Ops:     dialect.DefaultOps(),
					},
				}

				got, err := rc.Renderer.Expr(rc, elem.ExprNode())
				require.NoError(t, err)
				require.Equal(t, tc.want(d.col), got)
			})
		}
	}

	t.Run("synthetic_doExpr", func(t *testing.T) {
		t.Parallel()

		newRenderedExpr := func(nodes ...ast.Node) (*Context, *ast.ExprNode) {
			expr := &ast.ExprNode{}
			for _, n := range nodes {
				require.NoError(t, expr.AddChild(n))
			}
			rc := &Context{
				Renderer: NewDefaultRenderer(),
				Dialect: dialect.Dialect{
					Enquote: stringz.DoubleQuote,
					Ops:     dialect.DefaultOps(),
				},
			}
			return rc, expr
		}

		// OperatorNode("/") followed by LiteralNode("*").
		litOne := &ast.LiteralNode{}
		opDiv := &ast.OperatorNode{}
		litStar := &ast.LiteralNode{}
		rc, expr := newRenderedExpr(litOne, opDiv, litStar)
		rc.Renderer.Operator = func(_ *Context, op *ast.OperatorNode) (string, error) {
			if op == opDiv {
				return "/", nil
			}
			return "", nil
		}
		rc.Renderer.Literal = func(_ *Context, lit *ast.LiteralNode) (string, error) {
			switch lit {
			case litOne:
				return "1", nil
			case litStar:
				return "*", nil
			default:
				return "", nil
			}
		}
		got, err := doExpr(rc, expr)
		require.NoError(t, err)
		require.Equal(t, "1/ *", got)

		// OperatorNode("*") followed by LiteralNode("/").
		opMul := &ast.OperatorNode{}
		litSlash := &ast.LiteralNode{}
		rc, expr = newRenderedExpr(litOne, opMul, litSlash)
		rc.Renderer.Operator = func(_ *Context, op *ast.OperatorNode) (string, error) {
			if op == opMul {
				return "*", nil
			}
			return "", nil
		}
		rc.Renderer.Literal = func(_ *Context, lit *ast.LiteralNode) (string, error) {
			switch lit {
			case litOne:
				return "1", nil
			case litSlash:
				return "/", nil
			default:
				return "", nil
			}
		}
		got, err = doExpr(rc, expr)
		require.NoError(t, err)
		require.Equal(t, "1* /", got)

		// OperatorNode("+") followed by LiteralNode("+1").
		opPlus := &ast.OperatorNode{}
		litPlusOne := &ast.LiteralNode{}
		rc, expr = newRenderedExpr(litOne, opPlus, litPlusOne)
		rc.Renderer.Operator = func(_ *Context, op *ast.OperatorNode) (string, error) {
			if op == opPlus {
				return "+", nil
			}
			return "", nil
		}
		rc.Renderer.Literal = func(_ *Context, lit *ast.LiteralNode) (string, error) {
			switch lit {
			case litOne:
				return "1", nil
			case litPlusOne:
				return "+1", nil
			default:
				return "", nil
			}
		}
		got, err = doExpr(rc, expr)
		require.NoError(t, err)
		require.Equal(t, "1+ +1", got)

		// Empty child fragments must not hide adjacent merging bytes or emit stray spaces.
		opMinus := &ast.OperatorNode{}
		litEmpty := &ast.LiteralNode{}
		litNegOne := &ast.LiteralNode{}
		rc, expr = newRenderedExpr(litEmpty, litOne, opMinus, litEmpty, litNegOne, litEmpty)
		rc.Renderer.Operator = func(_ *Context, op *ast.OperatorNode) (string, error) {
			if op == opMinus {
				return "-", nil
			}
			return "", nil
		}
		rc.Renderer.Literal = func(_ *Context, lit *ast.LiteralNode) (string, error) {
			switch lit {
			case litOne:
				return "1", nil
			case litNegOne:
				return "-1", nil
			default:
				return "", nil
			}
		}
		got, err = doExpr(rc, expr)
		require.NoError(t, err)
		require.Equal(t, "1- -1", got)

		// Nil and empty ExprNode edge cases.
		got, err = doExpr(rc, nil)
		require.NoError(t, err)
		require.Empty(t, got)

		got, err = doExpr(rc, &ast.ExprNode{})
		require.NoError(t, err)
		require.Empty(t, got)
	})
}
