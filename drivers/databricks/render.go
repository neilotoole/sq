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

	// For a range without an end, the default renderer adds a LIMIT of the
	// largest int64, for MySQL. Databricks accepts only an int32, and doesn't
	// need a LIMIT.
	defaultRange := r.Range
	r.Range = func(rc *render.Context, rr *ast.RowRangeNode) (string, error) {
		if rr != nil && rr.Offset >= 0 && rr.Limit < 0 {
			return fmt.Sprintf("OFFSET %d", rr.Offset), nil
		}
		return defaultRange(rc, rr)
	}

	r.FunctionOverrides[ast.FuncNameAvg] = renderAvg

	// sum() is harmonized to decimal across drivers (#839). Databricks'
	// sum() returns BIGINT over an integer column and DOUBLE over a
	// floating-point one, so the result is cast to a decimal, as on
	// Postgres, MySQL, ClickHouse and Oracle.
	r.FunctionOverrides[ast.FuncNameSum] = render.FuncOverrideCastResult(
		fmt.Sprintf("DECIMAL(%d, %d)", render.AggDecimalPrecision, render.AggDecimalScale),
	)
	return r
}

// renderAvg widens a projected DECIMAL average to DOUBLE before DISTINCT.
// The product is always NULL. Its type is DOUBLE for a DECIMAL average and
// the native interval type for an interval average. COALESCE chooses the
// common type and keeps the original interval value, down to the microsecond.
// See the [Databricks type rules] for least common type resolution.
//
// [Databricks type rules]: https://docs.databricks.com/aws/en/sql/language-manual/sql-ref-datatype-rules
func renderAvg(rc *render.Context, fn *ast.FuncNode) (string, error) {
	sql, err := render.RenderFuncDefault(rc, fn)
	if err != nil || fn.IsProprietary() || !fn.IsDirectProjection() {
		return sql, err
	}
	return "coalesce(" + sql + ", " + sql + " * CAST(NULL AS DOUBLE))", nil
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
