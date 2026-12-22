package postgres

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// builtin returns the catalog row of a built-in, non-domain column: its
// internal type name, typmod, and format_type() text.
func builtin(name string, typmod int64, formatted string) *typeColumns {
	return &typeColumns{typ: pgType{
		name: name, schema: "pg_catalog", typType: "b", category: "X", formatted: formatted, typmod: typmod,
	}}
}

// Test_setTypeFields_builtin checks the base_type and type_params decoded
// from a built-in type's typmod. The typmods and format_type() texts were
// read from Postgres 18, for columns declared as each case's name says.
func Test_setTypeFields_builtin(t *testing.T) {
	p := func(v int64) *int64 { return &v }
	testCases := []struct {
		name       string
		tc         *typeColumns
		wantBase   string
		wantParams *sqlz.TypeParams
	}{
		{"integer", builtin("int4", -1, "integer"), "integer", nil},
		{"varchar", builtin("varchar", -1, "character varying"), "character varying", nil},
		{
			"varchar_16", builtin("varchar", 20, "character varying(16)"), "character varying",
			&sqlz.TypeParams{Length: p(16)},
		},
		{"char_5", builtin("bpchar", 9, "character(5)"), "character", &sqlz.TypeParams{Length: p(5)}},
		// bpchar and "bit" without a typmod aren't character(1) and bit(1), so
		// they keep format_type()'s spelling.
		{"bpchar", builtin("bpchar", -1, "bpchar"), "bpchar", nil},
		{"bit_8", builtin("bit", 8, "bit(8)"), "bit", &sqlz.TypeParams{Length: p(8)}},
		{"quoted_bit", builtin("bit", -1, `"bit"`), `"bit"`, nil},
		{"varbit", builtin("varbit", -1, "bit varying"), "bit varying", nil},
		{"varbit_255", builtin("varbit", 255, "bit varying(255)"), "bit varying", &sqlz.TypeParams{Length: p(255)}},
		{"numeric", builtin("numeric", -1, "numeric"), "numeric", nil},
		{
			"numeric_5_2", builtin("numeric", 327686, "numeric(5,2)"), "numeric",
			&sqlz.TypeParams{Precision: p(5), Scale: p(2)},
		},
		{
			"numeric_10", builtin("numeric", 655364, "numeric(10,0)"), "numeric",
			&sqlz.TypeParams{Precision: p(10), Scale: p(0)},
		},
		{
			"numeric_5_neg2", builtin("numeric", 329730, "numeric(5,-2)"), "numeric",
			&sqlz.TypeParams{Precision: p(5), Scale: p(-2)},
		},
		{
			// The largest precision and scale before Postgres 15.
			"numeric_1000_1000", builtin("numeric", 1000<<16|1000+4, "numeric(1000,1000)"), "numeric",
			&sqlz.TypeParams{Precision: p(1000), Scale: p(1000)},
		},
		{"timestamp", builtin("timestamp", -1, "timestamp without time zone"), "timestamp", nil},
		{
			"timestamp_3", builtin("timestamp", 3, "timestamp(3) without time zone"), "timestamp",
			&sqlz.TypeParams{DatetimePrecision: p(3)},
		},
		{
			"timestamptz", builtin("timestamptz", -1, "timestamp with time zone"), "timestamp",
			&sqlz.TypeParams{TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone}},
		},
		{
			"time_0", builtin("time", 0, "time(0) without time zone"), "time",
			&sqlz.TypeParams{DatetimePrecision: p(0)},
		},
		{
			"timetz_3", builtin("timetz", 3, "time(3) with time zone"), "time",
			&sqlz.TypeParams{DatetimePrecision: p(3), TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone}},
		},
		{"interval", builtin("interval", -1, "interval"), "interval", nil},
		{
			"interval_3", builtin("interval", 2147418115, "interval(3)"), "interval",
			&sqlz.TypeParams{DatetimePrecision: p(3)},
		},
		// An interval with fields reports its precision but not its fields
		// (#1835).
		{
			"interval_ds_3", builtin("interval", 470286339, "interval day to second(3)"), "interval",
			&sqlz.TypeParams{DatetimePrecision: p(3)},
		},
		{"interval_year", builtin("interval", 327679, "interval year"), "interval", nil},
		{"char", builtin("char", -1, `"char"`), `"char"`, nil},
		{"double", builtin("float8", -1, "double precision"), "double precision", nil},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			col := &metadata.Column{}
			kindName := setTypeFields(col, tc.tc)
			require.Equal(t, tc.tc.typ.name, kindName)
			require.Equal(t, tc.wantBase, col.BaseType)
			require.Equal(t, tc.tc.typ.formatted, col.ColumnType)
			require.Equal(t, tc.wantParams, col.TypeParams)
			require.Empty(t, col.TypeSchema)
			require.Nil(t, col.UnderlyingType)
		})
	}
}

// Test_setTypeFields_userDefined checks a domain, a domain over a domain,
// a domain over an enum, an enum, an extension's type, and arrays.
func Test_setTypeFields_userDefined(t *testing.T) {
	valid := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	domain := func(name, schema, formatted string, base pgType) *typeColumns {
		tc := &typeColumns{typ: pgType{
			name: name, schema: schema, typType: "d", category: "S", formatted: formatted, typmod: -1,
		}}
		tc.base.name, tc.base.schema = valid(base.name), valid(base.schema)
		tc.base.typType, tc.base.category = valid(base.typType), valid(base.category)
		tc.base.formatted = valid(base.formatted)
		tc.base.typmod = sql.NullInt64{Int64: base.typmod, Valid: true}
		return tc
	}
	l := int64(16)

	t.Run("domain", func(t *testing.T) {
		// A domain over another domain over varchar(16) resolves to
		// varchar(16), which the catalog query returns as its base.
		col := &metadata.Column{}
		kindName := setTypeFields(col, domain("Short Code", "My Schema", `"My Schema"."Short Code"`, pgType{
			name: "varchar", schema: "pg_catalog", typType: "b", category: "S",
			formatted: "character varying(16)", typmod: 20,
		}))
		require.Equal(t, "varchar", kindName)
		require.Equal(t, "Short Code", col.BaseType)
		require.Equal(t, "My Schema", col.TypeSchema, "type_schema is raw")
		require.Equal(t, `"My Schema"."Short Code"`, col.ColumnType)
		require.Nil(t, col.TypeParams)
		require.Equal(t, &sqlz.TypeInfo{
			BaseType: "character varying", ColumnType: "character varying(16)", TypeParams: &sqlz.TypeParams{Length: &l},
		}, col.UnderlyingType)
	})

	t.Run("domain_over_enum", func(t *testing.T) {
		col := &metadata.Column{}
		kindName := setTypeFields(col, domain("rating", "public", "public.rating", pgType{
			name: "mpaa_rating", schema: "public", typType: "e", category: "E",
			formatted: "public.mpaa_rating", typmod: -1,
		}))
		require.Equal(t, "mpaa_rating", kindName)
		require.Equal(t, "rating", col.BaseType)
		require.Equal(t, "public", col.TypeSchema)
		require.Nil(t, col.UnderlyingType, "an enum isn't a built-in type")
	})

	testCases := []struct {
		name           string
		typ            pgType
		wantBase       string
		wantTypeSchema string
	}{
		{
			name: "enum",
			typ: pgType{
				name: "mpaa_rating", schema: "public", typType: "e", category: "E",
				formatted: "public.mpaa_rating", typmod: -1,
			},
			wantBase: "mpaa_rating", wantTypeSchema: "public",
		},
		{
			// An extension's type is outside the vocabulary, so a typmod it
			// takes stays in column_type alone.
			name: "extension_type",
			typ: pgType{
				name: "vector", schema: "public", typType: "b", category: "U",
				formatted: "public.vector(3)", typmod: 3,
			},
			wantBase: "vector", wantTypeSchema: "public",
		},
		{
			name: "array",
			typ: pgType{
				name: "_varchar", schema: "pg_catalog", typType: "b", category: "A",
				formatted: "character varying(16)[]", typmod: 20,
			},
			wantBase: "_varchar",
		},
		{
			// An array of a user-defined type is provisional too (#1836), and
			// reports no type_schema.
			name: "enum_array",
			typ: pgType{
				name: "_mpaa_rating", schema: "public", typType: "b", category: "A",
				formatted: "public.mpaa_rating[]", typmod: -1,
			},
			wantBase: "_mpaa_rating",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			col := &metadata.Column{}
			kindName := setTypeFields(col, &typeColumns{typ: tc.typ})
			require.Equal(t, tc.typ.name, kindName)
			require.Equal(t, tc.wantBase, col.BaseType)
			require.Equal(t, tc.wantTypeSchema, col.TypeSchema)
			require.Equal(t, tc.typ.formatted, col.ColumnType)
			require.Nil(t, col.TypeParams)
			require.Nil(t, col.UnderlyingType)
		})
	}
}
