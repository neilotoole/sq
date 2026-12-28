package bigquery

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// The named query parameters that conn supplies to a query that uses them.
// BigQuery has the system variable @@dataset_id, but it's NULL even if the job
// has a default dataset.
const (
	// paramDataset is the source's dataset.
	paramDataset = "sq_dataset"

	// paramProject is the project that holds the source's dataset.
	paramProject = "sq_project"
)

// fromAliasPrefix starts the alias of every table and subquery in a query that
// the driver renders. BigQuery accepts the alias of any table's name: this was
// tested with names of 1,024 bytes, which is the limit, both ASCII and not, and
// with a space, a dash, non-ASCII letters and a wildcard.
const fromAliasPrefix = "sq_tbl_"

// newRenderer returns the BigQuery renderer: the default renderer, with the
// overrides below.
func newRenderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	r.QuoteString = quoteString

	// BigQuery rejects an expression in a HAVING that the query groups by,
	// unless the HAVING names it by its alias.
	r.HavingAlias = true

	// The name of a table in the FROM clause is the whole row, a STRUCT, even if
	// the table has a column of that name.
	r.FromAliasPrefix = fromAliasPrefix

	// BigQuery reads max(x) in a HAVING as the result column x, if there is one.
	r.ResultColsFirst = true
	r.InputHasCol = inputHasCol

	selectCols := r.SelectCols
	r.SelectCols = func(rc *render.Context, cols []ast.ResultColumn) (string, error) {
		if err := checkAliases(rc, cols); err != nil {
			return "", err
		}
		return selectCols(rc, cols)
	}

	r.FunctionOverrides[ast.FuncNameSchema] = render.FuncOverrideString("@" + paramDataset)
	r.FunctionOverrides[ast.FuncNameCatalog] = render.FuncOverrideString("@" + paramProject)

	// As on the other drivers, sum() returns a decimal, and avg() a float.
	r.FunctionOverrides[ast.FuncNameSum] = portable(render.FuncOverrideCastResult(typeBigNumeric))
	r.FunctionOverrides[ast.FuncNameAvg] = portable(render.FuncOverrideCastResult(typeFloat64))

	// The default rendering is LIKE with an ESCAPE clause, which BigQuery
	// doesn't have.
	r.FunctionOverrides[ast.FuncNameContains] = matcher("STRPOS", " > 0", false)
	r.FunctionOverrides[ast.FuncNameStartsWith] = matcher("STARTS_WITH", "", false)
	r.FunctionOverrides[ast.FuncNameEndsWith] = matcher("ENDS_WITH", "", false)
	r.FunctionOverrides[ast.FuncNameIContains] = matcher("STRPOS", " > 0", true)
	r.FunctionOverrides[ast.FuncNameIStartsWith] = matcher("STARTS_WITH", "", true)
	r.FunctionOverrides[ast.FuncNameIEndsWith] = matcher("ENDS_WITH", "", true)
	for _, name := range []string{
		ast.FuncNameContains, ast.FuncNameStartsWith, ast.FuncNameEndsWith, ast.FuncNameLike,
		ast.FuncNameIContains, ast.FuncNameIStartsWith, ast.FuncNameIEndsWith, ast.FuncNameILike,
	} {
		r.FunctionOverrides[name] = comparison(r.FunctionOverrides[name])
	}
	return r
}

// funcRenderer renders a function call.
type funcRenderer = func(rc *render.Context, fn *ast.FuncNode) (string, error)

// portable returns a renderer that uses f, other than for a proprietary call,
// such as _avg(.x), which is rendered as BigQuery's own function.
func portable(f funcRenderer) funcRenderer {
	return func(rc *render.Context, fn *ast.FuncNode) (string, error) {
		if fn.IsProprietary() {
			return render.RenderFuncDefault(rc, fn)
		}
		return f(rc, fn)
	}
}

// matcher returns a renderer for a function such as contains(.x, "text"). It
// passes the column and the text to sqlFunc, both in lower case if ignoreCase
// is true. The suffix, if any, makes the result a BOOL.
//
// As on the other drivers, the empty string matches every value but NULL, for
// which the result is NULL.
func matcher(sqlFunc, suffix string, ignoreCase bool) funcRenderer {
	return func(rc *render.Context, fn *ast.FuncNode) (string, error) {
		col, text, err := render.ParseLikeArgs(rc, fn)
		if err != nil {
			return "", err
		}
		if text == "" {
			return "LENGTH(" + col + ") >= 0", nil
		}
		lit := quoteString(text)
		if ignoreCase {
			col, lit = "LOWER("+col+")", "LOWER("+lit+")"
		}
		return sqlFunc + "(" + col + ", " + lit + ")" + suffix, nil
	}
}

// comparison returns a renderer for a function that f can render as a
// comparison, such as "a LIKE b". If the function is an operand, as in
// "like(.x, "a%") == false", the result is in parentheses. BigQuery's
// comparison operators don't associate, so "a LIKE b = c" is a syntax error.
func comparison(f funcRenderer) funcRenderer {
	return func(rc *render.Context, fn *ast.FuncNode) (string, error) {
		sql, err := f(rc, fn)
		if err != nil || !isOperand(fn) {
			return sql, err
		}
		return "(" + sql + ")", nil
	}
}

// isOperand returns true if fn is an operand of an operator other than && and
// ||, which bind looser than a comparison. It returns false if fn is in
// parentheses of its own.
func isOperand(fn *ast.FuncNode) bool {
	for parent := fn.Parent(); ; parent = parent.Parent() {
		expr, ok := parent.(*ast.ExprNode)
		if !ok {
			return false
		}
		children := expr.Children()
		if len(children) == 1 {
			if expr.HasParens() {
				return false
			}
			continue
		}
		return slices.ContainsFunc(children, func(child ast.Node) bool {
			op, ok := child.(*ast.OperatorNode)
			return ok && op.Text() != "&&" && op.Text() != "||"
		})
	}
}

// checkAliases returns an error if the alias of one of cols is longer, once
// it's encoded, than BigQuery allows.
func checkAliases(rc *render.Context, cols []ast.ResultColumn) error {
	for i, col := range cols {
		alias := col.Alias()
		if renamed, ok := rc.ColAliases[i]; ok {
			alias = renamed
		}
		if n := utf8.RuneCountInString(encodeName(alias)); n > maxNameLen {
			return errz.Errorf("bigquery: the name of column {%s} takes %d characters, which is over the limit of %d",
				col.Text(), n, maxNameLen)
		}
	}
	return nil
}

// stringEscaper escapes what can't be in a string literal as is. BigQuery reads
// a doubled quote as the end of the literal, and doesn't allow a line break.
var stringEscaper = strings.NewReplacer(
	`\`, `\\`,
	`'`, `\'`,
	"\n", `\n`,
	"\r", `\r`,
	"\x00", `\x00`,
)

// quoteString returns s as a BigQuery string literal.
func quoteString(s string) string { return "'" + stringEscaper.Replace(s) + "'" }
