package databricks

import (
	"fmt"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
)

// newRenderer returns the Databricks renderer: the default renderer, with
// the overrides below.
func newRenderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	r.FunctionNames[ast.FuncNameSchema] = "current_schema"
	r.FunctionNames[ast.FuncNameCatalog] = "current_catalog"
	r.QuoteString = quoteString
	r.DistinctOrderByPosition = true

	// avg() returns a float across drivers (#594). Databricks' avg() returns
	// DOUBLE over an integer column, but a DECIMAL over a DECIMAL one, so the
	// result is cast to DOUBLE, as on Postgres and Oracle (#1934).
	r.FunctionOverrides[ast.FuncNameAvg] = render.FuncOverrideCastResult("DOUBLE")

	// sum() is harmonized to decimal across drivers (#839). Databricks'
	// sum() returns BIGINT over an integer column and DOUBLE over a
	// floating-point one, so the result is cast to a decimal, as on
	// Postgres, MySQL, ClickHouse and Oracle.
	r.FunctionOverrides[ast.FuncNameSum] = render.FuncOverrideCastResult(
		fmt.Sprintf("DECIMAL(%d, %d)", render.AggDecimalPrecision, render.AggDecimalScale),
	)
	return r
}

// quoteString returns s as a Databricks string literal. Databricks reads a
// backslash in a string literal as an escape. It also reads the standard
// escape for a single quote, a doubled quote, as the end of one literal and
// the start of another, and concatenates adjacent literals, so the quote is
// lost. So a backslash and a single quote are each escaped with a backslash.
func quoteString(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	sb.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		if c := s[i]; c == '\'' || c == '\\' {
			sb.WriteByte('\\')
		}
		sb.WriteByte(s[i])
	}
	sb.WriteByte('\'')
	return sb.String()
}
