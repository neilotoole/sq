package clickhouse

import (
	"strings"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

// quoteString doubles backslashes and single quotes in a ClickHouse string literal.
func quoteString(s string) string {
	return stringz.SingleQuote(strings.ReplaceAll(s, `\`, `\\`))
}

// tblfmt renders a table reference as a backtick-quoted identifier
// suitable for use in ClickHouse SQL statements. Any schema or catalog
// qualifiers are preserved in the output (e.g. "`mydb`.`mytable`").
//
// ClickHouse uses backtick quoting for identifiers, the same
// convention as MySQL. Unlike MySQL, ClickHouse also reads backslash
// escapes inside a quoted identifier, so [enquoteClickHouse] escapes
// backslashes as well as backticks.
//
// This helper mirrors the tblfmt functions in the postgres, mysql,
// and sqlserver drivers, ensuring that DDL/DML operations such as
// [driveri.DropTable] and [driveri.CopyTable] correctly render
// schema-qualified table names rather than silently discarding
// the catalog/schema components.
//
// Examples:
//
//	tblfmt(tablefq.New("actors"))                 -> "`actors`"
//	tblfmt(tablefq.T{Schema: "db", Table: "t"})   -> "`db`.`t`"
func tblfmt(tbl tablefq.T) string {
	return tbl.Render(enquoteClickHouse)
}

// enquoteClickHouse backtick-quotes the identifier s for ClickHouse,
// doubling any backtick and backslash in s.
//
// ClickHouse reads backslash escapes inside a quoted identifier, as it does
// in a string literal: `a\nb` names a column containing a newline, not a
// backslash followed by "n". So, unlike [stringz.BacktickQuote], which is
// correct for MySQL, a backslash is doubled to keep it literal.
//
//	path\name  -->  `path\\name`
//	a`b        -->  `a``b`
func enquoteClickHouse(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	_ = sb.WriteByte('`')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '`' || c == '\\' {
			_ = sb.WriteByte(c)
		}
		_ = sb.WriteByte(c)
	}
	_ = sb.WriteByte('`')
	return sb.String()
}

// settingJoinUseNulls is the ClickHouse setting that makes the columns of an
// outer join's unmatched rows null.
const settingJoinUseNulls = "join_use_nulls"

// renderOuterJoinNulls returns a render.Renderer.Render function that calls
// renderFn, and turns on settingJoinUseNulls for a SELECT that has an outer
// join. By default, ClickHouse returns the default value of the column's type
// for an unmatched row, such as 0, which looks like data. See #2384.
//
// The setting is part of the SELECT, rather than of the connection, so that it
// doesn't affect native SQL, and --render-sql shows it.
func renderOuterJoinNulls(
	renderFn func(rc *render.Context, f *render.Fragments) (string, error),
) func(rc *render.Context, f *render.Fragments) (string, error) {
	return func(rc *render.Context, f *render.Fragments) (string, error) {
		s, err := renderFn(rc, f)
		if err != nil || !f.OuterJoin {
			return s, err
		}
		return s + " SETTINGS " + settingJoinUseNulls + " = 1", nil
	}
}

// dbTypeNameFromKind maps sq kind.Kind values to ClickHouse type names for use
// in CREATE TABLE statements and other DDL operations.
//
// Type mapping:
//
//	sq Kind      -> ClickHouse Type
//	--------------------------------
//	kind.Unknown -> String
//	kind.Null    -> String
//	kind.Text    -> String
//	kind.Int     -> Int64 (64-bit signed integer)
//	kind.Float   -> Float64 (double precision)
//	kind.Decimal -> Decimal(18,4) (18 digits, 4 decimal places)
//	kind.Bool    -> Bool (native Bool type, available since ClickHouse 21.12)
//	kind.Datetime-> DateTime
//	kind.Date    -> Date
//	kind.Time    -> DateTime (ClickHouse has no separate time-only type)
//	kind.Bytes   -> String (binary data stored as String)
//	kind.UUID    -> UUID
//
// This is the inverse of clickHouseType.kind in typefields.go, though not
// a perfect round-trip since multiple ClickHouse types map to single sq kinds.
func dbTypeNameFromKind(knd kind.Kind) string {
	switch knd {
	case kind.Unknown, kind.Null, kind.Text:
		return "String"
	case kind.Int:
		return "Int64"
	case kind.Float:
		return "Float64"
	case kind.Decimal:
		return "Decimal(18,4)"
	case kind.Bool:
		return "Bool"
	case kind.Datetime:
		return "DateTime"
	case kind.Date:
		return "Date"
	case kind.Time:
		return "DateTime"
	case kind.Bytes:
		return "String" // Binary data as String
	case kind.UUID:
		return "UUID"
	}
	return "String"
}

// buildCreateTableStmt builds a CREATE TABLE statement for ClickHouse.
//
// ClickHouse tables differ from traditional SQL tables in several ways:
//
//  1. ENGINE clause is required. This function uses MergeTree(), ClickHouse's
//     most common engine for OLAP workloads. MergeTree provides efficient
//     data storage, compression, and query performance.
//
//  2. ORDER BY clause is required for MergeTree. This defines the primary
//     sort order for data storage and affects query performance. When
//     tblDef.PKColName names one of the table's columns, that column is the
//     ordering key: MergeTree's ORDER BY / PRIMARY KEY is the closest analogue
//     to an ANSI primary key, though it does not enforce uniqueness (#1029).
//     Otherwise this function falls back to the first NOT NULL column. If no
//     NOT NULL column exists either, it uses tuple() which means no specific
//     ordering.
//
//  3. Nullable types must be explicit. Unlike many SQL databases where columns
//     are nullable by default, ClickHouse columns are non-nullable by default.
//     This function wraps types with Nullable(T) when colDef.NotNull is false.
//     The PK column is never wrapped: an ANSI primary key implies NOT NULL,
//     and ClickHouse forbids nullable columns in the sorting key by default.
//
// Generated SQL format:
//
//	CREATE TABLE `table_name` (
//	  `col1` Type1,
//	  `col2` Nullable(Type2),
//	  ...
//	) ENGINE = MergeTree()
//	ORDER BY `col1`  -- or ORDER BY tuple() if all columns are nullable
func buildCreateTableStmt(tblDef *schema.Table) string {
	return buildCreateTableStmtName(enquoteClickHouse(tblDef.Name), tblDef)
}

// buildCreateTableStmtName builds a CREATE TABLE statement using qtblName as the
// table name. qtblName must already be quoted and may be schema-qualified (e.g.
// `db`.`tbl`); CopyTable passes tblfmt(toTable), which is schema-qualified when
// toTable.Schema is set, so the destination table is then created in that schema
// rather than the connection's current database. See
// https://github.com/neilotoole/sq/issues/652.
func buildCreateTableStmtName(qtblName string, tblDef *schema.Table) string {
	sb := strings.Builder{}
	sb.WriteString("CREATE TABLE ")
	sb.WriteString(qtblName)
	sb.WriteString(" (\n")

	// pkColName is honored only if it names an actual column; a dangling
	// PKColName must not produce an ORDER BY that references a column
	// missing from the DDL.
	pkColName := ""
	for _, colDef := range tblDef.Cols {
		if colDef.Name == tblDef.PKColName {
			pkColName = colDef.Name
			break
		}
	}

	for i, colDef := range tblDef.Cols {
		sb.WriteString("  ")
		sb.WriteString(enquoteClickHouse(colDef.Name))
		sb.WriteString(" ")

		typeName := dbTypeNameFromKind(colDef.Kind)
		if !colDef.NotNull && colDef.Name != pkColName {
			// Wrap with Nullable for columns that allow NULL values.
			// The PK column is exempt: it becomes the sorting key below,
			// and ClickHouse forbids nullable columns in the sorting key.
			typeName = "Nullable(" + typeName + ")"
		}
		sb.WriteString(typeName)

		if i < len(tblDef.Cols)-1 {
			sb.WriteString(",\n")
		}
	}

	sb.WriteString("\n) ENGINE = MergeTree()\n")

	// ORDER BY clause is required for MergeTree.
	// ClickHouse does not allow nullable columns in the sorting key by default.
	// Prefer the PK column as the ordering key (#1029); otherwise find the
	// first NOT NULL column, or use tuple() if all columns are nullable
	// (tuple() means no specific ordering).
	sb.WriteString("ORDER BY ")
	orderByCol := pkColName
	if orderByCol == "" {
		for _, colDef := range tblDef.Cols {
			if colDef.NotNull {
				orderByCol = colDef.Name
				break
			}
		}
	}
	if orderByCol != "" {
		sb.WriteString(enquoteClickHouse(orderByCol))
	} else {
		sb.WriteString("tuple()")
	}

	return sb.String()
}

// buildUpdateStmt builds an UPDATE statement using ClickHouse's ALTER TABLE
// UPDATE syntax. It returns an error if cols is empty, matching the
// behavior of the equivalent function in the postgres, mysql, sqlite3,
// and sqlserver drivers.
//
// ClickHouse does not support standard SQL UPDATE statements. Instead,
// row-level updates are performed using ALTER TABLE ... UPDATE, which
// is an asynchronous mutation operation. These updates:
//
//   - Are processed in the background by ClickHouse.
//   - May take time to complete depending on data volume.
//   - Are eventually consistent (not immediately visible).
//   - Cannot be rolled back once started.
//
// The caller ([driveri.PrepareUpdateStmt]) appends
// "SETTINGS mutations_sync = 1" to force synchronous execution.
//
// A WHERE clause is always emitted. When the where parameter is empty,
// the literal "1" (always-true) is used because ClickHouse requires
// a WHERE clause in ALTER TABLE ... UPDATE. Without it, any appended
// SETTINGS clause would land in an invalid syntactic position.
//
// Generated SQL format:
//
//	ALTER TABLE `tbl` UPDATE `col1` = ?, `col2` = ? WHERE <condition>
//
// Example outputs:
//
//	buildUpdateStmt("actors", ["name"], "id = 1")
//	  -> "ALTER TABLE `actors` UPDATE `name` = ? WHERE id = 1"
//
//	buildUpdateStmt("actors", ["name", "age"], "")
//	  -> "ALTER TABLE `actors` UPDATE `name` = ?, `age` = ? WHERE 1"
//
// Parameters:
//   - tbl: table name to update (backtick-quoted in the output).
//   - cols: column names to set; must be non-empty. Each column gets
//     a positional "?" placeholder for the value.
//   - where: WHERE clause body without the "WHERE" keyword. Pass ""
//     to update all rows (emits "WHERE 1").
func buildUpdateStmt(tbl string, cols []string, where string) (string, error) {
	if len(cols) == 0 {
		return "", errz.Errorf("no columns provided")
	}

	sb := strings.Builder{}
	sb.WriteString("ALTER TABLE ")
	sb.WriteString(enquoteClickHouse(tbl))
	sb.WriteString(" UPDATE ")

	for i, col := range cols {
		sb.WriteString(enquoteClickHouse(col))
		sb.WriteString(" = ?")
		if i < len(cols)-1 {
			sb.WriteString(", ")
		}
	}

	sb.WriteString(" WHERE ")
	if where != "" {
		sb.WriteString(where)
	} else {
		// ClickHouse requires a WHERE clause in ALTER TABLE ... UPDATE.
		// Use "1" (always-true) to update all rows.
		sb.WriteString("1")
	}

	return sb.String(), nil
}

// renderFuncContains renders SLQ's contains(col, "lit") using ClickHouse's
// native position() function. ClickHouse doesn't support LIKE ... ESCAPE,
// so we bypass LIKE entirely. position(haystack, needle) returns the
// 1-based position of needle in haystack, or 0 if not found, and it
// performs a case-sensitive literal (non-pattern) match — no escaping
// of % or _ is needed.
func renderFuncContains(rc *render.Context, fn *ast.FuncNode) (string, error) {
	colSQL, lit, err := render.ParseLikeArgs(rc, fn)
	if err != nil {
		return "", err
	}
	return "position(" + colSQL + ", " + quoteString(lit) + ") > 0", nil
}

// renderFuncStartsWith renders SLQ's startswith(col, "lit") using
// ClickHouse's native startsWith() function. The function takes literal
// strings rather than LIKE patterns, so no wildcard escaping is needed.
func renderFuncStartsWith(rc *render.Context, fn *ast.FuncNode) (string, error) {
	colSQL, lit, err := render.ParseLikeArgs(rc, fn)
	if err != nil {
		return "", err
	}
	return "startsWith(" + colSQL + ", " + quoteString(lit) + ")", nil
}

// renderFuncEndsWith renders SLQ's endswith(col, "lit") using ClickHouse's
// native endsWith() function. The function takes literal strings rather
// than LIKE patterns, so no wildcard escaping is needed.
func renderFuncEndsWith(rc *render.Context, fn *ast.FuncNode) (string, error) {
	colSQL, lit, err := render.ParseLikeArgs(rc, fn)
	if err != nil {
		return "", err
	}
	return "endsWith(" + colSQL + ", " + quoteString(lit) + ")", nil
}

// renderFuncIContains renders SLQ's icontains(col, "lit") using
// ClickHouse's case-insensitive positionCaseInsensitive function.
// Literal pattern is bound as-is; % and _ have no special meaning.
func renderFuncIContains(rc *render.Context, fn *ast.FuncNode) (string, error) {
	colSQL, lit, err := render.ParseLikeArgs(rc, fn)
	if err != nil {
		return "", err
	}
	return "positionCaseInsensitive(" + colSQL + ", " + quoteString(lit) + ") > 0", nil
}

// renderFuncIStartsWith uses startsWith over lower() of both arguments,
// which lowercases ASCII, as positionCaseInsensitive does for icontains.
// ClickHouse's startsWithCaseInsensitive came after 25.8, the oldest
// supported release. For an empty literal it emits length(col) >= 0, an
// always-true expression that propagates NULL, so that an empty pattern
// matches every non-NULL row, as on the other drivers, and NULL behaves the
// same across the matchers under negation.
func renderFuncIStartsWith(rc *render.Context, fn *ast.FuncNode) (string, error) {
	colSQL, lit, err := render.ParseLikeArgs(rc, fn)
	if err != nil {
		return "", err
	}
	if lit == "" {
		return "length(" + colSQL + ") >= 0", nil
	}
	return "startsWith(lower(" + colSQL + "), lower(" + quoteString(lit) + "))", nil
}

// renderFuncIEndsWith uses endsWith over lower() of both arguments, with
// the same empty-literal case, for the reasons renderFuncIStartsWith gives.
func renderFuncIEndsWith(rc *render.Context, fn *ast.FuncNode) (string, error) {
	colSQL, lit, err := render.ParseLikeArgs(rc, fn)
	if err != nil {
		return "", err
	}
	if lit == "" {
		return "length(" + colSQL + ") >= 0", nil
	}
	return "endsWith(lower(" + colSQL + "), lower(" + quoteString(lit) + "))", nil
}

// renderFuncILike uses ClickHouse's native ILIKE rather than the
// default LOWER(col) LIKE LOWER(pat) shape.
func renderFuncILike(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeRaw(rc, fn, render.LikeRawOpts{Op: "ILIKE"})
}

// renderBitwiseNot implements render.Renderer.BitwiseNot. ClickHouse has no ~
// operator. On an unsigned type, bitNot wraps: bitNot(toUInt8(5)) is 250.
func renderBitwiseNot(operand string) string {
	return "bitNot(" + operand + ")"
}
