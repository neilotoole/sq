package dialect

import "github.com/neilotoole/sq/libsq/ast"

// DefaultFuncClass recognizes standard window functions and the SLQ names
// that the renderer also accepts with an underscore. Other calls are scalar.
func DefaultFuncClass(name string) ast.FuncClass {
	switch name {
	case "row_number", "rank", "dense_rank", "percent_rank", "cume_dist", "ntile",
		"lag", "lead", "first_value", "last_value", "nth_value":
		return ast.FuncWindow
	default:
		return ast.FuncClassOf(name)
	}
}

// SQLiteFuncClass is shared by SQLite and rqlite.
func SQLiteFuncClass(name string, argc int) ast.FuncClass {
	switch name {
	case "group_concat", "string_agg", "total", "json_group_array", "json_group_object",
		"jsonb_group_array", "jsonb_group_object", "median", "percentile", "percentile_cont", "percentile_disc":
		return ast.FuncAggregate
	case "min", "max":
		if argc > 1 {
			return ast.FuncScalar
		}
	}
	return DefaultFuncClass(name)
}
