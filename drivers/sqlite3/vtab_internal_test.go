package sqlite3

import (
	"context"
	"database/sql"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh/tu"
)

// TestProbeTable_ErrorNotAboutTable verifies that an error that says nothing
// about whether the table can be opened is returned, rather than reported as
// the table being unreadable.
func TestProbeTable_ErrorNotAboutTable(t *testing.T) {
	const ddl = `CREATE VIRTUAL TABLE vt USING fts4(body)`
	ctx := context.Background()
	fp := tu.TempFile(t, "vtab.db")

	setup, err := sql.Open(dbDrvr, fp)
	require.NoError(t, err)
	t.Cleanup(func() { _ = setup.Close() })
	_, err = setup.ExecContext(ctx, ddl)
	require.NoError(t, err)

	db, err := sql.Open(dbDrvr, fp+"?_busy_timeout=0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	tblMeta, err := probeTable(ctx, db, "main", "vt", ddl, sqlz.TableTypeTable)
	require.NoError(t, err)
	require.Nil(t, tblMeta, "the table can be opened")

	// The table was dropped after it was listed.
	tblMeta, err = probeTable(ctx, db, "main", "dropped", ddl, sqlz.TableTypeTable)
	require.True(t, errz.Has[*driver.NotExistError](err))
	require.True(t, isNotExistFor(err, "dropped"))
	require.Nil(t, tblMeta)

	// Another connection has locked the database. Discard db's idle
	// connection, so that the probe must read the schema under the lock.
	db.SetMaxIdleConns(-1)
	lock, err := setup.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	_, err = lock.ExecContext(ctx, `BEGIN EXCLUSIVE`)
	require.NoError(t, err)

	tblMeta, err = probeTable(ctx, db, "main", "vt", ddl, sqlz.TableTypeTable)
	var sqliteErr sqlite3.Error
	require.ErrorAs(t, err, &sqliteErr)
	require.Equal(t, sqlite3.ErrBusy, sqliteErr.Code)
	require.Nil(t, tblMeta)
}
