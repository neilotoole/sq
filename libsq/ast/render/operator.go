package render

import (
	"github.com/neilotoole/sq/libsq/ast"
)

func doOperator(rc *Context, op *ast.OperatorNode) (string, error) {
	if op == nil {
		return "", nil
	}

	text := op.Text()
	// Check if the dialect overrides the operator.
	val, ok := rc.Dialect.Ops[text]
	if !ok {
		val = text
	}

	if isNullLiteral(ast.NodeNextSibling(op)) {
		switch op.Text() {
		case "==":
			val = "IS"
		case "!=":
			val = "IS NOT"
		}
	}

	// By default, just return the operator unchanged.
	if operatorHasSpace(val) {
		val = " " + val + " "
	}

	return val, nil
}

// isNullLiteral reports whether node is the null literal, possibly wrapped
// in expressions, as in (null). It doesn't look inside a function call: the
// right operand of 1 != _abs(null) is a function, not null, so the operator
// must render as != rather than IS NOT.
func isNullLiteral(node ast.Node) bool {
	if node == nil {
		return false
	}
	lit, ok := unwrapExpr(node).(*ast.LiteralNode)
	return ok && lit.LiteralType() == ast.LiteralNull
}

func operatorHasSpace(op string) bool {
	switch op {
	case "-", "+", "*", "/":
		return false
	}
	return true
}
