package bigquery_test

import (
	"encoding/base64"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	gbq "cloud.google.com/go/bigquery"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/bigquery"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file is the BigQuery entry in the column-type test suite. Every SQL
// driver has a coltype_test.go that declares one case per column type and
// hands the cases to the shared harness in testh/typetest. The files share a
// layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - bqConfig, the typetest.Config that ties the rest of the file together.
//   - bqTypeCases, the case table, then the helpers and values its cases use.
//   - The Config hooks (bqRebuild, bqColumnDecl, bqLiteral), each followed by
//     its test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.

// TestColumnTypes checks what sq reports for each BigQuery column type: the
// inspect fields, the query result kind, and the values read back. The
// expectations record current behavior. See typetest and #1368.
//
// The harness creates and fills its tables with raw SQL, which needs a run
// dataset (see Helper.BQWritable).
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	typetest.Run(t, bqConfig)
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// table. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "BigQuery 2026",
		typetest.DDLTable{Name: "coltypes", Config: bqConfig})
}

// bqConfig is the typetest configuration for BigQuery. There's no
// CheckSettings or DDLCheckSession: a connection has no session whose time zone
// could be set, and every TIMESTAMP literal has a UTC offset.
var bqConfig = typetest.Config{
	Handle:           sakila.BQ,
	RowIDDecl:        "INT64 NOT NULL",
	ColumnDecl:       bqColumnDecl,
	Cases:            bqTypeCases,
	Literal:          bqLiteral,
	Rebuild:          bqRebuild,
	DefaultRoundTrip: true,
}

// bqTypeCases are the BigQuery column-type cases, one per type declaration.
// TestColumnTypes runs them, and TestColumnTypesDDL checks
// testdata/coltypes.ddl against them.
var bqTypeCases = []typetest.Case{
	bqCase("int64", "INT64", fixt.IntZ, int64(math.MaxInt64), kind.Int).
		WithWantDefault("9223372036854775807"),
	bqCase("float64", "FLOAT64", fixt.FloatZ, fixt.Float, kind.Float).
		WithWantDefault("7.7"),
	bqCase("numeric", "NUMERIC", fixt.DecimalZ, bqNumericMax, kind.Decimal).
		WithWantDefault("NUMERIC '99999999999999999999999999999.999999999'"),
	bqCase("numeric_5_2", "NUMERIC(5,2)", fixt.DecimalZ, bqNumeric5_2Max, kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}).
		WithWantDefault("NUMERIC '999.99'"),
	bqCase("bignumeric", "BIGNUMERIC", fixt.DecimalZ, bqBigNumericMax, kind.Decimal).
		WithWantDefault("BIGNUMERIC '578960446186580977117854925043439539266.34992332820282019728792003956564819967'"),
	bqCase("bool", "BOOL", fixt.BoolZ, fixt.Bool, kind.Bool).
		WithWantDefault("true"),

	bqCase("string", "STRING", fixt.TextZ, fixt.Text, kind.Text).
		WithWantDefault(`"seven"`),
	bqCase("string_10", "STRING(10)", fixt.TextZ, fixt.Text, kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(10))}).
		WithWantDefault(`"seven"`),
	bqCase("bytes", "BYTES", fixt.BytesZ, fixt.Bytes, kind.Bytes).
		WithWantDefault(`b"\x73\x65\x76\x65\x6e"`),
	bqCase("bytes_10", "BYTES(10)", fixt.BytesZ, fixt.Bytes, kind.Bytes).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(10))}).
		WithWantDefault(`b"\x73\x65\x76\x65\x6e"`),

	bqCase("date", "DATE", fixt.DateZ, fixt.Date, kind.Date).
		WithWantDefault("DATE '2017-07-07'"),
	// A TIME value is a time.Time on 0001-01-01.
	bqCase("time", "TIME", typetest.TimeOfDay(0, 0, 0, 0), typetest.TimeOfDay(7, 7, 7, 123456000), kind.Time).
		WithWantDefault("TIME '07:07:07.123456'"),
	bqCase("datetime", "DATETIME", fixt.DatetimeZ, bqDatetimeMicros, kind.Datetime).
		WithWantDefault("DATETIME '2017-07-07 07:07:07.123456'"),
	bqCase("timestamp", "TIMESTAMP", fixt.DatetimeZ, bqDatetimeMicros, kind.Datetime).
		WithWantDefault("TIMESTAMP '2017-07-07 07:07:07.123456+00:00'"),

	// BigQuery stores JSON without whitespace.
	bqCase("json", "JSON", fixt.JSONZ, fixt.JSON, kind.Text).
		WithWantVal(`{"val":7}`).
		WithWantDefault(`JSON "{\"val\": 7}"`),
	// Google's client loses both minus signs, since the years and the hours are
	// zero.
	bqCase("interval", "INTERVAL", "0-0 0 0:0:0", "-0-1 -3 -0:30:0.500", kind.Text).
		WithWantDefault("INTERVAL '-0-1 -3 -0:30:0.500' YEAR TO SECOND"),
	// BigQuery allows few functions in a default, and ST_GEOGFROMTEXT isn't one.
	bqCase("geography", "GEOGRAPHY", "POINT(0 0)", "POINT(-122.35 47.62)", kind.Text).
		WithDefaultExpr("ST_GEOGPOINT(-122.35, 47.62)").
		WithWantDefault("ST_GEOGPOINT(-122.35, 47.62)"),

	// The driver has no parameter form for the types below, so their inputs are
	// SQL expressions.
	//
	// An ARRAY column can't be declared NOT NULL, and never holds NULL: BigQuery
	// stores an empty array instead.
	bqSQLCase("array_int64", "ARRAY<INT64>", "ARRAY", "[]", "[1, 7]").
		WithRebuildExempt(bqCollectionRebuildExempt).
		WithWantZero("[]").
		WithWantVal("[1, 7]").
		WithVariants(typetest.NotNull, typetest.Defaulted).
		WithWantDefault("[1, 7]"),
	bqSQLCase("array_int64_null", "ARRAY<INT64>", "ARRAY", "[]", "NULL").
		WithRebuildExempt(bqCollectionRebuildExempt).
		WithWantZero("[]").
		WithWantVal("[]").
		WithVariants(typetest.NotNull),
	bqSQLCase("struct_x_y", "STRUCT<x INT64, y STRING>", "STRUCT", "STRUCT(0, '')", "STRUCT(7, 'seven')").
		WithRebuildExempt(bqCollectionRebuildExempt).
		WithWantZero(`{"x": 0, "y": ""}`).
		WithWantVal(`{"x": 7, "y": "seven"}`).
		WithWantDefault("STRUCT(7, 'seven')"),
	bqSQLCase("range_date", "RANGE<DATE>", "RANGE", "RANGE<DATE> '[UNBOUNDED, UNBOUNDED)'",
		"RANGE<DATE> '[1989-11-09, 2017-07-07)'").
		WithRebuildExempt(bqCollectionRebuildExempt).
		WithWantZero("[UNBOUNDED, UNBOUNDED)").
		WithWantVal("[1989-11-09, 2017-07-07)").
		WithWantDefault("RANGE<DATE> '[1989-11-09, 2017-07-07)'"),

	// Expression defaults.
	typetest.NewExprCase("expr_current_timestamp", "TIMESTAMP", "CURRENT_TIMESTAMP()",
		typetest.NotNullOf[time.Time](), "TIMESTAMP", "TIMESTAMP", kind.Datetime).
		WithWantDefault("CURRENT_TIMESTAMP()"),
	typetest.NewExprCase("expr_empty", "STRING", "''", "", "STRING", "STRING", kind.Text).
		WithWantDefault("''"),
	typetest.NewExprCase("expr_quote", "STRING", `'it\'s'`, "it's", "STRING", "STRING", kind.Text).
		WithWantDefault(`'it\'s'`),
	typetest.NewExprCase("expr_backslash", "STRING", `'a\\b'`, `a\b`, "STRING", "STRING", kind.Text).
		WithWantDefault(`'a\\b'`),
}

// bqCollectionRebuildExempt is the rebuild exemption of an ARRAY, STRUCT or
// RANGE column, whose column_type isn't rebuilt from its type fields.
const bqCollectionRebuildExempt = "collection shape has no type_params fields (#1836)"

// These are the largest values of a NUMERIC, a NUMERIC(5,2) and a BIGNUMERIC.
var (
	bqNumericMax    = decimal.RequireFromString("99999999999999999999999999999.999999999")
	bqNumeric5_2Max = decimal.RequireFromString("999.99")
	bqBigNumericMax = decimal.RequireFromString(
		"578960446186580977117854925043439539266.34992332820282019728792003956564819967",
	)
)

// bqDatetimeMicros has microseconds, BigQuery's precision.
var bqDatetimeMicros = fixt.Datetime.Add(123456 * time.Microsecond)

// bqCase returns the case for a column declared as decl. Its inputs are zero,
// val and NULL, each bound as a parameter of the column's type. They're expected
// to read back as zero, val and NULL. The base type is decl without its type
// parameters.
func bqCase(name, decl string, zero, val any, knd kind.Kind) typetest.Case {
	typ, _, _ := strings.Cut(decl, "(")
	return typetest.NewCase(name, decl, bigquery.Param(typ, zero), bigquery.Param(typ, val), typ, decl, knd).
		WithNullInput(bigquery.Param(typ, nil)).
		WithWantZero(zero).
		WithWantVal(val)
}

// bqSQLCase returns the case for a column declared as decl, whose inputs are the
// SQL expressions zero and val, and NULL. The column reads as text.
func bqSQLCase(name, decl, baseType string, zero, val typetest.SQL) typetest.Case {
	return typetest.NewCase(name, decl, zero, val, baseType, decl, kind.Text).
		WithNullInput(typetest.SQL("NULL"))
}

// bqRebuild is BigQuery's rule for rebuilding a column_type from its type
// fields: the base type, followed in parentheses by the length of a STRING or
// BYTES, or the precision and scale of a NUMERIC or BIGNUMERIC.
func bqRebuild(f typetest.TypeFields) string {
	p := f.TypeParams
	switch {
	case p == nil:
		return f.BaseType
	case p.Length != nil:
		return fmt.Sprintf("%s(%d)", f.BaseType, *p.Length)
	case p.Precision != nil && p.Scale != nil:
		return fmt.Sprintf("%s(%d,%d)", f.BaseType, *p.Precision, *p.Scale)
	default:
		return f.BaseType
	}
}

// bqColumnDecl declares a column the BigQuery way: a column is nullable unless
// declared NOT NULL, and BigQuery accepts neither an explicit NULL nor a NOT NULL
// array.
func bqColumnDecl(decl string, v typetest.Variant, expr string) string {
	if v == typetest.Defaulted {
		decl += " DEFAULT " + expr
	}
	if v == typetest.Nullable || strings.HasPrefix(decl, "ARRAY<") {
		return decl
	}
	return decl + " NOT NULL"
}

// bqLiteral renders a parameter from bqCase as a literal of the same type.
func bqLiteral(_ typetest.Column, v any) (string, bool) {
	p, ok := v.(*gbq.QueryParameterValue)
	if !ok {
		return "", false
	}
	text, ok := p.Value.(string)
	if !ok {
		return "NULL", true
	}

	switch typ := p.Type.TypeKind; typ {
	case "INT64", "FLOAT64", "BOOL":
		return text, true
	case "STRING":
		// Go's escapes are valid in BigQuery.
		return strconv.Quote(text), true
	case "BYTES":
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return "", false
		}
		var sb strings.Builder
		for _, c := range b {
			fmt.Fprintf(&sb, `\x%02x`, c)
		}
		return `b"` + sb.String() + `"`, true
	case "JSON":
		return "JSON " + strconv.Quote(text), true
	case "INTERVAL":
		return "INTERVAL '" + text + "' YEAR TO SECOND", true
	case "GEOGRAPHY":
		return "ST_GEOGFROMTEXT('" + text + "')", true
	default:
		return typ + " '" + text + "'", true
	}
}

// TestBQLiteral checks the SQL literals bqLiteral renders for the generated DDL
// file. It needs no database.
func TestBQLiteral(t *testing.T) {
	testCases := []struct {
		typ  string
		in   any
		want string
	}{
		{"INT64", int64(7), "7"},
		{"INT64", nil, "NULL"},
		{"STRING", "a\\n\"b'c", `"a\\n\"b'c"`},
		{"BYTES", []byte{0, 255}, `b"\x00\xff"`},
		{"NUMERIC", decimal.RequireFromString("1.20"), "NUMERIC '1.2'"},
		{"DATE", fixt.Date, "DATE '2017-07-07'"},
		{"DATETIME", bqDatetimeMicros, "DATETIME '2017-07-07 07:07:07.123456'"},
		{"TIMESTAMP", bqDatetimeMicros, "TIMESTAMP '2017-07-07 07:07:07.123456+00:00'"},
		{"JSON", `{"a": 7}`, `JSON "{\"a\": 7}"`},
		{"INTERVAL", "-0-1 0 0:0:0", "INTERVAL '-0-1 0 0:0:0' YEAR TO SECOND"},
		{"GEOGRAPHY", "POINT(1 2)", "ST_GEOGFROMTEXT('POINT(1 2)')"},
	}
	for _, tc := range testCases {
		t.Run(tc.typ+"/"+tc.want, func(t *testing.T) {
			got, ok := bqLiteral(typetest.Column{}, bigquery.Param(tc.typ, tc.in))
			require.True(t, ok)
			require.Equal(t, tc.want, got)
		})
	}
}
