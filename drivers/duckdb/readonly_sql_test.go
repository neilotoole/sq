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
		escImport = "imports a database"
	)
	testCases := []struct {
		name string
		loc  string // The default is a file.
		sql  string
		// want is the escape that must be detected, or empty if none.
		want string
		// noWrite is true if DuckDB doesn't write to FILE, although want is set.
		noWrite bool
	}{
		{name: "query", sql: "SELECT * FROM t"},
		{name: "read_write", sql: attach, want: escAttach},
		{name: "lowercase", sql: "attach FILE as p (read_write)" + insert, want: escAttach},
		{name: "or_replace", sql: "ATTACH OR REPLACE DATABASE FILE AS p (READ_WRITE)" + insert, want: escAttach},
		{name: "if_not_exists", sql: "ATTACH IF NOT EXISTS FILE AS p (READ_WRITE)" + insert, want: escAttach},
		{name: "no_alias", sql: "ATTACH FILE (READ_WRITE); INSERT INTO target.t VALUES (2)", want: escAttach},
		{name: "quoted_option", sql: `ATTACH FILE AS p ("Read_Write")` + insert, want: escAttach},
		{name: "second_option", sql: "ATTACH FILE AS p (TYPE duckdb, READ_WRITE)" + insert, want: escAttach},
		{name: "contradictory", sql: "ATTACH FILE AS p (READ_ONLY, READ_WRITE)" + insert, want: escAttach},
		{name: "path_expression", sql: "ATTACH (FILE || '') AS p (READ_WRITE)" + insert, want: escAttach},
		{
			// The path isn't ":memory:". Its dir doesn't exist, so DuckDB returns an error.
			name: "path_memory_expression", sql: "ATTACH ':memory:' || FILE AS p (READ_WRITE)",
			want: escAttach, noWrite: true,
		},

		{name: "read_write_true", sql: "ATTACH FILE AS p (READ_WRITE true)" + insert, want: escAttach},
		{name: "read_write_1", sql: "ATTACH FILE AS p (READ_WRITE 1)" + insert, want: escAttach},
		{
			name: "read_write_variable", want: escAttach,
			sql: "SET VARIABLE x = true; ATTACH FILE AS p (READ_WRITE getvariable('x'))" + insert,
		},
		{name: "read_only_false", sql: "ATTACH FILE AS p (READ_ONLY false)" + insert, want: escAttach},
		{name: "read_only_0", sql: "ATTACH FILE AS p (READ_ONLY 0)" + insert, want: escAttach},
		{name: "read_only_minus_0", sql: "ATTACH FILE AS p (READ_ONLY -0)" + insert, want: escAttach},
		{name: "read_only_string", sql: "ATTACH FILE AS p (READ_ONLY 'no')" + insert, want: escAttach},
		{name: "read_only_expression", sql: "ATTACH FILE AS p (READ_ONLY (1=0))" + insert, want: escAttach},

		{name: "plain", sql: "ATTACH FILE AS p; FROM p.t"},
		{name: "read_only", sql: "ATTACH FILE AS p (READ_ONLY); FROM p.t"},
		{name: "read_only_true", sql: "ATTACH FILE AS p (READ_ONLY true); FROM p.t"},
		{name: "read_only_1", sql: "ATTACH FILE AS p (READ_ONLY 1); FROM p.t"},
		{name: "read_only_string_true", sql: "ATTACH FILE AS p (READ_ONLY 'TRUE'); FROM p.t"},
		{name: "read_write_false", sql: "ATTACH FILE AS p (READ_WRITE false); FROM p.t"},
		{name: "memory", sql: "ATTACH ':memory:' AS p (READ_WRITE); CREATE TABLE p.t AS SELECT 1 AS id"},
		{name: "memory_no_alias", sql: "ATTACH DATABASE ':memory:' (READ_WRITE)"},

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
		{name: "after_dollar_string", sql: "SELECT $$it's; $$; " + attach, want: escAttach},
		{name: "after_tagged_string", sql: "SELECT $a$ $$ ; ' $a$; " + attach, want: escAttach},
		{name: "after_dollar_in_name", sql: "SELECT 1 AS a$b; " + attach, want: escAttach},

		// This isn't an ATTACH statement.
		{name: "in_string", sql: "SELECT '; ATTACH x (READ_WRITE)'"},
		{name: "in_escape_string", sql: `SELECT E'\'; ATTACH x (READ_WRITE)'`},
		{name: "in_dollar_string", sql: "SELECT $$; ATTACH x (READ_WRITE)$$"},
		{name: "in_comment", sql: "SELECT 1 /* /* */; ATTACH x (READ_WRITE) */"},
		{name: "in_line_comment", sql: "SELECT 1 -- ; ATTACH x (READ_WRITE)"},
		{name: "as_name", sql: `SELECT 1 AS "attach", 2 AS read_write`},

		{name: "import", sql: "IMPORT DATABASE DIR", want: escImport},
		{name: "import_comment", sql: "SELECT 1; import/**/database DIR", want: escImport},
		{name: "import_pragma", sql: "PRAGMA import_database(DIR)", want: escImport},
		{name: "import_pragma_quoted", sql: `SELECT 1; PRAGMA "import_database"(DIR)`, want: escImport},
		{name: "other_pragma", sql: "PRAGMA database_size"},

		// The connection isn't read-only, so ATTACH isn't by default.
		{name: "in_memory_plain", loc: "duckdb://", sql: "ATTACH FILE AS p" + insert, want: escAttach},
		{name: "in_memory_read_write", loc: "duckdb://:memory:", sql: attach, want: escAttach},
		{
			name: "in_memory_read_write_false", loc: "duckdb://", want: escAttach,
			sql: "ATTACH FILE AS p (READ_WRITE false)" + insert, noWrite: true,
		},
		{name: "in_memory_read_only", loc: "duckdb://", sql: "ATTACH FILE AS p (READ_ONLY); FROM p.t"},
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
		src.Location = loc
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

			got, ok := detector.DetectReadOnlyEscape(loc, query)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.want != "", ok)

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
// panic or an endless loop. DuckDB returns an error for it.
func TestDetectReadOnlyEscape_Invalid(t *testing.T) {
	t.Parallel()

	drvr, err := (&duckdb.Provider{Log: lgt.New(t)}).DriverFor(testh.DuckDBType())
	require.NoError(t, err)
	detector, ok := drvr.(driver.ReadOnlyEscapeDetector)
	require.True(t, ok)

	for _, sql := range []string{
		"", ";", "ATTACH", "ATTACH (", "ATTACH 'x' (,", "ATTACH 'x' (READ_ONLY", "IMPORT", "PRAGMA",
		"'", `"`, "$", "$$", "$a$", "$1$", "E'", `E'\`, "/*", "/* /* */", "--", "\xff", "\xc2", "\x00",
	} {
		detector.DetectReadOnlyEscape("duckdb:///x.duckdb", sql)
	}
}
