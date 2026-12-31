package libsq_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/oracle/orshared"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestOracleGroupAliasHint(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Ora)
	query := src.Handle + ".payment | .customer_id, count:n | group_by(.customer_id) | "
	var fe *driver.FeatureUnavailableError

	// Repeating the aggregate keeps the filter before the range.
	sink, err := th.QuerySLQ(query+"having(_count(*) > 40) | order_by(.customer_id) | .[0:3] | .customer_id", nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 3)
	for i, id := range []string{"75", "144", "148"} {
		assertSinkCellString(i, 0, id)(t, sink)
	}

	// Project a computed key into a subquery, then group on its column.
	computed := src.Handle + ".payment | .amount + .staff_id:k | .[0:] | .k, count:n | group_by(.k)"
	sink, err = th.QuerySLQ(computed+" | order_by(.k)", nil)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 24)
	assertSinkCellString(0, 1, "15")(t, sink)

	for _, q := range []string{
		query + "having(.missing > 40)",
		src.Handle + ".payment | count:staff_id | group_by(.staff_id) | having(.staff_id > 0 && .staff_id.missing > 10)",
	} {
		_, err = th.QuerySLQ(q, nil)
		require.True(t, orshared.HasErrCode(err, orshared.ErrCodeInvalidIdentifier), "%s: %v", q, err)
		require.NotErrorAs(t, err, &fe, q)
	}

	// An alias renders as its aggregate, which every version accepts.
	sink, err = th.QuerySLQ(query+"having(.n > $limit)", map[string]any{"limit": "40"})
	require.NoError(t, err)
	require.Len(t, sink.Recs, 5)

	if th.DBSemverAtLeast(src.Handle, "v23.0.0") {
		return
	}

	// A known aggregate takes an input column. On 26ai Oracle instead
	// reports a nested aggregate, ORA-00935.
	_, err = th.QuerySLQ(query+"having(sum(.n) > 40)", nil)
	require.True(t, orshared.HasErrCode(err, orshared.ErrCodeInvalidIdentifier))
	require.NotErrorAs(t, err, &fe)

	// Keep the driver error available and don't include bound values. SLQ doesn't
	// match N to the alias n, so the HAVING has the name as it's written.
	version, err := th.Open(src).DBSemver(th.Context)
	require.NoError(t, err)
	_, err = th.QuerySLQ(query+"having(.N > $limit)", map[string]any{"limit": "123456789"})
	require.True(t, orshared.HasErrCode(err, orshared.ErrCodeInvalidIdentifier))
	require.ErrorIs(t, err, errors.ErrUnsupported)
	require.ErrorAs(t, err, &fe)
	require.Equal(t, "Oracle", fe.DBMS)
	require.Equal(t, version, fe.DBSemver)
	require.Equal(t, "v23.0.0", fe.MinDBSemver)
	msg := errz.HumanMessage(err)
	require.Contains(t, msg, src.Handle)
	require.Contains(t, msg, `ORA-00904: "N"`)
	require.Contains(t, msg, "SELECT aliases in HAVING: requires Oracle 23.0.0 or later")
	require.NotContains(t, msg, "123456789")
	require.NotContains(t, err.Error(), "123456789")

	for _, q := range []string{
		query + "having(.N > 40)",
		query + "having(_abs(.n) > 40)",
		src.Handle + `.payment | .customer_id, count:n, "HAVING \"N\" > 40":txt | group_by(.customer_id) | having(.N > 40)`,
		src.Handle + ".payment | 1:g, 2:G, count:n | group_by(.g) | having(.N > 40)",
	} {
		_, err = th.QuerySLQ(q, nil)
		require.ErrorAs(t, err, &fe, q)
		require.Equal(t, "SELECT aliases in HAVING", fe.Feature, q)
	}

	_, err = th.QuerySLQ(src.Handle+".payment | .amount + .staff_id:k, count:n | group_by(.k)", nil)
	require.ErrorAs(t, err, &fe)
	require.Equal(t, "SELECT aliases in GROUP BY", fe.Feature)
	require.NotContains(t, fe.HumanError(), "group_by(")
	require.NotContains(t, fe.HumanError(), "https://")

	// Raw SQL doesn't pass through the SLQ renderer.
	_, err = th.QuerySQL(src, th.OpenDB(src),
		`SELECT customer_id, count(*) AS n FROM payment GROUP BY customer_id HAVING "N" > 40`)
	require.True(t, orshared.HasErrCode(err, orshared.ErrCodeInvalidIdentifier))
	require.NotErrorAs(t, err, &fe)
}

// TestOracleGroupAliasPosition checks the exact occurrence rejected by
// Oracle, including repeated names, subquery renaming and quoted text.
func TestOracleGroupAliasPosition(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Ora)
	current := th.DBSemverAtLeast(src.Handle, "v23.0.0")
	payment := src.Handle + ".payment | "
	for _, tc := range []struct {
		query, clause string
		rows          int
	}{
		{".staff_id:k, count:n | group_by(.staff_id) | having(sum(.k) > 2 && .K > 0)", "HAVING", 2},
		{".staff_id, rownum():rn, count:n | group_by(.staff_id) | having(.N > 1)", "HAVING", 2},
		{"_abs(.staff_id):k, count:n | group_by(.k)", "GROUP BY", 2},
		{"1:k, 2:K, .staff_id | group_by(.K, .staff_id) | .[0:] | .k", "GROUP BY", 2},
		{`.customer_id, count:n, "FROM \"A\"                  AS \"B\"":txt | group_by(.customer_id) | ` +
			"having(.N > 40) | .[0:3] | .customer_id", "HAVING", 3},
	} {
		sink, err := th.QuerySLQ(payment+tc.query, nil)
		if current {
			require.NoError(t, err, tc.query)
			require.Len(t, sink.Recs, tc.rows)
			continue
		}
		var fe *driver.FeatureUnavailableError
		require.True(t, orshared.HasErrCode(err, orshared.ErrCodeInvalidIdentifier), tc.query)
		require.ErrorAs(t, err, &fe, tc.query)
		require.Equal(t, "SELECT aliases in "+tc.clause, fe.Feature)
	}

	for _, q := range []string{
		".amount + .staff_id:k, count:n | group_by(_abs(.k))",
		".customer_id, count:n | group_by(.customer_id) | having(_stddev(.n) > 40)",
	} {
		_, err := th.QuerySLQ(payment+q, nil)
		require.Error(t, err, q)
		if !current {
			require.True(t, orshared.HasErrCode(err, orshared.ErrCodeInvalidIdentifier), q)
		}
		var fe *driver.FeatureUnavailableError
		require.NotErrorAs(t, err, &fe, q)
	}
}

// Newer versions resolve the name but still reject these queries.
func TestOracleGroupAliasInvalid(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Ora)
	current := th.DBSemverAtLeast(src.Handle, "v23.0.0")
	for _, tc := range []struct {
		query string
		code  int
	}{
		{".staff_id, rownum():rn, count:n | group_by(.staff_id) | having(.rn > 1)", 30483},
		{".staff_id, rownum() + 1:rn, count:n | group_by(.staff_id) | having(.rn > 1)", 30483},
		{".amount | .[0:] | count:n | group_by(.n)", 934},
		{".amount | .[0:] | sum(.amount) + 1:n | group_by(.n)", 934},
		{"_stddev(.amount):n | group_by(.n)", 934},
		{"1:g, 2:G | group_by(.g)", 960},
		{"1:g, 2:G, 3:g | group_by(.g)", 960},
		{"1:g, rownum():G | group_by(.g)", 960},
		{".staff_id, count:n, sum(.amount):n | group_by(.staff_id) | having(.N > 40)", 960},
	} {
		q := src.Handle + ".payment | " + tc.query
		wantCode := orshared.ErrCodeInvalidIdentifier
		if current {
			wantCode = tc.code
		}
		_, err := th.QuerySLQ(q, nil)
		require.True(t, orshared.HasErrCode(err, wantCode), "%s: %v", q, err)
		var fe *driver.FeatureUnavailableError
		require.NotErrorAs(t, err, &fe, q)
		require.NotErrorIs(t, err, errors.ErrUnsupported, q)
	}
}

func TestOracleGroupAliasCharset(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Ora).Clone()
	src.Handle = "@win1252"
	u, err := url.Parse(src.Location.Reveal())
	require.NoError(t, err)
	params := u.Query()
	params.Set("CHARSET", "WE8MSWIN1252")
	u.RawQuery = params.Encode()
	src.Location = src.Location.WithText(u.String())
	th.Add(src)

	// The prefix is 20 bytes shorter on the wire. Oracle's offset for
	// MISSING lands on STAFF_ID in the UTF-8 SQL.
	prefix := strings.Repeat("\u00c3\u00a9", 10)
	q := src.Handle + `.payment | count:staff_id, "` + prefix + `":txt | group_by(.staff_id) | ` +
		"having(.staff_id > 10 && .missing > 10)"
	_, err = th.QuerySLQ(q, nil)
	require.True(t, orshared.HasErrCode(err, orshared.ErrCodeInvalidIdentifier), "%v", err)
	require.ErrorContains(t, err, "MISSING")
	var fe *driver.FeatureUnavailableError
	require.NotErrorAs(t, err, &fe)
}

// TestRowNumGroupOrder checks which column ORDER BY uses when a group key
// could be either an input column or a rownum() alias (#1922).
func TestRowNumGroupOrder(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			for _, tc := range []struct {
				query string
				order string
				rows  int
			}{
				{".actor | group_by(.rn) | order_by(.rn) | rownum():rn", "`rn`", sakila.TblActorCount},
				// A native projection needs classification. The final model
				// still checks whether rn names a column of actor.
				{".actor | group_by(.rn) | order_by(.rn) | rownum():rn, _abs(1):x", "`rn`", sakila.TblActorCount},
				{".actor | .[1:6] | rownum():RN | group_by(.rn) | order_by(.rn-)", "`RN` DESC", 5},
				// The outer SELECT must retain the group's descending order.
				{
					".actor | .[0:5] | group_by(.rn) | order_by(.rn-) | rownum():rn, count:n | .rn",
					"`actor`.`rn` DESC", 5,
				},
				// Sorting before the projection uses the real customer_id.
				{
					".payment:p | group_by(.customer_id) | order_by(.customer_id-) | rownum():customer_id, count:n",
					"`p`.`customer_id` DESC", 599,
				},
				// Sorting after the projection uses the alias.
				{
					".payment:p | group_by(.customer_id) | rownum():customer_id, count:n | order_by(.customer_id-)",
					"`customer_id` DESC", 599,
				},
			} {
				th := testh.New(t, testh.OptReadOnly())
				query := handle + tc.query
				qc := &libsq.QueryContext{Collection: th.NewCollection(handle), Grips: th.Grips()}
				res, err := libsq.SLQ2SQL(th.Context, qc, query)
				require.NoError(t, err, query)
				require.True(t, strings.HasSuffix(res.SQL, "ORDER BY "+tc.order), "%s: %s", query, res.SQL)
				sink, err := th.QuerySLQ(query, nil)
				require.NoError(t, err, query)
				require.Len(t, sink.Recs, tc.rows, query)
				if tc.order == "`actor`.`rn` DESC" {
					// Check the order independently of the step between
					// successive row numbers on MariaDB (#1631).
					for i := 1; i < len(sink.Recs); i++ {
						require.Greater(t, sink.Recs[i-1][0], sink.Recs[i][0], query)
					}
				}
			}
		})
	}
}

func TestRowNumGroupOrderJoin(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			db := th.OpenDB(th.Source(handle))
			db.SetMaxOpenConns(1)
			qc := &libsq.QueryContext{
				Collection:   th.NewCollection(handle),
				Grips:        th.Grips(),
				PreExecStmts: []string{"SELECT 1"},
			}
			// Checking actor.actor_id needs the connection already reserved
			// for the film_id probe. Bound the wait if it requests another.
			ctx, cancel := context.WithTimeout(th.Context, 5*time.Second)
			defer cancel()
			th.Context = ctx
			query := handle + ".actor | join(.film_text:f, .actor.actor_id == .f.film_id) | .[0:5]" +
				" | group_by(.film_id, .actor.actor_id) | order_by(.film_id)" +
				" | rownum():film_id, .actor.actor_id:k, count:n"
			sink, err := th.QuerySLQWithContext(query, qc)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 5)
			require.Zero(t, db.Stats().InUse)
		})
	}
}

func TestRowNumGroupOrderRenderMissingTable(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			qc := &libsq.QueryContext{Collection: th.NewCollection(handle), Grips: th.Grips()}
			query := handle + ".future_table | group_by(.id) | order_by(.id) | rownum():id, count:n"
			res, err := libsq.SLQ2SQL(th.Context, qc, query)
			require.NoError(t, err)
			require.Contains(t, res.SQL, "ORDER BY `future_table`.`id`")
			_, err = th.QuerySLQWithContext(query, qc)
			require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
		})
	}
}

func TestRowNumGroupOrderRange(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		for _, query := range []string{
			".actor | .[0:5] | group_by(.rn) | order_by(.RN-) | rownum():rn, count:n",
			".actor | group_by(.rn) | .[0:5] | order_by(.rn-) | rownum():rn, count:n",
		} {
			t.Run(handle+"/"+query, func(t *testing.T) {
				th := testh.New(t)
				sink, err := th.QuerySLQ(handle+query, nil)
				require.NoError(t, err)
				require.Len(t, sink.Recs, 5)
				for i := 1; i < len(sink.Recs); i++ {
					require.Greater(t, sink.Recs[i-1][0], sink.Recs[i][0])
				}
			})
		}
	}
}

func TestRowNumGroupOrderReuse(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		for _, mode := range []string{"plain", "connection", "transaction"} {
			t.Run(handle+"/"+mode, func(t *testing.T) {
				th := testh.New(t)
				qc := &libsq.QueryContext{Collection: th.NewCollection(handle), Grips: th.Grips()}
				switch mode {
				case "connection":
					qc.PreExecStmts = []string{"SELECT 1"}
				case "transaction":
					qc.TxStmts = []string{"SELECT 1"}
				}
				query := handle + ".actor | group_by(.rn) | order_by(.rn) | rownum():rn | .[0:3]"
				for range 2 {
					res, err := libsq.SLQ2SQL(th.Context, qc, query)
					require.NoError(t, err)
					require.Contains(t, res.SQL, "ORDER BY `rn` LIMIT")
					sink, err := th.QuerySLQWithContext(query, qc)
					require.NoError(t, err)
					require.Len(t, sink.Recs, 3)
					for i, rec := range sink.Recs {
						require.Equal(t, int64(i+1), rec[0])
					}
				}
			})
		}
	}
}

// A caller can create the table on the execution connection. Check the
// columns of that table even when it shadows a table in the database.
func TestRowNumGroupOrderSessionSetup(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		for _, mode := range []string{"connection", "transaction"} {
			for _, tc := range []struct {
				table string
				col   string
			}{
				{"sq_group_key", "rn"},
				{"sq_group_key", "id"},
				{"actor", "rn"},
			} {
				t.Run(handle+"/"+mode+"/"+tc.table+"/"+tc.col, func(t *testing.T) {
					th := testh.New(t)
					qc := &libsq.QueryContext{Collection: th.NewCollection(handle), Grips: th.Grips()}
					setup := "CREATE TEMPORARY TABLE " + tc.table + " AS SELECT 1 AS " + tc.col +
						" UNION ALL SELECT 2 UNION ALL SELECT 2"
					if mode == "connection" {
						qc.PreExecStmts = []string{setup}
					} else {
						qc.TxStmts = []string{setup}
					}
					query := handle + "." + tc.table + " | group_by(.rn) | order_by(.rn-) | rownum():rn"
					_, err := libsq.SLQ2SQL(th.Context, qc, query)
					require.NoError(t, err)
					sink, err := th.QuerySLQWithContext(query, qc)
					require.NoError(t, err)
					// A temporary table survives ROLLBACK on both engines.
					// It must be gone before the next query uses the grip.
					_, err = th.QuerySLQWithContext(query, qc)
					require.NoError(t, err)
					if tc.col == "rn" {
						require.Len(t, sink.Recs, 2)
					} else {
						require.Len(t, sink.Recs, 3)
						require.Greater(t, sink.Recs[0][0], sink.Recs[1][0])
					}
				})
			}
		}
	}
}

//nolint:exhaustive,lll
func TestQuery_groupby(t *testing.T) {
	t.Parallel()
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
				drivertype.BigQuery:   "SELECT `customer_id`, CAST(sum(`amount`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2eamountǃ29` FROM `payment` AS `sq_tbl_payment` GROUP BY `customer_id`",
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
				drivertype.BigQuery:   "SELECT `customer_id`, CAST(sum(`amount`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2eamountǃ29` FROM `payment` AS `sq_tbl_payment` GROUP BY `customer_id`",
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
				drivertype.BigQuery:   "SELECT `customer_id`, `staff_id`, CAST(sum(`amount`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2eamountǃ29` FROM `payment` AS `sq_tbl_payment` GROUP BY `customer_id`, `staff_id`",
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
				drivertype.BigQuery:   "SELECT `customer_id`, CAST(sum(`amount`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2eamountǃ29` FROM `payment` AS `sq_tbl_payment` GROUP BY `customer_id` HAVING CAST(sum(`amount`) AS BIGNUMERIC) > 100",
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
			// The having names the average, and not payment's column amount.
			name:    "group_by/having-alias-of-aggregated-column",
			in:      `@sakila | .payment | .staff_id, avg(.amount):amount | group_by(.staff_id) | having(.amount >= 4.2)`,
			wantSQL: `SELECT "staff_id", avg("amount") AS "amount" FROM "payment" GROUP BY "staff_id" HAVING (avg("amount")) >= 4.2`,
			override: driverMap{
				drivertype.Pg:         `SELECT "staff_id", CAST(avg("amount") AS DOUBLE PRECISION) AS "amount" FROM "payment" GROUP BY "staff_id" HAVING (CAST(avg("amount") AS DOUBLE PRECISION)) >= 4.2`,
				drivertype.MySQL:      "SELECT `staff_id`, CAST(avg(`amount`) AS DOUBLE) AS `amount` FROM `payment` GROUP BY `staff_id` HAVING `amount` >= 4.2",
				drivertype.MSSQL:      `SELECT "staff_id", avg(CAST("amount" AS FLOAT)) AS "amount" FROM "payment" GROUP BY "staff_id" HAVING (avg(CAST("amount" AS FLOAT))) >= 4.2`,
				drivertype.ClickHouse: "SELECT `staff_id`, avg(`payment`.`amount`) AS `amount` FROM `payment` GROUP BY `staff_id` HAVING `amount` >= 4.2",
				drivertype.DuckDB:     `SELECT "staff_id", avg("amount") AS "amount" FROM "payment" GROUP BY "staff_id" HAVING "amount" >= 4.2`,
				drivertype.Oracle:     `SELECT "STAFF_ID", CAST(avg("AMOUNT") AS BINARY_DOUBLE) AS "AMOUNT" FROM "PAYMENT" GROUP BY "STAFF_ID" HAVING (CAST(avg("AMOUNT") AS BINARY_DOUBLE)) >= 4.2`,
				drivertype.BigQuery:   "SELECT `staff_id`, CAST(avg(`amount`) AS FLOAT64) AS `amount` FROM `payment` AS `sq_tbl_payment` GROUP BY `staff_id` HAVING `amount` >= 4.2",
				drivertype.Databricks: "SELECT `staff_id`, coalesce(avg(`amount`), avg(`amount`) * CAST(NULL AS DOUBLE)) AS `amount` FROM `payment` GROUP BY `staff_id` HAVING (coalesce(avg(`amount`), avg(`amount`) * CAST(NULL AS DOUBLE))) >= 4.2",
			},
			mysqlAvgVersionSQL: true,
			wantRecCount:       1,
			sinkFns:            []SinkTestFunc{assertSinkCellString(0, 0, "2")},
		},
		{
			// The average has the name of another column of payment.
			name:         "group_by/having-alias-of-other-column",
			in:           `@sakila | .payment | .staff_id, avg(.amount):customer_id | group_by(.staff_id) | having(.customer_id < 4.2)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1")},
		},
		{
			name:         "group_by/having-alias-before-projection",
			in:           `@sakila | .payment | group_by(.staff_id) | having(.amount >= 4.2) | .staff_id, avg(.amount):amount`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2")},
		},
		{
			name:         "group_by/having-alias-join",
			in:           `@sakila | .payment:p | join(.customer:c, .customer_id) | .c.store_id, avg(.p.amount):amount | group_by(.c.store_id) | having(.amount >= 4.2)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1")},
		},
		{
			// The query doesn't say which table has amount.
			name:         "group_by/having-alias-join-unknown-table",
			in:           `@sakila | .payment:p | join(.customer:c, .customer_id) | .c.store_id, avg(.amount):amount | group_by(.c.store_id) | having(.amount >= 4.2)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1")},
		},
		{
			// No column has the alias. Postgres and SQL Server don't let a HAVING
			// name one.
			name:         "group_by/having-alias",
			in:           `@sakila | .payment | .staff_id, count:n | group_by(.staff_id) | having(.n * 2 > 16000 && .n < 9000)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "1")},
		},
		{
			name:         "group_by/having-alias-of-key-expression",
			in:           `@sakila | .payment | .staff_id+10:customer_id, count:n | group_by(.staff_id) | having(.customer_id > 11)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "12")},
		},
		{
			name:         "group_by/having-alias-of-key",
			in:           `@sakila | .payment | .staff_id:customer_id, count:n | group_by(.staff_id) | having(.customer_id == 2)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2")},
		},
		{
			// The group key wins over the average's alias.
			name:         "group_by/having-key-named-as-alias",
			in:           `@sakila | .payment | .staff_id, avg(.amount):staff_id | group_by(.staff_id) | having(.staff_id >= 2)`,
			wantRecCount: 1,
			sinkFns:      []SinkTestFunc{assertSinkCellString(0, 0, "2")},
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
			// MySQL and MariaDB implement rownum() with a session variable.
			// GROUP BY can name its alias (#1922).
			name:         "group_by/rownum-alias",
			in:           `@sakila | .actor | rownum():rn | group_by(.rn) | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 3,
			sinkFns: []SinkTestFunc{
				assertSinkCellInt(0, 0, 1), assertSinkCellInt(1, 0, 2), assertSinkCellInt(2, 0, 3),
			},
		},
		{
			name:         "group_by/rownum-alias-and-column",
			in:           `@sakila | .actor | rownum():rn, .first_name | group_by(.rn, .first_name) | .[0:3]`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 3,
		},
		{
			// MySQL and MariaDB match aliases case-insensitively, including
			// when the projection reads all columns of a subquery.
			name:         "group_by/rownum-alias-after-range",
			in:           `@sakila | .actor | .[1:6] | rownum():RN | group_by(.rn)`,
			onlyFor:      []drivertype.Type{drivertype.MySQL},
			wantRecCount: 5,
		},
		{
			// customer_id is the table's column, though rownum() takes its name.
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
