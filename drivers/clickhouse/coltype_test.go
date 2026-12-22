package clickhouse_test

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file is the ClickHouse entry in the column-type test suite. Every SQL
// driver has a coltype_test.go that declares one case per column type and
// hands the cases to the shared harness in testh/typetest. The files share a
// layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - chConfig, the typetest.Config that ties the rest of the file together.
//   - chTypeCases, the case table, then the values and helpers its cases use.
//   - The Config hooks (chColumnDecl, chLiteral, checkCHSettings), each
//     followed by its test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.

// TestColumnTypes checks what sq reports for each ClickHouse column type: the
// inspect fields, the query result kind, and the values read back. The
// expectations record current behavior, including values known to be wrong,
// which carry the issue that tracks them. See typetest and #1368.
//
// TestTypeMapping and its siblings cover the other direction: the ClickHouse
// type sq creates for each kind.
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	typetest.Run(t, chConfig)
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// table. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "ClickHouse 26", typetest.DDLTable{Name: "coltypes", Config: chConfig})
}

// chConfig is the typetest configuration for ClickHouse.
var chConfig = typetest.Config{
	Handle:           sakila.CH,
	RowIDDecl:        "Int32",
	ColumnDecl:       chColumnDecl,
	TableSuffix:      "ENGINE = MergeTree() ORDER BY row_id",
	Cases:            withNullableColumnTypes(chTypeCases),
	CheckSettings:    checkCHSettings,
	Literal:          chLiteral,
	Rebuild:          chRebuild,
	DefaultRoundTrip: true,
	// ClickHouse reads a DateTime literal in the session's time zone, and
	// the literals are UTC.
	DDLPrelude: []string{"SET session_timezone = 'UTC'"},
	// Load the generated DDL in an odd time zone, so a time literal that
	// depends on it fails the check. See typetest.Config.DDLCheckSession.
	DDLCheckSession: []string{"SET session_timezone = '" + typetest.CheckTimeZone + "'"},
}

// chTypeCases are the ClickHouse column-type cases, one per type declaration.
// TestColumnTypes runs them, and TestColumnTypesDDL checks
// testdata/coltypes.ddl against them.
var chTypeCases = []typetest.Case{
	typetest.NewCase("int8", "Int8", fixt.IntZ, int64(math.MaxInt8), "Int8", "Int8", kind.Int).
		WithWantDefault("127"),
	typetest.NewCase("int16", "Int16", fixt.IntZ, int64(math.MaxInt16), "Int16", "Int16", kind.Int).
		WithWantDefault("32767"),
	typetest.NewCase("int32", "Int32", fixt.IntZ, int64(math.MaxInt32), "Int32", "Int32", kind.Int).
		WithWantDefault("2147483647"),
	typetest.NewCase("int64", "Int64", fixt.IntZ, int64(math.MaxInt64), "Int64", "Int64", kind.Int).
		WithWantDefault("9223372036854775807"),
	typetest.NewCase("uint8", "UInt8", fixt.IntZ, int64(math.MaxUint8), "UInt8", "UInt8", kind.Int).
		WithWantDefault("255"),
	typetest.NewCase("uint16", "UInt16", fixt.IntZ, int64(math.MaxUint16), "UInt16", "UInt16", kind.Int).
		WithWantDefault("65535"),
	typetest.NewCase("uint32", "UInt32", fixt.IntZ, int64(math.MaxUint32), "UInt32", "UInt32", kind.Int).
		WithWantDefault("4294967295"),

	// candidate issue (#1388): querying a UInt64 column holding a value above
	// math.MaxInt64 fails, since sq scans UInt64 into int64.
	typetest.NewCase("uint64", "UInt64", fixt.IntZ, typetest.SQL("toUInt64('18446744073709551615')"), "UInt64",
		"UInt64", kind.Int).
		WithWant(typetest.Want{
			QueryErr: typetest.Is(`converting driver.Value type uint64 ("18446744073709551615") to a int64`),
			Val:      typetest.WantNull(),
		}).
		WithWantDefault("toUInt64('18446744073709551615')"),

	// candidate issue (#1388): Int128 is kind text in inspect, and querying it fails:
	// the driver returns a big.Int, which sq can't scan.
	typetest.NewCase("int128", "Int128", fixt.IntZ, typetest.SQL("toInt128('170141183460469231731687303715884105727')"),
		"Int128", "Int128", kind.Text).
		WithWant(typetest.Want{
			QueryErr: typetest.Is("unsupported Scan, storing driver.Value type big.Int into type *string"),
			Val:      typetest.WantNull(),
		}).
		WithWantDefault("toInt128('170141183460469231731687303715884105727')"),

	typetest.NewCase("float32", "Float32", fixt.FloatZ, fixt.Float, "Float32", "Float32", kind.Float).
		WithWantDefault("'7.7'"),
	typetest.NewCase("float64", "Float64", fixt.FloatZ, fixt.Float, "Float64", "Float64", kind.Float).
		WithWantDefault("'7.7'"),

	// candidate issue (#1388): the NOT NULL Decimal columns' values (the NotNull and
	// Defaulted variants) come back as strings, while the nullable column's
	// come back as decimals.
	typetest.NewCase("decimal_9_2", "Decimal(9, 2)", fixt.DecimalZ, chDecimal9_2Max, "Decimal",
		"Decimal(9, 2)", kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(9)), Scale: new(int64(2))}).
		WithPerVariant(typetest.PerVariant{
			NotNull: typetest.Want{
				Zero: typetest.Is[any]("0"),
				Val:  typetest.Is[any]("9999999.99"),
			},
			Defaulted: typetest.Want{Val: typetest.Is[any]("9999999.99")},
		}).
		WithWantVal(decimal.New(999999999, -2)).
		WithWantDefault("'9999999.99'"),
	chDecimalAliasCase("decimal32", "Decimal32(0)", "Decimal(9, 0)", 9, 0),
	chDecimalAliasCase("decimal64", "Decimal64(4)", "Decimal(18, 4)", 18, 4),
	chDecimalAliasCase("decimal128", "Decimal128(0)", "Decimal(38, 0)", 38, 0),
	chDecimalAliasCase("decimal256", "Decimal256(10)", "Decimal(76, 10)", 76, 10),
	typetest.NewCase("bool", "Bool", fixt.BoolZ, fixt.Bool, "Bool", "Bool", kind.Bool).
		WithWantDefault("true"),

	typetest.NewCase("string", "String", fixt.TextZ, fixt.Text, "String", "String", kind.Text).
		WithWantDefault("'seven'"),
	typetest.NewExprCase("default_escaped", "String", `'a\'b\\c'`, `a'b\c`, "String", "String", kind.Text).
		WithWantDefault(`'a\'b\\c'`),
	typetest.NewExprCase("default_empty", "String", "''", "", "String", "String", kind.Text).
		WithWantDefault("''"),
	typetest.NewExprCase("default_null", "Nullable(String)", "NULL", nil, "String", "Nullable(String)", kind.Text).
		WithWant(typetest.Want{Nullable: typetest.Is(true)}).
		WithWantDefault("NULL"),

	// FixedString pads values to its length with zero bytes.
	typetest.NewCase("fixed_string_16", "FixedString(16)", fixt.TextZ, "0123456789abcdef", "FixedString",
		"FixedString(16)", kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantZero(strings.Repeat("\x00", 16)).
		WithWantDefault("'0123456789abcdef'"),
	typetest.NewCase("uuid", "UUID", "00000000-0000-0000-0000-000000000000", "77777777-7777-7777-7777-777777777777",
		"UUID", "UUID", kind.UUID).
		WithWantDefault("'77777777-7777-7777-7777-777777777777'"),
	typetest.NewCase("enum8", "Enum8('alfa' = 1, 'bravo' = 2, 'charlie' = 3)", fixt.EnumAlfa, fixt.EnumBravo,
		"Enum8", "Enum8('alfa' = 1, 'bravo' = 2, 'charlie' = 3)",
		kind.Text).
		WithRebuildExempt("enum labels have no type_params field (#1833)").
		WithWantDefault("'bravo'"),

	// LowCardinality wraps Nullable for the nullable variant. See chColumnDecl.
	typetest.NewCase("low_cardinality_string", "LowCardinality(String)", fixt.TextZ, fixt.Text, "String",
		"LowCardinality(String)", kind.Text).
		WithWantTypeParams(sqlz.TypeParams{LowCardinality: true}).
		WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{
			ColumnType: typetest.Is("LowCardinality(Nullable(String))"),
		}}).
		WithWantDefault("'seven'"),

	typetest.NewCase("date", "Date", fixt.DateZ, fixt.Date, "Date", "Date", kind.Date).
		WithWantDefault("'2017-07-07'"),
	typetest.NewCase("date32", "Date32", fixt.DateZ, fixt.Date, "Date32", "Date32", kind.Date).
		WithWantDefault("'2017-07-07'"),
	typetest.NewCase("datetime", "DateTime", fixt.DatetimeZ, fixt.Datetime, "DateTime", "DateTime", kind.Datetime).
		WithWantDefault("'2017-07-07 07:07:07'"),
	typetest.NewCase("datetime_utc", "DateTime('UTC')", fixt.DatetimeZ, fixt.Datetime, "DateTime",
		"DateTime('UTC')", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{TimeZone: sqlz.TimeZone{Name: "UTC"}}).
		WithWantDefault("'2017-07-07 07:07:07'"),

	// candidate issue (#1388): the milliseconds of a bound DateTime64(3) value are
	// lost on insert: 07:07:07.123 reads back as 07:07:07. Loaded from the
	// DDL file's literal, the value reads back intact, so the loss is in the
	// write, not the read.
	typetest.NewCase("datetime64_3", "DateTime64(3)", fixt.DatetimeZ, chDatetimeMillis, "DateTime64",
		"DateTime64(3)", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(3))}).
		WithWantVal(chDatetimeMillis.Truncate(time.Second)).
		WithWantLiteralVal(chDatetimeMillis).
		WithWantDefault("'2017-07-07 07:07:07.123'"),
	typetest.NewCase("datetime64_utc_0", "DateTime64(0, 'UTC')", fixt.DatetimeZ, fixt.Datetime,
		"DateTime64", "DateTime64(0, 'UTC')", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(0)), TimeZone: sqlz.TimeZone{Name: "UTC"}}).
		WithWantDefault("'2017-07-07 07:07:07'"),

	// candidate issue (#1388): IPv4 and IPv6 are kind text in inspect, but querying
	// them fails: the driver returns a net.IP, which sq can't scan.
	typetest.NewCase("ipv4", "IPv4", "0.0.0.0", "192.168.0.1", "IPv4", "IPv4", kind.Text).
		WithWant(typetest.Want{QueryErr: typetest.Is(chNetIPScanErr)}).
		WithWantDefault("'192.168.0.1'"),
	typetest.NewCase("ipv6", "IPv6", "::", "2001:db8::1", "IPv6", "IPv6", kind.Text).
		WithWant(typetest.Want{QueryErr: typetest.Is(chNetIPScanErr)}).
		WithWantDefault("'2001:db8::1'"),

	// Composite types can't be wrapped in Nullable, so these have only the
	// NOT NULL and Defaulted variants. Array values are flattened to comma-separated text:
	// #545. candidate issue (#1388): querying a Map or Tuple column fails, since the
	// driver returns a Go map or slice, which sq can't scan.
	typetest.NewCase("array_int32", "Array(Int32)", typetest.SQL("[]"), typetest.SQL("[1, 7]"), "Array(Int32)",
		"Array(Int32)", kind.Text).
		WithRebuildExempt("collection shape has no type_params fields (#1836)").
		WithVariants(typetest.NotNull, typetest.Defaulted).
		WithWantZero("").
		WithWantVal("1,7").
		WithIssue("#545").
		WithWantDefault("[1, 7]"),
	typetest.NewCase("map_string_int32", "Map(String, Int32)", typetest.SQL("map()"), typetest.SQL("map('k', 7)"),
		"Map(String, Int32)", "Map(String, Int32)", kind.Text).
		WithRebuildExempt("collection shape has no type_params fields (#1836)").
		WithVariants(typetest.NotNull, typetest.Defaulted).
		WithWant(typetest.Want{
			QueryErr: typetest.Is("unsupported Scan, storing driver.Value type map[string]int32 into type *string"),
			Zero:     typetest.WantNull(),
			Val:      typetest.WantNull(),
		}).
		WithWantDefault("map('k', 7)"),
	typetest.NewCase("tuple", "Tuple(Int32, String)", typetest.SQL("tuple(0, '')"), typetest.SQL("tuple(7, 'seven')"),
		"Tuple(Int32, String)", "Tuple(Int32, String)", kind.Text).
		WithRebuildExempt("collection shape has no type_params fields (#1836)").
		WithVariants(typetest.NotNull, typetest.Defaulted).
		WithWant(typetest.Want{
			QueryErr: typetest.Is("unsupported Scan, storing driver.Value type []interface {} into type *string"),
			Zero:     typetest.WantNull(),
			Val:      typetest.WantNull(),
		}).
		WithWantDefault("tuple(7, 'seven')").
		// Before 26.3, the default is reported without the function name.
		// The change is somewhere after 25.8.
		WithVersionOverrides(typetest.Override{
			Before:     "v26.3.0",
			PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is("(7, 'seven')")}},
		}),

	// Expression defaults.
	// A value that changes every row is checked only as a non-NULL value of
	// its Go type, never against the clock. See typetest.NewExprCase.
	typetest.NewExprCase("expr_now", "DateTime", "now()", typetest.NotNullOf[time.Time](), "DateTime", "DateTime",
		kind.Datetime).
		WithWantDefault("now()"),
	typetest.NewExprCase("expr_now64_3", "DateTime64(3)", "now64(3)", typetest.NotNullOf[time.Time](),
		"DateTime64", "DateTime64(3)", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(3))}).
		WithWantDefault("now64(3)"),
	typetest.NewExprCase("expr_today", "Date", "today()", typetest.NotNullOf[time.Time](), "Date", "Date", kind.Date).
		WithWantDefault("today()"),
	typetest.NewExprCase("expr_generate_uuid_v4", "UUID", "generateUUIDv4()", typetest.NotNullOf[string](), "UUID",
		"UUID", kind.UUID).
		WithWantDefault("generateUUIDv4()"),
	typetest.NewExprCase("expr_generate_uuid_v7", "UUID", "generateUUIDv7()", typetest.NotNullOf[string](), "UUID",
		"UUID", kind.UUID).
		WithMinVer("v24.5.0").
		WithWantDefault("generateUUIDv7()"),
	typetest.NewExprCase("expr_rand", "UInt32", "rand()", typetest.NotNullOf[int64](), "UInt32", "UInt32", kind.Int).
		WithWantDefault("rand()"),
	// currentUser() is the connecting user.
	typetest.NewExprCase("expr_current_user", "String", "currentUser()", "sakila", "String", "String", kind.Text).
		WithWantDefault("currentUser()"),
	typetest.NewExprCase("expr_seven", "Int32", "1 + 6", int64(7), "Int32", "Int32", kind.Int).
		WithWantDefault("1 + 6"),
	typetest.NewExprCase("expr_lower", "String", "lower('SEVEN')", "seven", "String", "String", kind.Text).
		WithWantDefault("lower('SEVEN')"),

	// Identity, sequences and generated columns.
	// ClickHouse has no identity or auto-increment columns. Its generated
	// columns are MATERIALIZED (computed on insert and stored) and ALIAS
	// (computed on read).
	typetest.NewGeneratedCase("gen_mat", "Int64", "MATERIALIZED row_id * 2", [3]any{int64(2), int64(4), int64(6)},
		"Int64", "Int64", kind.Int).
		WithWant(chGenerated("row_id * 2")),
	typetest.NewGeneratedCase("gen_alias", "Int64", "ALIAS row_id * 2", [3]any{int64(2), int64(4), int64(6)},
		"Int64", "Int64", kind.Int).
		WithWant(chGenerated("row_id * 2")),
	typetest.NewGeneratedCase("gen_text", "String", "MATERIALIZED concat('g', toString(row_id))",
		[3]any{"g1", "g2", "g3"}, "String", "String", kind.Text).
		WithWant(chGenerated("concat('g', toString(row_id))")),
}

// These are inputs for the cases that declare a precision: a time with
// fractional seconds, and the largest value a decimal type of that precision
// holds.
var (
	chDatetimeMillis = time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.UTC)
	chDecimal9_2Max  = decimal.RequireFromString("9999999.99")
)

// chNetIPScanErr is the error from querying an IPv4 or IPv6 column.
const chNetIPScanErr = "unsupported Scan, storing driver.Value type net.IP into type *string"

// chGenerated describes the catalog fields of a MATERIALIZED or ALIAS column.
func chGenerated(expr string) typetest.Want {
	return typetest.Want{
		Nullable:      typetest.Is(false),
		GeneratedExpr: typetest.Is(expr),
	}
}

// chDecimalAliasCase checks the canonical Decimal(P, S) form of a storage
// alias. Like the existing Decimal case, the NOT NULL values scan as strings.
func chDecimalAliasCase(name, decl, columnType string, precision, scale int64) typetest.Case {
	return typetest.NewCase(name, decl, fixt.DecimalZ, decimal.NewFromInt(7), "Decimal", columnType, kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: &precision, Scale: &scale}).
		WithPerVariant(typetest.PerVariant{
			NotNull:   typetest.Want{Zero: typetest.Is[any]("0"), Val: typetest.Is[any]("7")},
			Defaulted: typetest.Want{Val: typetest.Is[any]("7")},
		}).
		WithWantDefault("'7'")
}

// chRebuild reconstructs the native declaration from the serialized fields.
func chRebuild(f typetest.TypeFields) string {
	native := f.BaseType
	if p := f.TypeParams; p != nil {
		switch f.BaseType {
		case "FixedString":
			native = fmt.Sprintf("FixedString(%d)", *p.Length)
		case "Decimal":
			native = fmt.Sprintf("Decimal(%d, %d)", *p.Precision, *p.Scale)
		case "DateTime":
			if p.TimeZone.Name != "" {
				native = fmt.Sprintf("DateTime('%s')", p.TimeZone.Name)
			}
		case "DateTime64", "Time64":
			args := strconv.FormatInt(*p.DatetimePrecision, 10)
			if p.TimeZone.Name != "" {
				args += ", '" + p.TimeZone.Name + "'"
			}
			native += "(" + args + ")"
		}
	}
	if f.Nullable {
		native = "Nullable(" + native + ")"
	}
	if f.TypeParams != nil && f.TypeParams.LowCardinality {
		native = "LowCardinality(" + native + ")"
	}
	return native
}

// withNullableColumnTypes returns cases with the expected column_type of each
// nullable column set to Nullable(T), T being the case's column_type, which is
// how ClickHouse reports a nullable column. A case that sets its nullable
// column_type itself is left alone.
func withNullableColumnTypes(cases []typetest.Case) []typetest.Case {
	out := make([]typetest.Case, len(cases))
	for i, c := range cases {
		out[i] = c
		if c.PerVariant.Nullable.ColumnType.Set || !c.Creates(typetest.Nullable) {
			continue
		}
		out[i] = c.WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{
			ColumnType: typetest.Is("Nullable(" + c.Want.ColumnType.Val + ")"),
		}})
	}
	return out
}

// chColumnDecl declares a column the ClickHouse way: columns are NOT NULL by
// default, and a nullable column wraps its type in Nullable(T). For
// LowCardinality(T), which can't be wrapped, the nullable form wraps the inner
// type instead: LowCardinality(Nullable(T)). A generated column is decl
// followed by its clause, such as MATERIALIZED row_id * 2.
func chColumnDecl(decl string, v typetest.Variant, expr string) string {
	switch v {
	case typetest.Defaulted:
		return decl + " DEFAULT " + expr
	case typetest.Generated:
		return decl + " " + expr
	case typetest.Nullable:
		if inner, ok := strings.CutPrefix(decl, "LowCardinality("); ok {
			return "LowCardinality(Nullable(" + inner + ")"
		}
		return "Nullable(" + decl + ")"
	case typetest.NotNull, typetest.Identity:
		return decl
	default:
		return decl
	}
}

// chLiteral renders the inputs ClickHouse writes differently from
// typetest.DefaultLiteral: a DateTime or DateTime64 value as a full date and
// time, which ClickHouse requires for those types even at midnight; and
// decimals and floats as quoted strings. ClickHouse parses a quoted number
// exactly as the column's type. Unquoted, 9999999.99 is read as a float and
// overflows Decimal(9, 2), and once a comment in the VALUES list sends
// ClickHouse to its expression parser, 7.7 reads back from a Nullable(Float32)
// column as NULL. Strings have backslashes escaped, since ClickHouse reads a
// backslash in a string literal as an escape.
func chLiteral(col typetest.Column, v any) (string, bool) {
	switch v := v.(type) {
	case time.Time:
		if strings.HasPrefix(col.Case.Decl, "DateTime") {
			return "'" + v.UTC().Format("2006-01-02 15:04:05.999999999") + "'", true
		}
	case decimal.Decimal:
		return "'" + v.String() + "'", true
	case float64:
		return "'" + strconv.FormatFloat(v, 'g', -1, 64) + "'", true
	case string:
		return "'" + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), "'", "''") + "'", true
	}
	return "", false
}

// TestCHLiteral checks the SQL literal chLiteral renders for a string in the
// generated DDL file: backslashes escaped and single quotes doubled. It needs
// no database.
func TestCHLiteral(t *testing.T) {
	// ClickHouse reads a backslash in a string literal as an escape.
	got, ok := chLiteral(typetest.Column{Case: &typetest.Case{Decl: "String"}}, `a\nb'c`)
	require.True(t, ok)
	require.Equal(t, `'a\\nb''c'`, got)
}

// checkCHSettings verifies that the server's time zone is UTC, as the
// expectations assume: clickhouse-go returns a DateTime column declared
// without a time zone in the server's time zone, and the comparison is
// sensitive to the time.Time's location.
func checkCHSettings(ctx context.Context, db sqlz.DB, serverVer string) error {
	var tz string
	if err := db.QueryRowContext(ctx, "SELECT timezone()").Scan(&tz); err != nil {
		return errz.Err(err)
	}
	if tz != "UTC" {
		return errz.Errorf("ClickHouse %s: server time zone is {%s}, expected {UTC}", serverVer, tz)
	}
	return nil
}
