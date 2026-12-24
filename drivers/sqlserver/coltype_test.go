package sqlserver_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlserver"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file is the SQL Server entry in the column-type test suite. Every SQL
// driver has a coltype_test.go that declares one case per column type and
// hands the cases to the shared harness in testh/typetest. The files share a
// layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - msConfig, the typetest.Config that ties the rest of the file together.
//   - msTypeCases, the case table, then the values and helpers its cases use.
//   - TestColumnTypes_ROWVERSION, for a type that needs a table of its own.
//   - The Config hooks (msLiteral, checkMSSettings), each followed by its
//     test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.

// TestColumnTypes checks what sq reports for each SQL Server column type: the
// inspect fields, the query result kind, and the values read back. The
// expectations record current behavior, including values known to be wrong,
// which carry the issue that tracks them. See typetest and #1368.
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	typetest.Run(t, msConfig)
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// table. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "SQL Server 2022",
		typetest.DDLTable{Name: "coltypes", Config: msConfig})
}

// msConfig is the typetest configuration for SQL Server.
var msConfig = typetest.Config{
	Handle:        sakila.MS,
	RowIDDecl:     "INT NOT NULL PRIMARY KEY",
	Cases:         msTypeCases,
	CheckSettings: checkMSSettings,
	Literal:       msLiteral,
	Rebuild:       msRebuild,

	DefaultRoundTrip: true,
}

// msRebuild is SQL Server's rule for rebuilding a column_type from its type
// fields. It's the driver's own formatter, checked against the column_type
// each case writes out.
func msRebuild(f typetest.TypeFields) string {
	return sqlserver.FormatColumnType(f.BaseType, f.TypeSchema, f.TypeParams)
}

// msTypeCases are the SQL Server column-type cases. A type that takes a
// parameter reports the value the catalog stores, including a default the
// engine filled in: DATETIME2 is datetime2(7), with datetime_precision 7. A
// type whose precision is fixed, such as int, datetime or float, reports
// none, although the catalog has a value for it (#1365). ROWVERSION isn't
// here: see TestColumnTypes_ROWVERSION.
var msTypeCases = []typetest.Case{
	typetest.NewCase("bit", "BIT", fixt.BoolZ, fixt.Bool, "bit", "bit", kind.Bool).
		WithWantDefault("((1))"),
	typetest.NewCase("tinyint", "TINYINT", fixt.IntZ, int64(math.MaxUint8), "tinyint", "tinyint", kind.Int).
		WithWantDefault("((255))"),
	typetest.NewCase("smallint", "SMALLINT", fixt.IntZ, int64(math.MaxInt16), "smallint", "smallint", kind.Int).
		WithWantDefault("((32767))"),
	typetest.NewCase("int", "INT", fixt.IntZ, int64(math.MaxInt32), "int", "int", kind.Int).
		WithWantDefault("((2147483647))"),
	typetest.NewCase("bigint", "BIGINT", fixt.IntZ, int64(math.MaxInt64), "bigint", "bigint", kind.Int).
		WithWantDefault("((9223372036854775807.))"),

	// DECIMAL is DECIMAL(18,0): SQL Server rounds 77.77 to 78.
	typetest.NewCase("decimal", "DECIMAL", fixt.DecimalZ, fixt.Decimal, "decimal", "decimal(18,0)", kind.Decimal).
		WithWantTypeParams(msPrecScale(18, 0)).
		WithWantVal(decimal.New(78, 0)).
		WithWantDefault("((77.77))"),
	typetest.NewCase("decimal_5_2", "DECIMAL(5,2)", fixt.DecimalZ, msDecimal5_2Max, "decimal", "decimal(5,2)",
		kind.Decimal).
		WithWantTypeParams(msPrecScale(5, 2)).
		WithWantZero(decimal.New(0, -2)).
		WithWantDefault("((999.99))"),
	typetest.NewCase("decimal_10", "DECIMAL(10)", fixt.DecimalZ, msDecimal10Max, "decimal", "decimal(10,0)",
		kind.Decimal).
		WithWantTypeParams(msPrecScale(10, 0)).
		WithWantDefault("((9999999999.))"),
	typetest.NewCase("numeric", "NUMERIC", fixt.DecimalZ, fixt.Decimal, "numeric", "numeric(18,0)", kind.Decimal).
		WithWantTypeParams(msPrecScale(18, 0)).
		WithWantVal(decimal.New(78, 0)).
		WithWantDefault("((77.77))"),

	// MONEY and SMALLMONEY have a scale of 4.
	typetest.NewCase("money", "MONEY", fixt.MoneyZ, fixt.Money, "money", "money", kind.Decimal).
		WithWantZero(decimal.New(0, -4)).
		WithWantVal(decimal.New(777700, -4)).
		WithWantDefault("((77.77))"),
	typetest.NewCase("smallmoney", "SMALLMONEY", fixt.MoneyZ, fixt.Money, "smallmoney", "smallmoney",
		kind.Decimal).
		WithWantZero(decimal.New(0, -4)).
		WithWantVal(decimal.New(777700, -4)).
		WithWantDefault("((77.77))"),

	typetest.NewCase("float", "FLOAT", fixt.FloatZ, fixt.Float, "float", "float", kind.Float).
		WithWantDefault("((7.7))"),

	// FLOAT(24) is REAL, which is single precision.
	typetest.NewCase("float_24", "FLOAT(24)", fixt.FloatZ, fixt.Float, "real", "real", kind.Float).
		WithWantVal(float64(float32(fixt.Float))).
		WithWantDefault("((7.7))"),
	typetest.NewCase("real", "REAL", fixt.FloatZ, fixt.Float, "real", "real", kind.Float).
		WithWantVal(float64(float32(fixt.Float))).
		WithWantDefault("((7.7))"),

	typetest.NewCase("date", "DATE", fixt.DateZ, fixt.Date, "date", "date", kind.Date).
		WithWantDefault("('2017-07-07T00:00:00')"),
	typetest.NewCase("datetime", "DATETIME", fixt.DatetimeZ, fixt.Datetime, "datetime", "datetime",
		kind.Datetime).
		WithWantDefault("('2017-07-07T07:07:07')"),
	typetest.NewCase("datetime2", "DATETIME2", fixt.DatetimeZ, fixt.Datetime, "datetime2", "datetime2(7)",
		kind.Datetime).
		WithWantTypeParams(msDatetimePrec(7)).
		WithWantDefault("('2017-07-07T07:07:07')"),
	typetest.NewCase("datetime2_3", "DATETIME2(3)", fixt.DatetimeZ, msDatetimeMillis, "datetime2", "datetime2(3)",
		kind.Datetime).
		WithWantTypeParams(msDatetimePrec(3)).
		WithWantDefault("('2017-07-07T07:07:07.123')"),

	// SMALLDATETIME has minute precision: 07:07:07 is stored as 07:07:00.
	typetest.NewCase("smalldatetime", "SMALLDATETIME", fixt.DatetimeZ, fixt.Datetime, "smalldatetime",
		"smalldatetime", kind.Datetime).
		WithWantVal(fixt.Datetime.Truncate(time.Minute)).
		WithWantDefault("('2017-07-07T07:07:07')"),

	// DATETIMEOFFSET values come back in a fixed zone with no name.
	typetest.NewCase("datetimeoffset", "DATETIMEOFFSET", fixt.DatetimeZ, fixt.Datetime, "datetimeoffset",
		"datetimeoffset(7)", kind.Datetime).
		WithWantTypeParams(msDatetimePrec(7)).
		WithWantZero(fixt.DatetimeZ.In(time.FixedZone("", 0))).
		WithWantVal(fixt.Datetime.In(time.FixedZone("", 0))).
		WithWantDefault("('2017-07-07T07:07:07+00:00')"),

	// TIME values come back as a time.Time on 0001-01-01.
	typetest.NewCase("time", "TIME", fixt.TimeOfDayZ, fixt.TimeOfDay, "time", "time(7)", kind.Time).
		WithWantTypeParams(msDatetimePrec(7)).
		WithWantZero(typetest.TimeOfDay(0, 0, 0, 0)).
		WithWantVal(typetest.TimeOfDay(7, 7, 7, 0)).
		WithWantDefault("(N'07:07:07')"),
	typetest.NewCase("time_3", "TIME(3)", fixt.TimeOfDayZ, "12:34:56.789", "time", "time(3)", kind.Time).
		WithWantTypeParams(msDatetimePrec(3)).
		WithWantZero(typetest.TimeOfDay(0, 0, 0, 0)).
		WithWantVal(typetest.TimeOfDay(12, 34, 56, 789000000)).
		WithWantDefault("(N'12:34:56.789')"),

	// CHAR and NCHAR pad values to their length with spaces.
	typetest.NewCase("char_255", "CHAR(255)", fixt.TextZ, fixt.Text, "char", "char(255)", kind.Text).
		WithWantTypeParams(msLength(255)).
		WithWantZero(typetest.SpacePadded(fixt.TextZ, msFixedLen)).
		WithWantVal(typetest.SpacePadded(fixt.Text, msFixedLen)).
		WithWantDefault("(N'seven')"),
	typetest.NewCase("varchar_16", "VARCHAR(16)", fixt.TextZ, "0123456789abcdef", "varchar", "varchar(16)",
		kind.Text).
		WithWantTypeParams(msLength(16)).
		WithWantDefault("(N'0123456789abcdef')"),
	typetest.NewCase("varchar_max", "VARCHAR(MAX)", fixt.TextZ, fixt.Text, "varchar", "varchar(max)", kind.Text).
		WithWantTypeParams(msLengthMax).
		WithWantDefault("(N'seven')"),
	typetest.NewCase("text", "TEXT", fixt.TextZ, fixt.Text, "text", "text", kind.Text).
		WithWantDefault("(N'seven')"),
	typetest.NewCase("nchar_255", "NCHAR(255)", fixt.TextZ, fixt.Text, "nchar", "nchar(255)", kind.Text).
		WithWantTypeParams(msLength(255)).
		WithWantZero(typetest.SpacePadded(fixt.TextZ, msFixedLen)).
		WithWantVal(typetest.SpacePadded(fixt.Text, msFixedLen)).
		WithWantDefault("(N'seven')"),
	typetest.NewCase("nvarchar_255", "NVARCHAR(255)", fixt.TextZ, fixt.Text, "nvarchar", "nvarchar(255)",
		kind.Text).
		WithWantTypeParams(msLength(255)).
		WithWantDefault("(N'seven')"),
	typetest.NewCase("nvarchar_max", "NVARCHAR(MAX)", fixt.TextZ, fixt.Text, "nvarchar", "nvarchar(max)",
		kind.Text).
		WithWantTypeParams(msLengthMax).
		WithWantDefault("(N'seven')"),
	typetest.NewCase("ntext", "NTEXT", fixt.TextZ, fixt.Text, "ntext", "ntext", kind.Text).
		WithWantDefault("(N'seven')"),

	// String literals that a default_value must quote and escape to be
	// DDL-ready (#1365's spec, D18): one with a quote, which SQL Server
	// doubles, and one with a backslash, which it doesn't escape. The empty
	// string is the Zero input of every text case, so its case has only the
	// Defaulted column.
	typetest.NewCase("nvarchar_quote", "NVARCHAR(16)", fixt.TextZ, "it's", "nvarchar", "nvarchar(16)", kind.Text).
		WithWantTypeParams(msLength(16)).
		WithWantDefault("(N'it''s')"),
	typetest.NewCase("nvarchar_backslash", "NVARCHAR(16)", fixt.TextZ, `a\b`, "nvarchar", "nvarchar(16)",
		kind.Text).
		WithWantTypeParams(msLength(16)).
		WithWantDefault(`(N'a\b')`),
	typetest.NewCase("nvarchar_empty", "NVARCHAR(16)", fixt.TextZ, "", "nvarchar", "nvarchar(16)", kind.Text).
		WithVariants(typetest.Defaulted).
		WithWantTypeParams(msLength(16)).
		WithWantDefault("(N'')"),

	// go-mssqldb sends a Go nil as an nvarchar NULL, which binary columns
	// reject, so these bind []byte(nil) for NULL instead. See
	// Test_MSSQLDB_DriverIssue196. BINARY also pads values to its length
	// with zero bytes.
	typetest.NewCase("binary_255", "BINARY(255)", fixt.BytesZ, fixt.Bytes, "binary", "binary(255)", kind.Bytes).
		WithWantTypeParams(msLength(255)).
		WithNullInput([]byte(nil)).
		WithWantZero(typetest.ZeroPadded(fixt.BytesZ, msFixedLen)).
		WithWantVal(typetest.ZeroPadded(fixt.Bytes, msFixedLen)).
		WithWantDefault("(0x736576656E)"),
	typetest.NewCase("varbinary_255", "VARBINARY(255)", fixt.BytesZ, fixt.Bytes, "varbinary", "varbinary(255)",
		kind.Bytes).
		WithWantTypeParams(msLength(255)).
		WithNullInput([]byte(nil)).
		WithWantDefault("(0x736576656E)"),
	typetest.NewCase("varbinary_max", "VARBINARY(MAX)", fixt.BytesZ, fixt.Bytes, "varbinary", "varbinary(max)",
		kind.Bytes).
		WithWantTypeParams(msLengthMax).
		WithNullInput([]byte(nil)).
		WithWantDefault("(0x736576656E)"),
	typetest.NewCase("image", "IMAGE", fixt.BytesZ, fixt.Bytes, "image", "image", kind.Bytes).
		WithNullInput([]byte(nil)).
		WithWantDefault("(0x736576656E)"),

	typetest.NewCase("uniqueidentifier", "UNIQUEIDENTIFIER", "00000000-0000-0000-0000-000000000000",
		"77777777-7777-7777-7777-777777777777", "uniqueidentifier", "uniqueidentifier", kind.UUID).
		WithWantDefault("(N'77777777-7777-7777-7777-777777777777')"),

	typetest.NewCase("xml", "XML", "", "<val>7</val>", "xml", "xml", kind.Text).
		WithWantDefault("(N'<val>7</val>')"),

	// SQL_VARIANT holds values of other types, each with its own base type.
	// The Zero input is an integer and the Val input a string.
	//
	// candidate issue (#1388): the integer reads back as int64 from the NOT NULL
	// column, but as the string "0" from the nullable column.
	typetest.NewCase("sql_variant", "SQL_VARIANT", fixt.IntZ, fixt.Text, "sql_variant", "sql_variant",
		kind.Unknown).
		WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{Zero: typetest.Is[any]("0")}}).
		WithWantDefault("(N'seven')"),

	// candidate issue (#1388): the CLR types HIERARCHYID, GEOMETRY and GEOGRAPHY have
	// no kind, and their values come back as a string of their raw
	// serialized bytes.
	typetest.NewCase("hierarchyid", "HIERARCHYID", typetest.SQL("hierarchyid::Parse('/')"),
		typetest.SQL("hierarchyid::Parse('/1/')"), "hierarchyid", "hierarchyid", kind.Unknown).
		WithWantZero("").
		WithWantVal("X").
		WithWantDefault("([hierarchyid]::Parse('/1/'))"),
	typetest.NewCase("geometry", "GEOMETRY", typetest.SQL("geometry::STGeomFromText('POINT(1 1)', 0)"),
		typetest.SQL("geometry::STGeomFromText('POINT(2 2)', 0)"), "geometry", "geometry", kind.Unknown).
		WithWantZero(msSRID0 + msPoint11).
		WithWantVal(msSRID0 + msPoint22).
		WithWantDefault("([geometry]::STGeomFromText('POINT(2 2)',(0)))"),
	typetest.NewCase("geography", "GEOGRAPHY", typetest.SQL("geography::STGeomFromText('POINT(1 1)', 4326)"),
		typetest.SQL("geography::STGeomFromText('POINT(2 2)', 4326)"), "geography", "geography",
		kind.Unknown).
		WithWantZero(msSRID4326 + msPoint11).
		WithWantVal(msSRID4326 + msPoint22).
		WithWantDefault("([geography]::STGeomFromText('POINT(2 2)',(4326)))"),

	// Expression defaults.
	// A value that changes every row is checked only as a non-NULL value of
	// its Go type, never against the clock. See typetest.NewExprCase.
	typetest.NewExprCase("expr_getdate", "DATETIME", "GETDATE()", typetest.NotNullOf[time.Time](), "datetime",
		"datetime", kind.Datetime).
		WithWantDefault("(getdate())"),
	typetest.NewExprCase("expr_current_timestamp", "DATETIME", "CURRENT_TIMESTAMP", typetest.NotNullOf[time.Time](),
		"datetime", "datetime", kind.Datetime).
		WithWantDefault("(getdate())"),
	typetest.NewExprCase("expr_sysdatetime", "DATETIME2", "SYSDATETIME()", typetest.NotNullOf[time.Time](),
		"datetime2", "datetime2(7)", kind.Datetime).
		WithWantTypeParams(msDatetimePrec(7)).
		WithWantDefault("(sysdatetime())"),
	typetest.NewExprCase("expr_sysutcdatetime", "DATETIME2", "SYSUTCDATETIME()", typetest.NotNullOf[time.Time](),
		"datetime2", "datetime2(7)", kind.Datetime).
		WithWantTypeParams(msDatetimePrec(7)).
		WithWantDefault("(sysutcdatetime())"),
	typetest.NewExprCase("expr_sysdatetimeoffset", "DATETIMEOFFSET", "SYSDATETIMEOFFSET()",
		typetest.NotNullOf[time.Time](), "datetimeoffset", "datetimeoffset(7)", kind.Datetime).
		WithWantTypeParams(msDatetimePrec(7)).
		WithWantDefault("(sysdatetimeoffset())"),
	typetest.NewExprCase("expr_cast_getdate_date", "DATE", "CAST(GETDATE() AS DATE)", typetest.NotNullOf[time.Time](),
		"date", "date", kind.Date).
		WithWantDefault("(CONVERT([date],getdate()))"),
	typetest.NewExprCase("expr_newid", "UNIQUEIDENTIFIER", "NEWID()", typetest.NotNullOf[string](),
		"uniqueidentifier", "uniqueidentifier", kind.UUID).
		WithWantDefault("(newid())"),
	typetest.NewExprCase("expr_newsequentialid", "UNIQUEIDENTIFIER", "NEWSEQUENTIALID()",
		typetest.NotNullOf[string](), "uniqueidentifier", "uniqueidentifier", kind.UUID).
		WithWantDefault("(newsequentialid())"),
	typetest.NewExprCase("expr_rand", "FLOAT", "RAND()", typetest.NotNullOf[float64](), "float", "float",
		kind.Float).
		WithWantDefault("(rand())"),
	// The value is the connecting login's name, so it's checked only as a
	// string.
	typetest.NewExprCase("expr_suser_sname", "NVARCHAR(128)", "SUSER_SNAME()", typetest.NotNullOf[string](),
		"nvarchar", "nvarchar(128)", kind.Text).
		WithWantTypeParams(msLength(128)).
		WithWantDefault("(suser_sname())"),
	typetest.NewExprCase("expr_seven", "INT", "(1 + 6)", int64(7), "int", "int", kind.Int).
		WithWantDefault("((1)+(6))"),
	typetest.NewExprCase("expr_lower", "NVARCHAR(20)", "LOWER(N'SEVEN')", "seven", "nvarchar", "nvarchar(20)",
		kind.Text).
		WithWantTypeParams(msLength(20)).
		WithWantDefault("(lower(N'SEVEN'))"),

	// Identity, sequences and generated columns.
	// A table can have one IDENTITY column, so each identity or sequence case
	// gets a table of its own.
	typetest.NewIdentityCase("ident_tinyint", "TINYINT IDENTITY(1,1)", "tinyint", "tinyint", kind.Int).
		WithWant(msIdentity),
	typetest.NewIdentityCase("ident_smallint", "SMALLINT IDENTITY(1,1)", "smallint", "smallint", kind.Int).
		WithWant(msIdentity),
	typetest.NewIdentityCase("ident_int", "INT IDENTITY(1,1)", "int", "int", kind.Int).
		WithWant(msIdentity),
	typetest.NewIdentityCase("ident_bigint", "BIGINT IDENTITY(1,1)", "bigint", "bigint", kind.Int).
		WithWant(msIdentity),
	typetest.NewIdentityCase("ident_decimal", "DECIMAL(10,0) IDENTITY(1,1)", "decimal", "decimal(10,0)", kind.Decimal).
		WithWantTypeParams(msPrecScale(10, 0)).
		WithWant(msIdentity).
		WithWant(typetest.Want{Rows: typetest.Is([3]any{decimal.New(1, 0), decimal.New(2, 0), decimal.New(3, 0)})}),
	// An INT sequence starts at its minimum unless told otherwise.
	typetest.NewIdentityCase("seq_int", "INT DEFAULT NEXT VALUE FOR {table}_seq", "int", "int", kind.Int).
		WithWant(typetest.Want{Default: typetest.Is("(NEXT VALUE FOR [" + typetest.TableToken + "_seq])")}).
		WithSetup("CREATE SEQUENCE {table}_seq AS INT START WITH 1").
		WithTeardown("DROP SEQUENCE {table}_seq"),
	// A computed column has no declared type.
	typetest.NewGeneratedCase("gen_int", "", "AS (row_id * 2)", [3]any{int64(2), int64(4), int64(6)}, "int",
		"int", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("([row_id]*(2))")}),
	typetest.NewGeneratedCase("gen_int_p", "", "AS (row_id * 2) PERSISTED", [3]any{int64(2), int64(4), int64(6)},
		"int", "int", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("([row_id]*(2))")}),
	// CONCAT never returns NULL, so SQL Server makes the column NOT NULL.
	typetest.NewGeneratedCase("gen_text", "", "AS (CONCAT('g', row_id))", [3]any{"g1", "g2", "g3"}, "varchar",
		"varchar(13)", kind.Text).
		WithWantTypeParams(msLength(13)).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("(concat('g',[row_id]))"), Nullable: typetest.Is(false)}),
	typetest.NewCase("coll_bin", "NVARCHAR(16) COLLATE Latin1_General_BIN", fixt.TextZ, fixt.Text, "nvarchar",
		"nvarchar(16)", kind.Text).
		WithWantTypeParams(msLength(16)).
		WithWantDefault("(N'seven')").
		WithWantCollation("Latin1_General_BIN"),
}

// These are inputs for the cases that declare a precision: a time with
// fractional seconds, and the largest value a decimal type of that precision
// holds.
var (
	msDatetimeMillis = time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.UTC)
	msDecimal5_2Max  = decimal.RequireFromString("999.99")
	msDecimal10Max   = decimal.RequireFromString("9999999999")
)

// These return a case's expected type_params: a length, the MAX length, a
// precision and scale, and a fractional-second precision.
func msLength(n int64) sqlz.TypeParams { return sqlz.TypeParams{Length: &n} }

var msLengthMax = sqlz.TypeParams{LengthMax: true}

func msPrecScale(precision, scale int64) sqlz.TypeParams {
	return sqlz.TypeParams{Precision: &precision, Scale: &scale}
}

func msDatetimePrec(n int64) sqlz.TypeParams { return sqlz.TypeParams{DatetimePrecision: &n} }

// msFixedLen is the length of the fixed-length CHAR, NCHAR and BINARY
// cases, which pad their values to it.
const msFixedLen = 255

// These are the pieces of how a GEOMETRY or GEOGRAPHY column holding a point
// reads back today: a string of SQL Server's serialized form, a 4-byte
// little-endian SRID (msSRID0, msSRID4326), then version 1, a point flag, and
// x and y as little-endian float64 (msPoint11 is POINT(1 1), msPoint22 is
// POINT(2 2)).
const (
	msSRID0    = "\x00\x00\x00\x00"
	msSRID4326 = "\xe6\x10\x00\x00"
	msPoint11  = "\x01\x0c" + "\x00\x00\x00\x00\x00\x00\xf0?" + "\x00\x00\x00\x00\x00\x00\xf0?"
	msPoint22  = "\x01\x0c" + "\x00\x00\x00\x00\x00\x00\x00@" + "\x00\x00\x00\x00\x00\x00\x00@"
)

// msIdentity is what an IDENTITY column expects beyond its type.
var msIdentity = typetest.Want{Identity: typetest.Is(true)}

// TestColumnTypes_AliasType covers alias types (CREATE TYPE ... FROM),
// which the main table can't: each type must exist before the table that
// uses it, and only an identity case runs setup statements. A column of an
// alias type reports the alias in base_type, its schema in type_schema, the
// schema-qualified name in column_type, and the system type under it in
// underlying_type. Its kind is the system type's (#1365).
func TestColumnTypes_AliasType(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.MS) {
		t.Skipf("source %s not configured", sakila.MS)
	}
	db := th.OpenDB(th.Source(sakila.MS))

	// The sakila database is shared, so the types are named uniquely, as the
	// test tables are. typetest.Run drops its tables before these cleanups
	// run, so nothing uses a type when it's dropped.
	createType := func(name, decl string) {
		_, err := db.ExecContext(th.Context, "CREATE TYPE dbo."+name+" FROM "+decl)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := db.ExecContext(context.Background(), "DROP TYPE dbo."+name)
			require.NoError(t, err)
		})
	}
	ssn := stringz.UniqTableName("ssn")
	createType(ssn, "VARCHAR(11)")
	amount := stringz.UniqTableName("amount")
	createType(amount, "DECIMAL(5,2)")
	notes := stringz.UniqTableName("notes")
	createType(notes, "NVARCHAR(MAX)")

	cfg := msConfig
	cfg.Cases = []typetest.Case{
		typetest.NewCase("alias_ssn", "dbo."+ssn, fixt.TextZ, "123-45-6789", ssn, "dbo."+ssn, kind.Text).
			WithWantTypeSchema("dbo").
			WithWantUnderlyingType(sqlz.TypeInfo{
				BaseType: "varchar", ColumnType: "varchar(11)", TypeParams: new(msLength(11)),
			}).
			WithWantDefault("(N'123-45-6789')"),
		typetest.NewCase("alias_amount", "dbo."+amount, fixt.DecimalZ, msDecimal5_2Max, amount, "dbo."+amount,
			kind.Decimal).
			WithWantTypeSchema("dbo").
			WithWantUnderlyingType(sqlz.TypeInfo{
				BaseType: "decimal", ColumnType: "decimal(5,2)", TypeParams: new(msPrecScale(5, 2)),
			}).
			WithWantZero(decimal.New(0, -2)).
			WithWantDefault("((999.99))"),
		typetest.NewCase("alias_notes", "dbo."+notes, fixt.TextZ, fixt.Text, notes, "dbo."+notes, kind.Text).
			WithWantTypeSchema("dbo").
			WithWantUnderlyingType(sqlz.TypeInfo{
				BaseType: "nvarchar", ColumnType: "nvarchar(max)", TypeParams: new(msLengthMax),
			}).
			WithWantDefault("(N'seven')"),
	}
	typetest.Run(t, cfg)
}

// TestColumnTypes_ROWVERSION covers ROWVERSION, which typetest.Run can't: a
// table can have only one ROWVERSION column, its values can't be inserted
// (SQL Server generates them), and they depend on database activity. Like
// TestColumnTypes, it records current behavior. Since the values aren't
// known in advance, it checks their properties: 8 bytes, different per row,
// and changed by an UPDATE.
func TestColumnTypes_ROWVERSION(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.MS) {
		t.Skipf("source %s not configured", sakila.MS)
	}
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	serverVer, err := th.Open(src).DBSemver(th.Context)
	require.NoError(t, err)
	t.Logf("%s: server version %s", sakila.MS, serverVer)

	tbl := stringz.UniqTableName("rowversion")
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" (row_id INT NOT NULL PRIMARY KEY, col_val INT NULL, col_rowversion ROWVERSION)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })
	_, err = db.ExecContext(th.Context, "INSERT INTO "+tbl+" (row_id) VALUES (1), (2)")
	require.NoError(t, err)

	// INFORMATION_SCHEMA reports ROWVERSION by its old name, timestamp.
	// candidate issue (#1388): it's kind int in inspect, but its query result kind is
	// bytes, and its values come back as 8 raw bytes.
	want := typetest.Column{
		Case:       &typetest.Case{Name: "rowversion", Decl: "ROWVERSION"},
		Name:       "col_rowversion",
		BaseType:   "timestamp",
		ColumnType: "timestamp",
		Kind:       kind.Int,
	}

	t.Run("TableMetadata", func(t *testing.T) {
		t.Parallel()
		tblMeta, err := th.TableMetadata(src, tbl)
		require.NoError(t, err)
		col := tblMeta.Column(want.Name)
		require.NotNil(t, col)
		require.Empty(t, typetest.DiffMeta("TableMetadata", serverVer, col, want))
		require.Empty(t, typetest.DiffRebuild("TableMetadata", serverVer, msRebuild, col, want))
	})

	t.Run("SourceMetadata", func(t *testing.T) {
		t.Parallel()
		srcMeta, err := th.SourceMetadata(src)
		require.NoError(t, err)
		tblMeta := srcMeta.Table(tbl)
		require.NotNil(t, tblMeta)
		col := tblMeta.Column(want.Name)
		require.NotNil(t, col)
		require.Empty(t, typetest.DiffMeta("SourceMetadata", serverVer, col, want))
		require.Empty(t, typetest.DiffRebuild("SourceMetadata", serverVer, msRebuild, col, want))
	})

	query := "SELECT row_id, col_rowversion FROM " + tbl + " ORDER BY row_id"
	sink, err := th.QuerySQL(src, nil, query)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 2)
	require.Equal(t, kind.Bytes.String(), sink.RecMeta[1].Kind().String(), "query result kind")

	before := make([][]byte, 2)
	for i, rec := range sink.Recs {
		v, ok := rec[1].([]byte)
		require.True(t, ok, "row %d: want []byte, got %T", i+1, rec[1])
		require.Len(t, v, 8, "row %d", i+1)
		before[i] = v
	}
	require.NotEqual(t, before[0], before[1], "each row has its own rowversion")

	// Updating a row gives it a new rowversion, greater than any before.
	_, err = db.ExecContext(th.Context, "UPDATE "+tbl+" SET col_val = 7 WHERE row_id = 1")
	require.NoError(t, err)
	sink, err = th.QuerySQL(src, nil, query)
	require.NoError(t, err)
	after, ok := sink.Recs[0][1].([]byte)
	require.True(t, ok)
	require.Positive(t, bytes.Compare(after, before[0]), "the updated row's rowversion increased")
	require.Positive(t, bytes.Compare(after, before[1]), "and is greater than the other row's")
	require.Equal(t, before[1], sink.Recs[1][1], "the other row's rowversion is unchanged")
}

// msLiteral renders the inputs SQL Server writes differently from
// typetest.DefaultLiteral, as the driver binds them: booleans as 1 and 0, for
// BIT; strings as N'...', as NVARCHAR, so non-ASCII text survives; an integer
// for a SQL_VARIANT column cast to BIGINT, its bound base type; bytes as a
// binary literal (0x7365); and times in ISO 8601 form, which SQL Server reads
// the same whatever the session's language and DATEFORMAT, with an explicit
// UTC offset for DATETIMEOFFSET.
func msLiteral(col typetest.Column, v any) (string, bool) {
	switch v := v.(type) {
	case bool:
		if v {
			return "1", true
		}
		return "0", true
	case string:
		return "N'" + strings.ReplaceAll(v, "'", "''") + "'", true
	case int64:
		if strings.HasPrefix(strings.ToUpper(col.Case.Decl), "SQL_VARIANT") {
			return "CAST(" + strconv.FormatInt(v, 10) + " AS BIGINT)", true
		}
	case []byte:
		if v == nil {
			return "", false
		}
		return "0x" + hex.EncodeToString(v), true
	case time.Time:
		ts := v.UTC().Format("2006-01-02T15:04:05.999999999")
		if typetest.HasTimeZone(col.Case.Decl) {
			ts += "+00:00"
		}
		return "'" + ts + "'", true
	}
	return "", false
}

// TestMSLiteral checks the SQL literals msLiteral renders for the generated
// DDL file: N'...' strings, the BIGINT cast of an integer for a SQL_VARIANT
// column and none for any other, and ISO 8601 times, with an explicit offset
// only for DATETIMEOFFSET. It needs no database.
func TestMSLiteral(t *testing.T) {
	col := func(decl string) typetest.Column { return typetest.Column{Case: &typetest.Case{Decl: decl}} }
	ts := time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.UTC)
	testCases := []struct {
		col  typetest.Column
		in   any
		want string
	}{
		// N'...', as the driver binds a string, so NVARCHAR keeps non-ASCII
		// text.
		{col("NVARCHAR(16)"), "it's \u00fc", "N'it''s \u00fc'"},
		// The base types the driver binds: bigint and nvarchar.
		{col("SQL_VARIANT"), int64(0), "CAST(0 AS BIGINT)"},
		{col("SQL_VARIANT"), "seven", "N'seven'"},
		{col("INT"), int64(0), "0"},
		{col("DATETIMEOFFSET(3)"), ts, "'2017-07-07T07:07:07.123+00:00'"},
		{col("DATETIME2"), ts, "'2017-07-07T07:07:07.123'"},
	}
	for _, tc := range testCases {
		got, err := typetest.RenderLiteral(msConfig, tc.col, tc.in)
		require.NoError(t, err, "%s %#v", tc.col.Case.Decl, tc.in)
		require.Equal(t, tc.want, got, "%s %#v", tc.col.Case.Decl, tc.in)
	}
}

// msSettings are the server settings the expectations in msTypeCases assume:
// those of the sakiladb/sqlserver images.
type msSettings struct {
	collation   string
	language    string
	ansiPadding int
}

// checkMSSettings verifies that the server's settings are those the
// expectations assume. The collation decides how text compares, ANSI_PADDING
// whether CHAR and BINARY values are padded to their length (with it off, a
// nullable CHAR column behaves like VARCHAR), and the language how dates are
// parsed and formatted.
func checkMSSettings(ctx context.Context, db sqlz.DB, serverVer string) error {
	var got msSettings
	err := db.QueryRowContext(ctx,
		"SELECT CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS NVARCHAR(128)), @@LANGUAGE, "+
			"CAST(SESSIONPROPERTY('ANSI_PADDING') AS INT)").
		Scan(&got.collation, &got.language, &got.ansiPadding)
	if err != nil {
		return errz.Err(err)
	}

	want := msSettings{collation: "SQL_Latin1_General_CP1_CI_AS", language: "us_english", ansiPadding: 1}
	if got != want {
		return errz.Errorf("SQL Server %s: settings are %+v, expected %+v", serverVer, got, want)
	}
	return nil
}

// TestUniqueIdentifier_Asymmetric checks that a UNIQUEIDENTIFIER value, which
// the driver returns as 16 bytes in mixed-endian order, reads back as
// canonical text, and that NULL reads back as nil. The input has no symmetric
// byte pattern, so a wrong byte order would show.
func TestUniqueIdentifier_Asymmetric(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.MS) {
		t.Skipf("source %s not configured", sakila.MS)
	}
	src := th.Source(sakila.MS)

	sink, err := th.QuerySQL(src, nil,
		"SELECT CAST('01234567-89AB-CDEF-0123-456789ABCDEF' AS UNIQUEIDENTIFIER) AS u, "+
			"CAST(NULL AS UNIQUEIDENTIFIER) AS n")
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Equal(t, kind.UUID, sink.RecMeta[0].Kind())
	require.Equal(t, kind.UUID, sink.RecMeta[1].Kind())
	require.Equal(t, "01234567-89ab-cdef-0123-456789abcdef", sink.Recs[0][0])
	require.Nil(t, sink.Recs[0][1])
}
