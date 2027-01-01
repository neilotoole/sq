package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/drivers/userdriver"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdSQL_ExecMode runs a sequence of SQL CRUD commands (CREATE, SELECT,
// INSERT, UPDATE, DELETE, DROP) against "sq sql" to verify that sq correctly
// distinguishes between queries (which return result sets) and statements
// (which return rows-affected counts).
//
// The test performs a complete CRUD lifecycle:
//  1. CREATE TABLE - creates a test table (statement, rows_affected=0)
//  2. SELECT - verifies table is empty (query, returns empty result set)
//  3. INSERT x2 - inserts two rows (statements, rows_affected=1 each)
//  4. SELECT - verifies both rows exist (query, returns 2 rows)
//  5. UPDATE - modifies one row (statement, rows_affected=1)
//  6. SELECT - verifies the update (query, returns modified value)
//  7. DELETE - removes one row (statement, rows_affected=1)
//  8. SELECT - verifies deletion (query, returns 1 row)
//  9. DROP TABLE - cleans up (statement, rows_affected=0)
//
// This exercises:
//   - SQL statement type detection (query vs statement)
//   - Correct output format for each type (result set vs rows_affected)
//   - Full CRUD operation support across all database drivers
//   - Sequential statement execution maintaining table state
//
// Note: ClickHouse requires special CREATE TABLE DDL (ENGINE, ORDER BY,
// lightweight mutation settings) and always returns 0 for rows affected
// on DML operations. Per-handle driver configs accommodate these differences.
func TestCmdSQL_ExecMode(t *testing.T) {
	t.Parallel()

	// driverCfg holds per-handle configuration for driver-specific behavior.
	type driverCfg struct {
		// createSQL is the CREATE TABLE DDL for this driver.
		createSQL string
		// wantDMLRowsAffected is the expected rows_affected for INSERT/UPDATE/DELETE.
		// Most drivers return 1; ClickHouse returns -1 (unsupported).
		wantDMLRowsAffected int64
		// wantDDLRowsAffected is the expected rows_affected for DDL statements
		// (CREATE TABLE, DROP TABLE). Most drivers return 0; ClickHouse returns
		// -1 because the CLI converts 0 to RowsAffectedUnsupported when the
		// dialect has IsRowsAffectedUnsupported set.
		wantDDLRowsAffected int64
	}

	defaultCfg := driverCfg{
		createSQL:           "CREATE TABLE test_exec_type (id INTEGER, name VARCHAR(100))",
		wantDMLRowsAffected: 1,
		wantDDLRowsAffected: 0,
	}

	// driverCfgs maps handles to their driver-specific config. Handles not
	// present in this map use defaultCfg.
	driverCfgs := map[string]driverCfg{
		sakila.CH: {
			// ClickHouse requires MergeTree engine and lightweight mutation settings
			// for standard UPDATE/DELETE support. See libsq.TestExecSQL_DDL_DML.
			createSQL: "CREATE TABLE test_exec_type (id Int32, name String)" +
				" ENGINE = MergeTree() ORDER BY id" +
				" SETTINGS enable_block_number_column = 1, enable_block_offset_column = 1",
			// ClickHouse does not report rows affected for any exec statement.
			// The CLI intercepts the raw 0 from the protocol and converts it
			// to -1 (RowsAffectedUnsupported) for both DML and DDL.
			wantDMLRowsAffected: dialect.RowsAffectedUnsupported,
			wantDDLRowsAffected: dialect.RowsAffectedUnsupported,
		},
		sakila.BQ: {
			// BigQuery has no VARCHAR type.
			createSQL:           "CREATE TABLE test_exec_type (id INT64, name STRING)",
			wantDMLRowsAffected: 1,
			wantDDLRowsAffected: 0,
		},
	}

	testCases := []struct {
		// name is the name of the test.
		name string
		// sql is the SQL command text we are interpreting; it could be a query OR a
		// statement.
		sql string
		// isQuery is true if this is a SQL query; if false, it's a SQL statement.
		isQuery bool
		// wantQueryVals is the set of "name" column values expected to be returned
		// if isQuery is true. We use a single column to simplify verification.
		wantQueryVals []string
		// isDML is true for INSERT/UPDATE/DELETE statements where wantDMLRowsAffected
		// from driverCfg should be used. When false (DDL like CREATE/DROP),
		// wantDDLRowsAffected from driverCfg is used instead.
		isDML bool
	}{
		{
			name: "create_table",
		},
		{
			name:          "select_empty",
			sql:           "SELECT name FROM test_exec_type",
			isQuery:       true,
			wantQueryVals: []string{},
		},
		{
			name:  "insert_alice",
			sql:   "INSERT INTO test_exec_type (id, name) VALUES (1, 'Alice')",
			isDML: true,
		},
		{
			name:  "insert_bob",
			sql:   "INSERT INTO test_exec_type (id, name) VALUES (2, 'Bob')",
			isDML: true,
		},
		{
			name:          "select_two_rows",
			sql:           "SELECT name FROM test_exec_type ORDER BY id",
			isQuery:       true,
			wantQueryVals: []string{"Alice", "Bob"},
		},
		{
			name:  "update_alice",
			sql:   "UPDATE test_exec_type SET name = 'Charlie' WHERE id = 1",
			isDML: true,
		},
		{
			name:          "select_one_row",
			sql:           "SELECT name FROM test_exec_type WHERE id = 1",
			isQuery:       true,
			wantQueryVals: []string{"Charlie"},
		},
		{
			name:  "delete_bob",
			sql:   "DELETE FROM test_exec_type WHERE id = 2",
			isDML: true,
		},
		{
			name:          "select_after_delete",
			sql:           "SELECT name FROM test_exec_type",
			isQuery:       true,
			wantQueryVals: []string{"Charlie"},
		},
		{
			name: "drop_table",
			sql:  "DROP TABLE test_exec_type",
		},
	}

	// Execute the test cases for each of the available SQL sources.
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle) // Will skip test if source not available
			tu.SkipIf(t, handle == sakila.Cass, "Cassandra: not all of the statements are valid CQL")
			if handle == sakila.DBX {
				th.DBXWritable() // The statements below write with raw SQL.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The statements below write with raw SQL.
			}

			// The server-backed sources are shared by every test run on the
			// machine, so the table gets a unique name: otherwise two runs at
			// once, from different worktrees, say, see each other's rows. The
			// statements below name the table test_exec_type, replaced with
			// tbl when they're executed.
			tbl := stringz.UniqTableName("test_exec_type")

			// Belt-and-suspenders cleanup: registered before the create_table
			// test case runs, so the table is dropped even if a subsequent
			// test case fails before the drop_table case can execute.
			// SQLDriver.DropTable uses ifExists=true, so this is a no-op
			// when drop_table runs successfully.
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

			cfg, ok := driverCfgs[handle]
			if !ok {
				cfg = defaultCfg
			}

			tr := testrun.New(th.Context, t, nil)

			// Set format to JSON so that subsequent runs are using JSON.
			require.NoError(t, tr.Exec("config", "set", "format", "json"))

			tr.Reset().Add(*src)
			err := tr.Exec("ping")
			require.NoError(t, err, "source %s should be available: %s", handle, tr.Out)

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					tr.Reset()

					sql := tc.sql
					if tc.name == "create_table" {
						sql = cfg.createSQL
					}
					sql = strings.ReplaceAll(sql, "test_exec_type", tbl)

					err := tr.Exec("sql", sql)
					require.NoError(t, err, "failed to execute: %s", sql)

					if tc.isQuery {
						// For queries, verify we get the expected values.
						var results []map[string]any
						tr.Bind(&results)

						require.Len(t, results, len(tc.wantQueryVals),
							"expected %d rows, got %d", len(tc.wantQueryVals), len(results))

						// Oracle stores unquoted identifiers in upper case, so
						// the JSON key for the projected column is "NAME".
						nameCol := "name"
						if src.Type() == drivertype.Oracle {
							nameCol = "NAME"
						}

						for i, wantVal := range tc.wantQueryVals {
							gotVal, ok := results[i][nameCol].(string)
							require.True(t, ok, "expected %q column to be string", nameCol)
							require.Equal(t, wantVal, gotVal,
								"row %d: expected name=%q, got %q", i, wantVal, gotVal)
						}
					} else {
						// For statements, verify rows_affected.
						var wantAffected int64
						if tc.isDML {
							wantAffected = cfg.wantDMLRowsAffected
						} else {
							wantAffected = cfg.wantDDLRowsAffected
						}

						result := tr.BindMap()
						gotAffected, ok := result["rows_affected"].(float64)
						require.True(t, ok, "expected 'rows_affected' in output")
						require.Equal(t, wantAffected, int64(gotAffected),
							"expected rows_affected=%d, got %d", wantAffected, int64(gotAffected))
					}
				})
			}
		})
	}
}

// TestCmdSQL_ExecMode_WithDML verifies that "sq sql" runs a statement that
// starts with a WITH clause and then changes rows as a statement, and prints
// the rows affected (#1663).
func TestCmdSQL_ExecMode_WithDML(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		sql  string
		// handles are the sources whose databases accept sql.
		handles []string
		// wantAffected is the expected rows_affected, except for ClickHouse,
		// which doesn't report it.
		wantAffected int64
		// wantIDs are the ids in the table afterwards. It has 1, 2 and 3 to
		// start with.
		wantIDs []int
	}{
		{
			name: "insert",
			sql: "WITH v AS (SELECT 8 AS n UNION ALL SELECT 9 AS n) " +
				"INSERT INTO test_exec_type (id, name) SELECT n, 'x' FROM v",
			handles:      []string{sakila.SL3, sakila.Duck, sakila.Pg, sakila.MS, sakila.CH, sakila.RQ},
			wantAffected: 2,
			wantIDs:      []int{1, 2, 3, 8, 9},
		},
		{
			name:         "update",
			sql:          "WITH v AS (SELECT 2 AS n) UPDATE test_exec_type SET id = 7 WHERE id IN (SELECT n FROM v)",
			handles:      []string{sakila.SL3, sakila.Duck, sakila.Pg, sakila.My, sakila.Maria, sakila.MS, sakila.RQ},
			wantAffected: 1,
			wantIDs:      []int{1, 3, 7},
		},
		{
			name: "delete",
			sql: "WITH v AS (SELECT 1 AS n UNION ALL SELECT 2 AS n) " +
				"DELETE FROM test_exec_type WHERE id IN (SELECT n FROM v)",
			handles:      []string{sakila.SL3, sakila.Duck, sakila.Pg, sakila.My, sakila.Maria, sakila.MS, sakila.RQ},
			wantAffected: 2,
			wantIDs:      []int{3},
		},
		{
			name:         "replace",
			sql:          "WITH v AS (SELECT 8 AS n) REPLACE INTO test_exec_type (id, name) SELECT n, 'x' FROM v",
			handles:      []string{sakila.SL3, sakila.RQ},
			wantAffected: 1,
			wantIDs:      []int{1, 2, 3, 8},
		},
		{
			// The leading semicolon and brackets are common in T-SQL.
			name:         "leading_semicolon_and_brackets",
			sql:          ";WITH [v] AS (SELECT 1 AS [n]) DELETE FROM [test_exec_type] WHERE [id] IN (SELECT [n] FROM [v])",
			handles:      []string{sakila.SL3, sakila.MS, sakila.RQ},
			wantAffected: 1,
			wantIDs:      []int{2, 3},
		},
	}

	// minSemver has the first server version that accepts WITH before UPDATE and
	// DELETE, for the databases whose older versions are tested.
	minSemver := map[string]string{sakila.My: "v8.0.0", sakila.Maria: "v12.3.0"}

	for _, tc := range testCases {
		for _, handle := range tc.handles {
			t.Run(tc.name+"/"+handle, func(t *testing.T) {
				t.Parallel()

				th := testh.New(t)
				src := th.Source(handle) // Will skip test if source not available
				if minVer, ok := minSemver[handle]; ok {
					tu.SkipIf(t, !th.DBSemverAtLeast(handle, minVer), "%s: needs server version %s", handle, minVer)
				}

				createSQL, wantAffected := "CREATE TABLE test_exec_type (id INTEGER, name VARCHAR(100))", tc.wantAffected
				if handle == sakila.CH {
					createSQL = "CREATE TABLE test_exec_type (id Int32, name String) ENGINE = MergeTree() ORDER BY id"
					wantAffected = dialect.RowsAffectedUnsupported
				}

				tbl := stringz.UniqTableName("test_exec_type")
				t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
				tr := testrun.New(th.Context, t, nil).Add(*src)
				execSQL := func(sql string) {
					t.Helper()
					tr.Reset()
					sql = strings.ReplaceAll(sql, "test_exec_type", tbl)
					require.NoError(t, tr.Exec("sql", "--json", sql), "failed to execute: %s", sql)
				}

				execSQL(createSQL)
				execSQL("INSERT INTO test_exec_type (id, name) VALUES (1, 'a'), (2, 'b'), (3, 'c')")

				execSQL(tc.sql)
				gotAffected, ok := tr.BindMap()["rows_affected"].(float64)
				require.True(t, ok, "expected 'rows_affected' in output, got: %s", tr.Out.String())
				require.Equal(t, wantAffected, int64(gotAffected))

				execSQL("SELECT id FROM test_exec_type ORDER BY id")
				var rows []struct {
					ID int `json:"id"`
				}
				tr.Bind(&rows)
				gotIDs := make([]int, len(rows))
				for i := range rows {
					gotIDs[i] = rows[i].ID
				}
				require.Equal(t, tc.wantIDs, gotIDs)
			})
		}
	}
}

// TestCmdSQL_MultipleStatements verifies that "sq sql" prints the result of each
// statement of its argument, on every database. See also TestCmdSQL_Arg.
func TestCmdSQL_MultipleStatements(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(handle))
			require.NoError(t, tr.Exec("sql", "--csv", "--no-header",
				"SELECT first_name FROM actor WHERE actor_id = 1; SELECT last_name FROM actor WHERE actor_id = 1;"))
			require.Equal(t, "PENELOPE\nGUINESS\n", tr.Out.String())
			if handle == sakila.MS {
				require.Empty(t, tr.ErrOut.String(), "a batch is one statement")
			} else {
				require.Contains(t, tr.ErrOut.String(), "2 statements executed")
			}
		})
	}
}

// TestCmdSQL_ExecTypeEdgeCases tests edge cases for SQL statement type detection
// to ensure sq correctly identifies queries vs statements regardless of formatting.
//
// The test verifies that sq handles:
//   - Case variations: SELECT, select, SeLeCt all detected as queries
//   - Lowercase statements: insert, update, delete detected as statements
//   - Block comments: /* comment */ SELECT still detected as query
//   - Common Table Expressions: WITH cte AS (...) SELECT detected as query
//
// For each case, the test verifies:
//   - Queries return a result set (JSON array)
//   - Statements return rows_affected count
//
// This is important because sq needs to determine the output format based on
// whether the SQL is a query (returns data) or statement (returns affected count),
// and this detection must work regardless of SQL formatting conventions.
//
// Note: ClickHouse requires special CREATE TABLE DDL (ENGINE, ORDER BY,
// lightweight mutation settings) and always returns 0 for rows affected
// on DML operations. Per-handle driver configs accommodate these differences.
func TestCmdSQL_ExecTypeEdgeCases(t *testing.T) {
	t.Parallel()

	// driverCfg holds per-handle configuration for driver-specific behavior.
	type driverCfg struct {
		// createSQL is the CREATE TABLE DDL for this driver.
		createSQL string
		// wantDMLRowsAffected is the expected rows_affected for INSERT/UPDATE/DELETE.
		// Most drivers return 1; ClickHouse returns 0.
		wantDMLRowsAffected int64
	}

	defaultCfg := driverCfg{
		createSQL:           "CREATE TABLE test_edge_cases (id INTEGER, name VARCHAR(100))",
		wantDMLRowsAffected: 1,
	}

	// driverCfgs maps handles to their driver-specific config. Handles not
	// present in this map use defaultCfg.
	driverCfgs := map[string]driverCfg{
		sakila.CH: {
			// ClickHouse requires MergeTree engine and lightweight mutation settings
			// for standard UPDATE/DELETE support. See libsq.TestExecSQL_DDL_DML.
			createSQL: "CREATE TABLE test_edge_cases (id Int32, name String)" +
				" ENGINE = MergeTree() ORDER BY id" +
				" SETTINGS enable_block_number_column = 1, enable_block_offset_column = 1",
			// ClickHouse does not report rows affected for DML. The CLI
			// intercepts the raw 0 from the protocol and converts it to -1.
			wantDMLRowsAffected: dialect.RowsAffectedUnsupported,
		},
		sakila.BQ: {
			// BigQuery has no VARCHAR type.
			createSQL:           "CREATE TABLE test_edge_cases (id INT64, name STRING)",
			wantDMLRowsAffected: 1,
		},
	}

	testCases := []struct {
		name    string
		sql     string
		isQuery bool
		// isDML is true for INSERT/UPDATE/DELETE statements where wantDMLRowsAffected
		// from driverCfg should be used instead of a fixed value.
		isDML bool
		// minMySQL, when non-empty, is the minimum MySQL semver (e.g. "v8.0.0")
		// required to run this case against the mysql source. Empty means no
		// MySQL version restriction.
		minMySQL string
	}{
		// Lowercase variations
		{
			name:    "select_lowercase",
			sql:     "select name from test_edge_cases where id = 1",
			isQuery: true,
		},
		{
			name:  "insert_lowercase",
			sql:   "insert into test_edge_cases (id, name) values (10, 'Lowercase')",
			isDML: true,
		},
		{
			name:  "update_lowercase",
			sql:   "update test_edge_cases set name = 'Updated' where id = 10",
			isDML: true,
		},
		{
			name:  "delete_lowercase",
			sql:   "delete from test_edge_cases where id = 10",
			isDML: true,
		},

		// Mixed case
		{
			name:    "select_mixed_case",
			sql:     "SeLeCt name FROM test_edge_cases WHERE id = 1",
			isQuery: true,
		},

		// NOTE: SQL with leading single-line comments (--) cannot be tested via CLI
		// arguments because the shell interprets -- as a flag prefix. These cases
		// are tested in the unit test TestIsQueryStatement instead.

		// SQL with leading block comments
		{
			name:    "select_with_block_comment",
			sql:     "/* Block comment */ SELECT name FROM test_edge_cases WHERE id = 1",
			isQuery: true,
		},
		{
			name:  "insert_with_block_comment",
			sql:   "/* Insert comment */ INSERT INTO test_edge_cases (id, name) VALUES (30, 'BlockComment')",
			isDML: true,
		},
		{
			name:  "delete_block_cleanup",
			sql:   "DELETE FROM test_edge_cases WHERE id = 30",
			isDML: true,
		},

		// WITH (Common Table Expressions)
		{
			name:     "with_cte",
			sql:      "WITH cte AS (SELECT id, name FROM test_edge_cases) SELECT name FROM cte WHERE id = 1",
			isQuery:  true,
			minMySQL: "v8.0.0",
		},
		{
			name:     "with_cte_lowercase",
			sql:      "with cte as (select id, name from test_edge_cases) select name from cte where id = 1",
			isQuery:  true,
			minMySQL: "v8.0.0",
		},
	}

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			tu.SkipIf(t, handle == sakila.Cass, "Cassandra: not all of the statements are valid CQL")
			if handle == sakila.DBX {
				th.DBXWritable() // The statements below write with raw SQL.
			}
			if handle == sakila.BQ {
				th.BQWritable() // The statements below write with raw SQL.
			}

			// Register cleanup before any DDL runs, so the table is dropped
			// even if an early require.NoError aborts the test. DropTable
			// uses ifExists=true under the hood.
			t.Cleanup(func() { th.DropTable(src, tablefq.New("test_edge_cases")) })

			cfg, ok := driverCfgs[handle]
			if !ok {
				cfg = defaultCfg
			}

			tr := testrun.New(th.Context, t, nil)

			// Set format to JSON
			require.NoError(t, tr.Exec("config", "set", "format", "json"))

			tr.Reset().Add(*src)
			err := tr.Exec("ping")
			require.NoError(t, err, "source %s should be available: %s", handle, tr.Out)

			// Setup: Create test table and insert initial data
			tr.Reset()
			err = tr.Exec("sql", cfg.createSQL)
			require.NoError(t, err, "failed to create test table")

			tr.Reset()
			err = tr.Exec("sql", "INSERT INTO test_edge_cases (id, name) VALUES (1, 'Alice')")
			require.NoError(t, err, "failed to insert test data")

			// Run edge case tests
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					if tc.minMySQL != "" && handle == sakila.My && !th.DBSemverAtLeast(sakila.My, tc.minMySQL) {
						t.Skipf("%s requires MySQL >= %s", tc.name, tc.minMySQL)
					}

					tr.Reset()

					err := tr.Exec("sql", tc.sql)
					require.NoError(t, err, "failed to execute: %s", tc.sql)

					if tc.isQuery {
						var results []map[string]any
						tr.Bind(&results)
						// Just verify it's treated as a query (returns array)
						require.NotNil(t, results, "expected query results for: %s", tc.sql)
					} else {
						result := tr.BindMap()
						gotAffected, ok := result["rows_affected"].(float64)
						require.True(t, ok, "expected 'rows_affected' in output for: %s", tc.sql)
						require.Equal(t, cfg.wantDMLRowsAffected, int64(gotAffected),
							"expected rows_affected=%d, got %d for: %s",
							cfg.wantDMLRowsAffected, int64(gotAffected), tc.sql)
					}
				})
			}
		})
	}
}

// TestCmdSQL_Insert tests the "sq sql QUERY --insert=@dest.tbl" functionality,
// which executes a SQL query against one source and inserts the results into
// a table in another (or the same) source. This is a key feature for cross-database
// data transfer without requiring intermediate files.
//
// The test performs the following for each origin/destination database combination:
//  1. Creates an empty copy of the actor table in the destination database
//  2. Executes a SELECT query against the origin database's actor table
//  3. Uses --insert to pipe results directly into the destination table
//  4. Verifies all 200 actor rows were successfully transferred
//
// This exercises:
//   - Cross-database querying and insertion (e.g., SQLite → PostgreSQL)
//   - Same-database query-to-insert (e.g., PostgreSQL → PostgreSQL)
//   - The batch insert mechanism for efficiently transferring multiple rows
//   - Schema compatibility between different database engines
//   - The CLI's ability to manage multiple source connections simultaneously
//
// The test matrix pairs each engine with an embedded source (SQLite/DuckDB) as
// both origin (data source) and destination (insert target), plus same-source
// self-inserts. External x external cross pairs are excluded via
// sakila.CrossSourceDests: they don't scale (multiple external containers live
// at once, O(N^2) in the number of engines) and can't run under the per-engine
// CI model. See gh #964.
func TestCmdSQL_Insert(t *testing.T) {
	for _, origin := range sakila.SQLAll() {
		t.Run("origin_"+origin, func(t *testing.T) {
			for _, dest := range sakila.CrossSourceDests(origin) {
				t.Run("dest_"+dest, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					originSrc, destSrc := th.Source(origin), th.Source(dest)
					originTbl := sakila.TblActor

					if th.IsMonotable(originSrc) {
						originTbl = source.MonotableName
					}

					// To avoid dirtying the destination table, we make a copy
					// of it (without data).
					destTbl := th.CopyTable(true, destSrc, tablefq.New(sakila.TblActor), tablefq.T{}, false)

					tr := testrun.New(th.Context, t, nil).Add(*originSrc)
					if destSrc.Handle != originSrc.Handle {
						tr.Add(*destSrc)
					}

					insertTo := fmt.Sprintf("%s.%s", destSrc.Handle, destTbl)
					query := fmt.Sprintf("SELECT %s FROM %s", strings.Join(sakila.TblActorCols(), ", "), originTbl)

					err := tr.Exec("sql", "--insert="+insertTo, query)
					require.NoError(t, err)

					sink, err := th.QuerySQL(destSrc, nil, "select * from "+destTbl)
					require.NoError(t, err)
					require.Equal(t, sakila.TblActorCount, len(sink.Recs))
				})
			}
		})
	}
}

// TestCmdSQL_Insert_Synonym verifies that --insert can write to a table through
// a synonym. On SQL Server, the rows have a value for the table's identity
// column. See #2360.
func TestCmdSQL_Insert_Synonym(t *testing.T) {
	t.Parallel()

	for _, handle := range []string{sakila.MS, sakila.Ora} {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			tbl := th.CopyTable(true, src, tablefq.New(sakila.TblActor), tablefq.T{}, false)
			syn := stringz.UniqTableName("actor_syn")
			th.ExecSQL(src, "CREATE SYNONYM "+syn+" FOR "+tbl)
			t.Cleanup(func() { th.ExecSQL(src, "DROP SYNONYM "+syn) })

			tr := testrun.New(th.Context, t, nil).Add(*src)
			err := tr.Exec("sql", "--insert="+src.Handle+"."+syn,
				"SELECT "+strings.Join(sakila.TblActorCols(), ", ")+" FROM "+sakila.TblActor)
			require.NoError(t, err)
			require.EqualValues(t, sakila.TblActorCount, th.RowCount(src, tbl))
		})
	}
}

func TestCmdSQL_SelectFromUserDriver(t *testing.T) {
	t.Parallel()

	testCases := map[string][]struct {
		tblName  string
		wantRows int
		wantCols int
	}{
		testsrc.PplUD: {
			{tblName: "person", wantRows: 3, wantCols: 7},
			{tblName: "skill", wantRows: 6, wantCols: 3},
		},
		testsrc.RSSNYTLocalUD: {
			{tblName: "category", wantRows: 251, wantCols: 4},
			{tblName: "channel", wantRows: 1, wantCols: 7},
			{tblName: "item", wantRows: 45, wantCols: 9},
		},
	}

	for handle, wantTbls := range testCases {
		for _, wantTbl := range wantTbls {
			handle, wantTbl := handle, wantTbl
			t.Run(handle+"__"+wantTbl.tblName, func(t *testing.T) {
				t.Parallel()

				th := testh.New(t)
				src := th.Source(handle)

				tr := testrun.New(th.Context, t, nil).Add(*src)
				udDefs := testh.DriverDefsFrom(t, testsrc.PathDriverDefPpl, testsrc.PathDriverDefRSS)
				require.Len(t, udDefs, 2)
				for _, udDef := range udDefs {
					require.Empty(t, userdriver.ValidateDriverDef(udDef))
				}
				tr.Run.Config.Ext.UserDrivers = append(tr.Run.Config.Ext.UserDrivers, udDefs...)

				err := tr.Exec("sql", "--csv", "--header=false", "SELECT * FROM "+wantTbl.tblName)
				require.NoError(t, err)
				recs := tr.BindCSV()
				require.Equal(t, wantTbl.wantRows, len(recs),
					"expected %d rows in tbl {%s} but got %d", wantTbl.wantRows,
					wantTbl, len(recs))
				require.Equal(t, wantTbl.wantCols, len(recs[0]),
					"expected %d cols in tbl {%s} but got %d",
					wantTbl.wantCols, wantTbl, len(recs[0]))
			})
		}
	}
}

// TestCmdSQL_StdinQuery verifies that cmd sql can read from stdin.
func TestCmdSQL_StdinQuery(t *testing.T) {
	t.Parallel()

	flagIngestHeader := driver.OptIngestHeader.Flag().Name

	testCases := []struct {
		fpath     string
		tbl       string
		flags     map[string]string
		wantCount int
		wantErr   string // If non-empty, the error must contain it.
	}{
		{
			fpath:     proj.Abs(sakila.PathCSVActorNoHeader),
			flags:     map[string]string{flagIngestHeader: "false"},
			tbl:       source.MonotableName,
			wantCount: sakila.TblActorCount,
		},
		{
			fpath:     proj.Abs(sakila.PathCSVActor),
			flags:     map[string]string{flagIngestHeader: "true"},
			tbl:       source.MonotableName,
			wantCount: sakila.TblActorCount,
		},
		{
			fpath:     proj.Abs(sakila.PathXLSXActorHeader),
			flags:     map[string]string{flagIngestHeader: "true"},
			tbl:       sakila.TblActor,
			wantCount: sakila.TblActorCount,
		},
		{
			fpath:     proj.Abs(sakila.PathXLSXSubset),
			flags:     map[string]string{flagIngestHeader: "true"},
			tbl:       sakila.TblActor,
			wantCount: sakila.TblActorCount,
		},
		{
			// Parquet can't be read as a stream: the source is materialized
			// to a temp file (like sqlite/duckdb on stdin), then read by
			// DuckDB's read_parquet.
			fpath:     proj.Abs("drivers/parquet/testdata/actor.parquet"),
			tbl:       source.MonotableName,
			wantCount: 3,
		},
		{
			// The query is valid, so the error can only come from detection.
			fpath:   proj.Abs(fixt.UndetectablePath),
			tbl:     source.MonotableName,
			wantErr: "unable to detect type of stdin",
		},
	}

	for i, tc := range testCases {
		name := tu.Name(i, filepath.Base(filepath.Dir(tc.fpath)), filepath.Base(tc.fpath))
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := os.Open(tc.fpath)
			require.NoError(t, err)

			tr := testrun.New(context.Background(), t, nil).Hush()
			tr.Run.Stdin = f

			args := []string{"sql", "--header=false"} // Don't print the header in output
			for k, v := range tc.flags {
				args = append(args, fmt.Sprintf("--%s=%s", k, v))
			}
			args = append(args, "SELECT * FROM "+tc.tbl)

			err = tr.Exec(args...)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			results := tr.BindCSV()
			require.Equal(t, tc.wantCount, len(results))
		})
	}
}

func TestFlagActiveSource_sql(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil)

	// @sqlite will be the active source
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathSL3), "--handle", "@sqlite"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle", "@csv"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec(
		"sql",
		"--csv",
		"--no-header",
		`select * from actor`,
	))
	require.Len(t, tr.BindCSV(), sakila.TblActorCount)

	// Now, use flag.ActiveSrc to switch the source.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec(
		"sql",
		"--csv",
		"--no-header",
		"--src", "@csv",
		"select * from data",
	))
	require.Len(t, tr.BindCSV(), sakila.TblActorCount)

	// Double check that we didn't change the persisted active source
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("src", "--json"))
	require.Equal(t, "@sqlite", tr.BindMap()["handle"])
}

// TestSQL_ReadOnlyFlag_HappyPath verifies that --readonly succeeds against
// a DuckDB source for a SELECT statement.
func TestSQL_ReadOnlyFlag_HappyPath(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.Duck))
	err := tr.Exec("sql", "--readonly", "SELECT count(*) AS n FROM actor")
	require.NoError(t, err)
	require.Contains(t, tr.Out.String(), "200")
}

// TestSQL_ROAlias_HappyPath verifies the --ro alias behaves identically.
func TestSQL_ROAlias_HappyPath(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.Duck))
	err := tr.Exec("sql", "--ro", "SELECT count(*) AS n FROM actor")
	require.NoError(t, err)
	require.Contains(t, tr.Out.String(), "200")
}

// TestSQL_ReadOnlyAndAlias_BothSet verifies that specifying both flags
// is idempotent (no error).
func TestSQL_ReadOnlyAndAlias_BothSet(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.Duck))
	err := tr.Exec("sql", "--readonly", "--ro", "SELECT count(*) AS n FROM actor")
	require.NoError(t, err)
}

// TestSQL_ReadOnly_ConflictWithURL verifies that --readonly + a URL
// that explicitly says access_mode=READ_WRITE returns a conflict error
// (not a silent override).
func TestSQL_ReadOnly_ConflictWithURL(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Duck).Clone()
	src.Handle = "@sakila_duck_rw"
	src.Location = src.Location.WithText(src.Location.Reveal() + "?access_mode=READ_WRITE")

	tr := testrun.New(th.Context, t, nil).Add(*src)
	err := tr.Exec("sql", "--src", src.Handle, "--readonly", "SELECT 1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--readonly")
	require.Contains(t, err.Error(), "READ_WRITE")
	require.Contains(t, err.Error(), src.Handle)
}

// TestSQL_ROAlias_ConflictWithURL verifies the alias produces the same
// conflict error (error message names the canonical flag).
func TestSQL_ROAlias_ConflictWithURL(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Duck).Clone()
	src.Handle = "@sakila_duck_rw2"
	src.Location = src.Location.WithText(src.Location.Reveal() + "?access_mode=READ_WRITE")

	tr := testrun.New(th.Context, t, nil).Add(*src)
	err := tr.Exec("sql", "--src", src.Handle, "--ro", "SELECT 1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--readonly",
		"error message should name the canonical flag")
}

// TestSQL_ReadOnly_Stdin verifies that, with input on stdin and no --src,
// --readonly isn't checked against the configured active source, since the
// query runs against @stdin. With --src, the named source is checked, and
// its conflict is still reported. Stdin is a redirected file, or a pipe.
// See gh1809.
func TestSQL_ReadOnly_Stdin(t *testing.T) {
	t.Parallel()

	flagIngestHeader := driver.OptIngestHeader.Flag().Name
	testCases := []struct {
		name    string
		srcFlag bool
		pipe    bool
		wantErr bool
	}{
		{name: "no_src"},
		{name: "no_src_pipe", pipe: true},
		{name: "src", srcFlag: true, wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(sakila.Duck).Clone()
			src.Handle = "@sakila_duck_rw_stdin_" + tc.name
			src.Location = src.Location.WithText(src.Location.Reveal() + "?access_mode=READ_WRITE")

			f, err := os.Open(proj.Abs(sakila.PathCSVActor))
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })
			stdin := f
			if tc.pipe {
				pr, pw, pipeErr := os.Pipe()
				require.NoError(t, pipeErr)
				t.Cleanup(func() { _ = pr.Close() })
				go func() {
					_, _ = io.Copy(pw, f)
					_ = pw.Close()
				}()
				stdin = pr
			}

			// The RW source is the only one, so it's the active source.
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			tr.Run.Stdin = stdin

			args := []string{"sql", "--readonly", "--header=false", "--" + flagIngestHeader + "=true"}
			if tc.srcFlag {
				args = append(args, "--src", src.Handle)
			}
			args = append(args, "SELECT * FROM "+source.MonotableName)

			err = tr.Exec(args...)
			if tc.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), "--readonly")
				require.Contains(t, err.Error(), "READ_WRITE")
				require.Contains(t, err.Error(), src.Handle)
				return
			}

			require.NoError(t, err)
			require.Len(t, tr.BindCSV(), sakila.TblActorCount)
		})
	}
}

// TestSQL_ReadOnlyWithInsert_DestStaysRW verifies that --readonly applies
// only to the source side of an --insert operation: the destination must
// stay READ_WRITE so the INSERT itself succeeds. Mirrors the slq --insert
// pattern fixed by gh610.
func TestSQL_ReadOnlyWithInsert_DestStaysRW(t *testing.T) {
	t.Parallel()
	th := testh.New(t)

	// Source: shared duckdb fixture (RO is fine).
	src := th.Source(sakila.Duck)

	// Destination: temp-copy duckdb so we can write into it without
	// touching the shared fixture.
	srcPath := proj.Abs("drivers/duckdb/testdata/sakila.duckdb")
	dstPath := filepath.Join(tu.TempDir(t), "dest.duckdb")
	in, err := os.Open(srcPath)
	require.NoError(t, err)
	defer in.Close()
	out, err := os.Create(dstPath)
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())

	dest := &source.Source{
		Handle:   "@sakila_duck_dest",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+dstPath),
	}

	destTbl := "ro_insert_dest_" + t.Name()
	// DuckDB-safe table name (no slashes, etc.).
	destTbl = strings.ReplaceAll(destTbl, "/", "_")

	tr := testrun.New(th.Context, t, nil).Add(*src).Add(*dest)
	err = tr.Exec("sql", "--src", src.Handle, "--readonly",
		"--insert", dest.Handle+"."+destTbl,
		"SELECT first_name, last_name FROM actor LIMIT 3")
	require.NoError(t, err,
		"--readonly should apply to the source only; INSERT into dest must succeed")
}

// TestSQL_ReadOnly_SelfInsert verifies that --readonly still protects the
// source if --insert is into the same source. The SQL can write, although it
// returns rows to insert.
func TestSQL_ReadOnly_SelfInsert(t *testing.T) {
	t.Parallel()

	const (
		errSQLite = "attempt to write a readonly database"
		errDuckDB = "sql: --readonly can't be used with --insert into the same DuckDB source: @db"
	)
	testCases := []struct {
		name, params string
		typ          drivertype.Type
		wantWriteErr string
		wantReadErr  string
	}{
		{name: "sqlite", typ: drivertype.SQLite, wantWriteErr: errSQLite},
		{name: "sqlite_wal", typ: drivertype.SQLite, params: "?_journal_mode=WAL", wantWriteErr: errSQLite},
		{name: "sqlite_shared_cache", typ: drivertype.SQLite, params: "?cache=shared", wantWriteErr: errSQLite},
		{name: "duckdb", typ: drivertype.DuckDB, wantWriteErr: errDuckDB, wantReadErr: errDuckDB},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(source.Source{
				Handle: "@db",
				Location: location.Parse(tc.typ,
					tc.typ.String()+"://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "test.db"))+tc.params),
			})
			require.NoError(t, tr.Exec("sql", "--src=@db", "CREATE TABLE t AS SELECT 1 AS id"))

			for _, flg := range []string{"--readonly", "--ro"} {
				err := tr.Reset().Exec("sql", "--src=@db", flg, "--insert=@db.out",
					"INSERT INTO t VALUES (2) RETURNING id")
				require.ErrorContains(t, err, tc.wantWriteErr)
			}
			require.NoError(t, tr.Reset().Exec("sql", "--src=@db", "--csv", "--no-header", "SELECT id FROM t"))
			require.Equal(t, "1\n", tr.Out.String(), "the source must not change")

			// The insert itself works, if the driver supports it.
			err := tr.Reset().Exec("sql", "--src=@db", "--readonly", "--insert=@db.out", "SELECT id FROM t")
			if tc.wantReadErr != "" {
				require.EqualError(t, err, tc.wantReadErr)
				return
			}
			require.NoError(t, err)
			require.NoError(t, tr.Reset().Exec("sql", "--src=@db", "--csv", "--no-header", "SELECT id FROM out"))
			require.Equal(t, "1\n", tr.Out.String())
		})
	}
}

// TestSQL_ReadOnly_DuckDBAttach verifies that --readonly refuses SQL that
// attaches a DuckDB file for writing or imports a database, before it runs, and
// that a document source whose data is in DuckDB refuses it too (gh2322).
func TestSQL_ReadOnly_DuckDBAttach(t *testing.T) {
	t.Parallel()

	const (
		errAttach = " is opened read-only, but the SQL attaches a database for writing"
		errImport = " is opened read-only, but the SQL imports a database"
	)
	testCases := []struct {
		name string
		args []string
		// sql is the input. FILE is the path of the file of @other.
		sql     string
		wantErr string
		// want is the number of rows in @other.t afterward.
		want string
	}{
		{
			name: "statement", args: []string{"--src=@db", "--readonly"},
			sql:     "ATTACH 'FILE' AS q (READ_WRITE); INSERT INTO q.t VALUES (2)",
			wantErr: "sql: @db" + errAttach, want: "1",
		},
		{
			name: "query", args: []string{"--src=@db", "--ro"},
			sql:     "SELECT 1; ATTACH 'FILE' AS q (READ_WRITE); INSERT INTO q.t VALUES (2)",
			wantErr: "sql: @db" + errAttach, want: "1",
		},
		{
			name: "insert", args: []string{"--src=@db", "--readonly", "--insert=@dest.t"},
			sql:     "ATTACH 'FILE' AS q (READ_WRITE); INSERT INTO q.t VALUES (2) RETURNING id",
			wantErr: "sql: --insert can't be used with several statements", want: "1",
		},
		{
			name: "import", args: []string{"--src=@db", "--readonly"},
			sql: "IMPORT DATABASE 'x'", wantErr: "sql: @db" + errImport, want: "1",
		},
		{
			name: "access_mode", args: []string{"--src=@db", "--readonly"},
			sql:     "RESET access_mode; ATTACH 'FILE' AS q; INSERT INTO q.t VALUES (2)",
			wantErr: "sql: @db is opened read-only, but the SQL changes access_mode", want: "1",
		},
		{
			name: "explain_access_mode", args: []string{"--src=@db", "--readonly"},
			sql:     "EXPLAIN ANALYZE RESET access_mode; ATTACH 'FILE' AS q; INSERT INTO q.t VALUES (2)",
			wantErr: "sql: @db is opened read-only, but the SQL changes access_mode", want: "1",
		},
		{
			name: "connect", args: []string{"--src=@db", "--readonly"},
			sql:     "CONNECT 'FILE' (READ_WRITE)",
			wantErr: "sql: @db is opened read-only, but the SQL connects to a database for writing", want: "1",
		},
		{
			name: "unknown_statement", args: []string{"--src=@db", "--readonly"},
			sql:     "DESTROY EXTERNAL RESOURCE x",
			wantErr: "sql: @db is opened read-only, but the SQL couldn't be checked for writes", want: "1",
		},
		{
			name: "document", args: []string{"--src=@csv"},
			sql:     "SELECT 1; ATTACH 'FILE' AS q (READ_WRITE); INSERT INTO q.t VALUES (2)",
			wantErr: "sql: @csv" + errAttach, want: "1",
		},
		{
			name: "read_only_attach", args: []string{"--src=@db", "--readonly"},
			sql: "ATTACH 'FILE' AS q; SELECT * FROM q.t", want: "1",
		},
		{
			name: "no_flag", args: []string{"--src=@db"},
			sql: "ATTACH 'FILE' AS q; INSERT INTO q.t VALUES (2)", want: "2",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := tu.TempDir(t)
			fp := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
			require.NoError(t, os.WriteFile(filepath.Join(dir, "a.csv"), []byte("id\n1\n"), 0o600))

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Hush().Add(
				source.Source{
					Handle: "@db", Location: location.Parse(drivertype.DuckDB, "duckdb://"+fp("db.duckdb")),
				},
				source.Source{
					Handle:   "@other",
					Location: location.Parse(drivertype.DuckDB, "duckdb://"+fp("other.duckdb")),
				},
				source.Source{
					Handle: "@dest", Location: location.Parse(drivertype.SQLite, "sqlite3://"+fp("dest.db")),
				},
				source.Source{
					Handle: "@csv", Location: location.Parse(drivertype.CSV, filepath.Join(dir, "a.csv")),
				},
			).UseDuckDBScratch()
			for _, src := range []string{"@db", "@other"} {
				require.NoError(t, tr.Reset().Exec("sql", "--src="+src, "CREATE TABLE t AS SELECT 1 AS id"))
			}

			err := tr.Reset().Exec(append(append([]string{"sql"}, tc.args...),
				strings.ReplaceAll(tc.sql, "FILE", fp("other.duckdb")))...)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				require.NoFileExists(t, fp("dest.db"))
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, tr.Reset().Exec("sql", "--src=@other", "--csv", "--no-header", "SELECT count(*) FROM t"))
			require.Equal(t, tc.want, strings.TrimSpace(tr.Out.String()))
		})
	}
}

// TestSQL_ReadOnly_RejectsWrites verifies a write statement under --readonly
// surfaces DuckDB's native read-only error cleanly. Uses a temp copy of the
// shared fixture so the write attempt can't accidentally mutate it.
func TestSQL_ReadOnly_RejectsWrites(t *testing.T) {
	t.Parallel()
	th := testh.New(t)

	srcPath := proj.Abs("drivers/duckdb/testdata/sakila.duckdb")
	dstPath := filepath.Join(tu.TempDir(t), "sakila.duckdb")
	in, err := os.Open(srcPath)
	require.NoError(t, err)
	defer in.Close()
	out, err := os.Create(dstPath)
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())

	src := &source.Source{
		Handle:   "@sakila_duck_ro_reject",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+dstPath),
	}

	tr := testrun.New(th.Context, t, nil).Add(*src)
	err = tr.Exec("sql", "--src", src.Handle, "--readonly",
		"INSERT INTO actor (first_name, last_name) VALUES ('X', 'Y')")
	require.Error(t, err)
	msg := err.Error()
	require.True(t,
		strings.Contains(msg, "read-only") || strings.Contains(msg, "Cannot execute"),
		"unexpected error: %s", msg)
}

// TestSQL_ReadOnly_OverridesAutomatic is the gh788 repro: a location
// carrying access_mode=AUTOMATIC (which defaults to READ_WRITE for a local
// file) must not silently defeat --readonly. The explicit flag overrides
// AUTOMATIC to READ_ONLY, so the write must fail and the file stay intact.
func TestSQL_ReadOnly_OverridesAutomatic(t *testing.T) {
	t.Parallel()
	th := testh.New(t)

	srcPath := proj.Abs("drivers/duckdb/testdata/sakila.duckdb")
	dstPath := filepath.Join(tu.TempDir(t), "sakila.duckdb")
	in, err := os.Open(srcPath)
	require.NoError(t, err)
	defer in.Close()
	out, err := os.Create(dstPath)
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())

	src := &source.Source{
		Handle:   "@sakila_duck_auto",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+dstPath+"?access_mode=AUTOMATIC"),
	}

	tr := testrun.New(th.Context, t, nil).Add(*src)
	err = tr.Exec("sql", "--src", src.Handle, "--readonly",
		"INSERT INTO actor (first_name, last_name) VALUES ('X', 'Y')")
	require.Error(t, err,
		"--readonly must override access_mode=AUTOMATIC, rejecting the INSERT")
	msg := err.Error()
	require.True(t,
		strings.Contains(msg, "read-only") || strings.Contains(msg, "Cannot execute"),
		"unexpected error: %s", msg)

	// The actor table must be untouched.
	tr = testrun.New(th.Context, t, nil).Add(*src)
	require.NoError(t, tr.Exec("sql", "--src", src.Handle,
		"SELECT count(*) AS n FROM actor"))
	require.Contains(t, tr.Out.String(), "200")
}

// TestSQL_ReadOnly_SrcSchema_DoesNotModifyMtime mirrors the SLQ regression
// test: --src.schema triggers verifySourceCatalogSchema, which pre-opens
// the source via Grips.Open. Without hoisting the RO ctx flip ahead of
// determineSources, that pre-open caches a RW grip that subsequent RO
// opens silently reuse, defeating the --readonly intent.
func TestSQL_ReadOnly_SrcSchema_DoesNotModifyMtime(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	path := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	statBefore, err := os.Stat(path)
	require.NoError(t, err)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("sql", "--src", src.Handle, "--src.schema=main",
		"--readonly", "SELECT count(*) AS n FROM actor"))

	statAfter, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, statBefore.ModTime(), statAfter.ModTime(),
		"DuckDB file mtime must not change after sq sql --readonly --src.schema")
}

// TestSQL_ReadOnly_Insert_SrcSchema_SourceUntouched verifies the bug
// Copilot caught in round 2: --insert + --src.schema + --readonly was
// pre-opening the source RW (via verifySourceCatalogSchema's grips
// cache), defeating the source-side RO intent. After the fix
// (ephemeral RO open in verifySourceCatalogSchema), the source file
// mtime stays put while the destination is opened RW for the INSERT.
func TestSQL_ReadOnly_Insert_SrcSchema_SourceUntouched(t *testing.T) {
	t.Parallel()
	th := testh.New(t)

	src := th.Source(sakila.Duck)
	srcPath := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	// Separate temp-copy DuckDB destination so the INSERT has somewhere
	// to land without touching the shared fixture.
	fixturePath := proj.Abs("drivers/duckdb/testdata/sakila.duckdb")
	dstPath := filepath.Join(tu.TempDir(t), "dest.duckdb")
	in, err := os.Open(fixturePath)
	require.NoError(t, err)
	defer in.Close()
	out, err := os.Create(dstPath)
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())
	dest := &source.Source{
		Handle:   "@duck_dest_ro_insert_schema",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+dstPath),
	}
	destTbl := "ro_insert_schema_" + strings.ReplaceAll(t.Name(), "/", "_")

	srcStatBefore, err := os.Stat(srcPath)
	require.NoError(t, err)

	tr := testrun.New(th.Context, t, nil).Add(*src).Add(*dest)
	require.NoError(t, tr.Exec("sql",
		"--src", src.Handle, "--src.schema=main", "--readonly",
		"--insert", dest.Handle+"."+destTbl,
		"SELECT first_name, last_name FROM actor LIMIT 3"))

	srcStatAfter, err := os.Stat(srcPath)
	require.NoError(t, err)
	require.Equal(t, srcStatBefore.ModTime(), srcStatAfter.ModTime(),
		"DuckDB source file mtime must not change when --readonly + --insert + --src.schema")
}

// TestSQL_ReadOnly_Conflict_Preempted verifies the round-3 Copilot
// finding: the --readonly + URL access_mode=READ_WRITE conflict is
// surfaced BEFORE any file open, including the schema-validation
// pre-open triggered by --src.schema. Without the preflight, the
// file would briefly open RW (URL wins over the RO ctx) before the
// error fired, mutating the source mtime.
func TestSQL_ReadOnly_Conflict_Preempted(t *testing.T) {
	t.Parallel()
	th := testh.New(t)

	// Copy the shared fixture so we can stat its mtime without races
	// against parallel tests using the same shared file.
	fixturePath := proj.Abs("drivers/duckdb/testdata/sakila.duckdb")
	tmpPath := filepath.Join(tu.TempDir(t), "sakila.duckdb")
	in, err := os.Open(fixturePath)
	require.NoError(t, err)
	defer in.Close()
	out, err := os.Create(tmpPath)
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())

	src := &source.Source{
		Handle:   "@sakila_duck_conflict_preempt",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+tmpPath+"?access_mode=READ_WRITE"),
	}

	statBefore, err := os.Stat(tmpPath)
	require.NoError(t, err)

	tr := testrun.New(th.Context, t, nil).Add(*src)
	err = tr.Exec("sql", "--src", src.Handle, "--src.schema=main",
		"--readonly", "SELECT 1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--readonly")
	require.Contains(t, err.Error(), "READ_WRITE")

	statAfter, err := os.Stat(tmpPath)
	require.NoError(t, err)
	require.Equal(t, statBefore.ModTime(), statAfter.ModTime(),
		"mtime must not change: conflict must be preempted before any open")
}

// TestCmdSQL_Insert_BadQueryLeavesDestUntouched verifies that a failed
// "sq sql --insert" doesn't create a missing SQLite destination file
// (#1599). A query that fails when it runs fails before the destination is
// opened, and --src.schema with the destination as the source opens it
// read-only, which doesn't create the file.
func TestCmdSQL_Insert_BadQueryLeavesDestUntouched(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	testCases := []struct {
		name string
		// args returns the args that follow "sql --insert=@dest.out".
		args    func(destHandle string) []string
		wantErr string
	}{
		{
			name:    "runtime_error",
			args:    func(string) []string { return []string{"--src", src.Handle, "SELECT * FROM no_such_table"} },
			wantErr: "no such table",
		},
		{
			name: "src_schema_dest_is_src",
			args: func(destHandle string) []string {
				return []string{"--src", destHandle, "--src.schema", "main", "SELECT * FROM actor"}
			},
			wantErr: "database file does not exist",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tu.TempDir(t), "dest.db")
			dest := source.Source{
				Handle:   "@dest_" + stringz.Uniq8(),
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(path)),
			}

			tr := testrun.New(th.Context, t, nil).Add(*src, dest).Hush()
			args := append([]string{"sql", "--insert=" + dest.Handle + ".out"}, tc.args(dest.Handle)...)
			err := tr.Exec(args...)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
			require.NoFileExists(t, path)
		})
	}
}

// TestCmdInsert_ErrorPrefix verifies that SQL and SLQ identify the
// destination consistently whether the query or the destination writer fails.
func TestCmdInsert_ErrorPrefix(t *testing.T) {
	th := testh.New(t)
	src := source.Source{
		Handle:   "@seed_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "seed.db"))),
	}
	db := th.OpenDB(&src)
	_, err := db.ExecContext(th.Context, `CREATE TABLE seed (x INTEGER); INSERT INTO seed VALUES (-1)`)
	require.NoError(t, err)

	testCases := []struct {
		name    string
		args    func(string) []string
		wantErr string
	}{
		{
			name: "sql_query",
			args: func(target string) []string {
				return []string{"sql", "--src", src.Handle, "--insert=" + target, "SELECT * FROM no_such_table"}
			},
			wantErr: "no such table",
		},
		{
			name: "sql_writer",
			args: func(target string) []string {
				return []string{"sql", "--src", src.Handle, "--insert=" + target, "SELECT x FROM seed"}
			},
			wantErr: "CHECK constraint failed",
		},
		{
			name: "slq_writer",
			args: func(target string) []string {
				return []string{"slq", "--insert=" + target, src.Handle + ".seed"}
			},
			wantErr: "CHECK constraint failed",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// The subtest needs its own Helper, to close dest before its temp
			// dir is removed. On Windows, an open file can't be removed.
			th := testh.New(t)
			dest := source.Source{
				Handle:   "@dest_" + stringz.Uniq8(),
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "dest.db"))),
			}
			db := th.OpenDB(&dest)
			_, err := db.ExecContext(th.Context, `CREATE TABLE out (x INTEGER CHECK (x >= 0))`)
			require.NoError(t, err)

			target := dest.Handle + ".out"
			tr := testrun.New(th.Context, t, nil).Add(src, dest).Hush()
			err = tr.Exec(tc.args(target)...)
			require.ErrorContains(t, err, "insert "+target+" failed")
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestCmdSQL_Insert_NotQuery verifies that "sq sql --insert" returns an error,
// and doesn't panic, if the input returns no columns, whether or not the
// destination table exists. If the input is a statement such as DELETE, the
// source is unchanged (#2234).
func TestCmdSQL_Insert_NotQuery(t *testing.T) {
	testCases := []struct {
		name         string
		query        string
		wantErr      string
		wantSrcCount int
	}{
		{
			name:         "delete",
			query:        "DELETE FROM data",
			wantErr:      "--insert requires a query",
			wantSrcCount: 3,
		},
		{
			name:         "two_deletes",
			query:        "DELETE FROM data WHERE id = 1; DELETE FROM data",
			wantErr:      "--insert can't be used with several statements",
			wantSrcCount: 3,
		},
		{
			name:         "with_delete",
			query:        "WITH v AS (SELECT 1 AS n) DELETE FROM data WHERE id IN (SELECT n FROM v)",
			wantErr:      "--insert requires a query",
			wantSrcCount: 3,
		},
		{
			name:         "with_replace",
			query:        "WITH v AS (SELECT 4 AS n) REPLACE INTO data SELECT n FROM v",
			wantErr:      "--insert requires a query",
			wantSrcCount: 3,
		},
		{
			name:         "leading_semicolon_delete",
			query:        "; DELETE FROM data",
			wantErr:      "--insert requires a query",
			wantSrcCount: 3,
		},
		{
			name:         "create_table",
			query:        "CREATE TABLE data2 (id INTEGER)",
			wantErr:      "--insert requires a query",
			wantSrcCount: 3,
		},
		{
			name:         "select_then_delete",
			query:        "SELECT id FROM data; DELETE FROM data",
			wantErr:      "--insert can't be used with several statements",
			wantSrcCount: 3,
		},
	}

	for _, tc := range testCases {
		for _, destExists := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/dest_exists_%v", tc.name, destExists), func(t *testing.T) {
				th := testh.New(t)
				newSrc := func(name string) source.Source {
					return source.Source{
						Handle: "@" + name + "_" + stringz.Uniq8(),
						Location: location.Parse(drivertype.SQLite,
							"sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), name+".db"))),
					}
				}
				src, dest := newSrc("src"), newSrc("dest")

				srcDB, destDB := th.OpenDB(&src), th.OpenDB(&dest)
				_, err := srcDB.ExecContext(th.Context,
					"CREATE TABLE data (id INTEGER); INSERT INTO data VALUES (1), (2), (3)")
				require.NoError(t, err)
				wantTables := 0
				if destExists {
					wantTables = 1
					_, err = destDB.ExecContext(th.Context, "CREATE TABLE out (id INTEGER)")
					require.NoError(t, err)
				}

				tr := testrun.New(th.Context, t, nil).Add(src, dest).Hush()
				err = tr.Exec("sql", "--src", src.Handle, "--insert="+dest.Handle+".out", tc.query)
				require.ErrorContains(t, err, tc.wantErr)

				var got int
				require.NoError(t, srcDB.QueryRowContext(th.Context, "SELECT COUNT(*) FROM data").Scan(&got))
				require.Equal(t, tc.wantSrcCount, got)
				require.NoError(t, destDB.QueryRowContext(th.Context,
					"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'").Scan(&got))
				require.Equal(t, wantTables, got)
			})
		}
	}
}

// TestCmdSQL_Insert_ReturnsRows verifies that "sq sql --insert" accepts input
// that returns rows, even though its first word isn't that of a query.
func TestCmdSQL_Insert_ReturnsRows(t *testing.T) {
	const setup = "CREATE TABLE data (id INTEGER); INSERT INTO data VALUES (1), (2), (3)"

	testCases := []struct {
		name  string
		typ   drivertype.Type
		query string
		want  int // The number of rows, or -1 if there are several statements, which is an error.
	}{
		{
			name:  "temp_table",
			typ:   drivertype.SQLite,
			query: "CREATE TEMP TABLE x AS SELECT id FROM data; SELECT * FROM x",
			want:  -1,
		},
		{
			name:  "bracket_name",
			typ:   drivertype.SQLite,
			query: "CREATE TEMP TABLE x AS SELECT id AS [it's] FROM data; SELECT [it's] FROM x",
			want:  -1,
		},
		{
			name:  "delete_then_with",
			typ:   drivertype.SQLite,
			query: "DELETE FROM data WHERE id = 1; WITH x AS (SELECT id FROM data) SELECT * FROM x",
			want:  -1,
		},
		{name: "delete_returning", typ: drivertype.SQLite, query: "DELETE FROM data WHERE id > 1 RETURNING id", want: 2},
		{name: "paren_select", typ: drivertype.DuckDB, query: "(SELECT id FROM data)", want: 3},
		{
			name:  "dollar_quote",
			typ:   drivertype.DuckDB,
			query: "CREATE TEMP TABLE x AS SELECT $$it's$$ AS a; SELECT a, 'b' AS b FROM x",
			want:  -1,
		},
		{name: "summarize", typ: drivertype.DuckDB, query: "SUMMARIZE data", want: 1},
		{name: "pivot", typ: drivertype.DuckDB, query: "PIVOT data ON id USING count(*)", want: 1},
		{name: "set_then_select", typ: drivertype.DuckDB, query: "SET threads = 2; SELECT id FROM data", want: -1},
	}

	for _, tc := range testCases {
		t.Run(tc.typ.String()+"/"+tc.name, func(t *testing.T) {
			th := testh.New(t)
			dir := tu.TempDir(t)
			src := source.Source{
				Handle:   "@src_" + stringz.Uniq8(),
				Location: location.Parse(tc.typ, tc.typ.String()+"://"+filepath.ToSlash(filepath.Join(dir, "src.db"))),
			}
			dest := source.Source{
				Handle:   "@dest_" + stringz.Uniq8(),
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(dir, "dest.db"))),
			}

			// Close the source before running sq: DuckDB can't open a file
			// both read-write and read-only.
			drvr, err := th.Registry().DriverFor(src.Type())
			require.NoError(t, err)
			grip, err := drvr.Open(th.Context, &src, driver.ModeReadWrite)
			require.NoError(t, err)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context, setup)
			require.NoError(t, err)
			require.NoError(t, grip.Close())

			tr := testrun.New(th.Context, t, nil).Add(src, dest).Hush()
			err = tr.Exec("sql", "--src", src.Handle, "--insert="+dest.Handle+".out", tc.query)
			if tc.want < 0 {
				require.EqualError(t, err, "sql: --insert can't be used with several statements")
				return
			}
			require.NoError(t, err)

			tr = testrun.New(th.Context, t, tr)
			require.NoError(t, tr.Exec(dest.Handle+".out | count", "--no-header", "--text"))
			require.Equal(t, strconv.Itoa(tc.want), strings.TrimSpace(tr.Out.String()))
		})
	}
}

// TestCmdSQL_Insert_ReturnsRows_SQLServer is like TestCmdSQL_Insert_ReturnsRows,
// for T-SQL batches. It doesn't change the source.
func TestCmdSQL_Insert_ReturnsRows_SQLServer(t *testing.T) {
	for _, query := range []string{
		"DECLARE @n INT = 2; SELECT TOP (@n) actor_id FROM actor",
		"SET NOCOUNT ON SELECT TOP 2 actor_id FROM actor",
	} {
		t.Run(query, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.MS)
			dest := source.Source{
				Handle:   "@dest_" + stringz.Uniq8(),
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "dest.db"))),
			}

			tr := testrun.New(th.Context, t, nil).Add(*src, dest).Hush()
			require.NoError(t, tr.Exec("sql", "--src", src.Handle, "--insert="+dest.Handle+".out", query))

			tr = testrun.New(th.Context, t, tr)
			require.NoError(t, tr.Exec(dest.Handle+".out | count", "--no-header", "--text"))
			require.Equal(t, "2", strings.TrimSpace(tr.Out.String()))
		})
	}
}

// TestCmdSQL_Insert_SelfMissingFile pins the behavior of a self-insert from
// a SQLite source whose file doesn't exist: the source is the destination,
// so it's opened read-write, which creates the file. A query that names no
// table can seed a new database this way (#1599).
func TestCmdSQL_Insert_SelfMissingFile(t *testing.T) {
	th := testh.New(t)
	path := filepath.Join(tu.TempDir(t), "new.db")
	src := source.Source{
		Handle:   "@new_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(path)),
	}

	tr := testrun.New(th.Context, t, nil).Add(src).Hush()
	err := tr.Exec("sql", "--src", src.Handle, "--insert="+src.Handle+".out", "SELECT 1 AS x")
	require.NoError(t, err)
	require.FileExists(t, path)

	sink, err := th.QuerySQL(&src, nil, "SELECT * FROM out")
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
}

// TestCmd_SQLiteModeRO verifies that commands that write can't change a
// SQLite source whose location has mode=ro (#2209).
func TestCmd_SQLiteModeRO(t *testing.T) {
	const h = "@ro"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"sql_insert", []string{"sql", "--src", h, "INSERT INTO t VALUES (2)"}},
		{"sql_with_delete", []string{"sql", "--src", h, "WITH x AS (SELECT 1) DELETE FROM t"}},
		{"sql_insert_flag", []string{"sql", "--src", h, "--insert=" + h + ".t", "SELECT 2 AS id"}},
		{"slq_insert_flag", []string{h + ".t", "--insert=" + h + ".t"}},
		{"slq_insert_new_table", []string{h + ".t", "--insert=" + h + ".t2"}},
		{"tbl_truncate", []string{"tbl", "truncate", h + ".t"}},
		{"tbl_drop", []string{"tbl", "drop", h + ".t"}},
		{"tbl_copy", []string{"tbl", "copy", h + ".t", h + ".t2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := source.Source{
				Handle:   h,
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "test.db"))),
			}
			seed := testrun.New(th.Context, t, nil).Add(src).Hush()
			require.NoError(t, seed.Exec("sql", "--src", h, "CREATE TABLE t (id INTEGER)"))
			require.NoError(t, seed.Reset().Exec("sql", "--src", h, "INSERT INTO t VALUES (1)"))

			src.Location = src.Location.WithText(src.Location.Reveal() + "?mode=ro")
			tr := testrun.New(th.Context, t, nil).Add(src).Hush()
			err := tr.Exec(tc.args...)
			require.ErrorContains(t, err, "attempt to write a readonly database")

			require.NoError(t, tr.Reset().Exec("sql", "--src", h, "--csv", "--no-header", "SELECT id FROM t"))
			require.Equal(t, "1\n", tr.Out.String())
		})
	}
}

// TestSQL_ReadOnly_SQLite verifies that "sq sql --readonly" can read a SQLite
// source but not write to it, or to a file that the SQL attaches, whatever the
// location's params say (#2037).
func TestSQL_ReadOnly_SQLite(t *testing.T) {
	const (
		errReadOnly = "attempt to write a readonly database"
		errNotAuth  = "not authorized"
	)
	for _, params := range []string{
		"", "?mode=ro", "?mode=rw", "?mode=rwc", "?mode=memory&mode=rwc", "?cache=shared", "?_query_only=0",
		"?_journal_mode=WAL", "?_journal=WAL",
	} {
		t.Run(params, func(t *testing.T) {
			th := testh.New(t)
			dir := tu.TempDir(t)
			path := filepath.ToSlash(filepath.Join(dir, "test.db"))
			otherPath := filepath.ToSlash(filepath.Join(dir, "other.db"))
			newPath := filepath.ToSlash(filepath.Join(dir, "new.db"))
			newSrc := func(handle, path string) source.Source {
				return source.Source{
					Handle: handle, Location: location.Parse(drivertype.SQLite, "sqlite3://"+path),
				}
			}

			seed := newSrc("@seed", path)
			other := newSrc("@other", otherPath)
			db := newSrc("@db", path+params)
			tr := testrun.New(th.Context, t, nil).Add(seed, other, db).Hush()
			for _, h := range []string{"@seed", "@other"} {
				require.NoError(t, tr.Reset().Exec("sql", "--src", h, "CREATE TABLE t AS SELECT 1 AS id"))
			}

			before, err := os.ReadFile(path)
			require.NoError(t, err)

			attach := "ATTACH '" + path + "' AS x; "
			for _, tc := range []struct{ stmt, wantErr string }{
				{"INSERT INTO t VALUES (2)", errReadOnly},
				{"WITH x AS (SELECT 1) DELETE FROM t", errReadOnly},
				{"CREATE TABLE t2 (id INTEGER)", errReadOnly},
				{"CREATE TEMP TABLE t2 (id INTEGER)", errReadOnly},
				{attach + "DELETE FROM x.t", errReadOnly},
				{"ATTACH '" + otherPath + "' AS x; DELETE FROM x.t", errReadOnly},
				{"ATTACH '" + newPath + "' AS x; CREATE TABLE x.t (id INTEGER)", errReadOnly},

				// SQL can't undo the protection, or get around it.
				{"PRAGMA query_only = OFF; DELETE FROM t", errNotAuth},
				{attach + "PRAGMA Query_Only(0); DELETE FROM x.t", errNotAuth},
				{attach + "PRAGMA query_only = ''; DELETE FROM x.t", errNotAuth},
				{attach + "PRAGMA x.journal_mode = WAL", errNotAuth},
				{attach + "PRAGMA x.wal_checkpoint", errNotAuth},
			} {
				for _, flg := range []string{"--readonly", "--ro"} {
					err = tr.Reset().Exec("sql", "--src=@db", flg, tc.stmt)
					require.ErrorContains(t, err, tc.wantErr, "%s: %s", flg, tc.stmt)
				}
			}

			// These only read.
			for _, stmt := range []string{
				"PRAGMA journal_mode", "PRAGMA table_info(t)", "SELECT * FROM pragma_table_info('t')",
			} {
				require.NoError(t, tr.Reset().Exec("sql", "--src=@db", "--readonly", stmt), stmt)
			}

			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, before, after, "the file must not change")

			for _, h := range []string{"@db", "@other"} {
				require.NoError(t, tr.Reset().Exec("sql", "--src", h, "--readonly", "--csv", "--no-header",
					"SELECT id FROM t"))
				require.Equal(t, "1\n", tr.Out.String(), h)
			}

			// The flag applies only to the source, even if the destination is
			// the same file.
			for _, dest := range []string{"@other.out", "@seed.out"} {
				require.NoError(t, tr.Reset().Exec("sql", "--src=@db", "--readonly", "--insert="+dest,
					"SELECT id FROM t"), dest)
			}
		})
	}
}

// TestCmdInsert_SQLiteSameFile verifies that an --insert into the SQLite file
// that the query reads doesn't wait for the busy timeout each time that the
// insert outgrows SQLite's page cache (#2212). The small cache and the long
// timeout make the unfixed insert take far longer than the test allows.
func TestCmdInsert_SQLiteSameFile(t *testing.T) {
	const wantRows = 5000
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"sql_new_table", []string{"sql", "--src=@a", "--insert=@a.t2", "SELECT * FROM t"}},
		{"sql_other_handle", []string{"sql", "--src=@a", "--insert=@b.t2", "SELECT * FROM t"}},
		{"sql_same_table", []string{"sql", "--src=@a", "--insert=@a.t", "SELECT * FROM t"}},
		{"slq_new_table", []string{"@a.t", "--insert=@a.t2"}},
		{"slq_other_handle", []string{"@a.t", "--insert=@b.t2"}},
		{"slq_active_source", []string{".t", "--insert=@a.t2"}},
		// With cache=shared, another connection to the destination, opened
		// during the insert, would undo the fix (#2228).
		{"sql_shared_cache", []string{"sql", "--src=@a", "--insert=@shared.t2", "SELECT * FROM t"}},
		{"slq_shared_cache", []string{"@a.t", "--insert=@shared.t2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			path := filepath.ToSlash(filepath.Join(tu.TempDir(t), "test.db"))
			a := source.Source{
				Handle:   "@a",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+path+"?_cache_size=10&_busy_timeout=10000"),
			}
			b := a
			b.Handle = "@b"
			shared := a
			shared.Handle = "@shared"
			shared.Location = shared.Location.WithText(shared.Location.Reveal() + "&cache=shared")

			ctx, cancel := context.WithTimeout(th.Context, 60*time.Second)
			defer cancel()
			tr := testrun.New(ctx, t, nil).Add(a, b, shared).Hush()
			require.NoError(t, tr.Exec("src", "@a"))
			require.NoError(t, tr.Reset().Exec("sql", "--src=@a", `CREATE TABLE t AS
WITH RECURSIVE n(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM n WHERE id < 5000)
SELECT id, printf('%0100d', id) AS s FROM n`))

			start := time.Now()
			require.NoError(t, tr.Reset().Exec(tc.args...))
			require.Less(t, time.Since(start), 10*time.Second, "insert waited for the busy timeout")

			want := wantRows
			tbl := "t2"
			if tc.name == "sql_same_table" {
				want, tbl = 2*wantRows, "t"
			}
			require.NoError(t, tr.Reset().Exec("sql", "--src=@a", "--csv", "--no-header",
				"SELECT count(*), count(DISTINCT id) FROM "+tbl))
			require.Equal(t, fmt.Sprintf("%d,%d\n", want, wantRows), tr.Out.String())
		})
	}
}

// TestCmdInsert_SQLiteIngestDB is like TestCmdInsert_SQLiteSameFile, but
// the query is of a document source, and the destination is the database that
// the document is ingested into. So the query reads the destination's file,
// although its own source is the document (#2228).
func TestCmdInsert_SQLiteIngestDB(t *testing.T) {
	const wantRows = 5000
	th := testh.New(t)
	dir := tu.TempDir(t)

	// Generate the documents.
	gen := testrun.New(th.Context, t, nil).Hush().Add(source.Source{
		Handle:   "@gen",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(dir, "gen.db"))),
	})
	const genQuery = `WITH RECURSIVE n(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM n WHERE id < 5000)
SELECT id, printf('row%0100d', id) AS s FROM n`
	for _, format := range []string{"csv", "json", "xlsx"} {
		require.NoError(t, gen.Reset().Exec("sql", "--src=@gen", "--"+format,
			"--output="+filepath.Join(dir, "doc."+format), genQuery))
	}

	for _, typ := range []drivertype.Type{drivertype.CSV, drivertype.JSON, drivertype.XLSX} {
		for name, args := range map[string][]string{
			"sql": {"sql", "--src=@doc", "--insert=@ingest.t2", "SELECT * FROM " + source.MonotableName},
			"slq": {"@doc." + source.MonotableName, "--insert=@ingest.t2"},
		} {
			t.Run(typ.String()+"/"+name, func(t *testing.T) {
				th := testh.New(t)
				ctx, cancel := context.WithTimeout(th.Context, 20*time.Second)
				defer cancel()

				doc := source.Source{
					Handle:   "@doc",
					Location: location.Parse(typ, filepath.Join(dir, "doc."+typ.String())),
				}
				ingestDB := source.Source{
					Handle: "@ingest",
					Location: location.Parse(drivertype.SQLite,
						"sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "ingest.db"))+
							"?_cache_size=10&_busy_timeout=10000"),
				}
				tr := testrun.New(ctx, t, nil).Add(doc, ingestDB).Hush()
				tr.Run.IngestEngine = testh.ScratchEngine{
					ScratchEngine: sqlite3.ScratchEngine{},
					NewSourceFn: func(context.Context, string) (*source.Source, func() error, error) {
						return ingestDB.Clone(), func() error { return nil }, nil
					},
				}

				start := time.Now()
				require.NoError(t, tr.Exec(args...))
				require.Less(t, time.Since(start), 10*time.Second, "insert waited for the busy timeout")

				require.NoError(t, tr.Reset().Exec("sql", "--src=@ingest", "--csv", "--no-header",
					"SELECT count(*), count(DISTINCT id) FROM t2"))
				require.Equal(t, fmt.Sprintf("%d,%d\n", wantRows, wantRows), tr.Out.String())
			})
		}
	}
}

// TestCmdInspect_SQLiteMemory verifies that "sq inspect" works in each
// output format for an in-memory SQLite source, which has no file size.
func TestCmdInspect_SQLiteMemory(t *testing.T) {
	th := testh.New(t)
	path := filepath.Join(tu.TempDir(t), "mem.db")
	src := source.Source{
		Handle:   "@mem",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(path)+"?mode=memory"),
	}
	tr := testrun.New(th.Context, t, nil).Add(src).Hush()
	for _, format := range []string{"--text", "--json", "--yaml", "--markdown", "--html"} {
		for _, args := range [][]string{{"inspect", "@mem", format}, {"inspect", "@mem", "--overview", format}} {
			require.NoError(t, tr.Reset().Exec(args...), args)
			require.Contains(t, tr.Out.String(), "mem.db", args)
			if format == "--json" {
				require.NotContains(t, tr.Out.String(), `"size"`, args)
			}
		}
	}
}

// TestCmdAdd_SQLiteMissingFile verifies that "sq add" of a missing SQLite
// file fails if the location's mode doesn't allow the file to be created,
// and doesn't save the source (#2209).
func TestCmdAdd_SQLiteMissingFile(t *testing.T) {
	for _, tc := range []struct {
		query   string
		wantErr bool
	}{
		{"", false},
		{"?mode=rwc", false},
		{"?mode=rw", true},
		{"?mode=ro", true},
		{"?immutable=1", true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			path := filepath.Join(tu.TempDir(t), "new.db")
			tr := testrun.New(testh.New(t).Context, t, nil).Hush()
			err := tr.Exec("add", "--handle=@new", "sqlite3://"+filepath.ToSlash(path)+tc.query)
			if !tc.wantErr {
				require.NoError(t, err)
				require.FileExists(t, path)
				return
			}
			require.EqualError(t, err, "@new: database file does not exist")
			require.NoFileExists(t, path)
			require.NoError(t, tr.Reset().Exec("ls", "--json"))
			require.NotContains(t, tr.Out.String(), "@new")
		})
	}
}

// TestCmdInsert_FirstRowScanErrorLeavesDestUntouched verifies that an
// --insert whose query fails when scanning its first row doesn't create a
// missing SQLite destination file. The destination is opened only once the
// first row has been scanned (#1599).
func TestCmdInsert_FirstRowScanErrorLeavesDestUntouched(t *testing.T) {
	th := testh.New(t)

	// An INTEGER column holding a text value: the query runs, and the first
	// row then fails to scan into an int64.
	src := source.Source{
		Handle:   "@bad_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "bad.db"))),
	}
	db := th.OpenDB(&src)
	_, err := db.ExecContext(th.Context, `CREATE TABLE src (x INTEGER); INSERT INTO src VALUES ('bad_int')`)
	require.NoError(t, err)

	testCases := []struct {
		name string
		args func(destHandle string) []string
	}{
		{
			name: "sql",
			args: func(destHandle string) []string {
				return []string{"sql", "--src", src.Handle, "--insert=" + destHandle + ".out", "SELECT x FROM src"}
			},
		},
		{
			name: "slq",
			args: func(destHandle string) []string {
				return []string{"slq", "--insert=" + destHandle + ".out", src.Handle + ".src"}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tu.TempDir(t), "dest.db")
			dest := source.Source{
				Handle:   "@dest_" + stringz.Uniq8(),
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(path)),
			}

			tr := testrun.New(th.Context, t, nil).Add(src, dest).Hush()
			err := tr.Exec(tc.args(dest.Handle)...)
			require.Error(t, err)
			require.Contains(t, err.Error(), "bad_int")
			require.NoFileExists(t, path)
		})
	}
}

// TestCmdSQL_Insert_UntypedColumnKeepsValues verifies that --insert into a
// new table creates a column whose kind the query result doesn't declare as
// TEXT, and stores the values unchanged. The destination table is created
// when the insert writer opens, from the result's kinds before any row is
// converted: converting a row can set the kind of such a column from its
// value, which here would make the column INTEGER and store '001' as 1.
func TestCmdSQL_Insert_UntypedColumnKeepsValues(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	dest := source.Source{
		Handle:   "@dest_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "dest.db"))),
	}

	tr := testrun.New(th.Context, t, nil).Add(*src, dest).Hush()
	require.NoError(t, tr.Exec("sql", "--src", src.Handle, "--insert="+dest.Handle+".out",
		"SELECT 1 AS x UNION ALL SELECT '001'"))

	db := th.OpenDB(&dest)
	var declType string
	require.NoError(t, db.QueryRowContext(th.Context,
		`SELECT type FROM pragma_table_info('out') WHERE name = 'x'`).Scan(&declType))
	require.Equal(t, "TEXT", declType)

	rows, err := db.QueryContext(th.Context, `SELECT x FROM out ORDER BY rowid`)
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var v string
		require.NoError(t, rows.Scan(&v))
		got = append(got, v)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{"1", "001"}, got)
}

// TestCmdInsert_ServerDestOpenedBeforeQuery verifies that an --insert
// destination that isn't embedded SQL (SQLite, DuckDB) is opened before the
// query runs, for both sq sql --insert and sq --insert. So a destination
// that can't be opened fails before a query that writes to its source has
// run. Only an embedded SQL destination is opened lazily, since opening it
// can create its database file (#1599). The destination's location has an
// invalid port, so opening it fails while parsing the location, without
// connecting to a database.
func TestCmdInsert_ServerDestOpenedBeforeQuery(t *testing.T) {
	th := testh.New(t)

	src := source.Source{
		Handle:   "@seed_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "seed.db"))),
	}
	db := th.OpenDB(&src)
	_, err := db.ExecContext(th.Context, `CREATE TABLE seed (x INTEGER); INSERT INTO seed VALUES (1)`)
	require.NoError(t, err)

	dest := source.Source{
		Handle:   "@bad_pg_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.Pg, "postgres://u:p@127.0.0.1:invalid/sakila"),
	}

	t.Run("sql", func(t *testing.T) {
		// The query writes to the source. If it ran before the destination
		// was opened, seed.x would be 42.
		tr := testrun.New(th.Context, t, nil).Add(src, dest).Hush()
		err := tr.Exec("sql", "--src", src.Handle, "--insert="+dest.Handle+".out",
			"UPDATE seed SET x = 42 RETURNING x")
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid port")

		var x int
		require.NoError(t, db.QueryRowContext(th.Context, "SELECT x FROM seed").Scan(&x))
		require.Equal(t, 1, x, "the source query must not have run")
	})

	t.Run("slq", func(t *testing.T) {
		// An SLQ query can't write, so this query fails when it runs instead:
		// the error must be the destination's, from before the query ran.
		tr := testrun.New(th.Context, t, nil).Add(src, dest).Hush()
		err := tr.Exec("slq", "--insert="+dest.Handle+".out", src.Handle+".no_such_table")
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid port")
		require.NotContains(t, err.Error(), "no such table")
	})
}

// documentActorSources returns a CSV and a JSON document source, each
// containing the 200-row actor fixture. The CSV source is the testh temp
// copy; the JSON source reads the shared fixture directly because a
// document source is never written in place.
func documentActorSources(t *testing.T, th *testh.Helper) map[string]*source.Source {
	t.Helper()

	return map[string]*source.Source{
		"csv": th.Source(sakila.CSVActor),
		"json": {
			Handle:   "@sakila_json_actor_writetest",
			Location: location.Parse(drivertype.JSON, proj.Abs("drivers/json/testdata/actor.json")),
		},
		"parquet": th.Source(sakila.ParquetActor),
	}
}

func documentActorQuery(t *testing.T, tr *testrun.TestRun, handle, query string, extraArgs ...string) string {
	t.Helper()

	args := []string{"sql", "--src", handle, "--csv", "--header=false"}
	args = append(args, extraArgs...)
	args = append(args, query)
	require.NoError(t, tr.Exec(args...))
	return strings.TrimSpace(tr.OutString())
}

func documentActorCount(t *testing.T, tr *testrun.TestRun, handle string, extraArgs ...string) string {
	t.Helper()
	return documentActorQuery(t, tr, handle, "SELECT count(*) FROM data", extraArgs...)
}

// TestSQL_DocumentSource_QueryAllowed verifies that normal read queries
// against document sources continue to work, both normally and with
// --readonly.
func TestSQL_DocumentSource_QueryAllowed(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"csv", "json", "parquet"} {
		for _, mode := range []string{"default", "readonly"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				t.Parallel()

				th := testh.New(t)
				src := documentActorSources(t, th)[name]
				tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

				var extra []string
				if mode == "readonly" {
					extra = []string{"--readonly"}
				}
				require.Equal(t, "200", documentActorCount(t, tr, src.Handle, extra...))

				// Semicolons inside string literals and comments don't make
				// a statement multi-statement, so these queries still run.
				tr = tr.Reset()
				require.Equal(t, "a;b",
					documentActorQuery(t, tr, src.Handle, "SELECT 'a;b' AS s", extra...))
				tr = tr.Reset()
				require.Equal(t, "1", documentActorQuery(t, tr, src.Handle,
					"SELECT 1 AS n -- ; DELETE FROM data", extra...))
				tr = tr.Reset()
				require.Equal(t, "1", documentActorQuery(t, tr, src.Handle,
					"SELECT 1 AS n /* ; DELETE FROM data */", extra...))
			})
		}
	}
}

// TestSQL_DocumentSource_CachePathSpecialChars verifies that opening the
// ingest cache read-only escapes the cache path. A cache directory containing
// '#' must not truncate the path as a URI fragment, and a '%' sequence must
// not be decoded.
func TestSQL_DocumentSource_CachePathSpecialChars(t *testing.T) {
	specialDir := filepath.Join(tu.TempDir(t), "home#1%2F")
	require.NoError(t, os.Mkdir(specialDir, 0o700))
	t.Setenv("GOTMPDIR", specialDir)

	th := testh.New(t)
	src := documentActorSources(t, th)["csv"]
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.Contains(t, tr.Run.Files.CacheDir(), "home#1%2F")
	require.Equal(t, "200", documentActorCount(t, tr, src.Handle))
}

// TestSQL_DocumentSource_RejectsWrites is the regression test for
// https://github.com/neilotoole/sq/issues/1788: DML/DDL against a CSV or JSON
// document source must fail before it can mutate the document's backing
// ingest cache, both normally and with --readonly, and later queries must
// still see the original rows.
func TestSQL_DocumentSource_RejectsWrites(t *testing.T) {
	t.Parallel()

	writeStmts := map[string]string{
		"delete": "DELETE FROM data WHERE actor_id = 1",
		"insert": "INSERT INTO data (actor_id, first_name, last_name, last_update) " +
			"VALUES (9999, 'MALLORY', 'X', '2026-01-01T00:00:00Z')",
		"drop_table": "DROP TABLE data",
	}

	for _, name := range []string{"csv", "json", "parquet"} {
		for _, mode := range []string{"default", "readonly"} {
			for stmtName, stmt := range writeStmts {
				t.Run(name+"/"+mode+"/"+stmtName, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src := documentActorSources(t, th)[name]
					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

					// Warm the ingest cache and confirm the control query.
					require.Equal(t, "200", documentActorCount(t, tr, src.Handle))

					var extra []string
					if mode == "readonly" {
						extra = []string{"--readonly"}
					}
					args := append([]string{"sql", "--src", src.Handle}, extra...)
					args = append(args, stmt)
					tr = tr.Reset()
					err := tr.Exec(args...)
					require.Error(t, err, "write against document source must be rejected")
					require.Contains(t, err.Error(), "document source")
					require.Contains(t, err.Error(), "read-only")

					// The backing cache and subsequent query results are
					// unchanged: all 200 original actor rows are still there.
					tr = tr.Reset()
					require.Equal(t, "200", documentActorCount(t, tr, src.Handle))
					tr = tr.Reset()
					require.Equal(t, "1", documentActorQuery(t, tr, src.Handle,
						"SELECT count(*) FROM data WHERE actor_id = 1"))
				})
			}
		}
	}
}

// TestSQL_DocumentSource_CTEWritesDoNotMutateCache verifies that statements
// that begin with WITH but are actually DML (SQLite supports
// "WITH ... DELETE/INSERT/UPDATE") are refused against a document source, and
// that the cached rows stay intact. A WITH ... RETURNING write still runs as a
// query, so it is stopped by the read-only ingest cache instead.
func TestSQL_DocumentSource_CTEWritesDoNotMutateCache(t *testing.T) {
	t.Parallel()

	stmts := map[string]string{
		"delete": "WITH x AS (SELECT 1) DELETE FROM data WHERE actor_id = 1",
		"insert": "WITH x AS (SELECT 1) INSERT INTO data " +
			"(actor_id, first_name, last_name, last_update) " +
			"VALUES (9999, 'MALLORY', 'X', '2026-01-01T00:00:00Z')",
		"delete_returning": "WITH x AS (SELECT 1) DELETE FROM data WHERE actor_id = 1 RETURNING actor_id",
	}

	for _, name := range []string{"csv", "json"} {
		for stmtName, stmt := range stmts {
			t.Run(name+"/"+stmtName, func(t *testing.T) {
				t.Parallel()

				th := testh.New(t)
				src := documentActorSources(t, th)[name]
				tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

				require.Equal(t, "200", documentActorCount(t, tr, src.Handle))

				tr = tr.Reset()
				err := tr.Exec("sql", "--src", src.Handle, stmt)
				require.Error(t, err, "WITH-prefixed DML must not write the document cache")
				wantErr := "read-only"
				if stmtName == "delete_returning" {
					wantErr = "readonly"
				}
				require.Contains(t, err.Error(), wantErr)

				tr = tr.Reset()
				require.Equal(t, "200", documentActorCount(t, tr, src.Handle))
				tr = tr.Reset()
				require.Equal(t, "1", documentActorQuery(t, tr, src.Handle,
					"SELECT count(*) FROM data WHERE actor_id = 1"))
			})
		}
	}
}

// TestSQL_DocumentSource_MultiStatementWritesRejected is the regression test
// for the multi-statement bypass: go-sqlite3 executes every statement in a
// semicolon-separated string, so a leading SELECT previously allowed a
// trailing statement to turn off PRAGMA query_only and then write the cache.
// Such a write must fail and leave the cache unchanged, both normally and
// with --readonly.
func TestSQL_DocumentSource_MultiStatementWritesRejected(t *testing.T) {
	t.Parallel()

	stmts := map[string]string{
		"select_delete": "SELECT 1; DELETE FROM data WHERE actor_id = 1",
		"select_insert": "SELECT 1; INSERT INTO data " +
			"(actor_id, first_name, last_name, last_update) " +
			"VALUES (9999, 'MALLORY', 'X', '2026-01-01T00:00:00Z')",
		"select_drop_table": "SELECT 1; DROP TABLE data",
		"query_only_off_delete": "SELECT 1; PRAGMA query_only = OFF; " +
			"DELETE FROM data WHERE actor_id = 1",
		"query_only_fn_delete": "SELECT 1; PRAGMA query_only(OFF); " +
			"DELETE FROM data WHERE actor_id = 1",
	}

	for _, name := range []string{"csv", "json", "parquet"} {
		for _, mode := range []string{"default", "readonly"} {
			for stmtName, stmt := range stmts {
				t.Run(name+"/"+mode+"/"+stmtName, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src := documentActorSources(t, th)[name]
					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

					require.Equal(t, "200", documentActorCount(t, tr, src.Handle))

					args := []string{"sql", "--src", src.Handle}
					if mode == "readonly" {
						args = append(args, "--readonly")
					}
					args = append(args, stmt)
					tr = tr.Reset()
					err := tr.Exec(args...)
					require.Error(t, err, "a trailing write must fail for document sources")
					wantErr := "is read-only: only queries are supported"
					if stmtName == "query_only_fn_delete" && name != "parquet" {
						wantErr = "not authorized"
					}
					require.ErrorContains(t, err, wantErr)

					tr = tr.Reset()
					require.Equal(t, "200", documentActorCount(t, tr, src.Handle))
					tr = tr.Reset()
					require.Equal(t, "1", documentActorQuery(t, tr, src.Handle,
						"SELECT count(*) FROM data WHERE actor_id = 1"))
				})
			}
		}
	}
}

// TestSQL_Parquet_RejectsFileWrites verifies that SQL for a Parquet source can't
// write a file. DuckDB reads the Parquet file in place, and without the check, a
// COPY could overwrite it.
func TestSQL_Parquet_RejectsFileWrites(t *testing.T) {
	t.Parallel()

	const wantErr = "is read-only: only queries are supported"
	want, err := os.ReadFile(proj.Abs(sakila.PathParquetActor))
	require.NoError(t, err)

	// FILE is the path of the source's own file, and NEW is that of a new file.
	for stmtName, stmt := range map[string]string{
		"copy_own":        "COPY (SELECT 1) TO 'FILE' (FORMAT parquet)",
		"copy_new":        "COPY data TO 'NEW'",
		"explain_analyze": "EXPLAIN ANALYZE COPY (SELECT 1) TO 'FILE' (FORMAT parquet)",
		"explain_options": "EXPLAIN (ANALYZE, FORMAT json) COPY (SELECT 1) TO 'NEW'",
		"second":          "SELECT 1; COPY (SELECT 1) TO 'NEW'",
		"export":          "EXPORT DATABASE 'NEW'",
		"attach":          "ATTACH 'NEW' AS x",
		"pragma":          "PRAGMA profiling_output = 'NEW'",
	} {
		for _, mode := range []string{"default", "readonly", "insert", "script"} {
			t.Run(stmtName+"/"+mode, func(t *testing.T) {
				t.Parallel()

				dir := filepath.ToSlash(tu.TempDir(t))
				fpath, newPath := dir+"/actor.parquet", dir+"/new"
				require.NoError(t, os.WriteFile(fpath, want, 0o600))
				src := source.Source{Handle: "@pq", Location: location.Parse(drivertype.Parquet, fpath)}
				dest := source.Source{
					Handle:   "@dest",
					Location: location.Parse(drivertype.SQLite, "sqlite3://"+dir+"/dest.db"),
				}
				stmt := strings.NewReplacer("FILE", fpath, "NEW", newPath).Replace(stmt)

				args, wantErr := []string{"sql", "--src", src.Handle}, wantErr
				switch mode {
				case "readonly":
					args = append(args, "--readonly", stmt)
				case "insert":
					args = append(args, "--insert", dest.Handle+".t", stmt)
				case "script":
					script := dir + "/script.sql"
					require.NoError(t, os.WriteFile(script, []byte(stmt), 0o600))
					args = append(args, "--script", script)
				default:
					args = append(args, stmt)
				}

				tr := testrun.New(testh.New(t).Context, t, nil).Hush().Add(src, dest)
				require.ErrorContains(t, tr.Exec(args...), wantErr)
				require.NoFileExists(t, newPath)
				require.NoDirExists(t, newPath)
				got, err := os.ReadFile(fpath)
				require.NoError(t, err)
				require.True(t, bytes.Equal(want, got), "the source's file is unchanged")
			})
		}
	}
}

// TestSQL_Parquet_DuckDBQueries verifies that the queries that only DuckDB has
// work for a Parquet source.
func TestSQL_Parquet_DuckDBQueries(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.ParquetActor)
	for _, query := range []string{
		"SUMMARIZE data", "PIVOT data ON first_name", "FROM data", "TABLE data", "DESCRIBE data",
		"EXPLAIN ANALYZE SELECT * FROM data", "PRAGMA table_info('data')",
	} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			require.NotEmpty(t, documentActorQuery(t, tr, src.Handle, query))
		})
	}
}

// TestSQL_DocumentSource_InsertRejectsWrites verifies that sq sql --insert
// can't write to a document source's ingest cache either, whether the source
// was already ingested or not (gh2037). A query still inserts its rows.
func TestSQL_DocumentSource_InsertRejectsWrites(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		stmt    string
		wantErr string // Empty if the insert succeeds.
	}{
		{name: "query", stmt: "SELECT actor_id FROM data"},
		{name: "delete", stmt: "DELETE FROM data", wantErr: "only queries are supported"},
		{
			name:    "with_delete",
			stmt:    "WITH x AS (SELECT 1) DELETE FROM data RETURNING actor_id",
			wantErr: "readonly",
		},
		{
			name:    "select_delete",
			stmt:    "SELECT actor_id FROM data; DELETE FROM data",
			wantErr: "can't be used with several statements",
		},
	}

	for _, name := range []string{"csv", "json"} {
		for _, cached := range []bool{true, false} {
			for _, tc := range testCases {
				t.Run(fmt.Sprintf("%s/cached=%v/%s", name, cached, tc.name), func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src := documentActorSources(t, th)[name]
					dest := source.Source{
						Handle: "@dest",
						Location: location.Parse(drivertype.SQLite,
							"sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "dest.db"))),
					}
					tr := testrun.New(th.Context, t, nil).Hush().Add(*src, dest)
					if cached {
						require.Equal(t, "200", documentActorCount(t, tr, src.Handle))
						tr = tr.Reset()
					}

					err := tr.Exec("sql", "--src", src.Handle, "--insert", dest.Handle+".t", tc.stmt)
					if tc.wantErr == "" {
						require.NoError(t, err)
						tr = tr.Reset()
						require.Equal(t, "200", documentActorQuery(t, tr, dest.Handle, "SELECT count(*) FROM t"))
					} else {
						require.Error(t, err)
						require.Contains(t, err.Error(), tc.wantErr)
					}

					tr = tr.Reset()
					require.Equal(t, "200", documentActorCount(t, tr, src.Handle))
				})
			}
		}
	}
}

// TestSQL_DocumentSource_UncachedWritesRejected verifies that a write also
// fails if the source's data isn't cached: with the ingest cache off, and
// for a source on stdin.
func TestSQL_DocumentSource_UncachedWritesRejected(t *testing.T) {
	t.Parallel()

	const stmt = "WITH x AS (SELECT 1) DELETE FROM data RETURNING 1"
	th := testh.New(t)
	src := th.Source(sakila.CSVActor)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	err := tr.Exec("sql", "--src", src.Handle, "--"+driver.OptIngestCache.Flag().Name, stmt)
	require.ErrorContains(t, err, "readonly")

	tr = testrun.New(th.Context, t, nil).Hush().PipeStdin("a,b\n1,2\n")
	err = tr.Exec("sql", "--ingest.driver=csv", stmt)
	require.ErrorContains(t, err, "readonly")
}

// TestSQL_DocumentSource_DuckDBScratch verifies that a document source is
// protected in the same way if it's ingested into DuckDB (gh2037).
func TestSQL_DocumentSource_DuckDBScratch(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	srcs := documentActorSources(t, th)
	delete(srcs, "parquet") // It isn't ingested.
	srcs["xlsx"] = th.Source(sakila.XLSX)

	for name, src := range srcs {
		tbl := source.MonotableName
		if src.Type() == drivertype.XLSX {
			tbl = sakila.TblActor
		}
		newRun := func(t *testing.T) *testrun.TestRun {
			t.Helper()
			return testrun.New(th.Context, t, nil).Hush().Add(*src).UseDuckDBScratch()
		}

		t.Run(name+"/query", func(t *testing.T) {
			t.Parallel()
			require.Equal(t, "200", documentActorQuery(t, newRun(t), src.Handle, "SELECT count(*) FROM "+tbl))
		})
		for _, insert := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/write/insert=%v", name, insert), func(t *testing.T) {
				t.Parallel()
				tr := newRun(t)
				args := []string{"sql", "--src", src.Handle}
				if insert {
					dest := source.Source{
						Handle: "@dest",
						Location: location.Parse(drivertype.SQLite,
							"sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "dest.db"))),
					}
					tr.Add(dest)
					args = append(args, "--insert", dest.Handle+".t")
				}
				err := tr.Exec(append(args,
					"WITH x AS (SELECT 1) DELETE FROM "+tbl+" RETURNING actor_id")...)
				require.ErrorContains(t, err, "read-only")
			})
		}
	}
}

// TestSLQ_DocumentSource_DuckDBScratch verifies that with DuckDB as the scratch
// database, a document source can be used in a command that opens several
// databases: a cross-source join, and a diff of two document sources.
func TestSLQ_DocumentSource_DuckDBScratch(t *testing.T) {
	t.Parallel()

	const joinOn = ", .a.actor_id == .b.actor_id) | count"
	th := testh.New(t)
	csvSrc, xlsxSrc, sqliteSrc := th.Source(sakila.CSVActor), th.Source(sakila.XLSX), th.Source(sakila.SL3)

	testCases := []struct {
		name string
		args []string
		want string // Expected output, or empty to check only for success.
	}{
		{
			name: "join_document_first",
			args: []string{"slq", "--csv", "--header=false", "@sakila_csv_actor.data:a | join(@sakila_sl3.actor:b" + joinOn},
			want: "200",
		},
		{
			name: "join_document_second",
			args: []string{"slq", "--csv", "--header=false", "@sakila_sl3.actor:a | join(@sakila_csv_actor.data:b" + joinOn},
			want: "200",
		},
		{
			name: "join_documents",
			args: []string{"slq", "--csv", "--header=false", "@sakila_xlsx.actor:a | join(@sakila_csv_actor.data:b" + joinOn},
			want: "200",
		},
		{name: "diff", args: []string{"diff", "--data", "@sakila_xlsx.actor", "@sakila_csv_actor.data"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tr := testrun.New(th.Context, t, nil).Hush().Add(*csvSrc, *xlsxSrc, *sqliteSrc).UseDuckDBScratch()
			require.NoError(t, tr.Exec(tc.args...))
			if tc.want != "" {
				require.Equal(t, tc.want, strings.TrimSpace(tr.OutString()))
			}
		})
	}
}

// TestSLQ_DocumentSource_SelfJoin verifies that a document source can be used
// twice in one query, on both a fresh ingest and a cache hit.
func TestSLQ_DocumentSource_SelfJoin(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.CSVActor)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	for range 2 {
		require.NoError(t, tr.Exec("slq", "--csv", "--header=false",
			src.Handle+".data:a | join(.data:b, .a.actor_id == .b.actor_id) | count"))
		require.Equal(t, "200", strings.TrimSpace(tr.OutString()))
		tr = tr.Reset()
	}
}

// TestCmdSQL_Insert_FlagsNotAppliedToDest verifies that sq sql applies
// option flags to the source it queries, but not to the --insert
// destination (gh1811). See TestCmdSLQ_Insert_FlagsNotAppliedToDest.
func TestCmdSQL_Insert_FlagsNotAppliedToDest(t *testing.T) {
	t.Parallel()

	ansiMode := databricks.OptAnsiMode
	th := testh.New(t)
	origin, dest := th.Source(sakila.SL3), th.Source(sakila.Duck)
	destTbl := stringz.UniqSuffix("copy")

	tr := testrun.New(th.Context, t, nil).Add(*origin, *dest).Hush()
	require.NoError(t, tr.Exec("sql", "--src", origin.Handle, "--"+ansiMode.Flag().Name+"=false",
		"--insert="+dest.Handle+"."+destTbl, "SELECT actor_id FROM actor LIMIT 1"))

	coll := tr.Run.Config.Collection
	gotOrigin, err := coll.Get(origin.Handle)
	require.NoError(t, err)
	gotDest, err := coll.Get(dest.Handle)
	require.NoError(t, err)
	require.True(t, ansiMode.IsSet(gotOrigin.Options), "origin has the flag")
	require.False(t, ansiMode.IsSet(gotDest.Options), "dest has the flag")
}

// TestInsertDocumentDestRejected verifies that a document source can't be
// the destination of --insert, in sq sql or the query command: the document
// drivers are read-only, as an insert would change only the source's ingest
// cache, not the document (gh1788). The ingest flag cases are those of
// gh1811, where the rows went to a different cache, or to none.
func TestInsertDocumentDestRejected(t *testing.T) {
	t.Parallel()

	const sqlQuery = "SELECT 1 AS actor_id, 'MALLORY' AS first_name, 'X' AS last_name, " +
		"'2026-01-01T00:00:00Z' AS last_update"

	testCases := []struct {
		name string
		args func(origin, dest string) []string
	}{
		{
			name: "sql",
			args: func(origin, dest string) []string {
				return []string{"sql", "--src", origin, "--insert=" + dest + ".data", sqlQuery}
			},
		},
		{
			name: "slq",
			args: func(origin, dest string) []string {
				return []string{origin + ".actor | .[0:1]", "--insert=" + dest + ".data"}
			},
		},
		{
			name: "slq_ingest_header_false",
			args: func(origin, dest string) []string {
				return []string{
					origin + ".actor | .[0:1]", "--insert=" + dest + ".data",
					"--" + driver.OptIngestHeader.Flag().Name + "=false",
				}
			},
		},
		{
			name: "slq_no_cache",
			args: func(origin, dest string) []string {
				return []string{
					origin + ".actor | .[0:1]", "--insert=" + dest + ".data",
					"--" + driver.OptIngestCache.Flag().Name,
				}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			origin := th.Source(sakila.SL3)
			dest := th.Source(sakila.CSVActor)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*origin).Add(*dest)

			err := tr.Exec(tc.args(origin.Handle, dest.Handle)...)
			require.Error(t, err)
			require.ErrorIs(t, err, errors.ErrUnsupported)
			require.Contains(t, err.Error(), dest.Handle)
			require.Contains(t, err.Error(), "read-only")

			tr = tr.Reset()
			require.Equal(t, "200", documentActorCount(t, tr, dest.Handle))
		})
	}
}

// TestCmdSQL_RqliteVacuum exercises VACUUM through sq sql against the rqlite
// integration source. Its rows-affected value is intentionally not asserted:
// SQLite leaves changes() unchanged for VACUUM, as tracked in gh1661.
func TestCmdSQL_RqliteVacuum(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.RQ)
	tr := testrun.New(th.Context, t, nil)
	tr.Add(*src)
	for _, query := range []string{"VACUUM", "-- lead\n/* block */ vacuum main;"} {
		tr.Reset()
		require.NoError(t, tr.Exec("sql", "--", query))
	}
}
