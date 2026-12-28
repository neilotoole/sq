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

	// The null can be either operand: doExpr renders null == .x with the
	// operands swapped, as "x" IS NULL.
	if isNull(rc, ast.NodeNextSibling(op)) || isNull(rc, ast.NodePrevSibling(op)) {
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

// isNull reports whether node is the null literal, or a query variable whose
// value is null, possibly wrapped in expressions, as in (null). It doesn't look inside a function call: an
// operand such as _abs(null) is a function, not null, so 1 != _abs(null)
// must render as != rather than IS NOT.
func isNull(rc *Context, node ast.Node) bool {
	if node == nil {
		return false
	}
	switch node := unwrapExpr(node).(type) {
	case *ast.LiteralNode:
		return node.LiteralType() == ast.LiteralNull
	case *ast.ArgNode:
		val, ok := rc.Args[node.Key()]
		return ok && val == nil
	default:
		return false
	}
}

func operatorHasSpace(op string) bool {
	switch op {
	case "-", "+", "*", "/":
		return false
	}
	return true
}
