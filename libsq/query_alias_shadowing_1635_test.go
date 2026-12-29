package libsq_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestSourceAliasShadowing1635(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		handle string
		query  string
		want   string
	}{
		{
			name:   "clickhouse-projection",
			handle: sakila.CH,
			query:  ".actor | order_by(.actor_id) | .actor_id:first_name, .first_name:fn",
			want:   "SELECT `actor_id` AS `first_name`, `actor`.`first_name` AS `fn` FROM `actor` ORDER BY `actor_id`",
		},
		{
			name:   "duckdb-having",
			handle: sakila.Duck,
			query:  ".payment | max(.staff_id):amount, count:n | group_by(_abs(.amount)) | having(_abs(.amount) > 9)",
			want: `SELECT max("staff_id") AS "amount", count(*) AS "n" FROM "payment" ` +
				`GROUP BY abs("amount") HAVING abs("payment"."amount") > 9`,
		},
		{
			name:   "duckdb-result-alias",
			handle: sakila.Duck,
			query:  ".payment | max(.staff_id):m, count:n | group_by(_abs(.amount)) | having(_abs(.m) > 1)",
			want: `SELECT max("staff_id") AS "m", count(*) AS "n" FROM "payment" ` +
				`GROUP BY abs("amount") HAVING abs("m") > 1`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			coll := th.NewCollection(tc.handle)
			qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips()}
			res, err := libsq.SLQ2SQL(th.Context, qc, tc.handle+tc.query)
			require.NoError(t, err)
			t.Logf("SQL %s", res.SQL)
			require.Equal(t, tc.want, res.SQL)
		})
	}
}

func TestDuckDBHavingSourceColumnShadowing1635(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	query := sakila.Duck + ".payment | max(.staff_id):amount, count:n | " +
		"group_by(_abs(.amount)) | having(_abs(.amount) > 9)"
	sink, err := th.QuerySLQ(query, nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 4)
}

// TestClickHouseSelectAliasShadowing1635 checks what the select list reads, and
// not only its SQL.
func TestClickHouseSelectAliasShadowing1635(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	sink, err := th.QuerySLQ(sakila.CH+".actor | order_by(.actor_id) | .actor_id:first_name, .first_name:fn | .[0:3]", nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 3)
	for i, want := range []string{"PENELOPE", "NICK", "ED"} {
		require.EqualValues(t, i+1, sink.Recs[i][0])
		require.Equal(t, want, sink.Recs[i][1])
	}
}

// TestDuckDBHavingResultExprShadowing1635 checks a having that names a result
// column whose alias differs only by case from another's. DuckDB gets the column's
// expression, in which a name is the input's column, although a result column has
// that name too. SQLite reads the name so by itself, so the rows must be the same.
func TestDuckDBHavingResultExprShadowing1635(t *testing.T) {
	t.Parallel()

	const (
		join  = ".payment | join(.customer, .customer_id) | "
		byKey = " | group_by(.k, .customer.store_id) | having(.k > 3)"
	)
	for _, tc := range []struct {
		name string
		in   string
		// want is the number of rows.
		want int
	}{
		{name: "col", in: join + ".amount:k, .customer.store_id:amount, count:K" + byKey, want: 26},
		{name: "col_no_case_clash", in: join + ".amount:k, .customer.store_id:amount, count:n" + byKey, want: 26},
		{name: "parens", in: join + "(.amount):k, .customer.store_id:amount, count:K" + byKey, want: 26},
		{name: "expr", in: join + "(.amount+1):k, .customer.store_id:amount, count:K" + byKey, want: 28},
		{name: "func", in: join + "_abs(.amount):k, .customer.store_id:amount, count:K" + byKey, want: 26},
		{
			name: "aggregate",
			in: join + ".customer.store_id:amount, max(.amount):k, count:K" +
				" | group_by(.customer.store_id) | having(.k > 11.5)",
			want: 2,
		},
		{
			name: "one_table",
			in: ".payment | (.amount+1):k, .staff_id:amount, count:K" +
				" | group_by(.k, .staff_id) | having(.k > 3)",
			want: 28,
		},
		{
			name: "subquery",
			in: ".payment | unique | .amount:k, .staff_id:amount, count:K" +
				" | group_by(.k, .staff_id) | having(.k > 3)",
			want: 26,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			var got [2][]string
			for i, handle := range []string{sakila.SL3, sakila.Duck} {
				sink, err := th.QuerySLQ(handle+tc.in, nil)
				require.NoError(t, err)
				for _, rec := range sink.Recs {
					got[i] = append(got[i], fmt.Sprint(rec...))
				}
			}
			require.Len(t, got[0], tc.want)
			require.ElementsMatch(t, got[0], got[1])
		})
	}
}

// TestHavingArgShadowing_scratch checks a name in the arguments of a HAVING's
// function, if a scratch database executes the query: DuckDB must return what
// SQLite does. The driver of the query's source doesn't tell how the name is bound,
// and the scratch database doesn't have the tables yet when sq looks up the column.
func TestHavingArgShadowing_scratch(t *testing.T) {
	t.Parallel()

	const (
		pay  = "@pay.data"
		join = pay + " | join(" + sakila.SL3 + ".customer, .customer_id) | "
	)
	scratches := []struct {
		name    string
		engines driver.ScratchEngines
	}{
		{name: "sqlite3", engines: driver.ScratchEngines{Ingest: sqlite3.ScratchEngine{}, Join: sqlite3.ScratchEngine{}}},
		{name: "duckdb", engines: driver.ScratchEngines{Ingest: duckdb.ScratchEngine{}, Join: duckdb.ScratchEngine{}}},
		// As driver.OptJoinEngine does.
		{name: "duckdb_join", engines: driver.ScratchEngines{Ingest: sqlite3.ScratchEngine{}, Join: duckdb.ScratchEngine{}}},
	}

	testCases := []struct {
		name string
		in   string

		// planner is true if the query is on newPlannerContext's sources.
		planner bool

		// want is the number of rows.
		want int

		// wantErr is DuckDB's error. SQLite's is its own.
		wantErr string
	}{
		{
			name: "document-alias",
			in:   pay + " | max(.staff_id):m, count:n | group_by(.customer_id) | having(_abs(.n) > 40)",
			want: 5,
		},
		{
			name: "document-column",
			in:   pay + " | max(.staff_id):amount, count:n | group_by(_abs(.amount)) | having(_abs(.amount) > 9)",
			want: 4,
		},
		{
			name: "document-column-of-subquery",
			in:   pay + " | unique | max(.staff_id):amount, count:n | group_by(_abs(.amount)) | having(_abs(.amount) > 9)",
			want: 4,
		},
		{
			name: "cross-source-alias",
			in:   join + ".customer.last_name, max(.payment_id):m | group_by(.customer.last_name) | having(_abs(.m) > 16040)",
			want: 1,
		},
		{
			name: "cross-source-column",
			in: join + ".customer.last_name, max(.payment_id):amount" +
				" | group_by(.customer.last_name) | having(max(.amount) > 11)",
			want: 10,
		},
		{
			name: "cross-source-column-of-subquery",
			in:   join + "unique | max(.staff_id):amount, count:n | group_by(_abs(.amount)) | having(_abs(.amount) > 9)",
			want: 4,
		},
		{
			// Two tables are named customer: the second gets another name.
			name: "cross-source-column-of-renamed-table",
			in: sakila.SL3 + ".customer | join(" + sakila.Duck + ".customer, .customer_id) | join(" + sakila.Duck +
				".payment, .customer.customer_id == .payment.customer_id) | .customer.last_name, max(.payment_id):amount" +
				" | group_by(.customer.last_name) | having(max(.amount) > 11)",
			want: 10,
		},
		{
			name: "cross-source-ambiguous",
			in: join + ".customer.last_name, count:customer_id" +
				" | group_by(.customer.last_name) | having(max(.customer_id) > 1)",
			wantErr: "column {.customer_id} is ambiguous: a result column has that name, " +
				"and so does a column of both {data} and {customer}",
		},
		{
			// DuckDB gets the expression of k, whose alias differs only by case from K.
			name: "cross-source-result-expr",
			in: join + "(.amount+1):k, .customer.store_id:amount, count:K" +
				" | group_by(.k, .customer.store_id) | having(.k > 3)",
			want: 28,
		},
		{
			name: "document-result-expr",
			in: pay + " | (.amount+1):k, .staff_id:amount, count:K" +
				" | group_by(.k, .staff_id) | having(.k > 3)",
			want: 28,
		},
		{
			name:    "staged-alias",
			in:      ".payment | max(.staff_id):m, count:n | group_by(.customer_id) | having(_abs(.n) > 40)",
			planner: true,
			want:    5,
		},
		{
			name:    "staged-column",
			in:      ".payment | max(.staff_id):amount, count:n | group_by(_abs(.amount)) | having(_abs(.amount) > 9)",
			planner: true,
			want:    4,
		},
	}

	for _, tc := range testCases {
		for _, scratch := range scratches {
			t.Run(tc.name+"/"+scratch.name, func(t *testing.T) {
				t.Parallel()

				var th *testh.Helper
				var qc *libsq.QueryContext
				if tc.planner {
					th, qc = newPlannerContextWithEngine(t, &plannerDriver{}, scratch.engines.Join)
				} else {
					th, qc = newScratchContext(t, scratch.engines)
				}
				sink, err := th.QuerySLQWithContext(tc.in, qc)
				if tc.wantErr != "" {
					require.Error(t, err)
					if scratch.engines.Join == (duckdb.ScratchEngine{}) {
						require.ErrorContains(t, err, tc.wantErr)
					}
					return
				}
				require.NoError(t, err)
				require.Len(t, sink.Recs, tc.want)
			})
		}
	}
}

// newScratchContext returns a query context whose scratch databases are
// from engines. It has the sources sakila.SL3, sakila.Duck, and @pay, which is the
// payment table as a CSV file.
func newScratchContext(t *testing.T, engines driver.ScratchEngines) (*testh.Helper, *libsq.QueryContext) {
	t.Helper()
	th := testh.New(t, testh.OptReadOnly())
	reg := driver.NewRegistry(th.Log())
	for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
		reg.AddProvider(typ, th.Registry().ProviderFor(typ))
	}
	grips := driver.NewGrips(reg, th.Files(), nil, engines)
	t.Cleanup(func() { require.NoError(t, grips.Close()) })
	reg.AddProvider(drivertype.CSV, &csv.Provider{Log: th.Log(), Ingester: grips, Files: th.Files()})

	coll := th.NewCollection(sakila.SL3, sakila.Duck)
	require.NoError(t, coll.Add(&source.Source{
		Handle:   "@pay",
		Location: location.Parse(drivertype.CSV, proj.Abs("drivers/csv/testdata/sakila-csv/payment.csv")),
	}))
	return th, &libsq.QueryContext{Collection: coll, Grips: grips}
}
