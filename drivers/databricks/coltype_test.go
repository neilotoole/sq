package databricks_test

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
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

// This file is the Databricks entry in the column-type test suite. Every SQL
// driver has a coltype_test.go that declares one case per column type and
// hands the cases to the shared harness in testh/typetest. The files share a
// layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - dbxConfig, the typetest.Config that ties the rest of the file together.
//   - dbxTypeCases, the case table, then the values its cases use.
//   - The Config hooks (dbxRebuild, dbxColumnDecl, dbxLiteral,
//     checkDBXSettings), each followed by its test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.

// TestColumnTypes checks what sq reports for each Databricks column type: the
// inspect fields, the query result kind, and the values read back. The
// expectations record current behavior. See typetest and #1368.
//
// The harness creates and fills its tables with raw SQL, which needs a run
// catalog (see Helper.DBXWritable).
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	typetest.Run(t, dbxConfig)
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// table. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "Databricks 2026",
		typetest.DDLTable{Name: "coltypes", Config: dbxConfig})
}

// dbxConfig is the typetest configuration for Databricks.
var dbxConfig = typetest.Config{
	Handle:    sakila.DBX,
	RowIDDecl: "INT NOT NULL",
	// A Delta table takes column defaults only with this table feature.
	TableSuffix:   "TBLPROPERTIES ('delta.feature.allowColumnDefaults' = 'supported')",
	ColumnDecl:    dbxColumnDecl,
	Cases:         dbxTypeCases,
	CheckSettings: checkDBXSettings,
	Literal:       dbxLiteral,
	Rebuild:       dbxRebuild,
	// Load the generated DDL in an odd time zone, so a time literal that
	// depends on it fails the check. See typetest.Config.DDLCheckSession.
	DDLCheckSession: []string{"SET TIME ZONE '" + typetest.CheckTimeZone + "'"},
}

// dbxTypeCases are the Databricks column-type cases, one per type
// declaration. TestColumnTypes runs them, and TestColumnTypesDDL checks
// testdata/coltypes.ddl against them.
//
// candidate issue (#1388): no column reports its default_value, since
// information_schema.columns.column_default is always NULL on Databricks. The
// default shows only in DESCRIBE TABLE EXTENDED, under "# Column Default
// Values".
var dbxTypeCases = []typetest.Case{
	typetest.NewCase("tinyint", "TINYINT", fixt.IntZ, int64(math.MaxInt8), "tinyint", "tinyint", kind.Int).
		WithWantDefault(""),
	typetest.NewCase("smallint", "SMALLINT", fixt.IntZ, int64(math.MaxInt16), "smallint", "smallint", kind.Int).
		WithWantDefault(""),
	typetest.NewCase("int", "INT", fixt.IntZ, int64(math.MaxInt32), "int", "int", kind.Int).
		WithWantDefault(""),
	typetest.NewCase("bigint", "BIGINT", fixt.IntZ, int64(math.MaxInt64), "bigint", "bigint", kind.Int).
		WithWantDefault(""),

	typetest.NewCase("float", "FLOAT", fixt.FloatZ, fixt.Float, "float", "float", kind.Float).
		WithWantDefault(""),
	typetest.NewCase("double", "DOUBLE", fixt.FloatZ, fixt.Float, "double", "double", kind.Float).
		WithWantDefault(""),
	typetest.NewCase("decimal_10_2", "DECIMAL(10,2)", fixt.DecimalZ, dbxDecimal10_2Max, "decimal", "decimal(10,2)",
		kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(2))}).
		WithWantZero(decimal.New(0, -2)).
		WithWantDefault(""),
	// A bare DECIMAL is decimal(10,0): the zero scale is reported.
	typetest.NewCase("decimal", "DECIMAL", fixt.DecimalZ, dbxDecimal10_0Max, "decimal", "decimal(10,0)",
		kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(0))}).
		WithWantDefault(""),

	typetest.NewCase("string", "STRING", fixt.TextZ, fixt.Text, "string", "string", kind.Text).
		WithWantDefault(""),
	typetest.NewCase("varchar_10", "VARCHAR(10)", fixt.TextZ, fixt.Text, "varchar", "varchar(10)", kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(10))}).
		WithWantDefault(""),
	typetest.NewCase("char_5", "CHAR(5)", fixt.TextZ, fixt.Text, "char", "char(5)", kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(5))}).
		WithWantDefault(""),
	typetest.NewCase("boolean", "BOOLEAN", fixt.BoolZ, fixt.Bool, "boolean", "boolean", kind.Bool).
		WithWantDefault(""),

	typetest.NewCase("date", "DATE", fixt.DateZ, fixt.Date, "date", "date", kind.Date).
		WithWantDefault(""),
	// The driver returns a TIME value as a time.Time on 0001-01-01. A bare
	// TIME is time(6).
	typetest.NewCase("time", "TIME", fixt.TimeOfDayZ, fixt.TimeOfDay, "time", "time(6)", kind.Time).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(6))}).
		WithWantZero(typetest.TimeOfDay(0, 0, 0, 0)).
		WithWantVal(typetest.TimeOfDay(7, 7, 7, 0)).
		WithWantDefault(""),
	typetest.NewCase("time_0", "TIME(0)", fixt.TimeOfDayZ, fixt.TimeOfDay, "time", "time(0)", kind.Time).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(0))}).
		WithWantZero(typetest.TimeOfDay(0, 0, 0, 0)).
		WithWantVal(typetest.TimeOfDay(7, 7, 7, 0)).
		WithWantDefault(""),
	typetest.NewCase("time_3", "TIME(3)", fixt.TimeOfDayZ, fixt.TimeOfDay, "time", "time(3)", kind.Time).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(3))}).
		WithWantZero(typetest.TimeOfDay(0, 0, 0, 0)).
		WithWantVal(typetest.TimeOfDay(7, 7, 7, 0)).
		WithWantDefault(""),
	typetest.NewCase("timestamp", "TIMESTAMP", fixt.DatetimeZ, fixt.Datetime, "timestamp", "timestamp",
		kind.Datetime).
		WithWantDefault(""),
	// TIMESTAMP_LTZ is reported as timestamp. Neither timestamp nor
	// timestamp_ntz has a time zone clause or name in its column_type, so
	// neither reports a time_zone (#1898).
	typetest.NewCase("timestamp_ltz", "TIMESTAMP_LTZ", fixt.DatetimeZ, fixt.Datetime, "timestamp", "timestamp",
		kind.Datetime).
		WithWantDefault(""),
	typetest.NewCase("timestamp_ntz", "TIMESTAMP_NTZ", fixt.DatetimeZ, fixt.Datetime, "timestamp_ntz",
		"timestamp_ntz", kind.Datetime).
		WithWantDefault(""),
	typetest.NewCase("binary", "BINARY", fixt.BytesZ, fixt.Bytes, "binary", "binary", kind.Bytes).
		WithWantDefault(""),

	// Complex types, VARIANT and intervals can't be bound, so their inputs
	// are SQL literals. The driver returns their values as text. Databricks
	// doesn't allow a complex or VARIANT default value, so those cases have
	// no Defaulted column.
	//
	// A complex type's shape is provisional (#1836). A parameter of an element
	// type, as in array<decimal(5,2)>, isn't one of the array's.
	typetest.NewCase("array_int", "ARRAY<INT>", typetest.SQL("array()"), typetest.SQL("array(1, 7)"), "array",
		"array<int>", kind.Text).
		WithRebuildExempt(dbxCollectionRebuildExempt).
		WithWantZero("[]").
		WithWantVal("[1,7]").
		WithVariants(typetest.NotNull, typetest.Nullable),
	typetest.NewCase("array_decimal_5_2", "ARRAY<DECIMAL(5,2)>", typetest.SQL("array()"),
		typetest.SQL("array(1.25, 7.75)"), "array", "array<decimal(5,2)>", kind.Text).
		WithRebuildExempt(dbxCollectionRebuildExempt).
		WithWantZero("[]").
		WithWantVal("[1.25,7.75]").
		WithVariants(typetest.NotNull, typetest.Nullable),
	typetest.NewCase("map_string_int", "MAP<STRING,INT>", typetest.SQL("map()"), typetest.SQL("map('k', 7)"), "map",
		"map<string,int>", kind.Text).
		WithRebuildExempt(dbxCollectionRebuildExempt).
		WithWantZero("{}").
		WithWantVal(`{"k":7}`).
		WithVariants(typetest.NotNull, typetest.Nullable),
	typetest.NewCase("struct_a_int", "STRUCT<a:INT>", typetest.SQL("named_struct('a', 0)"),
		typetest.SQL("named_struct('a', 7)"), "struct", "struct<a:int>", kind.Text).
		WithRebuildExempt(dbxCollectionRebuildExempt).
		WithWantZero(`{"a":0}`).
		WithWantVal(`{"a":7}`).
		WithVariants(typetest.NotNull, typetest.Nullable),
	typetest.NewCase("variant", "VARIANT", typetest.SQL("parse_json('{}')"), typetest.SQL(`parse_json('{"a":7}')`),
		"variant", "variant", kind.Text).
		WithWantZero("{}").
		WithWantVal(`{"a":7}`).
		WithVariants(typetest.NotNull, typetest.Nullable),
	typetest.NewCase("interval_day_second", "INTERVAL DAY TO SECOND",
		typetest.SQL("INTERVAL '0 00:00:00' DAY TO SECOND"), typetest.SQL("INTERVAL '1 02:03:04.5' DAY TO SECOND"),
		"interval day to second", "interval day to second", kind.Text).
		WithWantZero("0 00:00:00.000000000").
		WithWantVal("1 02:03:04.500000000").
		WithWantDefault(""),
}

// dbxCollectionRebuildExempt is the rebuild exemption of an array, map or
// struct column, whose column_type isn't rebuilt from its type fields.
const dbxCollectionRebuildExempt = "collection shape has no type_params fields (#1836)"

// These are the largest values a DECIMAL(10,2) and a DECIMAL(10,0) hold.
var (
	dbxDecimal10_2Max = decimal.RequireFromString("99999999.99")
	dbxDecimal10_0Max = decimal.RequireFromString("9999999999")
)

// dbxRebuild is Databricks's rule for rebuilding a column_type from its type
// fields: the base type, followed in parentheses by the length of a varchar or
// char, the precision and scale of a decimal, or the fractional-second digits
// of a time.
func dbxRebuild(f typetest.TypeFields) string {
	p := f.TypeParams
	switch {
	case p == nil:
		return f.BaseType
	case p.Length != nil:
		return fmt.Sprintf("%s(%d)", f.BaseType, *p.Length)
	case p.Precision != nil && p.Scale != nil:
		return fmt.Sprintf("%s(%d,%d)", f.BaseType, *p.Precision, *p.Scale)
	case p.Precision != nil:
		return fmt.Sprintf("%s(%d)", f.BaseType, *p.Precision)
	case p.DatetimePrecision != nil:
		return fmt.Sprintf("%s(%d)", f.BaseType, *p.DatetimePrecision)
	default:
		return f.BaseType
	}
}

// dbxColumnDecl declares a column the Databricks way: a column is nullable
// unless declared NOT NULL, and Databricks doesn't accept an explicit NULL.
func dbxColumnDecl(decl string, v typetest.Variant, expr string) string {
	switch v {
	case typetest.Nullable:
		return decl
	case typetest.Defaulted:
		return decl + " NOT NULL DEFAULT " + expr
	case typetest.Generated:
		return decl + " " + expr
	case typetest.NotNull, typetest.Identity:
		return decl + " NOT NULL"
	default:
		return decl + " NOT NULL"
	}
}

// dbxLiteral renders the inputs Databricks writes differently from
// typetest.DefaultLiteral: bytes as a hex literal; dates and times as typed
// literals, a TIMESTAMP with an explicit UTC offset, since Databricks reads a
// TIMESTAMP literal without one in the session's time zone; and strings
// with backslashes and single quotes escaped by a backslash, since
// Databricks reads a backslash in a string literal as an escape.
func dbxLiteral(col typetest.Column, v any) (string, bool) {
	switch v := v.(type) {
	case []byte:
		if v == nil {
			return "", false
		}
		return "X'" + hex.EncodeToString(v) + "'", true
	case time.Time:
		v = v.UTC()
		switch col.Case.Decl {
		case "DATE":
			return "DATE'" + v.Format(time.DateOnly) + "'", true
		case "TIMESTAMP_NTZ":
			return "TIMESTAMP_NTZ'" + v.Format("2006-01-02 15:04:05.999999") + "'", true
		default:
			return "TIMESTAMP'" + v.Format("2006-01-02 15:04:05.999999") + "+00:00'", true
		}
	case string:
		return "'" + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), "'", `\'`) + "'", true
	}
	return "", false
}

// TestDBXLiteral checks the SQL literals dbxLiteral renders for the generated
// DDL file. It needs no database.
func TestDBXLiteral(t *testing.T) {
	col := func(decl string) typetest.Column { return typetest.Column{Case: &typetest.Case{Decl: decl}} }
	ts := time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.UTC)

	testCases := []struct {
		decl string
		in   any
		want string
	}{
		{"STRING", `a\nb'c`, `'a\\nb\'c'`},
		{"BINARY", []byte("seven"), "X'736576656e'"},
		{"DATE", fixt.Date, "DATE'2017-07-07'"},
		{"TIMESTAMP", ts, "TIMESTAMP'2017-07-07 07:07:07.123+00:00'"},
		{"TIMESTAMP_NTZ", ts, "TIMESTAMP_NTZ'2017-07-07 07:07:07.123'"},
	}
	for _, tc := range testCases {
		t.Run(tc.decl, func(t *testing.T) {
			got, ok := dbxLiteral(col(tc.decl), tc.in)
			require.True(t, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

// checkDBXSettings verifies that the session time zone is UTC, as the
// expectations assume: the default literals of the Defaulted columns are read
// in the session's time zone when the table is created.
func checkDBXSettings(ctx context.Context, db sqlz.DB, serverVer string) error {
	var tz string
	if err := db.QueryRowContext(ctx, "SELECT current_timezone()").Scan(&tz); err != nil {
		return errz.Err(err)
	}
	if tz != "UTC" && tz != "Etc/UTC" {
		return errz.Errorf("Databricks %s: session time zone is {%s}, expected {UTC}", serverVer, tz)
	}
	return nil
}
