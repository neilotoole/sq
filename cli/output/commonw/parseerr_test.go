package commonw_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/lg"
)

func newMonoPrinting() *output.Printing {
	pr := output.NewPrinting()
	pr.EnableColor(false) // deterministic output for tests
	return pr
}

func newColorPrinting() *output.Printing {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	return pr
}

func TestRenderParseError_SingleIssue(t *testing.T) {
	t.Parallel()

	pe := &ast.ParseError{
		Input: ".actor | this_is_invalid(.first_name)",
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   9,
				Span:  &ast.Span{Start: 9, Stop: 23},
				Token: "this_is_invalid",
				Msg:   "unexpected 'this_is_invalid'",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)

	got := buf.String()
	require.Contains(t, got, "syntax error at line 1, col 10: unexpected 'this_is_invalid'")
	require.Contains(t, got, ".actor | this_is_invalid(.first_name)")
	require.Contains(t, got, "this_is_invalid")
	require.Contains(t, got, "~~~~~~~~~~~~~~~",
		"expected caret line marking the offending span")
}

func TestRenderParseError_WithSuggestion(t *testing.T) {
	t.Parallel()

	pe := &ast.ParseError{
		Input: ".actor | mx(.id)",
		Issues: []ast.ParseIssue{
			{
				Line:       1,
				Col:        9,
				Span:       &ast.Span{Start: 9, Stop: 10},
				Token:      "mx",
				Msg:        "unexpected 'mx'",
				Suggestion: "max",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	require.Contains(t, buf.String(), "did you mean 'max'?")
}

// TestRenderParseError_MultipleIssues verifies that of several issues, only
// the first is shown, in both the full rendering and the summary: later
// issues are often consequences of the first, and a report of several is
// long. The JSON error format still has every issue.
func TestRenderParseError_MultipleIssues(t *testing.T) {
	t.Parallel()

	pe := &ast.ParseError{
		Input: ".actor | bad1 | bad2",
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   9,
				Span:  &ast.Span{Start: 9, Stop: 12},
				Token: "bad1",
				Msg:   "unexpected 'bad1'",
			},
			{
				Line:  1,
				Col:   16,
				Span:  &ast.Span{Start: 16, Stop: 19},
				Token: "bad2",
				Msg:   "unexpected 'bad2'",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	require.Equal(t, "sq: syntax error at line 1, col 10: unexpected 'bad1'\n"+
		"\n"+
		"  .actor | bad1 | bad2\n"+
		"           ~~~~\n", buf.String())

	buf.Reset()
	commonw.RenderParseErrorSummary(buf, newMonoPrinting(), pe)
	require.Equal(t, "sq: syntax error at line 1, col 10: unexpected 'bad1'\n", buf.String())
}

func TestRenderParseError_NoSpanFallback(t *testing.T) {
	t.Parallel()

	// Defensive: nil Span with no Token. Should still render a usable message
	// from Line/Col. Real lexer errors now synthesize a Token and Span, but
	// this exercises the renderer's fallback path.
	pe := &ast.ParseError{
		Input: ".actor # bad",
		Issues: []ast.ParseIssue{
			{
				Line: 1,
				Col:  7,
				Msg:  "unexpected '#'",
			},
		},
	}
	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)

	got := buf.String()
	require.Contains(t, got, "syntax error at line 1, col 8: unexpected '#'")
	require.Contains(t, got, ".actor # bad")
}

func TestRenderParseError_MultiLineInput(t *testing.T) {
	t.Parallel()

	pe := &ast.ParseError{
		Input: ".actor | bad\n.director | also_bad",
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   9,
				Span:  &ast.Span{Start: 9, Stop: 11},
				Token: "bad",
				Msg:   "unexpected 'bad'",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	got := buf.String()

	require.Contains(t, got, "syntax error at line 1, col 10: unexpected 'bad'")
	require.Contains(t, got, ".actor | bad")
	// Multi-line fallback still emits the caret line.
	require.Contains(t, got, "~~~")
	// The second input line should NOT appear in the rendered output
	// (we render the offending line only).
	require.NotContains(t, got, "also_bad")
}

// caretLine returns the first line of rendered output containing a caret
// (the "~~~" run), or "" if none. Used to assert exact caret placement.
func caretLine(rendered string) string {
	for ln := range strings.SplitSeq(rendered, "\n") {
		if strings.Contains(ln, "~") {
			return ln
		}
	}
	return ""
}

func TestRenderParseError_MultiLineCaretOnLaterLine(t *testing.T) {
	t.Parallel()

	// Short first line, error on line 2. Span carries ABSOLUTE rune offsets
	// (Start=11), but the caret must land under the token's line-local column
	// (9), matching the "col 10" header. Regression test for spanWithinLine
	// treating absolute offsets as line-local (caret shifted by the line's
	// start offset and truncated).
	pe := &ast.ParseError{
		Input: "a\n.actor | this_is_invalid",
		Issues: []ast.ParseIssue{
			{
				Line:  2,
				Col:   9,
				Span:  &ast.Span{Start: 11, Stop: 25},
				Token: "this_is_invalid",
				Msg:   "unexpected 'this_is_invalid'",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	got := buf.String()

	require.Contains(t, got, "syntax error at line 2, col 10:")
	// 2-space indent + 9 line-local columns = 11 spaces, then 15 tildes
	// covering "this_is_invalid".
	require.Equal(t, strings.Repeat(" ", 11)+strings.Repeat("~", 15), caretLine(got),
		"caret must sit under the token at its line-local column, not shifted by lineStart")
}

func TestRenderParseError_NonASCIICaret(t *testing.T) {
	t.Parallel()

	// A multibyte rune ('é') precedes the offending span; the caret must be
	// placed by rune offset so it sits directly under "gibberish".
	pe := &ast.ParseError{
		Input: `.actor | "café" | gibberish`,
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   18,
				Span:  &ast.Span{Start: 18, Stop: 26},
				Token: "gibberish",
				Msg:   "unexpected 'gibberish'",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	got := buf.String()

	// 2-space indent + 18 runes before "gibberish" = 20 spaces, then 9 tildes.
	require.Equal(t, strings.Repeat(" ", 20)+strings.Repeat("~", 9), caretLine(got),
		"caret must align by rune offset, not byte offset")
}

func TestRenderParseError_EOFCaret(t *testing.T) {
	t.Parallel()

	// The synthetic <EOF> token has a zero-width span (Stop < Start). The
	// renderer must still emit a single caret at the end-of-input position
	// rather than suppressing the caret line.
	pe := &ast.ParseError{
		Input: ".actor |",
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   8,
				Span:  &ast.Span{Start: 8, Stop: 7},
				Token: "<EOF>",
				Msg:   "unexpected end of input",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	got := buf.String()

	require.Contains(t, got, "unexpected end of input")
	// 2-space indent + 8 columns (length of ".actor |") = 10 spaces, then a
	// single caret at the end-of-input position.
	require.Equal(t, strings.Repeat(" ", 10)+"~", caretLine(got),
		"EOF should still produce a single caret at the end position")
}

func TestRenderParseError_MultiLineCaret_MultibytePrecedingLine(t *testing.T) {
	t.Parallel()

	// Line 1 holds a multibyte rune ('é'); the error is on line 2. lineStart
	// must be computed in RUNES (len([]rune("café"))+1 = 5), not bytes (6),
	// or the line-2 caret shifts. Span.Start is the absolute rune offset (14)
	// of "gibberish".
	pe := &ast.ParseError{
		Input: "café\n.actor | gibberish",
		Issues: []ast.ParseIssue{
			{
				Line:  2,
				Col:   9,
				Span:  &ast.Span{Start: 14, Stop: 22},
				Token: "gibberish",
				Msg:   "unexpected 'gibberish'",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	got := buf.String()

	require.Contains(t, got, "syntax error at line 2, col 10:")
	// 2-space indent + 9 line-local columns = 11 spaces, then 9 tildes under
	// "gibberish". A byte-based lineStart would shift this left by one.
	require.Equal(t, strings.Repeat(" ", 11)+strings.Repeat("~", 9), caretLine(got),
		"lineStart must use the rune length of the preceding line, not bytes")
}

func TestRenderParseError_EOFCaret_LaterLine(t *testing.T) {
	t.Parallel()

	// EOF on line 2: the empty span's absolute Start (10) must map to the
	// line-local end position via lineStart (2) and still emit a single caret.
	pe := &ast.ParseError{
		Input: "x\n.actor |",
		Issues: []ast.ParseIssue{
			{
				Line:  2,
				Col:   8,
				Span:  &ast.Span{Start: 10, Stop: 9},
				Token: "<EOF>",
				Msg:   "unexpected end of input",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	got := buf.String()

	require.Contains(t, got, "syntax error at line 2, col 9:")
	require.Equal(t, strings.Repeat(" ", 10)+"~", caretLine(got),
		"EOF caret on a later line must map to the line-local end position")
}

func TestRenderParseError_MutesStringQuotes(t *testing.T) {
	t.Parallel()

	input := `@sakila/local/sl3 | .actor | gibberish | ".first_name"`
	pe := &ast.ParseError{
		Input: input,
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   29,
				Span:  &ast.Span{Start: 29, Stop: 37},
				Token: "gibberish",
				Msg:   "unexpected 'gibberish'",
			},
		},
	}

	pr := newColorPrinting()
	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, pr, pe)
	out := buf.String()

	// Locate the inner content of the string token. When color is on the
	// quote characters carry their own SGR codes, so the literal
	// `".first_name"` won't appear as a contiguous substring; search for
	// the inner text instead.
	innerIdx := strings.Index(out, ".first_name")
	require.NotEqual(t, -1, innerIdx, "inner string token content not found in output")

	// The byte immediately before the opening `"` must be an ANSI SGR
	// terminator (`m`) — i.e., we just emitted a color escape for the
	// faint quote. Same for the inner-content boundary and the closing
	// quote. Easier to check: confirm pr.PuncQuote's ANSI bytes appear near
	// the string token.
	faintEsc := string(pr.PuncQuote.Seqs().Prefix)
	stringEsc := string(pr.String.Seqs().Prefix)
	require.NotEmpty(t, faintEsc, "pr.PuncQuote should emit a non-empty SGR sequence when color is on")
	require.NotEmpty(t, stringEsc, "pr.String should emit a non-empty SGR sequence when color is on")

	// Region around the string token must contain BOTH faint and string
	// escape codes (proving we emit the quotes and the inner content with
	// different colors). Use generous slack to capture all SGR codes for
	// the surrounding quote characters.
	regionEnd := min(innerIdx+len(".first_name")+64, len(out)) // slack for closing quote SGR codes
	region := out[max(0, innerIdx-64):regionEnd]
	// Extract the SGR-code substring of pr.PuncQuote and pr.String (between
	// the `\x1b[` prefix and the `m` terminator).
	faintCode := sgrCode(faintEsc)
	stringCode := sgrCode(stringEsc)
	require.NotEqual(t, faintCode, stringCode,
		"pr.PuncQuote and pr.String must differ (otherwise the test can't tell them apart)")
	require.Contains(t, region, faintCode, "expected pr.PuncQuote SGR around string quote characters")
	require.Contains(t, region, stringCode, "expected pr.String SGR inside string content")
}

// sgrCode extracts the parameter portion of a single SGR escape
// sequence (e.g. "\x1b[2m" -> "[2m"). Used by the test to compare
// pr.PuncQuote vs pr.String escape codes without depending on the exact
// numeric SGR values.
func sgrCode(s string) string {
	i := strings.Index(s, "\x1b")
	if i == -1 {
		return ""
	}
	j := strings.Index(s[i:], "m")
	if j == -1 {
		return s[i:]
	}
	return s[i : i+j+1]
}

func TestRenderParseError_MultiLineColorHilite(t *testing.T) {
	t.Parallel()

	// Multi-line input uses the plain-text + ErrorHilite overlay path (not
	// per-token colorization). With color on, the offending span must be
	// wrapped in pr.ErrorHilite's SGR codes.
	pe := &ast.ParseError{
		Input: ".actor | bad\n.director | x",
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   9,
				Span:  &ast.Span{Start: 9, Stop: 11},
				Token: "bad",
				Msg:   "unexpected 'bad'",
			},
		},
	}

	pr := newColorPrinting()
	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, pr, pe)
	out := buf.String()

	hiliteCode := sgrCode(string(pr.ErrorHilite.Seqs().Prefix))
	require.NotEmpty(t, hiliteCode, "pr.ErrorHilite should emit an SGR sequence when color is on")
	require.Contains(t, out, hiliteCode,
		"multi-line offending span must be wrapped in pr.ErrorHilite SGR codes")
	require.Contains(t, out, "bad")
}

func TestRenderParseError_ColorizesHandle(t *testing.T) {
	t.Parallel()

	input := "@sakila/local/sl3 | .actor | gibberish"
	pe := &ast.ParseError{
		Input: input,
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   29,
				Span:  &ast.Span{Start: 29, Stop: 37},
				Token: "gibberish",
				Msg:   "unexpected 'gibberish'",
			},
		},
	}

	pr := newColorPrinting()
	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, pr, pe)
	out := buf.String()

	// The input line is emitted with a 2-space indent followed immediately
	// by an ANSI SGR escape, then the handle text. Verify that:
	//   1. The handle text appears somewhere in the output.
	//   2. The two characters immediately before the handle's "@" are not
	//      plain spaces — i.e., an ANSI SGR code sits between the indent
	//      and the "@", proving the handle is colorized.
	const handleText = "@sakila/local/sl3"
	handleStart := strings.Index(out, handleText)
	require.NotEqual(t, -1, handleStart, "handle text not found in output")

	// The byte immediately before "@" must be part of an ANSI reset/color
	// sequence (e.g., "m" from "\x1b[34m"), not a plain space.
	require.NotEqual(t, byte(' '), out[handleStart-1],
		"expected an ANSI SGR byte immediately before '@', not a space: "+
			"handle does not appear to be colorized")
}

// TestRenderParseError_SummaryControlChars verifies that the one-line summary
// shows each control character in the issue's message, other than a tab, as a
// symbol, as the echoed query does, both on its own and above the echoed
// query: written as is, a carriage return would send the cursor back to the
// start of the line, a line feed would split the summary, and an escape would
// start a control sequence.
func TestRenderParseError_SummaryControlChars(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		msg  string
		want string
	}{
		{name: "carriage return", msg: "unexpected '\"a\rb\"'", want: "unexpected '\"a\u240db\"'"},
		{name: "line feed", msg: "unexpected '\"a\nb\"'", want: "unexpected '\"a\u240ab\"'"},
		{name: "backspace", msg: "unexpected '\b'", want: "unexpected '\u2408'"},
		{name: "escape", msg: "unexpected '\x1b[31m'", want: "unexpected '\u241b[31m'"},
		{name: "delete", msg: "unexpected '\x7f'", want: "unexpected '\u2421'"},
		{name: "C1 control", msg: "unexpected '\u009b31m'", want: "unexpected '\u242631m'"},
		{name: "line separator", msg: "unexpected '\u2028'", want: "unexpected '\u2426'"},
		{name: "tab", msg: "unexpected '\"a\tb\"'", want: "unexpected '\"a\tb\"'"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pe := &ast.ParseError{
				Input:  "@q | .a )",
				Issues: []ast.ParseIssue{{Line: 1, Col: 8, Span: &ast.Span{Start: 8, Stop: 8}, Token: ")", Msg: tt.msg}},
			}
			want := "sq: syntax error at line 1, col 9: " + tt.want

			buf := &bytes.Buffer{}
			commonw.RenderParseErrorSummary(buf, newMonoPrinting(), pe)
			require.Equal(t, want+"\n", buf.String())

			buf.Reset()
			commonw.RenderParseError(buf, newMonoPrinting(), pe)
			first, _, _ := strings.Cut(buf.String(), "\n")
			require.Equal(t, want, first)
		})
	}
}

// TestRenderParseError_SummaryControlCharsParsed verifies the summary for a
// carriage return in a query, as the parser reports it.
func TestRenderParseError_SummaryControlCharsParsed(t *testing.T) {
	t.Parallel()

	_, err := ast.Parse(lg.Discard(), "@x | .abcd: \"a\rb\"")
	var pe *ast.ParseError
	require.ErrorAs(t, err, &pe)

	buf := &bytes.Buffer{}
	commonw.RenderParseErrorSummary(buf, newMonoPrinting(), pe)
	require.Equal(t,
		"sq: syntax error at line 1, col 13: unexpected whitespace before '\"a\u240db\"'\n",
		buf.String())
}

func TestRenderParseError_SuggestionNoBlankLine(t *testing.T) {
	t.Parallel()

	pe := &ast.ParseError{
		Input: ".actor | mx(.id)",
		Issues: []ast.ParseIssue{
			{
				Line:       1,
				Col:        9,
				Span:       &ast.Span{Start: 9, Stop: 10},
				Token:      "mx",
				Msg:        "unexpected 'mx'",
				Suggestion: "max",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)
	got := buf.String()

	require.Contains(t, got, "did you mean 'max'?")
	// The suggestion must immediately follow the caret line, with no blank
	// line in between.
	require.NotContains(t, got, "\n\ndid you mean",
		"there must be no blank line above the 'did you mean' suggestion")
}

func TestRenderParseError_SuggestionColorized(t *testing.T) {
	t.Parallel()

	pe := &ast.ParseError{
		Input: ".actor | mx(.id)",
		Issues: []ast.ParseIssue{
			{
				Line:       1,
				Col:        9,
				Span:       &ast.Span{Start: 9, Stop: 10},
				Token:      "mx",
				Msg:        "unexpected 'mx'",
				Suggestion: "max",
			},
		},
	}

	pr := newColorPrinting()
	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, pr, pe)
	out := buf.String()

	// "max" appears only in the suggestion (the input and message use "mx").
	idx := strings.Index(out, "max")
	require.NotEqual(t, -1, idx, "suggestion candidate not found in output")

	faintCode := sgrCode(string(pr.PuncQuote.Seqs().Prefix))
	stringCode := sgrCode(string(pr.String.Seqs().Prefix))
	require.NotEqual(t, faintCode, stringCode)

	// The suggestion region must carry BOTH the faint SGR (the surrounding
	// quotes) and the string SGR (the candidate text).
	region := out[max(0, idx-32):min(idx+len("max")+32, len(out))]
	require.Contains(t, region, faintCode, "expected faint SGR around suggestion quotes")
	require.Contains(t, region, stringCode, "expected string SGR on the suggestion text")
}

// TestRenderParseError_CaretUsesDisplayWidth verifies that the caret is placed
// and sized by terminal columns rather than by rune count. A wide rune (CJK)
// occupies two columns, so a rune-offset indent leaves the caret short of the
// span it is supposed to mark.
func TestRenderParseError_CaretUsesDisplayWidth(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		span      ast.Span
		caretLine string
	}{
		{
			name:  "narrow runes keep a rune-count indent",
			input: `@q.a | ."ab", )`,
			span:  ast.Span{Start: 14, Stop: 14},
			// Every rune before the span is one column wide, so display
			// width and rune count agree.
			caretLine: "  " + strings.Repeat(" ", 14) + "~",
		},
		{
			name:  "wide runes are indented by display columns",
			input: `@q.a | ."日本", )`,
			span:  ast.Span{Start: 14, Stop: 14},
			// 12 narrow runes + 2 two-column runes = 16 columns, not 14.
			caretLine: "  " + strings.Repeat(" ", 16) + "~",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			span := tt.span
			pe := &ast.ParseError{
				Input: tt.input,
				Issues: []ast.ParseIssue{
					{
						Line:  1,
						Col:   span.Start,
						Span:  &span,
						Token: ")",
						Msg:   "unexpected ')'",
					},
				},
			}

			buf := &bytes.Buffer{}
			commonw.RenderParseError(buf, newMonoPrinting(), pe)

			lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
			require.Len(t, lines, 4, "expected summary, blank, input and caret lines")
			require.Contains(t, lines[0], "col 15:", "the reported column counts runes")
			require.Equal(t, tt.caretLine, lines[3])
		})
	}
}

// TestRenderParseError_CaretCoversWideSpan verifies that a span built from
// wide runes is underlined across all of its display columns.
func TestRenderParseError_CaretCoversWideSpan(t *testing.T) {
	pe := &ast.ParseError{
		Input: `@q.a | .日本`,
		Issues: []ast.ParseIssue{
			{
				Line:  1,
				Col:   8,
				Span:  &ast.Span{Start: 8, Stop: 9},
				Token: "日本",
				Msg:   "unexpected '日本'",
			},
		},
	}

	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, newMonoPrinting(), pe)

	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	require.Len(t, lines, 4, "expected summary, blank, input and caret lines")
	require.Contains(t, lines[0], "col 9:")
	require.Equal(t, "  "+strings.Repeat(" ", 8)+"~~~~", lines[3])
}

// TestRenderParseError_Tabs verifies that tabs in the input line are
// expanded to spaces, to the next multiple of 4 columns from the start of the
// query, in both the input line and the caret line, so that the caret lines
// up whatever the terminal's tab width.
func TestRenderParseError_Tabs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     string
		span      ast.Span
		line      int
		echo      string // the input line, less the indent
		caretLine string
	}{
		{
			name:      "tabs before the span",
			input:     "@q\t|\t.a, )",
			span:      ast.Span{Start: 9, Stop: 9},
			line:      1,
			echo:      "@q  |   .a, )",
			caretLine: "  " + strings.Repeat(" ", 12) + "~",
		},
		{
			name:      "tab after a wide rune",
			input:     "@q | .\"日\"\t, )",
			span:      ast.Span{Start: 12, Stop: 12},
			line:      1,
			echo:      "@q | .\"日\"  , )",
			caretLine: "  " + strings.Repeat(" ", 14) + "~",
		},
		{
			// The span ."a<TAB>b" starts at column 3; ."a ends at column 6,
			// the tab advances to the tab stop at column 8, and b" ends at
			// column 10: 7 columns in all.
			name:      "tab in the span",
			input:     "@q .\"a\tb\"",
			span:      ast.Span{Start: 3, Stop: 8},
			line:      1,
			echo:      "@q .\"a  b\"",
			caretLine: "     " + strings.Repeat("~", 7),
		},
		{
			name:      "tab in a quoted alias",
			input:     "@x | .abcd: \"a\tb\"",
			span:      ast.Span{Start: 12, Stop: 16},
			line:      1,
			echo:      "@x | .abcd: \"a  b\"",
			caretLine: "  " + strings.Repeat(" ", 12) + strings.Repeat("~", 6),
		},
		{
			// The joined emoji is one character, two columns wide, so the
			// text before the tab is 10 columns, and the tab advances to 12.
			name:      "tab after a joined emoji",
			input:     "@x | .\"👩\u200d💻\"\t, )",
			span:      ast.Span{Start: 14, Stop: 14},
			line:      1,
			echo:      "@x | .\"👩\u200d💻\"  , )",
			caretLine: "  " + strings.Repeat(" ", 14) + "~",
		},
		{
			// A position, such as the end of input, is marked with one '~',
			// even where a tab expands to several columns.
			name:      "position on a tab",
			input:     "@x | .a |\t# c",
			span:      ast.Span{Start: 9, Stop: 8},
			line:      1,
			echo:      "@x | .a |   # c",
			caretLine: "  " + strings.Repeat(" ", 9) + "~",
		},
		{
			// A carriage return would send the terminal back to the start of
			// the line, so it's shown as a visible character, one column wide.
			name:      "carriage return before a tab",
			input:     "@q\r\t)",
			span:      ast.Span{Start: 4, Stop: 4},
			line:      1,
			echo:      "@q\u240d )",
			caretLine: "  " + strings.Repeat(" ", 4) + "~",
		},
		{
			// A backspace would move the terminal back a column, so it's
			// shown as a visible character too.
			name:      "backspace before a tab",
			input:     "@x | .a\b\t)",
			span:      ast.Span{Start: 9, Stop: 9},
			line:      1,
			echo:      "@x | .a\u2408    )",
			caretLine: "  " + strings.Repeat(" ", 12) + "~",
		},
		{
			// An escape would start a terminal control sequence, such as one
			// that sets a color, so it's shown as a visible character, and
			// the rest of the sequence as text.
			name:      "escape",
			input:     "@x | .a\x1b[31m )",
			span:      ast.Span{Start: 14, Stop: 14},
			line:      1,
			echo:      "@x | .a\u241b[31m )",
			caretLine: "  " + strings.Repeat(" ", 14) + "~",
		},
		{
			name:      "delete",
			input:     "@x | .a\x7f )",
			span:      ast.Span{Start: 9, Stop: 9},
			line:      1,
			echo:      "@x | .a\u2421 )",
			caretLine: "  " + strings.Repeat(" ", 9) + "~",
		},
		{
			// A carriage return that ends a line, as in CRLF input, is
			// written as is.
			name:      "carriage return ending a line",
			input:     "@q\t.a )\r\n| .b",
			span:      ast.Span{Start: 6, Stop: 6},
			line:      1,
			echo:      "@q  .a )\r",
			caretLine: "  " + strings.Repeat(" ", 7) + "~",
		},
		{
			name:      "tab on a later line",
			input:     "@q | .a |\n\t.b, )",
			span:      ast.Span{Start: 15, Stop: 15},
			line:      2,
			echo:      "    .b, )",
			caretLine: "  " + strings.Repeat(" ", 8) + "~",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := tt.span
			pe := &ast.ParseError{
				Input: tt.input,
				Issues: []ast.ParseIssue{
					{Line: tt.line, Span: &span, Token: "x", Msg: "unexpected 'x'"},
				},
			}

			buf := &bytes.Buffer{}
			commonw.RenderParseError(buf, newMonoPrinting(), pe)

			lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
			require.Len(t, lines, 4, "expected summary, blank, input and caret lines")
			require.Equal(t, "  "+tt.echo, lines[2])
			require.Equal(t, tt.caretLine, lines[3])
		})
	}
}

// TestRenderParseError_TabsColorized verifies that colorized output for a
// query with tabs is the same as for the query with the spaces they expand
// to: each token keeps its color after a tab.
func TestRenderParseError_TabsColorized(t *testing.T) {
	t.Parallel()

	render := func(input string, span ast.Span) string {
		pe := &ast.ParseError{
			Input:  input,
			Issues: []ast.ParseIssue{{Line: 1, Span: &span, Token: ")", Msg: "unexpected ')'"}},
		}
		buf := &bytes.Buffer{}
		commonw.RenderParseError(buf, newColorPrinting(), pe)
		return buf.String()
	}

	got := render("@q\t|\t.a:\t\"b\tc\"\t,\t)", ast.Span{Start: 17, Stop: 17})
	want := render("@q  |   .a: \"b  c\"  ,   )", ast.Span{Start: 24, Stop: 24})
	require.Contains(t, want, "\x1b[", "expected colorized output")
	require.Equal(t, want, got)
}

// TestRenderParseError_MarkSpanColorized verifies that in colorized output, a
// span that starts with a combining mark is highlighted from the character
// the mark is drawn on, as the caret marks it.
func TestRenderParseError_MarkSpanColorized(t *testing.T) {
	t.Parallel()

	pe := &ast.ParseError{
		Input:  "@q | .\r\u0301\b",
		Issues: []ast.ParseIssue{{Line: 1, Span: &ast.Span{Start: 7, Stop: 8}, Token: "x", Msg: "unexpected 'x'"}},
	}

	pr := newColorPrinting()
	buf := &bytes.Buffer{}
	commonw.RenderParseError(buf, pr, pe)
	hilite := sgrCode(pr.ErrorHilite.Sprint("x"))
	require.NotEmpty(t, hilite)
	require.Contains(t, buf.String(), hilite+"\u240d\u0301\u2408")
}

// TestRenderParseError_ControlChars verifies that each control character in
// the input line, other than a tab and a line break, is shown as a symbol one
// column wide, so that the caret lines up after it: a C0 control or DEL as
// its symbol from the Control Pictures block, and a C1 control, or a line or
// paragraph separator, as U+2426.
func TestRenderParseError_ControlChars(t *testing.T) {
	t.Parallel()

	var controls []rune
	for r := rune(0); r < 0x20; r++ {
		if r != '\t' && r != '\n' {
			controls = append(controls, r)
		}
	}
	controls = append(controls, 0x7f)
	for r := rune(0x80); r < 0xa0; r++ {
		controls = append(controls, r)
	}
	controls = append(controls, '\u2028', '\u2029')

	for _, r := range controls {
		want := rune(0x2426)
		switch {
		case r < 0x20:
			want = 0x2400 + r
		case r == 0x7f:
			want = 0x2421
		}

		t.Run(fmt.Sprintf("%U", r), func(t *testing.T) {
			t.Parallel()

			pe := &ast.ParseError{
				Input: "@x | .a" + string(r) + " )",
				Issues: []ast.ParseIssue{
					{Line: 1, Span: &ast.Span{Start: 9, Stop: 9}, Token: ")", Msg: "unexpected ')'"},
				},
			}

			buf := &bytes.Buffer{}
			commonw.RenderParseError(buf, newMonoPrinting(), pe)

			lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
			require.Len(t, lines, 4, "expected summary, blank, input and caret lines")
			require.Equal(t, "  @x | .a"+string(want)+" )", lines[2])
			require.Equal(t, "  "+strings.Repeat(" ", 9)+"~", lines[3])
		})
	}
}

// TestRenderParseError_ZeroWidthSpan verifies the caret for a span that
// starts with a character of zero display width. A span that starts with a
// combining mark on its own is marked from the character the mark is drawn
// on. Any other zero-width character, such as a zero-width space, is marked
// with one '~' at its own position, not under a character that isn't part of
// the issue.
func TestRenderParseError_ZeroWidthSpan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     string
		span      ast.Span
		echo      string // the input line, less the indent
		caretLine string
	}{
		{
			name:      "combining mark",
			input:     "@q | .a\u0301",
			span:      ast.Span{Start: 7, Stop: 7},
			echo:      "@q | .a\u0301",
			caretLine: "  " + strings.Repeat(" ", 6) + "~",
		},
		{
			name:      "zero-width space",
			input:     "@q | .first_name\u200b",
			span:      ast.Span{Start: 16, Stop: 16},
			echo:      "@q | .first_name\u200b",
			caretLine: "  " + strings.Repeat(" ", 16) + "~",
		},
		{
			// The CR is shown as a visible character, which the mark is
			// drawn on, so the caret steps back onto it.
			name:      "combining mark after CR",
			input:     "@q | 日\r\u0301",
			span:      ast.Span{Start: 7, Stop: 7},
			echo:      "@q | 日\u240d\u0301",
			caretLine: "  " + strings.Repeat(" ", 7) + "~",
		},
		{
			// A wider span that starts with a combining mark is marked from
			// the character the mark is drawn on, here the CR's symbol,
			// which the lexer saw as a control character that no mark joins.
			name:      "span starting with a mark on a control character",
			input:     "@q | .\r\u0301\b",
			span:      ast.Span{Start: 7, Stop: 8},
			echo:      "@q | .\u240d\u0301\u2408",
			caretLine: "  " + strings.Repeat(" ", 6) + "~~",
		},
		{
			// An enclosing mark is drawn on the character before it too.
			name:      "enclosing mark after CR",
			input:     "@q | 日\r\u20dd",
			span:      ast.Span{Start: 7, Stop: 7},
			echo:      "@q | 日\u240d\u20dd",
			caretLine: "  " + strings.Repeat(" ", 7) + "~",
		},
		{
			// A span that starts at the second of two marks is marked from
			// the character both are drawn on.
			name:      "second of two marks",
			input:     "@q | .a\u0301\u0308",
			span:      ast.Span{Start: 8, Stop: 8},
			echo:      "@q | .a\u0301\u0308",
			caretLine: "  " + strings.Repeat(" ", 6) + "~",
		},
		{
			// The tab expands to one space, at column 7, and the terminal
			// draws the mark on that space, so the caret steps back onto it.
			name:      "combining mark after tab",
			input:     "@q | .a\t\u0301",
			span:      ast.Span{Start: 8, Stop: 8},
			echo:      "@q | .a \u0301",
			caretLine: "  " + strings.Repeat(" ", 7) + "~",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := tt.span
			pe := &ast.ParseError{
				Input:  tt.input,
				Issues: []ast.ParseIssue{{Line: 1, Span: &span, Token: "x", Msg: "unexpected 'x'"}},
			}

			buf := &bytes.Buffer{}
			commonw.RenderParseError(buf, newMonoPrinting(), pe)

			lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
			require.Len(t, lines, 4, "expected summary, blank, input and caret lines")
			require.Equal(t, "  "+tt.echo, lines[2])
			require.Equal(t, tt.caretLine, lines[3])
		})
	}
}

// TestRenderParseError_VariationSelectors verifies the caret around a
// character followed by a variation selector. An emoji presentation sequence,
// such as U+2764 U+FE0F (❤️), is two columns wide, though its base character
// alone is one. With the text variation selector U+FE0E, or with neither, the
// character is one column wide. go-runewidth v0.0.32 changed the emoji
// presentation sequence from one column to two, and these cases pin that
// width wherever the caret code measures text: the indent before the span,
// the span itself, the tab stops, and a span that starts with a mark. See
// #1956.
func TestRenderParseError_VariationSelectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     string
		span      ast.Span
		echo      string // the input line, less the indent
		caretLine string
	}{
		{
			// 10 one-column runes and the two-column emoji.
			name:      "emoji presentation before the span",
			input:     "@q | .\"❤️\", )",
			span:      ast.Span{Start: 12, Stop: 12},
			echo:      "@q | .\"❤️\", )",
			caretLine: "  " + strings.Repeat(" ", 12) + "~",
		},
		{
			name:      "no selector before the span",
			input:     "@q | .\"❤\", )",
			span:      ast.Span{Start: 11, Stop: 11},
			echo:      "@q | .\"❤\", )",
			caretLine: "  " + strings.Repeat(" ", 11) + "~",
		},
		{
			// The selector is a rune of its own, but takes no column.
			name:      "text presentation before the span",
			input:     "@q | .\"❤︎\", )",
			span:      ast.Span{Start: 12, Stop: 12},
			echo:      "@q | .\"❤︎\", )",
			caretLine: "  " + strings.Repeat(" ", 11) + "~",
		},
		{
			// The lexer rejects the heart and then the selector, and the
			// parser reports the two as one issue whose span covers both.
			name:      "emoji presentation is the span",
			input:     "@q | .❤️",
			span:      ast.Span{Start: 6, Stop: 7},
			echo:      "@q | .❤️",
			caretLine: "  " + strings.Repeat(" ", 6) + "~~",
		},
		{
			name:      "emoji presentation inside the span",
			input:     "@q | .\"a❤️b\"",
			span:      ast.Span{Start: 6, Stop: 11},
			echo:      "@q | .\"a❤️b\"",
			caretLine: "  " + strings.Repeat(" ", 6) + strings.Repeat("~", 6),
		},
		{
			name:      "no selector is the span",
			input:     "@q | .❤",
			span:      ast.Span{Start: 6, Stop: 6},
			echo:      "@q | .❤",
			caretLine: "  " + strings.Repeat(" ", 6) + "~",
		},
		{
			name:      "text presentation is the span",
			input:     "@q | .❤︎",
			span:      ast.Span{Start: 6, Stop: 7},
			echo:      "@q | .❤︎",
			caretLine: "  " + strings.Repeat(" ", 6) + "~",
		},
		{
			// U+FE0F is a nonspacing mark, so a span that starts with it is
			// marked from the character it's drawn with, across both columns.
			name:      "span starting at the emoji selector",
			input:     "@q | .❤️",
			span:      ast.Span{Start: 7, Stop: 7},
			echo:      "@q | .❤️",
			caretLine: "  " + strings.Repeat(" ", 6) + "~~",
		},
		{
			// The text before the tab is 12 columns, so the tab advances to
			// column 16. Were the emoji one column, the tab would advance
			// to column 12, and the caret would move with it.
			name:      "tab after emoji presentation",
			input:     "@xyz | .\"❤️\"\t, )",
			span:      ast.Span{Start: 15, Stop: 15},
			echo:      "@xyz | .\"❤️\"    , )",
			caretLine: "  " + strings.Repeat(" ", 18) + "~",
		},
		{
			// The text before the tab is 10 runes but 9 columns, so the tab
			// advances to column 12 by three spaces.
			name:      "tab after text presentation",
			input:     "@x | .\"❤︎\"\t, )",
			span:      ast.Span{Start: 13, Stop: 13},
			echo:      "@x | .\"❤︎\"   , )",
			caretLine: "  " + strings.Repeat(" ", 14) + "~",
		},
		{
			// The span is the acute accent alone. It and the selector are
			// both marks drawn with the heart, so the caret steps back to
			// the heart and covers the two columns of the whole character.
			name:      "combining mark after emoji presentation",
			input:     "@q | .\"❤️́\"",
			span:      ast.Span{Start: 9, Stop: 9},
			echo:      "@q | .\"❤️́\"",
			caretLine: "  " + strings.Repeat(" ", 7) + "~~",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := tt.span
			pe := &ast.ParseError{
				Input:  tt.input,
				Issues: []ast.ParseIssue{{Line: 1, Span: &span, Token: "x", Msg: "unexpected 'x'"}},
			}

			buf := &bytes.Buffer{}
			commonw.RenderParseError(buf, newMonoPrinting(), pe)

			lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
			require.Len(t, lines, 4, "expected summary, blank, input and caret lines")
			require.Equal(t, "  "+tt.echo, lines[2])
			require.Equal(t, tt.caretLine, lines[3])
		})
	}
}

// TestRenderParseError_EOFCaret_LineLengths verifies the end-of-input caret
// across many line lengths. The EOF span's exclusive stop sits one rune past
// the end of the line, so slicing the line with it reads out of bounds. That
// read panicked only when the line's rune slice had no spare capacity (for
// example at 32 runes), which a single fixed-length input does not reliably
// exercise.
func TestRenderParseError_EOFCaret_LineLengths(t *testing.T) {
	for n := 1; n <= 300; n++ {
		input := "@q | ." + strings.Repeat("a", n) + " |"
		lineLen := utf8.RuneCountInString(input)
		pe := &ast.ParseError{
			Input: input,
			Issues: []ast.ParseIssue{
				{
					Line:  1,
					Col:   lineLen,
					Span:  &ast.Span{Start: lineLen, Stop: lineLen - 1},
					Token: "<EOF>",
					Msg:   "unexpected end of input",
				},
			},
		}

		buf := &bytes.Buffer{}
		require.NotPanics(t, func() {
			commonw.RenderParseError(buf, newMonoPrinting(), pe)
		}, "line of %d runes", lineLen)
		require.Equal(t, strings.Repeat(" ", 2+lineLen)+"~", caretLine(buf.String()),
			"line of %d runes", lineLen)
	}
}
