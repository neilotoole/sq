package render

import (
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// doOrderBy renders the ORDER BY clause of ob. A term whose reference in
// rc.ColRefs is empty is left out: the result is empty if no term remains.
// So is a term of rc.OrderSkip, and a term that renders as an earlier term
// does, whatever its direction: it sorts on the same column. A term whose
// column is in rc.SortClauses is followed by that SQL instead of its direction.
func doOrderBy(rc *Context, ob *ast.OrderByNode) (string, error) {
	if ob == nil {
		return "", nil
	}

	terms := ob.Terms()
	if len(terms) == 0 {
		return "", errz.Errorf("%T has no ordering terms: %s", ob, ob)
	}

	rendered := make([]string, 0, len(terms))
	seen := map[string]bool{}
	for _, term := range terms {
		if rc.OrderSkip[term] {
			continue
		}
		var sel, sortClause string
		if pos := rc.OrderByPositions[term]; pos > 0 {
			sel = strconv.Itoa(pos)
		} else {
			if col, ok := term.Selector().(*ast.ColSelectorNode); ok {
				if ref, isRef := rc.ColRefs[col.ColName()]; isRef && ref == "" {
					continue
				}
				sortClause = rc.SortClauses[col.ColName()]
			}
			var err error
			if sel, err = renderSelectorNode(rc, term.Selector()); err != nil {
				return "", err
			}
		}
		if seen[sel] {
			continue
		}
		seen[sel] = true

		switch {
		case sortClause != "":
			sel += " " + sortClause
		case term.Direction() == ast.OrderByDirectionAsc:
			sel += " ASC"
		case term.Direction() == ast.OrderByDirectionDesc:
			sel += " DESC"
		default:
		}
		rendered = append(rendered, sel)
	}

	if len(rendered) == 0 {
		return "", nil
	}
	return "ORDER BY " + strings.Join(rendered, ", "), nil
}

// OrderCol is a column that a query sorts on, by its name in the subquery
// that the query reads from: see OrderByCols.
type OrderCol struct {
	// Name is the name of the subquery's column.
	Name string

	// Direction is the sort direction.
	Direction ast.OrderByDirection

	// Position, if positive, refers to the select list instead of Name.
	Position int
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
		if col.Position > 0 {
			sb.WriteString(strconv.Itoa(col.Position))
		} else {
			sb.WriteString(rc.FromName(rc.SubqueryCols.Alias) + "." + rc.Dialect.Enquote(col.Name))
		}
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
