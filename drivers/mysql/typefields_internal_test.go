package mysql

import (
	"context"
	"database/sql"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func nullInt(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

// TestTypeParams checks the type_params typeParams reads from catalog rows
// seen on MySQL 5.6 to 9 and MariaDB 10.11 to 12. It needs no database.
func TestTypeParams(t *testing.T) {
	testCases := []struct {
		name string
		m    colTypeMeta
		want *sqlz.TypeParams
	}{
		{name: "int_8", m: colTypeMeta{dataType: "int", columnType: "int", numericPrecision: nullInt(10)}},
		{
			name: "int_57", m: colTypeMeta{dataType: "int", columnType: "int(11)", numericPrecision: nullInt(10)},
			want: &sqlz.TypeParams{DisplayWidth: new(int64(11))},
		},
		{
			name: "tinyint_1", m: colTypeMeta{dataType: "tinyint", columnType: "tinyint(1)"},
			want: &sqlz.TypeParams{DisplayWidth: new(int64(1))},
		},
		{
			name: "tinyint_unsigned", m: colTypeMeta{dataType: "tinyint", columnType: "tinyint unsigned"},
			want: &sqlz.TypeParams{Unsigned: true},
		},
		{
			name: "int_zerofill", m: colTypeMeta{dataType: "int", columnType: "int(5) unsigned zerofill"},
			want: &sqlz.TypeParams{DisplayWidth: new(int64(5)), Unsigned: true, Zerofill: true},
		},
		{
			name: "year_4", m: colTypeMeta{dataType: "year", columnType: "year(4)"},
			want: &sqlz.TypeParams{DisplayWidth: new(int64(4))},
		},
		{
			name: "decimal", m: colTypeMeta{
				dataType: "decimal", columnType: "decimal(10,0)",
				numericPrecision: nullInt(10), numericScale: nullInt(0),
			},
			want: &sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(0))},
		},
		{
			name: "decimal_unsigned", m: colTypeMeta{
				dataType: "decimal", columnType: "decimal(5,2) unsigned",
				numericPrecision: nullInt(5), numericScale: nullInt(2),
			},
			want: &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2)), Unsigned: true},
		},
		{
			name: "float", m: colTypeMeta{dataType: "float", columnType: "float", numericPrecision: nullInt(12)},
		},
		{
			name: "float_unsigned", m: colTypeMeta{dataType: "float", columnType: "float unsigned"},
			want: &sqlz.TypeParams{Unsigned: true},
		},
		{
			name: "float_7_4", m: colTypeMeta{
				dataType: "float", columnType: "float(7,4)",
				numericPrecision: nullInt(7), numericScale: nullInt(4),
			},
			want: &sqlz.TypeParams{Precision: new(int64(7)), Scale: new(int64(4))},
		},
		{
			name: "bit", m: colTypeMeta{dataType: "bit", columnType: "bit(1)", numericPrecision: nullInt(1)},
			want: &sqlz.TypeParams{Length: new(int64(1))},
		},
		{
			name: "varchar", m: colTypeMeta{dataType: "varchar", columnType: "varchar(16)", charMaxLength: nullInt(16)},
			want: &sqlz.TypeParams{Length: new(int64(16))},
		},
		{
			name: "binary", m: colTypeMeta{dataType: "binary", columnType: "binary(64)", charMaxLength: nullInt(64)},
			want: &sqlz.TypeParams{Length: new(int64(64))},
		},
		{name: "text", m: colTypeMeta{dataType: "text", columnType: "text", charMaxLength: nullInt(65535)}},
		{
			name: "datetime", m: colTypeMeta{dataType: "datetime", columnType: "datetime", datetimePrecision: nullInt(0)},
		},
		{
			name: "datetime_6", m: colTypeMeta{
				dataType: "datetime", columnType: "datetime(6)", datetimePrecision: nullInt(6),
			},
			want: &sqlz.TypeParams{DatetimePrecision: new(int64(6))},
		},
		{
			name: "time_0_catalog_missing", m: colTypeMeta{dataType: "time", columnType: "time(3)"},
			want: &sqlz.TypeParams{DatetimePrecision: new(int64(3))},
		},
		// Outside the vocabulary.
		{name: "enum", m: colTypeMeta{dataType: "enum", columnType: "enum('a','b')", charMaxLength: nullInt(1)}},
		{name: "set", m: colTypeMeta{dataType: "set", columnType: "set('a(1)','b')", charMaxLength: nullInt(8)}},
		{name: "mariadb_vector", m: colTypeMeta{dataType: "vector", columnType: "vector(3)"}},
		{name: "mariadb_old_temporal", m: colTypeMeta{dataType: "datetime", columnType: "datetime /* mariadb-5.3 */"}},
		{name: "mismatched_name", m: colTypeMeta{dataType: "int", columnType: "integer(11)"}},
		{name: "too_many_args", m: colTypeMeta{dataType: "int", columnType: "int(5,2)"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, typeParams(&tc.m))
		})
	}
}

// TestKindFromTypeFields checks the kind of a TINYINT(1) under each
// OptTinyint1As setting: only a signed TINYINT(1), without ZEROFILL, is kind
// bool, and only when tinyInt1Bool is true. It needs no database.
func TestKindFromTypeFields(t *testing.T) {
	ctx := context.Background()
	testCases := []struct {
		colType  string
		wantBool kind.Kind
	}{
		{"tinyint(1)", kind.Bool},
		{"tinyint(1) unsigned", kind.Int},
		{"tinyint(1) unsigned zerofill", kind.Int},
		{"tinyint unsigned", kind.Int},
		{"tinyint", kind.Int},
		{"tinyint(4)", kind.Int},
		{"tinyint(2)", kind.Int},
		{"smallint(1)", kind.Int},
	}
	for _, tc := range testCases {
		t.Run(tc.colType, func(t *testing.T) {
			m := colTypeMeta{dataType: "tinyint", columnType: tc.colType}
			if tc.colType == "smallint(1)" {
				m.dataType = "smallint"
			}
			p := typeParams(&m)
			require.Equal(t, tc.wantBool, kindFromTypeFields(ctx, "c", m.dataType, p, true))
			require.Equal(t, kind.Int, kindFromTypeFields(ctx, "c", m.dataType, p, false))
		})
	}
}

// TestColumnDefault checks default_value against the catalog values and
// SHOW CREATE TABLE output seen on MySQL 5.6 to 9 and MariaDB 10.11 to 12. It
// needs no database.
func TestColumnDefault(t *testing.T) {
	my := serverVersion{semver: "v9.7.1"}
	my57 := serverVersion{semver: "v5.7.44"}
	maria := serverVersion{semver: "v12.3.4", mariaDB: true}
	const gen = "DEFAULT_GENERATED"
	testCases := []struct {
		name     string
		dataType string
		def      sql.NullString
		extra    string
		srv      serverVersion
		want     string
	}{
		{name: "mysql_no_default", dataType: "varchar", srv: my},
		{name: "mysql_string_NULL", dataType: "varchar", def: nullStr("NULL"), srv: my, want: "'NULL'"},
		{name: "mysql_empty", dataType: "varchar", def: nullStr(""), srv: my, want: "''"},
		{name: "mysql_quote", dataType: "varchar", def: nullStr("it's"), srv: my, want: "'it''s'"},
		{name: "mysql_backslash", dataType: "char", def: nullStr(`a\b`), srv: my, want: `'a\\b'`},
		{
			name: "mysql_control", dataType: "varchar", def: nullStr("a\nb\rc\x00d\te\x1af\"g"), srv: my,
			want: "'a\\nb\\rc\\0d\te\x1af\"g'",
		},
		{name: "mysql_numeric_string", dataType: "varchar", def: nullStr("5"), srv: my, want: "'5'"},
		{name: "mysql_enum", dataType: "enum", def: nullStr("b'c"), srv: my, want: "'b''c'"},
		{name: "mysql_int", dataType: "int", def: nullStr("5"), srv: my, want: "5"},
		{name: "mysql_negative", dataType: "bigint", def: nullStr("-1"), srv: my, want: "-1"},
		{name: "mysql_decimal", dataType: "decimal", def: nullStr("4.99"), srv: my, want: "4.99"},
		{name: "mysql_double", dataType: "double", def: nullStr("7.7"), srv: my, want: "7.7"},
		{name: "mysql_year", dataType: "year", def: nullStr("2007"), srv: my, want: "2007"},
		{name: "mysql_bit", dataType: "bit", def: nullStr("b'111'"), srv: my, want: "b'111'"},
		{name: "mysql_date", dataType: "date", def: nullStr("2017-07-07"), srv: my, want: "'2017-07-07'"},
		{
			name: "mysql_timestamp", dataType: "timestamp", def: nullStr("2017-07-07 07:07:07"), srv: my,
			want: "'2017-07-07 07:07:07'",
		},
		{name: "mysql_time", dataType: "time", def: nullStr("07:07:07"), srv: my, want: "'07:07:07'"},
		{
			name: "mysql_current_timestamp", dataType: "timestamp", def: nullStr("CURRENT_TIMESTAMP"),
			extra: gen, srv: my, want: "CURRENT_TIMESTAMP",
		},
		{
			name: "mysql_current_timestamp_3", dataType: "datetime", def: nullStr("CURRENT_TIMESTAMP(3)"),
			extra: gen + " on update CURRENT_TIMESTAMP(3)", srv: my, want: "CURRENT_TIMESTAMP(3)",
		},
		{
			name: "mysql57_current_timestamp", dataType: "timestamp", def: nullStr("CURRENT_TIMESTAMP"),
			srv: my57, want: "CURRENT_TIMESTAMP",
		},
		{
			name: "mysql57_current_timestamp_6", dataType: "timestamp", def: nullStr("CURRENT_TIMESTAMP(6)"),
			srv: my57, want: "CURRENT_TIMESTAMP(6)",
		},
		{
			name: "mysql57_zero_date", dataType: "timestamp", def: nullStr("0000-00-00 00:00:00"), srv: my57,
			want: "'0000-00-00 00:00:00'",
		},
		{
			name: "mysql_string_current_timestamp", dataType: "varchar", def: nullStr("CURRENT_TIMESTAMP"),
			srv: my, want: "'CURRENT_TIMESTAMP'",
		},
		{name: "mysql_expr_now", dataType: "datetime", def: nullStr("now()"), extra: gen, srv: my, want: "(now())"},
		{name: "mysql_expr_uuid", dataType: "char", def: nullStr("uuid()"), extra: gen, srv: my, want: "(uuid())"},
		{
			name: "mysql_expr_parens", dataType: "int", def: nullStr("(1 + 6)"), extra: gen, srv: my,
			want: "((1 + 6))",
		},
		{
			name: "mysql_expr_escaped", dataType: "varchar", def: nullStr(`lower(_latin1\'SEVEN\')`), extra: gen,
			srv: my, want: "(lower(_latin1'SEVEN'))",
		},
		{
			name: "mysql_expr_backslash", dataType: "varchar",
			def:   nullStr(`concat(_utf8mb4\'a\\\\b\',_utf8mb4\'x\\\'y\')`),
			extra: gen, srv: my, want: `(concat(_utf8mb4'a\\b',_utf8mb4'x\'y'))`,
		},
		{
			name: "mysql_expr_text", dataType: "text", def: nullStr(`_utf8mb4\'seven\'`), extra: gen, srv: my,
			want: "(_utf8mb4'seven')",
		},
		{name: "mysql_expr_blob", dataType: "blob", def: nullStr("0x00"), extra: gen, srv: my, want: "(0x00)"},
		{name: "mysql_binary_hex", dataType: "binary", def: nullStr("0x6162"), srv: my, want: "0x6162"},
		{name: "mysql_varbinary_hex", dataType: "varbinary", def: nullStr("0x61"), srv: my, want: "0x61"},
		{name: "mysql_binary_leading_nul", dataType: "binary", def: nullStr("0x"), srv: my, want: "''"},
		{name: "mysql_varbinary_empty", dataType: "varbinary", def: nullStr(""), srv: my, want: "''"},
		{name: "mysql57_binary_raw", dataType: "binary", def: nullStr("ab\x00"), srv: my57, want: `'ab\0'`},
		{name: "mysql57_varbinary_0x", dataType: "varbinary", def: nullStr("0x61"), srv: my57, want: "'0x61'"},
		// A future MySQL 10 is still MySQL: its version string doesn't name MariaDB.
		{
			name: "mysql_10_string_NULL", dataType: "varchar", def: nullStr("NULL"),
			srv: serverVersion{semver: "v10.0.0"}, want: "'NULL'",
		},
		{name: "mariadb_no_default_not_null", dataType: "varchar", srv: maria},
		{name: "mariadb_no_default_nullable", dataType: "varchar", def: nullStr("NULL"), srv: maria},
		{
			name: "mariadb_10_no_default_nullable", dataType: "int", def: nullStr("NULL"),
			srv: serverVersion{semver: "v10.11.20", mariaDB: true},
		},
		{name: "mariadb_string_NULL", dataType: "varchar", def: nullStr("'NULL'"), srv: maria, want: "'NULL'"},
		{name: "mariadb_literal", dataType: "int", def: nullStr("7"), srv: maria, want: "7"},
		{
			name: "mariadb_backslash", dataType: "varchar", def: nullStr(`'a\\b'`), srv: maria,
			want: `'a\\b'`,
		},
		{
			name: "mariadb_expr", dataType: "timestamp", def: nullStr("current_timestamp()"), srv: maria,
			want: "current_timestamp()",
		},
		// Before 10.2.7, MariaDB reports a string default unquoted, as MySQL
		// does, so NULL is the string default 'NULL'.
		{
			name: "mariadb_10_2_6_string_NULL", dataType: "varchar", def: nullStr("NULL"),
			srv: serverVersion{semver: "v10.2.6", mariaDB: true}, want: "'NULL'",
		},
		{
			name: "mariadb_10_2_6_int", dataType: "int", def: nullStr("7"),
			srv: serverVersion{semver: "v10.2.6", mariaDB: true}, want: "7",
		},
		{
			name: "mariadb_10_2_7_no_default_nullable", dataType: "varchar", def: nullStr("NULL"),
			srv: serverVersion{semver: "v10.2.7", mariaDB: true},
		},
		// With the version unknown, the catalog's value is reported as is.
		{name: "unknown_version", dataType: "varchar", def: nullStr("NULL"), srv: serverVersion{}, want: "NULL"},
		{
			name: "unknown_version_mariadb_string", dataType: "varchar", def: nullStr("'a'"),
			srv: serverVersion{}, want: "'a'",
		},
		{name: "unknown_version_hex", dataType: "varbinary", def: nullStr("0x61"), srv: serverVersion{}, want: "0x61"},
		{
			name: "unknown_version_expr", dataType: "varchar", def: nullStr(`_utf8mb4\'a\'`), extra: gen,
			srv: serverVersion{}, want: `_utf8mb4\'a\'`,
		},
		// MySQL 8.4 and 9 present an expression default's bytes as Latin-1
		// characters: the expression's é (C3 A9) is stored as Ã© (C3 83 C2 A9).
		{
			name: "mysql_expr_cafe", dataType: "varchar", extra: gen, srv: my,
			def: nullStr("_utf8mb4\\'caf\u00c3\u00a9\\'"), want: "(_utf8mb4'café')",
		},
		{
			name: "mysql_expr_concat", dataType: "varchar", extra: gen, srv: my,
			def:  nullStr(latin1Text("concat(_utf8mb4\\'café\\',_utf8mb4\\'日本\\')")),
			want: "(concat(_utf8mb4'café',_utf8mb4'日本'))",
		},
		{
			name: "mysql_expr_lemon", dataType: "varchar", extra: gen, srv: my,
			def: nullStr(latin1Text("_utf8mb4\\'a🍋b\\'")), want: "(_utf8mb4'a🍋b')",
		},
		{
			name: "mysql_expr_question_mark", dataType: "varchar", extra: gen, srv: my,
			def: nullStr("_utf8mb4\\'a?b\\'"), want: "(_utf8mb4'a?b')",
		},
		// _latin1'café' from a utf8mb4 connection: the literal's bytes are
		// C3 A9, which are Ã© in Latin-1.
		{
			name: "mysql_expr_latin1_intro", dataType: "varchar", extra: gen, srv: my,
			def: nullStr(latin1Text("_latin1\\'café\\'")), want: "(_latin1'café')",
		},
		// ('café') from a latin1 connection: the literal's byte E9 isn't
		// UTF-8, so it's written as hex.
		{
			name: "mysql_expr_latin1_conn", dataType: "varchar", extra: gen, srv: my,
			def: nullStr("_latin1\\'caf\u00e9\\'"), want: "(_latin1 X'636166E9')",
		},
		// A catalog that didn't re-encode the expression: 日 can't be a byte.
		{
			name: "mysql_expr_not_reencoded", dataType: "varchar", extra: gen, srv: my,
			def: nullStr("_utf8mb4\\'日本\\'"), want: "(_utf8mb4'日本')",
		},
		// Reversed, é would be the byte E9, which isn't UTF-8 in a _utf8mb4
		// literal, so the catalog's text is kept.
		{
			name: "mysql_expr_not_reencoded_latin", dataType: "varchar", extra: gen, srv: my,
			def: nullStr("_utf8mb4\\'café\\'"), want: "(_utf8mb4'café')",
		},
		{name: "mysql_literal_cafe", dataType: "varchar", def: nullStr("café"), srv: my, want: "'café'"},
		{name: "mysql_literal_nihon", dataType: "varchar", def: nullStr("日本"), srv: my, want: "'日本'"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			m := &colTypeMeta{dataType: tc.dataType, colDefault: tc.def, extra: tc.extra}
			require.Equal(t, tc.want, columnDefault(m, tc.srv))
		})
	}
}

// TestUnescapeCatalogExpr checks that unescapeCatalogExpr undoes the
// catalog's escaping once, left to right. It needs no database.
func TestUnescapeCatalogExpr(t *testing.T) {
	testCases := []struct{ in, want string }{
		{"", ""},
		{"uuid()", "uuid()"},
		{`\'`, `'`},
		{`\\`, `\`},
		{`\\\\`, `\\`},
		{`\\\'`, `\'`},
		{`a\tb`, `a\tb`},
		{"(`x\\ny` + 1)", "(`x\ny` + 1)"},
		{`\0\r\Z`, "\x00\r\x1a"},
		{`\\n`, `\n`},
		{`trailing\`, `trailing\`},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, unescapeCatalogExpr(tc.in), tc.in)
	}
}

// TestTinyInt1Bool checks how OptTinyint1As and the location's
// tinyInt1IsBool parameter decide whether a signed TINYINT(1) is read as
// bool. It needs no database.
func TestTinyInt1Bool(t *testing.T) {
	const loc = "mysql://sakila:p_ssW0rd@localhost:3306/sakila"
	testCases := []struct {
		name    string
		loc     string
		o       options.Options
		want    bool
		wantErr bool
	}{
		{name: "default", loc: loc, want: true},
		{name: "opt_bool", loc: loc, o: options.Options{optTinyint1AsKey: "bool"}, want: true},
		{name: "opt_int", loc: loc, o: options.Options{optTinyint1AsKey: "int"}, want: false},
		{name: "opt_null", loc: loc, o: options.Options{optTinyint1AsKey: nil}, want: true},
		{name: "opt_invalid", loc: loc, o: options.Options{optTinyint1AsKey: "boolean"}, wantErr: true},
		{name: "loc_false", loc: loc + "?tinyInt1IsBool=false", want: false},
		{name: "loc_true", loc: loc + "?tinyInt1IsBool=true", want: true},
		{name: "loc_1", loc: loc + "?tinyInt1IsBool=1", want: true},
		{name: "loc_invalid", loc: loc + "?tinyInt1IsBool=maybe", wantErr: true},
		{
			name: "opt_overrides_loc_false", loc: loc + "?tinyInt1IsBool=false",
			o: options.Options{optTinyint1AsKey: "bool"}, want: true,
		},
		{
			name: "opt_overrides_loc_true", loc: loc + "?tinyInt1IsBool=true",
			o: options.Options{optTinyint1AsKey: "int"}, want: false,
		},
		// go-sql-driver applies repeated parameters in turn: the last wins.
		{name: "loc_repeated", loc: loc + "?tinyInt1IsBool=false&tinyInt1IsBool=true", want: true},
		{
			name: "opt_null_loc_false", loc: loc + "?tinyInt1IsBool=false",
			o: options.Options{optTinyint1AsKey: nil}, want: false,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{Handle: "@my", Location: location.ParseLiteral(drivertype.MySQL, tc.loc)}
			got, err := tinyInt1Bool(src, tc.o)
			if tc.wantErr {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "p_ssW0rd")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// latin1Text returns s with each of its bytes written as the Latin-1
// character with that code, as MySQL 8.4 and 9 present an expression
// default's bytes in information_schema (see catalogExpr).
func latin1Text(s string) string {
	r := make([]rune, len(s))
	for i := 0; i < len(s); i++ {
		r[i] = rune(s[i])
	}
	return string(r)
}

// TestExprFromBytes checks how exprFromBytes writes an expression default's
// bytes as text. It needs no database.
func TestExprFromBytes(t *testing.T) {
	testCases := []struct {
		name, in, want string
		wantOK         bool
	}{
		{name: "ascii", in: "uuid()", want: "uuid()", wantOK: true},
		{name: "utf8", in: "_utf8mb4'a🍋b'", want: "_utf8mb4'a🍋b'", wantOK: true},
		{name: "latin1", in: "_latin1'caf\xe9'", want: "_latin1 X'636166E9'", wantOK: true},
		{
			name: "latin1_escapes", in: `concat(_latin1'\'\\` + "\xe9', _utf8mb4'é')",
			want: "concat(_latin1 X'275CE9', _utf8mb4'é')", wantOK: true,
		},
		{name: "binary", in: "_binary'\xff'", want: "_binary X'FF'", wantOK: true},
		{name: "utf8_invalid", in: "_utf8mb4'caf\xe9'"},
		{name: "no_introducer", in: "'caf\xe9'"},
		{name: "outside_literal", in: "caf\xe9"},
		{name: "identifier", in: "`caf\xe9`"},
		{name: "unterminated", in: "_latin1'caf\xe9"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := exprFromBytes(tc.in)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestNeedsShowCreateDefault checks which columns' defaults the loaders read
// from SHOW CREATE TABLE. It needs no database.
func TestNeedsShowCreateDefault(t *testing.T) {
	my := serverVersion{semver: "v8.4.13"}
	my57 := serverVersion{semver: "v5.7.44"}
	maria := serverVersion{semver: "v12.3.4", mariaDB: true}
	const gen = "DEFAULT_GENERATED"
	testCases := []struct {
		name, dataType, extra string
		def                   sql.NullString
		srv                   serverVersion
		want                  bool
	}{
		{name: "varbinary", dataType: "varbinary", def: nullStr("0x61"), srv: my, want: true},
		{name: "binary", dataType: "binary", def: nullStr("0x"), srv: my, want: true},
		{name: "varbinary_no_default", dataType: "varbinary", srv: my},
		{name: "varbinary_expr", dataType: "varbinary", def: nullStr("uuid()"), extra: gen, srv: my},
		{name: "varchar_question_mark", dataType: "varchar", def: nullStr("a?b"), srv: my, want: true},
		{name: "char_question_mark", dataType: "char", def: nullStr("?"), srv: my, want: true},
		{name: "enum_question_mark", dataType: "enum", def: nullStr("a?"), srv: my, want: true},
		{name: "varchar", dataType: "varchar", def: nullStr("café"), srv: my},
		{name: "varchar_expr", dataType: "varchar", def: nullStr("_utf8mb4\\'a?\\'"), extra: gen, srv: my},
		{name: "int", dataType: "int", def: nullStr("7"), srv: my},
		{name: "mysql57", dataType: "varchar", def: nullStr("a?b"), srv: my57},
		{name: "mysql57_binary", dataType: "varbinary", def: nullStr("a"), srv: my57},
		{name: "mariadb", dataType: "varchar", def: nullStr("'a?b'"), srv: maria},
		{name: "unknown_version", dataType: "varbinary", def: nullStr("0x61")},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			m := &colTypeMeta{dataType: tc.dataType, colDefault: tc.def, extra: tc.extra}
			require.Equal(t, tc.want, needsShowCreateDefault(m, tc.srv))
		})
	}
}

// showCreateDefault returns the bytes of column col's literal default in
// showCreate, as setExactDefaults reads them.
func showCreateDefault(showCreate, col string) (b []byte, isHex, ok bool) {
	return literalDefault(showCreateColumnDefs(showCreate)[col])
}

// TestShowCreateDefault checks the default bytes read from SHOW CREATE TABLE
// output, as MySQL 8.4 and 9 write it. It needs no database.
func TestShowCreateDefault(t *testing.T) {
	const showCreate = "CREATE TABLE `p(\nb` (\n" +
		"  `a` binary(4) NOT NULL DEFAULT 'a\\0b\\0',\n" +
		"  `b` varbinary(5) DEFAULT '\\0a',\n" +
		"  `c` varbinary(5) DEFAULT '',\n" +
		"  `d` binary(3) NOT NULL DEFAULT 0xFF0027,\n" +
		"  `e` varbinary(4) NOT NULL DEFAULT '\\\\\\n\\r\x1a',\n" +
		"  `f` varbinary(8) DEFAULT 'it''s' COMMENT 'DEFAULT ''x''',\n" +
		"  `g` binary(2) DEFAULT NULL,\n" +
		"  `h` varbinary(4) DEFAULT 'x' /*!80023 INVISIBLE */,\n" +
		"  `we``ird` varbinary(4) DEFAULT 'w',\n" +
		"  `a\nb` varbinary(4) DEFAULT 0x610062,\n" +
		"  `a` varbinary(4) DEFAULT 'dup',\n" +
		"  `s` varchar(10) DEFAULT 0x61F09F8D8B62,\n" +
		"  `t` varchar(10) DEFAULT 'a?b',\n" +
		"  `u` enum('x DEFAULT ''y''','a?') CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT 'a?',\n" +
		"  PRIMARY KEY (`a`)\n" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"

	testCases := []struct {
		col           string
		want          []byte
		wantHex, isOK bool
	}{
		{col: "a", want: []byte("a\x00b\x00"), isOK: true},
		{col: "b", want: []byte("\x00a"), isOK: true},
		{col: "c", want: nil, isOK: true},
		{col: "d", want: []byte{0xff, 0x00, 0x27}, wantHex: true, isOK: true},
		{col: "e", want: []byte("\\\n\r\x1a"), isOK: true},
		{col: "f", want: []byte("it's"), isOK: true},
		{col: "g"},
		{col: "h", want: []byte("x"), isOK: true},
		{col: "we`ird", want: []byte("w"), isOK: true},
		{col: "a\nb", want: []byte("a\x00b"), wantHex: true, isOK: true},
		{col: "s", want: []byte("a🍋b"), wantHex: true, isOK: true},
		{col: "t", want: []byte("a?b"), isOK: true},
		{col: "u", want: []byte("a?"), isOK: true},
		{col: "missing"},
		{col: "p(\nb"},
	}
	for _, tc := range testCases {
		t.Run(tc.col, func(t *testing.T) {
			got, isHex, ok := showCreateDefault(showCreate, tc.col)
			require.Equal(t, tc.isOK, ok)
			require.Equal(t, tc.wantHex, isHex)
			require.Equal(t, string(tc.want), string(got))
		})
	}
}

// TestShowCreateDefault_quoting checks that a column is found whose name
// SHOW CREATE TABLE writes in double quotes (the ANSI_QUOTES sql_mode) or
// bare (sql_quote_show_create off). It needs no database.
func TestShowCreateDefault_quoting(t *testing.T) {
	const ansi = "CREATE TABLE \"q1\" (\n  \"a b\" varbinary(3) DEFAULT 'a\\0b',\n" +
		"  \"c\" varbinary(3) DEFAULT x'610062',\n  \"d\"\"\n\" varbinary(3) DEFAULT 'a\\0b'\n)"
	const bare = "CREATE TABLE q1 (\n  `a b` varbinary(3) DEFAULT 'a\\0b',\n  c varbinary(3) DEFAULT 0x610062,\n" +
		"  `d\"\n` varbinary(3) DEFAULT 'a\\0b'\n)"
	for _, showCreate := range []string{ansi, bare} {
		for _, col := range []string{"a b", "c", "d\"\n"} {
			got, _, ok := showCreateDefault(showCreate, col)
			require.True(t, ok, col)
			require.Equal(t, "a\x00b", string(got), col)
		}
	}
}

// TestSetExactDefaults checks the default_value setExactDefaults sets from
// SHOW CREATE TABLE, and how it handles a failure to read it. It needs no
// database.
func TestSetExactDefaults(t *testing.T) {
	const showCreate = "CREATE TABLE `t` (\n" +
		"  `bin` varbinary(4) DEFAULT 0x610062,\n" +
		"  `bin_empty` varbinary(4) DEFAULT '',\n" +
		"  `lemon` varchar(10) DEFAULT 0x61F09F8D8B62,\n" +
		"  `lemon_utf16` varchar(10) CHARACTER SET utf16 DEFAULT 0x0061D83CDF4B0062,\n" +
		"  `qmark` varchar(10) DEFAULT 'a?b',\n" +
		"  `bad` varchar(10) DEFAULT NULL,\n" +
		"  `latin_bin` varbinary(4) DEFAULT '\xe9',\n" +
		"  `latin_str` varchar(10) DEFAULT 'q?\xe9',\n" +
		"  `mismatch` varbinary(4) DEFAULT 0x620062,\n" +
		// From MySQL 8.4.13, for 'a🍋b' in each character set.
		"  `lemon_utf16le` varchar(10) CHARACTER SET utf16le COLLATE utf16le_general_ci DEFAULT 0x61003CD84BDF6200,\n" +
		"  `lemon_utf32` varchar(10) CHARACTER SET utf32 COLLATE utf32_general_ci DEFAULT 0x000000610001F34B00000062,\n" +
		"  `lemon_gb18030` varchar(10) CHARACTER SET gb18030 COLLATE gb18030_chinese_ci DEFAULT 0x619439B73362,\n" +
		// The table was replaced after its catalog rows were read: a
		// VARBINARY column now has the name of a utf16 VARCHAR column.
		"  `replaced` varbinary(4) DEFAULT 0xD83CDF4B,\n" +
		// The same, with bytes that are a valid utf16 'a🍋b'.
		"  `replaced_same_bytes` varbinary(8) DEFAULT 0x0061D83CDF4B0062,\n" +
		// A utf32 column now has the name of a utf16 column.
		"  `replaced_charset` varchar(10) CHARACTER SET utf32 DEFAULT 0x000000610001F34B00000062,\n" +
		// Valid utf16, but not the catalog's value.
		"  `utf16_other` varchar(10) CHARACTER SET utf16 DEFAULT 0xD83CDF4B,\n" +
		"  `utf16_unpaired` varchar(10) CHARACTER SET utf16 DEFAULT 0x0061D83C0062,\n" +
		// The catalog's latin1 column now takes the table's utf8mb4.
		"  `replaced_default_charset` varchar(10) DEFAULT 0x61F09F8D8B62,\n" +
		"  `sjis_hex` varchar(10) CHARACTER SET sjis DEFAULT 0x613F62\n" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci"

	newCols := func() []exactDefault {
		bin := func(name, catalog, reported string) exactDefault {
			return exactDefault{
				col:      &metadata.Column{Name: name, DefaultValue: reported},
				dataType: "varbinary", columnType: "varbinary(4)", catalog: catalog,
			}
		}
		str := func(name, charset, catalog string) exactDefault {
			return exactDefault{
				col:      &metadata.Column{Name: name, DefaultValue: quoteLiteral(catalog)},
				dataType: "varchar", columnType: "varchar(10)", charset: charset, catalog: catalog,
			}
		}
		return []exactDefault{
			bin("bin", "0x61", "0x61"),
			bin("bin_empty", "", "''"),
			str("lemon", "utf8mb4", "a?b"),
			str("lemon_utf16", "utf16", "a?b"),
			str("qmark", "utf8mb4", "a?b"),
			str("bad", "utf8mb4", "x?"),
			// SHOW CREATE TABLE over a latin1 connection: é (C3 A9) arrives as
			// E9, which doesn't agree with the catalog.
			bin("latin_bin", "0xC3A9", "0xC3A9"),
			str("latin_str", "utf8mb4", "q?é"),
			bin("mismatch", "0x61", "0x61"),
			str("lemon_utf16le", "utf16le", "a?b"),
			str("lemon_utf32", "utf32", "a?b"),
			str("lemon_gb18030", "gb18030", "a?b"),
			str("replaced", "utf16", "a?b"),
			str("replaced_same_bytes", "utf16", "a?b"),
			str("replaced_charset", "utf16", "a?b"),
			str("utf16_other", "utf16", "a?b"),
			str("utf16_unpaired", "utf16", "a?b"),
			str("replaced_default_charset", "latin1", "a?b"),
			str("sjis_hex", "sjis", "a?b"),
		}
	}
	catalog := []string{
		"0x61", "''", "'a?b'", "'a?b'", "'a?b'", "'x?'", "0xC3A9", "'q?é'", "0x61",
		"'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'",
	}

	defaults := func(cols []exactDefault) []string {
		vals := make([]string, len(cols))
		for i, c := range cols {
			vals[i] = c.col.DefaultValue
		}
		return vals
	}

	t.Run("ok", func(t *testing.T) {
		cols := newCols()
		err := setExactDefaults(context.Background(), func(context.Context) (string, error) {
			return showCreate, nil
		}, "t", cols)
		require.NoError(t, err)
		require.Equal(t, []string{
			"0x610062", "''", "'a🍋b'", "0x0061D83CDF4B0062", "'a?b'", "'x?'",
			"0xC3A9", "'q?é'", "0x61",
			"0x61003CD84BDF6200", "0x000000610001F34B00000062", "0x619439B73362",
			"'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'", "'a?b'",
		}, defaults(cols))
	})

	errCases := []struct {
		name    string
		err     error
		wantErr bool
	}{
		{name: "table_dropped", err: errw(&mysql.MySQLError{Number: errNumTableNotExist})},
		{name: "access_denied", err: errw(&mysql.MySQLError{Number: 1142})},
		{name: "too_many_connections", err: errw(&mysql.MySQLError{Number: errNumConCount}), wantErr: true},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			cols := newCols()
			err := setExactDefaults(context.Background(), func(context.Context) (string, error) {
				return "", tc.err
			}, "t", cols)
			if tc.wantErr {
				require.Error(t, err)
				require.True(t, isErrTooManyConnections(err))
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, catalog, defaults(cols))
		})
	}

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cols := newCols()
		err := setExactDefaults(ctx, func(ctx context.Context) (string, error) {
			return "", errz.Err(ctx.Err())
		}, "t", cols)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, catalog, defaults(cols))
	})

	// The read's own deadline, with ctx still live.
	t.Run("read_deadline", func(t *testing.T) {
		cols := newCols()
		err := setExactDefaults(context.Background(), func(context.Context) (string, error) {
			return "", errz.Wrap(context.DeadlineExceeded, "read")
		}, "t", cols)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, catalog, defaults(cols))
	})

	// The table path retries a transient failure with doRetry, as
	// getTableMetadata does.
	t.Run("retry", func(t *testing.T) {
		cols := newCols()
		var calls int
		readShowCreate := func(context.Context) (string, error) {
			calls++
			if calls == 1 {
				return "", errw(&mysql.MySQLError{Number: errNumConCount})
			}
			return showCreate, nil
		}
		ctx := options.NewContext(context.Background(), options.Options{})
		err := doRetry(ctx, func() error { return setExactDefaults(ctx, readShowCreate, "t", cols) })
		require.NoError(t, err)
		require.Equal(t, 2, calls)
		require.Equal(t, "0x610062", cols[0].col.DefaultValue)
		require.Equal(t, "'a🍋b'", cols[2].col.DefaultValue)
	})
}

// TestParseStringLiteral checks the escapes parseStringLiteral reads. It
// needs no database.
func TestParseStringLiteral(t *testing.T) {
	testCases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{`''`, "", true},
		{`'abc' trailing`, "abc", true},
		{`'a''b'`, "a'b", true},
		{`'a\'b'`, "a'b", true},
		{`'\0\b\n\r\t\Z\\\"'`, "\x00\b\n\r\t\x1a\\\"", true},
		{`'\%\_\x'`, `\%\_x`, true},
		{`'unterminated`, "", false},
		{`0x61`, "", false},
	}
	for _, tc := range testCases {
		got, ok := parseStringLiteral(tc.in)
		require.Equal(t, tc.wantOK, ok, tc.in)
		require.Equal(t, tc.want, string(got), tc.in)
	}
}

// TestDoOpen_invalidTinyInt1IsBool checks that an invalid tinyInt1IsBool
// parameter in a location fails the open with an error that doesn't hold the
// password. It needs no database: the location fails to parse first. That's
// also so if OptTinyint1As overrides the parameter, because go-sql-driver
// checks its value.
func TestDoOpen_invalidTinyInt1IsBool(t *testing.T) {
	d := &driveri{}
	for _, v := range []string{"maybe", "t"} {
		src := &source.Source{
			Handle:   "@my",
			Location: location.Parse(drivertype.MySQL, "mysql://sakila:p_ssW0rd@127.0.0.1:1/sakila?tinyInt1IsBool="+v),
		}
		for _, src.Options = range []options.Options{nil, {OptTinyint1As.Key(): Tinyint1AsInt}} {
			_, _, err := d.doOpen(context.Background(), src)
			require.EqualError(t, err, "source @my: invalid mysql location: invalid param {tinyInt1IsBool}", v)
		}
	}
}
