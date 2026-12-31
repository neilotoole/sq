package render

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

func doFunction(rc *Context, fn *ast.FuncNode) (string, error) {
	r := rc.Renderer
	render := RenderFuncDefault
	if f, ok := r.FunctionOverrides[strings.ToLower(fn.FuncName())]; ok {
		render = f
	}
	sql, err := render(rc, fn)
	if err != nil {
		return "", err
	}

	if r.PredicateValue != nil && isMatchFunc(fn) {
		// It renders as a predicate, such as "a" LIKE '%x%'.
		if value := predicateValueExpr(fn); value != nil {
			return r.PredicateValue(value, sql, false, predicateValueDepth(fn))
		}
	}
	return sql, nil
}

// RenderFuncDefault renders fn using the default function-render logic,
// bypassing Renderer.FunctionOverrides. It's intended for FunctionOverrides
// implementations that need to wrap the default rendering — e.g. wrapping
// a SQL function call in a cast.
func RenderFuncDefault(rc *Context, fn *ast.FuncNode) (string, error) {
	sb := strings.Builder{}
	fnName := strings.ToLower(fn.FuncName())

	if f, ok := rc.Renderer.FunctionNames[fnName]; ok {
		// The SLQ function name is mapped to a different SQL function
		// for this dialect.
		fnName = f
	}
	children := fn.Children()

	if len(children) == 0 {
		sb.WriteString(fnName)
		sb.WriteRune('(')

		if fnName == "count" {
			// Special handling for the count function, because COUNT()
			// isn't valid, but COUNT(*) is.
			sb.WriteRune('*')
		}

		sb.WriteRune(')')
		return sb.String(), nil
	}

	// Special handling for "count_unique(.col)" function. We translate
	// it to "SELECT count(DISTINCT col)".
	if fnName == "count_unique" {
		sb.WriteString("count(DISTINCT ")
	} else {
		sb.WriteString(fnName)
		sb.WriteRune('(')
	}

	for i, child := range children {
		if i > 0 {
			sb.WriteString(", ")
		}

		s, err := RenderFuncArg(rc, child)
		if err != nil {
			return "", err
		}
		sb.WriteString(s)
	}

	sb.WriteRune(')')
	sql := sb.String()
	return sql, nil
}

// RenderFuncArg renders a single function-argument node to SQL. It's exported
// so that a driver's FunctionOverrides impl can render an operand in isolation,
// for example to wrap it in a CAST. See the SQL Server avg() override, which
// emits avg(CAST(col AS FLOAT)) to defeat integer-AVG truncation.
func RenderFuncArg(rc *Context, node ast.Node) (string, error) {
	switch node := node.(type) {
	case *ast.ColSelectorNode, *ast.TblColSelectorNode, *ast.TblSelectorNode:
		return renderSelectorNode(rc, node)
	case *ast.OperatorNode:
		return node.Text(), nil
	case *ast.LiteralNode:
		// TODO: This is all a bit of a mess. We probably need to
		// move to using bound parameters instead of inlining
		// literal values.
		val, wasQuoted, err := unquoteLiteral(node.Text())
		if err != nil {
			return "", err
		}

		if wasQuoted {
			// The literal had quotes, so it's a regular string.
			return quoteString(rc, val), nil
		}
		return val, nil
	case *ast.ExprNode:
		return rc.Renderer.Expr(rc, node)
	default:
		return "", errz.Errorf("unknown AST child node %T: %s", node, node)
	}
}

// doFuncRowNum renders the rownum() function.
func doFuncRowNum(rc *Context, _ *ast.FuncNode) (string, error) {
	over, err := RowNumOver(rc, "ORDER BY 1")
	if err != nil {
		return "", err
	}
	return "(row_number() OVER (" + over + "))", nil
}

// RowNumOver returns the ORDER BY for this SELECT's rownum() window, or
// fallback if the rows have no ordering. A SELECT that reads from a
// subquery has its window order resolved in SubqueryCols.RowNumOrder.
func RowNumOver(rc *Context, fallback string) (string, error) {
	if sc := rc.SubqueryCols; sc != nil {
		if sc.RowNumOrder == "" {
			return fallback, nil
		}
		return sc.RowNumOrder, nil
	}

	if rc.OrderBy == nil {
		return fallback, nil
	}

	if rc.RowNumRefs != nil {
		refs := rc.ColRefs
		rc.ColRefs = rc.RowNumRefs
		defer func() { rc.ColRefs = refs }()
	}

	clause, err := rc.Renderer.OrderBy(rc, rc.OrderBy)
	if err != nil || clause != "" {
		return clause, err
	}
	// The order_by sorts on constants alone.
	return fallback, nil
}
