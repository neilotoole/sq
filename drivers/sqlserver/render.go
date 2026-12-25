package sqlserver

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// maxCaseDepth is the number of levels that SQL Server lets CASE nest.
const maxCaseDepth = 10

// T-SQL has no scalar predicates. Cast to bit so the driver reports a bool.
//
// The SQL of a comparison is repeated, so it doubles in size at each level
// of nesting. Fail at the level that SQL Server would reject: operands render
// first, so the innermost comparison fails before the SQL grows.
func renderPredicateValue(expr *ast.ExprNode, sql string, nullTest bool, depth int) (string, error) {
	if depth > maxCaseDepth {
		return "", errz.Errorf("comparisons used as values are nested too deeply: SQL Server allows %d levels", maxCaseDepth)
	}
	// Unlike its two result arguments, IIF's first argument is a predicate.
	if fn, ok := expr.Parent().(*ast.FuncNode); ok && strings.EqualFold(fn.FuncName(), "iif") && fn.Children()[0] == expr {
		return sql, nil
	}
	if nullTest {
		return "CAST(CASE WHEN " + sql + " THEN 1 ELSE 0 END AS bit)", nil
	}
	// If neither the predicate nor its negation is true, CASE returns NULL.
	return "CAST(CASE WHEN " + sql + " THEN 1 WHEN NOT (" + sql + ") THEN 0 END AS bit)", nil
}

func renderRange(_ *render.Context, rr *ast.RowRangeNode) (string, error) {
	if rr == nil {
		return "", nil
	}

	/*
		SELECT * FROM actor
			ORDER BY (SELECT 0)
			OFFSET 1 ROWS
			FETCH NEXT 2 ROWS ONLY;
	*/

	if rr.Limit < 0 && rr.Offset < 0 {
		return "", nil
	}

	offset := max(rr.Offset, 0)

	var buf strings.Builder
	fmt.Fprintf(&buf, "OFFSET %d ROWS", offset)

	if rr.Limit > -1 {
		fmt.Fprintf(&buf, " FETCH NEXT %d ROWS ONLY", rr.Limit)
	}

	sql := buf.String()
	return sql, nil
}

func preRender(_ *render.Context, f *render.Fragments) error {
	// SQL Server handles range (OFFSET, LIMIT) a little differently. If the query has a range,
	// then the ORDER BY clause is required. If ORDER BY is not specified, we use a trick (SELECT 0)
	// to satisfy SQL Server. For example:
	//
	//   SELECT * FROM actor
	//   ORDER BY (SELECT 0)
	//   OFFSET 1 ROWS
	//   FETCH NEXT 2 ROWS ONLY;
	if f.Range != "" {
		if f.OrderBy == "" {
			f.OrderBy = "ORDER BY (SELECT 0)"
		}
	}

	return nil
}

func dbTypeNameFromKind(knd kind.Kind) string {
	switch knd { //nolint:exhaustive // ignore kind.Null
	default:
		panic(fmt.Sprintf("unsupported datatype {%s}", knd))
	case kind.Unknown:
		return "NVARCHAR(MAX)"
	case kind.Text:
		return "NVARCHAR(MAX)"
	case kind.Int:
		return "BIGINT"
	case kind.Float:
		return "FLOAT"
	case kind.Decimal:
		return "DECIMAL"
	case kind.Bool:
		return "BIT"
	case kind.Datetime:
		return "DATETIME"
	case kind.Time:
		return "TIME"
	case kind.Date:
		return "DATE"
	case kind.Bytes:
		return "VARBINARY(MAX)"
	case kind.UUID:
		return "UNIQUEIDENTIFIER"
	}
}

// createTblKindDefaults is a map of Kind to the value
// to use for a column's DEFAULT clause in a CREATE TABLE statement.
var createTblKindDefaults = map[kind.Kind]string{ //nolint:exhaustive
	kind.Text:     `DEFAULT ''`,
	kind.Int:      `DEFAULT 0`,
	kind.Float:    `DEFAULT 0`,
	kind.Decimal:  `DEFAULT 0`,
	kind.Bool:     `DEFAULT 0`,
	kind.Datetime: `DEFAULT '1970-01-01T00:00:00'`,
	kind.Date:     `DEFAULT '1970-01-01'`,
	kind.Time:     `DEFAULT '00:00:00'`,
	kind.Bytes:    `DEFAULT 0x`,
	kind.UUID:     `DEFAULT '00000000-0000-0000-0000-000000000000'`,
	kind.Unknown:  `DEFAULT ''`,
}

// buildCreateTableStmt builds a CREATE TABLE statement from tblDef.
// The implementation is minimal: it honors PKColName (as an inline
// PRIMARY KEY, which implies NOT NULL) but not FK, etc. The PRIMARY KEY
// clause is emitted after the DEFAULT / NOT NULL block, mirroring the
// postgres and oracle builders (#1029).
func buildCreateTableStmt(tblDef *schema.Table) string {
	sb := strings.Builder{}
	sb.WriteString(`CREATE TABLE `)
	sb.WriteString(stringz.DoubleQuote(tblDef.Name))
	sb.WriteString(" (")

	for i, colDef := range tblDef.Cols {
		sb.WriteRune('\n')
		sb.WriteString(stringz.DoubleQuote(colDef.Name))
		sb.WriteRune(' ')
		sb.WriteString(dbTypeNameFromKind(colDef.Kind))

		if colDef.NotNull {
			sb.WriteRune(' ')
			sb.WriteString(createTblKindDefaults[colDef.Kind])
			sb.WriteString(" NOT NULL")
		}

		if colDef.Name == tblDef.PKColName {
			sb.WriteString(" PRIMARY KEY")
		}

		if i < len(tblDef.Cols)-1 {
			sb.WriteRune(',')
		}
	}
	sb.WriteString("\n)")

	return sb.String()
}

// buildUpdateStmt builds an UPDATE statement string.
func buildUpdateStmt(tbl string, cols []string, where string) (string, error) {
	if len(cols) == 0 {
		return "", errz.Errorf("no columns provided")
	}

	sb := strings.Builder{}
	sb.WriteString(`UPDATE `)
	sb.WriteString(stringz.DoubleQuote(tbl))
	sb.WriteString(` SET `)
	for i, col := range cols {
		if i > 0 {
			sb.WriteString(`, `)
		}
		sb.WriteString(stringz.DoubleQuote(col))
		sb.WriteString(` = ?`)
	}
	if where != "" {
		sb.WriteString(" WHERE ")
		sb.WriteString(where)
	}

	s := replacePlaceholders(sb.String())
	return s, nil
}

// replacePlaceholders replaces all instances of the question mark
// rune in input with $1, $2, $3 placeholders.
func replacePlaceholders(input string) string {
	if input == "" {
		return input
	}

	var sb strings.Builder
	pCount := 1
	var i int
	for {
		i = strings.IndexRune(input, '?')
		if i == -1 {
			sb.WriteString(input)
			break
		}

		// Found a ?
		sb.WriteString(input[0:i])
		sb.WriteString("@p")
		sb.WriteString(strconv.Itoa(pCount))
		pCount++
		if i == len(input)-1 {
			break
		}
		input = input[i+1:]
	}

	return sb.String()
}

// renderFuncRowNum renders the rownum() function.
func renderFuncRowNum(rc *render.Context, _ *ast.FuncNode) (string, error) {
	// SQL Server requires an ORDER BY clause in window functions. Without
	// an order_by, "ORDER BY (SELECT NULL)" satisfies it. See:
	// - https://stackoverflow.com/a/33013690/6004734
	// - https://stackoverflow.com/a/50645278/6004734
	over, err := render.RowNumOver(rc, "ORDER BY (SELECT NULL)")
	if err != nil {
		return "", err
	}
	return "(row_number() OVER (" + over + "))", nil
}

// mssqlBinaryCollate is appended to the column reference to force
// code-point-aware binary comparison, making LIKE case-sensitive on
// columns whose default collation is case-insensitive. Latin1_General_BIN2
// is the standard binary collation that ships with every SQL Server
// install and works for any Unicode input despite the "Latin1" name.
const mssqlBinaryCollate = " COLLATE Latin1_General_BIN2"

// mssqlCICollate is appended to the column reference for the
// case-insensitive matchers. Latin1_General_CI_AS is the standard
// CI/accent-sensitive collation shipped with every SQL Server
// install; it behaves correctly for Unicode input despite the
// "Latin1" name.
const mssqlCICollate = " COLLATE Latin1_General_CI_AS"

// mssqlLikeExtraMeta lists the SQL Server-specific LIKE meta-characters
// not handled by the default escape list. `[` opens a character class
// (e.g. `[A-Z]` matches any uppercase letter) and `]` closes one; both
// must be escaped so contains/startswith/endswith match the literal
// substring rather than a class expression.
const mssqlLikeExtraMeta = "[]"

func renderFuncContainsCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{
		Mode:       render.LikeContains,
		ColCollate: mssqlBinaryCollate,
		ExtraMeta:  mssqlLikeExtraMeta,
	})
}

func renderFuncStartsWithCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{
		Mode:       render.LikeStartsWith,
		ColCollate: mssqlBinaryCollate,
		ExtraMeta:  mssqlLikeExtraMeta,
	})
}

func renderFuncEndsWithCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{
		Mode:       render.LikeEndsWith,
		ColCollate: mssqlBinaryCollate,
		ExtraMeta:  mssqlLikeExtraMeta,
	})
}

func renderFuncIContainsCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{
		Mode:       render.LikeContains,
		ColCollate: mssqlCICollate,
		ExtraMeta:  mssqlLikeExtraMeta,
	})
}

func renderFuncIStartsWithCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{
		Mode:       render.LikeStartsWith,
		ColCollate: mssqlCICollate,
		ExtraMeta:  mssqlLikeExtraMeta,
	})
}

func renderFuncIEndsWithCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{
		Mode:       render.LikeEndsWith,
		ColCollate: mssqlCICollate,
		ExtraMeta:  mssqlLikeExtraMeta,
	})
}

func renderFuncLikeCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeRaw(rc, fn, render.LikeRawOpts{
		ColCollate: mssqlBinaryCollate,
	})
}

func renderFuncILikeCollate(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeRaw(rc, fn, render.LikeRawOpts{
		ColCollate: mssqlCICollate,
	})
}
