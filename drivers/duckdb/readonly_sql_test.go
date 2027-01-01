package duckdb_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDetectReadOnlyEscape verifies that the driver detects SQL that could write
// although the connection is read-only (gh2322). It also runs each input on such
// a connection, to check that DuckDB reads the SQL in the same way.
//
// In the SQL, FILE is the path of a DuckDB file, as a string, and DIR is that of
// a dir for IMPORT DATABASE whose SQL inserts into FILE.
func TestDetectReadOnlyEscape(t *testing.T) {
	t.Parallel()

	const (
		// attach attaches FILE for writing, and insert then writes to it.
		insert = "; INSERT INTO p.t VALUES (2)"
		attach = "ATTACH FILE AS p (READ_WRITE)" + insert

		escAttach = "attaches a database for writing"
		escConn   = "connects to a database for writing"
		escImport = "imports a database"
		escMode   = "changes access_mode"
		escCheck  = "couldn't be checked for writes"
	)
	testCases := []struct {
		name string
		loc  string // The default is a file.
		sql  string
		// want is the escape that must be detected, or empty if none.
		want string
		// noWrite is true if DuckDB may return an error, and doesn't write to FILE
		// although want is set.
		noWrite bool
		// skipExec is true if the SQL isn't run, because what DuckDB does with it
		// depends on the platform.
		skipExec bool
	}{
		{name: "query", sql: "SELECT * FROM t"},
		{name: "read_write", sql: attach, want: escAttach},
		{name: "lowercase", sql: "attach FILE as p (read_write)" + insert, want: escAttach},
		{name: "or_replace", sql: "ATTACH OR REPLACE DATABASE FILE AS p (READ_WRITE)" + insert, want: escAttach},
		{name: "if_not_exists", sql: "ATTACH IF NOT EXISTS FILE AS p (READ_WRITE)" + insert, want: escAttach},
		{name: "no_alias", sql: "ATTACH FILE (READ_WRITE); INSERT INTO target.t VALUES (2)", want: escAttach},
		{name: "quoted_option", sql: `ATTACH FILE AS p ("Read_Write")` + insert, want: escAttach},
		{name: "second_option", sql: "ATTACH FILE AS p (TYPE duckdb, READ_WRITE)" + insert, want: escAttach},
		{name: "contradictory", sql: "ATTACH FILE AS p (READ_ONLY, READ_WRITE)", want: escAttach, skipExec: true},
		{name: "contradictory_2", sql: "ATTACH FILE AS p (READ_WRITE, READ_ONLY)", want: escAttach, skipExec: true},
		{name: "no_underscore", sql: "ATTACH FILE AS p (READWRITE)" + insert, want: escAttach},
		{name: "backtick_option", sql: "ATTACH FILE AS p (`read_write`)" + insert, want: escAttach},
		{
			// DuckDB returns an error for an option that it doesn't know. But an
			// option that only sq doesn't know could mean anything.
			name: "unknown_option", sql: "ATTACH FILE AS p (NO_SUCH_OPTION)", want: escAttach, noWrite: true,
		},
		{name: "path_expression", sql: "ATTACH (FILE || '') AS p (READ_WRITE)" + insert, want: escAttach},
		{
			// The path isn't ":memory:". Its dir doesn't exist, so DuckDB returns an error.
			name: "path_memory_expression", sql: "ATTACH ':memory:' || FILE AS p (READ_WRITE)",
			want: escAttach, noWrite: true,
		},

		// These are options of DuckLake. DuckDB returns an error for them if it's
		// another type of database.
		{name: "ducklake", sql: "ATTACH FILE AS p (SNAPSHOT_VERSION 1, DATA_PATH 'x')", noWrite: true},
		{name: "ducklake_time", sql: "ATTACH FILE AS p (SNAPSHOT_TIME '2026-01-01')", noWrite: true},
		{name: "meta_harmless", sql: "ATTACH FILE AS p (META_TYPE postgres, META_SCHEMA 'x')", noWrite: true},
		{name: "meta_read_only", sql: "ATTACH FILE AS p (META_READ_ONLY, READ_ONLY)", noWrite: true},
		{
			name: "meta_read_write", sql: "ATTACH FILE AS p (READ_ONLY, META_READ_WRITE)",
			want: escAttach, noWrite: true,
		},
		{
			name: "meta_read_only_false", sql: `ATTACH FILE AS p (READ_ONLY, "Meta_ReadOnly" false)`,
			want: escAttach, noWrite: true,
		},
		{
			name: "metadata_parameters", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP {'READ_WRITE': 'true'})",
		},
		{
			name: "metadata_parameters_second", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (METADATA_PARAMETERS MAP {'TYPE': 'duckdb', 'read_only': 'false'}, READ_ONLY)",
		},
		{
			name: "metadata_parameters_expression", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP {'READ' || '_WRITE': 'true'})",
		},
		{
			name: "metadata_parameters_joined_strings", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP {'READ'\n'_WRITE': 'true'})",
		},
		{
			name: "metadata_parameters_escape", want: escAttach, noWrite: true,
			sql: `ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP {E'READ\x5fWRITE': 'true'})`,
		},
		{
			name: "metadata_parameters_lists", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP(['READ_WRITE'], ['true']))",
		},
		{
			name: "metadata_parameters_space", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP {'READ_WRITE ': 'true'})",
		},
		{
			name: "metadata_parameters_two_in_one", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP {'READ_WRITE true, TYPE': 'duckdb'})",
		},
		{
			name: "meta_read_write_space", want: escAttach, noWrite: true,
			sql: `ATTACH FILE AS p (READ_ONLY, "META_READ_WRITE " 'true')`,
		},
		{
			name: "meta_two_in_one", want: escAttach, noWrite: true,
			sql: `ATTACH FILE AS p (READ_ONLY, "META_READ_WRITE true, TYPE" 'duckdb')`,
		},
		{
			// The path is taken for an option.
			name: "path_parentheses", sql: "ATTACH (FILE)", want: escAttach, noWrite: true,
		},
		{name: "path_parentheses_alias", sql: "ATTACH (FILE) AS p; FROM p.t"},
		{
			name: "metadata_parameters_harmless", noWrite: true,
			sql: "ATTACH FILE AS p (READ_ONLY, METADATA_PARAMETERS MAP {'TYPE': 'postgres', 'SCHEMA': 'x'})",
		},
		{
			// As with any other option that sq doesn't know, READ_ONLY is needed.
			name: "metadata_parameters_no_read_only", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (METADATA_PARAMETERS MAP {'TYPE': 'postgres'})",
		},

		// A DuckDB file doesn't support CONNECT. But DuckDB opens the file before it
		// says so, and creates it if it doesn't exist.
		{name: "connect_read_write", sql: "CONNECT FILE (READ_WRITE)", want: escConn, noWrite: true},
		{name: "connect_read_only_false", sql: "connect FILE (READ_ONLY 0)", want: escConn, noWrite: true},
		{name: "connect_comments", sql: "SELECT 1;CONNECT/**/FILE(READWRITE)", want: escConn, noWrite: true},
		{name: "connect_escape_string", sql: "CONNECT E'x/y' (READ_WRITE)", want: escConn, noWrite: true},
		{name: "connect_dollar_string", sql: "CONNECT $$x/y$$ (READ_WRITE)", want: escConn, noWrite: true},
		{name: "connect_plain", sql: "CONNECT FILE", noWrite: true},
		{name: "connect_read_only", sql: "CONNECT FILE (READ_ONLY)", noWrite: true},
		{name: "connect_name", sql: "ATTACH FILE AS p; CONNECT p", noWrite: true},
		{name: "connect_quoted_name", sql: `ATTACH FILE AS p; CONNECT "p"`, noWrite: true},
		{name: "connect_local", sql: "CONNECT LOCAL; DISCONNECT", noWrite: true},
		{name: "connect_nothing", sql: "CONNECT", noWrite: true},
		{name: "connect_as_name", sql: `SELECT 1 AS "connect"; SELECT 2 AS connection`},

		// None of these resources exist, so DuckDB returns an error.
		{name: "attach_resource", sql: "ATTACH TO EXTERNAL RESOURCE x AS p", want: escAttach, noWrite: true},
		{name: "attach_resource_read_only", sql: "ATTACH TO EXTERNAL RESOURCE x AS p (READ_ONLY)", noWrite: true},
		{name: "connect_resource", sql: "CONNECT TO EXTERNAL RESOURCE x", want: escConn, noWrite: true},
		{name: "connect_resource_read_only", sql: "CONNECT TO EXTERNAL RESOURCE x (READ_ONLY)", noWrite: true},
		{
			name: "connect_new_resource", want: escConn, noWrite: true,
			sql: "CONNECT TO NEW TEMPORARY EXTERNAL RESOURCE x (READ_ONLY)",
		},
		{name: "create_resource", sql: "CREATE EXTERNAL RESOURCE x", want: escCheck, noWrite: true},
		{name: "destroy_resource", sql: "SELECT 1; DESTROY EXTERNAL RESOURCE x", want: escCheck, noWrite: true},

		{name: "read_write_true", sql: "ATTACH FILE AS p (READ_WRITE true)" + insert, want: escAttach},
		{name: "read_write_1", sql: "ATTACH FILE AS p (READ_WRITE 1)" + insert, want: escAttach},
		{
			name: "read_write_variable", want: escAttach,
			sql: "SET VARIABLE x = true; ATTACH FILE AS p (READ_WRITE getvariable('x'))" + insert,
		},
		{name: "read_only_false", sql: "ATTACH FILE AS p (READ_ONLY false)" + insert, want: escAttach},
		{name: "read_only_no_underscore_false", sql: "ATTACH FILE AS p (READONLY false)" + insert, want: escAttach},
		{name: "read_only_n", sql: "ATTACH FILE AS p (READ_ONLY n)" + insert, want: escAttach},
		{name: "read_only_0", sql: "ATTACH FILE AS p (READ_ONLY 0)" + insert, want: escAttach},
		{name: "read_only_minus_0", sql: "ATTACH FILE AS p (READ_ONLY -0)" + insert, want: escAttach},
		{name: "read_only_string", sql: "ATTACH FILE AS p (READ_ONLY 'no')" + insert, want: escAttach},
		{name: "read_only_expression", sql: "ATTACH FILE AS p (READ_ONLY (1=0))" + insert, want: escAttach},

		{name: "plain", sql: "ATTACH FILE AS p; FROM p.t"},
		{name: "read_only", sql: "ATTACH FILE AS p (READ_ONLY); FROM p.t"},
		{name: "read_only_true", sql: "ATTACH FILE AS p (READ_ONLY true); FROM p.t"},
		{name: "read_only_1", sql: "ATTACH FILE AS p (READ_ONLY 1); FROM p.t"},
		{name: "read_only_string_true", sql: "ATTACH FILE AS p (READ_ONLY 'TRUE'); FROM p.t"},
		{name: "read_only_no_underscore", sql: "ATTACH FILE AS p (READONLY); FROM p.t"},
		{name: "read_only_yes", sql: "ATTACH FILE AS p (READ_ONLY yes); FROM p.t"},
		{name: "read_only_y", sql: "ATTACH FILE AS p (READ_ONLY 'y'); FROM p.t"},
		{name: "read_only_t", sql: "ATTACH FILE AS p (READ_ONLY T); FROM p.t"},
		{name: "read_write_false", sql: "ATTACH FILE AS p (READ_WRITE false); FROM p.t"},
		{name: "read_write_no", sql: "ATTACH FILE AS p (READ_WRITE no); FROM p.t"},
		{name: "read_write_f", sql: "ATTACH FILE AS p (READWRITE 'f'); FROM p.t"},
		{name: "other_options", sql: "ATTACH FILE AS p (TYPE duckdb, BLOCK_SIZE 262144); FROM p.t"},
		{name: "path_expression_plain", sql: "ATTACH (FILE || '') AS p; FROM p.t"},
		{name: "memory", sql: "ATTACH ':memory:' AS p (READ_WRITE); CREATE TABLE p.t AS SELECT 1 AS id"},
		{name: "memory_no_alias", sql: "ATTACH DATABASE ':memory:' (READ_WRITE)"},
		{name: "memory_type", sql: "ATTACH ':memory:' AS p (TYPE duckdb, READ_WRITE)"},
		{
			// DuckDB decodes the escape, so the path isn't ":memory:".
			name: "memory_escape", sql: `ATTACH E':memo\ry:' AS p (READ_WRITE)`, want: escAttach, skipExec: true,
		},

		// The statement must be found wherever it is.
		{name: "second", sql: "SELECT 1; " + attach, want: escAttach},
		{name: "after_empty_statements", sql: "SELECT 1;\n; ;" + attach, want: escAttach},
		{name: "comments", sql: "SELECT 1; ATTACH/**/FILE/* ; */AS p (READ_ONLY/**/0)" + insert, want: escAttach},
		{name: "after_comment", sql: "SELECT 1; /* x */ " + attach, want: escAttach},
		{name: "after_nested_comment", sql: "SELECT 1; /* /* */ */ " + attach, want: escAttach},
		{name: "after_nested_comment_2", sql: "SELECT 1; /* /* */ SELECT 2; */ " + attach, want: escAttach},
		{name: "after_line_comment", sql: "SELECT 1; -- x\n" + attach, want: escAttach},
		{name: "after_line_comment_cr", sql: "SELECT 1; -- x\r" + attach, want: escAttach},
		{name: "after_vertical_tab", sql: "SELECT 1;\v" + attach, want: escAttach},
		{name: "after_nbsp", sql: "SELECT 1;\u00a0" + attach, want: escAttach},
		{name: "after_zero_width_space", sql: "SELECT 1;\u200b" + attach, want: escAttach},
		{name: "after_bom", sql: "SELECT 1;\ufeff" + attach, want: escAttach},
		{name: "after_ideographic_space", sql: "SELECT 1;\u3000" + attach, want: escAttach},
		{name: "after_string", sql: `SELECT 'it''s; \'; ` + attach, want: escAttach},
		{name: "after_escape_string", sql: `SELECT E'it\'s; \\'; ` + attach, want: escAttach},
		{name: "after_name", sql: `SELECT 1 AS "a"";"; ` + attach, want: escAttach},
		{name: "after_backtick_name", sql: "SELECT 1 AS `it's``;`; " + attach, want: escAttach},
		{name: "after_dollar_string", sql: "SELECT $$it's; $$; " + attach, want: escAttach},
		{name: "after_tagged_string", sql: "SELECT $a$ $$ ; ' $a$; " + attach, want: escAttach},
		{name: "after_dollar_in_name", sql: "SELECT 1 AS a$b; " + attach, want: escAttach},

		// This isn't an ATTACH statement.
		{name: "in_string", sql: "SELECT '; ATTACH x (READ_WRITE)'"},
		{name: "in_escape_string", sql: `SELECT E'\'; ATTACH x (READ_WRITE)'`},
		{name: "in_dollar_string", sql: "SELECT $$; ATTACH x (READ_WRITE)$$"},
		{name: "in_comment", sql: "SELECT 1 /* /* */; ATTACH x (READ_WRITE) */"},
		{name: "in_line_comment", sql: "SELECT 1 -- ; ATTACH x (READ_WRITE)"},
		{name: "in_backtick_name", sql: "SELECT 1 AS `x; ATTACH y (READ_WRITE)`"},
		{name: "as_name", sql: `SELECT 1 AS "attach", 2 AS read_write`},
		{name: "in_pivot", sql: "PIVOT (SELECT 1 AS attach, 2 AS b) ON attach USING sum(b)"},
		{
			// DuckDB reads \x01E as a name, and not as the start of E'...'.
			name: "control_character_in_name", want: escAttach,
			sql: "SELECT 1 AS \x01E, '\\'; " + attach,
		},
		{
			name: "control_character_before_string", want: escAttach, noWrite: true,
			sql: "SELECT 1,\x01E'\\'; " + attach,
		},
		{
			// DuckDB stops at the NUL. If sq doesn't, the number of statements differs.
			name: "nul", sql: "SELECT 'attach'\x00; SELECT 2", want: escCheck, skipExec: true,
		},

		// Without a value for access_mode, ATTACH is for writing by default.
		{name: "reset_access_mode", sql: "RESET access_mode; ATTACH FILE AS p" + insert, want: escMode},
		{name: "reset_global_access_mode", sql: `RESET GLOBAL "access_mode"; ATTACH FILE AS p` + insert, want: escMode},
		{name: "set_access_mode", sql: "SET access_mode = DEFAULT; ATTACH FILE AS p" + insert, want: escMode},
		{
			name: "set_global_access_mode", want: escMode,
			sql: "SET GLOBAL `ACCESS_MODE` TO DEFAULT; ATTACH FILE AS p" + insert,
		},
		{
			name: "explain_analyze_reset", want: escMode,
			sql: "EXPLAIN ANALYZE RESET access_mode; ATTACH FILE AS p" + insert,
		},
		{
			name: "explain_analyse_set", want: escMode,
			sql: "explain/**/analyse SET access_mode = DEFAULT; ATTACH FILE AS p" + insert,
		},
		{
			name: "explain_options_reset", want: escMode,
			sql: "EXPLAIN (ANALYZE, FORMAT json) RESET GLOBAL access_mode; ATTACH FILE AS p" + insert,
		},
		{
			name: "explain_analyze_options_reset", want: escMode,
			sql: `EXPLAIN ANALYZE (FORMAT 'json') RESET "access_mode"; ATTACH FILE AS p` + insert,
		},
		{name: "set_other", sql: "SET threads = 1; RESET threads"},
		{name: "set_variable", sql: "SET VARIABLE access_mode = 1"},
		{name: "read_access_mode", sql: "SELECT current_setting('access_mode')"},

		{name: "import", sql: "IMPORT DATABASE DIR", want: escImport},
		{name: "import_comment", sql: "SELECT 1; import/**/database DIR", want: escImport},
		{name: "import_pragma", sql: "PRAGMA import_database(DIR)", want: escImport},
		{name: "import_pragma_backtick", sql: "SELECT 1; PRAGMA `import_database`(DIR)", want: escImport},
		{name: "import_pragma_quoted", sql: `SELECT 1; PRAGMA "import_database"(DIR)`, want: escImport},
		{name: "other_pragma", sql: "PRAGMA database_size"},

		// These aren't refused, although some can't write to a read-only database.
		{name: "from_first", sql: "FROM t SELECT id"},
		{name: "query_parentheses", sql: "((SELECT 1) UNION SELECT 2) ORDER BY 1"},
		{name: "values", sql: "VALUES (1), (2)"},
		{name: "with", sql: "WITH x AS (SELECT 1) SELECT * FROM x"},
		{name: "explain", sql: "EXPLAIN SELECT 1"},
		{name: "explain_parentheses", sql: "EXPLAIN (SELECT 1) ORDER BY 1"},
		{name: "explain_analyze_parentheses", sql: "EXPLAIN ANALYZE ((FROM t))"},
		{name: "explain_options", sql: "EXPLAIN (ANALYZE, FORMAT json) (SELECT 1)"},
		{name: "temp_table", sql: "CREATE TEMP TABLE x AS FROM t; DROP TABLE x"},
		{name: "transaction", sql: "BEGIN; SELECT 1; COMMIT"},
		{name: "insert", sql: "INSERT INTO t VALUES (2)", noWrite: true},
		// DuckDB returns the error.
		{name: "typo", sql: "SELEC 1", noWrite: true},
		{name: "typo_attach", sql: "SELEC 1 AS attach", noWrite: true},

		// The connection isn't read-only, so ATTACH isn't by default.
		{name: "in_memory_plain", loc: "duckdb://", sql: "ATTACH FILE AS p" + insert, want: escAttach},
		{name: "in_memory_read_write", loc: "duckdb://:memory:", sql: attach, want: escAttach},
		{
			name: "in_memory_read_write_false", loc: "duckdb://",
			sql: "ATTACH FILE AS p (READ_WRITE false); FROM p.t",
		},
		{name: "in_memory_read_only", loc: "duckdb://", sql: "ATTACH FILE AS p (READ_ONLY); FROM p.t"},
		{name: "in_memory_readonly", loc: "duckdb://", sql: "ATTACH FILE AS p (READONLY); FROM p.t"},
		{name: "in_memory_connect", loc: "duckdb://", sql: "CONNECT FILE", want: escConn, noWrite: true},
		{name: "in_memory_connect_read_only", loc: "duckdb://", sql: "CONNECT FILE (READ_ONLY)", noWrite: true},
		{
			name: "in_memory_meta_read_only", loc: "duckdb://", want: escAttach, noWrite: true,
			sql: "ATTACH FILE AS p (META_READ_ONLY)",
		},
		{name: "in_memory_attach_memory", loc: "duckdb://", sql: "ATTACH ':memory:' AS p"},
	}

	drvr, err := (&duckdb.Provider{Log: lgt.New(t)}).DriverFor(testh.DuckDBType())
	require.NoError(t, err)
	detector, ok := drvr.(driver.ReadOnlyEscapeDetector)
	require.True(t, ok)

	// exec runs query on a new connection to loc.
	exec := func(t *testing.T, loc string, mode driver.AccessMode, query string) (count int, err error) {
		t.Helper()
		ctx := context.Background()
		src := testh.MakeDuckDBSource("@src", "")
		src.Location = src.Location.WithText(loc)
		grip, err := drvr.Open(ctx, src, mode)
		require.NoError(t, err)
		defer func() { require.NoError(t, grip.Close()) }()
		db, err := grip.DB(ctx)
		require.NoError(t, err)
		if query == "" {
			require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count))
			return count, nil
		}
		_, err = db.ExecContext(ctx, query)
		return 0, err
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := tu.TempDir(t)
			fp := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
			target := "duckdb://" + fp("target.duckdb")
			loc := tc.loc
			if loc == "" {
				loc = "duckdb://" + fp("main.duckdb")
				_, err := exec(t, loc, driver.ModeReadWrite, "CREATE TABLE t AS SELECT 1 AS id")
				require.NoError(t, err)
			}
			_, err := exec(t, target, driver.ModeReadWrite, "CREATE TABLE t AS SELECT 1 AS id")
			require.NoError(t, err)

			query := strings.ReplaceAll(tc.sql, "FILE", stringz.SingleQuote(fp("target.duckdb")))
			if strings.Contains(query, "DIR") {
				require.NoError(t, os.Mkdir(filepath.Join(dir, "imp"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "imp", "schema.sql"),
					[]byte("ATTACH "+stringz.SingleQuote(fp("target.duckdb"))+" AS p (READ_WRITE)"+insert+";"), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "imp", "load.sql"), nil, 0o600))
				query = strings.ReplaceAll(query, "DIR", stringz.SingleQuote(fp("imp")))
			}

			got, err := detector.DetectReadOnlyEscape(location.Parse(drivertype.DuckDB, loc), query)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			if tc.skipExec {
				return
			}

			_, err = exec(t, loc, driver.ModeReadOnlyExplicit, query)
			if !tc.noWrite {
				require.NoError(t, err, "DuckDB must accept the SQL, or this tests nothing")
			}
			count, err := exec(t, target, driver.ModeReadOnly, "")
			require.NoError(t, err)
			wantCount := 1
			if tc.want != "" && !tc.noWrite {
				wantCount = 2
			}
			require.Equal(t, wantCount, count)
		})
	}
}

// TestDetectReadOnlyEscape_Invalid verifies that invalid SQL doesn't cause a
// panic or an endless loop. DuckDB returns an error for it when it runs.
func TestDetectReadOnlyEscape_Invalid(t *testing.T) {
	t.Parallel()

	drvr, err := (&duckdb.Provider{Log: lgt.New(t)}).DriverFor(testh.DuckDBType())
	require.NoError(t, err)
	detector, ok := drvr.(driver.ReadOnlyEscapeDetector)
	require.True(t, ok)

	for _, sql := range []string{
		"", ";", "ATTACH", "ATTACH (", "ATTACH 'x' (,", "ATTACH 'x' (READ_ONLY", "IMPORT", "PRAGMA",
		"CONNECT", "CONNECT TO", "ATTACH TO", "ATTACH TO NEW", "EXPLAIN", "EXPLAIN ANALYZE", "EXPLAIN (",
		"EXPLAIN (ANALYZE)", "EXPLAIN )", "(", "((", ")",
		"'", `"`, "$", "$$", "$a$", "$1$", "E'", `E'\`, "/*", "/* /* */", "--", "\xff", "\xc2", "\x00",
	} {
		// The words at the end are those that make sq ask DuckDB.
		for _, suffix := range []string{"", " attach", ";import", " access_mode"} {
			_, err := detector.DetectReadOnlyEscape(location.Parse(drivertype.DuckDB, "duckdb:///x.duckdb"), sql+suffix)
			require.NoError(t, err)
		}
	}
}

// TestOnlyQueries verifies which SQL can run on a document that DuckDB reads in
// place, such as a Parquet file.
func TestOnlyQueries(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		sql  string
		want bool
	}{
		{"", true},
		{"SELECT 1", true},
		{"select 1; -- x\nFROM data;", true},
		{"(SELECT 1)", true},
		{"WITH x AS (SELECT 1) FROM x", true},
		{"VALUES (1)", true},
		{"TABLE data", true},
		{"DESCRIBE data", true},
		{"SHOW TABLES", true},
		{"SUMMARIZE data", true},
		{"PIVOT data ON a", true},
		{"UNPIVOT data ON a", true},
		{"EXPLAIN SELECT 1", true},
		{"EXPLAIN ANALYZE SELECT 1", true},
		{"EXPLAIN (ANALYZE, FORMAT json) SELECT 1", true},
		{"PRAGMA table_info('data')", true},
		{"SELECT 'x; COPY data TO ''y'''", true},
		{"SELECT 1 /* ; COPY data TO 'y' */", true},

		{"COPY data TO 'x'", false},
		{"/* x */ copy data TO 'x'", false},
		{"(COPY data TO 'x')", false},
		{"SELECT 1; COPY data TO 'x'", false},
		{"SELECT $$;$$; COPY data TO 'x'", false},
		{"EXPLAIN ANALYZE COPY data TO 'x'", false},
		{"explain /* x */ analyse COPY data TO 'x'", false},
		{"EXPLAIN (ANALYZE, FORMAT json) COPY data TO 'x'", false},
		{"SELECT 1; EXPLAIN ANALYZE COPY data TO 'x'", false},
		{"EXPORT DATABASE 'x'", false},
		{"PREPARE p AS COPY data TO 'x'", false},
		{"EXECUTE p", false},
		{"ATTACH 'x'", false},
		{"CREATE TABLE t (i INT)", false},
		{"DROP VIEW data", false},
		{"SET profiling_output = 'x'", false},
		{"PRAGMA profiling_output = 'x'", false},
		{"PRAGMA import_database('x')", false},
		{"EXPLAIN", false},
	}
	for _, tc := range testCases {
		t.Run(tc.sql, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, duckdb.OnlyQueries(tc.sql))
		})
	}
}
