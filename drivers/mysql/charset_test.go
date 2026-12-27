package mysql_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
)

// latin1Source returns a copy of src, under its own handle, whose location
// sets the connection's character set to latin1.
func latin1Source(src *source.Source) *source.Source {
	src2 := src.Clone()
	src2.Handle = src.Handle + "_latin1"
	sep := "?"
	if strings.Contains(src2.Location.Reveal(), "?") {
		sep = "&"
	}
	src2.Location = src2.Location.WithText(src2.Location.Reveal() + sep + "charset=latin1")
	return src2
}

// requirePoolResults requires that every connection in db's pool has
// character_set_results want.
func requirePoolResults(t *testing.T, ctx context.Context, db *sql.DB, want string) {
	t.Helper()
	n := db.Stats().OpenConnections
	require.Positive(t, n)
	conns := make([]*sql.Conn, n)
	for i := range conns {
		conn, err := db.Conn(ctx)
		require.NoError(t, err)
		conns[i] = conn
	}
	for _, conn := range conns {
		var got string
		require.NoError(t, conn.QueryRowContext(ctx, "SELECT @@session.character_set_results").Scan(&got))
		require.Equal(t, want, got)
		require.NoError(t, conn.Close())
	}
}

// TestBinaryDefaults_latin1 checks that a BINARY or VARBINARY default whose
// bytes are valid UTF-8 after a NUL, such as X'6100C3A9', is reported
// exactly when the location sets a latin1 connection character set, on both
// inspect paths. On MySQL 8 and later the catalog cuts such a default off at
// its NUL byte, and SHOW CREATE TABLE output in latin1 would have é as E9,
// so the driver reads it in utf8mb4. The connections it returns to the pool
// keep latin1.
//
// Known limit: on MySQL 5.x and MariaDB, the default comes from
// information_schema, whose text a latin1 connection converts, as it does
// all text it reads.
func TestBinaryDefaults_latin1(t *testing.T) {
	t.Parallel()

	cols := []struct{ name, decl string }{
		{name: "bin", decl: "VARBINARY(4) DEFAULT X'6100C3A9'"},
		{name: "fixed_bin", decl: "BINARY(4) NOT NULL DEFAULT X'6100C3A9'"},
		{name: "plain", decl: "VARBINARY(4) DEFAULT X'610062'"},
		{name: "ff", decl: "VARBINARY(4) DEFAULT X'FF0027'"},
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
			if mysql.IsMariaDB(version) || semver.Compare(serverVer, "v8.0.0") < 0 {
				t.Skip("the default comes from information_schema, which a latin1 connection converts")
			}

			tbl := stringz.UniqTableName("bin_latin1")
			defs := make([]string, len(cols))
			for i, c := range cols {
				defs[i] = c.name + " " + c.decl
			}
			th.ExecSQL(src, "CREATE TABLE "+tbl+" (row_id INT NOT NULL PRIMARY KEY, "+strings.Join(defs, ", ")+")")
			t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })

			srcL := latin1Source(src)
			tblMeta, err := th.TableMetadata(srcL, tbl)
			require.NoError(t, err)
			srcMeta, err := th.SourceMetadata(srcL)
			require.NoError(t, err)
			srcTbl := srcMeta.Table(tbl)
			require.NotNil(t, srcTbl)

			redecl := make([]string, len(cols))
			for i, c := range cols {
				col := tblMeta.Column(c.name)
				require.NotNil(t, col, c.name)
				require.Equal(t, col.DefaultValue, srcTbl.Column(c.name).DefaultValue, c.name)
				redecl[i] = c.name + " " + col.ColumnType + notNull(col) + " DEFAULT " + col.DefaultValue
			}
			require.Equal(t, "0x6100C3A9", tblMeta.Column("bin").DefaultValue)
			require.Equal(t, "0x6100C3A9", tblMeta.Column("fixed_bin").DefaultValue)

			tbl2 := stringz.UniqTableName("bin_latin1_rt")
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
				require.Equal(t, want[i], got[i], "%s: stored bytes after redeclaring DEFAULT %s",
					c.name, tblMeta.Column(c.name).DefaultValue)
			}

			requirePoolResults(t, th.Context, th.OpenDB(srcL), "latin1")
		})
	}
}

// TestWithUTF8MB4Results checks the session withUTF8MB4Results gives its
// function, and that the connection it returns to the pool keeps its
// character_set_results, also when the function's context is canceled.
func TestWithUTF8MB4Results(t *testing.T) {
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			for _, tc := range []struct {
				name, want string
				src        *source.Source
			}{
				{name: "utf8mb4", src: th.Source(handle), want: "utf8mb4"},
				{name: "latin1", src: latin1Source(th.Source(handle)), want: "latin1"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					db := th.OpenDB(tc.src)
					resultsCharset := func(ctx context.Context, sess sqlz.DB) string {
						var cs string
						require.NoError(t, sess.QueryRowContext(ctx, "SELECT @@session.character_set_results").Scan(&cs))
						return cs
					}

					err := mysql.WithUTF8MB4Results(th.Context, db, func(ctx context.Context, sess sqlz.DB) error {
						require.Equal(t, "utf8mb4", resultsCharset(ctx, sess))
						return nil
					})
					require.NoError(t, err)
					requirePoolResults(t, th.Context, db, tc.want)

					// The caller cancels during fn, with a custom cause.
					cause := errors.New("inspect canceled")
					ctx, cancel := context.WithCancelCause(th.Context)
					defer cancel(nil)
					err = mysql.WithUTF8MB4Results(ctx, db, func(ctx context.Context, sess sqlz.DB) error {
						require.Equal(t, "utf8mb4", resultsCharset(ctx, sess))
						cancel(cause)
						return errz.Wrap(context.Cause(ctx), "read column defaults")
					})
					require.ErrorIs(t, err, cause)
					requirePoolResults(t, th.Context, db, tc.want)
				})
			}
		})
	}
}
