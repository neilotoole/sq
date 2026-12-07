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
	var lastByte byte
	if expr.HasParens() {
		sb.WriteRune('(')
		lastByte = '('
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
			var argVal string
			var ok bool
			if rc.Args != nil {
				argVal, ok = rc.Args[child.Key()]
			}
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
		if val == "" {
			continue
		}
		if lastByte != 0 && needsTokenSep(lastByte, val[0]) {
			sb.WriteByte(' ')
		}
		sb.WriteString(val)
		lastByte = val[len(val)-1]
	}

	if expr.HasParens() {
		sb.WriteRune(')')
	}

	return sb.String(), nil
}

// needsTokenSep reports whether adjacent rendered SQL bytes prev and next
// would merge into a SQL comment delimiter (--, /*, */) or double-sign
// operator (++) without an intervening space.
func needsTokenSep(prev, next byte) bool {
	switch {
	case prev == '-' && next == '-':
		return true
	case prev == '+' && next == '+':
		return true
	case prev == '/' && next == '*':
		return true
	case prev == '*' && next == '/':
		return true
	default:
		return false
	}
}
