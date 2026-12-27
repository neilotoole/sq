package duckdb

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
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

// Dialect implements driver.SQLDriver.
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		IngestDecimal:  kind.DecimalRange{IntegerDigits: 29, FractionalDigits: 9},
		ClassifyFunc:   classifyFunc,
		Type:           drivertype.DuckDB,
		Placeholders:   placeholders,
		Enquote:        stringz.DoubleQuote,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    execModeFor,
		Script:         sqlsplit.DuckDB(),
		// For example, "PRAGMA threads=2" returns "Success", and an EXECUTE of an
		// INSERT returns "Count".
		NoResultColumns: []string{"Success", "Count"},
		Joins:           jointype.All(),
		Catalog:         true,
	}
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

var _ driver.OpenTxDetector = (*driveri)(nil)

// HasOpenTx implements driver.OpenTxDetector. DuckDB has no function for this,
// but it can't begin a transaction in another.
func (d *driveri) HasOpenTx(ctx context.Context, conn *sql.Conn) (bool, error) {
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		var duckErr *duckdbdriver.Error
		if errors.As(err, &duckErr) && duckErr.Type == duckdbdriver.ErrorTypeTransaction {
			return true, nil
		}
		return false, errw(err)
	}
	_, err := conn.ExecContext(ctx, "ROLLBACK")
	return false, errw(err)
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
