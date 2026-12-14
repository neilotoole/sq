package sqlparser_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/sqlz"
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
		{"VaRcHaR /* length */ (16)", "VaRcHaR", &sqlz.TypeParams{Length: new(int64(16))}},
		{"Varying/* length */Character(16)", "Varying Character", &sqlz.TypeParams{Length: new(int64(16))}},
		{
			"DECIMAL -- precision and scale\n (5,2)", "DECIMAL",
			&sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))},
		},
		{"VARCHAR -- length\rmore\n (16)", "VARCHAR", &sqlz.TypeParams{Length: new(int64(16))}},
		{"DECIMAL(5 -- p\rmore\n,2)", "DECIMAL", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}},
		{"VARCHAR\f(16)", "VARCHAR", &sqlz.TypeParams{Length: new(int64(16))}},
		{"\"foo\rbar\"(7)", "\"foo\rbar\"", nil},
		{"UUID /* affinity */ TEXT", "UUID TEXT", nil},
		{"DECIMAL(05,+ /* sign */ 02)", "DECIMAL", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}},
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
