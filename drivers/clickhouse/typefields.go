package clickhouse

import (
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// clickHouseType describes the outer wrappers and the type they enclose.
// Only wrappers that apply to the column itself are peeled off. For example,
// Array(Nullable(Int32)) has nullable elements and is itself non-nullable.
type clickHouseType struct {
	name           string
	args           string
	unwrapped      string
	nullable       bool
	lowCardinality bool
}

// parseClickHouseType reads the native type expression from system.columns or
// the wire. Use the DDL scanner to match parentheses and skip quoted text,
// including field names in tuples and labels in enums.
func parseClickHouseType(native string) clickHouseType {
	var t clickHouseType
	for native = strings.TrimSpace(native); ; native = strings.TrimSpace(t.args) {
		t.unwrapped = native
		t.name, t.args = native, ""
		open := strings.IndexByte(native, '(')
		if open < 0 || chExprEnd(native, open+1, false) != len(native)-1 || native[len(native)-1] != ')' {
			return t
		}
		t.name = strings.TrimSpace(native[:open])
		t.args = strings.TrimSpace(native[open+1 : len(native)-1])

		switch t.name {
		case "LowCardinality":
			t.lowCardinality = true
		case "Nullable":
			t.nullable = true
		default:
			return t
		}
	}
}

func (t clickHouseType) baseType() string {
	switch t.name {
	case "Array", "Map", "Nested", "Tuple", "Variant":
		// Keep the old base_type for collections and composites until #1836.
		return t.unwrapped
	case "JSON":
		if hasTypedJSONPath(t.args) {
			return t.unwrapped
		}
	}
	return t.name
}

// hasTypedJSONPath reports whether the catalog's JSON arguments declare a
// typed path, which keeps its prior base_type under #1836.
func hasTypedJSONPath(args string) bool {
	for args != "" {
		arg := args
		args = ""
		if comma := chExprEnd(arg, 0, true); comma >= 0 {
			arg, args = arg[:comma], strings.TrimSpace(arg[comma+1:])
		}
		if strings.HasPrefix(arg, "SKIP ") {
			continue
		}
		if key, _, ok := strings.Cut(arg, "="); ok {
			switch strings.TrimSpace(key) {
			case "max_dynamic_paths", "max_dynamic_types":
				continue
			}
		}
		return true
	}
	return false
}

func (t clickHouseType) typeParams() *sqlz.TypeParams {
	params := sqlz.TypeParams{LowCardinality: t.lowCardinality}
	first, second := t.args, ""
	if comma := chExprEnd(t.args, 0, true); comma >= 0 && t.args[comma] == ',' {
		first = strings.TrimSpace(t.args[:comma])
		second = strings.TrimSpace(t.args[comma+1:])
	}

	switch t.name {
	case "FixedString":
		params.Length = typeInt(first)
	case "Decimal":
		// SHOW CREATE TABLE and system.columns use Decimal(P, S) for all
		// four Decimal32/64/128/256 aliases.
		params.Precision, params.Scale = typeInt(first), typeInt(second)
	case "DateTime":
		params.TimeZone.Name = typeTimeZone(first)
	case "DateTime64":
		params.DatetimePrecision = typeInt(first)
		params.TimeZone.Name = typeTimeZone(second)
	case "Time64":
		params.DatetimePrecision = typeInt(first)
	}
	if params.IsZero() {
		return nil
	}
	return &params
}

func typeInt(arg string) *int64 {
	n, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// typeTimeZone removes the SQL delimiters from the catalog's time zone name.
func typeTimeZone(arg string) string {
	if len(arg) >= 2 && arg[0] == '\'' && arg[len(arg)-1] == '\'' {
		return arg[1 : len(arg)-1]
	}
	return ""
}

// kind uses the unwrapped type name for both inspect and query results.
// ClickHouse's supported type parameters do not affect the kind.
func (t clickHouseType) kind() kind.Kind {
	switch t.name {
	case "UInt8", "UInt16", "UInt32", "UInt64", "Int8", "Int16", "Int32", "Int64":
		return kind.Int
	case "Float32", "Float64":
		return kind.Float
	case "Bool":
		return kind.Bool
	case "Date", "Date32":
		return kind.Date
	case "DateTime", "DateTime64":
		return kind.Datetime
	case "UUID":
		return kind.UUID
	case "Decimal", "Decimal32", "Decimal64", "Decimal128", "Decimal256":
		return kind.Decimal
	default:
		return kind.Text
	}
}
