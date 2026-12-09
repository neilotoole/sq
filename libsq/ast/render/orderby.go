package render

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

func doOrderBy(rc *Context, ob *ast.OrderByNode) (string, error) {
	if ob == nil {
		return "", nil
	}

	terms := ob.Terms()
	if len(terms) == 0 {
		return "", errz.Errorf("%T has no ordering terms: %s", ob, ob)
	}

	var sb strings.Builder
	sb.WriteString("ORDER BY ")
	for i := range terms {
		if i > 0 {
			sb.WriteString(", ")
		}

		sel, err := renderSelectorNode(rc, terms[i].Selector())
		if err != nil {
			return "", err
		}

		sb.WriteString(sel)
		switch terms[i].Direction() { //nolint:exhaustive
		case ast.OrderByDirectionAsc:
			sb.WriteString(" ASC")
		case ast.OrderByDirectionDesc:
			sb.WriteString(" DESC")
		default:
		}
	}

	return sb.String(), nil
}

// OrderCol is a column that a query sorts on, by its name in the subquery
// that the query reads from: see OrderByCols.
type OrderCol struct {
	// Name is the name of the subquery's column.
	Name string

	// Direction is the sort direction.
	Direction ast.OrderByDirection
}

// OrderByCols renders an ORDER BY clause that sorts on the columns cols of
// the subquery that the query reads from, rc.SubqueryCols.
func OrderByCols(rc *Context, cols []OrderCol) string {
	var sb strings.Builder
	sb.WriteString("ORDER BY ")
	for i, col := range cols {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(rc.Dialect.Enquote(rc.SubqueryCols.Alias) + "." + rc.Dialect.Enquote(col.Name))
		switch col.Direction { //nolint:exhaustive
		case ast.OrderByDirectionAsc:
			sb.WriteString(" ASC")
		case ast.OrderByDirectionDesc:
			sb.WriteString(" DESC")
		default:
		}
	}
	return sb.String()
}
