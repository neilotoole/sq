package render

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
)

func doExpr(rc *Context, expr *ast.ExprNode) (string, error) {
	if expr == nil {
		return "", nil
	}
	r := rc.Renderer

	// Parentheses around a lone null, as in (null) or ((null)), are dropped
	// wherever they appear. NULL is a single token, so they change nothing,
	// and dropping them lets .v == (null) render as IS NULL rather than
	// IS (NULL), which most databases reject.
	parens := expr.HasParens() && !isNull(rc, expr)

	var sb strings.Builder
	if parens {
		sb.WriteRune('(')
	}

	children := swapNullFirstComparison(rc, expr.Children())
	op := binaryOperator(children)
	notOp := unaryNotOperator(children)
	for i, child := range children {
		var val string
		var err error

		if i == 0 && notOp != "" {
			// Rendered with its operand: see renderNot.
			continue
		}

		if operand, ok := rc.Operands[child]; ok {
			if notOp != "" {
				operand = renderNot(rc, notOp, child, operand)
			}
			if i != 1 && isLogicalOperator(op) {
				operand = valueCondition(r, child, operand)
			}
			writeExprFragment(&sb, operand)
			continue
		}

		switch child := child.(type) {
		case *ast.TblColSelectorNode, *ast.ColSelectorNode:
			val, err = renderSelectorNode(rc, child)
		case *ast.OperatorNode:
			val, err = r.Operator(rc, child)
		case *ast.ArgNode:
			val, err = doArg(rc, child)
		case *ast.ExprNode:
			val, err = r.Expr(rc, child)
		case *ast.LiteralNode:
			val, err = r.Literal(rc, child)
		case *ast.FuncNode:
			val, err = r.Function(rc, child)
		default:
			// REVISIT: Should log a warning here?
			// Shouldn't happen? Need to investigate.
			val = child.Text()
		}
		if err != nil {
			return "", err
		}

		if notOp != "" {
			val = renderNot(rc, notOp, child, val)
		}

		if i == 1 && isUnaryOperator(children[0]) &&
			(startsWithSign(val) || isBareNot(child) || isMatchFunc(unwrapBare(child))) {
			// The operand of a unary operator itself starts with a sign, as
			// in `- -.v`. Oracle rejects consecutive signs ("- -x" and "--x"
			// alike), so parenthesize the operand: "-(-x)". The same goes for
			// `-~.v`: Postgres reads "-~" as a single operator. And
			// `-contains(.v, "x")` renders as a comparison, which binds looser
			// than the sign.
			val = "(" + val + ")"
		}

		if i != 1 && operandNeedsParens(op, child) {
			// Databases disagree on how some operators group, so the
			// operand keeps the AST's grouping in parentheses. See
			// operandNeedsParens.
			val = "(" + val + ")"
		}

		if i != 1 && isMultiplicativeOperator(op) && startsWithSign(val) {
			// An operand of *, / or % starts with a sign, as in
			// .a % -100 * 10 or -.a * 2. SQL Server binds a sign looser than
			// *, / and %, so it reads a % -100*10 as a % -(100*10), which
			// returns a different value, and -a*2 as -(a*2), which can
			// overflow where (-a)*2 doesn't. Parenthesize the operand:
			// a % (-100)*10 and (-a)*2.
			val = "(" + val + ")"
		}

		if i != 1 && isLogicalOperator(op) {
			val = valueCondition(r, child, val)
		}

		writeExprFragment(&sb, val)
	}

	if parens {
		sb.WriteRune(')')
	}

	if r.PredicateValue != nil && hasPredicateOperator(children) {
		if value := predicateValueExpr(expr); value != nil {
			nullTest := (op == "==" || op == "!=") && isNull(rc, children[2])
			return r.PredicateValue(value, sb.String(), nullTest, predicateValueDepth(expr))
		}
	}

	switch expr.Parent().(type) {
	case *ast.WhereNode, *ast.HavingNode, *ast.JoinNode:
		return valueCondition(r, expr, sb.String()), nil
	default:
		return sb.String(), nil
	}
}

// valueCondition returns val, the rendered node, as a predicate, if node is a
// value and the database needs a predicate for a condition. See
// Renderer.ValueCondition.
func valueCondition(r *Renderer, node ast.Node, val string) string {
	if r.ValueCondition == nil || isPredicate(node) {
		return val
	}
	switch leaf := unwrapExpr(node).(type) {
	case *ast.FuncNode:
		if leaf.IsProprietary() {
			// It may be a predicate already, such as _not(.a == 1).
			return val
		}
	case *ast.ExprNode:
		// It has an operator, as in .a + 1. If the user parenthesized it, it
		// already renders in parentheses.
		if expr, ok := unwrapBare(node).(*ast.ExprNode); ok && !expr.HasParens() {
			val = "(" + val + ")"
		}
	}
	return r.ValueCondition(val)
}

// predicateValueExpr reports whether node, a predicate, is used as a value. If
// it is, it returns node, or the outermost of the expressions that hold only
// node, such as parentheses. Otherwise it returns nil: WHERE, HAVING, JOIN ON
// and logical operators take predicates as-is.
func predicateValueExpr(node ast.Node) ast.Node {
	for {
		switch parent := node.Parent().(type) {
		case *ast.ExprElementNode, *ast.FuncNode:
			return node
		case *ast.SegmentNode, *ast.GroupByNode:
			// A function can be a result column or a group_by term directly.
			return node
		case *ast.ExprNode:
			if len(parent.Children()) == 1 {
				node = parent
				continue
			}
			if isLogicalOperator(binaryOperator(parent.Children())) || unaryNotOperator(parent.Children()) == "!" {
				return nil
			}
			return node
		default:
			return nil
		}
	}
}

// predicateValueDepth returns 1 plus the number of predicates enclosing node
// that are themselves used as values.
func predicateValueDepth(node ast.Node) int {
	depth := 1
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if e, ok := parent.(*ast.ExprNode); ok &&
			hasPredicateOperator(e.Children()) && predicateValueExpr(e) != nil {
			depth++
		}
	}
	return depth
}

// hasPredicateOperator reports whether children, the children of an expression,
// have an operator whose result is a predicate: a comparison, &&, || or !.
func hasPredicateOperator(children []ast.Node) bool {
	op := binaryOperator(children)
	return isComparisonOperator(op) || isLogicalOperator(op) || unaryNotOperator(children) == "!"
}

// swapNullFirstComparison returns children with the operands swapped if
// children is a comparison of null with something else, null first, as in
// null == .x, or $v == .x where $v is null. Otherwise it returns children
// unchanged. The comparison renders as IS NULL (see doOperator), and SQL
// accepts that only after its operand: "x" IS NULL, not NULL IS "x".
func swapNullFirstComparison(rc *Context, children []ast.Node) []ast.Node {
	if len(children) != 3 {
		return children
	}
	op, ok := children[1].(*ast.OperatorNode)
	if !ok || (op.Text() != "==" && op.Text() != "!=") {
		return children
	}
	if !isNull(rc, children[0]) || isNull(rc, children[2]) {
		return children
	}
	return []ast.Node{children[2], children[1], children[0]}
}

// binaryOperator returns the operator of children, the children of an
// expression, if they are a binary expression: an operand, an operator, and
// an operand. Otherwise it returns "".
func binaryOperator(children []ast.Node) string {
	if len(children) != 3 {
		return ""
	}
	op, ok := children[1].(*ast.OperatorNode)
	if !ok {
		return ""
	}
	return op.Text()
}

// unaryNotOperator returns "~" or "!" if children, the children of an
// expression, are that unary operator and its operand. Otherwise it returns "".
func unaryNotOperator(children []ast.Node) string {
	if len(children) != 2 {
		return ""
	}
	op, ok := children[0].(*ast.OperatorNode)
	if !ok || (op.Text() != "~" && op.Text() != "!") {
		return ""
	}
	return op.Text()
}

// isBareNot reports whether node is a `~x` or `!x` expression that the user
// didn't parenthesize.
func isBareNot(node ast.Node) bool {
	expr, ok := node.(*ast.ExprNode)
	return ok && !expr.HasParens() && unaryNotOperator(expr.Children()) != ""
}

// renderNot returns the SQL for the unary operator op, "~" or "!", applied to
// operand, which renders as val.
func renderNot(rc *Context, op string, operand ast.Node, val string) string {
	if op == "~" {
		if isMatchFunc(unwrapBare(operand)) {
			// It renders as a comparison, which binds looser than ~.
			val = "(" + val + ")"
		}
		return rc.Renderer.BitwiseNot(val)
	}

	// The operand is in parentheses, so that NOT applies to all of it. If the
	// user parenthesized it, as in !(.a == 1), it already is. Parentheses
	// around null don't render: see doExpr.
	if expr, ok := operand.(*ast.ExprNode); !ok || !expr.HasParens() || isNull(rc, expr) {
		val = "(" + val + ")"
	}
	return rc.Renderer.LogicalNot(val, isPredicate(operand))
}

// doBitwiseNot is the default Renderer.BitwiseNot.
func doBitwiseNot(operand string) string {
	if startsWithSign(operand) || strings.HasPrefix(operand, "~") || strings.HasPrefix(operand, "NOT ") {
		// Postgres reads "~-" and "~~" as a single operator.
		operand = "(" + operand + ")"
	}
	return "~" + operand
}

// doLogicalNot is the default Renderer.LogicalNot.
func doLogicalNot(operand string, _ bool) string {
	return "NOT " + operand
}

// LogicalNotValueEqualsZero is a Renderer.LogicalNot for a database that applies
// NOT only to a predicate, such as SQL Server, or Oracle before 23ai. A value,
// such as a bit column, is compared with 0 instead.
func LogicalNotValueEqualsZero(operand string, isPredicate bool) string {
	if isPredicate {
		return doLogicalNot(operand, isPredicate)
	}
	return operand + " = 0"
}

// isPredicate reports whether node renders as a SQL predicate, such as a
// comparison, rather than as a value, such as a column.
func isPredicate(node ast.Node) bool {
	switch node := unwrapExpr(node).(type) {
	case *ast.ExprNode:
		children := node.Children()
		if unaryNotOperator(children) == "!" {
			return true
		}
		op := binaryOperator(children)
		return isComparisonOperator(op) || isLogicalOperator(op)
	case *ast.FuncNode:
		return isMatchFunc(node)
	}
	return false
}

// unwrapBare removes the expressions that hold only node, up to one that the
// user parenthesized, which renders its own parentheses.
func unwrapBare(node ast.Node) ast.Node {
	for {
		expr, ok := node.(*ast.ExprNode)
		if !ok || expr.HasParens() || len(expr.Children()) != 1 {
			return node
		}
		node = expr.Children()[0]
	}
}

// isMatchFunc reports whether node is a call of contains, like, or a similar
// function. Most databases render them as a comparison, such as
// "a" LIKE '%x%'.
func isMatchFunc(node ast.Node) bool {
	fn, ok := node.(*ast.FuncNode)
	if !ok {
		return false
	}
	switch strings.ToLower(fn.FuncName()) {
	case ast.FuncNameContains, ast.FuncNameStartsWith, ast.FuncNameEndsWith,
		ast.FuncNameIContains, ast.FuncNameIStartsWith, ast.FuncNameIEndsWith,
		ast.FuncNameLike, ast.FuncNameILike:
		return true
	default:
		return false
	}
}

// operandNeedsParens reports whether child, an operand of the binary operator
// op, must render in parentheses to keep the grouping SLQ parsed. The renderer
// emits expressions flat, so the database's precedence decides how flat SQL
// groups, and databases disagree on these cases:
//
//   - A comparison whose operand is a comparison, as in .a == 1 < 2. MySQL,
//     MariaDB and ClickHouse group a = 1 < 2 as (a = 1) < 2, and DuckDB,
//     Postgres, SQL Server and Oracle reject it. See #1659.
//   - A bitwise operator whose operand is an arithmetic or bitwise expression,
//     as in .a & 6 << 1 or .a & 1 + 2. MySQL and MariaDB bind << and >>
//     tighter than &. SQL Server puts <<, >> and & at the level of + and -,
//     grouped left to right. SLQ puts <<, >> and & together, below + and -.
//   - A comparison whose operand is a bitwise expression, as in .a & 4 == 4.
//     The databases that have the bitwise operators agree on this one, but
//     C binds == tighter than &, so it's a common trap and gets parentheses
//     too.
//   - An operator other than && and || whose operand is ~x or !x, as in
//     ~.a + 1 or !.a == .b. SLQ binds ~ and ! tightest. Postgres and DuckDB
//     bind ~ looser than +, and every database binds NOT looser than =.
//   - An operator other than && and || whose operand is contains, like, or a
//     similar function, as in true == contains(.a, "x"). Most databases render
//     these as a comparison. SQLite and ClickHouse group true = "a" LIKE '%x%'
//     as (true = "a") LIKE '%x%', and Oracle and BigQuery reject it.
//
// An operand that the user already parenthesized keeps those parentheses and
// gets no more.
func operandNeedsParens(op string, child ast.Node) bool {
	child = unwrapBare(child)
	if isMatchFunc(child) {
		return op != "" && !isLogicalOperator(op)
	}
	expr, ok := child.(*ast.ExprNode)
	if !ok || expr.HasParens() {
		return false
	}
	if isBareNot(expr) {
		return op != "" && !isLogicalOperator(op)
	}
	childOp := binaryOperator(expr.Children())
	switch {
	case isComparisonOperator(op):
		return isComparisonOperator(childOp) || isBitwiseOperator(childOp)
	case isBitwiseOperator(op):
		return isArithmeticOperator(childOp) || isBitwiseOperator(childOp)
	default:
		return false
	}
}

// isComparisonOperator reports whether op is a binary comparison operator.
func isComparisonOperator(op string) bool {
	switch op {
	case "==", "!=", "<", "<=", ">", ">=":
		return true
	default:
		return false
	}
}

// isLogicalOperator reports whether op is && or ||.
func isLogicalOperator(op string) bool {
	return op == "&&" || op == "||"
}

// isBitwiseOperator reports whether op is a binary bitwise operator.
func isBitwiseOperator(op string) bool {
	switch op {
	case "<<", ">>", "&":
		return true
	default:
		return false
	}
}

// isMultiplicativeOperator reports whether op is *, / or %.
func isMultiplicativeOperator(op string) bool {
	return op == "*" || op == "/" || op == "%"
}

// isArithmeticOperator reports whether op is a binary arithmetic operator.
func isArithmeticOperator(op string) bool {
	switch op {
	case "*", "/", "%", "+", "-":
		return true
	default:
		return false
	}
}

// writeExprFragment appends fragment to sb. Expression fragments are joined
// without whitespace, so a "-" operator followed by a negative operand, such
// as the SLQ `.v - -1`, would render "--", which starts a SQL line comment and
// silently drops the rest of the statement. When sb ends with "-" and fragment
// starts with "-", writeExprFragment separates them with a space. See #1530.
func writeExprFragment(sb *strings.Builder, fragment string) {
	if strings.HasPrefix(fragment, "-") && strings.HasSuffix(sb.String(), "-") {
		sb.WriteRune(' ')
	}
	sb.WriteString(fragment)
}

// isUnaryOperator reports whether node, the first child of an expression, is
// unary minus or plus. A binary operator is never an expression's first child.
// See unaryNotOperator for ~ and !.
func isUnaryOperator(node ast.Node) bool {
	op, ok := node.(*ast.OperatorNode)
	return ok && (op.Text() == "-" || op.Text() == "+")
}

// startsWithSign reports whether the rendered SQL fragment starts with "-"
// or "+".
func startsWithSign(fragment string) bool {
	return strings.HasPrefix(fragment, "-") || strings.HasPrefix(fragment, "+")
}
