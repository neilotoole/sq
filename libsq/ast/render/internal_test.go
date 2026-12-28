package render

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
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
	_, err = rc.Renderer.FromTable(rc, tbls[0])
	require.ErrorContains(t, err, "table has no name in SQL")
	rc.TableNames = map[*ast.TblSelectorNode]tablefq.T{tbls[0]: tablefq.New(tbls[0].Table())}
	fromSQL, err := rc.Renderer.FromTable(rc, tbls[0])
	require.NoError(t, err)
	require.Equal(t, `FROM "t""1"`, fromSQL)

	seg := insp.FindColExprSegment()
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

// TestRenderNullComparison verifies that == null and != null render as IS NULL
// and IS NOT NULL wherever they occur in an expression, including before ||,
// and that only the null literal, not a function of it, gets that rewrite.
// With null on the left, the operands are swapped, since SQL accepts IS NULL
// only after its operand.
func TestRenderNullComparison(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: `.a == null`, want: `WHERE "a" IS NULL`},
		{in: `.a != null`, want: `WHERE "a" IS NOT NULL`},
		{in: `.a == null || .b == 1`, want: `WHERE "a" IS NULL OR "b" = 1`},
		{in: `.a != null || .b == 1`, want: `WHERE "a" IS NOT NULL OR "b" = 1`},
		{in: `.b == 1 || .a == null`, want: `WHERE "b" = 1 OR "a" IS NULL`},
		{in: `.a == (null)`, want: `WHERE "a" IS NULL`},
		{in: `.a == ((null)) || .b == 1`, want: `WHERE "a" IS NULL OR "b" = 1`},
		{in: `.a == _abs(null)`, want: `WHERE "a" = abs(NULL)`},
		{in: `.a != _abs(null) || .b == 1`, want: `WHERE "a" != abs(NULL) OR "b" = 1`},
		{in: `.a == (.b)`, want: `WHERE "a" = ("b")`},
		{in: `null == .a`, want: `WHERE "a" IS NULL`},
		{in: `null != .a`, want: `WHERE "a" IS NOT NULL`},
		{in: `(null) == .a || .b == 1`, want: `WHERE "a" IS NULL OR "b" = 1`},
		{in: `.b == 1 || null != .a`, want: `WHERE "b" = 1 OR "a" IS NOT NULL`},
		{in: `(null == .a)`, want: `WHERE ("a" IS NULL)`},
		{in: `null == .a + 1`, want: `WHERE "a"+1 IS NULL`},
		{in: `null == _abs(.a)`, want: `WHERE abs("a") IS NULL`},
		{in: `_abs(null) == .a`, want: `WHERE abs(NULL) = "a"`},
		{in: `null == null`, want: `WHERE NULL IS NULL`},
		{in: `null < .a`, want: `WHERE NULL < "a"`},
		{in: `null == - -1`, want: `WHERE -(-1) IS NULL`},
		{in: `null == .a - -1`, want: `WHERE "a"- -1 IS NULL`},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			rc := &Context{
				Renderer: NewDefaultRenderer(),
				Dialect:  dialect.Dialect{Enquote: stringz.DoubleQuote, Ops: dialect.DefaultOps()},
			}

			parsed, err := ast.Parse(lgt.New(t), `@q.t | where(`+tc.in+`)`)
			require.NoError(t, err)
			wheres := ast.FindNodes[*ast.WhereNode](parsed)
			require.Len(t, wheres, 1)

			got, err := rc.Renderer.Where(rc, wheres[0])
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestQuoteString checks that quoteString uses the renderer's QuoteString,
// and falls back to stringz.SingleQuote when there is none.
func TestQuoteString(t *testing.T) {
	t.Parallel()
	require.Equal(t, `'O''B'`, quoteString(nil, `O'B`))
	require.Equal(t, `'O''B'`, quoteString(&Context{}, `O'B`))
	require.Equal(t, `'O''B'`, quoteString(&Context{Renderer: NewDefaultRenderer()}, `O'B`))

	r := NewDefaultRenderer()
	r.QuoteString = func(s string) string { return "<" + s + ">" }
	require.Equal(t, `<O'B>`, quoteString(&Context{Renderer: r}, `O'B`))

	a, err := ast.Parse(lgt.New(t), `.actor | where(.last_name == "O'B")`)
	require.NoError(t, err)
	lit := ast.FindFirstNode[*ast.LiteralNode](a)
	require.NotNil(t, lit)
	got, err := r.Literal(&Context{Renderer: r}, lit)
	require.NoError(t, err)
	require.Equal(t, `<O'B>`, got)
}

// TestRenderComparisonChain verifies that a comparison whose operand is
// itself a comparison renders that operand in parentheses, so the SQL keeps
// the AST's grouping. Databases disagree on how a flat chain such as
// a = 1 < 2 groups, and some reject it. See #1659.
func TestRenderComparisonChain(t *testing.T) {
	testRenderWhere(t, []renderWhereCase{
		{in: `.a == 1 < 2`, want: `WHERE "a" = (1 < 2)`},
		{in: `.a < 5 == true`, want: `WHERE ("a" < 5) = true`},
		{in: `.a == .b == .c`, want: `WHERE ("a" = "b") = "c"`},
		{in: `.a != .b <= .c`, want: `WHERE "a" != ("b" <= "c")`},
		{in: `.a >= .b > .c`, want: `WHERE ("a" >= "b") > "c"`},
		{in: `true == (null) < 1`, want: `WHERE true = (NULL < 1)`},
		{in: `null == .a == 1`, want: `WHERE ("a" IS NULL) = 1`},
		{in: `.a == null != true`, want: `WHERE ("a" IS NULL) != true`},
		{in: `null != (.a == 1)`, want: `WHERE ("a" = 1) IS NOT NULL`},
		{in: `.a == (.b < 1)`, want: `WHERE "a" = ("b" < 1)`},
		{in: `.a == 1 && .b < 2 || .c > 3`, want: `WHERE "a" = 1 AND "b" < 2 OR "c" > 3`},
		{in: `.a + 1 == 2 * .b`, want: `WHERE "a"+1 = 2*"b"`},
		{in: `_abs(.a == 1) == .b`, want: `WHERE abs("a" = 1) = "b"`},
	})
}

// TestRenderMatchOperand verifies that contains, like and the similar
// functions render in parentheses if they're an operand. Here, each renders as a
// comparison, such as "a" LIKE '%x%'. Flat, true = "a" LIKE '%x%' is grouped
// from the left by some databases, as (true = "a") LIKE '%x%'.
func TestRenderMatchOperand(t *testing.T) {
	const x = `"a" LIKE '%x%' ESCAPE '|'`
	testRenderWhere(t, []renderWhereCase{
		{in: `contains(.a, "x")`, want: `WHERE ` + x},
		{in: `true == contains(.a, "x")`, want: `WHERE true = (` + x + `)`},
		{in: `contains(.a, "x") != true`, want: `WHERE (` + x + `) != true`},
		{in: `contains(.a, "x") == contains(.a, "x")`, want: `WHERE (` + x + `) = (` + x + `)`},
		{in: `null == contains(.a, "x")`, want: `WHERE (` + x + `) IS NULL`},
		{in: `.b < contains(.a, "x")`, want: `WHERE "b" < (` + x + `)`},
		{in: `1 + contains(.a, "x") == 2`, want: `WHERE 1+(` + x + `) = 2`},
		{in: `true == startswith(.a, "x")`, want: `WHERE true = ("a" LIKE 'x%' ESCAPE '|')`},
		{in: `true == endswith(.a, "x")`, want: `WHERE true = ("a" LIKE '%x' ESCAPE '|')`},
		{in: `true == icontains(.a, "x")`, want: `WHERE true = (LOWER("a") LIKE LOWER('%x%') ESCAPE '|')`},
		{in: `true == istartswith(.a, "x")`, want: `WHERE true = (LOWER("a") LIKE LOWER('x%') ESCAPE '|')`},
		{in: `true == iendswith(.a, "x")`, want: `WHERE true = (LOWER("a") LIKE LOWER('%x') ESCAPE '|')`},
		{in: `true == like(.a, "x")`, want: `WHERE true = ("a" LIKE 'x')`},
		{in: `true == ilike(.a, "x")`, want: `WHERE true = (LOWER("a") LIKE LOWER('x'))`},
		{in: `-contains(.a, "x") == 1`, want: `WHERE -(` + x + `) = 1`},
		{in: `+contains(.a, "x") == 1`, want: `WHERE +(` + x + `) = 1`},
		{in: `- -contains(.a, "x") == 1`, want: `WHERE -(-(` + x + `)) = 1`},
		{in: `~contains(.a, "x") == 1`, want: `WHERE (~(` + x + `)) = 1`},
		{in: `-~contains(.a, "x") == 1`, want: `WHERE -(~(` + x + `)) = 1`},

		// These need no more parentheses.
		{in: `-(contains(.a, "x")) == 1`, want: `WHERE -(` + x + `) = 1`},
		{in: `~(contains(.a, "x")) == 1`, want: `WHERE (~(` + x + `)) = 1`},
		{in: `true == (contains(.a, "x"))`, want: `WHERE true = (` + x + `)`},
		{in: `contains(.a, "x") && .b == 1`, want: `WHERE ` + x + ` AND "b" = 1`},
		{in: `.b == 1 || contains(.a, "x")`, want: `WHERE "b" = 1 OR ` + x},
		{in: `!contains(.a, "x") == true`, want: `WHERE (NOT (` + x + `)) = true`},
		{in: `true == _abs(.a)`, want: `WHERE true = abs("a")`},
	})
}

// TestRenderBitwiseOperand verifies that an arithmetic or bitwise operand of
// a bitwise operator, and a bitwise operand of a comparison, render in
// parentheses, so the SQL keeps the AST's grouping. MySQL and MariaDB bind
// << tighter than &, and SQL Server puts & at the level of +, so flat SQL
// groups differently there.
func TestRenderBitwiseOperand(t *testing.T) {
	testRenderWhere(t, []renderWhereCase{
		{in: `.a & 6 << 1 == 8`, want: `WHERE (("a" & 6) << 1) = 8`},
		{in: `.a << 1 & 6 == 2`, want: `WHERE (("a" << 1) & 6) = 2`},
		{in: `.a & 1 + 2 == 1`, want: `WHERE ("a" & (1+2)) = 1`},
		{in: `.a + 1 & 2 == 2`, want: `WHERE (("a"+1) & 2) = 2`},
		{in: `.a * 2 >> 1 == .a`, want: `WHERE (("a"*2) >> 1) = "a"`},
		{in: `.a & 4 == 4`, want: `WHERE ("a" & 4) = 4`},
		{in: `4 == .a & 4`, want: `WHERE 4 = ("a" & 4)`},
		{in: `.a & 4 == 4 && .b << 1 > 2`, want: `WHERE ("a" & 4) = 4 AND ("b" << 1) > 2`},
		{in: `.a & (6 << 1) == 4`, want: `WHERE ("a" & (6 << 1)) = 4`},
		{in: `(.a & 4) == 4`, want: `WHERE ("a" & 4) = 4`},
		{in: `-.a & 1 == 1`, want: `WHERE (-"a" & 1) = 1`},
		{in: `.a + 1 * 2 == 3`, want: `WHERE "a"+1*2 = 3`},
		{in: `_abs(.a & 1) == 1`, want: `WHERE abs("a" & 1) = 1`},
		{in: `.a << 1 + 1 == 4`, want: `WHERE ("a" << (1+1)) = 4`},
	})
}

// TestRenderSignedOperand verifies that an operand of *, / or % that starts
// with a sign renders in parentheses. SQL Server binds a sign looser than *,
// / and %, so it reads a % -100*10 as a % -(100*10), and -a*2 as -(a*2).
func TestRenderSignedOperand(t *testing.T) {
	testRenderWhere(t, []renderWhereCase{
		{in: `.a % -100 * 10 == 50`, want: `WHERE "a" % (-100)*10 = 50`},
		{in: `-100 / -100 * 10 == .a`, want: `WHERE (-100)/(-100)*10 = "a"`},
		{in: `.a * -.b / 3 == 0`, want: `WHERE "a"*(-"b")/3 = 0`},
		{in: `.a / +.b == 1`, want: `WHERE "a"/(+"b") = 1`},
		{in: `.a / (-2) == 1`, want: `WHERE "a"/(-2) = 1`},
		{in: `-.a * 2 == 4`, want: `WHERE (-"a")*2 = 4`},
		{in: `+.a / 2 == 4`, want: `WHERE (+"a")/2 = 4`},
		{in: `-.a % 3 == 1`, want: `WHERE (-"a") % 3 = 1`},
		{in: `-.a * 2 * 3 == 6`, want: `WHERE (-"a")*2*3 = 6`},
		{in: `(-.a) * 2 == 4`, want: `WHERE (-"a")*2 = 4`},
		{in: `-_abs(.a) * 2 == 4`, want: `WHERE (-abs("a"))*2 = 4`},
		{in: `- -.a * 2 == 4`, want: `WHERE (-(-"a"))*2 = 4`},
		{in: `.a - -1 == 2`, want: `WHERE "a"- -1 = 2`},
		{in: `.a + -1 * 2 == 0`, want: `WHERE "a"+(-1)*2 = 0`},
		{in: `-.a + 1 == 0`, want: `WHERE -"a"+1 = 0`},
		{in: `.a == -1`, want: `WHERE "a" = -1`},
	})
}

// TestRenderUnaryNot verifies how the unary operators ~ and ! render, and that
// their operand, or the operator that they're an operand of, is in parentheses
// where SQL would otherwise group the expression differently. SLQ binds both
// operators tightest, but Postgres and DuckDB bind ~ looser than +, and SQL
// binds NOT looser than =. See #1546.
func TestRenderUnaryNot(t *testing.T) {
	testRenderWhere(t, []renderWhereCase{
		{in: `!.a`, want: `WHERE NOT ("a")`},
		{in: `!(.a)`, want: `WHERE NOT ("a")`},
		{in: `!true`, want: `WHERE NOT (true)`},
		{in: `!null`, want: `WHERE NOT (NULL)`},
		{in: `!(null)`, want: `WHERE NOT (NULL)`},
		{in: `!(.a == 1)`, want: `WHERE NOT ("a" = 1)`},
		{in: `!(.a == null)`, want: `WHERE NOT ("a" IS NULL)`},
		{in: `!(.a == 1 || .b == 2)`, want: `WHERE NOT ("a" = 1 OR "b" = 2)`},
		{in: `(!(.a == 1))`, want: `WHERE (NOT ("a" = 1))`},
		{in: `!!.a`, want: `WHERE NOT (NOT ("a"))`},
		{in: `!.a && .b`, want: `WHERE NOT ("a") AND "b"`},
		{in: `.a || !.b`, want: `WHERE "a" OR NOT ("b")`},
		{in: `!.a == .b`, want: `WHERE (NOT ("a")) = "b"`},
		{in: `.a != !.b`, want: `WHERE "a" != (NOT ("b"))`},
		{in: `(!.a) == .b`, want: `WHERE (NOT ("a")) = "b"`},
		{in: `!.a == null`, want: `WHERE (NOT ("a")) IS NULL`},
		{in: `!contains(.a, "x")`, want: `WHERE NOT ("a" LIKE '%x%' ESCAPE '|')`},

		{in: `~.a == 1`, want: `WHERE (~"a") = 1`},
		{in: `(~.a) == 1`, want: `WHERE (~"a") = 1`},
		{in: `1 == ~.a`, want: `WHERE 1 = (~"a")`},
		{in: `~(.a & 1) == 1`, want: `WHERE (~("a" & 1)) = 1`},
		{in: `.a & ~.b == 1`, want: `WHERE ("a" & (~"b")) = 1`},
		{in: `~.a + 1 == 1`, want: `WHERE (~"a")+1 = 1`},
		{in: `~.a * 2 == 1`, want: `WHERE (~"a")*2 = 1`},
		{in: `~-.a == 1`, want: `WHERE (~(-"a")) = 1`},
		{in: `~-1 == .a`, want: `WHERE (~(-1)) = "a"`},
		{in: `-~.a == 1`, want: `WHERE -(~"a") = 1`},
		{in: `~~.a == 1`, want: `WHERE (~(~"a")) = 1`},
		{in: `_abs(~.a) == 1`, want: `WHERE abs(~"a") = 1`},
		{in: `!(~.a == 1)`, want: `WHERE NOT ((~"a") = 1)`},
	})
}

type renderWhereCase struct {
	in   string
	want string
}

// testRenderWhere renders each case's input as the expression of a where
// clause and checks the rendered WHERE clause.
func testRenderWhere(t *testing.T, testCases []renderWhereCase) {
	t.Helper()
	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			rc := &Context{
				Renderer: NewDefaultRenderer(),
				Dialect:  dialect.Dialect{Enquote: stringz.DoubleQuote, Ops: dialect.DefaultOps()},
			}

			parsed, err := ast.Parse(lgt.New(t), `@q.t | where(`+tc.in+`)`)
			require.NoError(t, err)
			wheres := ast.FindNodes[*ast.WhereNode](parsed)
			require.Len(t, wheres, 1)

			got, err := rc.Renderer.Where(rc, wheres[0])
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
