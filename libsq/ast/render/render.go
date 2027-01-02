// Package render provides the mechanism for rendering ast into SQL.
package render

import (
	"context"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// Context contains context for rendering a query.
type Context struct {
	// Renderer holds the rendering functions.
	Renderer *Renderer

	// The args map contains predefined variables that are
	// substituted into the query. Each value is a string, a json.Number,
	// a bool, or nil for null. It may be empty or nil.
	Args map[string]any

	// TableNames holds the name of each table in the query's SQL. The table's node
	// has no schema or catalog: its name is the one that the user gave, or that of
	// the table's copy in a scratch database. Rendering a table that isn't here is
	// an error.
	TableNames map[*ast.TblSelectorNode]tablefq.T

	// Schema is the schema override of the source that the query is rendered
	// for. It's empty if there's no override.
	Schema string

	// Operands, if non-nil, maps a literal, or an argument, that's an operand of
	// an expression to the SQL that it's rendered as in place of its own.
	Operands map[ast.Node]string

	// Fragments is the set of fragments that are rendered into
	// a SQL query. It may not be initialized until late in
	// the day.
	Fragments *Fragments

	// ResultColumnKinds records a forced kind.Kind for result columns by their
	// zero-based output position, populated during column rendering from
	// Renderer.FunctionResultKinds. It lets a driver pin the surfaced kind for a
	// function result that the backend cannot express in SQL: SQLite (and thus
	// rqlite) report no usable type for a sum() expression, so sum() is pinned to
	// kind.Decimal here and applied when the record metadata is built. See issue
	// #839. It's nil unless at least one result column has a forced kind.
	ResultColumnKinds map[int]kind.Kind

	// SubqueryCols, if non-nil, describes the columns of the subquery that
	// the query reads from, so that the query's selectors refer to them.
	SubqueryCols *SubqueryCols

	// ColAliases, if non-nil, maps a result column's position to an alias
	// that it's rendered with, in place of its own. It gives a subquery's
	// result columns distinct names: MySQL and SQL Server reject duplicate
	// column names in a subquery.
	ColAliases map[int]string

	// ColRefs, if non-nil, maps a column name to the rendered reference that
	// a selector of that name, without a table, renders as: a column that the
	// query reads, such as "payment"."customer_id", a result column, such as
	// "n", or a result column's expression. It takes precedence over every
	// other way of resolving the selector, other than in a function's
	// arguments. It's set for a query's ORDER BY, GROUP BY and HAVING, for
	// the names whose meaning is known: SQL binds a name differently in each
	// of those clauses, and in each database.
	//
	// An empty reference leaves the term of that name out of an ORDER BY or
	// a GROUP BY: the term is a constant, which doesn't order the rows, or
	// split them into groups, and which can't be rendered there, where an
	// integer is a result column's position.
	ColRefs map[string]string

	// ArgRef, if non-nil, returns the rendered reference of a selector without
	// a table that names a column that the query reads, or an empty string if it
	// renders as any other selector does. Such a selector is one in a function's
	// arguments, or in a result column's expression, which is rendered while
	// ColRefs is nil. It is used when a dialect can bind the name to a
	// result alias instead of the input column.
	ArgRef func(sel *ast.ColSelectorNode) (string, error)

	// OrderBy is this SELECT's order_by, if any. Looking it up from the
	// root of the AST can give rownum() an outer SELECT's order_by.
	OrderBy *ast.OrderByNode

	// OrderSkip holds the terms of an ORDER BY that are left out of it: an
	// earlier term sorts on the same column. A later term on that column
	// can't change the order of the rows, and SQL Server rejects a column
	// that's repeated in ORDER BY.
	OrderSkip map[*ast.OrderByTermNode]bool

	// OrderByPositions maps ORDER BY terms to one-based select list positions.
	// It is set only for the outer ORDER BY of a SELECT, outside any window.
	OrderByPositions map[*ast.OrderByTermNode]int

	// SortClauses, if non-nil, maps a column name to the SQL that follows a
	// selector of that name, without a table, in ORDER BY, in place of the
	// term's direction. See dialect.StableRead.SortClause.
	SortClauses map[string]string

	// RowNumRefs, if non-nil, is the ColRefs for the window of rownum(),
	// which sorts on the query's ordering, in a query that reads from
	// tables. A window doesn't see the query's result columns, other than on
	// a database such as ClickHouse, which binds a name to a result column
	// before a table's column. See also SubqueryCols.RowNumOrder.
	RowNumRefs map[string]string

	// GroupClauses records the scope of each GROUP BY and HAVING for
	// QueryError, including clauses in subqueries.
	GroupClauses []GroupClause

	// DBSemver is the canonical semver of the target server (e.g. "v8.0.36"),
	// or "" if unknown. Lets a FunctionOverride emit version-appropriate SQL.
	// Populated by the pipeline from the grip's DBSemver. It's empty for a scratch
	// database, which doesn't exist yet when the query is rendered.
	DBSemver string

	// Subquery, if non-empty, is the SQL of a subquery that takes the place
	// of the left table in the rendered FROM clause. The subquery is aliased
	// with that table's alias or name, so that selectors such as
	// ".actor.first_name" still refer to it. See FromSubquery.
	Subquery string

	// Dialect is the driver dialect.
	Dialect dialect.Dialect
}

// tableName returns the name of tblSel in the query's SQL.
func (rc *Context) tableName(tblSel *ast.TblSelectorNode) (tablefq.T, error) {
	name, ok := rc.TableNames[tblSel]
	if !ok {
		return tablefq.T{}, errz.Errorf("table has no name in SQL: {%s}", tblSel.Text())
	}
	return name, nil
}

// GroupClause records the byte range [Start, End) of a rendered clause
// and the projection of that SELECT. Aliases maps final quoted names to
// result columns. A nil entry means the name is ambiguous or isn't an alias.
type GroupClause struct {
	Aliases    map[string]ast.ResultColumn
	Name       string // "GROUP BY" or "HAVING".
	Start, End int
}

// SubqueryCols describes the columns of a subquery that a query reads from.
// See Context.SubqueryCols.
type SubqueryCols struct {
	// Tables holds the names and aliases of the tables inside the subquery.
	// A table-qualified selector, such as ".film.title", whose table is in
	// Tables, refers to a column of the subquery.
	Tables map[string]bool

	// Cols maps a selector to the name of the subquery column it refers to.
	// The key is "tbl.col" for a table-qualified selector, and ".col" for an
	// unqualified one. An empty value means that the subquery has more than
	// one column the selector could refer to. Cols is nil if the subquery
	// selects all the columns of a table, or of a join (see SelectsJoin):
	// then ".tbl.col" refers to the subquery's column "col".
	Cols map[string]string

	// Aliases maps a name of the outer query's result columns, as a selector
	// can name it, to the name that the query renders the column as. See
	// PreferAliases.
	Aliases map[string]string

	// Sources maps the name of a column that the subquery's projection
	// selects, such as first_name in ".first_name:fn", to the name of the
	// subquery's column that holds it, fn: the first one, if the projection
	// selects the column more than once.
	Sources map[string]string

	// SourceCols is as Sources, with every column of the subquery that holds
	// the column, in the projection's order.
	SourceCols map[string][]string

	// TblCols maps a table-qualified selector of the subquery's projection,
	// "tbl.col", to the names of the subquery's columns that it selects, in
	// the projection's order: more than one, if the projection selects the
	// table's column more than once.
	TblCols map[string][]string

	// Inner describes the columns of the subquery that this subquery reads
	// from, if those columns are known. A selector that names a table inside
	// Inner, such as ".actor.first_name", is then traced through it: to
	// Inner's column that holds the table's column, and from there to the
	// column of this subquery that selects it (see InnerCols), under
	// whatever names. It's nil otherwise.
	Inner *SubqueryCols

	// InnerCols maps the name of a column of Inner to the names of this
	// subquery's columns that select it, in the projection's order.
	InnerCols map[string][]string

	// CheckLeftColumn verifies that a qualified selector over a SELECT * join
	// names a column of LeftTable. It is set when rendering SQL with a source.
	CheckLeftColumn func(string) error

	// Alias is the subquery's alias.
	Alias string

	// LeftTable is the name or alias of the subquery's left table. A
	// selector of it, such as ".film.title", refers to the subquery's
	// column of that name: the left table's columns come first.
	LeftTable string

	// RowNumOrder is the ORDER BY clause of the window of rownum(): the
	// query's ordering. It's empty if the query has no ordering.
	RowNumOrder string

	// SelectsJoin is true if the subquery selects all the columns of a join.
	// Then a selector of a table that it joins can't be resolved: it would
	// refer to the left table's column of the same name, if there's one.
	SelectsJoin bool

	// PreferAliases, if true, resolves an unqualified selector that names
	// one of Aliases to the outer query's result column, before a subquery
	// column of that name. It's set while rendering ORDER BY, GROUP BY and
	// HAVING, which apply after the projection. Otherwise, as in WHERE, an
	// unqualified selector refers to a subquery column. See also
	// Context.ColRefs, which takes precedence.
	PreferAliases bool

	// SingleTable is true if the subquery reads a single table: no join.
	SingleTable bool

	// BySource, if true, resolves an unqualified selector by the column that
	// the subquery's projection selects (see Sources), rather than by the
	// subquery's result column name. It's set while rendering an ORDER BY
	// that moved out of the subquery and sorts on the columns that its
	// projection reads.
	BySource bool

	// Joined is true if the outer query joins other tables to the subquery.
	// Then an unqualified selector of a subquery column renders with Alias,
	// if the subquery's columns are known: a joined table could have a
	// column of that name. One that isn't a subquery column is left as it
	// is: it names an alias of the outer query's projection, since a column
	// of a joined table names its table.
	Joined bool

	// Qualify, if true, qualifies an unqualified column selector with Alias.
	// This keeps a column of the subquery distinct from a result column
	// alias of the same name, which ClickHouse would otherwise resolve to.
	Qualify bool
}

// resolveCol returns the name of the subquery column that the selector
// .tbl.col refers to. If tbl is empty, the selector is unqualified. If the
// returned outer is true, the selector doesn't refer to a subquery column,
// but to the outer query's result column col, or to a joined table's
// column: see SubqueryCols.Aliases and SubqueryCols.Joined.
func (sc *SubqueryCols) resolveCol(sel ast.Node, tbl, col string) (name string, outer bool, err error) {
	name, outer, _, err = sc.traceCol(sel, tbl, col)
	return name, outer, err
}

// traceCol implements resolveCol. If it traced the selector through
// sc.Inner, it also returns ins: the names of Inner's columns that hold the
// selector's column (see holders). It's nil otherwise. A caller that needs
// those names takes them from here: tracing through Inner a second time, at
// each level, would double the work with every level of nesting.
func (sc *SubqueryCols) traceCol(sel ast.Node, tbl, col string) (name string, outer bool, ins []string, err error) {
	if tbl == "" && sc.PreferAliases {
		if _, ok := sc.Aliases[col]; ok {
			return col, true, nil, nil
		}
	}

	if sc.SelectsJoin && tbl != "" {
		if tbl != sc.LeftTable {
			return "", false, nil, errz.Errorf(
				"invalid query: column {%s} is ambiguous: the subquery selects all columns of a join",
				sel.Text(),
			)
		}
		if sc.CheckLeftColumn != nil {
			if err = sc.CheckLeftColumn(col); err != nil {
				return "", false, nil, errz.Wrapf(err, "resolve column {%s} in the subquery's left table", sel.Text())
			}
		}
	}

	if sc.Cols == nil {
		return col, false, nil, nil
	}

	var out string
	var ok bool
	if tbl == "" && sc.BySource {
		out, ok = sc.Sources[col]
	} else {
		out, ok = sc.Cols[tbl+"."+col]
	}
	switch {
	case ok || tbl == "":
	case sc.tracesInner(tbl):
		// The table is inside the subquery that this one reads from, whose
		// columns have names of their own: this subquery's projection names
		// those, not the table's columns. If more than one of them holds
		// the table's column, the first that this subquery selects is it.
		if ins, err = sc.Inner.holders(sel, tbl, col); err != nil {
			return "", false, nil, err
		}
		for _, in := range ins {
			if held := sc.InnerCols[in]; len(held) > 0 {
				out, ok = held[0], true
				break
			}
		}
	case sc.SingleTable:
		// The subquery reads only that table, so the column that its
		// projection selected by that name is the table's. A subquery that
		// joins tables holds a table's column only where its projection
		// selected the column with that table: a column that it selected
		// without one could be any table's.
		out, ok = sc.Sources[col]
	}

	switch {
	case !ok && tbl == "" && sc.Joined:
		return col, true, nil, nil
	case !ok:
		return "", false, nil, errz.Errorf("invalid query: column {%s} isn't selected by the subquery",
			sel.Text())
	case out == "":
		return "", false, nil, errz.Errorf("invalid query: column {%s} is ambiguous in the subquery",
			sel.Text())
	default:
		return out, false, ins, nil
	}
}

// tracesInner returns true if a selector of the table tbl is traced through
// sc.Inner, whose columns are known: the table is inside it.
func (sc *SubqueryCols) tracesInner(tbl string) bool {
	return sc.Inner != nil && sc.Inner.Tables[tbl]
}

// holders returns the names of the subquery's columns that hold the column
// that the selector sel, .tbl.col, refers to: the one that Resolve returns,
// and then any other column that selects it too, as q does in
//
//	.actor_id:p, .actor_id:q
//
// A query that reads from the subquery may select any of them.
func (sc *SubqueryCols) holders(sel ast.Node, tbl, col string) ([]string, error) {
	first, ins, err := sc.resolve(sel, tbl, col)
	if err != nil {
		return nil, err
	}

	names := []string{first}
	if sc.Cols == nil || tbl == "" {
		return names, nil
	}

	// The projection's selectors of the table's column, as sel is written,
	// and then its other selectors of it.
	more := slices.Clone(sc.TblCols[tbl+"."+col])
	switch {
	case sc.tracesInner(tbl):
		if ins == nil {
			// The projection selects the table's column as sel is written,
			// so resolving it didn't trace it through Inner.
			if ins, err = sc.Inner.holders(sel, tbl, col); err != nil {
				return names, nil //nolint:nilerr // Resolve found the column.
			}
		}
		for _, in := range ins {
			more = append(more, sc.InnerCols[in]...)
		}
	case sc.SingleTable:
		more = append(more, sc.SourceCols[col]...)
	}
	for _, name := range more {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// Resolve returns the name of the subquery column that the selector sel,
// .tbl.col, refers to, or an error if the subquery doesn't select it. If
// tbl is empty, the selector is unqualified.
func (sc *SubqueryCols) Resolve(sel ast.Node, tbl, col string) (string, error) {
	name, _, err := sc.resolve(sel, tbl, col)
	return name, err
}

// resolve implements Resolve. It also returns the names of sc.Inner's
// columns that hold the selector's column, if it traced the selector through
// Inner: see traceCol.
func (sc *SubqueryCols) resolve(sel ast.Node, tbl, col string) (name string, ins []string, err error) {
	name, outer, ins, err := sc.traceCol(sel, tbl, col)
	if err == nil && outer {
		return "", nil, errz.Errorf("invalid query: column {%s} isn't selected by the subquery", sel.Text())
	}
	return name, ins, err
}

// inFuncArgs returns true if node is inside a function's arguments.
func inFuncArgs(node ast.Node) bool {
	for p := node.Parent(); p != nil; p = p.Parent() {
		switch p.(type) {
		case *ast.FuncNode:
			return true
		case *ast.SegmentNode:
			return false
		}
	}
	return false
}

// SubqueryColName returns the name of the subquery column that the column
// selector node refers to, and true, or false if node doesn't refer to a
// subquery column. See Context.SubqueryCols.
func SubqueryColName(rc *Context, node ast.Node) (string, bool, error) {
	return subqueryColName(rc, node)
}

// subqueryColName implements SubqueryColName.
func subqueryColName(rc *Context, node ast.Node) (string, bool, error) {
	sc := rc.SubqueryCols
	if sc == nil {
		return "", false, nil
	}

	if sc.PreferAliases && inFuncArgs(node) {
		// A function's argument, as in "having(sum(.amount) > 100)", reads
		// the rows' columns, not the result columns.
		sc.PreferAliases = false
		defer func() { sc.PreferAliases = true }()
	}

	return sc.ColName(node)
}

// ColName returns the name of the subquery column that the column selector
// node refers to, and true, or false if node doesn't refer to a subquery
// column, such as a selector of a joined table's column.
func (sc *SubqueryCols) ColName(node ast.Node) (string, bool, error) {
	var tbl, col string
	switch node := node.(type) {
	case *ast.ColSelectorNode:
		col = node.ColName()
	case *ast.TblColSelectorNode:
		tbl, col = node.TblName(), node.ColName()
		if node.JoinTable() != nil || !sc.Tables[tbl] {
			return "", false, nil
		}
	default:
		return "", false, nil
	}

	name, outer, err := sc.resolveCol(node, tbl, col)
	if err != nil || outer {
		return "", false, err
	}
	return name, true, nil
}

const fromSubqueryPrefix = "FROM ("

// FromSubquery renders a FROM clause that reads from rc.Subquery, aliased
// as alias. The alias is rendered without AS: Oracle rejects AS before a
// table alias.
func FromSubquery(rc *Context, alias string) string {
	return fromSubqueryPrefix + rc.Subquery + ") " + rc.FromName(alias)
}

// FromName returns the quoted name by which a query refers to a table or a
// subquery in its FROM clause. The name arg is what SLQ calls it: the table's
// alias, or its name if it has none. See Renderer.FromAliasPrefix.
func (rc *Context) FromName(name string) string {
	return rc.Dialect.Enquote(rc.Renderer.FromAliasPrefix + name)
}

// Renderer is a set of functions for rendering ast elements into SQL.
// Use NewDefaultRenderer to get a new instance. Each function can be
// swapped with a custom implementation for a SQL dialect.
type Renderer struct {
	// FromTable renders a FROM table fragment.
	FromTable func(rc *Context, tblSel *ast.TblSelectorNode) (string, error)

	// SelectCols renders a column names/expression fragment.
	// It shouldn't render the actual SELECT keyword. Example return value:
	//
	//   "first_name" AS "given_name", "last name" AS "family_name"
	SelectCols func(rc *Context, cols []ast.ResultColumn) (string, error)

	// Range renders a row range fragment.
	Range func(rc *Context, rr *ast.RowRangeNode) (string, error)

	// OrderBy renders the ORDER BY fragment.
	OrderBy func(rc *Context, ob *ast.OrderByNode) (string, error)

	// GroupBy renders the GROUP BY fragment.
	GroupBy func(rc *Context, gb *ast.GroupByNode) (string, error)

	// Having renders the HAVING fragment.
	Having func(rc *Context, having *ast.HavingNode) (string, error)

	// Join renders a join fragment.
	Join func(rc *Context, leftTbl *ast.TblSelectorNode, joins []*ast.JoinNode) (string, error)

	// Function renders a function fragment.
	Function func(rc *Context, fn *ast.FuncNode) (string, error)

	// FunctionNames is a map of SLQ function name to SQL function name.
	// It can be used by the Renderer.Function impl. Note that FunctionOverrides
	// has precedence over FunctionNames.
	FunctionNames map[string]string

	// FunctionOverrides is a map of SLQ function name to a custom
	// function to render that function. It can be used by the Renderer.Function
	// imp. FunctionOverrides has precedence over FunctionNames.
	FunctionOverrides map[string]func(rc *Context, fn *ast.FuncNode) (string, error)

	// FunctionResultKinds maps an SLQ function name to a kind.Kind that the
	// function's result column must be surfaced as, regardless of the type the
	// backend reports. It exists for drivers that cannot express the desired
	// result type in SQL: SQLite (and rqlite) report no usable type for a sum()
	// expression, so they register sum() here to pin it to kind.Decimal. During
	// column rendering, a match records the output position in
	// Context.ResultColumnKinds, which the driver applies when building record
	// metadata. Empty by default. See issue #839.
	FunctionResultKinds map[string]kind.Kind

	// LikeOperand, if non-nil, returns the SQL for colSQL, a rendered column
	// that's an argument of a function of the LIKE family, such as contains or
	// like, as text. It's nil by default. A database needs it if its LIKE
	// rejects a column that isn't text, and SLQ shouldn't. It must be nil if a
	// function that FunctionOverrides has appends a collation to the column.
	LikeOperand func(colSQL string) string

	// Literal renders a literal fragment.
	Literal func(rc *Context, lit *ast.LiteralNode) (string, error)

	// QuoteString returns s as a SQL string literal. The renderer calls it
	// for every string value it inlines: string literals, --arg values and
	// LIKE patterns. NewDefaultRenderer sets stringz.SingleQuote, which
	// doubles single quotes. A dialect that reads a doubled quote, or a
	// backslash, differently sets its own (Databricks escapes both with a
	// backslash).
	QuoteString func(s string) string

	// Where renders a WHERE fragment.
	Where func(rc *Context, where *ast.WhereNode) (string, error)

	// Expr renders an expression fragment.
	Expr func(rc *Context, expr *ast.ExprNode) (string, error)

	// PredicateValue optionally converts a comparison, a logical expression, or
	// a call of contains, like or a similar function, to a scalar in a value
	// position. The node arg is the predicate, or the outermost parentheses
	// around it. nullTest identifies IS [NOT] NULL. depth is 1 plus the number
	// of comparisons and logical expressions in a value position that enclose it.
	PredicateValue func(node ast.Node, sql string, nullTest bool, depth int) (string, error)

	// ValueCondition optionally converts a value, such as a column or a literal,
	// to a predicate where the query uses it as a condition, as in
	// .active && .a > 1. It's the reverse of PredicateValue. The operand arg is
	// the rendered value, in parentheses if it has an operator.
	ValueCondition func(operand string) string

	// Operator renders an operator fragment.
	Operator func(rc *Context, op *ast.OperatorNode) (string, error)

	// BitwiseNot returns the SQL for the SLQ expression ~x. The operand arg is
	// the rendered x.
	BitwiseNot func(operand string) string

	// LogicalNot returns the SQL for the SLQ expression !x. The operand arg is
	// the rendered x, in parentheses. The isPredicate arg is true if x is a
	// predicate, such as a comparison, rather than a value, such as a column:
	// in SQL Server, NOT applies only to a predicate. See
	// LogicalNotValueEqualsZero.
	LogicalNot func(operand string, isPredicate bool) string

	// Distinct renders the DISTINCT fragment. Returns an
	// empty string if n is nil.
	Distinct func(rc *Context, n *ast.UniqueNode) (string, error)

	// Render renders f into a SQL query.
	Render func(rc *Context, f *Fragments) (string, error)

	// NoMergeHint, if non-nil, returns an optimizer hint that keeps the
	// database from merging the subquery alias into the query that reads from
	// it: see Fragments.Hint. It's nil by default. MySQL needs it: once it
	// has merged a subquery, it can bind a column that the query names in
	// full, such as `actor`.`actor_id`, to a result column of that name.
	NoMergeHint func(rc *Context, alias string) string

	// QueryError can add context to a database error starting the rendered
	// SLQ query. It must preserve the original error and keep SQL private.
	QueryError func(rc *Context, handle, sql string, err error) error

	// InputHasCol, if non-nil, asks the database whether the input of a query
	// has a column of the name, which it matches as the database does. The from
	// arg is the FROM clause. It's nil by default. A database needs it if
	// RowNumGroupKey, ResultColsFirst or HavingArgsPreferResult is true: a name
	// in a GROUP BY or HAVING can then be a result column's, and the query
	// doesn't always show if it's the input's too.
	InputHasCol func(ctx context.Context, db sqlz.DB, from, name string) (bool, error)

	// FromAliasPrefix, if non-empty, gives every table and subquery in a FROM
	// or JOIN an alias: the prefix, and then its name in SLQ. Qualified columns
	// use that alias, as in
	//
	//	SELECT `city` FROM `city` AS `sq_tbl_city` ORDER BY `sq_tbl_city`.`city_id`
	//
	// It's empty by default. BigQuery needs it: the name of a table in the FROM
	// clause is the table's whole row there, even if the table has a column of
	// that name.
	FromAliasPrefix string

	// PreRender is a set of hooks that are called before Render. It is a final
	// opportunity to customize f before rendering. It is nil by default.
	PreRender []func(rc *Context, f *Fragments) error

	// OmitTableAliasAS omits AS before table aliases in FROM and JOIN.
	OmitTableAliasAS bool

	// HavingAlias is true if a HAVING names a result column that's an
	// expression by its alias, where it would otherwise hold the expression.
	// It's false by default. MySQL, MariaDB and BigQuery need it: a HAVING
	// there reads the result columns, aggregate functions, and the columns
	// that the GROUP BY names, so it rejects an expression that reads any
	// other column, though the query groups by that very expression.
	HavingAlias bool

	// RowNumGroupKey is true on databases where GROUP BY can name a rownum()
	// alias. If ORDER BY needs the same key, InputHasCol tells whether the name
	// binds to the alias or to a column of the FROM clause.
	RowNumGroupKey bool

	// ResultColsFirst is true if a name that both a result column and a column
	// that the query reads have is the result column in a HAVING, even in a
	// function's arguments, and as a key of a GROUP BY. Where SLQ means the
	// column that the query reads, it's then named with its table. If the query
	// doesn't show whether there is such a column, InputHasCol tells. It's false
	// by default. BigQuery needs it.
	ResultColsFirst bool

	// SelectAliasesFirst is true if a name in the select list that both a
	// result column's alias and a column that the query reads have is the
	// alias. Where the query shows which table the column is in, it's then named
	// with its table. It's false by default. ClickHouse needs it.
	SelectAliasesFirst bool

	// HavingArgsPreferResult is true if a name in the arguments of a HAVING's
	// function that both a result column and a column that the query reads have
	// is the result column. SLQ means the column that the query reads, so it's
	// then named with its table. If the query doesn't show whether there is such
	// a column, InputHasCol tells. It's false by default. DuckDB needs it. See
	// ResultColsFirst for a database that does so for every name in a HAVING.
	HavingArgsPreferResult bool

	// DistinctOrderByPosition uses the select list position for a renamed
	// sort key in SELECT DISTINCT. Databricks resolves the ORDER BY against
	// the projected columns, where the source name may no longer be visible.
	DistinctOrderByPosition bool
}

// quoteString returns s as a SQL string literal, using rc's
// Renderer.QuoteString, or stringz.SingleQuote if that's nil.
func quoteString(rc *Context, s string) string {
	if rc != nil && rc.Renderer != nil && rc.Renderer.QuoteString != nil {
		return rc.Renderer.QuoteString(s)
	}
	return stringz.SingleQuote(s)
}

// NewDefaultRenderer returns a Renderer that works for most SQL dialects.
// Driver implementations can override specific rendering functions
// as needed.
func NewDefaultRenderer() *Renderer {
	return &Renderer{
		FromTable:  doFromTable,
		SelectCols: doSelectCols,
		Range:      doRange,
		OrderBy:    doOrderBy,
		GroupBy:    doGroupBy,
		Having:     doHaving,
		Join:       doJoin,
		Function:   doFunction,
		FunctionOverrides: map[string]func(rc *Context, fn *ast.FuncNode) (string, error){
			ast.FuncNameRowNum:      doFuncRowNum,
			ast.FuncNameContains:    doFuncContains,
			ast.FuncNameStartsWith:  doFuncStartsWith,
			ast.FuncNameEndsWith:    doFuncEndsWith,
			ast.FuncNameIContains:   doFuncIContains,
			ast.FuncNameIStartsWith: doFuncIStartsWith,
			ast.FuncNameIEndsWith:   doFuncIEndsWith,
			ast.FuncNameLike:        doFuncLike,
			ast.FuncNameILike:       doFuncILike,
		},
		FunctionNames:       map[string]string{},
		FunctionResultKinds: map[string]kind.Kind{},
		Literal:             doLiteral,
		QuoteString:         stringz.SingleQuote,
		Where:               doWhere,
		Expr:                doExpr,
		Operator:            doOperator,
		BitwiseNot:          doBitwiseNot,
		LogicalNot:          doLogicalNot,
		Distinct:            doDistinct,
		Render:              doRender,
	}
}

// Fragments holds the fragments of a SQL query.
// It is passed to Renderer.PreRender and Renderer.Render.
type Fragments struct {
	// Hint is an optimizer hint, which follows the SELECT keyword. It's
	// usually empty: see Renderer.NoMergeHint.
	Hint string

	Distinct string
	Columns  string
	From     string
	Where    string
	GroupBy  string
	Having   string
	OrderBy  string
	Range    string

	// selectAliases supplies GroupClause.Aliases for QueryError.
	selectAliases map[string]ast.ResultColumn

	// PreExecStmts are statements that are executed before the query.
	// These can be used for edge-case behavior, such as setting up
	// variables in the session.
	//
	// See also: Fragments.PostExecStmts.
	PreExecStmts []string

	// PostExecStmts are statements that are executed after the query.
	//
	// See also: Fragments.PreExecStmts.
	PostExecStmts []string

	// OuterJoin is true if From has an outer join. It's false if the outer join
	// is only in a subquery that From reads: that subquery has its own Fragments.
	OuterJoin bool
}

// doRender renders the supplied fragments into a SQL query.
func doRender(rc *Context, f *Fragments) (string, error) {
	sb := strings.Builder{}

	sb.WriteString("SELECT")

	if f.Hint != "" {
		sb.WriteRune(sp)
		sb.WriteString(f.Hint)
	}

	if f.Distinct != "" {
		sb.WriteRune(sp)
		sb.WriteString(f.Distinct)
	}

	sb.WriteRune(sp)
	sb.WriteString(f.Columns)

	if f.From != "" {
		sb.WriteRune(sp)
		// Inner SELECTs render first. Shift their clause offsets to their
		// position inside this SELECT's FROM, including any trailing joins.
		if rc != nil && strings.HasPrefix(f.From, fromSubqueryPrefix) {
			for i := range rc.GroupClauses {
				rc.GroupClauses[i].Start += sb.Len() + len(fromSubqueryPrefix)
				rc.GroupClauses[i].End += sb.Len() + len(fromSubqueryPrefix)
			}
		}
		sb.WriteString(f.From)
	}

	if f.Where != "" {
		sb.WriteRune(sp)
		sb.WriteString(f.Where)
	}

	if f.GroupBy != "" {
		sb.WriteRune(sp)
		if len(f.selectAliases) > 0 {
			rc.GroupClauses = append(rc.GroupClauses, GroupClause{
				Name: "GROUP BY", Aliases: f.selectAliases, Start: sb.Len(), End: sb.Len() + len(f.GroupBy),
			})
		}
		sb.WriteString(f.GroupBy)
	}

	if f.Having != "" {
		sb.WriteRune(sp)
		if len(f.selectAliases) > 0 {
			rc.GroupClauses = append(rc.GroupClauses, GroupClause{
				Name: "HAVING", Aliases: f.selectAliases, Start: sb.Len(), End: sb.Len() + len(f.Having),
			})
		}
		sb.WriteString(f.Having)
	}

	if f.OrderBy != "" {
		sb.WriteRune(sp)
		sb.WriteString(f.OrderBy)
	}

	if f.Range != "" {
		sb.WriteRune(sp)
		sb.WriteString(f.Range)
	}

	return sb.String(), nil
}

const (
	singleQuote = '\''
	sp          = ' '
)

// renderSelectorNode renders a selector such as ".actor.first_name"
// or ".last_name".
func renderSelectorNode(rc *Context, node ast.Node) (string, error) {
	d := rc.Dialect
	if col, ok := node.(*ast.ColSelectorNode); ok && rc.ArgRef != nil && (rc.ColRefs == nil || inFuncArgs(node)) {
		if ref, err := rc.ArgRef(col); err != nil || ref != "" {
			return ref, err
		}
	}
	if col, ok := node.(*ast.ColSelectorNode); ok && rc.ColRefs != nil && !inFuncArgs(node) {
		if ref, ok := rc.ColRefs[col.ColName()]; ok && ref != "" {
			return ref, nil
		}
	}
	switch node := node.(type) {
	case *ast.ColSelectorNode, *ast.TblColSelectorNode:
		name, ok, err := subqueryColName(rc, node)
		if err != nil {
			return "", err
		}

		if ok {
			sc := rc.SubqueryCols
			// A selector without a table, in a query that joins a table to a
			// subquery whose columns are known, is the subquery's column,
			// whether or not the joined table has one of that name. Where
			// they aren't known, the only such selector names an alias of
			// the query's projection, as the window of "rownum():rn" does
			// for an order_by on rn.
			if _, qualified := node.(*ast.TblColSelectorNode); qualified || sc.Qualify || (sc.Joined && sc.Cols != nil) {
				return rc.FromName(sc.Alias) + "." + d.Enquote(name), nil
			}
			return d.Enquote(name), nil
		}

		if node, ok := node.(*ast.TblColSelectorNode); ok {
			return rc.FromName(node.TblName()) + "." + d.Enquote(node.ColName()), nil
		}
		colName := node.(*ast.ColSelectorNode).ColName()
		if sc := rc.SubqueryCols; sc != nil && sc.PreferAliases && !inFuncArgs(node) {
			if alias, ok := sc.Aliases[colName]; ok {
				// The outer query's result column, under the name it renders.
				return d.Enquote(alias), nil
			}
		}
		return d.Enquote(colName), nil
	default:
		return "", errz.Errorf(
			"expected selector node type, but got %T: %s",
			node,
			node.Text(),
		)
	}
}

// AppendSQL is a convenience function for building the SQL string.
// The main purpose is to ensure that there's always a consistent amount
// of whitespace. Thus, if existing has a space suffix and add has a
// space prefix, the returned string will only have one space. If add
// is the empty string or just whitespace, this function simply
// returns existing.
func AppendSQL(existing, add string) string {
	add = strings.TrimSpace(add)
	if add == "" {
		return existing
	}

	existing = strings.TrimSpace(existing)
	return existing + " " + add
}

// unquoteLiteral returns true if s is a double-quoted string, and also returns
// the value with the quotes stripped and JSON-style backslash escapes decoded
// (see grammar/SLQ.g4 STRING/ESC: \", \\, \/, \b, \f, \n, \r, \t, \uXXXX).
// An error is returned if the string is malformed.
func unquoteLiteral(s string) (val string, ok bool, err error) {
	hasPrefix := strings.HasPrefix(s, `"`)
	hasSuffix := strings.HasSuffix(s, `"`)

	if hasPrefix && hasSuffix {
		val, err = stringz.DecodeStringLiteralBody(s[1 : len(s)-1])
		if err != nil {
			return "", false, err
		}
		return val, true, nil
	}

	if hasPrefix != hasSuffix {
		return "", false, errz.Errorf("malformed literal: %s", s)
	}

	return s, false, nil
}

// FuncOverrideString returns a function that always returns s.
func FuncOverrideString(s string) func(*Context, *ast.FuncNode) (string, error) {
	return func(_ *Context, _ *ast.FuncNode) (string, error) {
		return s, nil
	}
}

// AggDecimalScale is the fractional scale applied when an aggregate result
// (e.g. sum()) is cast to a fixed-scale decimal type on dialects that require
// an explicit precision and scale. It must agree across those dialects so the
// same aggregate rounds identically wherever a fixed scale is used.
//
// A sum of values with more than AggDecimalScale fractional digits is rounded
// to this scale on those dialects. Postgres uses an unconstrained NUMERIC and
// is exact, so it is not subject to this rounding. See issue #839.
const AggDecimalScale = 6

// AggDecimalPrecision is the total precision paired with AggDecimalScale on
// dialects whose decimal type caps at 38 digits (ClickHouse, Oracle, SQL
// Server). MySQL uses its higher native cap (65) instead. With scale 6 this
// leaves 32 integer digits, so a sum whose integer part exceeds that overflows
// on those dialects (a query error); Postgres (unconstrained NUMERIC) and MySQL
// (precision 65) do not. See issue #839.
const AggDecimalPrecision = 38

// FuncOverrideCastResult returns a FunctionOverrides impl that renders fn with
// the default function renderer and wraps the whole result in
// CAST(... AS castType). Use it to coerce an aggregate's result to a portable
// type where the engine's aggregate is already non-truncating, e.g.
// CAST(avg(col) AS DOUBLE PRECISION) on Postgres. See issue #594.
func FuncOverrideCastResult(castType string) func(*Context, *ast.FuncNode) (string, error) {
	return func(rc *Context, fn *ast.FuncNode) (string, error) {
		inner, err := RenderFuncDefault(rc, fn)
		if err != nil {
			return "", err
		}
		return "CAST(" + inner + " AS " + castType + ")", nil
	}
}

// FuncOverrideCastOperand returns a FunctionOverrides impl that renders fn but
// wraps each operand in CAST(... AS castType), e.g. avg(CAST(col AS FLOAT)).
// Unlike FuncOverrideCastResult, this casts the operands, which is required
// where the engine would otherwise compute the aggregate in the operand's type:
// SQL Server's AVG over an integer column performs integer division and
// truncates, so a result cast comes too late. The function name is resolved
// through Renderer.FunctionNames, matching RenderFuncDefault. See issue #594.
//
// It is intended for single-operand aggregates such as avg() and sum(). It does
// not reproduce RenderFuncDefault's count/count_unique special-casing (the
// no-arg count(*) form, or count_unique becoming count(DISTINCT ...)), so it
// must not be registered for count or count_unique.
func FuncOverrideCastOperand(castType string) func(*Context, *ast.FuncNode) (string, error) {
	return func(rc *Context, fn *ast.FuncNode) (string, error) {
		fnName := strings.ToLower(fn.FuncName())
		if mapped, ok := rc.Renderer.FunctionNames[fnName]; ok {
			fnName = mapped
		}

		children := fn.Children()
		args := make([]string, len(children))
		for i, child := range children {
			s, err := RenderFuncArg(rc, child)
			if err != nil {
				return "", err
			}
			args[i] = "CAST(" + s + " AS " + castType + ")"
		}

		return fnName + "(" + strings.Join(args, ", ") + ")", nil
	}
}
