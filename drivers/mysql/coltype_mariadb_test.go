package mysql_test

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/uuidz"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/typetest"
)

// This file holds the MariaDB column-type configuration. MariaDB runs the
// MySQL cases (mysqlTypeCases and mysqlTimestamp6Case), rewritten by
// mariadbCases for what MariaDB reports differently. Running the MySQL cases
// against MariaDB found no difference in any kind or value read back: every
// rewrite is to an inspect field.

// mariadbConfig is the typetest configuration for TestColumnTypes on MariaDB.
var mariadbConfig = func() typetest.Config {
	cfg := mysqlConfig
	cfg.Handle = sakila.Maria
	cfg.Cases = append(mariadbCases(mysqlTypeCases), mariadbUUIDCase, mariadbUUIDv7Case)
	cfg.ImplicitChecks = mariadbImplicitChecks
	return cfg
}()

// mariadbUUIDCase is the MariaDB UUID type (10.7 and later), which MySQL
// lacks. Inspect reads information_schema, which reports it as uuid, so
// inspect gives kind.UUID. A query result's kind comes from the driver's
// ColumnType.DatabaseTypeName, and MariaDB names UUID only in extended column
// metadata, which go-sql-driver/mysql v1.11.0 never requests, so the query
// kind is kind.Text. Follow-up: #1429 and #1483.
var mariadbUUIDCase = typetest.NewCase("uuid", "UUID", uuidz.Nil,
	"77777777-7777-7777-7777-777777777777", "uuid", "uuid", kind.UUID).
	WithMinVer("v10.7.0").
	WithWantDefault("'77777777-7777-7777-7777-777777777777'").
	WithWant(typetest.Want{QueryKind: typetest.Is(kind.Text)})

// mariadbUUIDv7Case is UUID_v7(), added in MariaDB 11.7, as the default of a
// UUID column. Inspect and query kinds are as for mariadbUUIDCase.
var mariadbUUIDv7Case = typetest.NewExprCase("expr_uuid_v7", "UUID", "(UUID_v7())", typetest.NotNullOf[string](),
	"uuid", "uuid", kind.UUID).
	WithMinVer("v11.7.0").
	WithWantDefault("uuid_v7()").
	WithWant(typetest.Want{QueryKind: typetest.Is(kind.Text)})

// mariadbTimestamp6Config is the typetest configuration for
// TestColumnTypes_TIMESTAMP6 on MariaDB.
var mariadbTimestamp6Config = func() typetest.Config {
	cfg := mysqlTimestamp6Config
	cfg.Handle = sakila.Maria
	cfg.Cases = mariadbCases(mysqlTimestamp6Config.Cases)
	cfg.ImplicitChecks = mariadbImplicitChecks
	return cfg
}()

// mariadbCases returns the MySQL cases with their expectations rewritten for
// MariaDB:
//
//   - The MySQL version overrides are dropped. They're numbered for MySQL,
//     and MariaDB's versions start at 10, above every one of them.
//   - An integer or YEAR column type keeps its display width (see
//     mariadbColumnType).
//   - JSON is an alias for LONGTEXT, so that's its base and column type.
//   - A default is reported as SQL: see mariadbDefaults.
//   - A generation expression has no enclosing parentheses and no character
//     set introducer: see mariadbGeneratedExprs.
//
// Then any MariaDB version overrides are added (mariadbVersionOverrides).
func mariadbCases(cases []typetest.Case) []typetest.Case {
	out := make([]typetest.Case, len(cases))
	for i, c := range cases {
		c.VersionOverrides = nil
		c.Want.ColumnType = typetest.Is(mariadbColumnType(c.Decl, c.Want.ColumnType.Val))
		if c.Decl == "JSON" {
			c.Want.BaseType = typetest.Is("longtext")
			c.Want.ColumnType = typetest.Is("longtext")
		}
		if def, ok := mariadbDefaults[c.Name]; ok {
			c = c.WithWantDefault(def)
		}
		if expr, ok := mariadbGeneratedExprs[c.Name]; ok {
			c = c.WithWant(typetest.Want{GeneratedExpr: typetest.Is(expr)})
		}
		c = c.WithVersionOverrides(mariadbVersionOverrides[c.Name]...)
		out[i] = c
	}
	return out
}

// mariadbIntWidths holds the display width MariaDB reports for each integer
// type and YEAR, when the declaration gives none: int(11), year(4).
// mariadbUnsignedIntWidths holds it for an UNSIGNED integer type. MySQL
// stopped reporting display widths in 8.0.19; MariaDB still does.
var (
	mariadbIntWidths = map[string]int{
		"tinyint": 4, "smallint": 6, "mediumint": 9, "int": 11, "bigint": 20, "year": 4,
	}
	mariadbUnsignedIntWidths = map[string]int{
		"tinyint": 3, "smallint": 5, "mediumint": 8, "int": 10, "bigint": 20,
	}
)

// declWidthRe matches a declared display width, such as the 24 in INT(24).
var declWidthRe = regexp.MustCompile(`^[A-Z]+\((\d+)\)`)

// mariadbColumnType returns the column_type MariaDB reports for a column
// declared decl, for which MySQL reports colType. An integer or YEAR column
// type gets its display width: the declared one, as in INT(24), or else the
// type's default, so INT is int(11) and INT UNSIGNED is int(10) unsigned.
// Any other column type, or one that already has a width, such as
// tinyint(1), is returned as is.
func mariadbColumnType(decl, colType string) string {
	base, unsigned := strings.CutSuffix(colType, " unsigned")
	width, ok := mariadbIntWidths[base]
	if !ok {
		return colType
	}
	if unsigned {
		width = mariadbUnsignedIntWidths[base]
	}
	if m := declWidthRe.FindStringSubmatch(strings.ToUpper(decl)); m != nil {
		width, _ = strconv.Atoi(m[1])
	}
	colType = base + "(" + strconv.Itoa(width) + ")"
	if unsigned {
		colType += " unsigned"
	}
	return colType
}

// TestMariaDBColumnType checks the display widths mariadbColumnType adds. It
// needs no database.
func TestMariaDBColumnType(t *testing.T) {
	testCases := []struct{ decl, colType, want string }{
		{"INT", "int", "int(11)"},
		{"INT(24)", "int", "int(24)"},
		{"INT UNSIGNED", "int unsigned", "int(10) unsigned"},
		{"BIGINT UNSIGNED AUTO_INCREMENT UNIQUE", "bigint unsigned", "bigint(20) unsigned"},
		{"TINYINT", "tinyint", "tinyint(4)"},
		{"TINYINT(1)", "tinyint(1)", "tinyint(1)"},
		{"YEAR", "year", "year(4)"},
		{"VARCHAR(16)", "varchar(16)", "varchar(16)"},
		{"DECIMAL", "decimal(10,0)", "decimal(10,0)"},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, mariadbColumnType(tc.decl, tc.colType), tc.decl)
	}
}

// mariadbDefaults holds, by case name, the default_value MariaDB reports for
// a case's Defaulted column, where it differs from MySQL's. Since 10.2.7,
// MariaDB reports a default as the SQL expression it is: a string or temporal
// literal quoted, bytes as a hex literal, and a function in MariaDB's own
// spelling, such as current_timestamp() and lcase(). A numeric or bit
// literal reads the same as on MySQL.
var mariadbDefaults = map[string]string{
	"char_255":     "'seven'",
	"varchar_16":   "'0123456789abcdef'",
	"varchar_255":  "'seven'",
	"coll_bin":     "'seven'",
	"tinytext":     "'seven'",
	"text":         "'seven'",
	"mediumtext":   "'seven'",
	"longtext":     "'seven'",
	"json":         `'{"val": 7}'`,
	"enum":         "'bravo'",
	"set":          "'alfa,bravo'",
	"date":         "'2017-07-07'",
	"datetime":     "'2017-07-07 07:07:07'",
	"datetime_6":   "'2017-07-07 07:07:07.123456'",
	"timestamp":    "'2017-07-07 07:07:07'",
	"timestamp_6":  "'2017-07-07 07:07:07.123456'",
	"time":         "'07:07:07'",
	"time_3":       "'12:34:56.789'",
	"binary_64":    "x'736576656e" + strings.Repeat("00", 59) + "'",
	"varbinary_64": "x'736576656e'",
	"tinyblob":     "X'736576656e'",
	"blob":         "X'736576656e'",
	"mediumblob":   "X'736576656e'",
	"longblob":     "X'736576656e'",
	"geometry":     "st_geometryfromtext('POINT(2 2)')",
	"point":        "st_geometryfromtext('POINT(2 2)')",

	"expr_current_timestamp":          "current_timestamp()",
	"expr_current_timestamp_6":        "current_timestamp(6)",
	"expr_current_timestamp_datetime": "current_timestamp()",
	"expr_now_datetime":               "current_timestamp()",
	"expr_on_update":                  "current_timestamp()",
	"expr_lower":                      "lcase('SEVEN')",
}

// mariadbGeneratedExprs holds, by case name, the generated_expr MariaDB
// reports for a case's Generated column, where it differs from MySQL's.
var mariadbGeneratedExprs = map[string]string{
	"gen_int_v": "`row_id` * 2",
	"gen_int_s": "`row_id` * 2",
	"gen_text":  "concat('g',`row_id`)",
	"gen_coll":  "concat('g',`row_id`)",
}

// mariadbVersionOverrides holds, by case name, the version overrides for
// older MariaDB servers.
//
// MariaDB 10.11 reports a BINARY or VARBINARY default as a quoted string,
// with a BINARY column's NUL padding escaped, where 11.8 and 12 report it in
// hex. The exact version of the change is unknown: the images are 10.11, 11.8
// and 12.
var mariadbVersionOverrides = map[string][]typetest.Override{
	"binary_64": {{
		Before: "v11.0.0",
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{
			Default: typetest.Is("'seven" + strings.Repeat(`\0`, 59) + "'"),
		}},
	}},
	"varbinary_64": {{
		Before:     "v11.0.0",
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is("'seven'")}},
	}},
}

// mariadbImplicitChecks returns the CHECK constraint MariaDB adds to a JSON
// column, which it stores as LONGTEXT: json_valid on the column.
func mariadbImplicitChecks(col typetest.Column) []string {
	if col.Case.Decl == "JSON" {
		return []string{"json_valid(`" + col.Name + "`)"}
	}
	return nil
}

// TestMariaDBCases checks that every case name in the MariaDB rewrite tables
// is a case, so that a misspelled name can't silently leave a case
// unrewritten. It needs no database.
func TestMariaDBCases(t *testing.T) {
	names := map[string]bool{}
	for _, c := range slices.Concat(mysqlTypeCases, []typetest.Case{mysqlTimestamp6Case}) {
		names[c.Name] = true
	}
	for _, m := range []map[string]string{mariadbDefaults, mariadbGeneratedExprs} {
		for name := range m {
			require.True(t, names[name], "no case named %q", name)
		}
	}
	for name := range mariadbVersionOverrides {
		require.True(t, names[name], "no case named %q", name)
	}
}
