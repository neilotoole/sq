package sqlsplit

// Cassandra returns the rules for Cassandra's language, CQL.
func Cassandra() *Rules {
	return &Rules{
		NewBlock:      func() BlockTracker { return &cassandraTracker{} },
		CREndsComment: true,
		DollarQuotes:  true,
		NoDollarTags:  true,
		SlashComments: true,
	}
}

var _ BlockTracker = (*cassandraTracker)(nil)

// cassandraTracker implements BlockTracker for Cassandra. The only statement with
// semicolons in it is a batch, as in "BEGIN BATCH INSERT ...; APPLY BATCH". They're
// optional there. APPLY can only be a keyword, unless it's quoted.
type cassandraTracker struct {
	// prev and last are the last two tokens. They're set only for a batch.
	prev, last string

	state cassandraState
}

// cassandraState is how much of BEGIN [UNLOGGED|COUNTER] BATCH a cassandraTracker
// has seen.
type cassandraState int

const (
	cassandraStart cassandraState = iota
	cassandraBegin
	cassandraBatch
	cassandraOther // Not a batch.
)

// Token implements BlockTracker.
func (t *cassandraTracker) Token(tok string) {
	switch {
	case t.state == cassandraBatch:
		t.prev, t.last = t.last, tok
	case t.state == cassandraStart && isAnyOf(tok, "BEGIN"):
		t.state = cassandraBegin
	case t.state == cassandraBegin && isAnyOf(tok, "UNLOGGED", "COUNTER"):
	case t.state == cassandraBegin && isAnyOf(tok, "BATCH"):
		t.state = cassandraBatch
	default:
		t.state = cassandraOther
	}
}

// Ends implements BlockTracker.
func (t *cassandraTracker) Ends() bool {
	return t.state != cassandraBatch || (isAnyOf(t.prev, "APPLY") && isAnyOf(t.last, "BATCH"))
}

// Construct implements BlockTracker.
func (t *cassandraTracker) Construct() string { return "BEGIN BATCH" }
