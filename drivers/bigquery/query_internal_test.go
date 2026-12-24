package bigquery

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// slqToSQL returns the SQL that sq renders slq as for a BigQuery source.
func slqToSQL(t *testing.T, slq string) string {
	t.Helper()
	f := newFakeBQ(t)
	drvrs := driver.NewRegistry(lg.Discard())
	drvrs.AddProvider(Type, providerFunc(func() driver.Driver { return newTestDriver(f) }))
	grips := driver.NewGrips(drvrs, nil, nil, nil)
	t.Cleanup(func() { require.NoError(t, grips.Close()) })

	src := testSource()
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	res, err := libsq.SLQ2SQL(t.Context(), &libsq.QueryContext{Collection: coll, Grips: grips}, src.Handle+" | "+slq)
	require.NoError(t, err)
	return res.SQL
}

// providerFunc is a driver.Provider that returns the function's result.
type providerFunc func() driver.Driver

// DriverFor implements driver.Provider.
func (fn providerFunc) DriverFor(drivertype.Type) (driver.Driver, error) { return fn(), nil }

// TestQuery_ColumnNamedAsTable checks how a column is named if its table has
// the same name. BigQuery reads the bare name as the whole row, a STRUCT,
// unless it's in a clause that sees the result columns, and one of those has
// that name. There, the name with its table is an error.
func TestQuery_ColumnNamedAsTable(t *testing.T) {
	testCases := []struct {
		name string
		in   string
		want string
	}{
		{name: "select", in: ".city | .city, .city_id", want: "SELECT `city`.`city`, `city_id` FROM `city`"},
		{name: "other_case", in: ".CITY | .city", want: "SELECT `CITY`.`city` FROM `CITY`"},
		{name: "table_alias", in: ".address:city | .city", want: "SELECT `city`.`city` FROM `address` AS `city`"},
		{name: "aliased_away", in: ".city:c | .city", want: "SELECT `city` FROM `city` AS `c`"},
		{
			name: "where", in: `.city | where(.city == "Kabul")`,
			want: "SELECT * FROM `city` WHERE `city`.`city` = 'Kabul'",
		},
		{
			name: "func", in: `.city | where(contains(.city, "x")) | max(.city):m`,
			want: "SELECT max(`city`.`city`) AS `m` FROM `city` WHERE STRPOS(`city`.`city`, 'x') > 0",
		},
		{
			name: "join", in: ".city | join(.country, .country_id) | .city, .country",
			want: "SELECT `city`.`city`, `country`.`country` FROM `city` INNER JOIN `country` " +
				"ON `city`.`country_id` = `country`.`country_id`",
		},
		{name: "order_by_star", in: ".city | order_by(.city)", want: "SELECT * FROM `city` ORDER BY `city`"},
		{
			name: "order_by_result", in: ".city | .city | order_by(.city)",
			want: "SELECT `city`.`city` FROM `city` ORDER BY `city`",
		},
		{
			name: "order_by_input", in: ".city | order_by(.city) | .city_id",
			want: "SELECT `city_id` FROM `city` ORDER BY `city`.`city`",
		},
		{
			// The window of rownum() doesn't see the result columns.
			name: "rownum", in: ".city | .city:x, rownum():n | order_by(.x)",
			want: "SELECT `city`.`city` AS `x`, (row_number() OVER (ORDER BY `city`.`city`)) AS `n` " +
				"FROM `city` ORDER BY `x`",
		},
		{
			name: "group_by_result", in: `.city | .city, count:n | group_by(.city) | having(.city > "B")`,
			want: "SELECT `city`.`city`, count(*) AS `n` FROM `city` GROUP BY `city` HAVING `city` > 'B'",
		},
		{
			name: "group_by_alias", in: `.city | .city:x, count:n | group_by(.x) | having(.x > "B") | order_by(.x)`,
			want: "SELECT `city`.`city` AS `x`, count(*) AS `n` FROM `city` GROUP BY `x` HAVING `x` > 'B' ORDER BY `x`",
		},
		{
			name: "subquery", in: ".city | .city, .country_id | unique | .city",
			want: "SELECT `city`.`city` FROM (SELECT DISTINCT `city`.`city`, `country_id` FROM `city`) `city`",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, slqToSQL(t, tc.in))
		})
	}
}

// TestQuery_HavingAlias checks that a HAVING names a result column that's an
// expression by its alias. BigQuery rejects the expression there, even if the
// query groups by it.
func TestQuery_HavingAlias(t *testing.T) {
	got := slqToSQL(t, ".payment | .payment_id, .staff_id | unique | "+
		".staff_id+10:k, count:n | group_by(.k) | having(.k*2 > 22)")
	require.Equal(t, "SELECT `staff_id`+10 AS `k`, count(*) AS `n` "+
		"FROM (SELECT DISTINCT `payment_id`, `staff_id` FROM `payment`) `payment` "+
		"GROUP BY (`payment`.`staff_id`+10) HAVING `k`*2 > 22", got)
}
