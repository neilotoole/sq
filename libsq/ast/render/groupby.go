package render

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// doGroupBy renders the GROUP BY clause of gb. A term whose reference in
// rc.ColRefs is empty is left out: the result is empty if no term remains.
func doGroupBy(rc *Context, gb *ast.GroupByNode) (string, error) {
	if gb == nil {
		return "", nil
	}

	var (
		term  string
		err   error
		terms = make([]string, 0, len(gb.Children()))
	)

	for _, child := range gb.Children() {
		switch child := child.(type) {
		case *ast.FuncNode:
			if term, err = rc.Renderer.Function(rc, child); err != nil {
				return "", err
			}
		case ast.Selector:
			if col, ok := child.(*ast.ColSelectorNode); ok {
				if ref, isRef := rc.ColRefs[col.ColName()]; isRef && ref == "" {
					continue
				}
			}
			if term, err = renderSelectorNode(rc, child); err != nil {
				return "", err
			}
		default:
			// Should never happen
			return "", errz.Errorf("invalid child type: %T: %s", child, child)
		}

		terms = append(terms, term)
	}

	if len(terms) == 0 {
		return "", nil
	}
	return "GROUP BY " + strings.Join(terms, ", "), nil
}

func doHaving(rc *Context, hn *ast.HavingNode) (string, error) {
	if hn == nil {
		return "", nil
	}

	var (
		err error
		sb  strings.Builder
	)

	sb.WriteString("HAVING ")

	children := hn.Children()
	if len(children) != 1 {
		return "", errz.Errorf("having() clause should have exactly one child, but has %d",
			len(children))
	}

	exprNode, ok := children[0].(*ast.ExprNode)
	if !ok {
		return "", errz.Errorf("having() clause child should be of type {%T}, but is {%T}",
			exprNode, children[0])
	}

	exprFrag, err := rc.Renderer.Expr(rc, exprNode)
	if err != nil {
		return "", err
	}
	sb.WriteString(exprFrag)
	return sb.String(), nil
}
