package sqlparser_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestColumnTypeFields(t *testing.T) {
	for _, tc := range []struct {
		decl, base string
		params     *sqlz.TypeParams
	}{
		{"", "", nil},
		{"UUID TEXT", "UUID TEXT", nil},
		{"VaRcHaR ( 0 )", "VaRcHaR", &sqlz.TypeParams{Length: new(int64(0))}},
		{"Varying   Character(16)", "Varying   Character", &sqlz.TypeParams{Length: new(int64(16))}},
		{"VARCHAR\f(16)", "VARCHAR", &sqlz.TypeParams{Length: new(int64(16))}},
		{"\"foo\rbar\"(7)", "\"foo\rbar\"", nil},
		{"weird--type", "weird--type", nil},
		{"foo/*bar*/baz", "foo/*bar*/baz", nil},
		{"VARCHAR /* INT */ (16)", "VARCHAR /* INT */ (16)", nil},
		{"NUMERIC(0x5,-2)", "NUMERIC", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(-2))}},
		{"NUMERIC(1_000)", "NUMERIC", &sqlz.TypeParams{Precision: new(int64(1000))}},
		{"DECIMAL(2.5,2)", "DECIMAL", nil},
		{"DECIMAL(99999999999999999999,2)", "DECIMAL", nil},
		{"VARCHAR(16,2)", "VARCHAR", nil},
		{"WHATEVER(7, 2)", "WHATEVER", nil},
		{"odd(type)", "odd(type)", nil},
		{"odd(type)(7)", "odd(type)", nil},
		{" (INTEGER)(7)", " (INTEGER)", nil},
	} {
		base, params := sqlparser.ColumnTypeFields(tc.decl)
		require.Equal(t, tc.base, base, "declaration %q", tc.decl)
		require.Equal(t, tc.params, params, "declaration %q", tc.decl)
	}
}

func TestApplyTableDDLInfo_TypeComments(t *testing.T) {
	length := &sqlz.TypeParams{Length: new(int64(16))}
	decimal := &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}
	for _, tc := range []struct {
		decl, catalog, base string
		params              *sqlz.TypeParams
	}{
		{`"weird--type"`, "weird--type", "weird--type", nil},
		{`"foo/*bar*/baz"`, "foo/*bar*/baz", "foo/*bar*/baz", nil},
		{`"VARCHAR /* INT */ (16)"`, "VARCHAR /* INT */ (16)", "VARCHAR /* INT */ (16)", nil},
		{"VARCHAR /* INT */ (16)", "VARCHAR /* INT */ (16)", "VARCHAR", length},
		{"VaRcHaR /* length */ (16)", "VaRcHaR /* length */ (16)", "VaRcHaR", length},
		{"Varying/* length */Character(16)", "Varying/* length */Character(16)", "Varying Character", length},
		{"VARCHAR -- length\rmore\n (16)", "VARCHAR -- length\rmore\n (16)", "VARCHAR", length},
		{"DECIMAL(5 -- p\rmore\n,2)", "DECIMAL(5 -- p\rmore\n,2)", "DECIMAL", decimal},
		{"DECIMAL(05,+ /* sign */ 02)", "DECIMAL(05,+ /* sign */ 02)", "DECIMAL", decimal},
		{"UUID /* affinity */ TEXT", "UUID /* affinity */ TEXT", "UUID TEXT", nil},
	} {
		base, params := sqlparser.ColumnTypeFields(tc.catalog)
		col := &metadata.Column{Name: "c\rd", ColumnType: tc.catalog, BaseType: base, TypeParams: params}
		table := &metadata.Table{Columns: []*metadata.Column{col}}
		require.NoError(t, sqlparser.ApplyTableDDLInfo("CREATE TABLE t (\"c\rd\" "+tc.decl+")", table))
		require.Equal(t, tc.catalog, col.ColumnType, "declaration %q", tc.decl)
		require.Equal(t, tc.base, col.BaseType, "declaration %q", tc.decl)
		require.Equal(t, tc.params, col.TypeParams, "declaration %q", tc.decl)
	}
}

func TestApplyTableDDLInfo_TypeCommentsFallback(t *testing.T) {
	const decl = "VARCHAR /* max */ (16)"
	ddl := `CREATE TABLE t (
		label TEXT DEFAULT ('comma, close)'),
		é$recover VARCHAR /* max */ (16) NOT NULL DEFAULT 1_000,
		other "VARCHAR /* max */ (16)"
	)`
	col := &metadata.Column{Name: "é$recover", ColumnType: decl, BaseType: decl, DefaultValue: "1_000"}
	quoted := &metadata.Column{Name: "other", ColumnType: decl, BaseType: decl}
	md := &metadata.Table{Columns: []*metadata.Column{col, quoted}}
	require.Error(t, sqlparser.ApplyTableDDLInfo(ddl, md))
	require.Equal(t, "VARCHAR", col.BaseType)
	require.Equal(t, &sqlz.TypeParams{Length: new(int64(16))}, col.TypeParams)
	require.Equal(t, decl, col.ColumnType)
	require.Equal(t, "1_000", col.DefaultValue)
	require.Equal(t, decl, quoted.BaseType)
	require.Nil(t, quoted.TypeParams)
}
