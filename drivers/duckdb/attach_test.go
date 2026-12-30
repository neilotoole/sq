package duckdb_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// fileGrip is a driver.Grip that says that its data is in src, but doesn't open
// it.
type fileGrip struct {
	driver.Grip
	src      *source.Source
	writable bool
}

func (g fileGrip) BackingSource() (src *source.Source, readOnly bool) { return g.src, !g.writable }

func (g fileGrip) Source() *source.Source { return g.src }

// TestScratchEngine_AttachTables_fallback checks that AttachTables leaves a table
// that DuckDB can't attach for the caller to copy, and attaches the others.
func TestScratchEngine_AttachTables_fallback(t *testing.T) {
	th := testh.New(t)
	good, err := th.Grips().Open(th.Context, th.Source(sakila.Duck), driver.ModeReadOnly)
	require.NoError(t, err)

	dir := tu.TempDir(t)
	notDuck := filepath.Join(dir, "not.duckdb")
	require.NoError(t, os.WriteFile(notDuck, []byte("This isn't a database."), 0o600))
	newGrip := func(typ drivertype.Type, loc string) driver.Grip {
		return fileGrip{src: &source.Source{Handle: "@x", Location: location.Parse(typ, loc)}}
	}
	bad := newGrip(drivertype.DuckDB, "duckdb://"+filepath.ToSlash(notDuck))

	// If ATTACH had no TYPE, DuckDB would read this file with its sqlite extension,
	// if that's installed.
	sqliteFile := newGrip(drivertype.DuckDB, "duckdb://"+filepath.ToSlash(proj.Abs(fixt.BlobDBPath)))

	// In this file, film_list is a table. In Sakila, it's a view.
	other, err := th.Grips().Open(th.Context, &source.Source{Handle: "@other", Location: location.Parse(
		drivertype.DuckDB, "duckdb://"+filepath.ToSlash(filepath.Join(dir, "other.duckdb")),
	)}, driver.ModeReadWrite)
	require.NoError(t, err)
	otherDB, err := other.DB(th.Context)
	require.NoError(t, err)
	_, err = otherDB.ExecContext(th.Context, "CREATE TABLE film_list AS SELECT 1 AS id")
	require.NoError(t, err)
	require.NoError(t, other.Close())
	other = newGrip(drivertype.DuckDB, other.Source().Location.Reveal())

	scratch, err := driver.NewGrips(th.Registry(), th.Files(), nil, driver.ScratchEngines{Join: duckdb.ScratchEngine{}}).
		NewScratch(th.Context, driver.ScratchJoin)
	require.NoError(t, err)
	grip, err := scratch.Open(th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	from := tablefq.New("actor")
	tbls := []driver.AttachTable{
		{Grip: bad, From: from, To: tablefq.New("a1")},
		{Grip: bad, From: from, To: tablefq.New("a2")},
		{Grip: good, From: from, To: tablefq.New("a3")},
		{Grip: good, From: tablefq.New("nosuch"), To: tablefq.New("a4")},
		{Grip: good, From: tablefq.T{Catalog: "system", Schema: "main", Table: "actor"}, To: tablefq.New("a5")},
		// The scratch database already has a view of that name.
		{Grip: good, From: from, To: tablefq.New("a3")},
		{Grip: good, From: from, To: tablefq.New("a6")},
		{Grip: newGrip(drivertype.DuckDB, "duckdb://:memory:"), From: from, To: tablefq.New("a7")},
		{Grip: newGrip(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(notDuck)), From: from, To: tablefq.New("a8")},
		{Grip: other, From: tablefq.New("film_list"), To: tablefq.New("a9")},
		{Grip: good, From: tablefq.New("film_list"), To: tablefq.New("a10")},
		{Grip: fileGrip{src: other.Source(), writable: true}, From: tablefq.New("film_list"), To: tablefq.New("a11")},
		{Grip: sqliteFile, From: tablefq.New("blobs"), To: tablefq.New("a12")},
	}
	attached, err := duckdb.ScratchEngine{}.AttachTables(th.Context, db, tbls)
	require.NoError(t, err)
	var got []string
	for i, tbl := range tbls {
		if attached[i] {
			got = append(got, tbl.To.Table)
		}
	}
	require.Equal(t, []string{"a3", "a6", "a9"}, got)

	for _, tbl := range []string{"a3", "a6"} {
		var count int
		require.NoError(t, db.QueryRowContext(th.Context, "SELECT count(*) FROM "+tbl).Scan(&count))
		require.Equal(t, sakila.TblActorCount, count)
	}
	_, err = db.ExecContext(th.Context, "DELETE FROM src_1.main.actor")
	require.ErrorContains(t, err, "read-only")

	// An error because ctx is done isn't a reason to copy.
	ctx, cancel := context.WithCancel(th.Context)
	cancel()
	_, err = duckdb.ScratchEngine{}.AttachTables(ctx, db, tbls[2:3])
	require.ErrorIs(t, err, context.Canceled)
}
