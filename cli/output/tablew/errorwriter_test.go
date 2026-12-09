package tablew_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

func TestErrorWriter_ParseError(t *testing.T) {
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
	wrapped := errz.Err(pe)

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	w := tablew.NewErrorWriter(buf, pr, false, true)
	w.Error(wrapped, wrapped)

	got := buf.String()
	require.Contains(t, got, "syntax error at line 1, col 10")
	require.Contains(t, got, ".actor | this_is_invalid(.first_name)")
	require.Contains(t, got, "~~~~~~~~~~~~~~~")
}

func TestErrorWriter_ParseError_EmptyIssuesFallsBack(t *testing.T) {
	// A *ast.ParseError with no Issues must not yield empty output:
	// RenderParseError is a no-op for empty Issues, so the writer must fall
	// back to the generic "sq: <err>" print.
	pe := &ast.ParseError{Input: ".actor", Issues: nil}
	wrapped := errz.Err(pe)

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	w := tablew.NewErrorWriter(buf, pr, false, true)
	w.Error(wrapped, wrapped)

	got := buf.String()
	require.NotEmpty(t, got, "empty-Issues ParseError must still produce output")
	require.Contains(t, got, "sq:", "must fall back to the generic error print")
}

func TestErrorWriter_NonParseError(t *testing.T) {
	// Generic errors should still print as before.
	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	w := tablew.NewErrorWriter(buf, pr, false, true)
	err := errors.New("something broke")
	w.Error(err, err)
	require.Contains(t, buf.String(), "sq: something broke")
}

func TestErrorWriter_ParseError_StacktraceHonored(t *testing.T) {
	pe := &ast.ParseError{
		Input: ".actor | bad",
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
	wrapped := errz.Err(pe)

	// With stacktrace=false: no stack frames.
	bufOff := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	wOff := tablew.NewErrorWriter(bufOff, pr, false, true)
	wOff.Error(wrapped, wrapped)
	require.Contains(t, bufOff.String(), "syntax error")
	require.NotContains(t, bufOff.String(), "goroutine")

	// With stacktrace=true: parse error rendering PLUS stack frames.
	bufOn := &bytes.Buffer{}
	wOn := tablew.NewErrorWriter(bufOn, pr, true, true)
	wOn.Error(wrapped, wrapped)
	require.Contains(t, bufOn.String(), "syntax error",
		"parse error message should appear above the stack")
	require.NotEqual(t, bufOff.String(), bufOn.String(),
		"stacktrace=true should produce different output than stacktrace=false")
}

// TestErrorWriter_ParseError_StacktraceControlChars verifies that with
// stacktrace on, the parse error's message above the stack frames shows a
// control character as a symbol, as the summary does, in verbose and
// non-verbose output: written as is, a carriage return would send the cursor
// back to the start of the line, and a line feed would split the message.
func TestErrorWriter_ParseError_StacktraceControlChars(t *testing.T) {
	for _, verbose := range []bool{true, false} {
		t.Run(fmt.Sprintf("verbose=%v", verbose), func(t *testing.T) {
			pe := &ast.ParseError{
				Input: "@x | .abcd: \"a\rb\nc\"",
				Issues: []ast.ParseIssue{
					{
						Line:  1,
						Col:   12,
						Span:  &ast.Span{Start: 12, Stop: 18},
						Token: "\"a\rb\nc\"",
						Msg:   "unexpected whitespace before '\"a\rb\nc\"'",
					},
				},
			}
			wrapped := errz.Err(pe)

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			w := tablew.NewErrorWriter(buf, pr, true, verbose)
			w.Error(wrapped, wrapped)

			got := buf.String()
			require.Contains(t, got, "*errz.errz: *ast.ParseError", "expected the stack section")
			require.NotContains(t, got, "\r")
			require.NotContains(t, got, "a\rb\nc")
			require.Equal(t, 2, strings.Count(got, "'\"a\u240db\u240ac\"'"),
				"expected the summary and the message above the stack to show symbols")
		})
	}
}

// TestErrorWriter_ParseError_FirstIssueOnly verifies that of several parse
// issues, only the first is written, in verbose and non-verbose output, and
// that with stacktrace on, the message above the stack still lists every
// issue.
func TestErrorWriter_ParseError_FirstIssueOnly(t *testing.T) {
	for _, stacktrace := range []bool{false, true} {
		for _, verbose := range []bool{true, false} {
			t.Run(fmt.Sprintf("stacktrace=%v/verbose=%v", stacktrace, verbose), func(t *testing.T) {
				pe := &ast.ParseError{
					Input: "@x | .a ^ )",
					Issues: []ast.ParseIssue{
						{Line: 1, Col: 8, Span: &ast.Span{Start: 8, Stop: 8}, Token: "^", Msg: "unexpected '^'"},
						{Line: 1, Col: 10, Span: &ast.Span{Start: 10, Stop: 10}, Token: ")", Msg: "unexpected ')'"},
					},
				}
				wrapped := errz.Err(pe)

				buf := &bytes.Buffer{}
				pr := output.NewPrinting()
				pr.EnableColor(false)
				w := tablew.NewErrorWriter(buf, pr, stacktrace, verbose)
				w.Error(wrapped, wrapped)

				got := buf.String()
				stackHeader := errz.SprintTreeTypes(wrapped) + "\n"
				main, stack, found := strings.Cut(got, stackHeader)
				require.Equal(t, stacktrace, found)
				require.Contains(t, main, "sq: syntax error at line 1, col 9: unexpected '^'")
				require.NotContains(t, main, "unexpected ')'")
				require.Equal(t, 1, strings.Count(main, "sq: "))
				if stacktrace {
					require.True(t, strings.HasPrefix(stack, "syntax error at line 1, col 9: unexpected '^'; "+
						"syntax error at line 1, col 11: unexpected ')'\n"),
						"the message above the stack should list every issue")
				}
			})
		}
	}
}

func TestErrorWriter_ParseError_NonVerbose(t *testing.T) {
	// With verbose=false, only the one-line summary is shown: no input line,
	// caret, or "did you mean" suggestion.
	pe := &ast.ParseError{
		Input: ".actor | mx(.first_name)",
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
	wrapped := errz.Err(pe)

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	w := tablew.NewErrorWriter(buf, pr, false, false)
	w.Error(wrapped, wrapped)

	got := buf.String()
	require.Contains(t, got, "sq: syntax error at line 1, col 10: unexpected 'mx'")
	require.NotContains(t, got, "did you mean", "suggestion must be omitted when not verbose")
	require.NotContains(t, got, "~", "caret line must be omitted when not verbose")
	require.NotContains(t, got, ".actor | mx", "input line must be omitted when not verbose")
}
