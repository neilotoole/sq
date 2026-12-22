package oracle_test

import (
	"context"
	"encoding/hex"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/oracle"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file is the Oracle entry in the column-type test suite. Every SQL
// driver has a coltype_test.go that declares one case per column type and
// hands the cases to the shared harness in testh/typetest. The files share a
// layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - oraConfig, the typetest.Config that ties the rest of the file together.
//   - oraTypeCases, the case table, then the values and helpers its cases use.
//   - The Config hooks (oraLiteral, checkOraSettings), each followed by its
//     test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.

// TestColumnTypes checks what sq reports for each Oracle column type: the
// inspect fields, the query result kind, and the values read back. The
// expectations record current behavior, including values known to be wrong,
// which carry the issue that tracks them. See typetest and #1368.
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	// Oracle qualifies sequence defaults with the owner of the sequence.
	th := testh.New(t)
	db := th.OpenDB(th.Source(oraConfig.Handle))
	var schema string
	require.NoError(t, db.QueryRowContext(th.Context, "SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM dual").
		Scan(&schema))

	cfg := oraConfig
	cfg.Cases = slices.Clone(cfg.Cases)
	for i, c := range cfg.Cases {
		if c.Name == "seq_number" {
			cfg.Cases[i] = c.WithWant(typetest.Want{
				Default: typetest.Is(stringz.DoubleQuote(schema) + `."{table}_SEQ"."NEXTVAL"`),
			})
			break
		}
	}
	typetest.Run(t, cfg)
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// table. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "Oracle 23ai", typetest.DDLTable{Name: "coltypes", Config: oraConfig})
}

// oraConfig is the typetest configuration for Oracle.
var oraConfig = typetest.Config{
	Handle:        sakila.Ora,
	RowIDDecl:     "NUMBER(10) NOT NULL PRIMARY KEY",
	FoldName:      strings.ToUpper,
	Cases:         oraTypeCases,
	CheckSettings: checkOraSettings,
	Literal:       oraLiteral,
	Rebuild: func(f typetest.TypeFields) string {
		return oracle.FormatColumnType(f.BaseType, f.TypeParams)
	},
	DefaultRoundTrip: true,
	// Load the generated DDL in an odd time zone, so a time literal without
	// an offset fails the check. See typetest.Config.DDLCheckSession.
	DDLCheckSession: []string{"ALTER SESSION SET TIME_ZONE = '" + typetest.CheckTimeZoneOffset + "'"},
}

// oraTypeCases are the Oracle column-type cases, one per type declaration.
// TestColumnTypes runs them, and TestColumnTypesDDL checks
// testdata/coltypes.ddl against them.
var oraTypeCases = []typetest.Case{
	typetest.NewCase("number", "NUMBER", fixt.DecimalZ, fixt.Decimal, "NUMBER", "NUMBER", kind.Decimal).
		WithWantDefault("77.77"),
	typetest.NewCase("number_10", "NUMBER(10,0)", fixt.IntZ, int64(math.MaxInt32), "NUMBER", "NUMBER(10,0)", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(0))}).
		WithWantDefault("2147483647"),
	typetest.NewCase("number_19", "NUMBER(19)", fixt.IntZ, int64(math.MaxInt64), "NUMBER", "NUMBER(19,0)", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(19)), Scale: new(int64(0))}).
		WithWantDefault("9223372036854775807"),
	typetest.NewCase("number_20", "NUMBER(20,0)", fixt.DecimalZ, decimal.RequireFromString("10000000000000000000"),
		"NUMBER", "NUMBER(20,0)",
		kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(20)), Scale: new(int64(0))}).
		WithWantDefault("10000000000000000000"),
	typetest.NewCase("number_5_2", "NUMBER(5,2)", fixt.DecimalZ, oraNumber5_2Max, "NUMBER", "NUMBER(5,2)",
		kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}).
		WithWantDefault("999.99"),
	typetest.NewCase("number_star_3", "NUMBER(*,3)", fixt.DecimalZ, fixt.Decimal, "NUMBER", "NUMBER(*,3)",
		kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{PrecisionMax: true, Scale: new(int64(3))}).
		WithWantDefault("77.77"),
	typetest.NewCase("number_neg_scale", "NUMBER(5,-2)", fixt.DecimalZ, decimal.New(12300, 0), "NUMBER", "NUMBER(5,-2)",
		kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(-2))}).
		WithWantDefault("12300"),
	typetest.NewCase("number_scale_10", "NUMBER(5,10)", fixt.DecimalZ, decimal.New(99999, -10), "NUMBER", "NUMBER(5,10)",
		kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(10))}).
		WithWantDefault("0.0000099999"),

	// INTEGER is stored as NUMBER(*,0): no precision, so sq types it as
	// decimal, as for bare NUMBER.
	typetest.NewCase("integer", "INTEGER", fixt.IntZ, int64(math.MaxInt32), "NUMBER", "NUMBER(*,0)",
		kind.Decimal).
		WithWantZero(decimal.New(0, 0)).
		WithWantVal(decimal.New(math.MaxInt32, 0)).
		WithWantTypeParams(sqlz.TypeParams{PrecisionMax: true, Scale: new(int64(0))}).
		WithWantDefault("2147483647"),

	// candidate issue (#1388): FLOAT is kind float in inspect, but its query result
	// kind is decimal, and its values come back as decimals.
	typetest.NewCase("float", "FLOAT", fixt.FloatZ, fixt.Float, "FLOAT", "FLOAT(126)", kind.Float).
		WithKnownKindMismatch(kind.Decimal, "#1388").
		WithWantZero(decimal.New(0, 0)).
		WithWantVal(decimal.New(77, -1)).
		WithWantTypeParams(sqlz.TypeParams{BinaryPrecision: new(int64(126))}).
		WithWantDefault("7.7"),

	typetest.NewCase("binary_float", "BINARY_FLOAT", fixt.FloatZ, fixt.Float, "BINARY_FLOAT", "BINARY_FLOAT",
		kind.Float).
		WithWantDefault("7.7"),
	typetest.NewCase("binary_double", "BINARY_DOUBLE", fixt.FloatZ, fixt.Float, "BINARY_DOUBLE", "BINARY_DOUBLE",
		kind.Float).
		WithWantDefault("7.7"),

	// CHAR and NCHAR pad values to their length with spaces.
	typetest.NewCase("char_255", "CHAR(255)", oraTextZ, fixt.Text, "CHAR", "CHAR(255)", kind.Text).
		WithWantZero(typetest.SpacePadded(oraTextZ, 255)).
		WithWantVal(typetest.SpacePadded(fixt.Text, 255)).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(255))}).
		WithWantDefault("'seven'"),
	typetest.NewCase("char_10_char", "CHAR(10 CHAR)", oraTextZ, fixt.Text, "CHAR", "CHAR(10 CHAR)", kind.Text).
		WithWantZero(typetest.SpacePadded(oraTextZ, 10)).
		WithWantVal(typetest.SpacePadded(fixt.Text, 10)).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(10)), LengthUnit: "char"}).
		WithWantDefault("'seven'"),
	// Explicit COLLATE needs MAX_STRING_SIZE=EXTENDED, so this pins the
	// collation a column gets by default.
	typetest.NewCase("varchar2_16", "VARCHAR2(16 BYTE)", oraTextZ, "0123456789abcdef", "VARCHAR2", "VARCHAR2(16)",
		kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantDefault("'0123456789abcdef'").
		WithWantCollation("USING_NLS_COMP"),
	typetest.NewCase("varchar2_16_char", "VARCHAR2(16 CHAR)", oraTextZ, "0123456789abcdef", "VARCHAR2",
		"VARCHAR2(16 CHAR)", kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16)), LengthUnit: "char"}).
		WithWantDefault("'0123456789abcdef'"),
	typetest.NewCase("varchar2_4000", "VARCHAR2(4000)", oraTextZ, fixt.Text, "VARCHAR2", "VARCHAR2(4000)",
		kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(4000))}).
		WithWantDefault("'seven'"),

	// Oracle treats an empty string as NULL, so "" reads back as NULL. This
	// case has no NOT NULL variant, since "" can't be inserted into one.
	typetest.NewCase("varchar2_empty", "VARCHAR2(16)", "", fixt.Text, "VARCHAR2", "VARCHAR2(16)", kind.Text).
		WithVariants(typetest.Nullable).
		WithWantZero(nil).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}),

	typetest.NewCase("nchar_16", "NCHAR(16)", oraTextZ, fixt.Text, "NCHAR", "NCHAR(16)", kind.Text).
		WithWantZero(typetest.SpacePadded(oraTextZ, 16)).
		WithWantVal(typetest.SpacePadded(fixt.Text, 16)).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantDefault("'seven'"),
	typetest.NewCase("nvarchar2_16", "NVARCHAR2(16)", oraTextZ, fixt.Text, "NVARCHAR2", "NVARCHAR2(16)",
		kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantDefault("'seven'"),
	typetest.NewCase("clob", "CLOB", oraTextZ, fixt.Text, "CLOB", "CLOB", kind.Text).
		WithWantDefault("'seven'"),
	typetest.NewCase("nclob", "NCLOB", oraTextZ, fixt.Text, "NCLOB", "NCLOB", kind.Text).
		WithWantDefault("'seven'"),

	typetest.NewCase("raw_16", "RAW(16)", oraBytesZ, fixt.Bytes, "RAW", "RAW(16)", kind.Bytes).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantDefault("HEXTORAW('736576656e')"),
	typetest.NewCase("blob", "BLOB", oraBytesZ, fixt.Bytes, "BLOB", "BLOB", kind.Bytes).
		WithWantDefault("HEXTORAW('736576656e')"),

	typetest.NewCase("date", "DATE", fixt.DatetimeZ, fixt.Datetime, "DATE", "DATE", kind.Datetime).
		WithWantDefault("TIMESTAMP '2017-07-07 07:07:07'"),
	typetest.NewCase("timestamp", "TIMESTAMP", fixt.DatetimeZ, fixt.Datetime, "TIMESTAMP", "TIMESTAMP(6)",
		kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(6))}).
		WithWantDefault("TIMESTAMP '2017-07-07 07:07:07'"),
	typetest.NewCase("timestamp_0", "TIMESTAMP(0)", fixt.DatetimeZ, fixt.Datetime, "TIMESTAMP", "TIMESTAMP(0)",
		kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(0))}).
		WithWantDefault("TIMESTAMP '2017-07-07 07:07:07'"),
	typetest.NewCase("timestamp_3", "TIMESTAMP(3)", fixt.DatetimeZ, oraTimestampMillis, "TIMESTAMP", "TIMESTAMP(3)",
		kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(3))}).
		WithWantDefault("TIMESTAMP '2017-07-07 07:07:07.123'"),
	typetest.NewCase("timestamp_tz", "TIMESTAMP WITH TIME ZONE", fixt.DatetimeZ, fixt.Datetime,
		"TIMESTAMP", "TIMESTAMP(6) WITH TIME ZONE", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{
			DatetimePrecision: new(int64(6)), TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone},
		}).
		WithWantDefault("TIMESTAMP '2017-07-07 07:07:07 +00:00'"),

	// TIMESTAMP WITH LOCAL TIME ZONE values come back in a fixed zone named
	// for the database time zone, +00:00 (DBTIMEZONE, which checkOraSettings
	// pins).
	typetest.NewCase("timestamp_ltz", "TIMESTAMP WITH LOCAL TIME ZONE", fixt.DatetimeZ, fixt.Datetime,
		"TIMESTAMP", "TIMESTAMP(6) WITH LOCAL TIME ZONE", kind.Datetime).
		WithWantZero(fixt.DatetimeZ.In(time.FixedZone("+00:00", 0))).
		WithWantVal(fixt.Datetime.In(time.FixedZone("+00:00", 0))).
		WithWantTypeParams(sqlz.TypeParams{
			DatetimePrecision: new(int64(6)), TimeZone: sqlz.TimeZone{Clause: sqlz.WithLocalTimeZone},
		}).
		WithWantDefault("TIMESTAMP '2017-07-07 07:07:07 +00:00'"),

	// INTERVAL values come back as Oracle's text form.
	typetest.NewCase("interval_ym", "INTERVAL YEAR TO MONTH", typetest.SQL("INTERVAL '0-0' YEAR TO MONTH"),
		typetest.SQL("INTERVAL '1-7' YEAR TO MONTH"), "INTERVAL YEAR TO MONTH", "INTERVAL YEAR(2) TO MONTH",
		kind.Text).
		WithWantZero("+00-00").
		WithWantVal("+01-07").
		WithRebuildExempt("interval fields have no type_params field (#1835)").
		WithWantDefault("INTERVAL '1-7' YEAR TO MONTH"),
	typetest.NewCase("interval_ds", "INTERVAL DAY TO SECOND", typetest.SQL("INTERVAL '0 00:00:00' DAY TO SECOND"),
		typetest.SQL("INTERVAL '7 07:07:07' DAY TO SECOND"), "INTERVAL DAY TO SECOND",
		"INTERVAL DAY(2) TO SECOND(6)", kind.Text).
		WithWantZero("+00 00:00:00.000000").
		WithWantVal("+07 07:07:07.000000").
		WithRebuildExempt("interval fields have no type_params field (#1835)").
		WithWantDefault("INTERVAL '7 07:07:07' DAY TO SECOND"),

	// BOOLEAN and JSON have no kind in inspect. BOOLEAN values come back as
	// decimals 0 and 1, and JSON values as bytes.
	typetest.NewCase("boolean", "BOOLEAN", fixt.BoolZ, fixt.Bool, "BOOLEAN", "BOOLEAN", kind.Unknown).
		WithMinVer("v23.0.0").
		WithKnownKindMismatch(kind.Decimal, "#1366").
		WithWantZero(decimal.New(0, 0)).
		WithWantVal(decimal.New(1, 0)).
		WithIssue("#1366").
		WithWantDefault("TRUE"),
	typetest.NewCase("json", "JSON", fixt.JSONZ, fixt.JSON, "JSON", "JSON", kind.Unknown).
		WithMinVer("v21.0.0").
		WithKnownKindMismatch(kind.Bytes, "#1366").
		WithWantZero([]byte(`{}`)).
		WithWantVal([]byte(`{"val":7}`)).
		WithIssue("#1366").
		WithWantDefault("'{\"val\": 7}'"),

	// Querying a VECTOR column fails. From 23.26.4, the server's column
	// describe sends a VECTOR column's scale as a multi-byte int, which
	// go-ora reads as one byte, misparsing everything after it (#1424). The
	// query then fails inside QueryContext, before database/sql scans a row,
	// so no Scan error adds the column name. The error's numeric suffix
	// depends on where the misread lands: 12 for NOT NULL, 14 for nullable.
	// Before 23.26.4, the query succeeds and go-ora returns []float32, which
	// sq can't scan (#1303).
	// There's no Defaulted column: Oracle rejects a default on a VECTOR
	// column (ORA-51851).
	typetest.NewCase("vector_3", "VECTOR(3, FLOAT32)", typetest.SQL("TO_VECTOR('[0,0,0]')"),
		typetest.SQL("TO_VECTOR('[1,2,3]')"), "VECTOR", "VECTOR(3,FLOAT32,DENSE)", kind.Unknown).
		WithMinVer("v23.4.0").
		WithVariants(typetest.NotNull, typetest.Nullable).
		WithWant(typetest.Want{
			QueryErr: typetest.UnnamedQueryErr("invalid size for GetInt64"),
			Zero:     typetest.WantNull(),
			Val:      typetest.WantNull(),
		}).
		WithVersionOverrides(typetest.Override{
			Before: "v23.26.4",
			Want: typetest.Want{
				QueryErr: typetest.Is("unsupported Scan, storing driver.Value type []float32"),
			},
		}).
		WithRebuildExempt("vector parameters have no type_params fields (#1309)").
		WithIssue("#1424"),

	// Expression defaults.
	// A value that changes every row is checked only as a non-NULL value of
	// its Go type, never against the clock. See typetest.NewExprCase.
	// CURRENT_DATE, CURRENT_TIMESTAMP and LOCALTIMESTAMP are in the session
	// time zone, which follows the machine running the test.
	typetest.NewExprCase("expr_sysdate", "DATE", "SYSDATE", typetest.NotNullOf[time.Time](), "DATE", "DATE",
		kind.Datetime).
		WithWantDefault("SYSDATE"),
	typetest.NewExprCase("expr_current_date", "DATE", "CURRENT_DATE", typetest.NotNullOf[time.Time](), "DATE",
		"DATE", kind.Datetime).
		WithWantDefault("CURRENT_DATE"),
	typetest.NewExprCase("expr_systimestamp", "TIMESTAMP WITH TIME ZONE", "SYSTIMESTAMP",
		typetest.NotNullOf[time.Time](), "TIMESTAMP", "TIMESTAMP(6) WITH TIME ZONE", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{
			DatetimePrecision: new(int64(6)), TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone},
		}).
		WithWantDefault("SYSTIMESTAMP"),
	typetest.NewExprCase("expr_current_timestamp", "TIMESTAMP WITH TIME ZONE", "CURRENT_TIMESTAMP",
		typetest.NotNullOf[time.Time](), "TIMESTAMP", "TIMESTAMP(6) WITH TIME ZONE", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{
			DatetimePrecision: new(int64(6)), TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone},
		}).
		WithWantDefault("CURRENT_TIMESTAMP"),
	typetest.NewExprCase("expr_localtimestamp", "TIMESTAMP", "LOCALTIMESTAMP", typetest.NotNullOf[time.Time](),
		"TIMESTAMP", "TIMESTAMP(6)", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{DatetimePrecision: new(int64(6))}).
		WithWantDefault("LOCALTIMESTAMP"),
	// Oracle has no native UUID type, and sq doesn't treat RAW(16) as a UUID:
	// SYS_GUID() reads back as 16 bytes.
	typetest.NewExprCase("expr_sys_guid", "RAW(16)", "SYS_GUID()", typetest.NotNullOf[[]byte](), "RAW", "RAW(16)",
		kind.Bytes).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(16))}).
		WithWantDefault("SYS_GUID()"),
	// The value is the connecting user's name, so it's checked only as a
	// string.
	typetest.NewExprCase("expr_user", "VARCHAR2(128)", "USER", typetest.NotNullOf[string](), "VARCHAR2",
		"VARCHAR2(128)", kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(128))}).
		WithWantDefault("USER"),
	typetest.NewExprCase("expr_seven", "NUMBER(10)", "(1 + 6)", int64(7), "NUMBER", "NUMBER(10,0)", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(0))}).
		WithWantDefault("(1 + 6)"),
	typetest.NewExprCase("expr_lower", "VARCHAR2(20)", "LOWER('SEVEN')", "seven", "VARCHAR2", "VARCHAR2(20)",
		kind.Text).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(20))}).
		WithWantDefault("LOWER('SEVEN')"),

	// Identity, sequences and generated columns.
	// A table can have one identity column, so each identity or sequence case
	// gets a table of its own.
	// An unconstrained NUMBER is kind decimal, so the rows read back as
	// decimals.
	typetest.NewIdentityCase("ident_always", "NUMBER GENERATED ALWAYS AS IDENTITY", "NUMBER", "NUMBER",
		kind.Decimal).WithWant(oraIdentity),
	typetest.NewIdentityCase("ident_default", "NUMBER GENERATED BY DEFAULT AS IDENTITY", "NUMBER", "NUMBER",
		kind.Decimal).WithWant(oraIdentity),
	typetest.NewIdentityCase("ident_on_null", "NUMBER GENERATED BY DEFAULT ON NULL AS IDENTITY", "NUMBER", "NUMBER",
		kind.Decimal).WithWant(oraIdentity),
	typetest.NewIdentityCase("seq_number", "NUMBER DEFAULT {table}_seq.NEXTVAL", "NUMBER", "NUMBER", kind.Decimal).
		WithWant(typetest.Want{Rows: typetest.Is(oraDecimalRows(1, 2, 3))}).
		WithSetup("CREATE SEQUENCE {table}_seq").
		WithTeardown("DROP SEQUENCE {table}_seq"),
	typetest.NewGeneratedCase("gen_number", "NUMBER", "GENERATED ALWAYS AS (row_id * 2) VIRTUAL",
		oraDecimalRows(2, 4, 6), "NUMBER", "NUMBER", kind.Decimal).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is(`"ROW_ID"*2`)}),
	// Oracle sizes 'g' || row_id for the longest NUMBER it could convert: 41
	// characters.
	typetest.NewGeneratedCase("gen_text", "VARCHAR2(41)", "GENERATED ALWAYS AS ('g' || row_id) VIRTUAL",
		[3]any{"g1", "g2", "g3"}, "VARCHAR2", "VARCHAR2(41)", kind.Text).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is(`'g'||TO_CHAR("ROW_ID")`)}).
		WithWantTypeParams(sqlz.TypeParams{Length: new(int64(41))}),
}

// These are inputs for the cases that declare a precision: a time with
// fractional seconds, and the largest value a decimal type of that precision
// holds.
var (
	oraTimestampMillis = time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.UTC)
	oraNumber5_2Max    = decimal.RequireFromString("999.99")
)

// oraTextZ is the zero input for the text types. Oracle treats an empty
// string as NULL, so "" can't go in a NOT NULL column; the varchar2_empty
// case records what happens to "".
const oraTextZ = "0"

// oraBytesZ is the zero input for the binary types, for the same reason.
var oraBytesZ = []byte{0}

// oraIdentity is what an identity column expects beyond its type: the
// Identity flag, and rows that read back as decimals.
var oraIdentity = typetest.Want{Identity: typetest.Is(true), Rows: typetest.Is(oraDecimalRows(1, 2, 3))}

// oraDecimalRows returns the decimal values a, b and c, as an unconstrained
// NUMBER column's three rows read back.
func oraDecimalRows(a, b, c int64) [3]any {
	return [3]any{decimal.New(a, 0), decimal.New(b, 0), decimal.New(c, 0)}
}

// oraLiteral renders the inputs Oracle writes differently from
// typetest.DefaultLiteral: a time as a TIMESTAMP literal, since a plain string
// is read with the session's NLS_DATE_FORMAT, with an explicit UTC offset for
// the time zone types; and bytes with HEXTORAW.
func oraLiteral(col typetest.Column, v any) (string, bool) {
	switch v := v.(type) {
	case time.Time:
		ts := v.UTC().Format("2006-01-02 15:04:05.999999999")
		if typetest.HasTimeZone(col.Case.Decl) {
			ts += " +00:00"
		}
		return "TIMESTAMP '" + ts + "'", true
	case []byte:
		if v == nil {
			return "", false
		}
		return "HEXTORAW('" + hex.EncodeToString(v) + "')", true
	}
	return "", false
}

// TestOraLiteral checks the SQL literals oraLiteral renders for a time in the
// generated DDL file: a TIMESTAMP literal, with an explicit UTC offset for a
// time zone type and none for a plain TIMESTAMP. It needs no database.
func TestOraLiteral(t *testing.T) {
	ts := time.Date(2017, 7, 7, 7, 7, 7, 0, time.UTC)
	got, ok := oraLiteral(typetest.Column{Case: &typetest.Case{Decl: "TIMESTAMP(3) WITH LOCAL TIME ZONE"}}, ts)
	require.True(t, ok)
	require.Equal(t, "TIMESTAMP '2017-07-07 07:07:07 +00:00'", got)
	got, ok = oraLiteral(typetest.Column{Case: &typetest.Case{Decl: "TIMESTAMP"}}, ts)
	require.True(t, ok)
	require.Equal(t, "TIMESTAMP '2017-07-07 07:07:07'", got)
}

// oraSettings are the session settings the expectations in oraTypeCases
// assume: those of the sakiladb/oracle images.
type oraSettings struct {
	lengthSemantics string
	dbTimeZone      string
}

// checkOraSettings verifies that the settings are those the expectations
// assume. NLS_LENGTH_SEMANTICS decides whether a bare length such as
// VARCHAR2(16) means bytes or characters, and so how column_type reports it.
// DBTIMEZONE decides the zone that TIMESTAMP WITH LOCAL TIME ZONE values come
// back in: go-ora labels them with the database time zone, which it reads
// with SELECT DBTIMEZONE.
//
// The session time zone isn't checked: go-ora sets it from the local time
// zone of the machine running the test, so it's a property of the client,
// not the server. No expectation depends on it: go-ora binds a time.Time as
// TIMESTAMP WITH TIME ZONE, carrying its own zone, so inserts don't depend on
// the session zone either.
func checkOraSettings(ctx context.Context, db sqlz.DB, serverVer string) error {
	var got oraSettings
	err := db.QueryRowContext(ctx,
		"SELECT (SELECT value FROM nls_session_parameters WHERE parameter = 'NLS_LENGTH_SEMANTICS'), "+
			"DBTIMEZONE FROM dual").
		Scan(&got.lengthSemantics, &got.dbTimeZone)
	if err != nil {
		return errz.Err(err)
	}

	want := oraSettings{lengthSemantics: "BYTE", dbTimeZone: "+00:00"}
	if got != want {
		return errz.Errorf("Oracle %s: settings are %+v, expected %+v", serverVer, got, want)
	}
	return nil
}
