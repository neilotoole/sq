package ast

import (
	"strings"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

const (
	FuncNameAvg         = "avg"
	FuncNameCount       = "count"
	FuncNameCountUnique = "count_unique"
	FuncNameMax         = "max"
	FuncNameMin         = "min"
	FuncNameSchema      = "schema"
	FuncNameCatalog     = "catalog"
	FuncNameSum         = "sum"
	FuncNameRowNum      = "rownum"
	FuncNameContains    = "contains"
	FuncNameStartsWith  = "startswith"
	FuncNameEndsWith    = "endswith"
	FuncNameIContains   = "icontains"
	FuncNameIStartsWith = "istartswith"
	FuncNameIEndsWith   = "iendswith"
	FuncNameLike        = "like"
	FuncNameILike       = "ilike"
)

var (
	_ Node         = (*FuncNode)(nil)
	_ ResultColumn = (*FuncNode)(nil)
)

// FuncClass describes which rows a function reads.
type FuncClass uint8

const (
	FuncScalar FuncClass = iota
	FuncAggregate
	FuncWindow
)

// FuncNode models a function. For example, "COUNT()".
type FuncNode struct {
	fnName string
	alias  string
	baseNode
	proprietary bool
	class       FuncClass
}

// resultColumn implements ast.ResultColumn.
//
// REVISIT: should ast.FuncNode implement ast.ResultColumn?
func (fn *FuncNode) resultColumn() {
}

// FuncName returns the function name.
func (fn *FuncNode) FuncName() string {
	return fn.fnName
}

// FuncClassOf returns the class of a lower-case SLQ function name. The
// planner resolves proprietary calls against the target SQL dialect.
func FuncClassOf(name string) FuncClass {
	switch name {
	case FuncNameAvg, FuncNameCount, FuncNameCountUnique, FuncNameMax, FuncNameMin, FuncNameSum:
		return FuncAggregate
	case FuncNameRowNum:
		return FuncWindow
	default:
		return FuncScalar
	}
}

// Class returns the function's class for query planning.
func (fn *FuncNode) Class() FuncClass { return fn.class }

// Classify applies the target driver's rules to a proprietary call.
// A nil classifier restores the class assigned by the parser.
func (fn *FuncNode) Classify(classify func(name string, argc int) FuncClass) {
	if !fn.proprietary {
		return
	}
	name := strings.ToLower(fn.fnName)
	if classify == nil {
		fn.class = FuncClassOf(name)
		return
	}
	fn.class = classify(name, len(fn.Children()))
}

// IsAggregate reports whether fn computes one value per group.
func (fn *FuncNode) IsAggregate() bool { return fn.class == FuncAggregate }

// IsRowNum matches the rownum() renderer, including _ROWNUM().
func (fn *FuncNode) IsRowNum() bool { return strings.EqualFold(fn.fnName, FuncNameRowNum) }

// IsDirectProjection reports whether fn is the whole result expression.
// Parentheses around the function are transparent.
func (fn *FuncNode) IsDirectProjection() bool {
	for parent := fn.Parent(); parent != nil; parent = parent.Parent() {
		switch parent := parent.(type) {
		case *SegmentNode, *ExprElementNode:
			return true
		case *ExprNode:
			if len(parent.Children()) != 1 {
				return false
			}
		default:
			return false
		}
	}
	return false
}

// HasFunc returns true if node, or any of its descendants, is a function
// for which match returns true.
func HasFunc(node Node, match func(fn *FuncNode) bool) bool {
	var found bool
	_ = NewWalker(node).AddVisitor(typeFuncNode, func(_ *Walker, n Node) error {
		if fn, ok := n.(*FuncNode); ok && match(fn) {
			found = true
		}
		return nil
	}).Walk()
	return found
}

// IsProprietary returns true if this is a DB-proprietary function, as
// opposed to a portable function. For example, SQLite has
// a "strftime" function. In the SLQ, this is referenced
// as "_strftime": SLQ uses the underscore to indicate a proprietary
// function.
func (fn *FuncNode) IsProprietary() bool {
	return fn.proprietary
}

// String returns a log/debug-friendly representation.
func (fn *FuncNode) String() string {
	str := nodeString(fn)
	if fn.alias != "" {
		str += ":" + fn.alias
	}
	return str
}

// Text implements ResultColumn.
func (fn *FuncNode) Text() string {
	return fn.ctx.GetText()
}

// Alias implements ResultColumn.
func (fn *FuncNode) Alias() string {
	return fn.alias
}

// SetChildren implements Node.
func (fn *FuncNode) SetChildren(children []Node) error {
	fn.doSetChildren(children)
	return nil
}

// AddChild implements Node.
func (fn *FuncNode) AddChild(child Node) error {
	// TODO: add check for valid FuncNode child types
	fn.addChild(child)
	return child.SetParent(fn)
}

// VisitFuncName implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitFuncName(_ *slq.FuncNameContext) any {
	// no-op
	return nil
}

// VisitFuncElement implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitFuncElement(ctx *slq.FuncElementContext) any {
	childCount := ctx.GetChildCount()
	if childCount == 0 || childCount > 2 {
		return errorf("parser: invalid function: expected 1 or 2 children, but got %d: %v",
			childCount, ctx.GetText())
	}

	// e.g. count(*)
	child1 := ctx.GetChild(0)
	fnCtx, ok := child1.(*slq.FuncContext)
	if !ok {
		return errorf("expected first child to be %T but was %T: %v", fnCtx, child1, ctx.GetText())
	}

	if err := v.VisitFunc(fnCtx); err != nil {
		return err
	}

	// Check if there's an alias
	if childCount == 2 {
		child2 := ctx.GetChild(1)
		aliasCtx, ok := child2.(*slq.AliasContext)
		if !ok {
			return errorf("expected second child to be %T but was %T: %v", aliasCtx, child2, ctx.GetText())
		}

		// VisitAlias will expect v.cur to be a FuncNode.
		lastNode := nodeLastChild(v.cur)
		fnNode, ok := lastNode.(*FuncNode)
		if !ok {
			return errorf("expected %T but got %T: %v", fnNode, lastNode, ctx.GetText())
		}

		return v.using(fnNode, func() any {
			return v.VisitAlias(aliasCtx)
		})
	}

	return nil
}

// VisitFunc implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitFunc(ctx *slq.FuncContext) any {
	node := &FuncNode{fnName: ctx.FuncName().GetText()}
	if node.fnName[0] == '_' {
		node.fnName = node.fnName[1:]
		node.proprietary = true
	}
	node.class = FuncClassOf(strings.ToLower(node.fnName))

	node.ctx = ctx
	node.text = ctx.GetText()
	if err := node.SetParent(v.cur); err != nil {
		return err
	}

	if err := v.using(node, func() any {
		return v.VisitChildren(ctx)
	}); err != nil {
		return err
	}

	if node.alias == "" {
		node.alias = ctx.GetText()
		node.alias = strings.TrimPrefix(node.alias, "_")
	}

	return v.cur.AddChild(node)
}

// VisitCountFunc implements antlr.ParseTreeVisitor.
// Although the "count" and "count_unique" funcs have special handling in the
// grammar (because count has a no-arg form, e.g. ".actor | count"), a
// regular FuncNode is inserted into the AST.
func (v *parseTreeVisitor) VisitCountFunc(ctx *slq.CountFuncContext) any {
	var selCtx slq.ISelectorContext
	if call := ctx.CountCall(); call != nil {
		selCtx = call.Selector()
	}
	return v.addCountNode(ctx, selCtx, ctx.Alias())
}

// VisitCountCall implements antlr.ParseTreeVisitor. It handles a count or
// count_unique call that is an operand of an expression.
func (v *parseTreeVisitor) VisitCountCall(ctx *slq.CountCallContext) any {
	return v.addCountNode(ctx, ctx.Selector(), nil)
}

// addCountNode adds the FuncNode for count or count_unique. Only the selector
// and the alias are visited, so that the '*' of count(*) doesn't become an
// operator node: count(*) is the same FuncNode as count().
func (v *parseTreeVisitor) addCountNode(ctx antlr.ParserRuleContext,
	selCtx slq.ISelectorContext, aliasCtx slq.IAliasContext,
) any {
	node := &FuncNode{fnName: ctx.GetStart().GetText(), class: FuncAggregate}
	node.ctx = ctx
	node.text = ctx.GetText()

	if err := v.cur.AddChild(node); err != nil {
		return err
	}

	if err := v.using(node, func() any {
		if selCtx != nil {
			if err := v.Visit(selCtx); err != nil {
				return err
			}
		}
		if aliasCtx != nil {
			return v.Visit(aliasCtx)
		}
		return nil
	}); err != nil {
		return err
	}

	if aliasCtx == nil {
		switch {
		case node.fnName == FuncNameCountUnique:
			// Name the column after the SLQ, as for other funcs, e.g.
			// "count_unique(.first_name)".
			node.alias = ctx.GetText()
		case len(node.Children()) == 0:
			// If there's no children, and no alias, we explicitly set the
			// alias to "count".
			node.alias = "count"
		}
	}

	return nil
}
