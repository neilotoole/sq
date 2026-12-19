package render

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/kind"
)

func doSelectCols(rc *Context, cols []ast.ResultColumn) (string, error) {
	var err error

	if len(cols) == 0 {
		return "*", nil
	}

	vals := make([]string, len(cols))
	for i, col := range cols {
		alias := col.Alias()

		switch col := col.(type) {
		case *ast.ColSelectorNode, *ast.TblColSelectorNode:
			if vals[i], err = renderSelectorNode(rc, col); err != nil {
				return "", err
			}

			// A selector of a subquery column whose name differs, because
			// the subquery aliased it, keeps the selector's name.
			if alias == "" {
				name, ok, rerr := subqueryColName(rc, col)
				if rerr != nil {
					return "", rerr
				}
				if colName := selectorColName(col); ok && name != colName {
					alias = colName
				}
			}
		case *ast.FuncNode:
			if vals[i], err = rc.Renderer.Function(rc, col); err != nil {
				return "", err
			}
			// If the driver declares a forced result kind for this function
			// (e.g. SQLite/rqlite pin sum() to kind.Decimal because the backend
			// reports no usable type for it), record it against this output
			// column position for the driver to apply when building record
			// metadata. See issue #839.
			//
			// The hint is keyed by output-column index i; the driver applies it
			// to colTypes[i], so this relies on the rendered SELECT column order
			// matching the result column order one-to-one (it does today: i
			// indexes qm.Cols, the ordered result columns). It only fires for a
			// function used directly as a result column. A function nested inside
			// an expression (the ExprElementNode case below, e.g. sum(.x)+0) is
			// not pinned, so on SQLite/rqlite such a result falls back to the
			// scanned int/float kind; the cast-based drivers still get their type
			// because the cast travels with the function rendering.
			if knd, ok := rc.Renderer.FunctionResultKinds[strings.ToLower(col.FuncName())]; ok {
				if rc.ResultColumnKinds == nil {
					rc.ResultColumnKinds = make(map[int]kind.Kind)
				}
				rc.ResultColumnKinds[i] = knd
			}
		case *ast.ExprElementNode:
			if vals[i], err = rc.Renderer.Expr(rc, col.ExprNode()); err != nil {
				return "", err
			}
		default:
			// REVISIT: We should be exhaustively checking the cases.
			// Actually, this should probably be an error?
			vals[i] = col.Text() // for now, we just return the raw text
		}

		if renamed, ok := rc.ColAliases[i]; ok {
			alias = renamed
		}
		var id string
		if alias != "" {
			id = rc.Dialect.Enquote(alias)
			vals[i] += " AS " + id
		}
		if rc.Renderer.QueryError != nil && rc.Fragments != nil {
			recordSelectAlias(rc, col, id)
		}
	}

	text := strings.Join(vals, ", ")
	return text, nil
}

// recordSelectAlias counts names after subquery renaming and dialect case
// folding. Even a selector retaining its input name can make an alias ambiguous.
func recordSelectAlias(rc *Context, col ast.ResultColumn, id string) {
	var input string
	if name := selectorColName(col); name != "" {
		input = rc.Dialect.Enquote(name)
	}
	if id == "" {
		id = input
		if id == "" {
			return
		}
	}
	f := rc.Fragments
	if f.selectAliases == nil {
		f.selectAliases = make(map[string]ast.ResultColumn)
	}
	if _, seen := f.selectAliases[id]; seen || col.Alias() == "" || id == input {
		col = nil
	}
	f.selectAliases[id] = col
}

// selectorColName returns the column name of a column selector.
func selectorColName(node ast.Node) string {
	switch node := node.(type) {
	case *ast.ColSelectorNode:
		return node.ColName()
	case *ast.TblColSelectorNode:
		return node.ColName()
	default:
		return ""
	}
}

// ColExpr renders the expression of the result column col, without its
// alias.
func ColExpr(rc *Context, col ast.ResultColumn) (string, error) {
	switch col := col.(type) {
	case *ast.ColSelectorNode, *ast.TblColSelectorNode:
		return renderSelectorNode(rc, col)
	case *ast.FuncNode:
		return rc.Renderer.Function(rc, col)
	case *ast.ExprElementNode:
		return rc.Renderer.Expr(rc, col.ExprNode())
	default:
		return col.Text(), nil
	}
}
