package output

// SQLPayload is the structured form of a --render-sql result: enough
// information to either eyeball the SQL or round-trip it back into a
// future render. Consumed by SQLWriter implementations and produced by
// the slq command's --render-sql path.
type SQLPayload struct {
	// Args holds the query's --arg and --argjson variables, if any. Each
	// value is a string, a json.Number, a bool, or nil for null.
	// Values are already substituted into SQL; Args is reported so
	// consumers can re-render later with different values.
	Args map[string]any `json:"args,omitempty" yaml:"args,omitempty"`

	// SLQ is the input SLQ query (post-preprocessing).
	SLQ string `json:"slq" yaml:"slq"`

	// SQL is the rendered SQL query that would be executed.
	SQL string `json:"sql" yaml:"sql"`

	// Dialect is the lower-case dialect / driver-type name
	// (e.g. "postgres", "sqlite3", "mysql") that SQL was rendered for.
	Dialect string `json:"dialect" yaml:"dialect"`

	// Sources is the [SQLSources] describing where the SQL would
	// execute (Target) and which user-named handles the SLQ
	// references (Inputs).
	Sources SQLSources `json:"sources" yaml:"sources"`

	// Reads holds the queries that read the input tables, for a source that
	// can't execute SQL itself, such as Cassandra. SQL executes over the rows
	// that they return.
	Reads []SQLRead `json:"reads,omitempty" yaml:"reads,omitempty"`
}

// SQLRead is a query that reads an input table of a --render-sql payload.
type SQLRead struct {
	// Source is the handle of the source that the query would execute on.
	Source string `json:"source" yaml:"source"`

	// SQL is the query, in the source's own language.
	SQL string `json:"sql" yaml:"sql"`
}

// SQLSources groups the source handles involved in a --render-sql
// payload, distinguishing where the rendered SQL would execute
// (Target) from the user-named inputs the SLQ references (Inputs).
type SQLSources struct {
	// Target is the handle of the source the rendered SQL would be
	// executed against. For single-source queries this is the user
	// source itself. For cross-source queries it is the synthetic
	// join DB's handle (typically "@join_…"), distinct from any of
	// the inputs in Inputs. That's also so for a query on one source that
	// can't execute the SQL itself: see SQLPayload.Reads.
	Target string `json:"target" yaml:"target"`

	// Inputs is the set of input source handles referenced by the
	// SLQ. For single-source queries it has one element equal to
	// Target. For cross-source queries it lists the user sources
	// whose data would be staged into the join DB named by Target.
	Inputs []string `json:"inputs" yaml:"inputs"`
}

// SQLWriter writes an SQLPayload in some format-specific
// representation: plain SQL text, a JSON/YAML object, etc. Used by
// the slq command's --render-sql path.
type SQLWriter interface {
	// Render writes p to the writer's output. It is expected to be
	// called exactly once per invocation.
	Render(p SQLPayload) error
}
