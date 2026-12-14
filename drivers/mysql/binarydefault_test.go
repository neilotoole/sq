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

// TestBinaryDefaults checks that a BINARY or VARBINARY column's literal
// default_value holds the default's exact bytes (#1365, D18). MySQL 8 and
// later store such a default in information_schema as hex only up to its
// first NUL byte, so the driver reads it from SHOW CREATE TABLE instead.
//
// For each column, the test reads default_value from both inspect paths, on
// an empty table, then declares a column of the same type with DEFAULT and
// that default_value in a second table, inserts a row that takes the
// defaults into each table, and compares the bytes stored.
//
// Known limit: MySQL 5.x and MariaDB 10.x keep a default's bytes that aren't
// valid UTF-8 in neither information_schema nor SHOW CREATE TABLE. MySQL 5.7
// reports X'FF0027' as an empty string, and MariaDB 10.11 writes it with a
// question mark for 0xFF. DEFAULT(col) can't help either: without a row, it's
// NULL for a NOT NULL column. On those servers, such a column (lossyOld) is
// checked only for reporting a default_value that can be declared.
func TestBinaryDefaults(t *testing.T) {
	t.Parallel()

	cols := []struct {
		name, decl string
		lossyOld   bool
	}{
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
	}

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			var version string
			require.NoError(t, th.OpenDB(src).QueryRowContext(th.Context, "SELECT @@version").Scan(&version))
			serverVer, err := th.Open(src).DBSemver(th.Context)
			require.NoError(t, err)
			oldServer := semver.Compare(serverVer, "v8.0.0") < 0 ||
				(mysql.IsMariaDB(version) && semver.Compare(serverVer, "v11.0.0") < 0)

			tbl := stringz.UniqTableName("bin_default")
			defs := make([]string, len(cols))
			for i, c := range cols {
				defs[i] = c.name + " " + c.decl
			}
			th.ExecSQL(src, "CREATE TABLE "+tbl+" (row_id INT NOT NULL PRIMARY KEY, "+strings.Join(defs, ", ")+")")
			t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })

			tblMeta, err := th.TableMetadata(src, tbl)
			require.NoError(t, err)
			srcMeta, err := th.SourceMetadata(src)
			require.NoError(t, err)
			srcTbl := srcMeta.Table(tbl)
			require.NotNil(t, srcTbl)

			redecl := make([]string, len(cols))
			for i, c := range cols {
				col := tblMeta.Column(c.name)
				require.NotNil(t, col, c.name)
				require.NotEmpty(t, col.DefaultValue, c.name)
				require.Equal(t, col.DefaultValue, srcTbl.Column(c.name).DefaultValue, c.name)
				redecl[i] = c.name + " " + col.ColumnType + notNull(col) + " DEFAULT " + col.DefaultValue
			}

			tbl2 := stringz.UniqTableName("bin_default_rt")
			th.ExecSQL(src, "CREATE TABLE "+tbl2+" (row_id INT NOT NULL PRIMARY KEY, "+
				strings.Join(redecl, ", ")+")")
			t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl2)) })

			th.ExecSQL(src, "INSERT INTO "+tbl+" (row_id) VALUES (1)")
			th.ExecSQL(src, "INSERT INTO "+tbl2+" (row_id) VALUES (1)")

			hexes := make([]string, len(cols))
			for i, c := range cols {
				hexes[i] = "HEX(" + c.name + ")"
			}
			sel := "SELECT " + strings.Join(hexes, ", ") + " FROM "
			want := queryRowStrings(t, th, src, sel+tbl, len(cols))
			got := queryRowStrings(t, th, src, sel+tbl2, len(cols))
			for i, c := range cols {
				if c.lossyOld && oldServer {
					continue
				}
				require.Equal(t, want[i], got[i], "%s: stored bytes after redeclaring DEFAULT %s",
					c.name, tblMeta.Column(c.name).DefaultValue)
			}

			tbl2Meta, err := th.TableMetadata(src, tbl2)
			require.NoError(t, err)
			for _, c := range cols {
				if c.lossyOld && oldServer {
					continue
				}
				require.Equal(t, tblMeta.Column(c.name).DefaultValue, tbl2Meta.Column(c.name).DefaultValue, c.name)
			}
		})
	}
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
