package ast

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/testh/tu"
)

// collectAliases returns every non-empty alias attached to a result-column,
// table, expression, or function node in ast.
func collectAliases(ast *AST) []string {
	var aliases []string
	add := func(s string) {
		if s != "" {
			aliases = append(aliases, s)
		}
	}
	for _, n := range FindNodes[*ColSelectorNode](ast) {
		add(n.Alias())
	}
	for _, n := range FindNodes[*TblColSelectorNode](ast) {
		add(n.Alias())
	}
	for _, n := range FindNodes[*TblSelectorNode](ast) {
		add(n.Alias())
	}
	// Join target tables hang off JoinNode.Table() rather than being tree
	// children, so they aren't reached by the TblSelectorNode walk above.
	for _, n := range FindNodes[*JoinNode](ast) {
		if tbl := n.Table(); tbl != nil {
			add(tbl.Alias())
		}
	}
	for _, n := range FindNodes[*ExprElementNode](ast) {
		add(n.Alias())
	}
	for _, n := range FindNodes[*FuncNode](ast) {
		add(n.Alias())
	}
	return aliases
}

// TestAlias_ReservedWordApplied verifies that an alias which is a reserved
// word (the ALIAS_RESERVED token, e.g. ":count") is applied as the alias,
// not silently dropped, in every alias position. See issue #646.
func TestAlias_ReservedWordApplied(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		in   string
	}{
		{"col-selector", `@sakila | .actor | .first_name:count`},
		{"tbl-selector-multiseg", `@sakila | .actor:count | .first_name`},
		{"handle-table", `@sakila.actor:count | .first_name`},
		{"join-table", `@sakila | .actor | join(.film_actor:count, .actor.actor_id == .film_actor.actor_id)`},
		{"expr-element", `@sakila | .actor | (1+2):count`},
		{"func", `@sakila | .actor | sum(.actor_id):count`},
		// count is special-cased in the grammar (VisitCountFunc) and was the
		// original motivation for the removed reserved-word hack, so cover
		// both the bare and parenthesized forms explicitly.
		{"func-count-bare", `@sakila | .actor | count:count`},
		{"func-count-paren", `@sakila | .actor | count(.first_name):count`},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.name), func(t *testing.T) {
			t.Parallel()

			log := lgt.New(t)
			ast, err := Parse(log, tc.in)
			require.NoError(t, err)
			// Exact match, not Contains: every test query carries exactly one
			// alias (the one under test), so asserting the whole slice equals
			// ["count"] catches a dropped alias (empty slice), the previously
			// observed expr mangling (e.g. "(1+2):count"), and the count()
			// default-alias tautology (a bare count defaults its alias to
			// "count", which a presence check would not distinguish).
			require.Equal(t, []string{"count"}, collectAliases(ast),
				"%q should be the only alias, exactly %q", tc.in, "count")
		})
	}
}

// TestAlias_CountKeywords verifies that the count keywords, count and
// count_unique, are applied as an alias both right after the colon
// (ALIAS_RESERVED, ":count_unique") and after whitespace (aliasKeyword,
// ": count_unique"), in every alias position.
func TestAlias_CountKeywords(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in   string
		want string
	}{
		{in: `@sakila | .actor | .first_name:count_unique`, want: "count_unique"},
		{in: `@sakila | .actor | .first_name: count_unique`, want: "count_unique"},
		{in: `@sakila | .actor | .first_name : count_unique`, want: "count_unique"},
		{in: `@sakila | .actor | .first_name: count`, want: "count"},
		{in: `@sakila | .actor: count | .first_name`, want: "count"},
		{in: `@sakila.actor: count_unique | .first_name`, want: "count_unique"},
		{in: `@sakila | .actor | (1+2): count_unique`, want: "count_unique"},
		{in: `@sakila | .actor | sum(.actor_id): count`, want: "count"},
		{in: `@sakila | .actor | count: count_unique`, want: "count_unique"},
		{in: `@sakila | .actor | count(*): count_unique`, want: "count_unique"},
		{in: `@sakila | .actor | count_unique(.first_name): count`, want: "count"},
		{in: `@sakila | .actor | count_unique(.first_name):count_unique`, want: "count_unique"},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			t.Parallel()

			ast, err := Parse(lgt.New(t), tc.in)
			require.NoError(t, err)
			require.Equal(t, []string{tc.want}, collectAliases(ast))
		})
	}
}

// TestAlias_ArgRejected verifies that an argument reference used as an alias
// (the ARG token, e.g. ":$x") is rejected with an error rather than silently
// dropped or applied as a literal "$x" column. See issue #646.
func TestAlias_ArgRejected(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		in   string
	}{
		{"col-selector", `@sakila | .actor | .first_name:$x`},
		{"tbl-selector-multiseg", `@sakila | .actor:$x | .first_name`},
		{"handle-table", `@sakila.actor:$x | .first_name`},
		{"join-table", `@sakila | .actor | join(.film_actor:$x, .actor.actor_id == .film_actor.actor_id)`},
		{"expr-element", `@sakila | .actor | (1+2):$x`},
		{"func", `@sakila | .actor | sum(.actor_id):$x`},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.name), func(t *testing.T) {
			t.Parallel()

			log := lgt.New(t)
			_, err := Parse(log, tc.in)
			require.Error(t, err, "arg alias should be rejected for %q", tc.in)
		})
	}
}

// TestAlias_QuotedUnescaped verifies that quoted aliases and unaliased string
// expression aliases decode SLQ backslash escapes instead of keeping raw
// backslashes. See issue #1487.
func TestAlias_QuotedUnescaped(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		in   string
		want string
	}{
		{"col-selector", `@sakila | .actor | .first_name:"a\"b"`, `a"b`},
		{"col-selector-backslash", `@sakila | .actor | .first_name:"c\\d"`, `c\d`},
		{"tbl-selector-multiseg", `@sakila | .actor:"t\"1" | .first_name`, `t"1`},
		{"handle-table", `@sakila.actor:"t\\1" | .first_name`, `t\1`},
		{"join-table", `@sakila | .actor | join(.film_actor:"fa\"1", .actor.actor_id == .film_actor.actor_id)`, `fa"1`},
		{"expr-explicit-alias", `@sakila | .actor | (1+2):"a\tb"`, "a\tb"},
		{"func", `@sakila | .actor | sum(.actor_id):"\u0061\"b"`, `a"b`},
		{"expr-string-literal-default-alias", `@sakila | .actor | "a\"b"`, `a"b`},
		{"expr-string-literal-underscore-kept", `@sakila | .actor | "_a\"b"`, `_a"b`},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.name), func(t *testing.T) {
			t.Parallel()

			log := lgt.New(t)
			ast, err := Parse(log, tc.in)
			require.NoError(t, err)
			require.Equal(t, []string{tc.want}, collectAliases(ast))
		})
	}
}
