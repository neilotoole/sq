package render

import (
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// doFromTable renders a table selector to SQL.
//
//	.actor    -->  FROM "actor"
//	.actor:a  -->  FROM "actor" AS "a"
//
// See also Renderer.FromAliasPrefix.
func doFromTable(rc *Context, tblSel *ast.TblSelectorNode) (string, error) {
	if tblSel.Table() == "" {
		return "", errz.Errorf("selector has empty table name: {%s}", tblSel.Text())
	}
	tbl, err := namedTable(rc, tblSel)
	if err != nil {
		return "", err
	}

	return AppendSQL("FROM", tbl), nil
}

// namedTable renders a table for a FROM clause: the table's name in SQL, and its
// alias, if any.
func namedTable(rc *Context, tblSel *ast.TblSelectorNode) (string, error) {
	name, err := rc.tableName(tblSel)
	if err != nil {
		return "", err
	}
	return AppendSQL(name.Render(rc.Dialect.Enquote), tableAlias(rc, tblSel)), nil
}

// tableAlias renders the alias of a table in FROM or JOIN, or returns an empty
// string if it has none.
func tableAlias(rc *Context, tblSel *ast.TblSelectorNode) string {
	if tblSel.Alias() == "" && rc.Renderer.FromAliasPrefix == "" {
		return ""
	}
	alias := rc.FromName(tblSel.TblAliasOrName())
	if rc.Renderer.OmitTableAliasAS {
		return alias
	}
	return "AS " + alias
}

// tableRef renders the name by which a query refers to a table in its FROM
// clause: the table's alias, or its name, with any schema. SQL doesn't allow an
// alias to be qualified: given "sales"."actor" AS "a", "sales"."a" is an error.
func tableRef(rc *Context, tblSel *ast.TblSelectorNode) (string, error) {
	if tblSel.Alias() != "" || rc.Renderer.FromAliasPrefix != "" {
		return rc.FromName(tblSel.TblAliasOrName()), nil
	}
	name, err := rc.tableName(tblSel)
	if err != nil {
		return "", err
	}
	return name.Render(rc.Dialect.Enquote), nil
}
