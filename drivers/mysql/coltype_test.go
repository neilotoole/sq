package mysql_test

import (
	"context"
	"database/sql/driver"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file is the MySQL entry in the column-type test suite. Every SQL driver
// has a coltype_test.go that declares one case per column type and hands the
// cases to the shared harness in testh/typetest. The files share a layout:
//
//   - TestColumnTypes and TestColumnTypesDDL, the entry points.
//   - mysqlConfig, the typetest.Config that ties the rest of the file
//     together.
//   - mysqlTypeCases, the case table, then the values and helpers its cases
//     use.
//   - TestColumnTypes_TIMESTAMP6, for a type that needs a table of its own.
//   - The Config hooks (mysqlDefaultExpr, mysqlLiteral, checkMySQLSettings),
//     each followed by its test, if it has one.
//
// See the typetest package doc for what a case is and what the harness checks,
// and testh/typetest/README.md for how to write one.
//
// MariaDB runs the same cases, rewritten for what it reports differently: see
// coltype_mariadb_test.go.

// TestColumnTypes checks what sq reports for each MySQL column type, on MySQL
// and on MariaDB: the inspect fields, the query result kind, and the values
// read back. The
// expectations record current behavior, including values known to be wrong,
// which carry the issue that tracks them. See typetest and #1368.
func TestColumnTypes(t *testing.T) {
	t.Parallel()

	for _, cfg := range []typetest.Config{mysqlConfig, mariadbConfig} {
		t.Run(cfg.Handle, func(t *testing.T) {
			t.Parallel()
			typetest.Run(t, cfg)
		})
	}
}

// TestColumnTypesDDL checks that testdata/coltypes.ddl matches the case
// tables of TestColumnTypes and TestColumnTypes_TIMESTAMP6, which the file
// creates as two tables. See typetest.CheckDDL.
func TestColumnTypesDDL(t *testing.T) {
	typetest.CheckDDL(t, "testdata/coltypes.ddl", "MySQL 9",
		typetest.DDLTable{Name: "coltypes", Config: mysqlConfig},
		typetest.DDLTable{Name: "coltypes_timestamp6", Config: mysqlTimestamp6Config})
}

// mysqlConfig is the typetest configuration for TestColumnTypes.
var mysqlConfig = typetest.Config{
	Handle:          sakila.My,
	RowIDDecl:       "INT NOT NULL PRIMARY KEY",
	Cases:           slices.Concat(mysqlTypeCases, mysqlOnlyCases),
	CheckSettings:   checkMySQLSettings,
	Literal:         mysqlLiteral,
	DefaultExpr:     mysqlDefaultExpr,
	DDLPrelude:      []string{mysqlDDLPrelude},
	DDLCheckSession: []string{mysqlCheckSession},
	Rebuild:         mysqlRebuild,

	DefaultRoundTrip: true,
}

// mysqlOnlyCases are the cases that run on MySQL but not MariaDB, which
// mariadbConfig builds from mysqlTypeCases alone.
var mysqlOnlyCases = []typetest.Case{
	// MySQL has no native UUID type, and sq doesn't treat BINARY(16) as a UUID:
	// UUID_TO_BIN(UUID()) reads back as 16 bytes. MariaDB has no UUID_TO_BIN.
	typetest.NewExprCase("expr_uuid_to_bin", "BINARY(16)", "(UUID_TO_BIN(UUID()))", typetest.NotNullOf[[]byte](),
		"binary", "binary(16)", kind.Bytes).
		WithWantTypeParams(myLength(16)).
		WithMinVer("v8.0.13").
		WithWantDefault("(uuid_to_bin(uuid()))"),

	// An expression default holding a backslash and a quote. The catalog
	// escapes both, and the charset introducer is MySQL's: see
	// mariadbExprConcatCase for MariaDB's.
	typetest.NewExprCase("expr_concat", "VARCHAR(16)", `(CONCAT('a\\b', 'x''y'))`, `a\bx'y`, "varchar",
		"varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithMinVer("v8.0.13").
		WithWantDefault(`(concat(_utf8mb4'a\\b',_utf8mb4'x\'y'))`),
}

// mysqlTypeCases are the MySQL column-type cases, one per type declaration.
// TestColumnTypes runs them, and TestColumnTypesDDL checks
// testdata/coltypes.ddl against them. TIMESTAMP(6) isn't here: see
// TestColumnTypes_TIMESTAMP6.
//
// Each case states the type_params MySQL 8.0.19 and later report, and a
// version override (displayWidthBefore8019) states them for older servers,
// which report every integer's display width. A default_value is DDL-ready
// (#1365, D18): a string, date or time literal is quoted, a number is bare,
// and an expression is in the parentheses MySQL requires.
var mysqlTypeCases = []typetest.Case{
	typetest.NewCase("tinyint", "TINYINT", fixt.IntZ, int64(127), "tinyint", "tinyint", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("tinyint(4)", myWidth(4))).
		WithWantDefault("127"),

	// BOOLEAN is stored as TINYINT(1), and a signed TINYINT(1) is kind bool,
	// with any non-zero value true, by default (driver.mysql.tinyint1-as is
	// bool). Release gate for #1365's phase A (the spec's D17): inspect and
	// query results must both report kind bool, with no known kind mismatch.
	// TestTinyint1As checks the int setting, and its precedence.
	typetest.NewCase("tinyint_1", "TINYINT(1)", fixt.IntZ, int64(1), "tinyint", "tinyint(1)", kind.Bool).
		WithWantTypeParams(myWidth(1)).
		WithWantZero(false).
		WithWantVal(true).
		WithWantDefault("1"),
	// Any non-zero value reads as true, as JDBC reads it: -1 and 2 here.
	typetest.NewCase("tinyint_1_nonzero", "TINYINT(1)", int64(-1), int64(2), "tinyint", "tinyint(1)", kind.Bool).
		WithWantTypeParams(myWidth(1)).
		WithWantZero(true).
		WithWantVal(true).
		WithWantDefault("2"),
	typetest.NewCase("boolean", "BOOLEAN", fixt.BoolZ, fixt.Bool, "tinyint", "tinyint(1)", kind.Bool).
		WithWantTypeParams(myWidth(1)).
		WithWantDefault("1"),
	// TINYINT(1) UNSIGNED and ZEROFILL (which implies UNSIGNED) aren't
	// BOOLEAN, and are kind int whatever driver.mysql.tinyint1-as is. MySQL
	// 8.0.19 and later drop the display width of an UNSIGNED TINYINT(1),
	// but keep it with ZEROFILL.
	typetest.NewCase("tinyint_1_unsigned", "TINYINT(1) UNSIGNED", fixt.IntZ, int64(2), "tinyint",
		"tinyint unsigned", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{Unsigned: true}).
		WithVersionOverrides(displayWidthBefore8019("tinyint(1) unsigned",
			sqlz.TypeParams{DisplayWidth: new(int64(1)), Unsigned: true})).
		WithWantDefault("2"),
	typetest.NewCase("tinyint_1_zerofill", "TINYINT(1) ZEROFILL", fixt.IntZ, int64(2), "tinyint",
		"tinyint(1) unsigned zerofill", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{DisplayWidth: new(int64(1)), Unsigned: true, Zerofill: true}).
		WithWantDefault("2"),
	typetest.NewCase("tinyint_2", "TINYINT(2)", fixt.IntZ, int64(2), "tinyint", "tinyint", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("tinyint(2)", myWidth(2))).
		WithWantDefault("2"),

	typetest.NewCase("smallint", "SMALLINT", fixt.IntZ, int64(32767), "smallint", "smallint", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("smallint(6)", myWidth(6))).
		WithWantDefault("32767"),
	typetest.NewCase("mediumint", "MEDIUMINT", fixt.IntZ, int64(8388607), "mediumint", "mediumint", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("mediumint(9)", myWidth(9))).
		WithWantDefault("8388607"),
	typetest.NewCase("int", "INT", fixt.IntZ, int64(math.MaxInt32), "int", "int", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("int(11)", myWidth(11))).
		WithWantDefault("2147483647"),
	typetest.NewCase("int_11", "INT(11)", fixt.IntZ, fixt.Int, "int", "int", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("int(11)", myWidth(11))).
		WithWantDefault("7"),
	typetest.NewCase("int_24", "INT(24)", fixt.IntZ, fixt.Int, "int", "int", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("int(24)", myWidth(24))).
		WithWantDefault("7"),
	// A negative default stays a bare number.
	typetest.NewCase("int_negative", "INT", fixt.IntZ, int64(-7), "int", "int", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("int(11)", myWidth(11))).
		WithWantDefault("-7"),
	typetest.NewCase("int_unsigned", "INT UNSIGNED", fixt.IntZ, int64(math.MaxUint32), "int", "int unsigned", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{Unsigned: true}).
		WithVersionOverrides(displayWidthBefore8019("int(10) unsigned",
			sqlz.TypeParams{DisplayWidth: new(int64(10)), Unsigned: true})).
		WithWantDefault("4294967295"),
	// ZEROFILL keeps the display width on every version.
	typetest.NewCase("int_zerofill", "INT(5) ZEROFILL", fixt.IntZ, fixt.Int, "int", "int(5) unsigned zerofill",
		kind.Int).
		WithWantTypeParams(sqlz.TypeParams{DisplayWidth: new(int64(5)), Unsigned: true, Zerofill: true}).
		WithWantDefault("00007"),
	typetest.NewCase("bigint", "BIGINT", fixt.IntZ, int64(math.MaxInt64), "bigint", "bigint", kind.Int).
		WithVersionOverrides(displayWidthBefore8019("bigint(20)", myWidth(20))).
		WithWantDefault("9223372036854775807"),

	// candidate issue (#1388): the NOT NULL column wraps values above math.MaxInt64 to
	// negative int64 (the maximum reads back as -1), and querying the nullable
	// column fails: the driver scans it as sql.Null[uint64], which sq doesn't
	// handle.
	typetest.NewCase("bigint_unsigned", "BIGINT UNSIGNED", fixt.IntZ, uint64(math.MaxUint64),
		"bigint", "bigint unsigned", kind.Int).
		WithWantTypeParams(sqlz.TypeParams{Unsigned: true}).
		WithVersionOverrides(displayWidthBefore8019("bigint(20) unsigned",
			sqlz.TypeParams{DisplayWidth: new(int64(20)), Unsigned: true})).
		WithPerVariant(typetest.PerVariant{
			NotNull:   typetest.Want{Val: typetest.Is[any](int64(-1))},
			Nullable:  typetest.Want{QueryErr: typetest.Is("unknown type db(*sql.Null[uint64])")},
			Defaulted: typetest.Want{Val: typetest.Is[any](int64(-1))},
		}).
		WithWantDefault("18446744073709551615"),

	// candidate issue (#1388): BIT is reported as kind int, but its values come back as
	// a string of the raw bytes. A bare BIT is stored as bit(1).
	typetest.NewCase("bit", "BIT", fixt.IntZ, int64(1), "bit", "bit(1)", kind.Int).
		WithWantTypeParams(myLength(1)).
		WithWantZero("\x00").
		WithWantVal("\x01").
		WithWantDefault("b'1'"),
	typetest.NewCase("bit_64", "BIT(64)", fixt.IntZ, fixt.Int, "bit", "bit(64)", kind.Int).
		WithWantTypeParams(myLength(64)).
		WithWantZero("\x00\x00\x00\x00\x00\x00\x00\x00").
		WithWantVal("\x00\x00\x00\x00\x00\x00\x00\x07").
		WithWantDefault("b'111'"),

	// DECIMAL is DECIMAL(10,0): MySQL rounds 77.77 to 78.
	typetest.NewCase("decimal", "DECIMAL", fixt.DecimalZ, fixt.Decimal, "decimal", "decimal(10,0)", kind.Decimal).
		WithWantTypeParams(myPrecScale(10, 0)).
		WithWantVal(decimal.New(78, 0)).
		WithWantDefault("78"),
	typetest.NewCase("decimal_5_2", "DECIMAL(5,2)", fixt.DecimalZ, decimal5_2Max, "decimal", "decimal(5,2)",
		kind.Decimal).
		WithWantTypeParams(myPrecScale(5, 2)).
		WithWantZero(decimal.New(0, -2)).
		WithWantDefault("999.99"),
	typetest.NewCase("decimal_10", "DECIMAL(10)", fixt.DecimalZ, decimal10Max, "decimal", "decimal(10,0)",
		kind.Decimal).
		WithWantTypeParams(myPrecScale(10, 0)).
		WithWantDefault("9999999999"),
	// UNSIGNED on DECIMAL is deprecated since MySQL 8.0.17, but still stored.
	typetest.NewCase("decimal_unsigned", "DECIMAL(5,2) UNSIGNED", fixt.DecimalZ, decimal5_2Max, "decimal",
		"decimal(5,2) unsigned", kind.Decimal).
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2)), Unsigned: true}).
		WithWantZero(decimal.New(0, -2)).
		WithWantDefault("999.99"),

	// FLOAT is single precision. candidate issue (#1388): the NOT NULL column returns
	// the float32 value widened (7.699999809265137), while the nullable column
	// returns 7.7.
	typetest.NewCase("float", "FLOAT", fixt.FloatZ, fixt.Float, "float", "float", kind.Float).
		WithPerVariant(typetest.PerVariant{
			NotNull:   typetest.Want{Val: typetest.Is[any](float64(float32(fixt.Float)))},
			Defaulted: typetest.Want{Val: typetest.Is[any](float64(float32(fixt.Float)))},
		}).
		WithWantDefault("7.7"),

	// FLOAT(M,D) and DOUBLE(M,D) are deprecated since MySQL 8.0.17, but still
	// stored with their precision and scale.
	typetest.NewCase("double_7_4", "DOUBLE(7,4)", fixt.FloatZ, fixt.Float, "double", "double(7,4)", kind.Float).
		WithWantTypeParams(myPrecScale(7, 4)).
		WithWantDefault("7.7000"),

	typetest.NewCase("double", "DOUBLE", fixt.FloatZ, fixt.Float, "double", "double", kind.Float).
		WithWantDefault("7.7"),
	// A CHAR declared without a length is char(1).
	typetest.NewCase("char", "CHAR", fixt.TextZ, "7", "char", "char(1)", kind.Text).
		WithWantTypeParams(myLength(1)).
		WithWantDefault("'7'"),
	typetest.NewCase("char_255", "CHAR(255)", fixt.TextZ, fixt.Text, "char", "char(255)", kind.Text).
		WithWantTypeParams(myLength(255)).
		WithWantDefault("'seven'"),
	typetest.NewCase("varchar_16", "VARCHAR(16)", fixt.TextZ, "0123456789abcdef", "varchar", "varchar(16)",
		kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault("'0123456789abcdef'"),
	typetest.NewCase("varchar_255", "VARCHAR(255)", fixt.TextZ, fixt.Text, "varchar", "varchar(255)", kind.Text).
		WithWantTypeParams(myLength(255)).
		WithWantDefault("'seven'"),

	// String defaults that D18's quoting and escaping must get right: a
	// quote, a backslash, control characters, and strings that look like NULL
	// or a number.
	typetest.NewCase("varchar_quote", "VARCHAR(16)", fixt.TextZ, "it's", "varchar", "varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault("'it''s'"),
	typetest.NewCase("varchar_backslash", "VARCHAR(16)", fixt.TextZ, `a\b`, "varchar", "varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault(`'a\\b'`),
	// A newline, carriage return and NUL are escaped; a tab, Ctrl-Z and a
	// double quote aren't.
	typetest.NewCase("varchar_control", "VARCHAR(16)", fixt.TextZ, "a\nb\rc\x00d\te\x1af\"", "varchar", "varchar(16)",
		kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault("'a\\nb\\rc\\0d\te\x1af\"'"),
	typetest.NewCase("varchar_null_string", "VARCHAR(16)", fixt.TextZ, "NULL", "varchar", "varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault("'NULL'"),
	typetest.NewCase("varchar_number_string", "VARCHAR(16)", fixt.TextZ, "5", "varchar", "varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault("'5'"),
	// The zero input is the empty string, and the default is too.
	typetest.NewCase("varchar_empty", "VARCHAR(16)", "x", fixt.TextZ, "varchar", "varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault("''"),

	// The TEXT, BLOB, JSON and spatial types take a default only as an
	// expression (see mysqlDefaultExpr), from 8.0.13. The catalog stores it
	// with a charset introducer, and its quotes escaped, which are undone.
	typetest.NewCase("tinytext", "TINYTEXT", fixt.TextZ, fixt.Text, "tinytext", "tinytext", kind.Text).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(_utf8mb4'seven')"),
	typetest.NewCase("text", "TEXT", fixt.TextZ, fixt.Text, "text", "text", kind.Text).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(_utf8mb4'seven')"),
	typetest.NewCase("mediumtext", "MEDIUMTEXT", fixt.TextZ, fixt.Text, "mediumtext", "mediumtext", kind.Text).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(_utf8mb4'seven')"),
	typetest.NewCase("longtext", "LONGTEXT", fixt.TextZ, fixt.Text, "longtext", "longtext", kind.Text).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(_utf8mb4'seven')"),

	// BINARY pads values to its length with zero bytes. MySQL 8 stores a
	// BINARY or VARBINARY default as hex up to its first NUL byte, so the
	// driver reads the exact bytes, padding included (see binaryDefaultBefore8
	// for 5.x).
	typetest.NewCase("binary_64", "BINARY(64)", fixt.BytesZ, fixt.Bytes, "binary", "binary(64)", kind.Bytes).
		WithWantTypeParams(myLength(64)).
		WithWantZero(typetest.ZeroPadded(fixt.BytesZ, 64)).
		WithWantVal(typetest.ZeroPadded(fixt.Bytes, 64)).
		WithWantDefault("0x736576656E" + strings.Repeat("00", 59)).
		WithVersionOverrides(binaryDefaultBefore8(`'seven` + strings.Repeat(`\0`, 59) + `'`)),
	// A default whose bytes start with NUL, and hold another NUL inside,
	// which information_schema truncates to 0x on MySQL 8.
	typetest.NewCase("binary_nul", "BINARY(4)", fixt.BytesZ, []byte{0, 'a', 0, 'b'}, "binary", "binary(4)",
		kind.Bytes).
		WithWantTypeParams(myLength(4)).
		WithWantZero(typetest.ZeroPadded(fixt.BytesZ, 4)).
		WithWantDefault("0x00610062").
		WithVersionOverrides(binaryDefaultBefore8(`'\0a\0b'`)),

	typetest.NewCase("varbinary_64", "VARBINARY(64)", fixt.BytesZ, fixt.Bytes, "varbinary", "varbinary(64)",
		kind.Bytes).
		WithWantTypeParams(myLength(64)).
		WithWantDefault("0x736576656E").
		WithVersionOverrides(binaryDefaultBefore8("'seven'")),
	// A trailing NUL, which information_schema drops on MySQL 8.
	typetest.NewCase("varbinary_nul", "VARBINARY(8)", fixt.BytesZ, []byte{'a', 0}, "varbinary", "varbinary(8)",
		kind.Bytes).
		WithWantTypeParams(myLength(8)).
		WithWantDefault("0x6100").
		WithVersionOverrides(binaryDefaultBefore8(`'a\0'`)),
	// An empty default, the zero input here.
	typetest.NewCase("varbinary_empty", "VARBINARY(8)", []byte("x"), []byte{}, "varbinary", "varbinary(8)",
		kind.Bytes).
		WithWantTypeParams(myLength(8)).
		WithWantDefault("''"),

	typetest.NewCase("tinyblob", "TINYBLOB", fixt.BytesZ, fixt.Bytes, "tinyblob", "tinyblob", kind.Bytes).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(0x736576656e)"),
	typetest.NewCase("blob", "BLOB", fixt.BytesZ, fixt.Bytes, "blob", "blob", kind.Bytes).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(0x736576656e)"),
	typetest.NewCase("mediumblob", "MEDIUMBLOB", fixt.BytesZ, fixt.Bytes, "mediumblob", "mediumblob", kind.Bytes).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(0x736576656e)"),
	typetest.NewCase("longblob", "LONGBLOB", fixt.BytesZ, fixt.Bytes, "longblob", "longblob", kind.Bytes).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(0x736576656e)"),
	typetest.NewCase("date", "DATE", fixt.DateZ, fixt.Date, "date", "date", kind.Date).
		WithWantDefault("'2017-07-07'"),
	typetest.NewCase("datetime", "DATETIME", fixt.DatetimeZ, fixt.Datetime, "datetime", "datetime", kind.Datetime).
		WithWantDefault("'2017-07-07 07:07:07'"),
	typetest.NewCase("datetime_6", "DATETIME(6)", fixt.DatetimeZ, datetimeMicros, "datetime", "datetime(6)",
		kind.Datetime).
		WithWantTypeParams(myDatetimePrec(6)).
		WithWantDefault("'2017-07-07 07:07:07.123456'"),

	// With explicit_defaults_for_timestamp off (the 5.x images), the first
	// TIMESTAMP column in a table, if it's NOT NULL and declares no default,
	// gets an implicit one. col_timestamp is that column: keep it the first
	// TIMESTAMP case. See TestColumnTypes_TIMESTAMP6.
	typetest.NewCase("timestamp", "TIMESTAMP", fixt.DatetimeZ, fixt.Datetime, "timestamp", "timestamp",
		kind.Datetime).
		WithVersionOverrides(typetest.Override{
			Before:     "v8.0.0",
			PerVariant: typetest.PerVariant{NotNull: typetest.Want{Default: typetest.Is("CURRENT_TIMESTAMP")}},
		}).
		WithWantDefault("'2017-07-07 07:07:07'"),

	// The TIMESTAMP(6) type case isn't here: it needs a table of its own on
	// the 5.x images. See TestColumnTypes_TIMESTAMP6. The expression case
	// expr_current_timestamp_6 is here: its declared default keeps it from
	// getting an implicit one.

	typetest.NewCase("time", "TIME", fixt.TimeOfDayZ, fixt.TimeOfDay, "time", "time", kind.Time).
		WithWantDefault("'07:07:07'"),
	typetest.NewCase("time_3", "TIME(3)", fixt.TimeOfDayZ, "12:34:56.789", "time", "time(3)", kind.Time).
		WithWantTypeParams(myDatetimePrec(3)).
		WithWantZero("00:00:00.000").
		WithWantDefault("'12:34:56.789'"),

	// MySQL reads a YEAR of 1 to 69 as 2001 to 2069.
	typetest.NewCase("year", "YEAR", fixt.IntZ, fixt.Int, "year", "year", kind.Int).
		WithWantVal(int64(2007)).
		WithVersionOverrides(displayWidthBefore8019("year(4)", myWidth(4))).
		WithWantDefault("2007"),

	// An inline ENUM or SET's column_type holds its values, which have no
	// type_params field yet.
	typetest.NewCase("enum", "ENUM('alfa','bravo','charlie')", fixt.EnumAlfa, fixt.EnumBravo,
		"enum", "enum('alfa','bravo','charlie')", kind.Text).
		WithRebuildExempt(mysqlEnumExempt).
		WithWantDefault("'bravo'"),
	typetest.NewCase("set", "SET('alfa','bravo','charlie')", fixt.EnumAlfa, "alfa,bravo",
		"set", "set('alfa','bravo','charlie')", kind.Text).
		WithRebuildExempt(mysqlEnumExempt).
		WithWantDefault("'alfa,bravo'"),
	typetest.NewCase("json", "JSON", fixt.JSONZ, fixt.JSON, "json", "json", kind.Text).
		WithMinVer("v5.7.8").
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(_utf8mb4'{\"val\": 7}')"),

	// candidate issue (#1388): spatial types have no kind, and their values come back
	// as a string of MySQL's internal format (a 4-byte SRID, then WKB) rather
	// than as WKB or text.
	typetest.NewCase("geometry", "GEOMETRY", point11, point22, "geometry", "geometry", kind.Unknown).
		WithWantZero(srid0 + point11WKB).
		WithWantVal(srid0 + point22WKB).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(st_geomfromtext(_utf8mb4'POINT(2 2)'))"),
	typetest.NewCase("point", "POINT", point11, point22, "point", "point", kind.Unknown).
		WithWantZero(srid0 + point11WKB).
		WithWantVal(srid0 + point22WKB).
		WithVersionOverrides(mysqlNoDefaultBefore8013).
		WithWantDefault("(st_geomfromtext(_utf8mb4'POINT(2 2)'))"),

	// Expression defaults.
	// A value that changes every row is checked only as a non-NULL value of
	// its Go type, never against the clock. See typetest.NewExprCase.
	//
	// The TIMESTAMP cases must stay after col_timestamp, the first TIMESTAMP
	// column in the table on 5.x (see TestColumnTypes_TIMESTAMP6). Declaring a
	// default keeps them from getting an implicit one.
	//
	// CURRENT_TIMESTAMP stays bare, as SHOW CREATE TABLE writes it.
	typetest.NewExprCase("expr_current_timestamp", "TIMESTAMP", "CURRENT_TIMESTAMP", typetest.NotNullOf[time.Time](),
		"timestamp", "timestamp", kind.Datetime).
		WithWantDefault("CURRENT_TIMESTAMP"),
	typetest.NewExprCase("expr_current_timestamp_6", "TIMESTAMP(6)", "CURRENT_TIMESTAMP(6)",
		typetest.NotNullOf[time.Time](), "timestamp", "timestamp(6)", kind.Datetime).
		WithWantTypeParams(myDatetimePrec(6)).
		WithWantDefault("CURRENT_TIMESTAMP(6)"),
	typetest.NewExprCase("expr_current_timestamp_datetime", "DATETIME", "CURRENT_TIMESTAMP",
		typetest.NotNullOf[time.Time](), "datetime", "datetime", kind.Datetime).
		WithWantDefault("CURRENT_TIMESTAMP"),
	typetest.NewExprCase("expr_now_datetime", "DATETIME", "NOW()", typetest.NotNullOf[time.Time](), "datetime",
		"datetime", kind.Datetime).
		WithWantDefault("CURRENT_TIMESTAMP"),
	// candidate issue (#1388): inspect doesn't report the ON UPDATE.
	typetest.NewExprCase("expr_on_update", "TIMESTAMP", "CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP",
		typetest.NotNullOf[time.Time](), "timestamp", "timestamp", kind.Datetime).
		WithWantDefault("CURRENT_TIMESTAMP"),

	// MySQL accepts a parenthesized expression as a default from 8.0.13. The
	// catalog drops the parentheses, which MySQL requires, and default_value
	// restores them.
	typetest.NewExprCase("expr_current_date", "DATE", "(CURRENT_DATE)", typetest.NotNullOf[time.Time](), "date",
		"date", kind.Date).
		WithMinVer("v8.0.13").
		WithWantDefault("(curdate())"),
	// A parenthesized CURRENT_TIMESTAMP is stored as now(), and isn't bare.
	typetest.NewExprCase("expr_paren_current_timestamp", "DATETIME", "(CURRENT_TIMESTAMP)",
		typetest.NotNullOf[time.Time](), "datetime", "datetime", kind.Datetime).
		WithMinVer("v8.0.13").
		WithWantDefault("(now())"),
	typetest.NewExprCase("expr_uuid", "CHAR(36)", "(UUID())", typetest.NotNullOf[string](), "char", "char(36)",
		kind.Text).
		WithWantTypeParams(myLength(36)).
		WithMinVer("v8.0.13").
		WithWantDefault("(uuid())"),
	typetest.NewExprCase("expr_rand", "DOUBLE", "(RAND())", typetest.NotNullOf[float64](), "double", "double",
		kind.Float).
		WithMinVer("v8.0.13").
		WithWantDefault("(rand())"),
	typetest.NewExprCase("expr_seven", "INT", "(1 + 6)", int64(7), "int", "int", kind.Int).
		WithMinVer("v8.0.13").
		WithWantDefault("((1 + 6))"),
	typetest.NewExprCase("expr_lower", "VARCHAR(20)", "(LOWER('SEVEN'))", "seven", "varchar", "varchar(20)",
		kind.Text).
		WithWantTypeParams(myLength(20)).
		WithMinVer("v8.0.13").
		WithWantDefault("(lower(_utf8mb4'SEVEN'))"),

	// Identity, sequences and generated columns.
	// An AUTO_INCREMENT column must be a key. Each gets a table of its own.
	// The catalog records no default for it.
	typetest.NewIdentityCase("ident_tinyint", "TINYINT AUTO_INCREMENT UNIQUE", "tinyint", "tinyint", kind.Int).
		WithWant(mysqlAutoIncrement).
		WithVersionOverrides(displayWidthBefore8019("tinyint(4)", myWidth(4))),
	typetest.NewIdentityCase("ident_int", "INT AUTO_INCREMENT UNIQUE", "int", "int", kind.Int).
		WithWant(mysqlAutoIncrement).
		WithVersionOverrides(displayWidthBefore8019("int(11)", myWidth(11))),
	typetest.NewIdentityCase("ident_bigint_u", "BIGINT UNSIGNED AUTO_INCREMENT UNIQUE", "bigint", "bigint unsigned",
		kind.Int).
		WithWant(mysqlAutoIncrement).
		WithWantTypeParams(sqlz.TypeParams{Unsigned: true}).
		WithVersionOverrides(displayWidthBefore8019("bigint(20) unsigned",
			sqlz.TypeParams{DisplayWidth: new(int64(20)), Unsigned: true})),
	// Generated columns arrived in MySQL 5.7.6.
	typetest.NewGeneratedCase("gen_int_v", "INT", "GENERATED ALWAYS AS (row_id * 2) VIRTUAL",
		[3]any{int64(2), int64(4), int64(6)}, "int", "int", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("(`row_id` * 2)")}).
		WithMinVer("v5.7.6").
		WithVersionOverrides(displayWidthBefore8019("int(11)", myWidth(11))),
	typetest.NewGeneratedCase("gen_int_s", "INT", "GENERATED ALWAYS AS (row_id * 2) STORED",
		[3]any{int64(2), int64(4), int64(6)}, "int", "int", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("(`row_id` * 2)")}).
		WithMinVer("v5.7.6").
		WithVersionOverrides(displayWidthBefore8019("int(11)", myWidth(11))),
	typetest.NewGeneratedCase("gen_text", "VARCHAR(16)", "GENERATED ALWAYS AS (CONCAT('g', row_id)) VIRTUAL",
		[3]any{"g1", "g2", "g3"}, "varchar", "varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is(mysqlGenConcat)}).
		WithMinVer("v5.7.6").
		WithVersionOverrides(mysqlGenConcatBefore8),
	typetest.NewGeneratedCase("gen_coll", "VARCHAR(16) COLLATE utf8mb4_bin",
		"GENERATED ALWAYS AS (CONCAT('g', row_id)) VIRTUAL", [3]any{"g1", "g2", "g3"}, "varchar", "varchar(16)",
		kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is(mysqlGenConcat)}).
		WithMinVer("v5.7.6").
		WithVersionOverrides(mysqlGenConcatBefore8).
		WithWantCollation("utf8mb4_bin"),
	typetest.NewCase("coll_bin", "VARCHAR(16) COLLATE utf8mb4_bin", fixt.TextZ, fixt.Text, "varchar",
		"varchar(16)", kind.Text).
		WithWantTypeParams(myLength(16)).
		WithWantDefault("'seven'").
		WithWantCollation("utf8mb4_bin"),
}

// mysqlEnumExempt is the rebuild exemption of an inline ENUM or SET, whose
// value list has no type_params field.
const mysqlEnumExempt = "enum and set value lists have no type_params field (#1833)"

// myWidth, myLength, myPrecScale and myDatetimePrec return the type_params
// of a column type with a display width, a length, a precision and scale, or
// a fractional-seconds precision.
func myWidth(n int64) sqlz.TypeParams { return sqlz.TypeParams{DisplayWidth: &n} }

func myLength(n int64) sqlz.TypeParams { return sqlz.TypeParams{Length: &n} }

func myPrecScale(p, s int64) sqlz.TypeParams { return sqlz.TypeParams{Precision: &p, Scale: &s} }

func myDatetimePrec(n int64) sqlz.TypeParams { return sqlz.TypeParams{DatetimePrecision: &n} }

// mysqlRebuild is MySQL's rule for rebuilding a column_type from its type
// fields, as SHOW CREATE TABLE writes the type:
//
//   - The base type, then any parameters in parentheses: a display width,
//     length or fractional-seconds precision (int(11), varchar(16),
//     datetime(6)), or a precision and scale (decimal(5,2)).
//   - Then unsigned and zerofill, in that order, where set.
//
// The driver takes column_type from information_schema itself, so this rule
// isn't the driver's code: the test checks the driver's fields against it,
// and the case's column_type against both.
func mysqlRebuild(f typetest.TypeFields) string {
	var sb strings.Builder
	sb.WriteString(f.BaseType)

	p := f.TypeParams
	if p == nil {
		p = &sqlz.TypeParams{}
	}
	switch {
	case p.DisplayWidth != nil:
		fmt.Fprintf(&sb, "(%d)", *p.DisplayWidth)
	case p.Length != nil:
		fmt.Fprintf(&sb, "(%d)", *p.Length)
	case p.Precision != nil && p.Scale != nil:
		fmt.Fprintf(&sb, "(%d,%d)", *p.Precision, *p.Scale)
	case p.DatetimePrecision != nil:
		fmt.Fprintf(&sb, "(%d)", *p.DatetimePrecision)
	}
	if p.Unsigned {
		sb.WriteString(" unsigned")
	}
	if p.Zerofill {
		sb.WriteString(" zerofill")
	}
	return sb.String()
}

// TestMySQLRebuild checks mysqlRebuild on forms the case table doesn't
// cover on every version. It needs no database.
func TestMySQLRebuild(t *testing.T) {
	testCases := []struct {
		base string
		p    *sqlz.TypeParams
		want string
	}{
		{"int", nil, "int"},
		{"int", &sqlz.TypeParams{DisplayWidth: new(int64(11))}, "int(11)"},
		{"int", &sqlz.TypeParams{DisplayWidth: new(int64(5)), Unsigned: true, Zerofill: true}, "int(5) unsigned zerofill"},
		{"float", &sqlz.TypeParams{Unsigned: true}, "float unsigned"},
		{"decimal", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(0))}, "decimal(5,0)"},
		{"varchar", &sqlz.TypeParams{Length: new(int64(16))}, "varchar(16)"},
		{"time", &sqlz.TypeParams{DatetimePrecision: new(int64(0))}, "time(0)"},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, mysqlRebuild(typetest.TypeFields{BaseType: tc.base, TypeParams: tc.p}))
	}
}

// These are inputs for the cases that declare a precision: a time with
// fractional seconds, and the largest value a decimal type of that precision
// holds.
var (
	datetimeMicros = time.Date(2017, 7, 7, 7, 7, 7, 123456000, time.UTC)
	decimal5_2Max  = decimal.RequireFromString("999.99")
	decimal10Max   = decimal.RequireFromString("9999999999")
)

// point11 and point22 are the SQL inputs for the spatial columns: POINT(1 1)
// and POINT(2 2).
const (
	point11 = typetest.SQL("ST_GeomFromText('POINT(1 1)')")
	point22 = typetest.SQL("ST_GeomFromText('POINT(2 2)')")
)

// A spatial column reads back today as a string of MySQL's internal format:
// a 4-byte SRID (srid0), then the little-endian WKB of the value
// (point11WKB, point22WKB).
const (
	srid0      = "\x00\x00\x00\x00"
	point11WKB = "\x01\x01\x00\x00\x00" + // little-endian, type 1 (point)
		"\x00\x00\x00\x00\x00\x00\xf0?" + // x = 1.0
		"\x00\x00\x00\x00\x00\x00\xf0?" // y = 1.0
	point22WKB = "\x01\x01\x00\x00\x00" + // little-endian, type 1 (point)
		"\x00\x00\x00\x00\x00\x00\x00@" + // x = 2.0
		"\x00\x00\x00\x00\x00\x00\x00@" // y = 2.0
)

// mysqlAutoIncrement is what an AUTO_INCREMENT column expects beyond its
// type.
var mysqlAutoIncrement = typetest.Want{AutoIncrement: typetest.Is(true)}

// mysqlGenConcat is the generation expression MySQL reports for
// CONCAT('g', row_id).
const mysqlGenConcat = "concat(_utf8mb4\\'g\\',`row_id`)"

// mysqlGenConcatBefore8 is the override for mysqlGenConcat on MySQL 5.7,
// which writes the string literal without its character set introducer. The
// change is somewhere in the 8.0 series: 8.4 is the oldest 8.x the tests run.
var mysqlGenConcatBefore8 = typetest.Override{
	Before: "v8.0.0",
	Want:   typetest.Want{GeneratedExpr: typetest.Is("concat('g',`row_id`)")},
}

// displayWidthBefore8019 returns the override for an integer or YEAR column
// type on servers before 8.0.19, which still report the display width
// (int(11), year(4)), as colType and params. 8.0.19 stopped reporting it,
// except for a signed TINYINT(1) and ZEROFILL columns.
func displayWidthBefore8019(colType string, params sqlz.TypeParams) typetest.Override {
	return typetest.Override{
		Before: "v8.0.19",
		Want:   typetest.Want{ColumnType: typetest.Is(colType), TypeParams: typetest.Is(params)},
	}
}

// binaryDefaultBefore8 returns the override for a BINARY or VARBINARY
// column's default_value on 5.x servers, which store the default's raw
// bytes, a BINARY column's NUL padding included, where 8.4 stores it in hex
// up to its first NUL. On 5.x, the driver quotes and escapes the raw bytes as
// a string literal (def). The exact version of the change is unknown: the
// images are 5.7.44 and 8.4.
func binaryDefaultBefore8(def string) typetest.Override {
	return typetest.Override{
		Before:     "v8.0.0",
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is(def)}},
	}
}

// mysqlNoDefaultBefore8013 drops the Defaulted column on servers before
// 8.0.13, which reject any default on a BLOB, TEXT, JSON or spatial column
// (see mysqlNeedsExprDefault).
var mysqlNoDefaultBefore8013 = typetest.Override{
	Before:   "v8.0.13",
	Variants: []typetest.Variant{typetest.NotNull, typetest.Nullable},
}

// TestColumnTypes_TIMESTAMP6 is TestColumnTypes for a single case,
// TIMESTAMP(6), which runs in a table of its own. It's the same harness and
// the same checks as TestColumnTypes; only the table differs.
//
// The reason is MySQL's handling of TIMESTAMP columns on the 5.x images,
// where explicit_defaults_for_timestamp is off (checkMySQLSettings pins
// this). With that setting off, MySQL gives TIMESTAMP columns implicit
// defaults, by position in the table:
//
//   - the first TIMESTAMP column in the table, unless it's declared NULL or
//     declares a DEFAULT or ON UPDATE, gets
//     DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP;
//   - every later TIMESTAMP column, unless it's declared NULL or declares a
//     DEFAULT, gets DEFAULT '0000-00-00 00:00:00'.
//
// Only the first TIMESTAMP column can get CURRENT_TIMESTAMP: if it's declared
// NULL, no column does. TestColumnTypes's first TIMESTAMP column is
// col_timestamp, declared NOT NULL, so a TIMESTAMP(6) NOT NULL column in that
// table would be a later one, and get the zero-date default. The 5.7 image's strict sql_mode
// (NO_ZERO_DATE) rejects that, so CREATE TABLE fails for the whole table:
// "Error 1067 (42000): Invalid default value for 'col_timestamp_6'". In a
// table of its own, col_timestamp_6 is the first TIMESTAMP column, gets the
// CURRENT_TIMESTAMP default instead, and the table can be created on
// every version. The nullable column, declared NULL explicitly, gets no
// implicit default on any version.
//
// MySQL 8.0 turned explicit_defaults_for_timestamp on by default, so on 8 and
// 9 neither column gets an implicit default, and TIMESTAMP(6) could share the
// main table. Keeping it here on every version keeps it one case, with one set
// of expectations.
func TestColumnTypes_TIMESTAMP6(t *testing.T) {
	t.Parallel()

	for _, cfg := range []typetest.Config{mysqlTimestamp6Config, mariadbTimestamp6Config} {
		t.Run(cfg.Handle, func(t *testing.T) {
			t.Parallel()
			typetest.Run(t, cfg)
		})
	}
}

// mysqlTimestamp6Config is the typetest configuration for
// TestColumnTypes_TIMESTAMP6.
var mysqlTimestamp6Config = typetest.Config{
	Handle:          sakila.My,
	RowIDDecl:       "INT NOT NULL PRIMARY KEY",
	Cases:           []typetest.Case{mysqlTimestamp6Case},
	CheckSettings:   checkMySQLSettings,
	Literal:         mysqlLiteral,
	DefaultExpr:     mysqlDefaultExpr,
	DDLPrelude:      []string{mysqlDDLPrelude},
	DDLCheckSession: []string{mysqlCheckSession},
	Rebuild:         mysqlRebuild,

	DefaultRoundTrip: true,
}

// mysqlTimestamp6Case is the TIMESTAMP(6) case for TestColumnTypes_TIMESTAMP6.
// On the 5.x images its NOT NULL column, the first TIMESTAMP column in its
// table, gets the implicit default MySQL gives that column.
var mysqlTimestamp6Case = typetest.NewCase("timestamp_6", "TIMESTAMP(6)", fixt.DatetimeZ, datetimeMicros,
	"timestamp", "timestamp(6)", kind.Datetime).
	WithWantTypeParams(myDatetimePrec(6)).
	WithVersionOverrides(typetest.Override{
		Before:     "v8.0.0",
		PerVariant: typetest.PerVariant{NotNull: typetest.Want{Default: typetest.Is("CURRENT_TIMESTAMP(6)")}},
	}).
	WithWantDefault("'2017-07-07 07:07:07.123456'")

// mysqlDDLPrelude starts the generated DDL file: MySQL reads a TIMESTAMP
// literal in the session's time zone, and the literals are UTC.
const mysqlDDLPrelude = "SET time_zone = '+00:00'"

// mysqlCheckSession sets the ddl subtest's session to an odd time zone (see
// typetest.Config.DDLCheckSession), as an offset, which works on any server,
// with or without its time zone tables loaded.
const mysqlCheckSession = "SET time_zone = '" + typetest.CheckTimeZoneOffset + "'"

// mysqlDefaultExpr writes lit as the default expression of a Defaulted
// column. MySQL 8.0.13+ accepts a default on a BLOB, TEXT, JSON or spatial
// column only as an expression, in parentheses, and needs parentheses around
// any expression default, such as a SQL input. Other literals are used as is.
func mysqlDefaultExpr(col typetest.Column, lit string) string {
	if _, ok := col.Case.Val.(typetest.SQL); ok || mysqlNeedsExprDefault(col.Case.Decl) {
		return "(" + lit + ")"
	}
	return lit
}

// mysqlNeedsExprDefault reports whether a column declared decl can take a
// default only as an expression: a BLOB, TEXT, JSON or spatial column. Before
// 8.0.13, MySQL rejects any default on those types.
func mysqlNeedsExprDefault(decl string) bool {
	switch base, _, _ := strings.Cut(strings.ToUpper(decl), "("); base {
	case "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB",
		"TINYTEXT", "TEXT", "MEDIUMTEXT", "LONGTEXT",
		"JSON",
		"GEOMETRY", "POINT", "LINESTRING", "POLYGON",
		"MULTIPOINT", "MULTILINESTRING", "MULTIPOLYGON", "GEOMETRYCOLLECTION":
		return true
	default:
		return false
	}
}

// TestMySQLDefaultExpr checks which default literals mysqlDefaultExpr puts in
// parentheses: one for a BLOB, TEXT, JSON or spatial column, and any SQL
// input. It needs no database.
func TestMySQLDefaultExpr(t *testing.T) {
	col := func(decl string, val any) typetest.Column {
		return typetest.Column{Case: &typetest.Case{Decl: decl, Val: val}}
	}
	require.Equal(t, "7", mysqlDefaultExpr(col("INT", int64(7)), "7"))
	require.Equal(t, "'seven'", mysqlDefaultExpr(col("VARCHAR(16)", "seven"), "'seven'"))
	// MySQL 8.0.13+ takes a default for these types only as an expression.
	require.Equal(t, "('seven')", mysqlDefaultExpr(col("TEXT", "seven"), "'seven'"))
	require.Equal(t, "('seven')", mysqlDefaultExpr(col("LONGTEXT", "seven"), "'seven'"))
	require.Equal(t, "(X'7365')", mysqlDefaultExpr(col("BLOB", []byte("se")), "X'7365'"))
	require.Equal(t, `('{"val": 7}')`, mysqlDefaultExpr(col("JSON", `{"val": 7}`), `'{"val": 7}'`))
	// A SQL input is an expression, whatever the type.
	require.Equal(t, "(ST_GeomFromText('POINT(2 2)'))",
		mysqlDefaultExpr(col("POINT", point22), "ST_GeomFromText('POINT(2 2)')"))
}

// mysqlLiteral renders the inputs MySQL writes differently from
// typetest.DefaultLiteral: bytes, as a hex literal (X'7365'), and strings with
// backslashes escaped, since MySQL reads a backslash in a string literal as an
// escape. A NUL, newline, carriage return or Ctrl-Z is written as an escape
// too (\0, \n, \r, \Z), which keeps the generated DDL file text.
func mysqlLiteral(_ typetest.Column, v any) (string, bool) {
	switch v := v.(type) {
	case []byte:
		if v != nil {
			return "X'" + hex.EncodeToString(v) + "'", true
		}
	case string:
		return "'" + mysqlLiteralEscaper.Replace(v) + "'", true
	}
	return "", false
}

// mysqlLiteralEscaper escapes a string for mysqlLiteral.
var mysqlLiteralEscaper = strings.NewReplacer(`\`, `\\`, "'", "''", "\x00", `\0`, "\n", `\n`, "\r", `\r`,
	"\x1a", `\Z`)

// TestMySQLLiteral checks the SQL literal mysqlLiteral renders for a string
// in the generated DDL file: backslashes escaped and single quotes doubled.
// It needs no database.
func TestMySQLLiteral(t *testing.T) {
	// MySQL reads a backslash in a string literal as an escape.
	got, ok := mysqlLiteral(typetest.Column{Case: &typetest.Case{Decl: "TEXT"}}, `a\nb'c`)
	require.True(t, ok)
	require.Equal(t, `'a\\nb''c'`, got)

	// Control characters are escaped, other than tab.
	got, ok = mysqlLiteral(typetest.Column{Case: &typetest.Case{Decl: "TEXT"}}, "a\nb\rc\x00d\te\x1a")
	require.True(t, ok)
	require.Equal(t, "'a\\nb\\rc\\0d\te\\Z'", got)
}

// mysqlSettings are the server settings the expectations in mysqlTypeCases
// assume: those of the sakiladb/mysql and sakiladb/mariadb images.
type mysqlSettings struct {
	explicitDefaultsForTimestamp string
	sqlMode                      string
}

// wantMySQLSettings returns the settings expected on a server at serverVer,
// which is MariaDB if mariaDB is true, and otherwise MySQL.
func wantMySQLSettings(serverVer string, mariaDB bool) mysqlSettings {
	if mariaDB {
		// The sakiladb/mariadb images: MariaDB's default sql_mode, which
		// is strict but allows zero dates.
		return mysqlSettings{
			explicitDefaultsForTimestamp: "1",
			sqlMode: "STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER," +
				"NO_ENGINE_SUBSTITUTION",
		}
	}

	if semver.Compare(serverVer, "v5.7.0") < 0 {
		// The 5.6 image: sql_mode isn't strict.
		return mysqlSettings{
			explicitDefaultsForTimestamp: "0",
			sqlMode:                      "NO_ENGINE_SUBSTITUTION",
		}
	}

	if semver.Compare(serverVer, "v8.0.0") < 0 {
		// The 5.7 image: explicit_defaults_for_timestamp is off, and
		// sql_mode still has NO_AUTO_CREATE_USER (removed in 8.0).
		return mysqlSettings{
			explicitDefaultsForTimestamp: "0",
			sqlMode: "ONLY_FULL_GROUP_BY,STRICT_TRANS_TABLES,NO_ZERO_IN_DATE,NO_ZERO_DATE," +
				"ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION",
		}
	}

	return mysqlSettings{
		explicitDefaultsForTimestamp: "1",
		sqlMode: "ONLY_FULL_GROUP_BY,STRICT_TRANS_TABLES,NO_ZERO_IN_DATE,NO_ZERO_DATE," +
			"ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION",
	}
}

// mysqlUTCZone reports whether a session time zone of timeZone is UTC:
// +00:00 or UTC, or SYSTEM where the server's system time zone, systemTimeZone,
// is UTC, as on the sakiladb images. Another zone that happens to be at UTC+0
// is rejected, since it may not be on every date.
func mysqlUTCZone(timeZone, systemTimeZone string) bool {
	switch timeZone {
	case "+00:00", "UTC":
		return true
	case "SYSTEM":
		return systemTimeZone == "UTC"
	default:
		return false
	}
}

// checkMySQLSettings verifies that the server's settings are those the
// expectations assume. explicit_defaults_for_timestamp decides the implicit
// defaults of TIMESTAMP columns, sql_mode decides how zero and edge inputs
// are stored, and the session time zone how a TIMESTAMP default literal is
// read.
func checkMySQLSettings(ctx context.Context, db sqlz.DB, serverVer string) error {
	var got mysqlSettings
	var version, timeZone, systemTimeZone string
	err := db.QueryRowContext(ctx,
		"SELECT @@GLOBAL.version, @@explicit_defaults_for_timestamp, @@sql_mode, @@session.time_zone, "+
			"@@system_time_zone").
		Scan(&version, &got.explicitDefaultsForTimestamp, &got.sqlMode, &timeZone, &systemTimeZone)
	if err != nil {
		return errz.Err(err)
	}

	// MySQL reads a TIMESTAMP literal, a Defaulted column's default among
	// them, in the session's time zone, and the literals are UTC. Check the
	// zone itself, not today's offset: a zone like Europe/London is at UTC+0
	// in winter, but reads the July literals at +01:00.
	mariaDB := mysql.IsMariaDB(version)
	server := "MySQL " + serverVer
	if mariaDB {
		server = "MariaDB " + serverVer
	}
	if !mysqlUTCZone(timeZone, systemTimeZone) {
		return errz.Errorf("%s: the session time zone is {%s} (system time zone {%s}), expected UTC",
			server, timeZone, systemTimeZone)
	}

	want := wantMySQLSettings(serverVer, mariaDB)
	if got.explicitDefaultsForTimestamp != want.explicitDefaultsForTimestamp {
		return errz.Errorf("%s: explicit_defaults_for_timestamp is {%s}, expected {%s}",
			server, got.explicitDefaultsForTimestamp, want.explicitDefaultsForTimestamp)
	}
	if got.sqlMode != want.sqlMode {
		return errz.Errorf("%s: sql_mode is {%s}, expected {%s}", server, got.sqlMode, want.sqlMode)
	}
	return nil
}

// TestCheckMySQLSettings_TimeZone checks that checkMySQLSettings rejects a
// session whose time zone isn't UTC: MySQL reads a TIMESTAMP default literal
// in the session's time zone when it creates the table.
func TestCheckMySQLSettings_TimeZone(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			if !th.SourceConfigured(handle) {
				t.Skipf("source %s not configured", handle)
			}
			src := th.Source(handle)
			serverVer, err := th.Open(src).DBSemver(th.Context)
			require.NoError(t, err)

			conn, err := th.OpenDB(src).Conn(th.Context)
			require.NoError(t, err)
			t.Cleanup(func() {
				// Discard the connection, so its session time zone doesn't leak
				// into the pool.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				_ = conn.Close()
			})

			// Europe/London is at UTC+0 in winter, but reads the July 2017 literals
			// at +01:00: the check is of the zone, not of today's offset.
			for _, tz := range []string{"+05:45", "Europe/London"} {
				_, err = conn.ExecContext(th.Context, "SET time_zone = '"+tz+"'")
				require.NoError(t, err)
				err = checkMySQLSettings(th.Context, conn, serverVer)
				require.Error(t, err, tz)
				require.Contains(t, err.Error(), "time zone", tz)
			}

			_, err = conn.ExecContext(th.Context, "SET time_zone = 'SYSTEM'")
			require.NoError(t, err)
			require.NoError(t, checkMySQLSettings(th.Context, conn, serverVer), "the images' system time zone is UTC")

			_, err = conn.ExecContext(th.Context, "SET time_zone = '+00:00'")
			require.NoError(t, err)
			require.NoError(t, checkMySQLSettings(th.Context, conn, serverVer))
		})
	}
}
