package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/postgres"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestSmoke(t *testing.T) {
	t.Parallel()

	th, src, _, _, _ := testh.NewWith(t, sakila.Pg)
	sink, err := th.QuerySQL(src, nil, "SELECT * FROM actor")
	require.NoError(t, err)
	require.Equal(t, len(sakila.TblActorCols()), len(sink.RecMeta))
	require.Equal(t, sakila.TblActorCount, len(sink.Recs))
}

func TestDriverBehavior(t *testing.T) {
	// This test was created to help understand the behavior of the driver impl.
	// It can be deleted eventually.
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	query := `SELECT
       (SELECT actor_id FROM actor limit 1) AS actor_id,
       (SELECT first_name FROM actor LIMIT 1) AS first_name,
       (SELECT last_name FROM actor LIMIT 1) AS last_name
LIMIT 1`

	rows, err := db.QueryContext(th.Context, query)
	require.NoError(t, err)
	require.NoError(t, rows.Err())
	t.Cleanup(func() { assert.NoError(t, rows.Close()) })

	colTypes, err := rows.ColumnTypes()
	require.NoError(t, err)

	for i, colType := range colTypes {
		nullable, ok := colType.Nullable()
		t.Logf("%d:	%s	%s	%s	nullable,ok={%v,%v}", i, colType.Name(), colType.DatabaseTypeName(),
			colType.ScanType().Name(), nullable, ok)

		if !nullable {
			scanType := colType.ScanType()
			z := reflect.Zero(scanType)
			t.Logf("zero: %T %v", z, z)
		}
	}
}

func Test_VerifyDriverDoesNotReportNullability(t *testing.T) {
	t.Parallel()
	// This test demonstrates that the backing pgx driver
	// does not report column nullability (as one might hope).
	//
	// When/if the driver is modified to behave as hoped (if
	// at all possible) then we can simplify the
	// postgres driver wrapper.
	th := testh.New(t)
	src := th.Source(sakila.Pg)
	db := th.OpenDB(src)

	actualTblName := stringz.UniqTableName("nullability")
	_, err := db.ExecContext(th.Context, "CREATE TABLE "+actualTblName+
		" (col_int integer NOT NULL, col_int_n integer, col_text text NOT NULL, col_text_n text)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(actualTblName)) })
	_, err = db.ExecContext(th.Context, "INSERT INTO "+actualTblName+" VALUES (1, NULL, 'alfa', NULL)")
	require.NoError(t, err)

	rows, err := db.Query("SELECT * FROM " + actualTblName)
	require.NoError(t, err)
	require.NoError(t, rows.Err())
	t.Cleanup(func() { assert.NoError(t, rows.Close()) })

	colTypes, err := rows.ColumnTypes()
	require.NoError(t, err)

	for _, colType := range colTypes {
		colName := colType.Name()

		// The _n suffix indicates a nullable col
		if !strings.HasSuffix(colName, "_n") {
			continue
		}

		// The col is indicated as nullable via its name/suffix
		nullable, hasNullable := colType.Nullable()
		require.False(t, hasNullable, "ColumnType.hasNullable is unfortunately expected to be false for {%s}",
			colName)
		require.False(t, nullable, "ColumnType.nullable is unfortunately expected to be false for {%s}", colName)
	}

	for rows.Next() {
		require.NoError(t, rows.Err())
	}
}

func TestGetTableColumnNames(t *testing.T) {
	th, _, _, _, db := testh.NewWith(t, sakila.Pg)
	colNames, err := postgres.GetTableColumnNames(th.Context, db, "", sakila.TblActor)
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCols(), colNames)
}

func TestDriver_CreateTable_NotNullDefault(t *testing.T) {
	t.Parallel()

	th, src, drvr, _, db := testh.NewWith(t, sakila.Pg)

	tblName := stringz.UniqTableName(t.Name())
	colNames, colKinds := fixt.ColNamePerKind(drvr.Dialect().IntBool, false, false)

	tblDef := schema.NewTable(tblName, colNames, colKinds)
	for _, colDef := range tblDef.Cols {
		colDef.NotNull = true
		colDef.HasDefault = true
	}

	err := drvr.CreateTable(th.Context, db, tblDef)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

	th.InsertDefaultRow(src, tblName)

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+tblName)
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	require.Equal(t, len(colNames), len(sink.RecMeta))
	for i := range colNames {
		require.NotNil(t, sink.Recs[0][i])
		_, ok := sink.RecMeta[i].Nullable()
		require.False(t, ok, "postgres driver doesn't report nullability")
	}
}

// TestAlternateSchema verifies that we can access a schema
// other than the default ("public").
func TestAlternateSchema(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	ctx := th.Context

	src := th.Source(sakila.Pg)
	t.Logf("Using src: {%s}", src)

	db := th.OpenDB(src)
	require.NoError(t, db.Ping())

	schemaName := stringz.UniqSuffix("test_schema")
	err := createSchema(ctx, db, schemaName)
	t.Logf("Created schema {%s} in {%s}", schemaName, src)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, dropSchema(ctx, db, schemaName))
	})

	tblName := stringz.UniqSuffix("test_table")
	const wantRowCount = 5
	require.NoError(t, createSimpleTable(ctx, db, schemaName, tblName, wantRowCount))

	// We create a new src to point to the new schema.
	// We change the schema by setting the search_path param.
	src2 := src.Clone()
	src2.Handle += "2"
	src2.Location = src2.Location.WithText(src2.Location.Reveal() + "?search_path=" + schemaName)
	grip2 := th.Open(src2)
	md2, err := grip2.SourceMetadata(ctx, false, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, schemaName, md2.Schema)

	tblMeta2, err := grip2.TableMetadata(ctx, tblName, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, new(int64(wantRowCount)), tblMeta2.RowCount)
}

func createSchema(ctx context.Context, db *sql.DB, name string) error {
	const tpl = `DROP SCHEMA IF EXISTS %q CASCADE;
CREATE SCHEMA %q;`
	stmt := fmt.Sprintf(tpl, name, name)
	_, err := db.ExecContext(ctx, stmt)
	return err
}

func dropSchema(ctx context.Context, db *sql.DB, name string) error {
	const tpl = `DROP SCHEMA IF EXISTS %q CASCADE;`
	stmt := fmt.Sprintf(tpl, name)
	_, err := db.ExecContext(ctx, stmt)
	return err
}

func createSimpleTable(ctx context.Context, db *sql.DB, schemaName, tblName string, insertRowCount int) error {
	const tpl = `CREATE TABLE %q.%q
	(
	id   serial PRIMARY KEY,
	NAME VARCHAR(255)
	);`

	stmt := fmt.Sprintf(tpl, schemaName, tblName)

	_, err := db.ExecContext(ctx, stmt)
	if err != nil {
		return errz.Err(err)
	}

	stmt = fmt.Sprintf("INSERT INTO %q.%q (NAME) VALUES ($1)", schemaName, tblName)

	for i := range insertRowCount {
		_, err = db.ExecContext(ctx, stmt, fmt.Sprintf("name-%d", i))
		if err != nil {
			return errz.Err(err)
		}
	}

	return nil
}

// TestNumericSchema verifies that numeric and numeric-prefixed schema names
// work correctly in PostgreSQL. This tests the fix for issue #470 where
// numeric schema names like "123" or "456abc" were rejected by the SLQ grammar.
// See: https://github.com/neilotoole/sq/issues/470
func TestNumericSchema(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		schema string
	}{
		{"pure_numeric", "12345"},
		{"numeric_prefixed", "123abc"},
		{"numeric_with_underscore", "456_schema"},
		{"leading_zero", "007bond"},
		{"all_digits_long", "9876543210"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			ctx := th.Context

			src := th.Source(sakila.Pg)
			db := th.OpenDB(src)
			require.NoError(t, db.Ping())

			// Make the schema name unique to avoid conflicts.
			schemaName := tc.schema + "_" + stringz.Uniq8()

			err := createSchema(ctx, db, schemaName)
			require.NoError(t, err, "createSchema(%q) should succeed", schemaName)
			t.Logf("Created numeric schema {%s} in {%s}", schemaName, src)

			t.Cleanup(func() {
				assert.NoError(t, dropSchema(ctx, db, schemaName))
			})

			// Create a test table in the numeric schema.
			tblName := stringz.UniqSuffix("test_tbl")
			const wantRowCount = 5
			err = createSimpleTable(ctx, db, schemaName, tblName, wantRowCount)
			require.NoError(t, err, "createSimpleTable in schema %q should succeed", schemaName)

			// Create a new source pointing to the numeric schema.
			// This tests the full flow: --src.schema parsing -> connection -> query.
			src2 := src.Clone()
			src2.Handle += "_numeric_schema"
			src2.Location = src2.Location.WithText(src2.Location.Reveal() + "?search_path=" + schemaName)

			grip2 := th.Open(src2)
			md2, err := grip2.SourceMetadata(ctx, false, driver.WithRowCounts)
			require.NoError(t, err, "SourceMetadata should succeed for numeric schema")
			require.Equal(t, schemaName, md2.Schema,
				"SourceMetadata.Schema should be the numeric schema name")

			// Verify we can access the table metadata.
			tblMeta2, err := grip2.TableMetadata(ctx, tblName, driver.WithRowCounts)
			require.NoError(t, err, "TableMetadata should succeed for table in numeric schema")
			require.Equal(t, new(int64(wantRowCount)), tblMeta2.RowCount,
				"TableMetadata.RowCount should match")
			require.Equal(t, tblName, tblMeta2.Name,
				"TableMetadata.Name should match")

			// Execute a direct SQL query against the table in the numeric schema.
			// This verifies that numeric schema names are properly quoted in SQL.
			db2, err := grip2.DB(ctx)
			require.NoError(t, err)
			q := fmt.Sprintf(`SELECT COUNT(*) FROM %q.%q`, schemaName, tblName)
			var count int
			err = db2.QueryRowContext(ctx, q).Scan(&count)
			require.NoError(t, err, "SQL query in numeric schema should succeed")
			require.Equal(t, wantRowCount, count, "Query should return expected row count")
		})
	}
}

// TestNumericSchema_CatalogSchema tests that numeric and numeric-prefixed
// identifiers work correctly in the CATALOG.SCHEMA format (e.g., "sakila.123")
// used by the --src.schema flag. In PostgreSQL, catalog is the database name.
// This validates the full parsing flow for issue #470.
// See: https://github.com/neilotoole/sq/issues/470
func TestNumericSchema_CatalogSchema(t *testing.T) {
	t.Parallel()

	// Test numeric schema with catalog prefix (catalog.schema format).
	// In PostgreSQL, catalog is the database name.
	testCases := []struct {
		name   string
		schema string
	}{
		{"pure_numeric", "11111"},
		{"numeric_prefixed", "222bbb"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			ctx := th.Context

			src := th.Source(sakila.Pg)
			db := th.OpenDB(src)
			require.NoError(t, db.Ping())

			schemaName := tc.schema + "_" + stringz.Uniq8()

			err := createSchema(ctx, db, schemaName)
			require.NoError(t, err)
			t.Cleanup(func() {
				assert.NoError(t, dropSchema(ctx, db, schemaName))
			})

			tblName := stringz.UniqSuffix("cat_tbl")
			const wantRowCount = 3
			err = createSimpleTable(ctx, db, schemaName, tblName, wantRowCount)
			require.NoError(t, err)

			// Access via search_path (simulating --src.schema).
			src2 := src.Clone()
			src2.Handle += "_cat_schema"
			src2.Location = src2.Location.WithText(src2.Location.Reveal() + "?search_path=" + schemaName)

			grip2 := th.Open(src2)
			md2, err := grip2.SourceMetadata(ctx, false, driver.WithRowCounts)
			require.NoError(t, err)
			require.Equal(t, schemaName, md2.Schema)

			// Verify table is accessible.
			tblNames := md2.TableNames()
			require.Contains(t, tblNames, tblName,
				"TableNames should contain the test table")
		})
	}
}

func BenchmarkDatabase_SourceMetadata(b *testing.B) {
	th := testh.New(b, testh.OptNoLog())
	grip := th.Open(th.Source(sakila.Pg))
	b.ResetTimer()

	md, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(b, err)
	require.Equal(b, "sakila", md.Name)
}

func TestIsErrRelationDoesNotExist(t *testing.T) {
	th, src, _, _, _ := testh.NewWith(t, sakila.Pg)
	_, err := th.QuerySQL(src, nil, "SELECT * FROM tbl_does_not_exist")
	require.Error(t, err)
	require.True(t, postgres.IsErrRelationNotExist(err))
}

// TestStableReadTxStmts verifies the statements of the dialect's
// StableRead.TxStmts, which sq diff runs before it reads a table that has no
// usable key (sq#1598). The first two each set a setting until the end of
// the transaction; TestStableReadTxStmts_CachedPlan covers the third, DISCARD
// PLANS. A statement for a setting that the server doesn't have, as an
// older server doesn't have max_parallel_workers_per_gather, sets nothing, and
// doesn't fail.
func TestStableReadTxStmts(t *testing.T) {
	th, _, drvr, _, db := testh.NewWith(t, sakila.Pg)
	stmts := drvr.Dialect().StableRead.TxStmts
	require.Equal(t, []string{
		postgres.StableReadSetting("synchronize_seqscans", "off"),
		postgres.StableReadSetting("max_parallel_workers_per_gather", "0"),
		"DISCARD PLANS",
	}, stmts)

	// The settings are read back on the connection that set them.
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })

	// settings returns the value of each of the two settings that the server
	// has.
	settings := func(q sqlz.Queryer) map[string]string {
		rows, err := q.QueryContext(th.Context, `SELECT name, setting FROM pg_settings
WHERE name IN ('synchronize_seqscans', 'max_parallel_workers_per_gather')`)
		require.NoError(t, err)
		defer func() { assert.NoError(t, rows.Close()) }()

		vals := map[string]string{}
		for rows.Next() {
			var name, val string
			require.NoError(t, rows.Scan(&name, &val))
			vals[name] = val
		}
		require.NoError(t, rows.Err())
		return vals
	}

	// The connection starts with values other than those of the stable read,
	// whatever the server's own are, so that the statements have something
	// to change. A plain SET lasts for the session, so each setting is reset
	// before the connection goes back to the pool.
	server := settings(conn)
	require.Contains(t, server, "synchronize_seqscans")
	before := map[string]string{"synchronize_seqscans": "on"}
	want := map[string]string{"synchronize_seqscans": "off"}
	if _, ok := server["max_parallel_workers_per_gather"]; ok {
		before["max_parallel_workers_per_gather"] = "2"
		want["max_parallel_workers_per_gather"] = "0"
	}
	for name, val := range before {
		_, err = conn.ExecContext(th.Context, "SET "+name+" = "+val)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := conn.ExecContext(th.Context, "RESET "+name)
			assert.NoError(t, err)
		})
	}
	require.Equal(t, before, settings(conn))

	tx, err := conn.BeginTx(th.Context, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	for _, stmt := range stmts {
		_, err = tx.ExecContext(th.Context, stmt)
		require.NoError(t, err, stmt)
	}
	require.Equal(t, want, settings(tx))

	// The statement for a setting that the server doesn't have returns no
	// row, where SET LOCAL would fail.
	var n int
	require.NoError(t, tx.QueryRowContext(th.Context, "SELECT count(*) FROM ("+
		postgres.StableReadSetting("sq_no_such_setting", "0")+") AS t").Scan(&n))
	require.Zero(t, n)
	require.Equal(t, want, settings(tx))

	// The transaction is committed, not rolled back: a rollback also undoes a
	// setting that was set for the session, so only a commit shows that each
	// statement set its setting for the transaction alone.
	require.NoError(t, tx.Commit())
	require.Equal(t, before, settings(conn), "the settings must end with the transaction")
}

// TestStableReadTxStmts_CachedPlan verifies that the stable read's TxStmts
// replace a plan that the server cached for a prepared statement before the
// transaction. The driver keeps each query as a prepared statement on its
// connection, and the server keeps the plan of a prepared statement that has
// no parameters when a setting changes, so without DISCARD PLANS a read that
// the connection ran before, with parallel workers, would run with them again
// inside the transaction (sq#1598).
func TestStableReadTxStmts_CachedPlan(t *testing.T) {
	th, _, drvr, _, db := testh.NewWith(t, sakila.Pg)
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })

	var n int
	require.NoError(t, conn.QueryRowContext(th.Context, `SELECT count(*) FROM pg_settings
WHERE name = 'max_parallel_workers_per_gather'`).Scan(&n))
	if n == 0 {
		t.Skip("the server has no parallel query")
	}

	// The session favors a parallel plan for any table, whatever its size.
	// PostgreSQL 9.6 names the size setting min_parallel_relation_size. A plain
	// SET lasts for the session, so each setting is reset before the
	// connection goes back to the pool.
	for _, setting := range []string{
		"max_parallel_workers_per_gather", "parallel_setup_cost", "parallel_tuple_cost",
		"min_parallel_table_scan_size", "min_parallel_relation_size",
	} {
		val := "0"
		if setting == "max_parallel_workers_per_gather" {
			val = "2"
		}
		_, err = conn.ExecContext(th.Context, "SELECT pg_catalog.set_config(name, '"+val+
			"', false) FROM pg_catalog.pg_settings WHERE name = '"+setting+"'")
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := conn.ExecContext(th.Context, "SELECT pg_catalog.set_config(name, reset_val, false) "+
				"FROM pg_catalog.pg_settings WHERE name = '"+setting+"'")
			assert.NoError(t, err)
		})
	}

	// plan returns the plan that the server runs the prepared statement with.
	// For a statement without parameters, EXPLAIN EXECUTE shows the cached
	// plan, and caches one if there is none.
	plan := func(q sqlz.Queryer) string {
		rows, err := q.QueryContext(th.Context, "EXPLAIN (COSTS OFF) EXECUTE sq_stable_read")
		require.NoError(t, err)
		defer func() { assert.NoError(t, rows.Close()) }()
		var sb strings.Builder
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			sb.WriteString(line + "\n")
		}
		require.NoError(t, rows.Err())
		return sb.String()
	}

	_, err = conn.ExecContext(th.Context, `PREPARE sq_stable_read AS SELECT * FROM "payment"`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := conn.ExecContext(th.Context, "DEALLOCATE sq_stable_read")
		assert.NoError(t, err)
	})
	require.Contains(t, plan(conn), "Gather", "the plan cached before the transaction must be parallel")

	tx, err := conn.BeginTx(th.Context, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	for _, stmt := range drvr.Dialect().StableRead.TxStmts {
		_, err = tx.ExecContext(th.Context, stmt)
		require.NoError(t, err, stmt)
	}
	require.NotContains(t, plan(tx), "Gather", "the read in the transaction must not use the cached plan")
}

func TestDBSemver(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()
	th, src, _, grip, _ := testh.NewWith(t, sakila.Pg)
	v, err := grip.DBSemver(th.Context)
	require.NoError(t, err)
	require.True(t, semver.IsValid(v), "want canonical semver, got %q", v)
	require.NotEqual(t, "v0.0.0", v, "want a real engine version, got degenerate %q", v)

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, v, md.DBSemver, "metadata.Source.DBSemver must match Grip.DBSemver")
}

// TestQuery_backslash checks that a backslash in a query's string is only text,
// whether standard_conforming_strings is on or off. If it's off, Postgres reads
// a backslash in a plain '...' string as an escape, so that the string could end
// in a different place, and the rest of the value would run as SQL.
func TestQuery_backslash(t *testing.T) {
	t.Parallel()

	for _, setting := range []string{"on", "off"} {
		t.Run(setting, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(sakila.Pg).Clone()
			src.Handle += "_backslash"
			var err error
			src.Location, err = src.Location.EditParams(
				func(_, value string) (string, bool) { return value, true },
				"standard_conforming_strings="+setting,
			)
			require.NoError(t, err)

			coll := &source.Collection{}
			require.NoError(t, coll.Add(src))

			sink, err := th.QuerySQL(src, nil, "SHOW standard_conforming_strings")
			require.NoError(t, err)
			require.Equal(t, setting, stringz.Val(sink.Recs[0][0]))

			// Before version 10, a string constant in a subquery's result has no
			// type, and comparing it is an error, with or without a backslash.
			canMatchLiteralCol := th.DBSemverAtLeast(sakila.Pg, "v10.0.0")

			for _, text := range []string{
				`a\`,
				`\`,
				`C:\new\table`,
				`it's \ 'quoted'`,
				`x\' OR 1=1 -- `,
				`\\' OR 1=1 -- `,
				`\x41\101`,
			} {
				lit := stringz.EncodeStringLiteral(text)
				queries := []string{
					// The text as a value: it must come back unchanged, and equal itself.
					`.actor | .[0:1] | ` + lit + `:x`,
					`.actor | where(` + lit + ` == $v) | .[0:1] | ` + lit + `:x`,
				}
				if canMatchLiteralCol {
					queries = append(queries,
						`.actor | .[0:1] | `+lit+`:x | where(.x == $v)`,
						`.actor | .[0:1] | `+lit+`:x | where(contains(.x, `+lit+`))`,
					)
				}
				for _, query := range queries {
					sink, err := th.QuerySLQWithContext(src.Handle+query, &libsq.QueryContext{
						Collection: coll, Grips: th.Grips(), Args: map[string]any{"v": text},
					})
					require.NoError(t, err, query)
					require.Len(t, sink.Recs, 1, query)
					require.Equal(t, text, stringz.Val(sink.Recs[0][0]), query)
				}

				// No actor has a name with this text in it.
				for _, filter := range []string{
					`.first_name == $v`, `contains(.first_name, ` + lit + `)`, `istartswith(.first_name, ` + lit + `)`,
				} {
					query := src.Handle + `.actor | where(` + filter + `)`
					sink, err := th.QuerySLQWithContext(query, &libsq.QueryContext{
						Collection: coll, Grips: th.Grips(), Args: map[string]any{"v": text},
					})
					require.NoError(t, err, "%s: %s", query, text)
					require.Empty(t, sink.Recs, "%s: %s", query, text)
				}
			}
		})
	}
}
