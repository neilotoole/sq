package ast

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

var (
	_ Node         = (*ExprElementNode)(nil)
	_ ResultColumn = (*ExprElementNode)(nil)
)

// ExprElementNode is an expression that acts as a ResultColumn.
//
//	.actor | (1+2):alias
//
// In the example above, the expression "(1+2)" is rendered with
// an alias, e.g.
//
//	SELECT 1+2 AS "alias" FROM "actor"
type ExprElementNode struct {
	exprNode *ExprNode
	alias    string
	baseNode
}

// resultColumn implements ast.ResultColumn.
func (ex *ExprElementNode) resultColumn() {
}

// String returns a log/debug-friendly representation.
func (ex *ExprElementNode) String() string {
	str := nodeString(ex)
	if ex.alias != "" {
		str += ":" + ex.alias
	}
	return str
}

// Text implements ResultColumn.
func (ex *ExprElementNode) Text() string {
	return ex.ctx.GetText()
}

// Alias implements ResultColumn.
func (ex *ExprElementNode) Alias() string {
	return ex.alias
}

// ExprNode returns the child expression.
func (ex *ExprElementNode) ExprNode() *ExprNode {
	return ex.exprNode
}

// SetChildren implements Node.
func (ex *ExprElementNode) SetChildren(children []Node) error {
	ex.doSetChildren(children)
	return nil
}

// AddChild implements Node.
func (ex *ExprElementNode) AddChild(child Node) error {
	// TODO: add check for valid ExprElementNode child types
	ex.addChild(child)
	return child.SetParent(ex)
}

// VisitExprElement implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitExprElement(ctx *slq.ExprElementContext) any {
	childCount := ctx.GetChildCount()
	if childCount == 0 || childCount > 2 {
		return errorf("parser: invalid expression: expected 1 or 2 children, but got %d: %v",
			childCount, ctx.GetText())
	}

	node := &ExprElementNode{}
	node.ctx = ctx
	node.text = ctx.GetText()
	if err := node.SetParent(v.cur); err != nil {
		return err
	}

	if ctx.Expr() == nil {
		return errorf("parser: invalid expression: %s", ctx.GetText())
	}

	if e := v.using(node, func() any {
		exprCtx, ok := ctx.Expr().(*slq.ExprContext)
		if !ok || exprCtx == nil {
			return errorf("parser: invalid expression: %s", ctx.GetText())
		}
		return v.VisitExpr(exprCtx)
	}); e != nil {
		return e
	}

	var ok bool
	if node.exprNode, ok = node.children[0].(*ExprNode); !ok {
		return errorf("parser: invalid expression: %s", ctx.GetText())
	}

	if ctx.Alias() != nil {
		aliasCtx, ok := ctx.Alias().(*slq.AliasContext)
		if !ok {
			return errorf("expected second child to be %T but was %T: %v", aliasCtx, ctx.Alias(), ctx.GetText())
		}
		if e := v.using(node, func() any {
			return v.VisitAlias(aliasCtx)
		}); e != nil {
			return e
		}
	}

	if node.alias == "" {
		alias, err := defaultExprAlias(node.exprNode, ctx.GetText())
		if err != nil {
			return err
		}
		node.alias = alias
	}

	return v.cur.AddChild(node)
}

// defaultExprAlias returns the alias for an expression element that has no
// explicit alias. text is the element's source text.
//
// A lone string literal, such as "a\"b", is aliased to its decoded value
// (a"b), verbatim. Any other expression is aliased to its source text, with
// outer double quotes and a leading underscore removed. The underscore is
// that of a proprietary function name, such as _strftime(...).
func defaultExprAlias(exprNode *ExprNode, text string) (string, error) {
	if len(exprNode.children) == 1 {
		lit, ok := exprNode.children[0].(*LiteralNode)
		if ok && lit.LiteralType() == LiteralString &&
			len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
			return stringz.DecodeStringLiteralBody(text[1 : len(text)-1])
		}
	}

	return strings.TrimPrefix(stringz.StripDoubleQuote(text), "_"), nil
}

// ExprNode models a SLQ expression such as ".uid > 4".
type ExprNode struct {
	baseNode
	parens bool
}

// HasParens returns true if the expression is enclosed in parentheses.
func (n *ExprNode) HasParens() bool {
	return n.parens
}

// AddChild implements Node.
func (n *ExprNode) AddChild(child Node) error {
	n.addChild(child)
	return child.SetParent(n)
}

// SetChildren implements Node.
func (n *ExprNode) SetChildren(children []Node) error {
	n.doSetChildren(children)
	return nil
}

// String returns a log/debug-friendly representation.
func (n *ExprNode) String() string {
	text := nodeString(n)
	return text
}

// VisitExpr implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitExpr(ctx *slq.ExprContext) any {
	// Historically, if an expression only contains a selector, then
	// we want to elide the expression and directly add the selector.
	// However, this may have been a bad choice? The condition of a
	// JoinNode, WhereNode or HavingNode is always an ExprNode.
	// This mechanism should be revisited.
	switch v.cur.(type) {
	case *JoinNode, *WhereNode, *HavingNode:
	default:
		if selCtx := ctx.Selector(); selCtx != nil {
			selNode, err := newSelectorNode(v.cur, selCtx)
			if err != nil {
				return err
			}
			return v.cur.AddChild(selNode)
		}
	}

	node := &ExprNode{}
	node.ctx = ctx
	node.text = ctx.GetText()
	if err := node.SetParent(v.cur); err != nil {
		return err
	}
	var err error
	if node.parens, err = exprHasParens(ctx); err != nil {
		return err
	}

	if e := v.using(node, func() any {
		if lit := negatedNumberLiteral(ctx); lit != nil {
			return v.visitNegativeNumber(ctx, lit)
		}
		return v.VisitChildren(ctx)
	}); e != nil {
		return e
	}

	return v.cur.AddChild(node)
}

// negatedNumberLiteral returns the numeric literal that ctx negates, if ctx
// is unary minus applied directly to a numeric literal, such as `-3` or
// `-1.5`. Otherwise it returns nil.
//
// The lexer never includes a leading minus in a number token, so that
// `rownum()-1` lexes as subtraction. A negative number literal therefore
// reaches the parser as unary minus applied to a positive literal. See #1497.
func negatedNumberLiteral(ctx *slq.ExprContext) *slq.LiteralContext {
	op := ctx.UnaryOperator()
	if op == nil || op.GetText() != "-" {
		return nil
	}

	inner := ctx.Expr(0)
	if inner == nil {
		return nil
	}

	lit, ok := inner.Literal().(*slq.LiteralContext)
	if !ok || lit == nil || (lit.NN() == nil && lit.NUMBER() == nil) {
		return nil
	}
	return lit
}

// visitNegativeNumber adds to v.cur a LiteralNode for the negative number
// formed by unary minus expression ctx and its operand lit, as returned by
// negatedNumberLiteral.
func (v *parseTreeVisitor) visitNegativeNumber(ctx *slq.ExprContext, lit *slq.LiteralContext) error {
	node := &LiteralNode{typ: LiteralAnyNumber}
	node.ctx = ctx
	node.text = "-" + lit.GetText()
	if err := node.SetParent(v.cur); err != nil {
		return err
	}
	return v.cur.AddChild(node)
}

func exprHasParens(ctx *slq.ExprContext) (bool, error) {
	if ctx == nil {
		return false, errorf("expression context is nil")
	}

	lpar := ctx.LPAR()
	rpar := ctx.RPAR()

	switch {
	case lpar == nil && rpar == nil:
		return false, nil
	case lpar != nil && rpar != nil:
		return true, nil
	default:
		return false, errorf("unbalanced parenthesis: %s", ctx.GetText())
	}
}
