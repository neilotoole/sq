package sqlsplit

import "strings"

// Postgres returns the rules for Postgres. They're for the default value of
// standard_conforming_strings, which is on: a backslash is an escape only in a
// string with an E before it.
func Postgres() *Rules {
	return &Rules{
		NewBlock:          func() BlockTracker { return &postgresTracker{} },
		ExtraSpace:        func(r rune) bool { return r == '\v' },
		DollarQuotes:      true,
		EscapeStrings:     true,
		ContinuedStrings:  true,
		NestedComments:    true,
		CREndsComment:     true,
		BackslashCommands: true,
		CopyData:          true,
	}
}

var _ BlockTracker = (*postgresTracker)(nil)

// postgresTracker implements BlockTracker for Postgres. Most function bodies are
// strings. The statements with semicolons outside quotes are:
//
//	CREATE [OR REPLACE] {FUNCTION|PROCEDURE} ... BEGIN ATOMIC a; b; END
//	CREATE [OR REPLACE] RULE ... DO (a; b)
type postgresTracker struct {
	// prev is the previous token.
	prev string

	// construct is "CREATE FUNCTION", "CREATE PROCEDURE" or "CREATE RULE", or
	// empty for any other statement.
	construct string

	// parens is the depth of nested parentheses.
	parens int

	// blocks is the number of BEGIN ATOMIC and CASE that have no END yet.
	blocks int

	// known is true once it's known whether there's a construct.
	known bool
}

// Token implements BlockTracker.
func (t *postgresTracker) Token(tok string) {
	defer func() { t.prev = tok }()

	if !t.known {
		switch word := strings.ToUpper(tok); word {
		case "CREATE":
			t.known = t.prev != ""
		case "OR", "REPLACE":
			t.known = t.prev == ""
		case "FUNCTION", "PROCEDURE", "RULE":
			t.known = true
			if t.prev != "" {
				t.construct = "CREATE " + word
			}
		default:
			t.known = true
		}
		return
	}
	if t.construct == "" {
		return
	}

	switch {
	case tok == "(":
		t.parens++
	case tok == ")":
		t.parens--
	case t.parens > 0 || t.construct == "CREATE RULE":
	case t.blocks == 0:
		if strings.EqualFold(t.prev, "BEGIN") && strings.EqualFold(tok, "ATOMIC") {
			t.blocks = 1
		}
	case strings.EqualFold(t.prev, "AS"), t.prev == ".":
		// It's a name, as in "SELECT 1 AS end".
	case strings.EqualFold(tok, "CASE"):
		t.blocks++
	case strings.EqualFold(tok, "END"):
		t.blocks--
	}
}

// Ends implements BlockTracker.
func (t *postgresTracker) Ends() bool {
	return t.blocks == 0 && (t.parens <= 0 || t.construct != "CREATE RULE")
}

// Construct implements BlockTracker.
func (t *postgresTracker) Construct() string { return t.construct }
