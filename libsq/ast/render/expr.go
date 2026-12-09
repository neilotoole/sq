package render

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

func doExpr(rc *Context, expr *ast.ExprNode) (string, error) {
	if expr == nil {
		return "", nil
	}
	r := rc.Renderer

	// Parentheses around a lone null, as in (null) or ((null)), are dropped
	// wherever they appear. NULL is a single token, so they change nothing,
	// and dropping them lets .v == (null) render as IS NULL rather than
	// IS (NULL), which most databases reject.
	parens := expr.HasParens() && !isNullLiteral(expr)

	var sb strings.Builder
	if parens {
		sb.WriteRune('(')
	}

	children := expr.Children()
	for i, child := range children {
		var val string
		var err error

		switch child := child.(type) {
		case *ast.TblColSelectorNode, *ast.ColSelectorNode:
			val, err = renderSelectorNode(rc.Dialect, child)
		case *ast.OperatorNode:
			val, err = r.Operator(rc, child)
		case *ast.ArgNode:
			argVal, ok := rc.Args[child.Key()]
			if !ok {
				// It's an error if the arg is not supplied.
				return "", errz.Errorf("no --arg value found for query variable %s", child.Text())
			}
			val = stringz.SingleQuote(argVal)
		case *ast.ExprNode:
			val, err = r.Expr(rc, child)
		case *ast.LiteralNode:
			val, err = r.Literal(rc, child)
		case *ast.FuncNode:
			val, err = r.Function(rc, child)
		default:
			// REVISIT: Should log a warning here?
			// Shouldn't happen? Need to investigate.
			val = child.Text()
		}
		if err != nil {
			return "", err
		}

		if i == 1 && isUnaryOperator(children[0]) && startsWithSign(val) {
			// The operand of a unary operator itself starts with a sign, as
			// in `- -.v`. Oracle rejects consecutive signs ("- -x" and "--x"
			// alike), so parenthesize the operand: "-(-x)".
			val = "(" + val + ")"
		}

		writeExprFragment(&sb, val)
	}

	if parens {
		sb.WriteRune(')')
	}

	return sb.String(), nil
}

// writeExprFragment appends fragment to sb. Expression fragments are joined
// without whitespace, so a "-" operator followed by a negative operand, such
// as the SLQ `.v - -1`, would render "--", which starts a SQL line comment and
// silently drops the rest of the statement. When sb ends with "-" and fragment
// starts with "-", writeExprFragment separates them with a space. See #1530.
func writeExprFragment(sb *strings.Builder, fragment string) {
	if strings.HasPrefix(fragment, "-") && strings.HasSuffix(sb.String(), "-") {
		sb.WriteRune(' ')
	}
	sb.WriteString(fragment)
}

// isUnaryOperator reports whether node, the first child of an expression, is
// a unary operator. A binary operator is never an expression's first child.
func isUnaryOperator(node ast.Node) bool {
	op, ok := node.(*ast.OperatorNode)
	return ok && (op.Text() == "-" || op.Text() == "+")
}

// startsWithSign reports whether the rendered SQL fragment starts with "-"
// or "+".
func startsWithSign(fragment string) bool {
	return strings.HasPrefix(fragment, "-") || strings.HasPrefix(fragment, "+")
}
