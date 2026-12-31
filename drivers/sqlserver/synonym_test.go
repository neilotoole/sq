package sqlserver_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestSynonym_Identity verifies that rows can be written through a synonym if
// that needs a statement that doesn't accept one: SET IDENTITY_INSERT, for a
// row that has a value for the identity column, or DBCC CHECKIDENT, to reset
// the identity.
//
// It also verifies that no other table changes. If a synonym's definition
// doesn't name a schema, the table that it refers to isn't always the one that a
// statement with the same name would use. So there are tables with the same name
// in several schemas and in two databases, and the users' default schema isn't
// dbo.
func TestSynonym_Identity(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.MS)
	ctx := th.Context
	adminDB := th.OpenDB(src)

	exec := func(stmt string) {
		t.Helper()
		_, err := adminDB.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	// owner owns the databases, because DBCC CHECKIDENT needs that. limited owns only
	// schema own, and can't see the tables in the others.
	db1, db2 := stringz.UniqSuffix("syn_db1"), stringz.UniqSuffix("syn_db2")
	owner, limited := stringz.UniqSuffix("syn_owner"), stringz.UniqSuffix("syn_limited")
	password := stringz.UniqSuffix("Aa1_")
	t.Cleanup(func() {
		var stmts []string
		for _, name := range []string{db1, db2} {
			stmts = append(stmts, fmt.Sprintf("IF DB_ID('%[1]s') IS NOT NULL BEGIN "+
				"ALTER DATABASE %[1]s SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE %[1]s END", name))
		}
		for _, name := range []string{owner, limited} {
			stmts = append(stmts, fmt.Sprintf("IF SUSER_ID('%[1]s') IS NOT NULL DROP LOGIN %[1]s", name))
		}
		for _, stmt := range stmts {
			_, err := adminDB.ExecContext(context.WithoutCancel(ctx), stmt)
			assert.NoError(t, err)
		}
	})

	// The tables' names have characters that need quoting. In each database, tblAll
	// is in every schema, and tblSome isn't in schema syn.
	const tblAll, tblSome = `[all"]].x'y]`, `[some"]].x'y]`
	schemas := []string{"dbo", "own", "syn"}
	for _, user := range []string{owner, limited} {
		exec(fmt.Sprintf("CREATE LOGIN %s WITH PASSWORD = '%s', CHECK_POLICY = OFF", user, password))
	}
	var tbls []string
	for _, name := range []string{db1, db2} {
		exec("CREATE DATABASE " + name)
		inDB := func(stmt string) {
			t.Helper()
			exec("EXEC " + name + "..sp_executesql N" + stringz.SingleQuote(stmt))
		}
		for _, user := range []string{owner, limited} {
			inDB("CREATE USER " + user + " FOR LOGIN " + user + " WITH DEFAULT_SCHEMA = own")
		}
		inDB("ALTER ROLE db_owner ADD MEMBER " + owner)
		for _, schma := range schemas {
			if schma != "dbo" {
				inDB("CREATE SCHEMA " + schma)
			}
			if schma == "own" {
				inDB("ALTER AUTHORIZATION ON SCHEMA::own TO " + limited)
			}
			for _, tbl := range []string{tblAll, tblSome} {
				if schma == "syn" && tbl == tblSome {
					continue
				}
				inDB("CREATE TABLE " + schma + "." + tbl + " (id INT IDENTITY PRIMARY KEY, name NVARCHAR(20))")
				tbls = append(tbls, name+"."+schma+"."+tbl)
			}
		}
		inDB("CREATE VIEW own.vw AS SELECT * FROM own." + tblAll)
		inDB("CREATE VIEW dbo.hidden_vw AS SELECT * FROM dbo." + tblAll)
	}

	// reset gives every table three rows.
	reset := func() {
		t.Helper()
		var sb strings.Builder
		for _, tbl := range tbls {
			fmt.Fprintf(&sb, "TRUNCATE TABLE %[1]s; INSERT INTO %[1]s (name) VALUES ('a'), ('b'), ('c');\n", tbl)
		}
		exec(sb.String())
	}
	// state returns the row count and last identity value of every table.
	state := func() map[string][2]int {
		t.Helper()
		got := map[string][2]int{}
		for _, tbl := range tbls {
			var v [2]int
			require.NoError(t, adminDB.QueryRowContext(ctx, "SELECT COUNT(*), IDENT_CURRENT(@p1) FROM "+tbl, tbl).
				Scan(&v[0], &v[1]))
			got[tbl] = v
		}
		return got
	}
	// wantState is the state after reset, except that tbl's is v.
	wantState := func(tbl string, v [2]int) map[string][2]int {
		want := map[string][2]int{}
		for _, name := range tbls {
			want[name] = [2]int{3, 3}
		}
		if tbl != "" {
			require.Contains(t, want, tbl)
			want[tbl] = v
		}
		return want
	}

	testCases := []struct {
		name string
		// schema is the schema of the synonym, and the source's schema override.
		schema string
		// def is the synonym's definition.
		def string
		// want is the table that the synonym refers to, or the table of the view that
		// it refers to.
		want string
		// grants are the permissions on the synonym of user limited. If it's empty,
		// the user is owner.
		grants string
		// insertErr and truncateErr are the errors, if any.
		insertErr, truncateErr string
		// deletes is true if the rows are deleted although truncateErr is set.
		deletes bool
	}{
		{name: "table", schema: "dbo", def: tblAll, want: db1 + ".dbo." + tblAll},
		{name: "table_in_synonym_schema", schema: "syn", def: tblAll, want: db1 + ".syn." + tblAll},
		{name: "table_not_in_synonym_schema", schema: "syn", def: tblSome, want: db1 + ".dbo." + tblSome},
		{name: "schema", schema: "dbo", def: "own." + tblAll, want: db1 + ".own." + tblAll},
		{name: "db_no_schema", schema: "dbo", def: db1 + ".." + tblAll, want: db1 + ".dbo." + tblAll},
		{name: "db_no_schema_in_synonym_schema", schema: "syn", def: db1 + ".." + tblAll, want: db1 + ".syn." + tblAll},
		{name: "db_no_schema_not_in_synonym_schema", schema: "syn", def: db1 + ".." + tblSome, want: db1 + ".dbo." + tblSome},
		{name: "other_db_no_schema", schema: "dbo", def: db2 + ".." + tblAll, want: db2 + ".dbo." + tblAll},
		{name: "other_db", schema: "dbo", def: db2 + ".own." + tblAll, want: db2 + ".own." + tblAll},
		{
			// The user can write through the synonym, but can't see the table.
			name: "hidden_table", schema: "syn", def: tblAll, want: db1 + ".syn." + tblAll,
			grants:    "SELECT, INSERT, DELETE",
			insertErr: "ERROR 1088", truncateErr: "ERROR 2557", deletes: true,
		},
		{
			// As for the view itself, the view's table isn't used instead.
			name: "view", schema: "dbo", def: "own.vw", want: db1 + ".own." + tblAll,
			insertErr: "ERROR 8105", truncateErr: "is a synonym for a view",
		},
		{
			name: "other_db_view", schema: "dbo", def: db2 + ".own.vw", want: db2 + ".own." + tblAll,
			insertErr: "ERROR 8105", truncateErr: "is a synonym for a view",
		},
		{
			// The user can write through the synonym, but can't see the view.
			name: "hidden_view", schema: "syn", def: "dbo.hidden_vw", want: db1 + ".dbo." + tblAll,
			grants:    "SELECT, INSERT, DELETE",
			insertErr: "ERROR 1088", truncateErr: "is a synonym for a view",
		},
		{
			// SQL Server doesn't say what the synonym refers to.
			name: "no_select_permission", schema: "syn", def: tblAll, grants: "DELETE",
			insertErr:   "SELECT permission was denied",
			truncateErr: "deleted no rows",
		},
		{
			name: "no_such_table", schema: "dbo", def: "nope",
			insertErr:   "refers to an invalid object",
			truncateErr: "deleted no rows",
		},
	}

	// open opens a source that logs in to db1 as user.
	open := func(t *testing.T, name, user, schma string) (*source.Source, driver.Grip) {
		t.Helper()
		loc, err := url.Parse(src.Location.Reveal())
		require.NoError(t, err)
		loc.User = url.UserPassword(user, password)
		query := loc.Query()
		query.Set("database", db1)
		loc.RawQuery = query.Encode()
		userSrc := src.Clone()
		userSrc.Handle += "_" + name
		userSrc.Location = src.Location.WithText(loc.String())
		userSrc.Schema = schma
		th.Add(userSrc)
		return userSrc, th.Open(userSrc)
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			reset()
			const syn = `syn"].x'y`
			fqSyn := tc.schema + `.[syn"]].x'y]`
			inDB := func(stmt string) {
				t.Helper()
				exec("EXEC " + db1 + "..sp_executesql N" + stringz.SingleQuote(stmt))
			}
			inDB("CREATE SYNONYM " + fqSyn + " FOR " + tc.def)
			t.Cleanup(func() { inDB("DROP SYNONYM " + fqSyn) })
			user := owner
			if tc.grants != "" {
				user = limited
				inDB("GRANT " + tc.grants + " ON " + fqSyn + " TO " + user)
			}

			userSrc, grip := open(t, tc.name, user, tc.schema)
			db, err := grip.DB(ctx)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			// IDENTITY_INSERT is for a session, so use one connection.
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, conn.Close()) })
			insert := func() error {
				execer, err := drvr.PrepareInsertStmt(ctx, conn, syn, []string{"id", "name"}, 1)
				if err != nil {
					return err
				}
				defer func() { assert.NoError(t, execer.Close()) }()
				rec := []any{int64(10), "j"}
				require.NoError(t, execer.Munge(rec))
				_, err = execer.Exec(ctx, rec...)
				return err
			}

			wantRows := int64(3)
			if err = insert(); tc.insertErr == "" {
				require.NoError(t, err)
				wantRows++
				require.Equal(t, wantState(tc.want, [2]int{4, 10}), state())
			} else {
				require.ErrorContains(t, err, tc.insertErr)
				require.Equal(t, wantState("", [2]int{}), state())
			}

			affected, err := drvr.Truncate(ctx, userSrc, syn, true)
			switch {
			case tc.truncateErr == "":
				require.NoError(t, err)
				require.Equal(t, wantRows, affected)
				require.Equal(t, wantState(tc.want, [2]int{0, 1}), state())
			case tc.deletes:
				require.ErrorContains(t, err, tc.truncateErr)
				require.Equal(t, wantState(tc.want, [2]int{0, 3}), state())
			default:
				require.ErrorContains(t, err, tc.truncateErr)
				require.Zero(t, affected)
				require.Equal(t, wantState("", [2]int{}), state())
			}
		})
	}

	// This has no synonym, but it needs a user that can't see the view.
	t.Run("hidden_view_without_synonym", func(t *testing.T) {
		reset()
		exec("EXEC " + db1 + "..sp_executesql N" + stringz.SingleQuote(
			"GRANT SELECT, DELETE ON dbo.hidden_vw TO "+limited+
				"; DENY VIEW DEFINITION ON dbo.hidden_vw TO "+limited,
		))

		userSrc, grip := open(t, "hidden_view_without_synonym", limited, "dbo")
		affected, err := grip.SQLDriver().Truncate(ctx, userSrc, "hidden_vw", true)
		require.ErrorContains(t, err, "is a view, not a table")
		require.Zero(t, affected)
		require.Equal(t, wantState("", [2]int{}), state())
	})
}
