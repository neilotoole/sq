package libsq_test

import (
	"context"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/oracle/orshared"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestOracleGroupInputs checks how Oracle binds a group key when a
// projected alias could hide an input column (#1913).
func TestOracleGroupInputs(t *testing.T) {
	t.Run("having distinguishes aliases by case", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		query := src.Handle + ".payment | count:staff_id, max(.payment_id):STAFF_ID | group_by(.staff_id)"
		for _, tc := range []struct{ filter, count string }{
			{".staff_id > 8000", "8057"},
			{".STAFF_ID > 16046", "7992"},
		} {
			sink, err := th.QuerySLQ(query+" | having("+tc.filter+")", nil)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1, tc.filter)
			assertSinkCellString(0, 0, tc.count)(t, sink)
		}
	})

	t.Run("known grouped column precedes colliding aliases", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		query := src.Handle + ".payment | max(.staff_id):STAFF_ID, count:staff_id" +
			" | group_by(.staff_id) | having(.staff_id == 2)"
		sink, err := th.QuerySLQ(query, nil)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 1)
		assertSinkCellString(0, 1, "7992")(t, sink)
	})

	t.Run("exact group key spelling distinguishes join inputs", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		query := src.Handle + ".payment | join(.customer, .payment.customer_id == .customer.customer_id)" +
			" | count:n | group_by(.payment.customer_id, .customer.CUSTOMER_ID) | having(.customer_id == 2)"
		sink, err := th.QuerySLQ(query, nil)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 1)
		assertSinkCellString(0, 0, "27")(t, sink)
	})

	t.Run("preview preserves ambiguous join key", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		qc := &libsq.QueryContext{Collection: th.NewCollection(sakila.Ora), Grips: th.Grips()}
		query := src.Handle + ".payment | join(.customer, .payment.customer_id == .customer.customer_id)" +
			" | 1:customer_id, count:n | group_by(.customer_id)"
		preview, err := libsq.SLQ2SQL(th.Context, qc, query)
		require.NoError(t, err)
		require.Contains(t, preview.SQL, `GROUP BY "CUSTOMER_ID"`)
		_, err = execSLQ(th, qc, query)
		require.ErrorContains(t, err, "ORA-00918")
	})

	t.Run("session state after setup", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		db := th.OpenDB(src)
		db.SetMaxOpenConns(1)
		ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
		defer cancel()
		th.Context = ctx
		// PDBADMIN has no payment table. ALTER SESSION survives rollback.
		const (
			group = ".payment | .customer_id:cid, count:n | group_by(.cid)"
			reset = "ALTER SESSION SET CURRENT_SCHEMA = SAKILA"
		)
		for _, tc := range []struct {
			name, query, post, wantErr string
			tx                         []string
		}{
			{"binding", group, reset, "ORA-00942", nil},
			{"binding in transaction", group, reset, "ORA-00942", []string{"SELECT 1 FROM DUAL"}},
			{"execution", ".payment | count", reset, "ORA-00942", nil},
			{"cleanup", ".dual | count", "INVALID RESET", "ORA-00900", nil},
			{"success without reset", ".dual | count", "", "", nil},
			{"success with reset", ".dual | count", reset, "", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				qc := &libsq.QueryContext{
					Collection:   th.NewCollection(sakila.Ora),
					Grips:        th.Grips(),
					TxStmts:      tc.tx,
					PreExecStmts: []string{"ALTER SESSION SET CURRENT_SCHEMA = PDBADMIN"},
				}
				if tc.post != "" {
					qc.PostExecStmts = []string{tc.post}
				}
				_, err := execSLQ(th, qc, src.Handle+tc.query)
				if tc.wantErr == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, tc.wantErr)
				}
				var schema string
				err = db.QueryRowContext(ctx, "SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL").Scan(&schema)
				require.NoError(t, err)
				require.Equal(t, "SAKILA", schema)
			})
		}
	})

	t.Run("input hidden by a constant", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		sink, err := th.QuerySLQ(src.Handle+".payment | 1:staff_id, count:n | group_by(.staff_id) | order_by(.n)", nil)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 2)
		assertSinkCellString(0, 1, "7992")(t, sink)
		assertSinkCellString(1, 1, "8057")(t, sink)
	})

	t.Run("having filters the grouped input", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		for _, grouping := range []string{
			"0:staff_id, count:n | group_by(.staff_id)",
			".staff_id-10:staff_id, count:n | group_by(.staff_id)",
			"count:staff_id, count:n | group_by(.staff_id)",
			".staff_id:k, count:staff_id | group_by(.k)",
		} {
			query := src.Handle + ".payment | " + grouping + " | having(.staff_id == 2)"
			sink, err := th.QuerySLQ(query, nil)
			require.NoError(t, err, query)
			require.Len(t, sink.Recs, 1, query)
			assertSinkCellString(0, 1, "7992")(t, sink)
		}
	})

	t.Run("having matches rendered group keys", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		for _, key := range []string{".STAFF_ID", ".payment.Staff_Id", "_rollup(.staff_id)", "_cube(.STAFF_ID)"} {
			t.Run(key, func(t *testing.T) {
				query := src.Handle + ".payment | count:staff_id, count:n | group_by(" + key +
					") | having(.staff_id == 2)"
				sink, err := th.QuerySLQ(query, nil)
				require.NoError(t, err)
				require.Len(t, sink.Recs, 1)
				assertSinkCellString(0, 1, "7992")(t, sink)
			})
		}
	})

	t.Run("scalar function does not group its argument", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		sink, err := th.QuerySLQ(src.Handle+".payment | count:staff_id"+
			" | group_by(_floor(.staff_id)) | having(.staff_id > 8000)", nil)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 1)
		assertSinkCellString(0, 0, "8057")(t, sink)
	})

	t.Run("neither side of a join wins an ambiguous name", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		qc := &libsq.QueryContext{Collection: th.NewCollection(sakila.Ora), Grips: th.Grips()}
		query := src.Handle + ".payment | join(.customer, .payment.customer_id == .customer.customer_id)" +
			" | count:customer_id | group_by(.payment.customer_id, .customer.CUSTOMER_ID)" +
			" | having(.customer_id == 2)"
		preview, err := libsq.SLQ2SQL(th.Context, qc, query)
		require.NoError(t, err)
		require.Contains(t, preview.SQL, `HAVING "CUSTOMER_ID" = 2`)
	})

	t.Run("known input", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		sink, err := th.QuerySLQ(src.Handle+".payment | .amount:raw_amount, _floor(.amount):amount, count:n"+
			" | group_by(.amount) | order_by(.raw_amount) | .[0:2]", nil)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 2)
		require.NotEqual(t, sink.Recs[0][0], sink.Recs[1][0])
		assertSinkCellString(0, 1, "0")(t, sink)
		assertSinkCellString(1, 1, "0")(t, sink)
	})

	t.Run("having uses the projected count", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		sink, err := th.QuerySLQ(src.Handle+".payment | .staff_id, count(.customer_id):customer_id"+
			" | group_by(.staff_id) | having(.customer_id > 8000)", nil)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 1)
		assertSinkCellString(0, 1, "8057")(t, sink)
	})

	t.Run("invisible and quoted inputs", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		tbl := stringz.UniqTableName("group_inputs")
		th.ExecSQL(src, "CREATE TABLE "+tbl+` ("x" NUMBER, g NUMBER INVISIBLE)`)
		t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })
		th.ExecSQL(src, "INSERT INTO "+tbl+` ("x", g) SELECT 1, 1 FROM DUAL UNION ALL SELECT 2, 2 FROM DUAL`)
		// G binds even though SELECT * omits it. X doesn't bind to "x".
		for _, tc := range []struct {
			name   string
			groups int
		}{{"g", 2}, {"x", 1}} {
			t.Run(tc.name, func(t *testing.T) {
				query := src.Handle + "." + tbl + " | group_by(." + tc.name + ") | 1:" + tc.name + ", count:n"
				sink, err := th.QuerySLQ(query, nil)
				require.NoError(t, err)
				require.Len(t, sink.Recs, tc.groups)
			})
		}
	})

	t.Run("validation precedes setup", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		qc := &libsq.QueryContext{
			Collection: th.NewCollection(sakila.Ora),
			Grips:      th.Grips(),
			// If setup runs, its error will mask the missing argument.
			PreExecStmts: []string{"INVALID SETUP STATEMENT"},
		}
		_, err := execSLQ(th, qc, src.Handle+".payment | 1:staff_id, count:n"+
			" | group_by(.staff_id) | having(.n > $missing)")
		require.ErrorContains(t, err, "no --arg value found for query variable $missing")
	})

	t.Run("preview and execute with view setup", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.Ora)
		// A separate lookup on the pool would wait for the connection
		// already held by the query.
		db := th.OpenDB(src)
		db.SetMaxOpenConns(1)
		ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
		defer cancel()
		th.Context = ctx
		view := stringz.UniqTableName("group_view")
		t.Cleanup(func() {
			cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
			defer stop()
			_, err := db.ExecContext(cleanupCtx, "DROP VIEW "+view)
			if !orshared.IsErrTableNotExist(err) {
				require.NoError(t, err)
			}
		})
		qc := &libsq.QueryContext{
			Collection:   th.NewCollection(sakila.Ora),
			Grips:        th.Grips(),
			PreExecStmts: []string{"CREATE OR REPLACE VIEW " + view + " AS SELECT actor_id AS g FROM actor"},
		}
		query := src.Handle + "." + view + " | group_by(.g) | 1:g, count:n"
		preview, err := libsq.SLQ2SQL(th.Context, qc, query)
		require.NoError(t, err)
		require.Contains(t, preview.SQL, `GROUP BY "G"`)

		// Preview must not create the view. Execution without setup must
		// still report the missing view.
		withoutSetup := *qc
		withoutSetup.PreExecStmts = nil
		preview, err = libsq.SLQ2SQL(th.Context, &withoutSetup, query)
		require.NoError(t, err)
		require.Contains(t, preview.SQL, `GROUP BY "G"`)
		_, err = execSLQ(th, &withoutSetup, query)
		require.Error(t, err)
		require.True(t, orshared.IsErrTableNotExist(err), "%v", err)

		sink, err := execSLQ(th, qc, query)
		require.NoError(t, err)
		require.Len(t, sink.Recs, sakila.TblActorCount)

		// A preview with setup must not bind to a stale view definition.
		th.ExecSQL(src, "CREATE OR REPLACE VIEW "+view+" AS SELECT actor_id FROM actor")
		preview, err = libsq.SLQ2SQL(th.Context, qc, query)
		require.NoError(t, err)
		require.Contains(t, preview.SQL, `GROUP BY "G"`)
		preview, err = libsq.SLQ2SQL(th.Context, &withoutSetup, query)
		require.NoError(t, err)
		require.NotContains(t, preview.SQL, "GROUP BY")
		sink, err = execSLQ(th, qc, query)
		require.NoError(t, err)
		require.Len(t, sink.Recs, sakila.TblActorCount)
	})
}

//nolint:exhaustive,lll
func TestQuery_groupby(t *testing.T) {
	testCases := []queryTestCase{
		{
			name:    "group_by/single-term",
			in:      `@sakila | .payment | .customer_id, sum(.amount) | group_by(.customer_id)`,
			wantSQL: `SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.MySQL:      "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.MSSQL:      `SELECT "customer_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.ClickHouse: "SELECT `customer_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Databricks: "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID"`,
			},
			wantRecCount: 599,
		},
		{
			name:    "alias-gb",
			in:      `@sakila | .payment | .customer_id, sum(.amount) | gb(.customer_id)`,
			wantSQL: `SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.MySQL:      "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.MSSQL:      `SELECT "customer_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"`,
				drivertype.ClickHouse: "SELECT `customer_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Databricks: "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID"`,
			},
			wantRecCount: 599,
		},
		{
			name:    "group_by/multiple_terms",
			in:      `@sakila | .payment | .customer_id, .staff_id, sum(.amount) | group_by(.customer_id, .staff_id)`,
			wantSQL: `SELECT "customer_id", "staff_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id", "staff_id"`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", "staff_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id", "staff_id"`,
				drivertype.MySQL:      "SELECT `customer_id`, `staff_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`, `staff_id`",
				drivertype.MSSQL:      `SELECT "customer_id", "staff_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id", "staff_id"`,
				drivertype.ClickHouse: "SELECT `customer_id`, `staff_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`, `staff_id`",
				drivertype.Databricks: "SELECT `customer_id`, `staff_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id`, `staff_id`",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", "STAFF_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID", "STAFF_ID"`,
			},
			wantRecCount: 1198,
		},
		{
			name:         "group_by/with_func/sqlite",
			in:           `@sakila | .payment | _date("month", .payment_date):month, count(.payment_id):count | group_by(_date("month", .payment_date))`,
			wantSQL:      `SELECT date('month', "payment_date") AS "month", count("payment_id") AS "count" FROM "payment" GROUP BY date('month', "payment_date")`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 1,
		},
		{
			name:    "group_by/having",
			in:      `@sakila | .payment | .customer_id, sum(.amount) | group_by(.customer_id) | having(sum(.amount) > 100)`,
			wantSQL: `SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id" HAVING sum("amount") > 100`,
			override: driverMap{
				drivertype.Pg:         `SELECT "customer_id", CAST(sum("amount") AS NUMERIC) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id" HAVING CAST(sum("amount") AS NUMERIC) > 100`,
				drivertype.MySQL:      "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(65, 30)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id` HAVING CAST(sum(`amount`) AS DECIMAL(65, 30)) > 100",
				drivertype.MSSQL:      `SELECT "customer_id", sum(CAST("amount" AS DECIMAL(38, 6))) AS "sum(.amount)" FROM "payment" GROUP BY "customer_id" HAVING sum(CAST("amount" AS DECIMAL(38, 6))) > 100`,
				drivertype.ClickHouse: "SELECT `customer_id`, CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id` HAVING CAST(sum(`amount`) AS Nullable(Decimal(38, 6))) > 100",
				drivertype.Databricks: "SELECT `customer_id`, CAST(sum(`amount`) AS DECIMAL(38, 6)) AS `sum(.amount)` FROM `payment` GROUP BY `customer_id` HAVING CAST(sum(`amount`) AS DECIMAL(38, 6)) > 100",
				drivertype.Oracle:     `SELECT "CUSTOMER_ID", CAST(sum("AMOUNT") AS NUMBER(38, 6)) AS "SUM(.AMOUNT)" FROM "PAYMENT" GROUP BY "CUSTOMER_ID" HAVING CAST(sum("AMOUNT") AS NUMBER(38, 6)) > 100`,
			},
			wantRecCount: 395,
		},
		{
			// Both tables of the join have a customer_id column. The having
			// names the group key without its table: the HAVING names it in
			// full.
			name:    "group_by/having-join-group-key-without-table",
			in:      `@sakila | .payment | join(.customer, .payment.staff_id == .customer.customer_id) | group_by(.customer.customer_id) | having(.customer_id == 2) | .customer.customer_id:k, count:n`,
			wantSQL: `SELECT "customer"."customer_id" AS "k", count(*) AS "n" FROM "payment" INNER JOIN "customer" ON "payment"."staff_id" = "customer"."customer_id" GROUP BY "customer"."customer_id" HAVING "customer"."customer_id" = 2`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `customer`.`customer_id` AS `k`, count(*) AS `n` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` GROUP BY `customer`.`customer_id` HAVING `customer`.`customer_id` = 2",
				drivertype.ClickHouse: "SELECT `customer`.`customer_id` AS `k`, count(*) AS `n` FROM `payment` INNER JOIN `customer` ON `payment`.`staff_id` = `customer`.`customer_id` GROUP BY `customer`.`customer_id` HAVING `customer`.`customer_id` = 2",
				drivertype.Oracle:     `SELECT "CUSTOMER"."CUSTOMER_ID" AS "K", count(*) AS "N" FROM "PAYMENT" INNER JOIN "CUSTOMER" ON "PAYMENT"."STAFF_ID" = "CUSTOMER"."CUSTOMER_ID" GROUP BY "CUSTOMER"."CUSTOMER_ID" HAVING "CUSTOMER"."CUSTOMER_ID" = 2`,
			},
			wantRecCount: 1,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "2"), assertSinkCellString(0, 1, "7992"),
			},
		},
		{
			// The having names the result column x, the count, which differs from
			// X only in case: a database that matches names case-insensitively
			// would filter on X. The HAVING filters on x's expression.
			name:    "group_by/having-case-colliding-alias",
			in:      `@sakila | .payment | group_by(.staff_id, .customer_id) | having(.x > 16) | .staff_id, max(.payment_id):X, count:x, .customer_id | order_by(.customer_id, .staff_id) | .[0:3]`,
			wantSQL: `SELECT "staff_id", max("payment_id") AS "X", count(*) AS "x", "customer_id" FROM "payment" GROUP BY "staff_id", "customer_id" HAVING (count(*)) > 16 ORDER BY "customer_id", "staff_id" LIMIT 3 OFFSET 0`,
			override: driverMap{
				drivertype.MySQL:      "SELECT `staff_id`, max(`payment_id`) AS `X`, count(*) AS `x`, `customer_id` FROM `payment` GROUP BY `staff_id`, `customer_id` HAVING (count(*)) > 16 ORDER BY `customer_id`, `staff_id` LIMIT 3 OFFSET 0",
				drivertype.ClickHouse: "SELECT `staff_id`, max(`payment_id`) AS `X`, count(*) AS `x`, `customer_id` FROM `payment` GROUP BY `staff_id`, `customer_id` HAVING (count(*)) > 16 ORDER BY `customer_id`, `staff_id` LIMIT 3 OFFSET 0",
				drivertype.MSSQL:      `SELECT "staff_id", max("payment_id") AS "X", count(*) AS "x", "customer_id" FROM "payment" GROUP BY "staff_id", "customer_id" HAVING (count(*)) > 16 ORDER BY "customer_id", "staff_id" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
				drivertype.Oracle:     `SELECT "STAFF_ID", max("PAYMENT_ID") AS "X", count(*) AS "X", "CUSTOMER_ID" FROM "PAYMENT" GROUP BY "STAFF_ID", "CUSTOMER_ID" HAVING (count(*)) > 16 ORDER BY "CUSTOMER_ID", "STAFF_ID" OFFSET 0 ROWS FETCH NEXT 3 ROWS ONLY`,
			},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellString(0, 0, "1"), assertSinkCellString(0, 1, "32"), assertSinkCellString(0, 2, "17"), assertSinkCellString(0, 3, "1"),
				assertSinkCellString(1, 0, "1"), assertSinkCellString(1, 1, "142"), assertSinkCellString(1, 2, "17"), assertSinkCellString(1, 3, "5"),
				assertSinkCellString(2, 0, "2"), assertSinkCellString(2, 1, "145"), assertSinkCellString(2, 2, "21"), assertSinkCellString(2, 3, "5"),
			},
		},
		{
			// No result column is named sid, as the group_by writes it. An
			// aggregate has that name in another case, and so does a column
			// that isn't one, which a query can group by. So the name isn't
			// known to be a column of the table, and it's left for the
			// database to bind, as on master. SQLite binds it to the first
			// alias that matches; the other databases reject the query.
			name:         "group_by/name-of-col-alias-and-aggregate-alias-in-other-case",
			in:           `@sakila | .payment | .staff_id:Sid, count:SID | group_by(.sid)`,
			wantSQL:      `SELECT "staff_id" AS "Sid", count(*) AS "SID" FROM "payment" GROUP BY "sid"`,
			onlyFor:      []drivertype.Type{drivertype.SQLite, drivertype.Rqlite},
			wantRecCount: 2,
		},
		{
			// A query can't group by rownum() either, which numbers the
			// groups: customer_id is the table's column, though rownum()
			// takes its name.
			name:         "group_by/name-of-rownum-alias",
			in:           `@sakila | .payment | rownum():customer_id, count:n | group_by(.customer_id) | order_by(.n-) | .[0:2]`,
			wantRecCount: 2,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 1, "46"), assertSinkCellString(1, 1, "45")},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}
