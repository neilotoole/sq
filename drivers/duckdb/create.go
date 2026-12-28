package duckdb

import (
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

// createTblKindDefaults maps kind.Kind to the DEFAULT clause used when
// building a CREATE TABLE statement for a column that has a default
// (regardless of NOT NULL).
var createTblKindDefaults = map[kind.Kind]string{ //nolint:exhaustive // kind.Null is intentionally omitted
	kind.Text:     `DEFAULT ''`,
	kind.Int:      `DEFAULT 0`,
	kind.Float:    `DEFAULT 0`,
	kind.Decimal:  `DEFAULT 0`,
	kind.Bool:     `DEFAULT false`,
	kind.Datetime: "DEFAULT '1970-01-01 00:00:00'::TIMESTAMP",
	kind.Date:     "DEFAULT '1970-01-01'::DATE",
	kind.Time:     "DEFAULT '00:00:00'::TIME",
	kind.Bytes:    `DEFAULT ''::BLOB`,
	kind.UUID:     "DEFAULT '00000000-0000-0000-0000-000000000000'",
	kind.Unknown:  `DEFAULT ''`,
}

// buildCreateTableStmt builds a DuckDB CREATE TABLE statement from tblDef. The
// table is named tbl, which may have a schema, rather than tblDef.Name.
// It honors PKColName, NotNull, HasDefault, and Unique. AutoIncrement is
// intentionally ignored: DuckDB has no AUTOINCREMENT keyword (callers wanting
// SERIAL-style behavior use SEQUENCE objects), and a PRIMARY KEY alone is
// sufficient for sq's use cases.
//
// [schema.Column.ForeignKey] is not emitted as a REFERENCES clause. This
// matches postgres / sqlserver / oracle and avoids the topological-sort
// problem that `sq tbl copy` would otherwise hit when destination tables
// are created in arbitrary order. FK relationships declared in the source
// schema are still introspectable on the DuckDB destination via
// `sq inspect` (see drivers/duckdb/metadata.go).
func buildCreateTableStmt(tbl tablefq.T, tblDef *schema.Table) string {
	sb := strings.Builder{}
	sb.WriteString(`CREATE TABLE `)
	sb.WriteString(tblfmt(tbl))
	sb.WriteString(" (\n")

	for i, col := range tblDef.Cols {
		sb.WriteString(`  `)
		sb.WriteString(stringz.DoubleQuote(col.Name))
		sb.WriteRune(' ')
		sb.WriteString(dbTypeNameFromKind(col.Kind))

		if col.Name == tblDef.PKColName {
			sb.WriteString(" PRIMARY KEY")
		}

		if col.HasDefault {
			sb.WriteRune(' ')
			sb.WriteString(createTblKindDefaults[col.Kind])
		}

		if col.NotNull {
			sb.WriteString(" NOT NULL")
		}

		if col.Unique {
			sb.WriteString(" UNIQUE")
		}

		if i < len(tblDef.Cols)-1 {
			sb.WriteRune(',')
		}
		sb.WriteRune('\n')
	}

	sb.WriteRune(')')
	return sb.String()
}

// buildUpdateStmt builds a DuckDB UPDATE statement using $N positional
// placeholders.
func buildUpdateStmt(tbl tablefq.T, cols []string, where string) (string, error) {
	if len(cols) == 0 {
		return "", errz.Errorf("no columns provided for UPDATE")
	}

	sb := strings.Builder{}
	sb.WriteString(`UPDATE `)
	sb.WriteString(tblfmt(tbl))
	sb.WriteString(` SET `)

	for i, col := range cols {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(stringz.DoubleQuote(col))
		sb.WriteString(` = $`)
		// Use 1-based positional placeholders.
		writeInt(&sb, i+1)
	}

	if where != "" {
		sb.WriteString(" WHERE ")
		sb.WriteString(where)
	}

	return sb.String(), nil
}

// writeInt writes a base-10 integer to sb without allocating.
func writeInt(sb *strings.Builder, n int) {
	// Fast path for column counts ≤ 9 (the common case).
	if n >= 0 && n <= 9 {
		_ = sb.WriteByte('0' + byte(n))
		return
	}
	digits := [20]byte{}
	pos := len(digits)
	for n > 0 {
		pos--
		digits[pos] = '0' + byte(n%10)
		n /= 10
	}
	sb.Write(digits[pos:])
}
