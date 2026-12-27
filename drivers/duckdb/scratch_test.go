package duckdb_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestNewScratchSource verifies that the scratch source's DB can be written
// to, and that cleanup deletes its files, whether or not they exist.
func TestNewScratchSource(t *testing.T) {
	th := testh.New(t)
	// The path must not be taken for a secret placeholder.
	dir := filepath.Join(tu.TempDir(t), "${env:SQ_TEST_NOT_A_SECRET}")
	require.NoError(t, os.Mkdir(dir, 0o700))
	fpath := filepath.Join(dir, "scratch.db")

	src, clnup, err := duckdb.NewScratchSource(th.Context, fpath)
	require.NoError(t, err)
	require.Equal(t, drivertype.DuckDB, src.Type)
	require.Equal(t, source.ScratchHandle, src.Handle)
	require.NoFileExists(t, fpath)
	require.NoError(t, clnup(), "nothing to delete")

	drvr := th.DriverFor(src)
	grip, err := drvr.Open(th.Context, src, driver.ModeReadWrite)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, "CREATE TABLE t (id INTEGER)")
	require.NoError(t, err)
	require.NoError(t, grip.Close())
	require.FileExists(t, fpath)

	// DuckDB leaves a write-ahead log if it isn't closed cleanly.
	require.NoError(t, os.WriteFile(fpath+".wal", nil, 0o600))
	require.NoError(t, clnup())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}
