package ast

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	antlr "github.com/antlr4-go/antlr/v4"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
)

func TestParse_ParseErrorPopulated(t *testing.T) {
	input := ".actor | this_is_invalid(.first_name)"
	_, err := Parse(lg.Discard(), input)
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe), "expected *ParseError, got %T", err)
	require.Equal(t, input, pe.Input)
	require.NotEmpty(t, pe.Issues)

	first := pe.First()
	require.NotNil(t, first)
	require.Equal(t, "parser", first.stage)
	require.Equal(t, 1, first.Line)
	require.Equal(t, 9, first.Col, "0-based col of 'this_is_invalid' in input")
	require.Equal(t, "this_is_invalid", first.Token)
	require.Equal(t, &Span{Start: 9, Stop: 23}, first.Span, "rune span of 'this_is_invalid'")
}

func TestParse_SyntaxErrorMsg_Terse(t *testing.T) {
	_, err := Parse(lg.Discard(), ".actor | this_is_invalid(.first_name)")
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.NotEmpty(t, pe.Issues)

	got := pe.Issues[0].Msg
	require.Equal(t, "unexpected 'this_is_invalid'", got)
	require.NotContains(t, got, "expecting", "should not include ANTLR's expected-token dump")
}

func TestParse_SyntaxErrorMsg_LexerError(t *testing.T) {
	// '^' is not recognized by any token rule.
	_, err := Parse(lg.Discard(), ".actor ^ bad")
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.NotEmpty(t, pe.Issues)
	iss := pe.Issues[0]
	require.Equal(t, "lexer", iss.stage)
	require.Equal(t, "^", iss.Token, "lexer errors synthesize a single-char token at the error column")
	require.Equal(t, &Span{Start: 7, Stop: 7}, iss.Span)
	require.Equal(t, "unexpected '^'", iss.Msg)
}

func TestParse_SyntaxErrorMsg_LexerError_MultiLine(t *testing.T) {
	// '^' is unrecognized; here it sits on line 2. ANTLR reports the error
	// column as 0-based *within the line* (col 5), so the listener must
	// convert (line, col) to an absolute rune offset (12) when synthesizing
	// the span. A naive runes[col] lookup would mark the wrong rune ('r' from
	// line 1) and emit wrong start/stop offsets.
	//
	//	.actor\n| .a ^ bad
	//	0123456 789...   ^-- '^' is rune 12
	_, err := Parse(lg.Discard(), ".actor\n| .a ^ bad")
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.NotEmpty(t, pe.Issues)
	iss := pe.Issues[0]
	require.Equal(t, "lexer", iss.stage)
	require.Equal(t, 2, iss.Line)
	require.Equal(t, 5, iss.Col, "0-based col within line 2")
	require.Equal(t, "^", iss.Token, "token synthesized at the absolute rune offset, not runes[col]")
	require.Equal(t, &Span{Start: 12, Stop: 12}, iss.Span, "absolute rune span of '^' in the full input")
	require.Equal(t, "unexpected '^'", iss.Msg)
}

func TestLineColForOffset(t *testing.T) {
	const input = ".actor\n.foo # bad\nx"
	runes := []rune(input)
	testCases := []struct {
		off       int
		line, col int
	}{
		{0, 1, 0},  // first rune
		{6, 1, 6},  // the '\n' position (col == line length)
		{7, 2, 0},  // first rune of line 2
		{12, 2, 5}, // the '#'
		{18, 3, 0}, // first rune of line 3 ('x')
	}
	for _, tc := range testCases {
		line, col := lineColForOffset(runes, tc.off)
		require.Equal(t, tc.line, line, "off=%d", tc.off)
		require.Equal(t, tc.col, col, "off=%d", tc.off)
	}
}

func TestParseIssue_DisplayCol(t *testing.T) {
	require.Equal(t, 1, ParseIssue{Col: 0}.DisplayCol(), "0-based Col 0 displays as col 1")
	require.Equal(t, 10, ParseIssue{Col: 9}.DisplayCol())
}

func TestSpan_Empty(t *testing.T) {
	require.False(t, Span{Start: 3, Stop: 5}.Empty())
	require.False(t, Span{Start: 3, Stop: 3}.Empty(), "single-rune span is not empty")
	require.True(t, Span{Start: 8, Stop: 7}.Empty(), "<EOF>-style span (Stop < Start) is empty")
}

func TestParse_RuneOffsets_NonASCII(t *testing.T) {
	// 'é' is a multibyte rune: "gibberish" begins at rune offset 18 but byte
	// offset 19. Span carries RUNE offsets so non-ASCII input indexes
	// correctly into []rune(Input); a byte-based regression would shift the
	// span by one per preceding multibyte rune.
	input := `.actor | "café" | gibberish`
	_, err := Parse(lg.Discard(), input)
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.NotEmpty(t, pe.Issues)
	iss := pe.Issues[0]
	require.Equal(t, "gibberish", iss.Token)
	require.Equal(t, &Span{Start: 18, Stop: 26}, iss.Span)
	// The span must round-trip to the offending token via runes, not bytes.
	runes := []rune(input)
	require.Equal(t, "gibberish", string(runes[iss.Span.Start:iss.Span.Stop+1]))
}

func TestParse_DidYouMean(t *testing.T) {
	// "mx" should suggest "max" because both are short and edit distance 1.
	_, err := Parse(lg.Discard(), ".actor | mx(.id)")
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.NotEmpty(t, pe.Issues)
	require.Equal(t, "max", pe.Issues[0].Suggestion)
}

func TestParse_NoSuggestionForFarToken(t *testing.T) {
	_, err := Parse(lg.Discard(), ".actor | this_is_invalid(.id)")
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.NotEmpty(t, pe.Issues)
	require.Empty(t, pe.Issues[0].Suggestion, "no close match should produce no suggestion")
}

func TestParse_EOF_TruncatedInput(t *testing.T) {
	// Trailing pipe with no RHS triggers ANTLR's <EOF> offending token.
	_, err := Parse(lg.Discard(), ".actor |")
	require.Error(t, err)

	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.NotEmpty(t, pe.Issues)
	iss := pe.Issues[0]
	require.Equal(t, "parser", iss.stage)
	require.Equal(t, "unexpected end of input", iss.Msg,
		"<EOF> offending token should yield the canonical 'unexpected end of input' message")
}

// TestParse_TrailingTokens verifies that tokens left over after a complete
// query are reported as a syntax error naming the first unexpected token,
// rather than being silently dropped. See #1497.
func TestParse_TrailingTokens(t *testing.T) {
	testCases := []struct {
		input string
		token string
	}{
		{input: `@q.a garbage`, token: "garbage"},
		{input: `@q.a 123`, token: "123"},
		{input: `@q.a "b"`, token: `"b"`},
		{input: `@q.a .b`, token: ".b"},
		{input: `@q.a .b .c`, token: ".b"},
		{input: `@q | .a garbage`, token: "garbage"},
		{input: `@q.a | where(.v == 1) garbage`, token: "garbage"},
		{input: `@q.a | .v garbage`, token: "garbage"},
		{input: `@q.a | .v "junk"`, token: `"junk"`},
		{input: `@q.a | .v 1`, token: "1"},
		{input: `@q.a | .v + 1 .w`, token: ".w"},
		{input: `@q.a | where(.v 1)`, token: "1"},
		{input: `@q.a; garbage`, token: "garbage"},
		{input: `@q.a | .v, garbage`, token: "garbage"},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err, "trailing tokens must not be silently dropped")
			require.Nil(t, a)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			first := pe.First()
			require.NotNil(t, first)
			require.Equal(t, "parser", first.stage)
			require.Equal(t, tc.token, first.Token)
			require.Equal(t, "unexpected '"+tc.token+"'", first.Msg)
		})
	}
}

// TestParse_TrailingSemicolons verifies that a trailing semicolon, which the
// grammar has always tolerated, is still accepted. See #1497.
func TestParse_TrailingSemicolons(t *testing.T) {
	for _, input := range []string{`@q.a;`, `@q.a ;;`, `@q.a | .v;`} {
		t.Run(input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), input)
			require.NoError(t, err)
		})
	}
}

// TestParse_MultipleStatements verifies that a second statement after a
// semicolon is rejected with a message saying so, rather than being silently
// dropped. See #1497.
func TestParse_MultipleStatements(t *testing.T) {
	testCases := []struct {
		input string
		token string
		start int
	}{
		{input: `@q.a; @q.b`, token: "@q", start: 6},
		{input: `@q.a ;; .b | .c`, token: ".b", start: 8},
		{input: `@q.a; @q.b; @q.c`, token: "@q", start: 6},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)
			require.Nil(t, a)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			require.Len(t, pe.Issues, 1)
			iss := pe.Issues[0]
			require.Equal(t, tc.token, iss.Token)
			require.Equal(t, "multiple statements are not supported", iss.Msg)
			require.Equal(t, 1, iss.Line)
			require.Equal(t, tc.start, iss.Col)
			require.Equal(t, &Span{Start: tc.start, Stop: tc.start + len(tc.token) - 1}, iss.Span)
		})
	}
}

// TestParse_SelectorWhitespace verifies that whitespace between the parts of
// a compound selector, or between a handle and its table, is a syntax error:
// `.a .b` isn't read as `.a.b`, nor `@q .a` as `@q.a`.
func TestParse_SelectorWhitespace(t *testing.T) {
	testCases := []struct {
		input string
		token string
		start int
	}{
		{input: `@q | .a .b`, token: ".b", start: 8},
		{input: `@q | .a  .b`, token: ".b", start: 9},
		{input: "@q | .a\n.b", token: ".b", start: 8},
		{input: `@q | .a | .v .w`, token: ".w", start: 13},
		{input: `@q | .a | where(.v .w == 1)`, token: ".w", start: 19},
		{input: `@q | .a | order_by(.v .w)`, token: ".w", start: 22},
		{input: `@q | .a | group_by(.v .w)`, token: ".w", start: 22},
		{input: `@q | .a | count(.v .w)`, token: ".w", start: 19},
		{input: `@q | .a | .x, .v .w`, token: ".w", start: 17},
		{input: `@q .a`, token: ".a", start: 3},
		{input: `@q  .a | .v`, token: ".a", start: 4},
		{input: `@q.a | join(@q .b, .a.v == .b.v)`, token: ".b", start: 15},
		{input: `@q.a | join(@q .b:x, .a.v == .x.v)`, token: ".b", start: 15},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)
			require.Nil(t, a)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			first := pe.First()
			require.NotNil(t, first)
			require.Equal(t, tc.token, first.Token)
			require.Equal(t, "unexpected whitespace before '"+tc.token+"'", first.Msg)
			require.Equal(t, &Span{Start: tc.start, Stop: tc.start + len(tc.token) - 1}, first.Span)
		})
	}

	// The whitespace can include a line break: the issue's position is on the
	// line of the second part.
	_, err := Parse(lg.Discard(), "@q\n| .a | .v\n  .w")
	require.Error(t, err)
	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.Equal(t, ".w", pe.First().Token)
	require.Equal(t, 3, pe.First().Line)
	require.Equal(t, 2, pe.First().Col)
	require.Equal(t, &Span{Start: 15, Stop: 16}, pe.First().Span)

	// Without whitespace, a compound column selector or handle with a table is valid.
	for _, input := range []string{
		`@q.a | .a.b`,
		`@q | .a | .v.w`,
		`@q | .a | where(.v.w == 1)`,
		`@q | .a | order_by(.v.w)`,
		`@q | .a | .x, .v.w`,
		`@q.a`,
		`@q.a | join(@q.b, .a.v == .b.v)`,
		`@q.a | join(.b, .a.v == .b.v)`,
	} {
		_, err := Parse(lg.Discard(), input)
		require.NoError(t, err, input)
	}
}

// TestParse_NumberLiterals verifies how numeric literals parse, including
// negative numbers, which the lexer sees as the "-" operator followed by an
// unsigned number, and which the parser folds back into a literal. See #1497.
func TestParse_NumberLiterals(t *testing.T) {
	testCases := []struct {
		input   string
		want    string
		wantTyp LiteralType
	}{
		{input: `@q | 1`, want: "1", wantTyp: LiteralNaturalNumber},
		{input: `@q | 1.5`, want: "1.5", wantTyp: LiteralAnyNumber},
		{input: `@q | 3e4`, want: "3e4", wantTyp: LiteralAnyNumber},
		{input: `@q | 3E4`, want: "3E4", wantTyp: LiteralAnyNumber},
		{input: `@q | 1.35E-9`, want: "1.35E-9", wantTyp: LiteralAnyNumber},
		{input: `@q | -1`, want: "-1", wantTyp: LiteralAnyNumber},
		{input: `@q | - 1`, want: "-1", wantTyp: LiteralAnyNumber},
		{input: `@q | -1.5`, want: "-1.5", wantTyp: LiteralAnyNumber},
		{input: `@q | -3e4`, want: "-3e4", wantTyp: LiteralAnyNumber},
		{input: `@q | -3E4`, want: "-3E4", wantTyp: LiteralAnyNumber},
		{input: `@q | -3e-4`, want: "-3e-4", wantTyp: LiteralAnyNumber},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), tc.input)
			require.NoError(t, err)

			lits := FindNodes[*LiteralNode](a)
			require.Len(t, lits, 1)
			require.Equal(t, tc.want, lits[0].Text())
			require.Equal(t, tc.wantTyp, lits[0].LiteralType())
		})
	}
}

// TestParse_NumericNames verifies that names that resemble numbers, such as
// `3e4`, are still names after a dot.
func TestParse_NumericNames(t *testing.T) {
	for _, input := range []string{`@q.3e4`, `@q | .3e4`, `@q | .123abc`, `@q | .007bond`, `@q | .007`} {
		t.Run(input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), input)
			require.NoError(t, err)
			require.Empty(t, FindNodes[*LiteralNode](a))
			tbl := FindFirstNode[*TblSelectorNode](a)
			require.NotNil(t, tbl)
			require.Equal(t, input[strings.LastIndex(input, ".")+1:], tbl.Table().Table)
		})
	}
}

// TestParse_IssueOrder verifies that a ParseError's issues are ordered by
// position, whichever stage (lexer, parser, or the post-parse checks) found
// them, so that the first issue is the earliest problem in the input.
func TestParse_IssueOrder(t *testing.T) {
	testCases := []struct {
		input     string
		wantToken string
		wantMsg   string
		wantCount int
	}{
		// The lexer error at '^' comes after the parser error at 'garbage'.
		{input: `@q.a garbage ^`, wantToken: "garbage", wantMsg: "unexpected 'garbage'", wantCount: 2},
		// The whitespace before '.b' comes before the parser error.
		{
			input: `@q | .a .b garbage`, wantToken: ".b",
			wantMsg: "unexpected whitespace before '.b'", wantCount: 2,
		},
		// The parser and the multiple-statements check both flag 'garbage':
		// only the parser's issue is kept.
		{input: `@q.a; garbage`, wantToken: "garbage", wantMsg: "unexpected 'garbage'", wantCount: 1},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe))
			require.Len(t, pe.Issues, tc.wantCount, "issues: %v", pe.Issues)
			require.Equal(t, tc.wantToken, pe.First().Token)
			require.Equal(t, tc.wantMsg, pe.First().Msg)
			for i := 1; i < len(pe.Issues); i++ {
				require.Less(t, pe.Issues[i-1].Span.Start, pe.Issues[i].Span.Start)
			}
		})
	}
}

// TestParse_LineComments verifies that a '#' comment runs to the end of the
// line or the end of the input, whichever comes first, and that '#' starts a
// comment only at the start of a line or after whitespace.
func TestParse_LineComments(t *testing.T) {
	for _, input := range []string{
		"@q.a # note",
		"@q.a; # note",
		"@q.a #",
		"@q.a # note\n",
		"@q.a # note\n| .v",
		"@q.a # note\r\n| .v # another",
		"# note\n@q.a",
		"#note\n@q.a",
		"@q.a\t# note",
		"@q.a\n# note\n| .v",
		"@q.a\r\n#note",
	} {
		t.Run(input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), input)
			require.NoError(t, err)
			require.Equal(t, "@q", a.Segments()[0].Children()[0].(*TblSelectorNode).Handle())
		})
	}

	// A comment hides the rest of its line only.
	_, err := Parse(lg.Discard(), "@q.a # note | .v\ngarbage")
	require.Error(t, err)
	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.Equal(t, "garbage", pe.First().Token)
	require.Equal(t, 2, pe.First().Line)

	// Only "\n" ends a comment: text after a lone "\r" is still part of it.
	for _, input := range []string{
		"@q.a # note\r| .v",
		"@q.a # note\r | .v\n",
		"@q.a # note\r.b",
	} {
		t.Run(input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), input)
			require.NoError(t, err)
			require.Len(t, a.Segments(), 1)
		})
	}
}

// TestParse_NoFalseWhitespaceIssue verifies that the post-parse adjacency
// check, which also runs after ANTLR reports errors, reports whitespace only
// when the gap between two tokens really is whitespace (or a comment), not
// when it holds a character the lexer rejected or tokens consumed by ANTLR's
// error recovery.
func TestParse_NoFalseWhitespaceIssue(t *testing.T) {
	testCases := []struct {
		input     string
		wantFirst string
	}{
		{input: `@q | .a^.b`, wantFirst: "unexpected '^'"},
		{input: `@q.a | join(@q , .a.v == .b.v)`, wantFirst: "unexpected ','"},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe))
			require.Equal(t, tc.wantFirst, pe.First().Msg)
			for _, iss := range pe.Issues {
				require.NotContains(t, iss.Msg, "whitespace", "issues: %v", pe.Issues)
			}
		})
	}

	// A comment between the parts is still reported: the gap is whitespace
	// and a comment, nothing else.
	_, err := Parse(lg.Discard(), "@q | .a # note\n.b")
	require.Error(t, err)
	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	require.Equal(t, "unexpected whitespace before '.b'", pe.First().Msg)
}

// TestParse_UnaryOperators verifies that unary minus and plus apply to any
// expression, and that the unary operators sq can't render, '!' and '~', are
// reported as syntax errors at their position.
func TestParse_UnaryOperators(t *testing.T) {
	for _, input := range []string{
		`@q.a | -.v`,
		`@q.a | - .v`,
		`@q.a | +.v`,
		`@q.a | -(1)`,
		`@q.a | -(.v * 2)`,
		`@q.a | -sum(.v)`,
		`@q.a | - -.v`,
		`@q.a | .w - -.v`,
		`@q.a | where(-.v < 0)`,
		`@q.a | max(-.v)`,
	} {
		t.Run(input, func(t *testing.T) {
			a, err := Parse(lg.Discard(), input)
			require.NoError(t, err)

			// A unary operator is the first child of its expression. Any
			// other '-' or '+', such as the binary minus in `.w - -.v`,
			// isn't.
			var found bool
			for _, expr := range FindNodes[*ExprNode](a) {
				children := expr.Children()
				if len(children) < 2 {
					continue
				}
				if op, ok := children[0].(*OperatorNode); ok && (op.Text() == "-" || op.Text() == "+") {
					found = true
				}
			}
			require.True(t, found, "expected a unary operator node")
		})
	}

	testCases := []struct {
		input string
		token string
		start int
	}{
		{input: `@q.a | !.v`, token: "!", start: 7},
		{input: `@q.a | ~.v`, token: "~", start: 7},
		{input: `@q.a | where(!(.v == 1))`, token: "!", start: 13},
	}
	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			require.Len(t, pe.Issues, 1)
			require.Equal(t, tc.token, pe.First().Token)
			require.Equal(t, "unsupported operator '"+tc.token+"'", pe.First().Msg)
			require.Equal(t, &Span{Start: tc.start, Stop: tc.start}, pe.First().Span)
		})
	}
}

// TestParse_AliasWhitespace verifies that an alias must touch what it names,
// and its name must touch the colon, in every alias position. Whitespace
// inside a row range is still allowed.
func TestParse_AliasWhitespace(t *testing.T) {
	for _, input := range []string{
		`@q.a | .v:x`,
		`@q.a | .v:"x y"`,
		`@q.a:t | .v`,
		`@q | .a:t | .v`,
		`@q.a | join(.b:t, .v)`,
		`@q.a | count:n`,
		`@q.a | count(*):n`,
		`@q.a | sum(.v):n`,
		`@q.a | (1+2):n`,
		`@q.a | .v:x, .w:y`,
		`@q.a | .[ 0 : 1 ]`,
	} {
		t.Run(input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), input)
			require.NoError(t, err)
		})
	}

	testCases := []struct {
		input string
		token string
		start int
	}{
		{input: `@q.a | .v :x`, token: ":", start: 10},
		{input: `@q.a | .v: x`, token: "x", start: 11},
		{input: `@q.a | .v : x`, token: ":", start: 10},
		{input: `@q.a | .v: "x y"`, token: `"x y"`, start: 11},
		{input: `@q.a | .v :count`, token: ":", start: 10},
		{input: `@q.a | .v: count`, token: "count", start: 11},
		{input: `@q.a | .v: where`, token: "where", start: 11},
		{input: "@q.a | .v:\nx", token: "x", start: 11},
		{input: `@q.a :t | .v`, token: ":", start: 5},
		{input: `@q | .a :t | .v`, token: ":", start: 8},
		{input: `@q.a | join(.b :t, .v)`, token: ":", start: 15},
		{input: `@q.a | count :n`, token: ":", start: 13},
		{input: `@q.a | count(*): n`, token: "n", start: 17},
		{input: `@q.a | count_unique(.v) :n`, token: ":", start: 24},
		{input: `@q.a | sum(.v) :n`, token: ":", start: 15},
		{input: `@q.a | (1+2) :n`, token: ":", start: 13},
	}
	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			require.Equal(t, "unexpected whitespace before '"+tc.token+"'", pe.First().Msg)
			require.Equal(t, tc.start, pe.First().Span.Start)
		})
	}
}

// TestParse_OrderByDirectionWhitespace verifies that an order_by direction
// suffix must touch its selector.
func TestParse_OrderByDirectionWhitespace(t *testing.T) {
	testCases := []struct {
		input string
		token string
		start int
	}{
		{input: `@q.a | order_by(.v -)`, token: "-", start: 19},
		{input: `@q.a | order_by(.v +)`, token: "+", start: 19},
		{input: `@q.a | sort_by(.w, .v  -)`, token: "-", start: 23},
		{input: `@q.a | order_by(.a.v -)`, token: "-", start: 21},
	}
	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			require.Equal(t, tc.token, pe.First().Token)
			require.Equal(t, "unexpected whitespace before '"+tc.token+"'", pe.First().Msg)
			require.Equal(t, &Span{Start: tc.start, Stop: tc.start}, pe.First().Span)
		})
	}

	for _, input := range []string{
		`@q.a | order_by(.v-)`,
		`@q.a | order_by(.v+)`,
		`@q.a | order_by(.v)`,
		`@q.a | order_by(.v-, .w+)`,
		`@q.a | order_by(.v- , .w)`,
	} {
		_, err := Parse(lg.Discard(), input)
		require.NoError(t, err, input)
	}
}

// TestParse_LineCommentNeedsWhitespace verifies that a '#' that touches the
// token before it is a syntax error rather than the start of a comment, so
// that `.v#2024` doesn't silently run as `.v`.
func TestParse_LineCommentNeedsWhitespace(t *testing.T) {
	testCases := []struct {
		input string
		start int
	}{
		{input: "@q.a#note", start: 4},
		{input: "@q | .a#x", start: 7},
		{input: "@q.a | .v#2024", start: 9},
		{input: "@q.a;#x", start: 5},
		{input: "@q.a | .v #ok\n| .w#bad", start: 18},
	}
	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "expected *ParseError, got %T: %v", err, err)
			require.Equal(t, "#", pe.First().Token)
			require.Equal(t, "unexpected '#'", pe.First().Msg)
			require.Equal(t, &Span{Start: tc.start, Stop: tc.start}, pe.First().Span)
		})
	}
}

// TestIsBlank verifies that IsBlank reports a query that holds only
// whitespace and comments.
func TestIsBlank(t *testing.T) {
	for _, input := range []string{"", " ", "\t\r\n", "#", "# note", "# a\n# b\n", "  # a\r\n"} {
		require.True(t, IsBlank(input), "%q", input)
	}
	for _, input := range []string{"@q", "# a\n@q", ".a # note", "^", "# a\r@q\n.b"} {
		require.False(t, IsBlank(input), "%q", input)
	}
}

// TestParse_EOFAfterComment verifies that an "unexpected end of input"
// issue after a trailing comment is placed just after the last token, where
// the query ends, rather than after the comment.
func TestParse_EOFAfterComment(t *testing.T) {
	testCases := []struct {
		input     string
		line, col int
		start     int
	}{
		{input: "@q.a | # note", line: 1, col: 6, start: 6},
		{input: "@q.a |\n# note\n# more", line: 1, col: 6, start: 6},
		{input: "@q.a | where(\n  # note", line: 1, col: 13, start: 13},
		{input: "@q.a |", line: 1, col: 6, start: 6}, // No comment: unchanged.
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)
			var pe *ParseError
			require.True(t, errors.As(err, &pe))
			iss := pe.First()
			require.Equal(t, "unexpected end of input", iss.Msg)
			require.Equal(t, tc.line, iss.Line)
			require.Equal(t, tc.col, iss.Col)
			require.NotNil(t, iss.Span)
			require.Equal(t, tc.start, iss.Span.Start)
			require.True(t, iss.Span.Empty())
		})
	}
}

// TestParse_RejectedTextIssues verifies the issues reported for text the
// lexer rejects, such as a non-ASCII bare name. A run of adjacent characters
// that no token can begin with is one issue that names and spans the run (not
// starting at the '.' that began the failed NAME). A parser issue that's only
// a consequence of the lexer dropping rejected text is not reported, but one
// that's an error of its own is kept, even directly after rejected text.
// See #1601.
func TestParse_RejectedTextIssues(t *testing.T) {
	type wantIssue struct {
		Msg  string
		Line int
		Col  int
		Span Span
	}

	testCases := []struct {
		input string
		want  []wantIssue
	}{
		{
			// The lexer rejects ".日" as one unit, then "本".
			input: `@x | .日本`,
			want:  []wantIssue{{"unexpected '日本'", 1, 6, Span{Start: 6, Stop: 7}}},
		},
		{
			input: `@x | .a日本`,
			want:  []wantIssue{{"unexpected '日本'", 1, 7, Span{Start: 7, Stop: 8}}},
		},
		{
			input: `@x | 日本`,
			want:  []wantIssue{{"unexpected '日本'", 1, 5, Span{Start: 5, Stop: 6}}},
		},
		{
			// The parser's "unexpected '|'" follows the rejected text.
			input: `@x | .日本 | .b`,
			want:  []wantIssue{{"unexpected '日本'", 1, 6, Span{Start: 6, Stop: 7}}},
		},
		{
			// The parser's "unexpected end of input" follows the rejected text.
			input: `@x | .a | 日`,
			want:  []wantIssue{{"unexpected '日'", 1, 10, Span{Start: 10, Stop: 10}}},
		},
		{
			input: "@x | .a |\n  .日本",
			want:  []wantIssue{{"unexpected '日本'", 2, 3, Span{Start: 13, Stop: 14}}},
		},
		{
			input: `@x | .a ^^`,
			want:  []wantIssue{{"unexpected '^^'", 1, 8, Span{Start: 8, Stop: 9}}},
		},
		{
			// The lexer rejects ". " (the '.' needs a name after it, and the
			// space is fine on its own), then "日", then "本". The space is
			// rejected text but not in error, so it doesn't join the '.' and
			// "日本" into one issue.
			input: `@x | . 日本`,
			want: []wantIssue{
				{"unexpected '.'", 1, 5, Span{Start: 5, Stop: 5}},
				{"unexpected '日本'", 1, 7, Span{Start: 7, Stop: 8}},
			},
		},
		{
			// Whitespace separates the two rejected runs, so they're two
			// issues.
			input: `@x | .a, 日 本`,
			want: []wantIssue{
				{"unexpected '日'", 1, 9, Span{Start: 9, Stop: 9}},
				{"unexpected '本'", 1, 11, Span{Start: 11, Stop: 11}},
			},
		},
		{
			// "^" and ".日本" are separate rejections, and the '.' between
			// them isn't in error, so they're two issues.
			input: `@x | ^.日本`,
			want: []wantIssue{
				{"unexpected '^'", 1, 5, Span{Start: 5, Stop: 5}},
				{"unexpected '日本'", 1, 7, Span{Start: 7, Stop: 8}},
			},
		},
		{
			// The parser's "unexpected ')'" directly follows rejected text,
			// but it's a real error of its own: "@x | .a )" fails at the ')'
			// too.
			input: `@x | .a ^ )`,
			want: []wantIssue{
				{"unexpected '^'", 1, 8, Span{Start: 8, Stop: 8}},
				{"unexpected ')'", 1, 10, Span{Start: 10, Stop: 10}},
			},
		},
		{
			input: "@x | .a ^ # c\n)",
			want: []wantIssue{
				{"unexpected '^'", 1, 8, Span{Start: 8, Stop: 8}},
				{"unexpected ')'", 2, 0, Span{Start: 14, Stop: 14}},
			},
		},
		{
			// In each of the following, the parser's "unexpected ')'" is a
			// real error, and a name in place of the rejected text doesn't
			// fit where the text was: after an alias, after a literal,
			// after rejected text, after a bare count, or before a handle.
			input: `@x | .a:b ^)`,
			want: []wantIssue{
				{"unexpected '^'", 1, 10, Span{Start: 10, Stop: 10}},
				{"unexpected ')'", 1, 11, Span{Start: 11, Stop: 11}},
			},
		},
		{
			input: `@x | 1 ^)`,
			want: []wantIssue{
				{"unexpected '^'", 1, 7, Span{Start: 7, Stop: 7}},
				{"unexpected ')'", 1, 8, Span{Start: 8, Stop: 8}},
			},
		},
		{
			input: `@x | .a ^ ^ )`,
			want: []wantIssue{
				{"unexpected '^'", 1, 8, Span{Start: 8, Stop: 8}},
				{"unexpected '^'", 1, 10, Span{Start: 10, Stop: 10}},
				{"unexpected ')'", 1, 12, Span{Start: 12, Stop: 12}},
			},
		},
		{
			input: `@x | .a | count ^ )`,
			want: []wantIssue{
				{"unexpected '^'", 1, 16, Span{Start: 16, Stop: 16}},
				{"unexpected ')'", 1, 18, Span{Start: 18, Stop: 18}},
			},
		},
		{
			input: `^ @x | .a )`,
			want: []wantIssue{
				{"unexpected '^'", 1, 0, Span{Start: 0, Stop: 0}},
				{"unexpected ')'", 1, 10, Span{Start: 10, Stop: 10}},
			},
		},
		{
			// The stray ')' is an error in the placeholder parse too, so the
			// end-of-input issue is kept, though it's only a consequence of
			// the rejected text. That the original parse reports the ')' at
			// the same place doesn't make the two parses' recovery alike:
			// once a placeholder adds a token, recovery can diverge and hide a
			// later real error. Keeping a spurious issue is the lesser harm.
			input: `@x | ) | .日本`,
			want: []wantIssue{
				{"unexpected ')'", 1, 5, Span{Start: 5, Stop: 5}},
				{"unexpected '日本'", 1, 10, Span{Start: 10, Stop: 11}},
				{"unexpected end of input", 1, 12, Span{Start: 12, Stop: 11}},
			},
		},
		{
			// After the same stray ')', the placeholder doesn't fit after the
			// literal, so the last ')' is still kept.
			input: `@x | ) | 1 ^)`,
			want: []wantIssue{
				{"unexpected ')'", 1, 5, Span{Start: 5, Stop: 5}},
				{"unexpected '^'", 1, 11, Span{Start: 11, Stop: 11}},
				{"unexpected ')'", 1, 12, Span{Start: 12, Stop: 12}},
			},
		},
		{
			// The lexer rejects the '.', since it needs a name after it, and
			// lexes the ')' after it as written. The last ')' is a real
			// error all the same.
			input: `@x | where(.a == .) )`,
			want: []wantIssue{
				{"unexpected '.'", 1, 17, Span{Start: 17, Stop: 17}},
				{"unexpected ')'", 1, 20, Span{Start: 20, Stop: 20}},
			},
		},
		{
			input: "@x | ( .)\n)",
			want: []wantIssue{
				{"unexpected '.'", 1, 7, Span{Start: 7, Stop: 7}},
				{"unexpected ')'", 2, 0, Span{Start: 10, Stop: 10}},
			},
		},
		{
			// Here the parser's issue at the ')' is only a consequence of
			// the rejected '.'.
			input: `@x | where(.a == .)`,
			want:  []wantIssue{{"unexpected '.'", 1, 17, Span{Start: 17, Stop: 17}}},
		},
		{
			// The '\日' is an invalid escape, and the closing '"' then opens
			// an unterminated string. The '"' is fine on its own, so it
			// doesn't join the '日' in one issue.
			input: `@x | ."a\日"`,
			want: []wantIssue{
				{"unexpected '日'", 1, 9, Span{Start: 9, Stop: 9}},
				{"unexpected '\"'", 1, 10, Span{Start: 10, Stop: 10}},
			},
		},
		{
			// The lexer rejects ".日本", then the '=', which needs another
			// '='. The '=' doesn't join "日本", and the ')' closes the '('.
			input: `@x | (.日本=)`,
			want: []wantIssue{
				{"unexpected '日本'", 1, 7, Span{Start: 7, Stop: 8}},
				{"unexpected '='", 1, 9, Span{Start: 9, Stop: 9}},
			},
		},
		{
			// With a trailing comment, the end of input is placed after the
			// rejected text, not on it.
			input: `@x | where(.日 # c`,
			want: []wantIssue{
				{"unexpected '日'", 1, 12, Span{Start: 12, Stop: 12}},
				{"unexpected end of input", 1, 13, Span{Start: 13, Stop: 12}},
			},
		},
		{
			input: `@x | where(.a^ # c`,
			want: []wantIssue{
				{"unexpected '^'", 1, 13, Span{Start: 13, Stop: 13}},
				{"unexpected end of input", 1, 14, Span{Start: 14, Stop: 13}},
			},
		},
		{
			input: "@x | .a |\r\n  .日本",
			want:  []wantIssue{{"unexpected '日本'", 2, 3, Span{Start: 14, Stop: 15}}},
		},
		{
			input: "@x | .a ^\r\n)",
			want: []wantIssue{
				{"unexpected '^'", 1, 8, Span{Start: 8, Stop: 8}},
				{"unexpected ')'", 2, 0, Span{Start: 11, Stop: 11}},
			},
		},
		{
			// The lexer rejects the '.', and lexes "&&" as written, so it
			// isn't split into a spurious issue for the second '&'. See
			// TestParse_LexerResumesAtFailedOnChar.
			input: `@x | .t | (.&& .a)`,
			want:  []wantIssue{{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}}},
		},
		{
			input: `@x | .t | (.<= 2)`,
			want:  []wantIssue{{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}}},
		},
		{
			input: `@x | .t | (.>= 2)`,
			want:  []wantIssue{{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}}},
		},
		{
			input: `@x | .t | (.<< 2)`,
			want:  []wantIssue{{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}}},
		},
		{
			input: `@x | .t | (.|| .a)`,
			want:  []wantIssue{{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}}},
		},
		{
			// The lexer rejects the '.' and lexes the ';' as written, so the
			// second statement is reported as such.
			input: "@x | .a.;\n@y | .b",
			want: []wantIssue{
				{"unexpected '.'", 1, 7, Span{Start: 7, Stop: 7}},
				{"multiple statements are not supported", 2, 0, Span{Start: 10, Stop: 11}},
			},
		},
		{
			// In each of the following, the issue after the '.' is a real
			// error of its own: a stray ')', a third '&', a '|' that ends a
			// statement, or an '=' left over from "!=" or "<<".
			input: `@x | .)`,
			want: []wantIssue{
				{"unexpected '.'", 1, 5, Span{Start: 5, Stop: 5}},
				{"unexpected ')'", 1, 6, Span{Start: 6, Stop: 6}},
			},
		},
		{
			input: ".) # c",
			want: []wantIssue{
				{"unexpected '.'", 1, 0, Span{Start: 0, Stop: 0}},
				{"unexpected ')'", 1, 1, Span{Start: 1, Stop: 1}},
			},
		},
		{
			input: `@x | .a == .&&& .b`,
			want: []wantIssue{
				{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}},
				{"unexpected '&'", 1, 14, Span{Start: 14, Stop: 14}},
			},
		},
		{
			input: `@x | .a.;|`,
			want: []wantIssue{
				{"unexpected '.'", 1, 7, Span{Start: 7, Stop: 7}},
				{"unexpected '|'", 1, 9, Span{Start: 9, Stop: 9}},
			},
		},
		{
			input: `@x | .a == .!== .b`,
			want: []wantIssue{
				{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}},
				{"unexpected '='", 1, 14, Span{Start: 14, Stop: 14}},
			},
		},
		{
			input: `@x | .a == .<<= .b`,
			want: []wantIssue{
				{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}},
				{"unexpected '='", 1, 14, Span{Start: 14, Stop: 14}},
			},
		},
		{
			// In each of the following, the parser fails on the character
			// after the '.', and its recovery from that skips the stray ')',
			// as it does for the same query without the '.' (on master too,
			// "@x | .a, :)" reports only the ':'). The issue at the ':' is
			// only a consequence of the '.', so only the '.' is reported;
			// the ':' and then the ')' are reported once it's fixed.
			input: `@x | .a, .:)`,
			want:  []wantIssue{{"unexpected '.'", 1, 9, Span{Start: 9, Stop: 9}}},
		},
		{
			input: `@x | .||) | .b`,
			want:  []wantIssue{{"unexpected '.'", 1, 5, Span{Start: 5, Stop: 5}}},
		},
		{
			input: `@x | .a == .;)`,
			want:  []wantIssue{{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}}},
		},
		{
			// A combining mark that no token can begin with is reported with
			// the character it combines with, as one user-perceived
			// character: "á" here is 'a' and U+0301. It's still one issue
			// with the rest of a run.
			input: "@x | .a\u0301",
			want:  []wantIssue{{"unexpected 'a\u0301'", 1, 6, Span{Start: 6, Stop: 7}}},
		},
		{
			// "café" in decomposed form, as some macOS sources write it.
			input: "@x | .cafe\u0301",
			want:  []wantIssue{{"unexpected 'e\u0301'", 1, 9, Span{Start: 9, Stop: 10}}},
		},
		{
			input: "@x | .a\u0301日",
			want:  []wantIssue{{"unexpected 'a\u0301日'", 1, 6, Span{Start: 6, Stop: 8}}},
		},
		{
			// With nothing before it, the mark is reported on its own.
			input: "\u0301",
			want:  []wantIssue{{"unexpected '\u0301'", 1, 0, Span{Start: 0, Stop: 0}}},
		},
		{
			// The mark is drawn on the ')', which the parser would report on
			// its own: it's reported once, with the mark.
			input: "@x | .a )\u0301",
			want:  []wantIssue{{"unexpected ')\u0301'", 1, 8, Span{Start: 8, Stop: 9}}},
		},
		{
			// U+0600 is a prepended mark, which joins the character after it,
			// so the grapheme that the second issue's mark ends starts at the
			// U+0600 in the first issue. The second issue starts after it.
			input: "^\u06001\u0308",
			want: []wantIssue{
				{"unexpected '^\u0600'", 1, 0, Span{Start: 0, Stop: 1}},
				{"unexpected '1\u0308'", 1, 2, Span{Start: 2, Stop: 3}},
			},
		},
		{
			// Each '.' needs a name after it.
			input: `..`,
			want: []wantIssue{
				{"unexpected '.'", 1, 0, Span{Start: 0, Stop: 0}},
				{"unexpected '.'", 1, 1, Span{Start: 1, Stop: 1}},
			},
		},
		{
			// The end of input is placed after the '.', not after the space
			// or on the '#'.
			input: "@x | where(. # c",
			want: []wantIssue{
				{"unexpected '.'", 1, 11, Span{Start: 11, Stop: 11}},
				{"unexpected end of input", 1, 12, Span{Start: 12, Stop: 11}},
			},
		},
		{
			// Two runs of rejected text before a real error.
			input: `@x | 日 | 本 )`,
			want: []wantIssue{
				{"unexpected '日'", 1, 5, Span{Start: 5, Stop: 5}},
				{"unexpected '本'", 1, 9, Span{Start: 9, Stop: 9}},
				{"unexpected ')'", 1, 11, Span{Start: 11, Stop: 11}},
			},
		},
		{
			// The missing ')' is a real error: "@x | .a == (.x" lacks it too.
			input: `@x | .a == (日`,
			want: []wantIssue{
				{"unexpected '日'", 1, 12, Span{Start: 12, Stop: 12}},
				{"unexpected end of input", 1, 13, Span{Start: 13, Stop: 12}},
			},
		},
		{
			// The parser's "unexpected '|'" is a real error of its own: the
			// token before it is a '|', not rejected text.
			input: `@x | .a 日 | | .b`,
			want: []wantIssue{
				{"unexpected '日'", 1, 8, Span{Start: 8, Stop: 8}},
				{"unexpected '|'", 1, 12, Span{Start: 12, Stop: 12}},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			_, err := Parse(lg.Discard(), tc.input)
			require.Error(t, err)

			var pe *ParseError
			require.True(t, errors.As(err, &pe))

			got := make([]wantIssue, 0, len(pe.Issues))
			for _, iss := range pe.Issues {
				require.NotNil(t, iss.Span, "issue %q has no span", iss.Msg)
				got = append(got, wantIssue{iss.Msg, iss.Line, iss.Col, *iss.Span})
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestParse_RejectedRunAllocs verifies that the memory a parse allocates for
// a long run of rejected characters grows linearly with the run's length.
// Rebuilding the issue's token and message as each character joins the run
// made it grow quadratically: a run of 16384 runes allocated about 900 MB.
func TestParse_RejectedRunAllocs(t *testing.T) {
	allocs := func(n int) uint64 {
		input := "@x | .a " + strings.Repeat("日", n)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := Parse(lg.Discard(), input)
		runtime.ReadMemStats(&after)
		require.Error(t, err)
		return after.TotalAlloc - before.TotalAlloc
	}

	small, large := allocs(2048), allocs(8192)
	// Four times the runes: about four times the bytes if linear, sixteen
	// if quadratic.
	require.Less(t, float64(large)/float64(small), 8.0,
		"2048 runes: %d bytes; 8192 runes: %d bytes", small, large)
}

// TestParse_LexerResumesAtFailedOnChar verifies that when the lexer fails on
// a character that can begin a token, it drops only the text before that
// character and lexes the rest as written: in ".<=", the '.' is rejected and
// "<=" is still one token. This relies on ANTLR calling the error listener
// just before the lexer's recovery drops a character. See lexerError.
func TestParse_LexerResumesAtFailedOnChar(t *testing.T) {
	parseMu.Lock()
	_, tokens, lexErrs, _ := antlrParse(lg.Discard(), `@x | .t | (.<= 2)`)
	parseMu.Unlock()
	var texts []string
	for _, tok := range tokens.GetAllTokens() {
		if tok.GetChannel() == antlr.TokenDefaultChannel && tok.GetTokenType() != antlr.TokenEOF {
			texts = append(texts, tok.GetText())
		}
	}
	require.Equal(t, []string{"@x", "|", ".t", "|", "(", "<=", "2", ")"}, texts)
	require.Len(t, lexErrs.rejections, 1)
	require.Equal(t, Span{Start: 11, Stop: 11}, lexErrs.rejections[0].span)
}
