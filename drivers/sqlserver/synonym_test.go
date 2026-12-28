package sqlserver_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestSynonym_Identity verifies that rows can be written through a synonym if
// that needs a statement that doesn't accept one: SET IDENTITY_INSERT, for a
// row that has a value for the identity column, or DBCC CHECKIDENT, to reset
// the identity.
//
// The synonym is in another schema, and a table with the same name as its base
// table is in the user's default schema. SQL Server looks for a base table
// whose schema isn't named in the synonym's schema first, so that one must not
// change.
func TestSynonym_Identity(t *testing.T) {
	testCases := []struct {
		name string
		// inSynSchema is true if the base table is in the synonym's schema.
		// Otherwise, it's only in the default schema.
		inSynSchema bool
		// named is true if the synonym's definition names the table's schema.
		named bool
	}{
		{name: "schema_named", inSynSchema: true, named: true},
		{name: "schema_not_named", inSynSchema: true},
		{name: "schema_not_named_in_default", inSynSchema: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.MS)
			ctx := th.Context
			defaultDB := th.OpenDB(src)
			defaultDrvr := th.Open(src).SQLDriver()

			// The names have characters that need quoting.
			schma := stringz.UniqSuffix(`syn "s].x'`)
			base := tablefq.New(stringz.UniqTableName(`syn_t"].x'`))
			inDefault := base
			syn := tablefq.T{Schema: schma, Table: stringz.UniqTableName(`syn_s"].x'`)}
			t.Cleanup(func() {
				assert.NoError(t, defaultDrvr.DropTable(ctx, defaultDB, tablefq.New(base.Table), true))
				assert.NoError(t, defaultDrvr.DropSchema(ctx, defaultDB, schma))
			})
			require.NoError(t, defaultDrvr.CreateSchema(ctx, defaultDB, schma))

			exec := func(stmt string) {
				t.Helper()
				_, err := defaultDB.ExecContext(ctx, stmt)
				require.NoError(t, err, stmt)
			}
			// state returns tbl's row count and its last identity value.
			state := func(tbl tablefq.T) (got [2]int) {
				t.Helper()
				require.NoError(t, defaultDB.QueryRowContext(ctx, "SELECT COUNT(*), IDENT_CURRENT(@p1) FROM "+tbl.String(),
					tbl.String()).Scan(&got[0], &got[1]))
				return got
			}
			create := func(tbl tablefq.T) {
				t.Helper()
				exec("CREATE TABLE " + tbl.String() + " (id INT IDENTITY PRIMARY KEY, name NVARCHAR(20))")
				exec("INSERT INTO " + tbl.String() + " (name) VALUES ('a'), ('b'), ('c')")
			}

			create(base)
			if tc.inSynSchema {
				base.Schema = schma
				create(base)
			}
			target := base
			if !tc.named {
				target.Schema = ""
			}
			exec("CREATE SYNONYM " + syn.String() + " FOR " + target.String())
			t.Cleanup(func() { exec("DROP SYNONYM " + syn.String()) })

			override := src.Clone()
			override.Handle += "_override"
			override.Schema = schma
			th.Add(override)
			grip := th.Open(override)
			db, err := grip.DB(ctx)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			// IDENTITY_INSERT is for a session, so use one connection.
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			execer, err := drvr.PrepareInsertStmt(ctx, conn, syn.Table, []string{"id", "name"}, 1)
			require.NoError(t, err)
			rec := []any{int64(10), "j"}
			require.NoError(t, execer.Munge(rec))
			affected, err := execer.Exec(ctx, rec...)
			require.NoError(t, err)
			require.Equal(t, int64(1), affected)
			require.NoError(t, execer.Close())
			require.NoError(t, conn.Close())
			require.Equal(t, [2]int{4, 10}, state(base))

			affected, err = drvr.Truncate(ctx, override, syn.Table, true)
			require.NoError(t, err)
			require.Equal(t, int64(4), affected)
			require.Equal(t, [2]int{0, 1}, state(base))

			if tc.inSynSchema {
				require.Equal(t, [2]int{3, 3}, state(inDefault))
			}
		})
	}
}
