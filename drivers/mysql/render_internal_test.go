package mysql

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// TestRenderFuncAvg_versionCast builds a minimal avg(actor_id) *ast.FuncNode
// by parsing SLQ and extracting the node, rather than constructing one
// directly: ast.FuncNode (libsq/ast/func.go) has no exported constructor —
// its fnName field is unexported and Text() reads from an ANTLR parse-tree
// context that only the parser populates. Parsing ".actor | avg(.actor_id)"
// and pulling the *ast.FuncNode via ast.FindFirstNode gives a real node that
// RenderFuncDefault can render as the inner "avg(`actor_id`)".
func TestRenderFuncAvg_versionCast(t *testing.T) {
	d := &driveri{}
	r := d.Renderer()
	dl := d.Dialect()

	a, err := ast.Parse(lg.Discard(), ".actor | avg(.actor_id)")
	require.NoError(t, err)
	fn := ast.FindFirstNode[*ast.FuncNode](a)
	require.NotNil(t, fn)
	require.Equal(t, "avg", fn.FuncName())

	newCtx := func(semver string) *render.Context {
		return &render.Context{Renderer: r, Dialect: dl, DBSemver: semver}
	}

	testCases := []struct {
		semver   string
		wantFrag string
	}{
		{semver: "v8.0.17", wantFrag: "CAST("}, // MySQL >= 8.0.17 → CAST ... AS DOUBLE
		{semver: "v8.0.36", wantFrag: "CAST("},
		{semver: "v8.0.16", wantFrag: "+ 0e0"}, // MySQL < 8.0.17 → + 0e0
		{semver: "v5.6.51", wantFrag: "+ 0e0"},
		{semver: "v10.4.0", wantFrag: "CAST("},  // MariaDB >= 10.4.0 → CAST ... AS DOUBLE
		{semver: "v10.3.39", wantFrag: "+ 0e0"}, // MariaDB < 10.4.0 → + 0e0
		{semver: "", wantFrag: "+ 0e0"},         // unknown → universally valid fallback
	}

	for _, tc := range testCases {
		t.Run(tc.semver, func(t *testing.T) {
			got, err := renderFuncAvg(newCtx(tc.semver), fn)
			require.NoError(t, err)
			require.Contains(t, got, tc.wantFrag, "semver %s → %q", tc.semver, got)
			if tc.wantFrag == "+ 0e0" {
				require.NotContains(t, got, "DOUBLE")
			}
		})
	}
}

func jsonValueFunc(t *testing.T, slq string) *ast.FuncNode {
	t.Helper()

	parsed, err := ast.Parse(lg.Discard(), slq)
	require.NoError(t, err)
	for _, fn := range ast.FindNodes[*ast.FuncNode](parsed) {
		if fn.FuncName() == "json_value" {
			return fn
		}
	}
	t.Fatalf("json_value not found in %s", slq)
	return nil
}

func TestRenderFuncJSONValue(t *testing.T) {
	d := &driveri{}
	r := d.Renderer()
	dl := d.Dialect()

	const escapedPath = `$."\u0042ooks"`
	escapedLit := stringz.EncodeStringLiteral(escapedPath)
	plainLit := stringz.EncodeStringLiteral(`$."Books"`)
	quotedLit := stringz.EncodeStringLiteral(`$."O'Neil"`)
	wildLit := stringz.EncodeStringLiteral(`$[*]`)
	wildEscapedLit := stringz.EncodeStringLiteral(`$[*]."\u0042ooks"`)

	renderJSONValueSemver := func(t *testing.T, slq string, args map[string]any, dbSemver string) string {
		t.Helper()
		fn := jsonValueFunc(t, slq)
		got, err := r.Function(&render.Context{Renderer: r, Dialect: dl, Args: args, DBSemver: dbSemver}, fn)
		require.NoError(t, err)
		return got
	}

	renderJSONValue := func(t *testing.T, slq string, args map[string]any) string {
		t.Helper()
		return renderJSONValueSemver(t, slq, args, "")
	}

	t.Run("literal_without_backslash", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(_json_object("Books", 1), `+plainLit+`)`, nil)
		require.Equal(t, `json_value(json_object('Books', 1), '$."Books"')`, got)
	})

	t.Run("literal_with_backslash", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(_json_object("Books", 1), `+escapedLit+`)`, nil)
		require.Equal(t,
			`json_value(json_extract(json_object('Books', 1), `+
				`CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), '$."', 'u0042ooks"')), '$')`,
			got)
	})

	t.Run("arg_with_backslash", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(_json_object("Books", 1), $path)`,
			map[string]any{"path": escapedPath})
		require.Equal(t,
			`json_value(json_extract(json_object('Books', 1), `+
				`CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), '$."', 'u0042ooks"')), '$')`,
			got)
	})

	t.Run("parenthesized_arg_with_backslash", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(_json_object("Books", 1), ($path))`,
			map[string]any{"path": escapedPath})
		require.Contains(t, got, "json_extract(")
		require.Contains(t, got, "CONCAT_WS(")
	})

	t.Run("literal_with_quotes", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(_json_object("O'Neil", 1), `+quotedLit+`)`, nil)
		require.Equal(t, `json_value(json_object('O''Neil', 1), '$."O''Neil"')`, got)
	})

	t.Run("wildcard_without_backslash", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(`+
			stringz.EncodeStringLiteral(`["a"]`)+`, `+wildLit+`)`, nil)
		require.Equal(t, `json_value('["a"]', '$[*]')`, got)
		require.NotContains(t, got, "json_extract")
	})

	t.Run("backslash_and_wildcard", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(_json_object("Books", 1), `+wildEscapedLit+`)`, nil)
		require.Contains(t, got, "json_value(")
		require.NotContains(t, got, "json_extract")
		require.Contains(t, got, "CONCAT_WS(")
	})

	t.Run("column_path", func(t *testing.T) {
		got := renderJSONValue(t, `.actor | .[0] | _json_value(.first_name, .last_name)`, nil)
		require.Equal(t, "json_value(`first_name`, `last_name`)", got)
	})

	t.Run("arity_not_two", func(t *testing.T) {
		got := renderJSONValue(t,
			`.actor | .[0] | _json_value(_json_object("Books", 1), `+escapedLit+`, "CHAR")`, nil)
		require.Contains(t, got, "json_value(")
		require.NotContains(t, got, "json_extract")
		require.Contains(t, got, "CONCAT_WS(")
	})

	t.Run("missing_arg", func(t *testing.T) {
		fn := jsonValueFunc(t, `.actor | .[0] | _json_value(_json_object("Books", 1), $path)`)
		_, err := r.Function(&render.Context{Renderer: r, Dialect: dl}, fn)
		require.Error(t, err)
		require.Contains(t, err.Error(), "no --arg or --argjson value found")
	})

	escapedSLQ := `.actor | .[0] | _json_value(_json_object("Books", 1), ` + escapedLit + `)`
	rewritten := `json_value(json_extract(json_object('Books', 1), ` +
		`CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), '$."', 'u0042ooks"')), '$')`
	native := `json_value(json_object('Books', 1), ` +
		`CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), '$."', 'u0042ooks"'))`

	for _, tc := range []struct {
		semver string
		want   string
	}{
		{semver: "v8.0.36", want: rewritten}, // MySQL rewrites the path
		{semver: "v9.7.4", want: rewritten},
		{semver: "v10.11.0", want: native}, // MariaDB keeps native JSON_VALUE
		{semver: "v12.0.0", want: native},
	} {
		t.Run(tc.semver, func(t *testing.T) {
			got := renderJSONValueSemver(t, escapedSLQ, nil, tc.semver)
			require.Equal(t, tc.want, got)
			if tc.want == native {
				require.Contains(t, got, "json_value")
				require.Contains(t, got, "CONCAT_WS")
				require.NotContains(t, got, "json_extract")
			} else {
				require.Contains(t, got, "json_extract")
			}
		})
	}
}

func TestQuoteString_unchanged(t *testing.T) {
	require.Equal(t, `'hello'`, quoteString("hello"))
	require.Equal(t, `'O''Neil'`, quoteString("O'Neil"))
	require.Equal(t,
		`CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), 'a', 'b')`,
		quoteString(`a\b`))
}
