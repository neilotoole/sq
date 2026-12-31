package libsq_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// plannerType is the driver type of plannerDriver.
const plannerType = drivertype.Type("planner")

// plannerDriver is the SQLite driver, as a driver.TableReadPlanner. It can
// apply every part of a driver.TableRead, but doesn't apply a filter on a
// column in skipFilters, or an ordering if skipOrder is set.
type plannerDriver struct {
	driver.SQLDriver
	skipFilters []string
	kinds       map[string]kind.Kind // The kinds of columns to report.
	unordered   string               // The name of a column to report as unordered.
	skipOrder   bool
	tbls        []tablefq.T // The tables that the planner was given.
}

// DriverFor implements driver.Provider.
func (d *plannerDriver) DriverFor(drivertype.Type) (driver.Driver, error) { return d, nil }

// Open implements driver.Driver.
func (d *plannerDriver) Open(ctx context.Context, src *source.Source, mode driver.AccessMode) (driver.Grip, error) {
	src = src.Clone()
	src.Location = location.ParseLiteral(drivertype.SQLite, "sqlite3://"+src.Location.Reveal())
	grip, err := d.SQLDriver.Open(ctx, src, mode)
	if err != nil {
		return nil, err
	}
	return &plannerGrip{Grip: grip, drvr: d}, nil
}

// CurrentSchema implements driver.SQLDriver. It isn't the scratch database's
// schema.
func (d *plannerDriver) CurrentSchema(context.Context, sqlz.DB) (string, error) {
	return "pl_schema", nil
}

type plannerGrip struct {
	driver.Grip
	drvr *plannerDriver
}

// SQLDriver implements driver.Grip.
func (g *plannerGrip) SQLDriver() driver.SQLDriver { return g.drvr }

// TableReadCols implements driver.TableReadPlanner.
func (d *plannerDriver) TableReadCols(ctx context.Context, grip driver.Grip, tbl tablefq.T) (
	[]driver.TableReadCol, error,
) {
	d.tbls = append(d.tbls, tbl)
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, err
	}
	colTypes, err := d.TableColumnTypes(ctx, db, tbl.Table, nil)
	return lo.Map(colTypes, func(ct *sql.ColumnType, _ int) driver.TableReadCol {
		return driver.TableReadCol{
			Name:      ct.Name(),
			Kind:      d.kinds[ct.Name()],
			Unordered: ct.Name() == d.unordered,
			Operand: func(val any) any {
				s, isString := val.(string)
				if !isString || ct.Name() != "last_update" {
					return nil
				}
				t, err := time.Parse(time.RFC3339, s)
				if err != nil {
					return nil
				}
				return t
			},
		}
	}), err
}

// PlanTableRead implements driver.TableReadPlanner.
func (d *plannerDriver) PlanTableRead(_ context.Context, _ driver.Grip, read *driver.TableRead) (
	*driver.TableReadPlan, error,
) {
	d.tbls = append(d.tbls, read.Table)
	enquote := d.Dialect().Enquote
	plan := &driver.TableReadPlan{Complete: read.Whole}
	var err error

	cols := []string{"*"}
	if read.Cols != nil {
		cols = nil
		for _, col := range read.Cols {
			if col.Alias != "" {
				cols = append(cols, enquote(col.Col)+" AS "+enquote(col.Alias))
			} else {
				cols = append(cols, enquote(col.Col))
			}
		}
		for _, f := range read.Filters {
			if !read.Whole && slices.Contains(d.skipFilters, f.Col) && !slices.Contains(cols, enquote(f.Col)) {
				cols = append(cols, enquote(f.Col))
			}
		}
		if len(cols) == 0 {
			cols = []string{"1"}
		}
	}
	if read.CountAs != "" {
		cols = []string{"count(*) AS " + enquote(read.CountAs)}
	}

	var where []string
	for i, f := range read.Filters {
		if slices.Contains(d.skipFilters, f.Col) {
			plan.Complete = false
			continue
		}
		plan.Applied = append(plan.Applied, i)
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(f.Vals)), ", ")
		where = append(where, enquote(f.Col)+" "+string(f.Op)+" ("+marks+")")
		for _, val := range f.Vals {
			if n, ok := val.(json.Number); ok {
				if val, err = n.Float64(); err != nil {
					return nil, err
				}
			}
			plan.Args = append(plan.Args, val)
		}
	}

	sel := "SELECT "
	if read.Distinct {
		sel += "DISTINCT "
	}
	plan.Stmt = sel + strings.Join(cols, ", ") + " FROM " + enquote(read.Table.Table)
	if len(where) > 0 {
		plan.Stmt += " WHERE " + strings.Join(where, " AND ")
	}
	if d.skipOrder && len(read.OrderBy) > 0 {
		plan.Complete = false
	} else if len(read.OrderBy) > 0 {
		terms := make([]string, len(read.OrderBy))
		for i, term := range read.OrderBy {
			// Without the table, SQLite sorts on a result column of that name.
			terms[i] = enquote(read.Table.Table) + "." + enquote(term.Col)
			if term.Desc {
				terms[i] += " DESC"
			}
		}
		plan.Stmt += " ORDER BY " + strings.Join(terms, ", ")
	}
	if len(plan.Applied) == len(read.Filters) && (read.Limit >= 0 || read.Offset > 0) {
		plan.Stmt += " LIMIT ? OFFSET ?"
		plan.Args = append(plan.Args, read.Limit, read.Offset)
	}
	plan.SQL = plan.Stmt
	return plan, nil
}

// newPlannerContext returns a query context whose active source, @pl, is the
// Sakila SQLite database with the driver drvr. It also has sakila.SL3.
func newPlannerContext(t *testing.T, drvr *plannerDriver) (*testh.Helper, *libsq.QueryContext) {
	t.Helper()
	return newPlannerContextWithEngine(t, drvr, sqlite3.ScratchEngine{})
}

// newPlannerContextWithEngine is newPlannerContext, with engine for the scratch
// databases.
func newPlannerContextWithEngine(t *testing.T, drvr *plannerDriver, engine driver.ScratchEngine) (
	*testh.Helper, *libsq.QueryContext,
) {
	t.Helper()
	th := testh.New(t, testh.OptReadOnly())
	sl3 := &sqlite3.Provider{Log: th.Log()}
	impl, err := sl3.DriverFor(drivertype.SQLite)
	require.NoError(t, err)
	drvr.SQLDriver = impl.(driver.SQLDriver)

	reg := driver.NewRegistry(th.Log())
	reg.AddProvider(drivertype.SQLite, sl3)
	reg.AddProvider(drivertype.DuckDB, th.Registry().ProviderFor(drivertype.DuckDB))
	reg.AddProvider(plannerType, drvr)
	grips := driver.NewGrips(reg, th.Files(), secret.NewRegistry(),
		driver.ScratchEngines{Ingest: sqlite3.ScratchEngine{}, Join: engine})
	t.Cleanup(func() { require.NoError(t, grips.Close()) })

	src := th.Source(sakila.SL3).Clone()
	src.Handle = "@pl"
	src.Location = location.Parse(plannerType, strings.TrimPrefix(src.Location.Reveal(), "sqlite3://"))
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	require.NoError(t, coll.Add(th.Source(sakila.SL3)))
	_, err = coll.SetActive(src.Handle, false)
	require.NoError(t, err)
	return th, &libsq.QueryContext{Collection: coll, Grips: grips}
}

// TestTableReadPlanner checks which queries a driver.TableReadPlanner is asked
// to execute itself, and which are staged: executed on the scratch database,
// over the rows of its reads. The result must be the same either way, and the
// same as SQLite's.
func TestTableReadPlanner(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		in   string
		args map[string]any

		// want is the SQL of the query, on the source or the scratch database.
		want string

		// wantReads holds the SQL of the reads of a staged query.
		wantReads []string
		drvr      plannerDriver
		skipExec  bool
	}{
		{
			name: "table",
			in:   `.category`,
			want: `SELECT * FROM "category"`,
		},
		{
			name: "every-part-of-a-read",
			in: `.film_actor | where(.film_id > 10 && 20 >= .film_id) ` +
				`| .actor_id:a, .film_id | order_by(.film_id-, .a) | .[2:5]`,
			want: `SELECT "actor_id" AS "a", "film_id" FROM "film_actor" WHERE "film_id" > (?) AND "film_id" <= (?) ` +
				`ORDER BY "film_actor"."film_id" DESC, "film_actor"."actor_id" LIMIT ? OFFSET ?`,
		},
		{
			name: "or-chain-is-in",
			in:   `.actor | where(.first_name == "NICK" && (.actor_id == 2 || .actor_id == $id)) | count:n`,
			args: map[string]any{"id": "44"},
			want: `SELECT count(*) AS "n" FROM "actor" WHERE "first_name" = (?) AND "actor_id" IN (?, ?)`,
		},
		{
			// The order_by follows the projection, so its name is the alias.
			name: "order-by-alias-that-shadows-a-column",
			in:   `.actor | .last_name:first_name, .first_name:last_name | order_by(.first_name) | .[0:3]`,
			want: `SELECT "last_name" AS "first_name", "first_name" AS "last_name" FROM "actor" ` +
				`ORDER BY "actor"."last_name" LIMIT ? OFFSET ?`,
		},
		{
			// A comparison with null means IS NULL, so it can't be a filter, on
			// its own or as an operand of ||.
			name: "null-is-not-a-filter",
			in:   `.film | where((.film_id == 1 || .film_id == null) && .original_language_id == null) | .film_id`,
			want: `SELECT "film_id" FROM "film" ` +
				`WHERE ("film_id" = 1 OR "film_id" IS NULL) AND "original_language_id" IS NULL`,
			wantReads: []string{`SELECT "film_id", "original_language_id" FROM "film"`},
		},
		{
			// It can't be a filter, so SQLite executes it. Without the
			// parentheses, no actor matched.
			name:      "string-function-operand",
			in:        `.actor | where(true == startswith(.first_name, "AN")) | .actor_id`,
			want:      `SELECT "actor_id" FROM "actor" WHERE true = (substr("first_name", 1, 2) = 'AN')`,
			wantReads: []string{`SELECT "actor_id", "first_name" FROM "actor"`},
		},
		{
			name: "null-arg-is-not-a-filter",
			in:   `.film | where((.film_id == 1 || .film_id == $v) && $v == .original_language_id) | .film_id`,
			args: map[string]any{"v": nil},
			want: `SELECT "film_id" FROM "film" ` +
				`WHERE ("film_id" = 1 OR "film_id" IS NULL) AND "original_language_id" IS NULL`,
			wantReads: []string{`SELECT "film_id", "original_language_id" FROM "film"`},
		},
		{
			name: "number-arg-is-a-filter",
			in:   `.actor | where($id == .actor_id) | .first_name`,
			args: map[string]any{"id": json.Number("44")},
			want: `SELECT "first_name" FROM "actor" WHERE "actor_id" = (?)`,
		},
		{
			// The term that the read applies isn't evaluated again. The limit
			// would drop rows if it applied before the other term.
			name:      "filter-not-applied",
			in:        `.film_actor | where(.actor_id == 1 && .film_id > 100) | .[0:5]`,
			drvr:      plannerDriver{skipFilters: []string{"film_id"}},
			want:      `SELECT * FROM "film_actor" WHERE "film_id" > 100 LIMIT 5 OFFSET 0`,
			wantReads: []string{`SELECT * FROM "film_actor" WHERE "actor_id" = (?)`},
		},
		{
			name:      "order-not-applied",
			in:        `.actor | where(.actor_id < 50) | order_by(.last_name, .actor_id) | .[0:5] | .last_name`,
			drvr:      plannerDriver{skipOrder: true},
			want:      `SELECT "last_name" FROM "actor" ORDER BY "last_name", "actor_id" LIMIT 5 OFFSET 0`,
			wantReads: []string{`SELECT "actor_id", "last_name" FROM "actor" WHERE "actor_id" < (?)`},
		},
		{
			// A limit applies after the skipped rows are read.
			name:      "expression-with-range",
			in:        `.actor | .actor_id + 1:n | .[2:4]`,
			want:      `SELECT "actor_id"+1 AS "n" FROM "actor" LIMIT 2 OFFSET 2`,
			wantReads: []string{`SELECT "actor_id" FROM "actor" LIMIT ? OFFSET ?`},
		},
		{
			// The one row of the count is limited, and not the rows counted.
			name:      "count-with-range",
			in:        `.actor | count | .[0:1]`,
			want:      `SELECT count(*) AS "count" FROM "actor" LIMIT 1 OFFSET 0`,
			wantReads: []string{`SELECT 1 FROM "actor"`},
		},
		{
			// A limit of zero applies to the read, whatever is done with its rows.
			name:      "no-rows-of-a-count",
			in:        `.actor | count | .[0:0]`,
			want:      `SELECT count(*) AS "count" FROM "actor" LIMIT 0 OFFSET 0`,
			wantReads: []string{`SELECT 1 FROM "actor" LIMIT ? OFFSET ?`},
			skipExec:  true, // There are no records to compare.
		},
		{
			name: "no-rows-of-a-join",
			in:   `.actor:a | join(.film_actor:fa, .actor_id) | .first_name | order_by(.first_name) | .[0:0]`,
			wantReads: []string{
				`SELECT "actor_id", "first_name" FROM "actor" LIMIT ? OFFSET ?`,
				`SELECT "actor_id" FROM "film_actor" LIMIT ? OFFSET ?`,
			},
			skipExec: true,
		},
		{
			// The count has a row, though the rows that it counts are none.
			name:      "count-of-no-rows",
			in:        `.actor | .[0:0] | count`,
			wantReads: []string{`SELECT 1 FROM "actor" LIMIT ? OFFSET ?`},
		},
		{
			// Only one of the tables has a film_id. Both have an actor_id.
			name: "join-filters",
			in: `.actor:a | join(.film_actor:fa, .actor_id) | where(.a.actor_id == 1 && .fa.film_id > 900 && .film_id < 980) ` +
				`| .first_name, .fa.film_id`,
			want: `SELECT "first_name", "fa"."film_id" FROM "a" INNER JOIN "fa" ON "a"."actor_id" = "fa"."actor_id"`,
			wantReads: []string{
				`SELECT "actor_id", "first_name" FROM "actor" WHERE "actor_id" = (?)`,
				`SELECT "actor_id", "film_id" FROM "film_actor" WHERE "film_id" > (?) AND "film_id" < (?)`,
			},
		},
		{
			// Filtering the read of address would pad more customers with NULLs.
			name: "outer-join-filters-only-the-kept-side",
			in: `.customer:c | left_join(.address:a, .address_id) | where(.c.customer_id < 5 && .a.city_id > 300) ` +
				`| .c.customer_id, .a.city_id`,
			want: `SELECT "c"."customer_id", "a"."city_id" FROM "c" LEFT JOIN "a" ON "c"."address_id" = "a"."address_id" ` +
				`WHERE "a"."city_id" > 300`,
			wantReads: []string{
				`SELECT "customer_id", "address_id" FROM "customer" WHERE "customer_id" < (?)`,
				`SELECT "address_id", "city_id" FROM "address"`,
			},
		},
		{
			// The joined table isn't the five rows of the subquery.
			name: "join-table-inside-subquery",
			in:   `.actor | where(.actor_id < 6) | .[0:5] | join(.actor, .last_name) | .actor.actor_id | count`,
			wantReads: []string{
				`SELECT "last_name" FROM "actor" WHERE "actor_id" < (?) LIMIT ? OFFSET ?`,
				`SELECT "last_name" FROM "actor"`,
			},
		},
		{
			// SQLite holds the time in another format than the query's, and
			// compares the text. The read applies neither filter.
			name: "operand-in-the-form-of-a-record",
			in:   `.actor | where(.last_update != $t && .last_update < "2020-06-11T02:50:54Z") | .actor_id | .[0:1]`,
			args: map[string]any{"t": "2020-02-15T06:59:28Z"},
			drvr: plannerDriver{skipFilters: []string{"last_update"}},
			want: `SELECT "actor_id" FROM "actor" WHERE "last_update" != '2020-02-15 06:59:28+00:00' ` +
				`AND "last_update" < '2020-06-11 02:50:54+00:00' LIMIT 1 OFFSET 0`,
			wantReads: []string{`SELECT "actor_id", "last_update" FROM "actor"`},
		},
		{
			// The where clause names the other source's column, and not the alias.
			name: "cross-source-join",
			in: `.actor:a | join(@sakila_sl3.film_actor:f, .actor_id) | where(.film_id == 1 && .first_name == "PENELOPE") ` +
				`| .a.actor_id:film_id, .f.film_id:n`,
			want: `SELECT "a"."actor_id" AS "film_id", "f"."film_id" AS "n" ` +
				`FROM "a" INNER JOIN "f" ON "a"."actor_id" = "f"."actor_id" WHERE "film_id" = 1`,
			wantReads: []string{`SELECT "actor_id" FROM "actor" WHERE "first_name" = (?)`},
		},
		{
			// The names lead to the same column: through a subquery that renames
			// it, and as an alias in a having.
			name: "operand-through-aliases",
			in: `.actor | where(.actor_id < 3) | .actor_id, .last_update:u | unique | .u:t, count:n ` +
				`| group_by(.t) | having(.t == "2006-02-15T04:34:33Z")`,
			want: `SELECT "u" AS "t", count(*) AS "n" FROM (SELECT DISTINCT "actor_id", "last_update" AS "u" ` +
				`FROM "actor") "actor" GROUP BY "actor"."u" HAVING "actor"."u" = '2006-02-15 04:34:33+00:00'`,
			wantReads: []string{`SELECT "actor_id", "last_update" FROM "actor" WHERE "actor_id" < (?)`},
			skipExec:  true, // The time in the fixture isn't in the form that Operand returns.
		},
		{
			name: "having-with-an-alias-in-a-function",
			in:   `.actor | .last_name:ln, count:n | group_by(.ln) | having(_length(.ln) > 9 && _abs(.n) > 1) | order_by(.ln)`,
			want: `SELECT "last_name" AS "ln", count(*) AS "n" FROM "actor" GROUP BY "ln" ` +
				`HAVING length("ln") > 9 AND abs("n") > 1 ORDER BY "ln"`,
			wantReads: []string{`SELECT "last_name" FROM "actor"`},
		},
		{
			// The aggregate needs only one of the columns of the rows in range.
			name:      "range-then-aggregate",
			in:        `.actor | where(.actor_id < 9) | .[0:20] | sum(.actor_id):n`,
			wantReads: []string{`SELECT "actor_id" FROM "actor" WHERE "actor_id" < (?) LIMIT ? OFFSET ?`},
		},
		{
			name:      "filter-on-the-alias-of-a-group-key",
			in:        `.actor | .actor_id:k, count:n | where(.k == 1) | group_by(.k)`,
			wantReads: []string{`SELECT "actor_id" FROM "actor" WHERE "actor_id" = (?)`},
		},
		{
			// The alias isn't the column that the where clause names.
			name: "filter-on-a-column-that-an-alias-shadows",
			in:   `.actor | where(.actor_id == 3) | .first_name:actor_id`,
			want: `SELECT "first_name" AS "actor_id" FROM "actor" WHERE "actor_id" = (?)`,
		},
		{
			// CQL would sort by the last of the terms.
			name: "repeated-order-by",
			in:   `.actor | .actor_id:id | order_by(.id-, .actor_id) | .[0:3]`,
			want: `SELECT "actor_id" AS "id" FROM "actor" ORDER BY "actor"."actor_id" DESC LIMIT ? OFFSET ?`,
		},
		{
			// A name that sq gives a repeated column.
			name: "suffixed-name-in-outer-query",
			in:   `.actor | .actor_id, .actor_id | unique | .actor_id_1 | order_by(.actor_id_1) | .[0:3]`,
			wantReads: []string{
				`SELECT "actor_id" FROM "actor"`,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th, qc := newPlannerContext(t, &tc.drvr)
			qc.Args = tc.args

			res, err := libsq.SLQ2SQL(th.Context, qc, tc.in)
			require.NoError(t, err)
			if tc.want != "" {
				require.Equal(t, tc.want, res.SQL)
			}
			if tc.wantReads == nil {
				require.Equal(t, "@pl", res.Target)
			} else {
				var reads []string
				for _, read := range res.Reads {
					require.Equal(t, "@pl", read.Source)
					reads = append(reads, read.SQL)
				}
				require.Equal(t, tc.wantReads, reads)
			}
			if !tc.skipExec {
				requireSameAsSQLite(t, th, qc, tc.in)
			}
		})
	}
}

// TestTableReadPlanner_schema checks that the planner is given the source's
// schema override, which is Cassandra's keyspace, with the name of each table,
// and that the scratch database's query doesn't have it.
func TestTableReadPlanner_schema(t *testing.T) {
	t.Parallel()
	for _, query := range []string{
		`@pl.actor`,
		`@pl.actor | join(.film_actor, .actor_id) | .first_name | .[0:3]`,
		`@pl.actor | .[0:3] | join(.actor, .actor_id) | .actor.actor_id`,
		`@pl.actor:a | join(@sakila_sl3.actor, .actor_id) | .a.first_name | .[0:3]`,
	} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			drvr := &plannerDriver{}
			th, qc := newPlannerContext(t, drvr)
			src, err := qc.Collection.Get("@pl")
			require.NoError(t, err)
			src.Schema = "ks"

			res, err := libsq.SLQ2SQL(th.Context, qc, query)
			require.NoError(t, err)
			require.NotContains(t, res.SQL, "ks")
			require.NotEmpty(t, drvr.tbls)
			for _, tbl := range drvr.tbls {
				require.Equal(t, "ks", tbl.Schema, tbl)
			}
		})
	}
}

// requireSameAsSQLite requires that query returns the same records from the
// planner source of qc as from SQLite.
func requireSameAsSQLite(t *testing.T, th *testh.Helper, qc *libsq.QueryContext, query string) {
	t.Helper()
	got, err := th.QuerySLQWithContext(query, qc)
	require.NoError(t, err)

	coll := th.NewCollection(sakila.SL3)
	_, err = coll.SetActive(sakila.SL3, false)
	require.NoError(t, err)
	want, err := th.QuerySLQWithContext(query, &libsq.QueryContext{Collection: coll, Grips: th.Grips(), Args: qc.Args})
	require.NoError(t, err)

	require.NotEmpty(t, want.Recs)
	require.Equal(t, want.RecMeta.MungedNames(), got.RecMeta.MungedNames())
	require.Equal(t, want.Recs, got.Recs)
}

// TestTableReadPlanner_aggregateKind checks that the min or max of a column has
// the kind that the planner reports for the column.
func TestTableReadPlanner_aggregateKind(t *testing.T) {
	t.Parallel()
	th, qc := newPlannerContext(t, &plannerDriver{
		kinds: map[string]kind.Kind{"last_update": kind.Datetime, "actor_id": kind.Int},
	})
	for _, query := range []string{
		"@pl.actor | max(.last_update), min(.actor_id), max(.first_name)",
		"@pl.actor | max(.last_update):m, min(.actor_id):n, max(.first_name):f | .[0:1] | .m, .n, .f",
	} {
		sink, err := th.QuerySLQWithContext(query, qc)
		require.NoError(t, err, query)
		require.Equal(t, []kind.Kind{kind.Datetime, kind.Int, kind.Text}, sink.RecMeta.Kinds(), query)
		require.IsType(t, time.Time{}, sink.Recs[0][0], query)
	}
}

// TestTableReadPlanner_argInvalid checks that the planner isn't given a value
// that libsq.QueryContext.Args doesn't allow.
func TestTableReadPlanner_argInvalid(t *testing.T) {
	t.Parallel()
	for _, val := range []any{json.Number("01"), json.Number("1 OR 1=1"), 1} {
		drvr := &plannerDriver{}
		_, qc := newPlannerContext(t, drvr)
		qc.Args = map[string]any{"v": val}
		_, err := libsq.SLQ2SQL(t.Context(), qc, `.actor | where(.actor_id == $v) | .actor_id`)
		require.ErrorContains(t, err, "query variable $v", "%T: %v", val, val)
	}
}

// TestTableReadPlanner_errors checks that a query that can't be right fails.
func TestTableReadPlanner_errors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in      string
		wantErr string
		drvr    plannerDriver
	}{
		// SQLite would read "nope" as a string literal.
		{in: `.actor | .nope + 1`, wantErr: `column {nope} not found in {@pl.actor}`},
		{in: `.actor | unique | order_by(.nope)`, wantErr: `column {nope} not found in {@pl.actor}`},
		{
			in:      `.actor | join(.film_actor, .actor_id) | .nope`,
			wantErr: `column {nope} not found in {@pl.actor, @pl.film_actor}`,
		},
		{in: `.actor | .first_name:x, .x:y, 1:n`, wantErr: `column {x} not found in {@pl.actor}`},
		{in: `.actor | .FIRST_NAME, 1:n`, wantErr: `column {FIRST_NAME} not found in {@pl.actor}`},
		{in: `.actor | .actor_id, .actor_id, count:n | group_by(.actor_id_1)`, wantErr: `column {actor_id_1} not found`},
		{in: `.actor | .actor_id | where(.ACTOR_ID == 1)`, wantErr: `column {ACTOR_ID} not found`},
		// SQLite would filter on the table's actor_id.
		{in: `.actor | .first_name:ACTOR_ID | where(.ACTOR_ID == "NICK")`, wantErr: `column {ACTOR_ID} not found`},
		{in: `.actor | .[0:50] | where(.ACTOR_ID == "NICK") | .first_name:ACTOR_ID`, wantErr: `column {ACTOR_ID} not found`},
		{in: `.actor | unique | group_by(.ACTOR_ID) | .first_name:ACTOR_ID, count`, wantErr: `column {ACTOR_ID} not found`},
		{
			in:      `.actor | unique | .actor_id, .first_name:ACTOR_ID | group_by(.actor_id) | having(_length(.ACTOR_ID) == 1)`,
			wantErr: `column {ACTOR_ID} not found`,
		},
		// SQLite would filter on x.
		{in: `.actor | .first_name:x, .last_name:X | where(.X == "WAHLBERG")`, wantErr: `column {X} not found`},
		{in: `.actor | .actor_id | order_by(.ACTOR.actor_id)`, wantErr: `column {ACTOR.actor_id} not found`},
		{in: `.actor | where(.actor_id == $nope)`, wantErr: `no --arg or --argjson value found for query variable $nope`},
		{
			in:      `.actor | .first_name, .actor_id + 1:n | order_by(.first_name)`,
			drvr:    plannerDriver{unordered: "first_name"},
			wantErr: `column {first_name}: the scratch database (sqlite3) doesn't order its values as the source does`,
		},
		{
			in:      `.actor | .first_name:n | .[0:5] | order_by(.first_name)`,
			drvr:    plannerDriver{unordered: "first_name"},
			wantErr: `column {first_name}: the scratch database (sqlite3) doesn't order its values as the source does`,
		},
		{
			in:      `.actor | max(.first_name)`,
			drvr:    plannerDriver{unordered: "first_name"},
			wantErr: `column {first_name}: the scratch database (sqlite3) doesn't order its values as the source does`,
		},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			t.Parallel()
			th, qc := newPlannerContext(t, &tc.drvr)
			_, err := th.QuerySLQWithContext(tc.in, qc)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// yearEngine is the SQLite scratch engine, except that a kind.Datetime column
// can't hold a time in notHeld.
type yearEngine struct {
	sqlite3.ScratchEngine
	notHeld int
}

// Holds implements driver.ScratchEngine.
func (e yearEngine) Holds(knd kind.Kind, val any) bool {
	tm, ok := val.(time.Time)
	return !ok || knd != kind.Datetime || tm.Year() != e.notHeld
}

// TestTableReadPlanner_notHeld checks that a query fails if the scratch database
// can't hold a value that it reads, or that it compares a column with, given the
// column's kind.
func TestTableReadPlanner_notHeld(t *testing.T) {
	t.Parallel()

	const query = `.actor | where(.last_update != "2001-02-03T04:05:06Z") | .actor_id + 1, .last_update`
	testCases := []struct {
		name    string
		wantErr string
		notHeld int
	}{
		{name: "held", notHeld: 1999},
		{
			name: "record", notHeld: 2006,
			wantErr: "@pl: column {last_update}: the scratch database (sqlite3) can't hold 2006-",
		},
		{
			name: "operand", notHeld: 2001,
			wantErr: "column {last_update}: the scratch database (sqlite3) can't exactly hold the value to compare it with",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			drvr := &plannerDriver{
				kinds:       map[string]kind.Kind{"last_update": kind.Datetime},
				skipFilters: []string{"last_update"},
			}
			th, qc := newPlannerContextWithEngine(t, drvr, yearEngine{notHeld: tc.notHeld})
			sink, err := th.QuerySLQWithContext(query, qc)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, sink.Recs, sakila.TblActorCount)
		})
	}
}

// TestTableReadPlanner_noTable checks that a query without a table executes on
// the scratch database, and that schema() is still the source's.
func TestTableReadPlanner_noTable(t *testing.T) {
	t.Parallel()
	th, qc := newPlannerContext(t, &plannerDriver{})
	sink, err := th.QuerySLQWithContext(`1 + 2:n, schema():s`, qc)
	require.NoError(t, err)
	require.Equal(t, []any{int64(3), "pl_schema"}, []any(sink.Recs[0]))

	res, err := libsq.SLQ2SQL(th.Context, qc, `schema():s`)
	require.NoError(t, err)
	require.Equal(t, `SELECT 'pl_schema' AS "s"`, res.SQL)
	require.Equal(t, []string{"@pl"}, res.Inputs)
}
