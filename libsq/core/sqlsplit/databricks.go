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
// The statements in such a block can be blocks too, and so can the body of a
// handler. "BEGIN TRANSACTION" and "BEGIN WORK" aren't blocks.
//
// Both BEGIN and END can be names, even without quotes, as in "SELECT 1 AS end". So
// they're keywords only where a statement can start. That's always so for the END of
// a block, because each statement in it ends with a semicolon. The END of a CASE
// expression is never there.
type databricksTracker struct {
	// prev is the previous token, in upper case.
	prev string

	// construct is what the statement is, if it has a block, or else empty.
	construct string

	// blocks is the number of blocks that have no END yet.
	blocks int

	// parens is the depth of nested parentheses.
	parens int

	// cases is the number of CASE expressions that have no END yet.
	cases int

	state databricksState

	// atStart is true if a statement of a block can start with the next token.
	atStart bool

	// afterLabel is true if prev is where a statement can start, so that it's a label
	// if a colon follows.
	afterLabel bool

	// inHandler is true in a "DECLARE ... HANDLER FOR ..." whose body hasn't started.
	inHandler bool

	// afterEnd is true if prev is the END of a block or, if the next token says so, of
	// another statement, as in "END IF".
	afterEnd bool
}

// databricksState is how much of a statement's start a databricksTracker has seen.
type databricksState int

const (
	databricksStart  databricksState = iota
	databricksBegin                  // BEGIN, which may start a block.
	databricksCreate                 // CREATE [OR REPLACE] [TEMPORARY].
	databricksHeader                 // CREATE PROCEDURE, up to the block.
	databricksBlock
	databricksOther // It has no block.
)

// Token implements BlockTracker.
func (t *databricksTracker) Token(tok string) {
	tok = strings.ToUpper(tok)
	defer func() { t.prev = tok }()

	switch t.state {
	case databricksStart:
		switch tok {
		case "BEGIN":
			t.state = databricksBegin
		case "CREATE":
			t.state = databricksCreate
		default:
			t.state = databricksOther
		}
	case databricksBegin:
		if tok == "TRANSACTION" || tok == "WORK" {
			t.state = databricksOther
			return
		}
		t.construct = "BEGIN"
		t.startBlock()
		t.blockToken(tok)
	case databricksCreate:
		switch tok {
		case "OR", "REPLACE", "TEMPORARY", "TEMP":
		case "PROCEDURE":
			t.state = databricksHeader
		default:
			t.state = databricksOther
		}
	case databricksHeader:
		t.countParens(tok)
		if tok == "BEGIN" && t.parens == 0 && !isAnyOf(t.prev, "PROCEDURE", "EXISTS", ".") {
			t.construct = "CREATE PROCEDURE"
			t.startBlock()
		}
	case databricksBlock:
		t.blockToken(tok)
	case databricksOther:
	}
}

// startBlock is called for the BEGIN of a block.
func (t *databricksTracker) startBlock() {
	t.state = databricksBlock
	t.blocks++
	t.startStmt()
}

// startStmt is called if a statement can start with the next token.
func (t *databricksTracker) startStmt() {
	t.atStart, t.afterLabel, t.inHandler, t.cases, t.parens = true, false, false, 0, 0
}

func (t *databricksTracker) countParens(tok string) {
	switch tok {
	case "(":
		t.parens++
	case ")":
		t.parens--
	}
}

// blockToken is Token for a token in a block. Arg tok is in upper case.
func (t *databricksTracker) blockToken(tok string) {
	if t.afterEnd {
		t.afterEnd = false
		if !isAnyOf(tok, "IF", "CASE", "WHILE", "FOR", "LOOP", "REPEAT") {
			t.blocks--
		}
	}
	atStart, afterLabel := t.atStart, t.afterLabel
	t.atStart, t.afterLabel = false, false
	t.countParens(tok)

	switch {
	case tok == ";":
		t.startStmt()
	case tok == ":" && afterLabel:
		t.startStmt()
	case atStart && (tok == "NOT" || tok == "ATOMIC") && isAnyOf(t.prev, "BEGIN", "NOT"):
		t.atStart = true
	case atStart && tok == "BEGIN":
		t.startBlock()
	case atStart && tok == "END":
		t.afterEnd = true
	case atStart && isAnyOf(tok, "LOOP", "REPEAT", "ELSE"):
		t.startStmt()
		t.afterLabel = true // It can also be a name.
	case atStart:
		t.afterLabel = true
	case t.inHandler && tok == "BEGIN" && t.parens == 0:
		t.startBlock()
	case tok == "HANDLER" && isAnyOf(t.prev, "EXIT", "CONTINUE"):
		t.inHandler = true
	case tok == "CASE" && t.prev != "." && t.prev != "AS":
		t.cases++
	case tok == "END" && t.cases > 0:
		t.cases--
	case t.cases == 0 && t.parens == 0 && isAnyOf(tok, "THEN", "ELSE", "DO"):
		t.startStmt()
	}
}

// Ends implements BlockTracker.
func (t *databricksTracker) Ends() bool {
	return t.blocks == 0 || (t.blocks == 1 && t.afterEnd)
}

// Construct implements BlockTracker.
func (t *databricksTracker) Construct() string { return t.construct }
