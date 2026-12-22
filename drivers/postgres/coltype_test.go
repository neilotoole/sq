package postgres_test

import (
	"context"
	"encoding/hex"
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
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file is the Postgres entry in the column-type test suite. Every SQL
// driver has a coltype_test.go that declares one case per column type and
// hands the cases to the shared harness in testh/typetest. The files share a
// layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - pgConfig, the typetest.Config that ties the rest of the file together.
//   - pgTypeCases, the case table, then the values and helpers its cases use.
//   - TestColumnTypes_Domain, for the domains that Sakila doesn't have.
//   - The Config hooks (pgLiteral, pgRebuild, checkPgSettings), each
//     followed by its test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.

// TestColumnTypes checks what sq reports for each Postgres column type: the
// inspect fields, the query result kind, and the values read back. The
// expectations record current behavior, including values known to be wrong,
// which carry the issue that tracks them. See typetest and #1368.
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	typetest.Run(t, pgConfig)
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// table. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "Postgres 18", typetest.DDLTable{Name: "coltypes", Config: pgConfig})
}

// pgConfig is the typetest configuration for Postgres.
var pgConfig = typetest.Config{
	Handle:        sakila.Pg,
	RowIDDecl:     "INTEGER NOT NULL PRIMARY KEY",
	Cases:         pgTypeCases,
	CheckSettings: checkPgSettings,
	Literal:       pgLiteral,
	Rebuild:       pgRebuild,
	// Load the generated DDL in an odd time zone, so a time literal without
	// an offset fails the check. See typetest.Config.DDLCheckSession.
	DDLCheckSession:  []string{"SET TIME ZONE '" + typetest.CheckTimeZone + "'"},
	DefaultRoundTrip: true,
}

// pgTypeCases are the Postgres column-type cases, one per type declaration.
// TestColumnTypes runs them, and TestColumnTypesDDL checks
// testdata/coltypes.ddl against them.
//
// base_type and column_type are spelled as format_type() spells them
// (integer, not int4), and column_type has the parameters the catalog stores
// (#1365). A type that is outside pg_catalog is schema-qualified, as is a
// name in its default_value, as pg_dump writes them: the test tables are in
// Sakila's public schema.
var pgTypeCases = []typetest.Case{
	typetest.NewCase("smallint", "SMALLINT", fixt.IntZ, int64(math.MaxInt16), "smallint", "smallint", kind.Int).
		WithWantDefault("32767"),
	typetest.NewCase("integer", "INTEGER", fixt.IntZ, int64(math.MaxInt32), "integer", "integer", kind.Int).
		WithWantDefault("2147483647"),
	typetest.NewCase("bigint", "BIGINT", fixt.IntZ, int64(math.MaxInt64), "bigint", "bigint", kind.Int).
		WithWantDefault("'9223372036854775807'::bigint"),

	// The serial types are integers with a sequence as their default. They
	// can't be NULL, so there's no nullable variant.
	typetest.NewCase("smallserial", "SMALLSERIAL", fixt.IntZ, int64(math.MaxInt16), "smallint", "smallint",
		kind.Int).
		WithVariants(typetest.NotNull).
		WithWant(typetest.Want{Default: typetest.Is(serialDefault("smallserial"))}),
	typetest.NewCase("serial", "SERIAL", fixt.IntZ, int64(math.MaxInt32), "integer", "integer", kind.Int).
		WithVariants(typetest.NotNull).
		WithWant(typetest.Want{Default: typetest.Is(serialDefault("serial"))}),
	typetest.NewCase("bigserial", "BIGSERIAL", fixt.IntZ, int64(math.MaxInt64), "bigint", "bigint", kind.Int).
		WithVariants(typetest.NotNull).
		WithWant(typetest.Want{Default: typetest.Is(serialDefault("bigserial"))}),

	typetest.NewCase("numeric", "NUMERIC", fixt.DecimalZ, fixt.Decimal, "numeric", "numeric", kind.Decimal).
		WithWantDefault("77.77"),
	typetest.NewCase("numeric_5_2", "NUMERIC(5,2)", fixt.DecimalZ, pgNumeric5_2Max, "numeric", "numeric(5,2)",
		kind.Decimal).
		WithWantTypeParams(pgPrecScale(5, 2)).
		WithWantZero(decimal.New(0, -2)).
		WithWantDefault("999.99"),
	// NUMERIC(10) is stored as NUMERIC(10,0).
	typetest.NewCase("numeric_10", "NUMERIC(10)", fixt.DecimalZ, pgNumeric10Max, "numeric", "numeric(10,0)",
		kind.Decimal).
		WithWantTypeParams(pgPrecScale(10, 0)).
		WithWantDefault("'9999999999'::bigint"),
	// A negative scale rounds to the left of the decimal point. It arrived in
	// Postgres 15.
	typetest.NewCase("numeric_5_neg2", "NUMERIC(5,-2)", fixt.DecimalZ, pgNumeric5Neg2Max, "numeric",
		"numeric(5,-2)", kind.Decimal).
		WithMinVer("v15.0.0").
		WithWantTypeParams(pgPrecScale(5, -2)).
		WithWantDefault("9999900"),

	// REAL is single precision.
	typetest.NewCase("real", "REAL", fixt.FloatZ, fixt.Float, "real", "real", kind.Float).
		WithWantVal(float64(float32(fixt.Float))).
		WithWantDefault("7.7"),
	typetest.NewCase("double_precision", "DOUBLE PRECISION", fixt.FloatZ, fixt.Float, "double precision",
		"double precision", kind.Float).
		WithWantDefault("7.7"),

	// candidate issue (#1388): MONEY is kind decimal in inspect, but its query result
	// kind is unknown, and its values come back as formatted text.
	typetest.NewCase("money", "MONEY", fixt.MoneyZ, fixt.Money, "money", "money", kind.Decimal).
		WithKnownKindMismatch(kind.Unknown, "#1388").
		WithWantZero("$0.00").
		WithWantVal("$77.77").
		WithWantDefault("77.77"),

	// CHARACTER pads values to its length with spaces.
	typetest.NewCase("character_255", "CHARACTER(255)", fixt.TextZ, fixt.Text, "character", "character(255)",
		kind.Text).
		WithWantTypeParams(pgLength(255)).
		WithWantZero(typetest.SpacePadded(fixt.TextZ, 255)).
		WithWantVal(typetest.SpacePadded(fixt.Text, 255)).
		WithWantDefault("'seven'::bpchar"),
	typetest.NewCase("varchar", "VARCHAR", fixt.TextZ, fixt.Text, "character varying", "character varying",
		kind.Text).
		WithWantDefault("'seven'::character varying"),
	typetest.NewCase("varchar_16", "VARCHAR(16)", fixt.TextZ, "0123456789abcdef", "character varying",
		"character varying(16)", kind.Text).
		WithWantTypeParams(pgLength(16)).
		WithWantDefault("'0123456789abcdef'::character varying"),
	typetest.NewCase("text", "TEXT", fixt.TextZ, fixt.Text, "text", "text", kind.Text).
		WithWantDefault("'seven'::text"),
	typetest.NewCase("bytea", "BYTEA", fixt.BytesZ, fixt.Bytes, "bytea", "bytea", kind.Bytes).
		WithWantDefault("'\\x736576656e'::bytea"),
	typetest.NewCase("boolean", "BOOLEAN", fixt.BoolZ, fixt.Bool, "boolean", "boolean", kind.Bool).
		WithWantDefault("true"),

	// BIT is BIT(1).
	typetest.NewCase("bit", "BIT", "0", "1", "bit", "bit(1)", kind.Text).
		WithWantTypeParams(pgLength(1)).
		WithWantDefault("'1'::\"bit\"").
		WithVersionOverrides(pgBitDefaultBefore11("B'1'::\"bit\"")),
	typetest.NewCase("bit_8", "BIT(8)", "00000000", "10101010", "bit", "bit(8)", kind.Text).
		WithWantTypeParams(pgLength(8)).
		WithWantDefault("'10101010'::\"bit\"").
		WithVersionOverrides(pgBitDefaultBefore11("B'10101010'::\"bit\"")),
	typetest.NewCase("bit_varying", "BIT VARYING(255)", fixt.BitStringZ, fixt.BitString, "bit varying",
		"bit varying(255)", kind.Text).
		WithWantTypeParams(pgLength(255)).
		WithWantDefault("'1001'::bit varying").
		WithVersionOverrides(pgBitVaryingBefore11),
	// VARBIT is BIT VARYING with no length.
	typetest.NewCase("varbit", "VARBIT", fixt.BitStringZ, fixt.BitString, "bit varying", "bit varying", kind.Text).
		WithWantDefault("'1001'::bit varying").
		WithVersionOverrides(pgBitVaryingBefore11),

	typetest.NewCase("date", "DATE", fixt.DateZ, fixt.Date, "date", "date", kind.Date).
		WithWantDefault("'2017-07-07'::date"),
	// A TIMESTAMP declared without a precision has none in the catalog, so
	// it reports no datetime_precision (#1365, D10).
	typetest.NewCase("timestamp", "TIMESTAMP", fixt.DatetimeZ, fixt.Datetime, "timestamp",
		"timestamp without time zone", kind.Datetime).
		WithWantDefault("'2017-07-07 07:07:07'::timestamp without time zone"),
	typetest.NewCase("timestamp_3", "TIMESTAMP(3)", fixt.DatetimeZ, pgTimestampMillis, "timestamp",
		"timestamp(3) without time zone", kind.Datetime).
		WithWantTypeParams(pgDatetimePrec(3)).
		WithWantDefault("'2017-07-07 07:07:07.123'::timestamp without time zone"),

	// candidate issue (#1388): TIMESTAMPTZ values come back in the local time zone of
	// the machine running sq, not UTC.
	typetest.NewCase("timestamptz", "TIMESTAMPTZ", fixt.DatetimeZ, fixt.Datetime, "timestamp",
		"timestamp with time zone", kind.Datetime).
		WithWantTypeParams(pgWithTZ).
		WithWantZero(fixt.DatetimeZ.In(time.Local)).
		WithWantVal(fixt.Datetime.In(time.Local)).
		WithWantDefault("'2017-07-07 07:07:07+00'::timestamp with time zone"),
	typetest.NewCase("time", "TIME", fixt.TimeOfDayZ, fixt.TimeOfDay, "time", "time without time zone", kind.Time).
		WithWantDefault("'07:07:07'::time without time zone"),
	typetest.NewCase("time_3", "TIME(3)", fixt.TimeOfDayZ, "12:34:56.789", "time", "time(3) without time zone",
		kind.Time).
		WithWantTypeParams(pgDatetimePrec(3)).
		WithWantDefault("'12:34:56.789'::time without time zone"),

	// candidate issue (#1388): TIMETZ is kind time in inspect, but its query result
	// kind is unknown.
	typetest.NewCase("timetz", "TIMETZ", fixt.TimeOfDayZ, fixt.TimeOfDay, "time", "time with time zone",
		kind.Time).
		WithWantTypeParams(pgWithTZ).
		WithKnownKindMismatch(kind.Unknown, "#1388").
		WithWantZero("00:00:00+00").
		WithWantVal("07:07:07+00").
		WithWantDefault("'07:07:07+00'::time with time zone"),

	// INTERVAL values come back in the "postgres" IntervalStyle.
	typetest.NewCase("interval", "INTERVAL", "0 seconds", "7 seconds", "interval", "interval", kind.Text).
		WithWantZero("00:00:00").
		WithWantVal("00:00:07").
		WithWantDefault("'00:00:07'::interval"),
	typetest.NewCase("interval_3", "INTERVAL(3)", "0 seconds", "7.123 seconds", "interval", "interval(3)",
		kind.Text).
		WithWantTypeParams(pgDatetimePrec(3)).
		WithWantZero("00:00:00").
		WithWantVal("00:00:07.123").
		WithWantDefault("'00:00:07.123'::interval(3)"),
	// An interval declared with fields reports its precision, but its fields
	// are outside the vocabulary.
	typetest.NewCase("interval_ds_3", "INTERVAL DAY TO SECOND(3)", "0 seconds", "7.123 seconds", "interval",
		"interval day to second(3)", kind.Text).
		WithWantTypeParams(pgDatetimePrec(3)).
		WithRebuildExempt("interval fields have no type_params field (#1835)").
		WithWantZero("00:00:00").
		WithWantVal("00:00:07.123").
		WithWantDefault("'00:00:07.123'::interval day to second(3)"),

	// The geometric and network types read back in Postgres's canonical
	// text form.

	typetest.NewCase("box", "BOX", "(0,0), (0,0)", "(0,0), (7,7)", "box", "box", kind.Text).
		WithWantZero("(0,0),(0,0)").
		WithWantVal("(7,7),(0,0)").
		WithWantDefault("'(7,7),(0,0)'::box"),
	typetest.NewCase("circle", "CIRCLE", "((0,0), 0)", "((0,0), 7)", "circle", "circle", kind.Text).
		WithWantZero("<(0,0),0>").
		WithWantVal("<(0,0),7>").
		WithWantDefault("'<(0,0),7>'::circle"),
	typetest.NewCase("line", "LINE", "[(0,0),(1,0)]", "[(0,0),(1,1)]", "line", "line", kind.Text).
		WithWantZero("{0,-1,0}").
		WithWantVal("{1,-1,0}").
		WithWantDefault("'{1,-1,0}'::line"),
	typetest.NewCase("lseg", "LSEG", "[(0,0),(0,0)]", "[(0,0),(7,0)]", "lseg", "lseg", kind.Text).
		WithWantDefault("'[(0,0),(7,0)]'::lseg"),
	typetest.NewCase("path", "PATH", "[(0,0),(0,0)]", "[(0,0),(7,0)]", "path", "path", kind.Text).
		WithWantDefault("'[(0,0),(7,0)]'::path"),
	typetest.NewCase("point", "POINT", "(0,0)", "(7,7)", "point", "point", kind.Text).
		WithWantDefault("'(7,7)'::point"),
	typetest.NewCase("polygon", "POLYGON", "((0,0))", "((0,0),(0,7),(7,0))", "polygon", "polygon", kind.Text).
		WithWantDefault("'((0,0),(0,7),(7,0))'::polygon"),

	typetest.NewCase("cidr", "CIDR", "0.0.0.0", "192.168.0.1", "cidr", "cidr", kind.Text).
		WithWantZero("0.0.0.0/32").
		WithWantVal("192.168.0.1/32").
		WithWantDefault("'192.168.0.1/32'::cidr"),
	typetest.NewCase("inet", "INET", "0.0.0.0", "192.168.0.1", "inet", "inet", kind.Text).
		WithWantDefault("'192.168.0.1'::inet"),
	typetest.NewCase("macaddr", "MACADDR", "00:00:00:00:00:00", "07:07:07:07:07:07", "macaddr", "macaddr",
		kind.Text).
		WithWantDefault("'07:07:07:07:07:07'::macaddr"),

	// candidate issue (#1388): MACADDR8, TSQUERY and PG_LSN have no kind, while their
	// siblings MACADDR and TSVECTOR are text.
	typetest.NewCase("macaddr8", "MACADDR8", "00:00:00:00:00:00:00:00", "07:07:07:07:07:07:07:07", "macaddr8",
		"macaddr8", kind.Unknown).
		WithMinVer("v10.0.0").
		WithWantDefault("'07:07:07:07:07:07:07:07'::macaddr8"),

	typetest.NewCase("uuid", "UUID", "00000000-0000-0000-0000-000000000000", "77777777-7777-7777-7777-777777777777",
		"uuid", "uuid", kind.UUID).
		WithWantDefault("'77777777-7777-7777-7777-777777777777'::uuid"),
	typetest.NewCase("json", "JSON", fixt.JSONZ, fixt.JSON, "json", "json", kind.Text).
		WithWantDefault("'{\"val\": 7}'::json"),
	typetest.NewCase("jsonb", "JSONB", fixt.JSONZ, fixt.JSON, "jsonb", "jsonb", kind.Text).
		WithWantDefault("'{\"val\": 7}'::jsonb"),
	typetest.NewCase("xml", "XML", "", "<val>7</val>", "xml", "xml", kind.Text).
		WithWantDefault("'<val>7</val>'::xml"),
	typetest.NewCase("tsvector", "TSVECTOR", "", "alfa bravo charlie delta", "tsvector", "tsvector", kind.Text).
		WithWantVal("'alfa' 'bravo' 'charlie' 'delta'").
		WithWantDefault("'''alfa'' ''bravo'' ''charlie'' ''delta'''::tsvector"),
	typetest.NewCase("tsquery", "TSQUERY", "", "alfa | bravo", "tsquery", "tsquery", kind.Unknown).
		WithWantVal("'alfa' | 'bravo'").
		WithWantDefault("'''alfa'' | ''bravo'''::tsquery"),
	typetest.NewCase("pg_lsn", "PG_LSN", "0/0", "7/7", "pg_lsn", "pg_lsn", kind.Unknown).
		WithWantDefault("'7/7'::pg_lsn"),

	// candidate issue (#1388): arrays and ranges have no kind. Their values come back
	// as Postgres's text form. An array's column_type is format_type()'s text,
	// but its base_type is the array type's internal name, which is
	// provisional until collection types are designed (#1836).
	typetest.NewCase("integer_array", "INTEGER[]", []int64{}, []int64{1, 7}, "_int4", "integer[]", kind.Unknown).
		WithRebuildExempt(pgArrayExempt).
		WithWantZero("{}").
		WithWantVal("{1,7}").
		WithWantDefault("'{1,7}'::integer[]"),
	typetest.NewCase("text_array", "TEXT[]", []string{}, []string{"alfa", "bravo"}, "_text", "text[]",
		kind.Unknown).
		WithRebuildExempt(pgArrayExempt).
		WithWantZero("{}").
		WithWantVal("{alfa,bravo}").
		WithWantDefault("'{alfa,bravo}'::text[]"),
	typetest.NewCase("int4range", "INT4RANGE", "empty", "[1,7)", "int4range", "int4range", kind.Unknown).
		WithWantDefault("'[1,7)'::int4range"),

	// Sakila's user-defined types: the year domain over INTEGER, and the
	// mpaa_rating enum. Each reports its own name, its schema, and its
	// schema-qualified name as column_type. The domain also reports the
	// type under it, and its kind is that type's (#1365, D16).
	typetest.NewCase("domain_year", "public.year", int64(1901), int64(2155), "year", "public.year", kind.Int).
		WithWantTypeSchema("public").
		WithWantUnderlyingType(sqlz.TypeInfo{BaseType: "integer", ColumnType: "integer"}).
		WithWantDefault("2155"),
	// candidate issue (#1388): an enum has no kind, in inspect or in query
	// results, which report it by its OID.
	typetest.NewCase("enum_mpaa_rating", "public.mpaa_rating", "G", "NC-17", "mpaa_rating", "public.mpaa_rating",
		kind.Unknown).
		WithWantTypeSchema("public").
		WithWantDefault("'NC-17'::public.mpaa_rating"),

	// Expression defaults.
	// A value that changes every row is checked only as a non-NULL value of
	// its Go type, never against the clock. See typetest.NewExprCase.
	// candidate issue (#1388): TIMESTAMPTZ values come back in the local time
	// zone, as the timestamptz case's do.
	typetest.NewExprCase("expr_now", "TIMESTAMPTZ", "now()", typetest.NotNullOf[time.Time](), "timestamp",
		"timestamp with time zone", kind.Datetime).
		WithWantTypeParams(pgWithTZ).
		WithWantDefault("now()"),
	typetest.NewExprCase("expr_current_timestamp_3", "TIMESTAMPTZ(3)", "CURRENT_TIMESTAMP(3)",
		typetest.NotNullOf[time.Time](), "timestamp", "timestamp(3) with time zone", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{
			DatetimePrecision: new(int64(3)), TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone},
		}).
		WithVersionOverrides(pgExprDefaultBefore10("('now'::text)::timestamp(3) with time zone")).
		WithWantDefault("CURRENT_TIMESTAMP(3)"),
	typetest.NewExprCase("expr_localtimestamp", "TIMESTAMP", "LOCALTIMESTAMP", typetest.NotNullOf[time.Time](),
		"timestamp", "timestamp without time zone", kind.Datetime).
		WithVersionOverrides(pgExprDefaultBefore10("('now'::text)::timestamp without time zone")).
		WithWantDefault("LOCALTIMESTAMP"),
	typetest.NewExprCase("expr_current_date", "DATE", "CURRENT_DATE", typetest.NotNullOf[time.Time](), "date",
		"date", kind.Date).
		WithVersionOverrides(pgExprDefaultBefore10("('now'::text)::date")).
		WithWantDefault("CURRENT_DATE"),
	typetest.NewExprCase("expr_gen_random_uuid", "UUID", "gen_random_uuid()", typetest.NotNullOf[string](), "uuid",
		"uuid", kind.UUID).
		WithMinVer("v13.0.0").
		WithWantDefault("gen_random_uuid()"),
	// uuidv7() is time-ordered. It was added in Postgres 18.
	typetest.NewExprCase("expr_uuidv7", "UUID", "uuidv7()", typetest.NotNullOf[string](), "uuid",
		"uuid", kind.UUID).
		WithMinVer("v18.0.0").
		WithWantDefault("uuidv7()"),
	// The value is the connecting user's name, so it's checked only as a
	// string.
	typetest.NewExprCase("expr_current_user", "TEXT", "current_user", typetest.NotNullOf[string](), "text", "text",
		kind.Text).
		WithVersionOverrides(pgExprDefaultBefore10("\"current_user\"()")).
		WithWantDefault("CURRENT_USER"),
	typetest.NewExprCase("expr_seven", "INTEGER", "(1 + 6)", int64(7), "integer", "integer", kind.Int).
		WithWantDefault("(1 + 6)"),
	typetest.NewExprCase("expr_lower", "TEXT", "lower('SEVEN')", "seven", "text", "text", kind.Text).
		WithWantDefault("lower('SEVEN'::text)"),
	// A string literal default that's empty, or holds a quote or a
	// backslash, as D18's round trip asks. With standard_conforming_strings
	// on, a backslash isn't an escape.
	typetest.NewExprCase("expr_empty", "TEXT", "''", "", "text", "text", kind.Text).
		WithWantDefault("''::text"),
	typetest.NewExprCase("expr_quote", "TEXT", "'it''s'", "it's", "text", "text", kind.Text).
		WithWantDefault("'it''s'::text"),
	typetest.NewExprCase("expr_backslash", "TEXT", `'a\b'`, `a\b`, "text", "text", kind.Text).
		WithWantDefault(`'a\b'::text`),

	// Identity, sequences and generated columns.
	// Identity columns arrived in Postgres 10. Each identity or sequence case
	// gets a table of its own.
	typetest.NewIdentityCase("ident_smallint_a", "SMALLINT GENERATED ALWAYS AS IDENTITY", "smallint", "smallint",
		kind.Int).WithMinVer("v10.0.0").WithWant(pgIdentity),
	typetest.NewIdentityCase("ident_int_a", "INTEGER GENERATED ALWAYS AS IDENTITY", "integer", "integer",
		kind.Int).WithMinVer("v10.0.0").WithWant(pgIdentity),
	typetest.NewIdentityCase("ident_bigint_a", "BIGINT GENERATED ALWAYS AS IDENTITY", "bigint", "bigint",
		kind.Int).WithMinVer("v10.0.0").WithWant(pgIdentity),
	typetest.NewIdentityCase("ident_int_d", "INTEGER GENERATED BY DEFAULT AS IDENTITY", "integer", "integer",
		kind.Int).WithMinVer("v10.0.0").WithWant(pgIdentity),
	// A sequence default isn't flagged, as a serial column's isn't.
	typetest.NewIdentityCase("seq_int", "INTEGER DEFAULT nextval('{table}_seq')", "integer", "integer",
		kind.Int).
		WithWant(typetest.Want{Default: typetest.Is("nextval('public." + typetest.TableToken + "_seq'::regclass)")}).
		WithSetup("CREATE SEQUENCE {table}_seq").
		WithTeardown("DROP SEQUENCE {table}_seq"),
	// Stored generated columns arrived in Postgres 12, virtual ones in 18. A
	// generation expression must be immutable, so row_id is cast to text
	// explicitly.
	typetest.NewGeneratedCase("gen_int_s", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) STORED",
		[3]any{int64(2), int64(4), int64(6)}, "integer", "integer", kind.Int).
		WithMinVer("v12.0.0").WithWant(typetest.Want{GeneratedExpr: typetest.Is("(row_id * 2)")}),
	typetest.NewGeneratedCase("gen_text_s", "TEXT", "GENERATED ALWAYS AS ('g' || row_id::text) STORED",
		[3]any{"g1", "g2", "g3"}, "text", "text", kind.Text).
		WithMinVer("v12.0.0").WithWant(typetest.Want{GeneratedExpr: typetest.Is("('g'::text || (row_id)::text)")}),
	typetest.NewGeneratedCase("gen_int_v", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) VIRTUAL",
		[3]any{int64(2), int64(4), int64(6)}, "integer", "integer", kind.Int).
		WithMinVer("v18.0.0").WithWant(typetest.Want{GeneratedExpr: typetest.Is("(row_id * 2)")}),
	typetest.NewCase("coll_c", `TEXT COLLATE "C"`, fixt.TextZ, fixt.Text, "text", "text", kind.Text).
		WithWantDefault("'seven'::text").WithWantCollation("C"),
}

// These are inputs for the cases that declare a precision: a time with
// fractional seconds, and the largest value a decimal type of that precision
// holds.
var (
	pgTimestampMillis = time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.UTC)
	pgNumeric5_2Max   = decimal.RequireFromString("999.99")
	pgNumeric10Max    = decimal.RequireFromString("9999999999")
	pgNumeric5Neg2Max = decimal.RequireFromString("9999900")
)

// These return a case's expected type_params: a length, a precision and
// scale, and a fractional-second precision. pgWithTZ is a time type's with
// time zone, with no precision declared.
func pgLength(n int64) sqlz.TypeParams { return sqlz.TypeParams{Length: &n} }

func pgPrecScale(precision, scale int64) sqlz.TypeParams {
	return sqlz.TypeParams{Precision: &precision, Scale: &scale}
}

func pgDatetimePrec(n int64) sqlz.TypeParams { return sqlz.TypeParams{DatetimePrecision: &n} }

var pgWithTZ = sqlz.TypeParams{TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone}}

// pgArrayExempt is the rebuild exemption of an array column. Until
// collection types are designed, an array's base_type is its internal name,
// such as _int4, which doesn't rebuild its column_type (#1836).
const pgArrayExempt = "arrays have no element type field yet (#1836)"

// pgIdentity is what an identity column expects beyond its type.
var pgIdentity = typetest.Want{Identity: typetest.Is(true)}

// serialDefault returns the default_value of a serial column of the
// given case name: a call to nextval on the sequence the column owns,
// schema-qualified as pg_dump writes it.
func serialDefault(caseName string) string {
	return "nextval('public." + typetest.TableToken + "_col_" + caseName + "_seq'::regclass)"
}

// pgBitDefaultBefore11 returns the override for a bit string column's
// default_value on servers before 11, which write a bit string constant with
// a B prefix: B'1'::"bit" where 11 and later write '1'::"bit".
func pgBitDefaultBefore11(def string) typetest.Override {
	return typetest.Override{
		Before:     "v11.0.0",
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is(def)}},
	}
}

// pgBitVaryingBefore11 drops the Defaulted variant of a bit varying case on
// servers before 11. Those print the default as B'1001'::bit varying, and
// declaring that text again gives (B'1001'::"bit")::bit varying, so the
// default doesn't survive a rebuild unchanged. Servers from 11 print
// '1001'::bit varying, which does. An Override can't set the default
// expression, so the column is left out instead.
var pgBitVaryingBefore11 = typetest.Override{
	Before:   "v11.0.0",
	Variants: []typetest.Variant{typetest.NotNull, typetest.Nullable},
}

// pgExprDefaultBefore10 returns the override for an expression column's
// default_value on servers before 10, which write the SQL-standard functions
// (CURRENT_DATE, LOCALTIMESTAMP, CURRENT_USER and the like) in their older
// form: ('now'::text)::date where 10 and later write CURRENT_DATE.
func pgExprDefaultBefore10(def string) typetest.Override {
	return typetest.Override{
		Before:     "v10.0.0",
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is(def)}},
	}
}

// TestColumnTypes_Domain covers domains that Sakila doesn't have, which the
// main table can't: each must exist before the table that uses it, and only
// an identity case runs setup statements. A domain column reports the domain
// in base_type, its schema in type_schema, the schema-qualified name in
// column_type, and in underlying_type the built-in type at the bottom of it,
// even through another domain. Its kind is that type's (#1365, D16).
func TestColumnTypes_Domain(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Pg) {
		t.Skipf("source %s not configured", sakila.Pg)
	}
	db := th.OpenDB(th.Source(sakila.Pg))

	// The sakila database is shared, so the domains are named uniquely, as
	// the test tables are. typetest.Run drops its tables before these
	// cleanups run, so nothing uses a domain when it's dropped, and the
	// cleanups run in reverse, so a domain is dropped before the one under it.
	createDomain := func(name, decl string) {
		_, err := db.ExecContext(th.Context, "CREATE DOMAIN public."+name+" AS "+decl)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := db.ExecContext(context.Background(), "DROP DOMAIN public."+name)
			require.NoError(t, err)
		})
	}
	code := stringz.UniqTableName("code")
	createDomain(code, "VARCHAR(16)")
	shortCode := stringz.UniqTableName("short_code")
	createDomain(shortCode, "public."+code+" CHECK (length(VALUE) <= 8)")
	amount := stringz.UniqTableName("amount")
	createDomain(amount, "NUMERIC(5,2)")

	varchar16 := sqlz.TypeInfo{
		BaseType: "character varying", ColumnType: "character varying(16)", TypeParams: new(pgLength(16)),
	}
	cfg := pgConfig
	cfg.Cases = []typetest.Case{
		typetest.NewCase("domain_code", "public."+code, fixt.TextZ, "0123456789abcdef", code, "public."+code,
			kind.Text).
			WithWantTypeSchema("public").
			WithWantUnderlyingType(varchar16).
			WithWantDefault("'0123456789abcdef'::character varying"),
		typetest.NewCase("domain_short_code", "public."+shortCode, fixt.TextZ, "01234567", shortCode,
			"public."+shortCode, kind.Text).
			WithWantTypeSchema("public").
			WithWantUnderlyingType(varchar16).
			WithWantDefault("'01234567'::character varying"),
		typetest.NewCase("domain_amount", "public."+amount, fixt.DecimalZ, pgNumeric5_2Max, amount, "public."+amount,
			kind.Decimal).
			WithWantTypeSchema("public").
			WithWantUnderlyingType(sqlz.TypeInfo{
				BaseType: "numeric", ColumnType: "numeric(5,2)", TypeParams: new(pgPrecScale(5, 2)),
			}).
			WithWantZero(decimal.New(0, -2)).
			WithWantDefault("999.99"),
	}
	typetest.Run(t, cfg)
}

// pgLiteral renders the inputs Postgres writes differently from
// typetest.DefaultLiteral: bytes, as a bytea hex literal ('\x7365'::bytea);
// a time or time of day for a column with a time zone (TIMESTAMPTZ, TIMETZ)
// with an explicit offset, since Postgres reads one without an offset in the
// session's time zone; and arrays, in Postgres's array literal form ('{1,7}'),
// or NULL for a nil array. The bytea and array literals assume
// standard_conforming_strings, which checkPgSettings checks.
func pgLiteral(col typetest.Column, v any) (string, bool) {
	switch v := v.(type) {
	case []byte:
		if v == nil {
			return "", false
		}
		return "'\\x" + hex.EncodeToString(v) + "'::bytea", true
	case time.Time:
		if typetest.HasTimeZone(col.Case.Decl) {
			return typetest.TimestampTZLiteral(v), true
		}
	case string:
		if typetest.HasTimeZone(col.Case.Decl) {
			return "'" + strings.ReplaceAll(v, "'", "''") + "+00:00'", true
		}
	case []int64:
		if v == nil {
			return "NULL", true
		}
		elems := make([]string, len(v))
		for i, e := range v {
			elems[i] = strconv.FormatInt(e, 10)
		}
		return "'{" + strings.Join(elems, ",") + "}'", true
	case []string:
		if v == nil {
			return "NULL", true
		}
		elems := make([]string, len(v))
		for i, e := range v {
			elems[i] = `"` + strings.ReplaceAll(strings.ReplaceAll(e, `\`, `\\`), `"`, `\"`) + `"`
		}
		return "'" + strings.ReplaceAll("{"+strings.Join(elems, ",")+"}", "'", "''") + "'", true
	}
	return "", false
}

// TestPgLiteral checks the SQL literals pgLiteral renders for the generated
// DDL file: an explicit offset for a column with a time zone and none for one
// without, NULL for a nil array, the escaping of array elements, and the bytea
// hex form. It needs no database.
func TestPgLiteral(t *testing.T) {
	col := func(decl string) typetest.Column { return typetest.Column{Case: &typetest.Case{Decl: decl}} }
	ts := time.Date(2017, 7, 7, 7, 7, 7, 123000000, time.UTC)
	testCases := []struct {
		col  typetest.Column
		in   any
		want string
	}{
		{col("TIMETZ"), "07:07:07", "'07:07:07+00:00'"},
		{col("TIME WITH TIME ZONE"), "07:07:07", "'07:07:07+00:00'"},
		{col("TIME"), "07:07:07", "'07:07:07'"},
		{col("TIMESTAMPTZ(3)"), ts, "'2017-07-07 07:07:07.123+00:00'"},
		{col("TIMESTAMP WITHOUT TIME ZONE"), ts, "'2017-07-07 07:07:07.123'"},
		{col("INTEGER[]"), []int64(nil), "NULL"},
		{col("TEXT[]"), []string(nil), "NULL"},
		{col("TEXT[]"), []string{`a"b`, `c\d`, "it's"}, `'{"a\"b","c\\d","it''s"}'`},
		{col("BYTEA"), []byte("se"), `'\x7365'::bytea`},
	}
	for _, tc := range testCases {
		got, err := typetest.RenderLiteral(pgConfig, tc.col, tc.in)
		require.NoError(t, err, "%s %#v", tc.col.Case.Decl, tc.in)
		require.Equal(t, tc.want, got, "%s %#v", tc.col.Case.Decl, tc.in)
	}
}

// pgRebuild is Postgres's rule for rebuilding a column_type from its type
// fields, as format_type() writes it with an empty search_path (#1365, D7):
//
//   - A user-defined type is its schema and name, each quoted where
//     Postgres requires it (see pgQuoteIdent): public.year.
//   - A length, a fractional-second precision, or a precision and scale
//     follow the name in parentheses: character varying(16), interval(3),
//     numeric(5,2).
//   - timestamp and time are followed by their time zone words, after the
//     precision. Without a time_zone clause, format_type() prints
//     "without time zone".
//
// The driver takes column_type from format_type() itself, so this rule
// isn't the driver's code: the test checks the driver's fields against it,
// and the case's column_type against both.
func pgRebuild(f typetest.TypeFields) string {
	var sb strings.Builder
	if f.TypeSchema != "" {
		sb.WriteString(pgQuoteIdent(f.TypeSchema) + "." + pgQuoteIdent(f.BaseType))
	} else {
		sb.WriteString(f.BaseType)
	}

	p := f.TypeParams
	if p == nil {
		p = &sqlz.TypeParams{}
	}
	switch {
	case p.Length != nil:
		fmt.Fprintf(&sb, "(%d)", *p.Length)
	case p.Precision != nil && p.Scale != nil:
		fmt.Fprintf(&sb, "(%d,%d)", *p.Precision, *p.Scale)
	case p.DatetimePrecision != nil:
		fmt.Fprintf(&sb, "(%d)", *p.DatetimePrecision)
	}

	if f.TypeSchema == "" && (f.BaseType == "timestamp" || f.BaseType == "time") {
		if p.TimeZone.Clause == sqlz.WithTimeZone {
			sb.WriteString(" with time zone")
		} else {
			sb.WriteString(" without time zone")
		}
	}
	return sb.String()
}

// pgQuoteIdent returns s as Postgres's quote_ident() writes it, as
// format_type() does a user-defined type's schema and name: as is if it's a
// lowercase letter or underscore followed by lowercase letters, digits and
// underscores, and isn't a keyword Postgres reserves in any way (see
// pgKeywords); otherwise double-quoted, with each double quote doubled.
func pgQuoteIdent(s string) string {
	safe := s != "" && !pgKeywords[s]
	for i, r := range s {
		switch {
		case r == '_', r >= 'a' && r <= 'z':
		case i > 0 && r >= '0' && r <= '9':
		default:
			safe = false
		}
	}
	if safe {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// pgKeywords holds the keywords that quote_ident() quotes: those of
// Postgres 18 whose category isn't unreserved, from
// SELECT word FROM pg_get_keywords() WHERE catcode <> 'U'. Older servers have
// fewer such keywords (the json functions arrived in 16), so a name that's
// one of the newer ones is quoted there, where the server wouldn't quote it.
var pgKeywords = func() map[string]bool {
	const words = `all analyse analyze and any array as asc asymmetric authorization between bigint
binary bit boolean both case cast char character check coalesce collate collation column
concurrently constraint create cross current_catalog current_date current_role current_schema
current_time current_timestamp current_user dec decimal default deferrable desc distinct do else
end except exists extract false fetch float for foreign freeze from full grant greatest group
grouping having ilike in initially inner inout int integer intersect interval into is isnull join
json json_array json_arrayagg json_exists json_object json_objectagg json_query json_scalar
json_serialize json_table json_value lateral leading least left like limit localtime
localtimestamp merge_action national natural nchar none normalize not notnull null nullif numeric
offset on only or order out outer overlaps overlay placing position precision primary real
references returning right row select session_user setof similar smallint some substring
symmetric system_user table tablesample then time timestamp to trailing treat trim true union
unique user using values varchar variadic verbose when where window with xmlattributes xmlconcat
xmlelement xmlexists xmlforest xmlnamespaces xmlparse xmlpi xmlroot xmlserialize xmltable`
	m := map[string]bool{}
	for w := range strings.FieldsSeq(words) {
		m[w] = true
	}
	return m
}()

// TestPgRebuild checks pgRebuild on each shape of column_type, without a
// database: a bare name, each kind of parameter, the time zone words, and a
// user-defined type, quoted where Postgres requires it.
func TestPgRebuild(t *testing.T) {
	testCases := []struct {
		f    typetest.TypeFields
		want string
	}{
		{typetest.TypeFields{BaseType: "integer"}, "integer"},
		{typetest.TypeFields{BaseType: "character varying"}, "character varying"},
		{typetest.TypeFields{BaseType: "character varying", TypeParams: new(pgLength(16))}, "character varying(16)"},
		{typetest.TypeFields{BaseType: "bit", TypeParams: new(pgLength(1))}, "bit(1)"},
		{typetest.TypeFields{BaseType: `"bit"`}, `"bit"`},
		{typetest.TypeFields{BaseType: "numeric", TypeParams: new(pgPrecScale(5, -2))}, "numeric(5,-2)"},
		{typetest.TypeFields{BaseType: "numeric", TypeParams: new(pgPrecScale(10, 0))}, "numeric(10,0)"},
		{typetest.TypeFields{BaseType: "interval", TypeParams: new(pgDatetimePrec(0))}, "interval(0)"},
		{typetest.TypeFields{BaseType: "timestamp"}, "timestamp without time zone"},
		{typetest.TypeFields{BaseType: "timestamp", TypeParams: new(pgWithTZ)}, "timestamp with time zone"},
		{
			typetest.TypeFields{
				BaseType: "timestamp",
				TypeParams: &sqlz.TypeParams{
					DatetimePrecision: new(int64(3)), TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone},
				},
			},
			"timestamp(3) with time zone",
		},
		{typetest.TypeFields{BaseType: "time", TypeParams: new(pgDatetimePrec(3))}, "time(3) without time zone"},
		{typetest.TypeFields{BaseType: "year", TypeSchema: "public"}, "public.year"},
		{typetest.TypeFields{BaseType: "time", TypeSchema: "public"}, `public."time"`},
		{typetest.TypeFields{BaseType: "user", TypeSchema: "My Schema"}, `"My Schema"."user"`},
		{typetest.TypeFields{BaseType: `a"b`, TypeSchema: "s1"}, `s1."a""b"`},
		{typetest.TypeFields{BaseType: "1abc", TypeSchema: "_s"}, `_s."1abc"`},
		{typetest.TypeFields{BaseType: "a$b", TypeSchema: "s"}, `s."a$b"`},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, pgRebuild(tc.f), "%+v", tc.f)
	}
}

// pgSettings are the session settings the expectations in pgTypeCases
// assume: those of the sakiladb/postgres images.
type pgSettings struct {
	timeZone      string
	dateStyle     string
	intervalStyle string
	lcMonetary    string
	stdStrings    string
}

// checkPgSettings verifies that the session's settings are those the
// expectations assume. TimeZone decides how timestamptz and timetz values
// read back, DateStyle and IntervalStyle how date and interval values are
// formatted, lc_monetary how money values are formatted, and
// standard_conforming_strings how pgLiteral's bytea and array literals are
// read.
func checkPgSettings(ctx context.Context, db sqlz.DB, serverVer string) error {
	var got pgSettings
	err := db.QueryRowContext(ctx,
		"SELECT current_setting('TimeZone'), current_setting('DateStyle'), "+
			"current_setting('IntervalStyle'), current_setting('lc_monetary'), "+
			"current_setting('standard_conforming_strings')").
		Scan(&got.timeZone, &got.dateStyle, &got.intervalStyle, &got.lcMonetary, &got.stdStrings)
	if err != nil {
		return errz.Err(err)
	}

	want := pgSettings{
		timeZone:      "UTC",
		dateStyle:     "ISO, MDY",
		intervalStyle: "postgres",
		lcMonetary:    "en_US.utf8",
		stdStrings:    "on",
	}
	if got != want {
		return errz.Errorf("Postgres %s: settings are %+v, expected %+v", serverVer, got, want)
	}
	return nil
}
