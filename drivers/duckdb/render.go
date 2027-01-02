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
		// DuckDB returns a table's rows in insertion order while
		// preserve_insertion_order is on, as it is by default, but never
		// guarantees the order of a GROUP BY, so a multi-threaded read of a
		// view can return its rows in a different order each time. Only a diff
		// with a view in it is sorted: see orderPair. Every DuckDB type can
		// appear in ORDER BY, so Unsortable is nil.
		StableRead: dialect.StableRead{
			OrderByColumns: true,
			OrderPair:      orderPair,
			SortType:       sortType,
			SortClause:     sortClause,
			StoredOrder:    storedOrder,
		},
	}
}

// tableTypeTable is the metadata.Table.DBTableType of a DuckDB table, as
// opposed to a view.
const tableTypeTable = "TABLE"

// orderPair reports whether either of two DuckDB tables is a view, the only
// one whose rows can come back in a different order each time. It implements
// dialect.StableRead.OrderPair.
func orderPair(dbTableType1, dbTableType2 string) bool {
	return dbTableType1 != tableTypeTable || dbTableType2 != tableTypeTable
}

// sortTypes maps a DuckDB type to the type that sortType returns for it, if
// that's another type.
var sortTypes = map[string]string{
	"TINYINT":   "BIGINT",
	"SMALLINT":  "BIGINT",
	"INTEGER":   "BIGINT",
	"HUGEINT":   "BIGINT",
	"UTINYINT":  "BIGINT",
	"USMALLINT": "BIGINT",
	"UINTEGER":  "BIGINT",
	"UBIGINT":   "BIGINT",
	"UHUGEINT":  "BIGINT",
	"BIGNUM":    "BIGINT",

	"FLOAT": "DOUBLE",

	"TIMESTAMP_S":  "TIMESTAMP",
	"TIMESTAMP_MS": "TIMESTAMP",
	"TIMESTAMP_NS": "TIMESTAMP",
}

// sortType returns the same type for each integer type, for each
// floating-point type, for each DECIMAL type, whatever its precision and scale,
// and for each TIMESTAMP type without a time zone, whatever its precision. Any
// other two types that differ are taken to sort differently, as an ENUM, which
// sorts by the position of its labels, does from a VARCHAR. It implements
// dialect.StableRead.SortType.
func sortType(colType string) string {
	if strings.HasPrefix(colType, "DECIMAL(") && !strings.HasSuffix(colType, "]") {
		return "DECIMAL"
	}
	if t, ok := sortTypes[colType]; ok {
		return t
	}
	return colType
}

// sortClause returns the SQL that sorts a column the same way whatever the
// default_order, default_null_order and default_collation settings of its
// source. COLLATE C also tells apart the values that tie in the collation of a
// VARCHAR column, such as 'abc' and 'ABC' in NOCASE. DuckDB permits COLLATE only
// on a VARCHAR. It implements dialect.StableRead.SortClause.
func sortClause(colType string) string {
	if colType == "VARCHAR" {
		return "COLLATE C ASC NULLS LAST"
	}
	return "ASC NULLS LAST"
}

// storedOrder returns the rowid pseudo-column for a DuckDB table, which
// numbers its rows in the order the table stores them, and nil for any other
// table type, such as a view, which has no rowid. It implements
// dialect.StableRead.StoredOrder.
func storedOrder(dbTableType string) []string {
	if dbTableType == tableTypeTable {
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
	if d.isScratch {
		r.LikeOperand = likeOperand
	}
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
