// Package tablefq holds the [T] type, the name of a table in SQL, of the form
// CATALOG.SCHEMA.NAME. It lives in its own package so the type can carry a terse
// name ([tablefq.T]) at the many call sites that reference it.
package tablefq

import (
	"strings"

	"github.com/neilotoole/sq/libsq/core/stringz"
)

// T is the name of a table in SQL, of the form CATALOG.SCHEMA.NAME, e.g.
// "sakila"."public"."actor". An empty Catalog or Schema is left out of the SQL, and
// the database finds the table as it normally would.
//
// A table's name as the user gave it is a string. For a query of the source that
// has the table, only driver.Grip.QualifyTable turns that into a T, because it
// knows the source's overrides. For a table's copy in a scratch database, use
// [New]. To change a table, also pass the T from [New] to the driver of the open
// source, which adds any overrides that it has to.
//
// T is comparable: because all fields are strings, two T values can be
// compared with ==, and T can be used as a map key.
//
// The fields form a hierarchy: a [T] with a Catalog is expected to also have
// a Schema. Constructing a T with Catalog set but Schema empty is a malformed
// state; see [T.Render] for how it is handled.
type T struct {
	// Catalog is the database, e.g. "sakila".
	Catalog string

	// Schema is the namespace, e.g. "public".
	Schema string

	// Table is the table name, e.g. "actor".
	Table string
}

// String returns a default representation of t using stringz.DoubleQuote
// for the components. Use T.Render to control the output format.
func (t T) String() string {
	return t.Render(stringz.DoubleQuote)
}

// Render renders t using quoteFn, e.g. stringz.DoubleQuote. An empty Catalog
// or Schema is omitted, so a T with only Table set renders as just the quoted
// table name. The Table component is always rendered, even when empty: a
// zero-value T renders as the quoted empty string.
//
// Render assumes the hierarchy invariant (a Catalog implies a Schema). A
// malformed T with Catalog set but Schema empty renders as CATALOG.NAME,
// which most dialects would read as SCHEMA.NAME; callers must not construct
// that state.
func (t T) Render(quoteFn func(s string) string) string {
	sb := strings.Builder{}
	if t.Catalog != "" {
		sb.WriteString(quoteFn(t.Catalog))
		sb.WriteRune('.')
	}
	if t.Schema != "" {
		sb.WriteString(quoteFn(t.Schema))
		sb.WriteRune('.')
	}
	sb.WriteString(quoteFn(t.Table))
	return sb.String()
}

// New returns a new tablefq.T with the given T.Table value,
// and empty T.Catalog and T.Schema values. To construct a fully-qualified
// name, use a struct literal: tablefq.T{Catalog: c, Schema: s, Table: t}.
func New(tbl string) T {
	return T{Table: tbl}
}
