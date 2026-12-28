package jsonw

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// errorWriter implements output.ErrorWriter.
type errorWriter struct {
	log *slog.Logger
	out io.Writer
	pr  *output.Printing
}

// NewErrorWriter returns an output.ErrorWriter that outputs in JSON.
func NewErrorWriter(log *slog.Logger, out io.Writer, pr *output.Printing) output.ErrorWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &errorWriter{log: log, out: out, pr: pr}
}

// ErrorDetail is the JSON document written to stderr for a reported error.
type ErrorDetail struct { //nolint:govet // declaration order is the JSON output order
	// Error describes the failure in human-readable terms.
	Error string `json:"error"`
	// BaseError contains the original error message in verbose output.
	BaseError string `json:"base_error,omitempty"`
	// Tree shows the types of the errors in the chain in verbose output.
	Tree string `json:"tree,omitempty"`
	// Stack lists available stack traces in verbose output.
	Stack []*ErrorStack `json:"stack,omitempty"`
	// ParseError locates syntax errors within the original SLQ input.
	ParseError *ParseError `json:"parse_error,omitempty"`
}

// ParseIssue identifies a single problem in an SLQ expression.
type ParseIssue struct { //nolint:govet // declaration order is the JSON output order
	// Line is the one-based line number in the input.
	Line int `json:"line"`
	// Col is the one-based column on that line.
	Col int `json:"col"`
	// StartChar is the zero-based offset of the first affected Unicode code point in the input, when known.
	StartChar *int `json:"start_char,omitempty"`
	// StopChar is the inclusive zero-based offset of the last affected Unicode code point, when known.
	StopChar *int `json:"stop_char,omitempty"`
	// Token is the text at the error, or <EOF> for the end of input.
	Token string `json:"token,omitempty"`
	// Msg explains the syntax error at this position.
	Msg string `json:"msg"`
	// Suggestion describes a possible correction.
	Suggestion string `json:"suggestion,omitempty"`
}

// ParseError groups the parser's diagnostics for one input.
type ParseError struct {
	// Input is the SLQ expression supplied to the parser.
	Input string `json:"input"`
	// Issues lists the syntax errors detected in the expression.
	Issues []ParseIssue `json:"issues"`
}

// StackError describes the error that captured a stack trace.
type StackError struct {
	// Message is the error message at the point the trace was captured.
	Message string `json:"msg"`
	// Tree describes the types of the errors wrapped at this point.
	Tree string `json:"tree,omitempty"`
}

// ErrorStack associates a stack trace with the error that captured it.
type ErrorStack struct {
	// Error describes the error associated with this trace.
	Error *StackError `json:"error,omitempty"`
	// Trace lists the function calls and source locations in the stack.
	Trace string `json:"trace,omitempty"`
}

// Error implements output.ErrorWriter.
func (w *errorWriter) Error(systemErr, humanErr error) {
	// String values in error output (the messages) take the error style.
	pr := w.pr.Clone()
	pr.String = pr.Error

	var pe *ast.ParseError
	hasParseErr := errors.As(systemErr, &pe)

	if !w.pr.Verbose {
		ed := ErrorDetail{Error: pr.ErrText(humanErr)}
		if hasParseErr && len(pe.Issues) > 0 {
			ed.ParseError = toParseErrorJSON(pe)
		}
		_ = writeJSON(w.out, pr, ed)
		return
	}

	ed := ErrorDetail{
		Error:     pr.ErrText(humanErr),
		BaseError: pr.ErrText(systemErr),
		Tree:      errz.SprintTreeTypes(systemErr),
	}
	if hasParseErr && len(pe.Issues) > 0 {
		ed.ParseError = toParseErrorJSON(pe)
	}

	stacks := errz.Stacks(systemErr)
	if len(stacks) > 0 {
		for _, sysStack := range stacks {
			if sysStack == nil {
				continue
			}

			st := &ErrorStack{
				Trace: strings.ReplaceAll(fmt.Sprintf("%+v", sysStack.Frames), "\n\t", "\n  "),
				Error: &StackError{
					Message: pr.ErrText(sysStack.Error),
					Tree:    errz.SprintTreeTypes(sysStack.Error),
				},
			}

			ed.Stack = append(ed.Stack, st)
		}
	}

	_ = writeJSON(w.out, pr, ed)
}

// toParseErrorJSON converts a *ast.ParseError to the JSON wire form.
func toParseErrorJSON(pe *ast.ParseError) *ParseError {
	out := &ParseError{
		Input:  pe.Input,
		Issues: make([]ParseIssue, len(pe.Issues)),
	}
	for i, iss := range pe.Issues {
		ij := ParseIssue{
			Line: iss.Line,
			// DisplayCol yields the 1-based column. iss.Col is stored 0-based
			// (to index runes and align with Span); the wire form emits the
			// 1-based value so JSON consumers see the same column as the text
			// output, with no per-axis 0-vs-1 mismatch.
			Col:        iss.DisplayCol(),
			Token:      iss.Token,
			Msg:        iss.Msg,
			Suggestion: iss.Suggestion,
		}
		// Emit char offsets only for a real span. An empty span (e.g. the
		// <EOF> token, Stop < Start) has no extent, so omit the offsets and
		// let consumers fall back to line/col, matching the nil-span case.
		if iss.Span != nil && !iss.Span.Empty() {
			start, stop := iss.Span.Start, iss.Span.Stop
			ij.StartChar, ij.StopChar = &start, &stop
		}
		out.Issues[i] = ij
	}
	return out
}
