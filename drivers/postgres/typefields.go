package postgres

import (
	"context"
	"database/sql"

	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// pgType is a column's type as the catalog describes it: the columns that
// typeColumnsSQL selects, for the column's own type or for the type at the
// bottom of a domain.
type pgType struct {
	// name is pg_type.typname, the type's internal name, such as int4,
	// varchar, _int4 or mpaa_rating.
	name string

	// schema is the name of the type's schema. Built-in types are in
	// pg_catalog.
	schema string

	// typType is pg_type.typtype: b (base), c (composite), d (domain),
	// e (enum), m (multirange), p (pseudo) or r (range).
	typType string

	// category is pg_type.typcategory. Array types are in category A.
	category string

	// formatted is format_type() of the type and typmod, read with an empty
	// search_path, as pg_dump reads it: a type outside pg_catalog is
	// schema-qualified, and quoted where Postgres requires it.
	formatted string

	// typmod is the type modifier: the column's atttypmod, or for a domain's
	// bottom type, the domain's typtypmod. -1 means none.
	typmod int64
}

// typeColumnsSQL selects the type fields of a column, for a query that has
// the column's pg_attribute row as a, and pg_type row as t. It selects
// pgType's fields for the column's own type, then for the type at the bottom
// of its domain, which are NULL unless the column's type is a domain. A
// domain over another domain resolves to the type at the bottom, with the
// typmod of the domain declared over it, as Postgres's getBaseTypeAndTypmod
// does. scanTypeColumns scans them.
//
// The query must run with an empty search_path (see withEmptySearchPath).
const typeColumnsSQL = `t.typname, tn.nspname, t.typtype, t.typcategory,
  format_type(a.atttypid, a.atttypmod), a.atttypmod,
  base.typname, base.nspname, base.typtype, base.typcategory, base.formatted, base.typmod`

// typeJoinsSQL is the FROM clause that typeColumnsSQL needs, after the join
// that gives pg_attribute as a.
const typeJoinsSQL = `JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
JOIN pg_catalog.pg_namespace tn ON tn.oid = t.typnamespace
LEFT JOIN LATERAL (
  WITH RECURSIVE d(oid, typmod, depth) AS (
    SELECT t.typbasetype, t.typtypmod, 1 WHERE t.typtype = 'd'
    UNION ALL
    SELECT dt.typbasetype, dt.typtypmod, d.depth + 1
    FROM d JOIN pg_catalog.pg_type dt ON dt.oid = d.oid AND dt.typtype = 'd'
  )
  SELECT bt.typname, btn.nspname, bt.typtype, bt.typcategory,
    format_type(d.oid, d.typmod) AS formatted, d.typmod
  FROM d
  JOIN pg_catalog.pg_type bt ON bt.oid = d.oid
  JOIN pg_catalog.pg_namespace btn ON btn.oid = bt.typnamespace
  ORDER BY d.depth DESC
  LIMIT 1
) base ON true`

// typeColumns holds the values of typeColumnsSQL for one row.
type typeColumns struct {
	typ  pgType
	base nullPgType
}

// nullPgType holds a pgType's fields as typeColumnsSQL selects them for the
// type at the bottom of a domain: NULL unless the column's type is a domain.
type nullPgType struct {
	name, schema, typType, category, formatted sql.NullString
	typmod                                     sql.NullInt64
}

// dest returns the scan destinations for typeColumnsSQL, in its order.
func (tc *typeColumns) dest() []any {
	return []any{
		&tc.typ.name, &tc.typ.schema, &tc.typ.typType, &tc.typ.category, &tc.typ.formatted, &tc.typ.typmod,
		&tc.base.name, &tc.base.schema, &tc.base.typType, &tc.base.category, &tc.base.formatted, &tc.base.typmod,
	}
}

// domainBase returns the type at the bottom of the column's domain, and
// false if the column's type isn't a domain.
func (tc *typeColumns) domainBase() (pgType, bool) {
	if tc.typ.typType != "d" || !tc.base.name.Valid {
		return pgType{}, false
	}
	return pgType{
		name:      tc.base.name.String,
		schema:    tc.base.schema.String,
		typType:   tc.base.typType.String,
		category:  tc.base.category.String,
		formatted: tc.base.formatted.String,
		typmod:    tc.base.typmod.Int64,
	}, true
}

// setTypeFields sets col's type fields from tc, the column's catalog row:
// base_type, type_schema, column_type, type_params and underlying_type. It
// returns the internal name of the type that decides the column's kind: the
// column's own type, or for a domain, the type at the bottom of it. That's
// the name a query result reports for the column (a query reports a domain
// column as its bottom type), so inspect and query results derive the same
// kind from it (#1365, D8).
//
// column_type is format_type() as pg_dump reads it, with an empty
// search_path, so a type outside pg_catalog is schema-qualified whatever the
// session's search_path (D11, D16). For a built-in type, base_type is the
// name as format_type() spells it (integer, character varying, timestamp),
// and type_params holds the parameters decoded from the typmod (see
// builtinTypeFields).
//
// A user-defined type (a domain, an enum, or another type outside
// pg_catalog, such as an extension's) reports its own name in base_type and
// its schema in type_schema. A domain also reports the type at the bottom of
// it in underlying_type, if that's a built-in type (D16). A domain over an
// enum or another user-defined type has no underlying_type, and nor has an
// enum.
//
// An array is outside the type_params vocabulary for now (#1836):
// column_type is format_type()'s text, such as integer[] or
// public.mpaa_rating[], and base_type is pg_type's name for the array type,
// such as _int4, which is provisional. An array has no type_schema, even of
// a user-defined type.
func setTypeFields(col *metadata.Column, tc *typeColumns) (kindTypeName string) {
	t := tc.typ
	col.ColumnType = t.formatted

	if base, ok := tc.domainBase(); ok {
		col.BaseType = t.name
		col.TypeSchema = t.schema
		if !isUserDefined(base) {
			u := typeInfo(base)
			col.UnderlyingType = &u
		}
		return base.name
	}

	info := typeInfo(t)
	col.BaseType = info.BaseType
	col.TypeParams = info.TypeParams
	if isUserDefined(t) && !isArray(t) {
		col.TypeSchema = t.schema
	}
	return t.name
}

// typeInfo returns the type fields of t, which isn't a domain. See
// setTypeFields.
func typeInfo(t pgType) sqlz.TypeInfo {
	if isArray(t) || isUserDefined(t) {
		return sqlz.TypeInfo{BaseType: t.name, ColumnType: t.formatted}
	}
	baseType, params := builtinTypeFields(t)
	return sqlz.TypeInfo{BaseType: baseType, ColumnType: t.formatted, TypeParams: params}
}

// isArray reports whether t is an array type.
func isArray(t pgType) bool {
	return t.category == "A"
}

// isUserDefined reports whether t is outside pg_catalog, where Postgres's
// built-in types are.
func isUserDefined(t pgType) bool {
	return t.schema != "pg_catalog"
}

// Typmod encodings, from the Postgres source: VARHDRSZ for the character and
// numeric types, and an interval's precision when none is declared
// (src/include/utils/timestamp.h).
const (
	varHdrSz              = 4
	intervalFullPrecision = 0xFFFF
)

// builtinTypeFields returns the base_type and type_params of t, a built-in
// type that isn't an array. Only these types take a typmod:
//
//	Type         base_type          type_params
//	varchar      character varying  length
//	bpchar       character          length
//	bit          bit                length
//	varbit       bit varying        length
//	numeric      numeric            precision, scale (which may be negative)
//	timestamp    timestamp          datetime_precision
//	timestamptz  timestamp          datetime_precision, time_zone.clause "with_time_zone"
//	time         time               datetime_precision
//	timetz       time               datetime_precision, time_zone.clause "with_time_zone"
//	interval     interval           datetime_precision
//
// A typmod of -1 declares no parameter, and that parameter is absent (D10):
// a plain timestamp is timestamp without time zone, with no
// datetime_precision. With no typmod, bpchar and bit keep format_type()'s
// spelling as their base_type: bpchar and "bit", which aren't the same types
// as character and bit, which mean character(1) and bit(1).
//
// An interval's fields, such as day to second, are outside the type_params
// vocabulary (#1835): interval day to second(3) has base_type interval and
// datetime_precision 3, and its fields are only in column_type.
//
// Any other built-in type takes no parameter: its base_type is column_type,
// as format_type() spells it, such as integer, double precision or "char".
func builtinTypeFields(t pgType) (baseType string, params *sqlz.TypeParams) {
	mod := t.typmod
	switch t.name {
	case "varchar":
		if mod < varHdrSz {
			return "character varying", nil
		}
		return "character varying", &sqlz.TypeParams{Length: new(mod - varHdrSz)}
	case "bpchar":
		if mod < varHdrSz {
			return t.formatted, nil
		}
		return "character", &sqlz.TypeParams{Length: new(mod - varHdrSz)}
	case "bit":
		if mod < 0 {
			return t.formatted, nil
		}
		return "bit", &sqlz.TypeParams{Length: new(mod)}
	case "varbit":
		if mod < 0 {
			return "bit varying", nil
		}
		return "bit varying", &sqlz.TypeParams{Length: new(mod)}
	case "numeric":
		if mod < varHdrSz {
			return "numeric", nil
		}
		// The precision is the high 16 bits. The scale is the low 11 bits,
		// sign-extended: Postgres 15 allows a negative scale. Before 15, the
		// scale is from 0 to 1000, which this reads the same.
		m := mod - varHdrSz
		precision := (m >> 16) & 0xFFFF
		scale := ((m & 0x7FF) ^ 1024) - 1024
		return "numeric", &sqlz.TypeParams{Precision: &precision, Scale: &scale}
	case "timestamp", "timestamptz":
		return "timestamp", datetimeParams(t.name == "timestamptz", mod)
	case "time", "timetz":
		return "time", datetimeParams(t.name == "timetz", mod)
	case "interval":
		if mod < 0 {
			return "interval", nil
		}
		// The high bits hold the fields, if any (#1835).
		precision := mod & 0xFFFF
		if precision == intervalFullPrecision {
			return "interval", nil
		}
		return "interval", &sqlz.TypeParams{DatetimePrecision: &precision}
	default:
		return t.formatted, nil
	}
}

// datetimeParams returns the type_params of a timestamp or time type with
// typmod mod: its fractional-second precision, if declared, and the time zone
// clause if withTZ is true. It returns nil if neither is set.
func datetimeParams(withTZ bool, mod int64) *sqlz.TypeParams {
	p := &sqlz.TypeParams{}
	if mod >= 0 {
		p.DatetimePrecision = new(mod)
	}
	if withTZ {
		p.TimeZone.Clause = sqlz.WithTimeZone
	}
	if p.IsZero() {
		return nil
	}
	return p
}

// txDB is a database handle that can begin a transaction, such as *sql.DB
// or *sql.Conn. The column queries need one: see withEmptySearchPath.
type txDB interface {
	sqlz.DB
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// pgDumpSettingsSQL sets, for the rest of the transaction, the settings
// pg_dump sets that change how pg_get_expr() and format_type() print: an
// empty search_path, and the ISO date style and postgres interval style, so
// a date or interval constant in a default prints the same whatever the
// session's styles are. set_config is qualified so that a function of that
// name on the session's search_path can't stand in for it.
const pgDumpSettingsSQL = `SELECT pg_catalog.set_config('search_path', '', true),
	pg_catalog.set_config('datestyle', 'ISO', true),
	pg_catalog.set_config('intervalstyle', 'postgres', true)`

// withEmptySearchPath runs fn in a read-only transaction on db whose
// search_path is empty, as pg_dump's is. format_type() and pg_get_expr() then
// schema-qualify every name outside pg_catalog, such as public.mpaa_rating or
// a sequence's public.film_film_id_seq, whatever the session's search_path
// is (#1365, D16 and D18). pg_catalog is still searched, so built-in names
// stay bare. The transaction also sets pg_dump's date and interval styles:
// see pgDumpSettingsSQL. The settings are local to the transaction.
//
// current_schema() is NULL in fn, so a query that needs the schema takes it
// as an argument.
func withEmptySearchPath(ctx context.Context, db txDB, fn func(tx *sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return errw(err)
	}
	// After a commit, Rollback does nothing. Deferring it unconditionally
	// also ends the transaction if fn panics.
	defer func() { _ = tx.Rollback() }()

	if _, err = tx.ExecContext(ctx, pgDumpSettingsSQL); err != nil {
		return errw(err)
	}
	if err = fn(tx); err != nil {
		return err
	}
	return errw(tx.Commit())
}
