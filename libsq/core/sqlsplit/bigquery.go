package sqlsplit

import "strings"

// BigQuery returns the rules for BigQuery's GoogleSQL. A raw string such as r'a\'b'
// needs no rule, because a backslash keeps a quote from ending that too.
func BigQuery() *Rules {
	return &Rules{
		NewBlock:            func() BlockTracker { return &bigqueryTracker{} },
		ExtraSpace:          isBigQuerySpace,
		BacktickQuotes:      true,
		BackslashInBacktick: true,
		BackslashEscapes:    true,
		TripleQuotes:        true,
		HashComments:        true,
		CREndsComment:       true,
		OnlyQueryAfterWith:  true,
	}
}

// isBigQuerySpace implements Rules.ExtraSpace.
func isBigQuerySpace(r rune) bool {
	switch r {
	case '\b', '\v', '\u00a0', '\u1680', '\u180e', '\u202f', '\u205f', '\u3000':
		return true
	default:
		return r >= '\u2000' && r <= '\u200a'
	}
}

var _ BlockTracker = (*bigqueryTracker)(nil)

// bigqueryTracker implements BlockTracker for BigQuery. The statements with semicolons
// in them are:
//
//	BEGIN a; b; EXCEPTION WHEN ERROR THEN c; END
//	IF a THEN b; ELSEIF c THEN d; ELSE e; END IF
//	CASE a WHEN 1 THEN b; ELSE c; END CASE
//	LOOP a; END LOOP
//	WHILE a DO b; END WHILE
//	REPEAT a; UNTIL b END REPEAT
//	FOR a IN (SELECT 1) DO b; END FOR
//	CREATE [OR REPLACE] PROCEDURE ... BEGIN a; b; END
//
// All but the last can have a label, as in "a: LOOP b; END LOOP a". "BEGIN" and "BEGIN
// TRANSACTION" aren't blocks.
//
// CASE, ELSE, END, FOR, IF, THEN and WHEN are reserved, so they're names only after a dot.
// The other keywords, such as BEGIN and DO, can be the name of a variable or a label. So
// they're keywords only where a statement can start and, for DO, after an expression.
type bigqueryTracker struct {
	// prev is the previous token, in upper case.
	prev string

	// construct is what the statement is, if it can have semicolons in it.
	construct string

	// term is the keyword that ends the expression, if state is bigqueryExpr: THEN or DO.
	term string

	// depth is the number of constructs that have no END yet. For a REPEAT, UNTIL counts
	// as the END, because that isn't where a statement can start.
	depth int

	// depthBefore is what depth was before prev, if isLabel.
	depthBefore int

	// parens is the depth of nested parentheses, if state is bigqueryExpr or
	// bigqueryProcedure.
	parens int

	// cases is the number of CASE expressions that have no END yet, if state is
	// bigqueryExpr.
	cases int

	state bigqueryState

	// isExprStart is true if the expression has no tokens yet, if state is bigqueryExpr.
	isExprStart bool

	// isLabel is true if prev is where a statement can start, so that it's a label if a
	// colon follows, even if it looks like a keyword.
	isLabel bool

	// afterDot is true if prev is the dot of a path such as "a.b", and not of "1.".
	afterDot bool
}

// bigqueryState is what a bigqueryTracker expects next.
type bigqueryState int

const (
	bigqueryStart       bigqueryState = iota // The start of a statement.
	bigqueryRest                             // The rest of a statement, up to its semicolon.
	bigqueryTransaction                      // What follows BEGIN TRANSACTION, or a label of that name.
	bigqueryCreate                           // What follows CREATE.
	bigqueryProcedure                        // What follows CREATE PROCEDURE, up to its block.
	bigqueryExpr                             // An expression, up to bigqueryTracker.term.
)

// Token implements BlockTracker.
func (t *bigqueryTracker) Token(tok string) {
	tok = strings.ToUpper(tok)
	defer func() {
		t.afterDot = tok == "." && (t.prev == "" || t.prev[0] < '0' || t.prev[0] > '9')
		t.prev = tok
	}()

	if tok == ":" && t.isLabel {
		t.depth, t.state, t.isLabel = t.depthBefore, bigqueryStart, false
		return
	}
	t.isLabel = false
	if t.state == bigqueryTransaction || (tok == ";" && t.atBegin()) {
		t.depth-- // It's not a block after all.
		t.state = bigqueryRest
	}
	if tok == ";" {
		t.state = bigqueryStart
		return
	}

	switch t.state {
	case bigqueryStart:
		t.start(tok)
	case bigqueryCreate:
		switch tok {
		case "OR", "REPLACE":
		case "PROCEDURE":
			t.state, t.parens = bigqueryProcedure, 0
		default:
			t.state = bigqueryRest
		}
	case bigqueryProcedure:
		// CREATE PROCEDURE a.b(c INT64) [WITH CONNECTION d.e] [OPTIONS (...)] BEGIN ...
		switch {
		case tok == "(":
			t.parens++
		case tok == ")":
			t.parens--
		case tok == "BEGIN" && t.parens == 0 && !isAnyOf(t.prev, "PROCEDURE", "EXISTS", "CONNECTION", ".", "-"):
			t.open("CREATE PROCEDURE")
			t.state = bigqueryStart
		}
	case bigqueryExpr:
		t.expr(tok)
	case bigqueryRest, bigqueryTransaction:
	}
}

// start is Token for the first token of a statement, or for one that can come before it.
func (t *bigqueryTracker) start(tok string) {
	afterBegin := t.atBegin()
	t.depthBefore, t.isLabel, t.state = t.depth, true, bigqueryRest

	switch tok {
	case "BEGIN", "LOOP", "REPEAT":
		t.open(tok)
		t.state = bigqueryStart
	case "IF", "CASE":
		t.open(tok)
		t.startExpr("THEN")
	case "WHILE", "FOR":
		t.open(tok)
		t.startExpr("DO")
	case "CREATE":
		t.state = bigqueryCreate
	case "TRANSACTION":
		if afterBegin {
			t.state = bigqueryTransaction
		}
	case "ELSEIF", "WHEN", "EXCEPTION": // As in "EXCEPTION WHEN ERROR THEN".
		if t.depth > 0 {
			t.startExpr("THEN")
		}
	case "ELSE":
		t.state = bigqueryStart
	case "UNTIL", "END":
		t.depth = max(t.depth-1, 0)
	}
}

// atBegin returns true if the previous token is the BEGIN of a block, or of a transaction.
func (t *bigqueryTracker) atBegin() bool {
	return t.state == bigqueryStart && t.prev == "BEGIN"
}

// open is called for the first keyword of a construct.
func (t *bigqueryTracker) open(construct string) {
	if t.depth == 0 {
		t.construct = construct
	}
	t.depth++
}

func (t *bigqueryTracker) startExpr(term string) {
	t.state, t.term, t.parens, t.cases, t.isExprStart = bigqueryExpr, term, 0, 0, true
}

// expr is Token for the expression that ends with the keyword term.
func (t *bigqueryTracker) expr(tok string) {
	switch {
	case t.afterDot:
		// It's a name.
	case tok == "(":
		t.parens++
	case tok == ")":
		t.parens--
	case t.parens > 0:
	case tok == "CASE":
		t.cases++
	case tok == "END":
		t.cases--
	case tok == t.term && t.cases <= 0 && (tok != "DO" || t.afterOperand()):
		t.state = bigqueryStart
	}
	t.isExprStart = false
}

// afterOperand returns true if the previous token can be the last one of an expression. If
// not, a DO is the name of a variable, as in "WHILE a AND do DO".
func (t *bigqueryTracker) afterOperand() bool {
	if t.isExprStart {
		return false
	}
	switch t.prev {
	// These are reserved.
	case "AND", "BETWEEN", "DISTINCT", "ESCAPE", "FROM", "IN", "INTERVAL", "IS", "LIKE", "NOT", "OR":
		return false
	case ".": // As in "1.".
		return true
	default:
		return isWordByte(t.prev[0]) || isAnyOf(t.prev[:1], "'", `"`, "`", ")", "]", "?")
	}
}

// Ends implements BlockTracker.
func (t *bigqueryTracker) Ends() bool {
	return t.depth == 0 || (t.depth == 1 && (t.state == bigqueryTransaction || t.atBegin()))
}

// Construct implements BlockTracker.
func (t *bigqueryTracker) Construct() string { return t.construct }
