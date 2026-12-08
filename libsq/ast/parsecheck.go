package ast

import (
	"slices"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

// checkStatement reports problems in a parse tree that the grammar accepts,
// but that sq rejects as syntax errors.
//
//   - A unary operator other than `-` and `+`, such as `!` or `~`, which sq
//     can't render.
//
//   - A `*` argument to a portable function, such as `sum(*)`, which would
//     render invalid SQL. A proprietary function, such as `_count(*)`, may
//     take `*`, and `count(*)` is a countFunc, not a func.
//
//   - A statement with more than one query, such as `@a.x; @b.y`. The
//     grammar admits several queries, but sq runs only one, and would
//     otherwise silently drop the rest. See #1497.
//
//   - Whitespace between the parts of a compound selector, such as `.a .b`,
//     between a handle and its table, such as `@q .a`, between an
//     order_by term and its direction suffix, such as `.a -`, or around an
//     alias's colon, such as `.a : b` or `.a: b`. The lexer
//     discards whitespace, so the grammar reads `.a .b` as `.a.b`, `@q .a`
//     as `@q.a`, and `.a -` as `.a-`. Only a gap that holds nothing but
//     whitespace and comments is reported: after a syntax error, the gap
//     between two tokens of a rule that ANTLR recovered can hold anything.
func checkStatement(stmt slq.IStatementContext, input string) []ParseIssue {
	var issues []ParseIssue
	runes := []rune(input)

	if queries := stmt.AllQuery(); len(queries) > 1 {
		if tok := queries[1].GetStart(); tok != nil && tok.GetStart() >= 0 {
			issues = append(issues, newTokenIssue(tok, "multiple statements are not supported"))
		}
	}

	// checkAdjacent reports whitespace between tokens p and t, which must be
	// written together, such as the parts of `.actor.first_name`.
	checkAdjacent := func(p, t antlr.Token) {
		if p == nil || t == nil {
			return
		}
		if p.GetStart() < 0 || t.GetStart() < 0 {
			// A token that ANTLR conjured up while recovering from a
			// syntax error, which has no position in the input.
			return
		}
		if t.GetStart() != p.GetStop()+1 && isBlankGap(runes, p.GetStop()+1, t.GetStart()) {
			issues = append(issues, newTokenIssue(t,
				"unexpected whitespace before '"+t.GetText()+"'"))
		}
	}

	walkParseTree(stmt, func(tree antlr.Tree) {
		switch ctx := tree.(type) {
		case *slq.SelectorContext:
			names := ctx.AllNAME()
			for i := 1; i < len(names); i++ {
				checkAdjacent(symbol(names[i-1]), symbol(names[i]))
			}
		case *slq.HandleTableContext:
			checkAdjacent(symbol(ctx.HANDLE()), symbol(ctx.NAME()))
		case *slq.JoinTableContext:
			checkAdjacent(symbol(ctx.HANDLE()), symbol(ctx.NAME()))
		case *slq.OrderByTermContext:
			// The direction suffix, as in `.actor_id-`, follows the selector.
			if sel := ctx.Selector(); sel != nil && ctx.GetChildCount() == 2 {
				if suffix, ok := ctx.GetChild(1).(antlr.TerminalNode); ok {
					checkAdjacent(sel.GetStop(), suffix.GetSymbol())
				}
			}
		case *slq.AliasContext:
			subject, colon, name := aliasTokens(ctx)
			checkAdjacent(subject, colon)
			if name != colon {
				checkAdjacent(colon, name)
			}
		case *slq.FuncContext:
			issues = append(issues, checkFuncStarArg(ctx)...)
		case *slq.UnaryOperatorContext:
			// libsq/ast supports only unary minus and plus.
			if op := ctx.GetStart(); op != nil && op.GetStart() >= 0 {
				if text := op.GetText(); text != "-" && text != "+" {
					issues = append(issues, newTokenIssue(op, "unsupported operator '"+text+"'"))
				}
			}
		}
	})

	return issues
}

// aliasTokens returns the last token of what the alias ctx names, such as
// the selector of `.a:b`, and the alias's colon and name tokens. For an
// ALIAS_RESERVED alias, such as `:count`, the colon and the name are one
// token, which is returned as both. A token is nil if it can't be found.
func aliasTokens(ctx *slq.AliasContext) (subject, colon, name antlr.Token) {
	if t := ctx.ALIAS_RESERVED(); t != nil {
		colon, name = t.GetSymbol(), t.GetSymbol()
	} else {
		colon, name = ctx.GetStart(), ctx.GetStop()
	}

	parent, ok := ctx.GetParent().(antlr.ParserRuleContext)
	if !ok {
		return nil, colon, name
	}
	children := parent.GetChildren()
	for i := 1; i < len(children); i++ {
		if children[i] != ctx {
			continue
		}
		switch prev := children[i-1].(type) {
		case antlr.TerminalNode:
			subject = prev.GetSymbol()
		case antlr.ParserRuleContext:
			subject = prev.GetStop()
		}
		break
	}
	return subject, colon, name
}

// checkFuncStarArg reports a '*' argument to the portable function ctx, such
// as sum(*). A proprietary function, such as _count(*), may take '*'.
func checkFuncStarArg(ctx *slq.FuncContext) []ParseIssue {
	if ctx.FuncName().PROPRIETARY_FUNC_NAME() != nil {
		return nil
	}

	var issues []ParseIssue
	for _, child := range ctx.GetChildren() {
		if term, ok := child.(antlr.TerminalNode); ok && term.GetText() == "*" {
			if tok := symbol(term); tok != nil && tok.GetStart() >= 0 {
				issues = append(issues, newTokenIssue(tok, "unexpected '*'"))
			}
		}
	}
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

// orderIssues sorts issues by position in the input, and keeps only the
// first of several issues at the same position. The sort is stable, so of
// issues at the same position, the one that appears first in issues is kept:
// callers list lexer issues, then parser issues, then those of the post-parse
// checks.
func orderIssues(issues []ParseIssue) []ParseIssue {
	slices.SortStableFunc(issues, func(a, b ParseIssue) int {
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return a.Col - b.Col
	})

	return slices.CompactFunc(issues, func(a, b ParseIssue) bool {
		return a.Line == b.Line && a.Col == b.Col
	})
}

// isBlankGap reports whether runes[from:to] holds only whitespace, as the
// lexer's WS rule defines it, and `#` comments.
func isBlankGap(runes []rune, from, to int) bool {
	if from < 0 || to > len(runes) || from > to {
		return false
	}
	return skipBlank(runes, from, to) == to
}

// skipBlank returns the offset of the first rune in runes[from:to] that is
// neither whitespace, as the lexer's WS rule defines it, nor in a `#`
// comment; or to, if there's no such rune.
func skipBlank(runes []rune, from, to int) int {
	i := from
	for i < to {
		switch runes[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '#':
			// A comment runs to the end of the line. As in the lexer's
			// LINECOMMENT rule, only '\n' ends the line.
			for i < to && runes[i] != '\n' {
				i++
			}
		default:
			return i
		}
	}
	return to
}

// placeEOFIssues moves each "unexpected end of input" issue among issues
// that follows a trailing comment, as in "@q.a | # note", to just after the
// last token the parser saw, or after the last text the lexer rejected,
// lastRejected, if that's later; lastRejected is -1 if the lexer rejected
// nothing. Otherwise the issue is placed after the comment, which the parser
// never sees. tokens is the lexer's output for input, comments included.
func placeEOFIssues(issues []ParseIssue, tokens []antlr.Token, input string, lastRejected int) {
	var last, lastAny antlr.Token
	for _, tok := range tokens {
		if tok.GetTokenType() == antlr.TokenEOF {
			break
		}
		lastAny = tok
		if tok.GetChannel() == antlr.TokenDefaultChannel {
			last = tok
		}
	}
	if lastAny == nil || lastAny.GetTokenType() != slq.SLQLexerLINECOMMENT {
		return
	}

	lastSeen := lastRejected
	if last != nil {
		lastSeen = max(last.GetStop(), lastRejected)
	}
	if lastSeen < 0 {
		return
	}

	runes := []rune(input)
	off := lastSeen + 1
	if off < 1 || off > len(runes) {
		return
	}

	// Col is 0-based within the line, as ANTLR reports it.
	line, col := lineColForOffset(runes, off)

	for i := range issues {
		if issues[i].Token != "<EOF>" {
			continue
		}
		issues[i].Line, issues[i].Col = line, col
		// An empty span marks a position: see Span.Empty.
		issues[i].Span = &Span{Start: off, Stop: off - 1}
	}
}

// IsBlank reports whether input, an SLQ query, holds nothing but whitespace
// and comments, as in "# a note": such a query is empty.
func IsBlank(input string) bool {
	runes := []rune(input)
	return isBlankGap(runes, 0, len(runes))
}

// symbol returns the token of node, or nil if node is nil.
func symbol(node antlr.TerminalNode) antlr.Token {
	if node == nil {
		return nil
	}
	return node.GetSymbol()
}

// checkCatalogSchema reports the SLQ in stmt, the parse tree of input, that
// is valid in a query but has no place in a --src.schema value, which
// ParseCatalogSchema parses as SLQ: a ';', as in "sales;", an alias, as in
// "sales:x", and a ',' that starts another element, as in "sales, .x".
// Otherwise the value would silently be read as "sales". Comments are
// reported by checkComments.
func checkCatalogSchema(stmt slq.IStatementContext, input string) []ParseIssue {
	var issues []ParseIssue
	var runes []rune // Only needed for an alias.
	walkParseTree(stmt, func(tree antlr.Tree) {
		switch node := tree.(type) {
		case antlr.TerminalNode:
			tok := node.GetSymbol()
			if tok.GetStart() < 0 {
				return // A token that ANTLR conjured during error recovery.
			}
			if text := tok.GetText(); text == ";" || text == "," {
				issues = append(issues, newTokenIssue(tok, "unexpected '"+text+"'"))
			}
		case *slq.AliasContext:
			start, stop := node.GetStart(), node.GetStop()
			if start == nil || stop == nil || start.GetStart() < 0 || stop.GetStop() < start.GetStart() {
				return
			}
			if runes == nil {
				runes = []rune(input)
			}
			if stop.GetStop() >= len(runes) {
				return
			}
			iss := newTokenIssue(start, "")
			iss.Token = string(runes[start.GetStart() : stop.GetStop()+1])
			iss.Span.Stop = stop.GetStop()
			iss.Msg = "unexpected '" + iss.Token + "'"
			issues = append(issues, iss)
		}
	})
	return issues
}

// checkComments reports a `#` comment among tokens, the lexer's output for
// input, that doesn't start a line or follow whitespace, as in `.v#2024`: it
// is more likely a mistake than a comment, and reading it as one would
// silently drop the rest of the line. If noComments is true, it reports every
// comment.
func checkComments(tokens []antlr.Token, input string, noComments bool) []ParseIssue {
	var issues []ParseIssue
	var runes []rune
	for _, tok := range tokens {
		if tok.GetTokenType() != slq.SLQLexerLINECOMMENT || tok.GetStart() < 0 {
			continue
		}

		start := tok.GetStart()
		if !noComments {
			if runes == nil {
				runes = []rune(input)
			}
			if start == 0 || isBlankGap(runes, start-1, start) {
				continue
			}
		}

		// Report just the '#', not the rest of the line.
		issues = append(issues, ParseIssue{
			stage: "lexer",
			Line:  tok.GetLine(),
			Col:   tok.GetColumn(),
			Token: "#",
			Span:  &Span{Start: start, Stop: start},
			Msg:   "unexpected '#'",
		})
	}
	return issues
}
