package mysql_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
)

// TestDefaultReplay checks that a column's default_value, declared as its
// DEFAULT in a new table, stores the same bytes as the original default
// (#1365, D18). The test reads default_value from both inspect paths, on an
// empty table, then declares a column of the same column_type with DEFAULT
// and that default_value in a second table, inserts a row that takes the
// defaults into each table, and compares the bytes stored.
//
// MySQL 8 and later store a BINARY or VARBINARY default in information_schema
// as hex only up to its first NUL byte, and a string default's character
// outside the Basic Multilingual Plane, such as 🍋, as a question mark. The
// driver reads such defaults from SHOW CREATE TABLE instead. They also store
// an expression default's bytes as Latin-1 characters, which the driver turns
// back into bytes (see the columns marked expr).
//
// Known limits, where the servers keep no exact copy of the default in
// either information_schema or SHOW CREATE TABLE:
//
//   - MySQL 5.x and MariaDB 10.x lose a BINARY or VARBINARY default's bytes
//     that aren't valid UTF-8 (lossyOld). MySQL 5.7 reports X'FF0027' as an
//     empty string, and MariaDB 10.11 writes it with a question mark for 0xFF.
//   - MySQL 5.x, MySQL 8 before 8.0.33, and MariaDB write a string
//     default's character outside the Basic Multilingual Plane as a question
//     mark (lossy4).
//
// DEFAULT(col) can't help either: without a row, it's NULL for a NOT NULL
// column. On those servers, such a column is checked only for reporting a
// default_value that can be declared.
func TestDefaultReplay(t *testing.T) {
	t.Parallel()

	cols := []replayColumn{
		{name: "b_inner_nul", decl: "BINARY(4) NOT NULL DEFAULT X'610062'"},
		{name: "b_leading_nul", decl: "BINARY(4) NULL DEFAULT X'0061'"},
		{name: "b_padded", decl: "BINARY(4) NOT NULL DEFAULT 'ab'"},
		{name: "b_empty", decl: "BINARY(3) NOT NULL DEFAULT ''"},
		{name: "b_ff", decl: "BINARY(3) NOT NULL DEFAULT X'FF0027'", lossyOld: true},
		{name: "vb_leading_nul", decl: "VARBINARY(5) NOT NULL DEFAULT X'0061'"},
		{name: "vb_trailing_nul", decl: "VARBINARY(5) NULL DEFAULT X'6100'"},
		{name: "vb_empty", decl: "VARBINARY(5) NOT NULL DEFAULT ''"},
		{name: "vb_escapes", decl: "VARBINARY(8) NOT NULL DEFAULT X'5C0A0D1A2709'"},
		{name: "vb_text", decl: "VARBINARY(8) NULL DEFAULT 'it''s'"},
		// A name with a newline, which SHOW CREATE TABLE writes as is.
		{name: "a\nb", decl: "VARBINARY(4) DEFAULT X'610062'", wantMy8: "0x610062"},
		// An expression that names it, which the catalog writes with \n.
		{name: "e_ref_nl", decl: "INT DEFAULT (length(`a\nb`))", expr: true, wantMy8: "(length(`a\nb`))"},
		{name: "s_cafe", decl: "VARCHAR(15) DEFAULT 'café'", wantMy8: "'café'"},
		{name: "s_cafe_expr", decl: "VARCHAR(15) DEFAULT ('café')", expr: true, wantMy8: "(_utf8mb4'café')"},
		{name: "s_concat", decl: "VARCHAR(30) DEFAULT (concat('café','日本'))", expr: true},
		{name: "s_nihon", decl: "VARCHAR(15) DEFAULT '日本'"},
		{name: "s_lemon", decl: "VARCHAR(10) DEFAULT 'a🍋b'", lossy4: true, wantMy8: "'a🍋b'"},
		{name: "s_lemon_expr", decl: "VARCHAR(15) DEFAULT ('a🍋b')", expr: true, lossy4: true},
		{name: "s_lemon_qmark", decl: "VARCHAR(10) NOT NULL DEFAULT '?a🍋?'", lossy4: true},
		{name: "s_qmark", decl: "VARCHAR(10) DEFAULT 'a?b'", wantMy8: "'a?b'"},
		{name: "s_qmark_expr", decl: "VARCHAR(10) DEFAULT ('a?b')", expr: true},
		{name: "s_latin1_expr", decl: "VARCHAR(15) DEFAULT (_latin1'café')", expr: true},
		{name: "s_utf8mb4_expr", decl: "VARCHAR(15) DEFAULT (_utf8mb4'a🍋b')", expr: true, lossy4: true},
		{
			name: "s_latin1_conn", decl: "VARCHAR(15) DEFAULT ('caf\xe9')", expr: true, latin1: true,
			wantMy8: "(_latin1 X'636166E9')",
		},
	}

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)
			var version string
			require.NoError(t, db.QueryRowContext(th.Context, "SELECT @@version").Scan(&version))
			serverVer, err := th.Open(src).DBSemver(th.Context)
			require.NoError(t, err)
			mariaDB := mysql.IsMariaDB(version)
			// SHOW CREATE TABLE writes a default it can't hold as text in hex
			// from MySQL 8.0.33.
			my8 := !mariaDB && semver.Compare(serverVer, "v8.0.33") >= 0
			oldServer := semver.Compare(serverVer, "v8.0.0") < 0 ||
				(mariaDB && semver.Compare(serverVer, "v11.0.0") < 0)
			hasExpr := mariaDB || semver.Compare(serverVer, "v8.0.13") >= 0
			lossy := func(c replayColumn) bool {
				return (c.lossyOld && oldServer) || (c.lossy4 && !my8)
			}

			var use []replayColumn
			for _, c := range cols {
				if !c.expr || hasExpr {
					use = append(use, c)
				}
			}
			tbl := createReplayTable(t, th, src, db, use)

			tblMeta, err := th.TableMetadata(src, tbl)
			require.NoError(t, err)
			srcMeta, err := th.SourceMetadata(src)
			require.NoError(t, err)
			srcTbl := srcMeta.Table(tbl)
			require.NotNil(t, srcTbl)

			redecl := make([]string, len(use))
			for i, c := range use {
				col := tblMeta.Column(c.name)
				require.NotNil(t, col, c.name)
				require.NotEmpty(t, col.DefaultValue, c.name)
				require.Equal(t, col.DefaultValue, srcTbl.Column(c.name).DefaultValue, c.name)
				if my8 && c.wantMy8 != "" {
					require.Equal(t, c.wantMy8, col.DefaultValue, c.name)
				}
				redecl[i] = stringz.BacktickQuote(c.name) + " " + col.ColumnType + notNull(col) +
					" DEFAULT " + col.DefaultValue
			}

			tbl2 := stringz.UniqTableName("default_replay_rt")
			th.ExecSQL(src, "CREATE TABLE "+tbl2+" (row_id INT NOT NULL PRIMARY KEY, "+
				strings.Join(redecl, ", ")+") CHARACTER SET utf8mb4")
			t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl2)) })

			th.ExecSQL(src, "INSERT INTO "+tbl+" (row_id) VALUES (1)")
			th.ExecSQL(src, "INSERT INTO "+tbl2+" (row_id) VALUES (1)")

			hexes := make([]string, len(use))
			for i, c := range use {
				hexes[i] = "HEX(" + stringz.BacktickQuote(c.name) + ")"
			}
			sel := "SELECT " + strings.Join(hexes, ", ") + " FROM "
			want := queryRowStrings(t, th, src, sel+tbl, len(use))
			got := queryRowStrings(t, th, src, sel+tbl2, len(use))
			tbl2Meta, err := th.TableMetadata(src, tbl2)
			require.NoError(t, err)
			for i, c := range use {
				if lossy(c) {
					continue
				}
				def := tblMeta.Column(c.name).DefaultValue
				require.Equal(t, want[i], got[i], "%q: stored bytes after redeclaring DEFAULT %s", c.name, def)
				require.Equal(t, def, tbl2Meta.Column(c.name).DefaultValue, c.name)
			}
		})
	}
}

// replayColumn is a column of TestDefaultReplay.
type replayColumn struct {
	name, decl string
	// expr is true for an expression default, which needs MySQL 8.0.13
	// or MariaDB.
	expr bool
	// latin1 is true for a column added over a latin1 connection, with
	// decl in Latin-1.
	latin1 bool
	// lossyOld and lossy4 mark the known limits above.
	lossyOld, lossy4 bool
	// wantMy8 is the default_value wanted on MySQL 8.0.33 and later, if set.
	wantMy8 string
}

// createReplayTable creates a table with columns cols, and returns its name.
// A column marked latin1 is added over a latin1 connection.
func createReplayTable(t *testing.T, th *testh.Helper, src *source.Source, db *sql.DB, cols []replayColumn) string {
	t.Helper()
	tbl := stringz.UniqTableName("default_replay")
	var defs []string
	for _, c := range cols {
		if !c.latin1 {
			defs = append(defs, stringz.BacktickQuote(c.name)+" "+c.decl)
		}
	}
	th.ExecSQL(src, "CREATE TABLE "+tbl+" (row_id INT NOT NULL PRIMARY KEY, "+strings.Join(defs, ", ")+
		") CHARACTER SET utf8mb4")
	t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })
	for _, c := range cols {
		if c.latin1 {
			addColumnLatin1(t, th, db, tbl, c.name+" "+c.decl)
		}
	}
	return tbl
}

// addColumnLatin1 adds column def, in Latin-1, to table tbl over a
// connection whose character set is latin1.
func addColumnLatin1(t *testing.T, th *testh.Helper, db *sql.DB, tbl, def string) {
	t.Helper()
	conn, err := db.Conn(th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	_, err = conn.ExecContext(th.Context, "SET NAMES latin1")
	require.NoError(t, err)
	_, err = conn.ExecContext(th.Context, "ALTER TABLE "+tbl+" ADD COLUMN "+def)
	require.NoError(t, err)
	_, err = conn.ExecContext(th.Context, "SET NAMES utf8mb4")
	require.NoError(t, err)
}

// queryRowStrings returns the n columns of the one row query returns, as
// nullable strings.
func queryRowStrings(t *testing.T, th *testh.Helper, src *source.Source, query string, n int) []sql.NullString {
	t.Helper()
	vals := make([]sql.NullString, n)
	dest := make([]any, n)
	for i := range vals {
		dest[i] = &vals[i]
	}
	require.NoError(t, th.OpenDB(src).QueryRowContext(th.Context, query).Scan(dest...))
	return vals
}

// notNull returns " NOT NULL" if col isn't nullable, and otherwise "".
func notNull(col *metadata.Column) string {
	if col.Nullable {
		return ""
	}
	return " NOT NULL"
}
