package render

import (
	"github.com/samber/lo"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
)

func renderJoinType(jt jointype.Type) (string, error) {
	switch jt {
	case jointype.Inner:
		return "INNER JOIN", nil
	case jointype.Left:
		return "LEFT JOIN", nil
	case jointype.LeftOuter:
		return "LEFT OUTER JOIN", nil
	case jointype.Right:
		return "RIGHT JOIN", nil
	case jointype.RightOuter:
		return "RIGHT OUTER JOIN", nil
	case jointype.FullOuter:
		return "FULL OUTER JOIN", nil
	case jointype.Cross:
		return "CROSS JOIN", nil
	default:
		return "", errz.Errorf("unknown join type: %s", jt)
	}
}

func doJoin(rc *Context, leftTbl *ast.TblSelectorNode, joins []*ast.JoinNode) (string, error) {
	enquote := rc.Dialect.Enquote

	allTbls := make([]*ast.TblSelectorNode, len(joins)+1)
	allTbls[0] = leftTbl
	for i := range joins {
		allTbls[i+1] = joins[i].Table()
	}

	// leftName is the name that the join's predicates use for the left
	// table.
	leftName := leftTbl.TblAliasOrName().Render(enquote)

	var sql string
	if rc.Subquery != "" {
		// The left table is inside the subquery.
		sql = FromSubquery(rc, rc.SubqueryCols.Alias)
		leftName = enquote(rc.SubqueryCols.Alias)
	} else {
		sql = AppendSQL("FROM ", leftTbl.Table().Render(enquote))
		if leftTbl.Alias() != "" {
			sql = AppendSQL(sql, tableAlias(rc, leftTbl.Alias()))
		}
	}

	for i, join := range joins {
		var s string
		var err error
		jt := join.JoinType()
		if !lo.Contains(rc.Dialect.Joins, jt) {
			return "", errz.Errorf("driver {%s} does not support join type {%s}",
				rc.Dialect.Type, jt)
		}
		if s, err = renderJoinType(jt); err != nil {
			return "", err
		}

		tbl := join.Table()
		s = AppendSQL(s, tbl.Table().Render(enquote))
		if tbl.Alias() != "" {
			s = AppendSQL(s, tableAlias(rc, tbl.Alias()))
		}

		if expr := join.Predicate(); expr != nil {
			if !join.JoinType().HasPredicate() {
				return "", errz.Errorf("invalid join: {%s} does not accept a predicate: %s",
					join.JoinType(), join.Text())
			}

			s = AppendSQL(s, "ON")

			// Special handling for: .left_tbl | join(.right_tbl, .col)
			// This is rendered as:
			//  FROM left_tbl JOIN right_tbl ON left_tbl.col = right_tbl.col
			children := expr.Children()
			if len(children) == 1 {
				if colSel, ok := children[0].(*ast.ColSelectorNode); ok {
					// TODO: should be able to handle ast.TblColSelector also?
					colName := colSel.ColName()
					leftCol := colName
					if i == 0 && rc.Subquery != "" && rc.SubqueryCols != nil {
						// The left table is the subquery: refer to its
						// column, which it must select.
						joined := rc.SubqueryCols.Joined
						rc.SubqueryCols.Joined = false
						name, ok, rerr := subqueryColName(rc, colSel)
						rc.SubqueryCols.Joined = joined
						if rerr != nil {
							return "", rerr
						}
						if ok {
							leftCol = name
						}
					}
					leftTblName := allTbls[i].TblAliasOrName().Render(enquote)
					if i == 0 {
						leftTblName = leftName
					}
					text := leftTblName + "." + enquote(leftCol)
					text += " = "
					text += allTbls[i+1].TblAliasOrName().Render(enquote) + "." + enquote(colName)
					s = AppendSQL(s, text)
					sql = AppendSQL(sql, s)
					continue
				}
			}

			var text string
			if text, err = rc.Renderer.Expr(rc, expr); err != nil {
				return "", err
			}

			s = AppendSQL(s, text)
		}

		sql = AppendSQL(sql, s)
	}

	return sql, nil
}
