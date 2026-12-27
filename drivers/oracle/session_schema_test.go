package oracle_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestSchemaOverride_SessionSchema verifies that a schema override is the
// current schema of every connection, as on Postgres and MySQL, so that native
// SQL, and lookups of an unqualified table, follow it. See #1744.
func TestSchemaOverride_SessionSchema(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Ora).Clone()
	src.Handle += "_override"
	src.Schema = "sys" // As in queries, the case doesn't matter.
	th.Add(src)

	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	gotSchema, err := drvr.CurrentSchema(th.Context, db)
	require.NoError(t, err)
	require.Equal(t, "SYS", gotSchema)

	// Every connection in the pool gets the override, not only the first:
	// hold two at once.
	for range 2 {
		conn, err := db.Conn(th.Context)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.Equal(t, "SYS", currentSchema(t, th, conn))
	}

	// DUAL belongs to SYS, and actor to the login.
	exists, err := drvr.TableExists(th.Context, db, "dual")
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = drvr.TableExists(th.Context, db, sakila.TblActor)
	require.NoError(t, err)
	require.False(t, exists)

	colTypes, err := drvr.TableColumnTypes(th.Context, db, "dual", nil)
	require.NoError(t, err)
	require.Len(t, colTypes, 1)
	require.Equal(t, "DUMMY", colTypes[0].Name())
}

func currentSchema(t *testing.T, th *testh.Helper, conn *sql.Conn) string {
	t.Helper()
	var name string
	err := conn.QueryRowContext(th.Context, `SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL`).Scan(&name)
	require.NoError(t, err)
	return name
}

// TestSchemaOverride_MissingSchema verifies that a source whose schema
// override doesn't exist can't be opened, so that native SQL doesn't run in
// the login's schema instead.
func TestSchemaOverride_MissingSchema(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Ora).Clone()
	src.Handle += "_missing"
	src.Schema = "no_such_schema"
	th.Add(src)

	_, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
	require.ErrorContains(t, err, "set current schema to {no_such_schema}")
	require.ErrorContains(t, err, "ORA-01435")
}
