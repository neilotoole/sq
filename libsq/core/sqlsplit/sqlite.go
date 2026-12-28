package sqlsplit

import "strings"

// SQLite returns the rules for SQLite.
func SQLite() *Rules {
	return &Rules{
		NewBlock:       func() BlockTracker { return &sqliteTracker{} },
		BacktickQuotes: true,
		BracketQuotes:  true,
		DotCommands:    true,
	}
}

var _ BlockTracker = (*sqliteTracker)(nil)

// sqliteTracker implements BlockTracker for SQLite. The only statement with
// semicolons in it is CREATE TRIGGER. Like SQLite's own sqlite3_complete, the
// tracker ends one only at the tokens ";" "END" ";". That's enough to tell the
// END of the trigger from that of a CASE, which never follows a semicolon.
type sqliteTracker struct {
	// prev and last are the last two tokens. They're set only for a trigger.
	prev, last string

	state sqliteState
}

// sqliteState is how much of [EXPLAIN [QUERY PLAN]] CREATE [TEMP|TEMPORARY]
// TRIGGER a sqliteTracker has seen.
type sqliteState int

const (
	sqliteStart sqliteState = iota
	sqliteExplain
	sqliteCreate
	sqliteTrigger
	sqliteOther // Not a trigger.
)

// Token implements BlockTracker.
func (t *sqliteTracker) Token(tok string) {
	if t.state == sqliteTrigger {
		t.prev, t.last = t.last, tok
		return
	}
	if t.state == sqliteOther {
		return
	}

	is := func(words ...string) bool {
		for _, word := range words {
			if strings.EqualFold(tok, word) {
				return true
			}
		}
		return false
	}

	switch {
	case t.state == sqliteStart && is("EXPLAIN"):
		t.state = sqliteExplain
	case t.state == sqliteExplain && is("QUERY", "PLAN"):
	case t.state != sqliteCreate && is("CREATE"):
		t.state = sqliteCreate
	case t.state == sqliteCreate && is("TEMP", "TEMPORARY"):
	case t.state == sqliteCreate && is("TRIGGER"):
		t.state = sqliteTrigger
	default:
		t.state = sqliteOther
	}
}

// Ends implements BlockTracker.
func (t *sqliteTracker) Ends() bool {
	return t.state != sqliteTrigger || (t.prev == ";" && strings.EqualFold(t.last, "END"))
}

// Construct implements BlockTracker.
func (t *sqliteTracker) Construct() string { return "CREATE TRIGGER" }
