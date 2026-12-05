package ast

import (
	"slices"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

// checkStatement reports problems in a parse tree that the grammar accepts,
// but that sq rejects as syntax errors. The issues are ordered by position.
//
//   - A statement with more than one query, such as `@a.x; @b.y`. The
//     grammar admits several queries, but sq runs only one, and would
//     otherwise silently drop the rest. See #1497.
//   - Whitespace between the parts of a compound selector, such as `.a .b`.
//     The lexer discards whitespace, so the grammar reads `.a .b` as `.a.b`.
func checkStatement(stmt slq.IStatementContext) []ParseIssue {
	var issues []ParseIssue

	if queries := stmt.AllQuery(); len(queries) > 1 {
		issues = append(issues, newTokenIssue(queries[1].GetStart(),
			"multiple statements are not supported"))
	}

	walkParseTree(stmt, func(tree antlr.Tree) {
		sel, ok := tree.(*slq.SelectorContext)
		if !ok {
			return
		}

		names := sel.AllNAME()
		for i := 1; i < len(names); i++ {
			prev, tok := names[i-1].GetSymbol(), names[i].GetSymbol()
			if tok.GetStart() != prev.GetStop()+1 {
				issues = append(issues, newTokenIssue(tok,
					"unexpected whitespace before '"+tok.GetText()+"'"))
			}
		}
	})

	slices.SortStableFunc(issues, func(a, b ParseIssue) int {
		return a.Span.Start - b.Span.Start
	})
	return issues
}

// newTokenIssue returns a parser-stage ParseIssue with message msg, whose
// position and span are those of tok.
func newTokenIssue(tok antlr.Token, msg string) ParseIssue {
	return ParseIssue{
		stage: "parser",
		Line:  tok.GetLine(),
		Col:   tok.GetColumn(),
		Token: tok.GetText(),
		Span:  &Span{Start: tok.GetStart(), Stop: tok.GetStop()},
		Msg:   msg,
	}
}

// walkParseTree calls fn for tree and each of its descendants, depth-first,
// in input order.
func walkParseTree(tree antlr.Tree, fn func(antlr.Tree)) {
	fn(tree)
	for _, child := range tree.GetChildren() {
		walkParseTree(child, fn)
	}
}
