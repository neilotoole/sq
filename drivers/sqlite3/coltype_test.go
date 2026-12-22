package sqlite3_test

import (
	"encoding/hex"
	"math"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file is the SQLite entry in the column-type test suite. Every SQL
// driver has a coltype_test.go that declares one case per column type and
// hands the cases to the shared harness in testh/typetest. The files share a
// layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - sl3Config, the typetest.Config that ties the rest of the file together.
//   - sl3TypeCases, the case table, then the values and helpers its cases use.
//   - The Config hooks (sl3DefaultExpr, sl3Literal), each followed by its
//     test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.

// TestColumnTypes checks what sq reports for each SQLite column type: the
// inspect fields, the query result kind, and the values read back. The
// expectations record current behavior, including values known to be wrong,
// which carry the issue that tracks them. See typetest and #1368.
//
// SQLite accepts any type name, and stores values by type affinity rather
// than by the declared type, so the cases include type names SQLite doesn't
// define. SQLite is embedded, so this runs in every CI job, including under
// -short.
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	typetest.Run(t, sl3Config)
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// table. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "SQLite 3", typetest.DDLTable{Name: "coltypes", Config: sl3Config})
}

// sl3Config is the typetest configuration for SQLite.
var sl3Config = typetest.Config{
	Handle:    sakila.SL3,
	RowIDDecl: "INTEGER NOT NULL PRIMARY KEY",
	// An identity case's column is its table's INTEGER PRIMARY KEY, so
	// row_id there isn't a key.
	IdentityRowIDDecl: "INTEGER NOT NULL",
	Cases:             sl3TypeCases,
	Literal:           sl3Literal,
	DefaultExpr:       sl3DefaultExpr,
	DefaultRoundTrip:  true,
	Rebuild: func(f typetest.TypeFields) string {
		return sqlparser.RebuildColumnType(f.BaseType, f.TypeParams)
	},
}

// sl3TypeCases are the SQLite column-type cases, one per type declaration.
// TestColumnTypes runs them, and TestColumnTypesDDL checks
// testdata/coltypes.ddl against them.
var sl3TypeCases = []typetest.Case{
	typetest.NewCase("integer", "INTEGER", fixt.IntZ, int64(math.MaxInt64), "INTEGER", "INTEGER", kind.Int).
		WithWantDefault("9223372036854775807"),
	typetest.NewCase("int", "INT", fixt.IntZ, int64(math.MaxInt32), "INT", "INT", kind.Int).
		WithWantDefault("2147483647"),
	typetest.NewCase("tinyint", "TINYINT", fixt.IntZ, int64(math.MaxInt8), "TINYINT", "TINYINT", kind.Int).
		WithWantDefault("127"),
	typetest.NewCase("bigint", "BIGINT", fixt.IntZ, int64(math.MaxInt64), "BIGINT", "BIGINT", kind.Int).
		WithWantDefault("9223372036854775807"),
	typetest.NewCase("unsigned_big_int", "UNSIGNED BIG INT", fixt.IntZ, int64(7), "UNSIGNED BIG INT",
		"UNSIGNED BIG INT", kind.Int).
		WithWantDefault("7"),
	typetest.NewCase("boolean", "BOOLEAN", fixt.BoolZ, fixt.Bool, "BOOLEAN", "BOOLEAN", kind.Bool).
		WithWantDefault("TRUE"),
	typetest.NewCase("real", "REAL", fixt.FloatZ, fixt.Float, "REAL", "REAL", kind.Float).
		WithWantDefault("7.7"),
	typetest.NewCase("double", "DOUBLE", fixt.FloatZ, fixt.Float, "DOUBLE", "DOUBLE", kind.Float).
		WithWantDefault("7.7"),
	typetest.NewCase("float", "FLOAT", fixt.FloatZ, fixt.Float, "FLOAT", "FLOAT", kind.Float).
		WithWantDefault("7.7"),
	typetest.NewCase("numeric", "NUMERIC", fixt.DecimalZ, fixt.Decimal, "NUMERIC", "NUMERIC", kind.Decimal).
		WithWantDefault("77.77"),
	typetest.NewCase("decimal_10_5", "DECIMAL(10,5)", fixt.DecimalZ, fixt.Decimal, "DECIMAL",
		"DECIMAL(10,5)", kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(5))}).
		WithWantDefault("77.77"),
	typetest.NewCase("decimal_padded", "DECIMAL(05,+02)", fixt.DecimalZ, fixt.Decimal, "DECIMAL",
		"DECIMAL(05,+02)", kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}).
		WithWantRebuiltColumnType("DECIMAL(5,2)").
		WithWantDefault("77.77"),
	typetest.NewCase("decimal_0_0", "DECIMAL(0,0)", fixt.DecimalZ, fixt.Decimal, "DECIMAL",
		"DECIMAL(0,0)", kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(0)), Scale: new(int64(0))}).
		WithWantDefault("77.77"),
	typetest.NewCase("numeric_5", "NUMERIC(5)", fixt.DecimalZ, fixt.Decimal, "NUMERIC", "NUMERIC(5)", kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5))}).
		WithWantDefault("77.77"),

	typetest.NewCase("text", "TEXT", fixt.TextZ, fixt.Text, "TEXT", "TEXT", kind.Text).
		WithWantDefault("'seven'"),
	typetest.NewCase("varchar_16", "VARCHAR(16)", fixt.TextZ, "0123456789abcdef", "VARCHAR", "VARCHAR(16)",
		kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantDefault("'0123456789abcdef'"),
	// The rebuild checks the parsed type fields. SQLite uses the original
	// declaration, including the comment, for affinity.
	typetest.NewCase("varchar_commented", "VARCHAR /* INT */ (16)", fixt.IntZ, int64(7),
		"VARCHAR", "VARCHAR /* INT */ (16)", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantRebuiltColumnType("VARCHAR(16)").
		WithWantDefault("7"),
	typetest.NewCase("char_10", "CHAR(10)", fixt.TextZ, fixt.Text, "CHAR", "CHAR(10)", kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(10))}).
		WithWantDefault("'seven'"),
	typetest.NewCase("clob", "CLOB", fixt.TextZ, fixt.Text, "CLOB", "CLOB", kind.Text).
		WithWantDefault("'seven'"),
	typetest.NewCase("uuid", "UUID", "00000000-0000-0000-0000-000000000000",
		"77777777-7777-7777-7777-777777777777", "UUID", "UUID", kind.UUID).
		WithWantDefault("'77777777-7777-7777-7777-777777777777'"),
	// The declared type is matched case-insensitively, so a column declared
	// lowercase uuid is also kind.UUID.
	typetest.NewCase("uuid_lower", "uuid", "00000000-0000-0000-0000-000000000000",
		"77777777-7777-7777-7777-777777777777", "uuid", "uuid", kind.UUID).
		WithWantDefault("'77777777-7777-7777-7777-777777777777'"),
	// sq creates a kind.UUID column as UUID TEXT, which has TEXT affinity.
	typetest.NewCase("uuid_text", "UUID TEXT", "00000000-0000-0000-0000-000000000000",
		"77777777-7777-7777-7777-777777777777", "UUID TEXT", "UUID TEXT", kind.UUID).
		WithWantDefault("'77777777-7777-7777-7777-777777777777'"),
	typetest.NewCase("blob", "BLOB", fixt.BytesZ, fixt.Bytes, "BLOB", "BLOB", kind.Bytes).
		WithWantDefault("X'736576656e'"),

	typetest.NewCase("date", "DATE", fixt.DateZ, fixt.Date, "DATE", "DATE", kind.Date).
		WithWantDefault("'2017-07-07 00:00:00+00:00'"),
	typetest.NewCase("datetime", "DATETIME", fixt.DatetimeZ, fixt.Datetime, "DATETIME", "DATETIME", kind.Datetime).
		WithWantDefault("'2017-07-07 07:07:07+00:00'"),
	typetest.NewCase("timestamp", "TIMESTAMP", fixt.DatetimeZ, fixt.Datetime, "TIMESTAMP", "TIMESTAMP",
		kind.Datetime).
		WithWantDefault("'2017-07-07 07:07:07+00:00'"),
	typetest.NewCase("time", "TIME", fixt.TimeOfDayZ, fixt.TimeOfDay, "TIME", "TIME", kind.Time).
		WithWantDefault("'07:07:07'"),

	// candidate issue (#1388): JSON has no kind in inspect, but its query result kind
	// is text.
	typetest.NewCase("json", "JSON", fixt.JSONZ, fixt.JSON, "JSON", "JSON", kind.Unknown).
		WithKnownKindMismatch(kind.Text, "#1388").
		WithWantDefault("'{\"val\": 7}'"),

	// A column declared with no type, and one with a type name SQLite doesn't
	// define. Both take any value: here an integer in row 1 and the text
	// "seven" in rows 2 and 3.
	//
	// Untyped columns keep their empty declarations. Their kind comes from
	// the first value, which is 'seven' for the Defaulted variant.
	typetest.NewCase("untyped", "", fixt.IntZ, fixt.Text, "", "", kind.Int).
		WithWantDefault("'seven'").
		WithPerVariant(typetest.PerVariant{Defaulted: typetest.Want{Kind: typetest.Is(kind.Text)}}),
	typetest.NewCase("widget", "WIDGET", fixt.IntZ, fixt.Text, "WIDGET", "WIDGET", kind.Unknown).
		WithKnownKindMismatch(kind.Int, "#1388").
		WithWantDefault("'seven'").
		WithPerVariant(typetest.PerVariant{
			Defaulted: typetest.Want{KindMismatch: typetest.KnownKindMismatch(kind.Text, "#1388")},
		}),

	typetest.NewCase("whatever", "WHATEVER(7, 2)", fixt.TextZ, fixt.Text, "WHATEVER", "WHATEVER(7, 2)", kind.Unknown).
		WithRebuildExempt("free-form type arguments have no type_params fields (#1365)").
		WithKnownKindMismatch(kind.Text, "#1388").
		WithWantDefault("'seven'"),

	typetest.NewCase("parenthesized_name", `" (INTEGER)(7)"`, fixt.TextZ, fixt.Text,
		" (INTEGER)", " (INTEGER)(7)", kind.Unknown).
		WithRebuildExempt("free-form type arguments have no type_params fields (#1365)").
		WithKnownKindMismatch(kind.Text, "#1388").
		WithWantDefault("'seven'"),

	// A value that doesn't match the declared type: SQLite stores the text
	// "seven" in an INTEGER column as text, and querying the column then
	// fails, since the scan type comes from the declared type.
	typetest.NewCase("integer_affinity", "INTEGER", fixt.IntZ, fixt.Text, "INTEGER", "INTEGER", kind.Int).
		WithWant(typetest.Want{QueryErr: typetest.Is(`converting driver.Value type string ("seven") to a int64`)}).
		WithIssue("#1299").
		WithWantDefault("'seven'"),

	// Expression defaults.
	// A value that changes every row is checked only as a non-NULL value of
	// its Go type, never against the clock. See typetest.NewExprCase.
	typetest.NewExprCase("expr_current_timestamp_text", "TEXT", "CURRENT_TIMESTAMP", typetest.NotNullOf[string](),
		"TEXT", "TEXT", kind.Text).
		WithWantDefault("CURRENT_TIMESTAMP"),
	typetest.NewExprCase("expr_current_timestamp_datetime", "DATETIME", "CURRENT_TIMESTAMP",
		typetest.NotNullOf[time.Time](), "DATETIME", "DATETIME", kind.Datetime).
		WithWantDefault("CURRENT_TIMESTAMP"),
	typetest.NewExprCase("expr_current_timestamp_timestamp", "TIMESTAMP", "CURRENT_TIMESTAMP",
		typetest.NotNullOf[time.Time](), "TIMESTAMP", "TIMESTAMP", kind.Datetime).
		WithWantDefault("CURRENT_TIMESTAMP"),
	typetest.NewExprCase("expr_current_date", "DATE", "CURRENT_DATE", typetest.NotNullOf[time.Time](),
		"DATE", "DATE", kind.Date).
		WithWantDefault("CURRENT_DATE"),
	typetest.NewExprCase("expr_current_time", "TIME", "CURRENT_TIME", typetest.NotNullOf[string](),
		"TIME", "TIME", kind.Time).
		WithWantDefault("CURRENT_TIME"),
	typetest.NewExprCase("expr_datetime_now", "TEXT", "(datetime('now'))", typetest.NotNullOf[string](),
		"TEXT", "TEXT", kind.Text).
		WithWantDefault("(datetime('now'))"),
	typetest.NewExprCase("expr_random", "INTEGER", "(random())", typetest.NotNullOf[int64](),
		"INTEGER", "INTEGER", kind.Int).
		WithWantDefault("(random())"),
	typetest.NewExprCase("expr_randomblob", "BLOB", "(randomblob(4))", typetest.NotNullOf[[]byte](),
		"BLOB", "BLOB", kind.Bytes).
		WithWantDefault("(randomblob(4))"),
	typetest.NewExprCase("expr_seven", "INTEGER", "(1 + 6)", int64(7), "INTEGER", "INTEGER", kind.Int).
		WithWantDefault("(1 + 6)"),
	typetest.NewExprCase("expr_lower", "TEXT", "(lower('SEVEN'))", "seven", "TEXT", "TEXT", kind.Text).
		WithWantDefault("(lower('SEVEN'))"),

	typetest.NewExprCase("expr_empty", "TEXT", "''", "", "TEXT", "TEXT", kind.Text).
		WithWantDefault("''"),
	typetest.NewExprCase("expr_apostrophe", "TEXT", "'it''s'", "it's", "TEXT", "TEXT", kind.Text).
		WithWantDefault("'it''s'"),
	typetest.NewExprCase("expr_nested", "INTEGER", "((7))", int64(7), "INTEGER", "INTEGER", kind.Int).
		WithWantDefault("((7))"),

	// Identity, sequences and generated columns.
	// An INTEGER PRIMARY KEY is an alias for the rowid, numbered by SQLite
	// with or without AUTOINCREMENT. Each gets a table of its own.
	typetest.NewIdentityCase("ident_autoinc", "INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER", "INTEGER", kind.Int).
		WithWant(typetest.Want{AutoIncrement: typetest.Is(true)}),
	// candidate issue (#1388): a rowid alias without AUTOINCREMENT is numbered
	// by SQLite too, but isn't flagged AutoIncrement or Identity.
	typetest.NewIdentityCase("ident_rowid", "INTEGER PRIMARY KEY", "INTEGER", "INTEGER", kind.Int),
	typetest.NewGeneratedCase("gen_int_v", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) VIRTUAL",
		[3]any{int64(2), int64(4), int64(6)}, "INTEGER", "INTEGER", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("row_id * 2")}),
	typetest.NewGeneratedCase("gen_int_s", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) STORED",
		[3]any{int64(2), int64(4), int64(6)}, "INTEGER", "INTEGER", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("row_id * 2")}),
	typetest.NewGeneratedCase("gen_text", "TEXT", "GENERATED ALWAYS AS ('g' || row_id) VIRTUAL",
		[3]any{"g1", "g2", "g3"}, "TEXT", "TEXT", kind.Text).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("'g' || row_id")}),
	// candidate issue (#1388): the driver reports no collation.
	typetest.NewCase("coll_nocase", "TEXT COLLATE NOCASE", "", "alfa", "TEXT", "TEXT", kind.Text).
		WithWantDefault("'alfa'").WithWantCollation(""),
}

// sl3DefaultExpr writes lit as the default expression of a Defaulted column:
// as is if it's a plain literal (a number, a quoted string, a blob, TRUE or
// FALSE), and otherwise in parentheses, since SQLite accepts an expression as
// a default only in parentheses.
func sl3DefaultExpr(_ typetest.Column, lit string) string {
	if sl3PlainLiteralRx.MatchString(lit) {
		return lit
	}
	return "(" + lit + ")"
}

// sl3PlainLiteralRx matches a SQLite literal that's valid as a default
// without parentheses.
var sl3PlainLiteralRx = regexp.MustCompile(
	`^(-?[0-9]+(\.[0-9]+)?([eE][-+]?[0-9]+)?|'([^']|'')*'|X'[0-9a-fA-F]*'|TRUE|FALSE)$`,
)

// TestSL3DefaultExpr checks that sl3DefaultExpr leaves a plain literal as is
// and puts any other expression in parentheses. It needs no database.
func TestSL3DefaultExpr(t *testing.T) {
	col := typetest.Column{Case: &typetest.Case{Decl: "INTEGER"}}
	for lit, want := range map[string]string{
		"7":                   "7",
		"-7":                  "-7",
		"7.7":                 "7.7",
		"'seven'":             "'seven'",
		"'it''s'":             "'it''s'",
		"X'7365'":             "X'7365'",
		"TRUE":                "TRUE",
		"'a' || 'b'":          "('a' || 'b')",
		"json_object('a', 1)": "(json_object('a', 1))",
	} {
		require.Equal(t, want, sl3DefaultExpr(col, lit), lit)
	}
}

// sl3Literal renders the inputs SQLite writes differently from
// typetest.DefaultLiteral: bytes, as a blob literal (X'7365'), and a time as
// the same text the sqlite3 driver stores for a bound time.Time
// ('2017-07-07 07:07:07.123+00:00').
func sl3Literal(_ typetest.Column, v any) (string, bool) {
	switch v := v.(type) {
	case []byte:
		if v != nil {
			return "X'" + hex.EncodeToString(v) + "'", true
		}
	case time.Time:
		return "'" + v.UTC().Format("2006-01-02 15:04:05.999999999-07:00") + "'", true
	}
	return "", false
}

// TestSL3Literal checks the SQL literals sl3Literal renders for a time in the
// generated DDL file: the text the sqlite3 driver stores for a bound
// time.Time, in UTC whatever the value's zone, with the time of day kept at
// midnight. It needs no database.
func TestSL3Literal(t *testing.T) {
	col := typetest.Column{Case: &typetest.Case{Decl: "DATETIME"}}

	// The same text the sqlite3 driver stores for a bound time.Time.
	got, ok := sl3Literal(col, time.Date(2017, 7, 7, 0, 0, 0, 0, time.UTC))
	require.True(t, ok)
	require.Equal(t, "'2017-07-07 00:00:00+00:00'", got)
	got, ok = sl3Literal(col, time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.FixedZone("", 3600)))
	require.True(t, ok)
	require.Equal(t, "'2017-07-07 06:07:07.123+00:00'", got)
}
