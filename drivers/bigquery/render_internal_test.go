package bigquery

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// newRenderContext returns a context with the BigQuery renderer.
func newRenderContext() *render.Context {
	return &render.Context{
		Renderer:  newRenderer(),
		Dialect:   dialect.Dialect{Enquote: enquote, Ops: dialect.DefaultOps()},
		Fragments: &render.Fragments{},
	}
}

// resultCols returns the result columns in the last segment of slq.
func resultCols(t *testing.T, slq string) []ast.ResultColumn {
	t.Helper()
	a, err := ast.Parse(lg.Discard(), slq)
	require.NoError(t, err)
	segs := a.Segments()
	var cols []ast.ResultColumn
	for _, node := range segs[len(segs)-1].Children() {
		col, ok := node.(ast.ResultColumn)
		require.True(t, ok, "%T", node)
		cols = append(cols, col)
	}
	return cols
}

// renderExpr renders expr, an SLQ expression, without its alias.
func renderExpr(t *testing.T, expr string) string {
	t.Helper()
	cols := resultCols(t, ".t | "+expr)
	require.Len(t, cols, 1)
	got, err := render.ColExpr(newRenderContext(), cols[0])
	require.NoError(t, err)
	return got
}

func TestQuoteString(t *testing.T) {
	testCases := []struct{ in, want string }{
		{"", `''`},
		{"it's", `'it\'s'`},
		{`a\b`, `'a\\b'`},
		{`\'`, `'\\\''`},
		{"a\nb\r\nc", `'a\nb\r\nc'`},
		{"a\x00b", `'a\x00b'`},
		{`say "hi"`, `'say "hi"'`},
		{"tab\t€ `x`", "'tab\t€ `x`'"},
	}
	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, quoteString(tc.in))
		})
	}
}

func TestRenderer(t *testing.T) {
	testCases := []struct{ slq, want string }{
		{`sum(.x)`, "CAST(sum(`x`) AS BIGNUMERIC)"},
		{`avg(.x)`, "CAST(avg(`x`) AS FLOAT64)"},
		{`_avg(.x)`, "avg(`x`)"},
		{`_sum(.x)`, "sum(`x`)"},
		{`count_unique(.x)`, "count(DISTINCT `x`)"},
		{`schema()`, "@sq_dataset"},
		{`catalog()`, "@sq_project"},
		{`_upper("it's")`, `upper('it\'s')`},
		{`like(.x, "a%\\")`, "`x` LIKE 'a%\\\\'"},
		{`ilike(.x, "a%")`, "LOWER(`x`) LIKE LOWER('a%')"},
	}
	for _, tc := range testCases {
		t.Run(tc.slq, func(t *testing.T) {
			require.Equal(t, tc.want, renderExpr(t, tc.slq))
		})
	}
}

func TestRenderer_Strings(t *testing.T) {
	testCases := []struct{ slq, want string }{
		{`contains(.x, "a")`, "STRPOS(`x`, 'a') > 0"},
		{`startswith(.x, "a")`, "STARTS_WITH(`x`, 'a')"},
		{`endswith(.x, "a")`, "ENDS_WITH(`x`, 'a')"},
		{`icontains(.x, "A")`, "STRPOS(LOWER(`x`), LOWER('A')) > 0"},
		{`istartswith(.x, "A")`, "STARTS_WITH(LOWER(`x`), LOWER('A'))"},
		{`iendswith(.x, "A")`, "ENDS_WITH(LOWER(`x`), LOWER('A'))"},

		// These aren't patterns.
		{`contains(.x, "50%_|\\")`, "STRPOS(`x`, '50%_|\\\\') > 0"},

		// Every text contains the empty string, but NULL gives NULL.
		{`contains(.x, "")`, "LENGTH(`x`) >= 0"},
		{`startswith(.x, "")`, "LENGTH(`x`) >= 0"},
		{`endswith(.x, "")`, "LENGTH(`x`) >= 0"},
		{`icontains(.x, "")`, "LENGTH(`x`) >= 0"},
		{`istartswith(.x, "")`, "LENGTH(`x`) >= 0"},
		{`iendswith(.x, "")`, "LENGTH(`x`) >= 0"},

		// In BigQuery, comparisons don't associate: a > 0 = b is an error.
		{`contains(.x, "a") == false`, "(STRPOS(`x`, 'a') > 0) = false"},
		{`true != icontains(.x, "a")`, "true != (STRPOS(LOWER(`x`), LOWER('a')) > 0)"},
		{`startswith(.x, "") == true`, "(LENGTH(`x`) >= 0) = true"},
		{`like(.x, "a%") == false`, "(`x` LIKE 'a%') = false"},
		{`ilike(.x, "a%") == null`, "(LOWER(`x`) LIKE LOWER('a%')) IS NULL"},
		{`-contains(.x, "a")`, "-(STRPOS(`x`, 'a') > 0)"},
		{`~contains(.x, "a")`, "~(STRPOS(`x`, 'a') > 0)"},
		{`+startswith(.x, "")`, "+(LENGTH(`x`) >= 0)"},
		{`(contains(.x, "a")) == false`, "(STRPOS(`x`, 'a') > 0) = false"},
		{`contains(.x, "a") && .y == 1`, "STRPOS(`x`, 'a') > 0 AND `y` = 1"},
	}
	for _, tc := range testCases {
		t.Run(tc.slq, func(t *testing.T) {
			got := renderExpr(t, tc.slq)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, "ESCAPE")
		})
	}

	t.Run("bad_args", func(t *testing.T) {
		for _, name := range []string{"contains", "startswith", "endswith", "icontains", "istartswith", "iendswith"} {
			_, err := render.ColExpr(newRenderContext(), resultCols(t, ".t | "+name+"(.x, .y)")[0])
			require.ErrorContains(t, err, name+"() second argument must be a quoted string or a variable, got: .y")
		}
	})
}

func TestRenderer_Alias(t *testing.T) {
	rc := newRenderContext()
	got, err := rc.Renderer.SelectCols(rc, resultCols(t, `.t | .x, .y:"é (b)", sum(.x):total`))
	require.NoError(t, err)
	require.Equal(t, "`x`, `y` AS `ǃǃé ǃ28bǃ29`, CAST(sum(`x`) AS BIGNUMERIC) AS `total`", got)
}

func TestRenderer_LongAlias(t *testing.T) {
	selectCols := func(t *testing.T, alias string, renamed map[int]string) error {
		t.Helper()
		rc := newRenderContext()
		rc.ColAliases = renamed
		_, err := rc.Renderer.SelectCols(rc, resultCols(t, `.t | .x, sum(.amount):"`+alias+`"`))
		return err
	}

	// The limit counts characters: each é is two bytes.
	require.NoError(t, selectCols(t, strings.Repeat("é", maxNameLen), nil))
	err := selectCols(t, strings.Repeat("é", maxNameLen+1), nil)
	require.ErrorContains(t, err, "sum(.amount)")
	require.ErrorContains(t, err, "301")
	require.ErrorContains(t, err, "300")

	// "(" becomes three characters, and the marker is two.
	require.NoError(t, selectCols(t, "("+strings.Repeat("a", maxNameLen-5), nil))
	err = selectCols(t, "("+strings.Repeat("a", maxNameLen-4), nil)
	require.ErrorContains(t, err, "sum(.amount)")

	// The alias that a subquery's column is renamed to replaces its own.
	long := strings.Repeat("a", maxNameLen+1)
	require.NoError(t, selectCols(t, long, map[int]string{1: "short"}))
	require.ErrorContains(t, selectCols(t, "short", map[int]string{1: long}), "sum(.amount)")
}
