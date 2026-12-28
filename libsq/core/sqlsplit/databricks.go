package sqlsplit

import "strings"

// Databricks returns the rules for Databricks. The lexer of its SQL warehouses is
// that of Apache Spark, in SqlBaseLexer.g4, except that it has more statements.
func Databricks() *Rules {
	return &Rules{
		NewBlock:                  func() BlockTracker { return &databricksTracker{} },
		ExtraSpace:                isDatabricksSpace,
		BacktickQuotes:            true,
		BackslashEscapes:          true,
		RawStrings:                true,
		DollarQuotes:              true,
		NoDollarWords:             true,
		NestedComments:            true,
		CREndsComment:             true,
		BackslashContinuesComment: true,
	}
}

// isDatabricksSpace implements Rules.ExtraSpace.
func isDatabricksSpace(r rune) bool {
	switch r {
	case '\v', '\u00a0', '\u1680', '\u2028', '\u202f', '\u205f', '\u3000':
		return true
	default:
		return r >= '\u2000' && r <= '\u200a'
	}
}

var _ BlockTracker = (*databricksTracker)(nil)

// databricksTracker implements BlockTracker for Databricks. The statements with
// semicolons in them are:
//
//	BEGIN [[NOT] ATOMIC] a; b; END
//	CREATE [OR REPLACE] PROCEDURE ... [AS] BEGIN a; b; END
//
// The statements in such a block can have statements of their own, as IF has, and so
// can the action of a handler. "BEGIN TRANSACTION" and "BEGIN WORK" aren't blocks.
//
// None of the keywords are reserved: each can also be the name of a column, a variable
// or a label. So what matters is where one is. BEGIN and END are keywords only where a
// statement can start. That's always so for the END of a block, IF, CASE, WHILE, FOR or
// LOOP, because the statement before it ends with a semicolon. THEN and DO are keywords
// only in a statement that needs one, and after a complete expression.
type databricksTracker struct {
	// prev is the previous token, in upper case.
	prev string

	// construct is what the statement is, if it has a block, or else empty.
	construct string

	// open has one byte for each construct that has no END yet, from the outermost:
	// 'R' for a REPEAT, whose END isn't where a statement can start, and 'B' for any
	// other.
	open string

	// openBefore is what open was before prev, if isLabel.
	openBefore string

	// term is the keyword that ends the expression, if state is databricksExpr: THEN
	// or DO.
	term string

	expr databricksExprTracker

	// parens is the depth of nested parentheses, if state is databricksProcedure.
	parens int

	state databricksState

	// isLabel is true if prev is where a statement can start, so that it's a label if a
	// colon follows, even if it looks like a keyword.
	isLabel bool
}

// databricksState is what a databricksTracker expects next.
type databricksState int

const (
	databricksStart       databricksState = iota // The start of a statement.
	databricksRest                               // The rest of a statement, up to its semicolon.
	databricksTransaction                        // What follows BEGIN TRANSACTION, or a label of that name.
	databricksCreate                             // What follows CREATE.
	databricksProcedure                          // What follows CREATE PROCEDURE, up to its block.
	databricksExpr                               // An expression, up to databricksTracker.term.
	databricksDeclare                            // What follows DECLARE.
	databricksCondition                          // A condition of a handler.
	databricksAction                             // A comma and another condition, or the handler's action.
)

// Token implements BlockTracker.
func (t *databricksTracker) Token(tok string) {
	tok = strings.ToUpper(tok)
	defer func() { t.prev = tok }()

	if tok == ":" && t.isLabel {
		t.open, t.state, t.isLabel = t.openBefore, databricksStart, false
		return
	}
	t.isLabel = false
	if t.state == databricksTransaction {
		t.pop() // It's not a block after all.
		t.state = databricksRest
	}
	if tok == ";" {
		t.state = databricksStart
		return
	}

	switch t.state {
	case databricksStart:
		t.start(tok)
	case databricksCreate:
		switch tok {
		case "OR", "REPLACE":
		case "PROCEDURE":
			t.state, t.parens = databricksProcedure, 0
		default:
			t.state = databricksRest
		}
	case databricksProcedure:
		switch {
		case tok == "(":
			t.parens++
		case tok == ")":
			t.parens--
		case tok == "BEGIN" && t.parens == 0 && !isAnyOf(t.prev, "PROCEDURE", "EXISTS", "."):
			t.begin("CREATE PROCEDURE")
		}
	case databricksExpr:
		if t.expr.token(tok, t.prev, t.term) {
			t.state = databricksStart
		}
	case databricksDeclare:
		// DECLARE {EXIT | CONTINUE} HANDLER FOR condition [, ...] action
		switch {
		case isAnyOf(tok, "EXIT", "CONTINUE") && t.prev == "DECLARE",
			tok == "HANDLER" && isAnyOf(t.prev, "EXIT", "CONTINUE"):
		case tok == "FOR" && t.prev == "HANDLER":
			t.state = databricksCondition
		default:
			t.state = databricksRest
		}
	case databricksCondition:
		// NOT FOUND, SQLSTATE [VALUE] 'a', or a name
		switch {
		case t.prev == "NOT" && tok != "FOUND", t.prev == "SQLSTATE" && tok != "VALUE" && !strings.ContainsAny(tok, "'\"$"):
			t.action(tok) // The previous token is a name.
		case t.prev == "NOT" || (tok != "NOT" && tok != "SQLSTATE" && (tok != "VALUE" || t.prev != "SQLSTATE")):
			t.state = databricksAction
		}
	case databricksAction:
		t.action(tok)
	case databricksRest, databricksTransaction:
	}
}

// start is Token for the first token of a statement, or for one that can come before it.
func (t *databricksTracker) start(tok string) {
	isTop := t.open == ""
	t.openBefore, t.isLabel, t.state = t.open, !isTop, databricksRest

	switch tok {
	case "BEGIN":
		t.begin("BEGIN")
		return
	case "CREATE":
		t.state = databricksCreate
		return
	case "EXPLAIN", "EXTENDED", "CODEGEN", "COST", "FORMATTED":
		if isTop {
			t.state = databricksStart
		}
		return
	}
	if isTop {
		return // The others are only statements in a block.
	}

	switch tok {
	case "NOT", "ATOMIC":
		if isAnyOf(t.prev, "BEGIN", "NOT") {
			t.state = databricksStart
		}
	case "TRANSACTION", "WORK":
		if t.prev == "BEGIN" {
			t.state = databricksTransaction
		}
	case "DECLARE":
		t.state = databricksDeclare
	case "IF", "CASE":
		t.open += "B"
		t.startExpr("THEN")
	case "ELSEIF", "WHEN":
		t.startExpr("THEN")
	case "WHILE", "FOR":
		t.open += "B"
		t.startExpr("DO")
	case "LOOP":
		t.open += "B"
		t.state = databricksStart
	case "REPEAT":
		t.open += "R"
		t.state = databricksStart
	case "ELSE":
		t.state = databricksStart
	case "UNTIL": // UNTIL condition END REPEAT
		if strings.HasSuffix(t.open, "R") {
			t.pop()
		}
	case "END":
		t.pop()
	}
}

// action is Token for what comes after a condition of a handler.
func (t *databricksTracker) action(tok string) {
	if tok == "," {
		t.state = databricksCondition
		return
	}
	t.start(tok)
}

// begin is called for the BEGIN of a block. Arg construct is for the outermost one.
func (t *databricksTracker) begin(construct string) {
	if t.open == "" {
		t.construct = construct
	}
	t.openBefore, t.isLabel = t.open, true
	t.open += "B"
	t.state = databricksStart
}

func (t *databricksTracker) pop() { t.open = t.open[:len(t.open)-1] }

func (t *databricksTracker) startExpr(term string) {
	t.state, t.term, t.expr = databricksExpr, term, databricksExprTracker{}
}

// Ends implements BlockTracker.
func (t *databricksTracker) Ends() bool {
	switch len(t.open) {
	case 0:
		return true
	case 1:
		// "BEGIN;" isn't valid, but it's not a block either.
		return t.state == databricksTransaction || (t.state == databricksStart && t.prev == "BEGIN")
	default:
		return false
	}
}

// Construct implements BlockTracker.
func (t *databricksTracker) Construct() string { return t.construct }

// databricksExprTracker finds the THEN or DO that ends an expression, or the query of a
// FOR. The expression can have CASE expressions, and the keywords can be names in it, as
// in "CASE WHEN end IS NULL THEN 1 ELSE end END". A word is a name if an operand has to
// come next. What's in parentheses doesn't matter.
type databricksExprTracker struct {
	// parens is the depth of nested parentheses.
	parens int

	// cases is the number of CASE expressions that have no END yet.
	cases int

	// afterOperand is true if the previous token ends an operand.
	afterOperand bool

	// afterPrefix is true if the previous token is a CASE or NOT where an operand has to
	// come. It's a name if an operator follows.
	afterPrefix bool

	// nextIsName is true if the next token is a name, as after "AS" or ".".
	nextIsName bool
}

// token returns true if tok is the keyword term, and ends the expression. Arg prev is
// the token before it. All are in upper case.
func (e *databricksExprTracker) token(tok, prev, term string) bool {
	if e.afterPrefix {
		e.afterPrefix = false
		if e.afterOperand = isDatabricksInfix(tok); !e.afterOperand && prev == "CASE" {
			e.cases++
		}
	}
	switch {
	case tok == "(":
		e.parens++
		return false
	case tok == ")":
		e.parens--
		e.afterOperand, e.nextIsName = true, false
		return false
	case e.parens > 0:
		return false
	case tok == "." && prev[0] >= '0' && prev[0] <= '9':
		e.afterOperand = true // It's the end of "1.".
		return false
	case tok == "." || tok == ":":
		e.nextIsName = true // As in "a.b", "a:b" or "a::b".
		return false
	case e.nextIsName:
		e.nextIsName = false
		if prev != "AS" || !isAnyOf(tok, "SELECT", "WITH", "VALUES", "FROM", "TABLE") {
			e.afterOperand = true
			return false
		}
	}

	switch tok {
	case "AS":
		e.nextIsName, e.afterOperand = e.afterOperand, !e.afterOperand
	case term:
		if e.afterOperand && e.cases == 0 {
			return true
		}
		e.afterOperand = !e.afterOperand
	case "CASE", "NOT":
		e.afterPrefix, e.afterOperand = !e.afterOperand, e.afterOperand && tok == "CASE"
	case "WHEN":
		e.afterOperand = !e.afterOperand && prev != "CASE"
	case "THEN", "ELSE":
		e.afterOperand = !e.afterOperand
	case "END":
		if e.afterOperand && e.cases > 0 {
			e.cases--
		}
		e.afterOperand = true
	case "SELECT", "DISTINCT", "BY":
		e.afterOperand = false
	default:
		switch {
		case isDatabricksInfix(tok) && isWordByte(tok[0]):
			// It's a name if an operand has to come next, except as in "a IS NOT IN b".
			e.afterOperand = !e.afterOperand && !isAnyOf(prev, "NOT", "IS", "DISTINCT")
		default:
			e.afterOperand = isWordByte(tok[0]) || isAnyOf(tok[:1], "'", `"`, "`", "$", "]", "}", "?")
		}
	}
	return false
}

// isDatabricksInfix returns true if tok, which is in upper case, can only come after an
// operand. The signs, which can also come before one, aren't included.
func isDatabricksInfix(tok string) bool {
	return isAnyOf(tok, "=", "<", ">", "!", "*", "/", "%", "&", "|", "^", ",", ".", ":", "[", ")", "AND", "OR", "IS", "IN",
		"LIKE", "ILIKE", "RLIKE", "REGEXP", "BETWEEN", "ESCAPE", "DIV", "COLLATE", "AS", "THEN", "DO", "ELSE", "END",
		"FROM", "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "UNION", "EXCEPT", "INTERSECT")
}
