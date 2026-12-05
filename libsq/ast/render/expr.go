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

	var sb strings.Builder
	if expr.HasParens() {
		sb.WriteRune('(')
	}

	for _, child := range expr.Children() {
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

		writeExprFragment(&sb, val)
	}

	if expr.HasParens() {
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
