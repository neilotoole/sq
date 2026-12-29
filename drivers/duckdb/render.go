package duckdb

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func classifyFunc(name string, _ int) ast.FuncClass {
	switch name {
	case "array_agg", "list", "string_agg", "group_concat", "listagg", "first", "last",
		"any_value", "arg_min", "arg_max", "bool_and", "bool_or", "bit_and", "bit_or",
		"bit_xor", "median", "mode", "product", "stddev", "stddev_pop", "stddev_samp",
		"variance", "var_pop", "var_samp":
		return ast.FuncAggregate
	default:
		return dialect.DefaultFuncClass(name)
	}
}

// ingestDecimal is the range of the DECIMAL columns that the driver creates.
var ingestDecimal = kind.DecimalRange{IntegerDigits: 29, FractionalDigits: 9}

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		IngestDecimal:  ingestDecimal,
		ClassifyFunc:   classifyFunc,
		Type:           drivertype.DuckDB,
		Placeholders:   placeholders,
		Enquote:        stringz.DoubleQuote,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    execModeFor,
		Joins:          jointype.All(),
		Catalog:        true,
		// DuckDB keeps a table's insertion order only while
		// preserve_insertion_order is on, and never guarantees the order of a
		// GROUP BY, so a multi-threaded read of a keyless table or view can
		// return its rows in a different order each time. Every DuckDB type
		// can appear in ORDER BY, so Unsortable is nil.
		StableRead: dialect.StableRead{
			OrderByColumns: true,
			StoredOrder:    storedOrder,
		},
	}
}

// storedOrder returns the rowid pseudo-column for a DuckDB table, which
// numbers its rows in the order the table stores them, and nil for any other
// table type, such as a view, which has no rowid. It implements
// dialect.StableRead.StoredOrder.
func storedOrder(dbTableType string) []string {
	if dbTableType == "TABLE" {
		return []string{"rowid"}
	}
	return nil
}

// execModeFor implements dialect.Dialect.ExecModeFor. It differs from
// dialect.DefaultExecModeFor for queries that only DuckDB has, such as SUMMARIZE,
// and for a query in parentheses.
func execModeFor(stmt string) (dialect.ExecMode, error) {
	for rest := stmt; rest != ""; {
		if n := sqlSpaceLen(rest); n > 0 {
			rest = rest[n:]
			continue
		}
		tok, n := nextSQLToken(rest)
		if tok.isSymbol("(") || tok.isSymbol(";") {
			rest = rest[n:]
			continue
		}
		// What follows a WITH clause can be an INSERT, for example.
		if !tok.isWord("WITH") && slices.ContainsFunc(queryWords, tok.isWord) {
			return dialect.ExecModeQuery, nil
		}
		break
	}
	return dialect.DefaultExecModeFor(stmt)
}

// placeholders generates "$1, $2, ..., $n" style placeholders for n columns
// and m rows, matching DuckDB's (and Postgres's) preferred placeholder style.
func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)

	n := 1
	var sb strings.Builder
	for i := range numRows {
		sb.Reset()
		sb.WriteRune('(')
		for j := 1; j <= numCols; j++ {
			sb.WriteRune('$')
			sb.WriteString(strconv.Itoa(n))
			n++
			if j < numCols {
				sb.WriteString(driver.Comma)
			}
		}
		sb.WriteRune(')')
		rows[i] = sb.String()
	}

	return strings.Join(rows, driver.Comma)
}

// Renderer implements driver.SQLDriver.
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	r.HavingArgsPreferResult = true
	r.InputHasCol = inputHasCol
	// DuckDB uses the same schema/catalog function names as Postgres.
	r.FunctionNames[ast.FuncNameSchema] = "current_schema"
	r.FunctionNames[ast.FuncNameCatalog] = "current_database"
	// sum() is not given a SQL cast (unlike most drivers). DuckDB's native sum()
	// is already lossless for integer columns (widened to HUGEINT, surfaced as
	// decimal) and decimal columns (DECIMAL); a DECIMAL cast caps at precision 38
	// and would regress the HUGEINT integer range and round high-scale decimal
	// sums. But sum() over a DOUBLE column natively returns DOUBLE (kind.Float),
	// the lone non-decimal sum() across drivers. Pin the surfaced kind to decimal
	// instead of casting, so it matches every other driver: RecordMeta applies
	// the hint and the record munge coerces the float value to a decimal. The
	// value is still computed in float by DuckDB, so it can carry drift; this is
	// the same tradeoff accepted for sqlite3/rqlite. See #853 (and #839).
	r.FunctionResultKinds[ast.FuncNameSum] = kind.Decimal
	render.RegisterILikeFamily(r)
	return r
}

// inputHasCol checks the input's column names without reading its rows.
func inputHasCol(ctx context.Context, db sqlz.DB, from, name string) (bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT * "+from+" WHERE FALSE")
	if err != nil {
		return false, errw(err)
	}
	cols, err := rows.Columns()
	if err != nil {
		rows.Close()
		return false, errw(err)
	}
	if err = rows.Close(); err != nil {
		return false, errw(err)
	}
	for _, col := range cols {
		if strings.EqualFold(col, name) {
			return true, nil
		}
	}
	return false, nil
}
