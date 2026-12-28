package mysql

import (
	"bytes"
	"fmt"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// quoteString renders a MySQL or MariaDB string with the connection's collation
// and the coercibility of a literal. QUOTE always puts a backslash before the
// embedded quote. Extracting that character keeps backslashes out of the SQL
// literal syntax in both modes and lets a column's collation take precedence.
func quoteString(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return stringz.SingleQuote(s)
	}

	parts := strings.Split(s, `\`)
	for i, part := range parts {
		if part == "" {
			// CONCAT_WS must keep empty pieces even in MariaDB's EMPTY_STRING_IS_NULL mode.
			parts[i] = "SPACE(0)"
		} else {
			parts[i] = stringz.SingleQuote(part)
		}
	}
	return "CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), " + strings.Join(parts, ", ") + ")"
}

func dbTypeNameFromKind(knd kind.Kind) string {
	switch knd { //nolint:exhaustive // ignore kind.Unknown and kind.Null
	case kind.Text:
		return "TEXT"
	case kind.Int:
		return "INT"
	case kind.Float:
		return "DOUBLE"
	case kind.Decimal:
		return "DECIMAL"
	case kind.Bool:
		return "TINYINT(1)"
	case kind.Datetime:
		return "DATETIME"
	case kind.Time:
		return "TIME"
	case kind.Date:
		return "DATE"
	case kind.Bytes:
		return "BLOB"
	case kind.UUID:
		return "CHAR(36)"
	default:
		panic(fmt.Sprintf("unsupported data kind {%s}", knd))
	}
}

// createTblKindDefaults is a map of Kind to the value
// to use for a column's DEFAULT clause in a CREATE TABLE statement.
//
// Note that MySQL (at least of v5.6) doesn't support DEFAULT values
// for TEXT or BLOB columns.
// https://bugs.mysql.com/bug.php?id=21532
var createTblKindDefaults = map[kind.Kind]string{ //nolint:exhaustive
	kind.Text:     ``,
	kind.Int:      `DEFAULT 0`,
	kind.Float:    `DEFAULT 0`,
	kind.Decimal:  `DEFAULT 0`,
	kind.Bool:     `DEFAULT 0`,
	kind.Datetime: `DEFAULT '1970-01-01 00:00:00'`,
	kind.Date:     `DEFAULT '1970-01-01'`,
	kind.Time:     `DEFAULT '00:00:00'`,
	kind.Bytes:    ``,
	kind.UUID:     `DEFAULT '00000000-0000-0000-0000-000000000000'`,
	kind.Unknown:  ``,
}

func buildCreateTableStmt(tblDef *schema.Table) string {
	buf := &bytes.Buffer{}

	cols := make([]string, len(tblDef.Cols))
	for i, col := range tblDef.Cols {
		buf.WriteString(stringz.BacktickQuote(col.Name))
		buf.WriteRune(' ')
		buf.WriteString(dbTypeNameFromKind(col.Kind))

		if col.HasDefault {
			buf.WriteRune(' ')
			buf.WriteString(createTblKindDefaults[col.Kind])
		}

		if col.NotNull {
			buf.WriteString(" NOT NULL")
		}

		if col.Name == tblDef.PKColName && tblDef.AutoIncrement {
			buf.WriteString(" AUTO_INCREMENT")
		}
		cols[i] = buf.String()
		buf.Reset()
	}

	pk := ""
	if tblDef.PKColName != "" {
		buf.WriteString("PRIMARY KEY (")
		buf.WriteString(stringz.BacktickQuote(tblDef.PKColName))
		buf.WriteString("),\n")
		buf.WriteString("UNIQUE KEY ")
		buf.WriteString(stringz.BacktickQuote(tblDef.Name + "_" + tblDef.PKColName + "_uindex"))
		buf.WriteString(" (")
		buf.WriteString(stringz.BacktickQuote(tblDef.PKColName))
		buf.WriteString(")")
		pk = buf.String()
	}

	var uniq string
	buf.Reset()
	for _, col := range tblDef.Cols {
		if col.Name == tblDef.PKColName {
			// if the table has a PK, then we've already added a unique constraint for it above
			continue
		}

		if col.Unique {
			if buf.Len() > 0 {
				buf.WriteString(",\n")
			}
			buf.WriteString("UNIQUE KEY ")
			buf.WriteString(stringz.BacktickQuote(tblDef.Name + "_" + col.Name + "_uindex"))
			buf.WriteString(" (")
			buf.WriteString(stringz.BacktickQuote(col.Name))
			buf.WriteString(")")
		}
	}
	uniq = buf.String()

	var fk string
	buf.Reset()
	for _, col := range tblDef.Cols {
		if col.ForeignKey == nil {
			continue
		}

		if buf.Len() > 0 {
			buf.WriteString(",\n")
		}
		fkBase := tblDef.Name + "_" + col.Name + "_" +
			col.ForeignKey.RefTable + "_" + col.ForeignKey.RefCol
		buf.WriteString("KEY ")
		buf.WriteString(stringz.BacktickQuote(fkBase + "_key"))
		buf.WriteString(" (")
		buf.WriteString(stringz.BacktickQuote(col.Name))
		buf.WriteString("),\nCONSTRAINT ")
		buf.WriteString(stringz.BacktickQuote(fkBase + "_fk"))
		buf.WriteString(" FOREIGN KEY (")
		buf.WriteString(stringz.BacktickQuote(col.Name))
		buf.WriteString(") REFERENCES ")
		buf.WriteString(stringz.BacktickQuote(col.ForeignKey.RefTable))
		buf.WriteString(" (")
		buf.WriteString(stringz.BacktickQuote(col.ForeignKey.RefCol))
		buf.WriteString(") ON DELETE ")
		if col.ForeignKey.OnDelete == "" {
			buf.WriteString("CASCADE")
		} else {
			buf.WriteString(col.ForeignKey.OnDelete)
		}
		buf.WriteString(" ON UPDATE ")
		if col.ForeignKey.OnUpdate == "" {
			buf.WriteString("CASCADE")
		} else {
			buf.WriteString(col.ForeignKey.OnUpdate)
		}
	}
	fk = buf.String()

	buf.Reset()
	buf.WriteString("CREATE TABLE ")
	buf.WriteString(stringz.BacktickQuote(tblDef.Name))
	buf.WriteString(" (\n")

	for x := 0; x < len(cols)-1; x++ {
		buf.WriteString(cols[x])
		buf.WriteString(",\n")
	}
	buf.WriteString(cols[len(cols)-1])

	if pk != "" {
		buf.WriteString(",\n")
		buf.WriteString(pk)
	}
	if uniq != "" {
		buf.WriteString(",\n")
		buf.WriteString(uniq)
	}
	if fk != "" {
		buf.WriteString(",\n")
		buf.WriteString(fk)
	}
	buf.WriteString("\n)")
	return buf.String()
}

func buildUpdateStmt(tbl string, cols []string, where string) (string, error) {
	if len(cols) == 0 {
		return "", errz.Errorf("no columns provided")
	}

	buf := strings.Builder{}
	buf.WriteString("UPDATE ")
	buf.WriteString(stringz.BacktickQuote(tbl))
	buf.WriteString(" SET ")
	for i, col := range cols {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(stringz.BacktickQuote(col))
		buf.WriteString(" = ?")
	}
	if where != "" {
		buf.WriteString(" WHERE ")
		buf.WriteString(where)
	}

	return buf.String(), nil
}

// renderFuncRowNum renders the rownum() function.
//
// MySQL didn't introduce ROW_NUMBER() until 8.0, and we're still
// trying to support 5.6 and 5.7. So, we're using a hack, as
// described here: https://www.mysqltutorial.org/mysql-row_number/
//
//	SET @row_number = 0;
//	SELECT
//	(@row_number:=@row_number + 1) AS num,
//		actor_id,
//		first_name,
//		last_name
//	FROM actor
//	ORDER BY first_name
//
// The function puts the SET statement into the PreExecStmts fragment,
// which then gets executed before the main body of the query.
//
// For MySQL 8+, we could use the ROW_NUMBER() function, but right now
// the code isn't really set up to execute different impls for different
// driver versions. Although, this is probably something we need to face up to.
func renderFuncRowNum(rc *render.Context, _ *ast.FuncNode) (string, error) {
	// A join's ON clause is rendered before the SELECT fragments are attached.
	if rc.Fragments == nil {
		return "", errz.New("rownum() cannot be used in a join predicate")
	}

	// We use a unique variable name to avoid collisions if there are
	// multiple uses of rownum() in the same query.
	variable := "@row_number_" + stringz.Uniq8()

	rc.Fragments.PreExecStmts = append(rc.Fragments.PreExecStmts, "SET "+variable+" = 0;")
	rc.Fragments.PostExecStmts = append(rc.Fragments.PostExecStmts, "SET "+variable+" = NULL;")

	// e.g. (@row_number_abcd1234:=@row_number_abcd1234 + 1)
	return "(" + variable + ":=" + variable + " + 1)", nil
}

// renderFuncAvg renders avg() as a portable float64. CAST(... AS DOUBLE) was
// only added to CAST()/CONVERT() in MySQL 8.0.17 (MariaDB 10.4.0), so on older
// servers it is a syntax error (ER_PARSE_ERROR 1064). On those, fall back to
// "(inner + 0e0)": the 0e0 double literal promotes the result to DOUBLE on every
// version. avg() stays float64 across all versions (issue #973; #594 for why avg
// is float64). When the server version is unknown, supportsCastAsDouble returns
// false, so avg() renders the universally valid "(inner + 0e0)" rather than SQL
// that only parses on modern servers.
func renderFuncAvg(rc *render.Context, fn *ast.FuncNode) (string, error) {
	inner, err := render.RenderFuncDefault(rc, fn)
	if err != nil {
		return "", err
	}
	if !supportsCastAsDouble(rc.DBSemver) {
		return "(" + inner + " + 0e0)", nil
	}
	return "CAST(" + inner + " AS DOUBLE)", nil
}

func renderFuncContainsBinary(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{Mode: render.LikeContains, Op: "LIKE BINARY"})
}

func renderFuncStartsWithBinary(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{Mode: render.LikeStartsWith, Op: "LIKE BINARY"})
}

func renderFuncEndsWithBinary(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeOp(rc, fn, render.LikeOpts{Mode: render.LikeEndsWith, Op: "LIKE BINARY"})
}

func renderFuncLikeBinary(rc *render.Context, fn *ast.FuncNode) (string, error) {
	return render.RenderLikeRaw(rc, fn, render.LikeRawOpts{Op: "LIKE BINARY"})
}

// renderFuncJSONValue rewrites json_value only when MySQL would reject the
// path. JSON_VALUE requires a literal path, while JSON_EXTRACT accepts the
// CONCAT_WS expression that quoteString emits for a backslash. MariaDB
// accepts path expressions in native JSON_VALUE, so a DBSemver of v10.0.0
// or later skips the rewrite. A path that contains '*' stays on native
// JSON_VALUE so wildcard semantics are preserved.
func renderFuncJSONValue(rc *render.Context, fn *ast.FuncNode) (string, error) {
	children := fn.Children()
	if len(children) != 2 {
		return render.RenderFuncDefault(rc, fn)
	}

	path, ok := jsonValueConstPath(rc, children[1])
	if !ok || !strings.ContainsRune(path, '\\') || strings.ContainsRune(path, '*') {
		return render.RenderFuncDefault(rc, fn)
	}

	// The render context holds only the semver, so v10.0.0 or later is
	// taken to be MariaDB, matching supportsCastAsDouble.
	if semver.Compare(rc.DBSemver, "v10.0.0") >= 0 {
		return render.RenderFuncDefault(rc, fn)
	}

	docSQL, err := render.RenderFuncArg(rc, children[0])
	if err != nil {
		return "", err
	}
	pathSQL, err := render.RenderFuncArg(rc, children[1])
	if err != nil {
		return "", err
	}
	return "json_value(json_extract(" + docSQL + ", " + pathSQL + "), '$')", nil
}

// jsonValueConstPath returns the constant JSON path in node. Function
// arguments are often wrapped in ExprNode, including extra parentheses, so
// a single-child expression is unwrapped in a loop. A missing --arg, or a
// path that is not a string literal or --arg, is not constant.
func jsonValueConstPath(rc *render.Context, node ast.Node) (string, bool) {
	for {
		expr, ok := node.(*ast.ExprNode)
		if !ok {
			break
		}
		children := expr.Children()
		if len(children) != 1 {
			return "", false
		}
		node = children[0]
	}

	switch n := node.(type) {
	case *ast.LiteralNode:
		if n.LiteralType() != ast.LiteralString {
			return "", false
		}
		text := n.Text()
		if len(text) < 2 || text[0] != '"' || text[len(text)-1] != '"' {
			return "", false
		}
		val, err := stringz.DecodeStringLiteralBody(text[1 : len(text)-1])
		if err != nil {
			return "", false
		}
		return val, true
	case *ast.ArgNode:
		if rc.Args == nil {
			return "", false
		}
		// An --argjson value might not be a string.
		val, ok := rc.Args[n.Key()].(string)
		return val, ok
	default:
		return "", false
	}
}

// renderNoMergeHint returns the optimizer hint that keeps MySQL from merging
// the derived table alias into the query that reads from it: see
// render.Renderer.NoMergeHint.
//
// MySQL merges a derived table that it can, such as "SELECT * FROM (...)",
// into the outer query. If a derived table inside the merged one has the
// same alias, MySQL then binds a column that the outer query's ORDER BY,
// GROUP BY or HAVING names in full, such as `actor`.`actor_id`, to a result
// column named actor_id, rather than to the derived table's column.
// It was seen on MySQL 9.7. MariaDB binds the name to the derived table's
// column, with or without the hint, which it accepts.
func renderNoMergeHint(rc *render.Context, alias string) string {
	return "/*+ NO_MERGE(" + rc.Dialect.Enquote(alias) + ") */"
}

// renderBitwiseNot implements render.Renderer.BitwiseNot. In MySQL and MariaDB,
// ~ returns an unsigned 64-bit integer: ~1 is 18446744073709551614, so ~1 = -2
// is false, and ~1 + 2 is out of range. The cast makes it -2, as on most other
// databases.
func renderBitwiseNot(operand string) string {
	return "CAST(~(" + operand + ") AS SIGNED)"
}
