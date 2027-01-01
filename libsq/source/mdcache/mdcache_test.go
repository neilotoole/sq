package mdcache_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/mdcache"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCache_Close_nil(t *testing.T) {
	var c *mdcache.Cache
	err := c.Close()
	require.NoError(t, err)
}

func TestCache_New(t *testing.T) {
	coll := &source.Collection{}
	// Note: grips is nil here, which is fine for construction.
	// Actual operations would fail, but we're just testing construction.
	c := mdcache.New(nil, coll, nil)
	require.NotNil(t, c)

	err := c.Close()
	require.NoError(t, err)
}

func TestCache_SourceMetaPair_nilSources(t *testing.T) {
	coll := &source.Collection{}
	c := mdcache.New(nil, coll, nil)
	t.Cleanup(func() { _ = c.Close() })

	ctx := context.Background()

	// Both nil
	md1, md2, err := c.SourceMetaPair(ctx, nil, nil, driver.MetadataOpts{})
	require.Error(t, err)
	require.Nil(t, md1)
	require.Nil(t, md2)
	require.Contains(t, err.Error(), "must not be nil")

	// First nil
	src := &source.Source{Handle: "@test"}
	md1, md2, err = c.SourceMetaPair(ctx, nil, src, driver.MetadataOpts{})
	require.Error(t, err)
	require.Nil(t, md1)
	require.Nil(t, md2)

	// Second nil
	md1, md2, err = c.SourceMetaPair(ctx, src, nil, driver.MetadataOpts{})
	require.Error(t, err)
	require.Nil(t, md1)
	require.Nil(t, md2)
}

func TestCache_TableNamesPair_nilSources(t *testing.T) {
	coll := &source.Collection{}
	c := mdcache.New(nil, coll, nil)
	t.Cleanup(func() { _ = c.Close() })

	ctx := context.Background()

	// Both nil
	tbls1, tbls2, err := c.TableNamesPair(ctx, nil, nil)
	require.Error(t, err)
	require.Nil(t, tbls1)
	require.Nil(t, tbls2)
	require.Contains(t, err.Error(), "must not be nil")

	// First nil
	src := &source.Source{Handle: "@test"}
	tbls1, tbls2, err = c.TableNamesPair(ctx, nil, src)
	require.Error(t, err)
	require.Nil(t, tbls1)
	require.Nil(t, tbls2)

	// Second nil
	tbls1, tbls2, err = c.TableNamesPair(ctx, src, nil)
	require.Error(t, err)
	require.Nil(t, tbls1)
	require.Nil(t, tbls2)
}

func TestCache_DBPropertiesPair_nilSources(t *testing.T) {
	coll := &source.Collection{}
	c := mdcache.New(nil, coll, nil)
	t.Cleanup(func() { _ = c.Close() })

	ctx := context.Background()

	// Both nil
	dbp1, dbp2, err := c.DBPropertiesPair(ctx, nil, nil)
	require.Error(t, err)
	require.Nil(t, dbp1)
	require.Nil(t, dbp2)
	require.Contains(t, err.Error(), "must not be nil")

	// First nil
	src := &source.Source{Handle: "@test"}
	dbp1, dbp2, err = c.DBPropertiesPair(ctx, nil, src)
	require.Error(t, err)
	require.Nil(t, dbp1)
	require.Nil(t, dbp2)

	// Second nil
	dbp1, dbp2, err = c.DBPropertiesPair(ctx, src, nil)
	require.Error(t, err)
	require.Nil(t, dbp1)
	require.Nil(t, dbp2)
}

// newCacheWithSL3 returns a Cache backed by the embedded SQLite sakila
// source (@sakila_sl3), which is available under -short. The returned
// cache is closed via t.Cleanup.
func newCacheWithSL3(t *testing.T) (*mdcache.Cache, *source.Source) {
	t.Helper()
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	coll := th.NewCollection(sakila.SL3)
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })
	return c, src
}

func TestCache_SourceMeta(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	md, err := c.SourceMeta(ctx, src.Handle, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md)
	require.Equal(t, src.Handle, md.Handle)

	// Second call should hit the cache and return the same pointer.
	md2, err := c.SourceMeta(ctx, src.Handle, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Same(t, md, md2)

	// Unknown handle should error (collection lookup fails).
	_, err = c.SourceMeta(ctx, "@does_not_exist", driver.MetadataOpts{})
	require.Error(t, err)
}

func TestCache_TableMeta(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	tbl := source.Table{Handle: src.Handle, Name: sakila.TblActor}
	r, err := c.TableMeta(ctx, tbl, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, r.Meta)
	require.Nil(t, r.NotExist)
	require.Equal(t, sakila.TblActor, r.Meta.Name)

	// Cached call returns the same pointer.
	r2, err := c.TableMeta(ctx, tbl, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Same(t, r.Meta, r2.Meta)

	// A nonexistent table isn't an error: the result has no metadata, and
	// carries the driver's not-found error, which names the table.
	missing := source.Table{Handle: src.Handle, Name: "no_such_table_xyz"}
	r3, err := c.TableMeta(ctx, missing, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Nil(t, r3.Meta)
	require.NotNil(t, r3.NotExist)
	require.Equal(t, "no_such_table_xyz", r3.NotExist.Name)

	// Unknown handle should error (collection lookup fails).
	_, err = c.TableMeta(ctx, source.Table{Handle: "@nope", Name: sakila.TblActor}, driver.MetadataOpts{})
	require.Error(t, err)
}

// TestCache_MetadataOpts verifies that metadata that leaves something out is cached
// separately from metadata that doesn't, so that a caller that wants everything
// always gets it.
func TestCache_MetadataOpts(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()
	tbl := source.Table{Handle: src.Handle, Name: sakila.TblActor}

	for _, tc := range []struct {
		opts driver.MetadataOpts
		want int64
	}{
		{opts: driver.MetadataOpts{SkipRowCounts: true, SkipForeignKeys: true}, want: -1},
		{opts: driver.MetadataOpts{SkipRowCounts: true}, want: -1},
		{opts: driver.MetadataOpts{SkipForeignKeys: true}, want: sakila.TblActorCount},
		{opts: driver.MetadataOpts{}, want: sakila.TblActorCount},
		{opts: driver.MetadataOpts{SkipRowCounts: true, SkipForeignKeys: true}, want: -1},
	} {
		r, err := c.TableMeta(ctx, tbl, tc.opts)
		require.NoError(t, err)
		require.Equal(t, tc.want, r.Meta.RowCount)
		require.Equal(t, tc.opts.SkipForeignKeys, r.Meta.FK == nil)

		r1, r2, err := c.TableMetaPair(ctx, tbl, tbl, tc.opts)
		require.NoError(t, err)
		require.Same(t, r.Meta, r1.Meta)
		require.Same(t, r.Meta, r2.Meta)

		md, err := c.SourceMeta(ctx, src.Handle, tc.opts)
		require.NoError(t, err)
		require.Equal(t, tc.want, md.Table(sakila.TblActor).RowCount)
		require.Equal(t, tc.opts.SkipForeignKeys, md.Table(sakila.TblActor).FK == nil)

		md1, md2, err := c.SourceMetaPair(ctx, src, src, tc.opts)
		require.NoError(t, err)
		require.Same(t, md, md1)
		require.Same(t, md, md2)
	}
}

func TestCache_TableNames(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	tbls, err := c.TableNames(ctx, src.Handle)
	require.NoError(t, err)
	require.Contains(t, tbls, sakila.TblActor)
	require.Contains(t, tbls, sakila.TblFilm)

	// Unknown handle should error.
	_, err = c.TableNames(ctx, "@does_not_exist")
	require.Error(t, err)
}

func TestCache_TableNames_SchemaOverride(t *testing.T) {
	th := testh.New(t)
	src := th.Source("@miscdb_duck")
	foo, bar := src.Clone(), src.Clone()
	foo.Handle, foo.Schema = "@foo", "foo"
	bar.Handle, bar.Schema = "@bar", "BAR"
	th.Add(foo)
	th.Add(bar)
	c := mdcache.New(th.Log(), th.NewCollection(foo.Handle, bar.Handle), th.Grips())
	t.Cleanup(func() { require.NoError(t, c.Close()) })

	left, right, err := c.TableNamesPair(th.Context, foo, bar)
	require.NoError(t, err)
	require.Equal(t, []string{"t1"}, left)
	require.Equal(t, []string{"t2"}, right)
}

func TestCache_DBProperties(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	props, err := c.DBProperties(ctx, src.Handle)
	require.NoError(t, err)
	require.NotEmpty(t, props)

	// Unknown handle should error.
	_, err = c.DBProperties(ctx, "@does_not_exist")
	require.Error(t, err)
}

func TestCache_TableMetaPair(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	tbl1 := source.Table{Handle: src.Handle, Name: sakila.TblActor}
	tbl2 := source.Table{Handle: src.Handle, Name: sakila.TblFilm}

	// Neither cached yet: parallel fetch path in getPair.
	r1, r2, err := c.TableMetaPair(ctx, tbl1, tbl2, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, r1.Meta)
	require.NotNil(t, r2.Meta)
	require.Equal(t, sakila.TblActor, r1.Meta.Name)
	require.Equal(t, sakila.TblFilm, r2.Meta.Name)

	// Both cached now: sequential path in getPair (has1 && has2).
	r1b, r2b, err := c.TableMetaPair(ctx, tbl1, tbl2, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Same(t, r1.Meta, r1b.Meta)
	require.Same(t, r2.Meta, r2b.Meta)
}

// TestCache_TableMetaPair_oneMissing verifies that when one table of a pair
// doesn't exist, the pair returns no error: the missing side has no metadata
// and carries the driver's not-found error, and the other side's metadata is
// returned. A missing table is a normal case for sq diff, so it must not fail
// the pair, or cancel the other side's fetch. See #1568.
func TestCache_TableMetaPair_oneMissing(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	tbl1 := source.Table{Handle: src.Handle, Name: sakila.TblActor}
	tbl2 := source.Table{Handle: src.Handle, Name: "no_such_table_xyz"}

	r1, r2, err := c.TableMetaPair(ctx, tbl1, tbl2, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, r1.Meta)
	require.Equal(t, sakila.TblActor, r1.Meta.Name)
	require.Nil(t, r2.Meta)
	require.NotNil(t, r2.NotExist)
	require.Equal(t, "no_such_table_xyz", r2.NotExist.Name)
}

func TestCache_TableMetaPair_oneCached(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	tbl1 := source.Table{Handle: src.Handle, Name: sakila.TblActor}
	tbl2 := source.Table{Handle: src.Handle, Name: sakila.TblFilm}

	// Prime only tbl1.
	_, err := c.TableMeta(ctx, tbl1, driver.MetadataOpts{})
	require.NoError(t, err)

	// has1 && !has2: takes the sequential branch (has1 || has2).
	r1, r2, err := c.TableMetaPair(ctx, tbl1, tbl2, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, r1.Meta)
	require.NotNil(t, r2.Meta)
	require.Equal(t, sakila.TblActor, r1.Meta.Name)
	require.Equal(t, sakila.TblFilm, r2.Meta.Name)
}

func TestCache_TableMetaPair_parallelError(t *testing.T) {
	c, _ := newCacheWithSL3(t)
	ctx := context.Background()

	// Neither key cached, both reference unknown handles: parallel
	// fetch path, both legs error, g.Wait returns an error.
	tbl1 := source.Table{Handle: "@nope1", Name: "t1"}
	tbl2 := source.Table{Handle: "@nope2", Name: "t2"}
	_, _, err := c.TableMetaPair(ctx, tbl1, tbl2, driver.MetadataOpts{})
	require.Error(t, err)
}

func TestCache_SourceMetaPair(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	md1, md2, err := c.SourceMetaPair(ctx, src, src, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md1)
	require.NotNil(t, md2)
	// Same handle: both legs resolve to the same cached entry.
	require.Same(t, md1, md2)
}

func TestCache_TableNamesPair(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	tbls1, tbls2, err := c.TableNamesPair(ctx, src, src)
	require.NoError(t, err)
	require.Contains(t, tbls1, sakila.TblActor)
	require.Contains(t, tbls2, sakila.TblActor)
}

func TestCache_DBPropertiesPair(t *testing.T) {
	c, src := newCacheWithSL3(t)
	ctx := context.Background()

	dbp1, dbp2, err := c.DBPropertiesPair(ctx, src, src)
	require.NoError(t, err)
	require.NotEmpty(t, dbp1)
	require.NotEmpty(t, dbp2)
}

// newCacheWithBadSrc returns a Cache whose collection holds a single
// source whose grip cannot be opened (its location lacks the required
// "sqlite3://" prefix). Every fetch therefore fails at the db()/grip
// resolution step, exercising those error branches.
func newCacheWithBadSrc(t *testing.T) *mdcache.Cache {
	t.Helper()
	th := testh.New(t)
	// Trigger internal initialization of the registry/grips.
	_ = th.Source(sakila.SL3)
	coll := &source.Collection{}
	bad := &source.Source{
		Handle:   "@bad",
		Location: location.Parse(drivertype.SQLite, "sqlite3:/missing-prefix/foo.db"),
	}
	require.NoError(t, coll.Add(bad))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestCache_fetch_openError(t *testing.T) {
	c := newCacheWithBadSrc(t)
	ctx := context.Background()

	_, err := c.DBProperties(ctx, "@bad")
	require.Error(t, err)

	_, err = c.TableNames(ctx, "@bad")
	require.Error(t, err)

	_, err = c.SourceMeta(ctx, "@bad", driver.MetadataOpts{})
	require.Error(t, err)

	_, err = c.TableMeta(ctx, source.Table{Handle: "@bad", Name: sakila.TblActor}, driver.MetadataOpts{})
	require.Error(t, err)
}

// newCacheWithCorruptSrc returns a Cache whose collection holds a single
// source that points at an on-disk file which is not a valid SQLite
// database. The grip opens, but driver queries fail, exercising the
// non-NotExist error branches of the fetch functions.
func newCacheWithCorruptSrc(t *testing.T) *mdcache.Cache {
	t.Helper()
	th := testh.New(t)
	_ = th.Source(sakila.SL3)

	p := filepath.Join(tu.TempDir(t), "corrupt.db")
	require.NoError(t, os.WriteFile(p,
		[]byte("this is not a sqlite database file, just junk bytes here"), 0o600))

	coll := &source.Collection{}
	bad := &source.Source{
		Handle:   "@corrupt",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+p),
	}
	require.NoError(t, coll.Add(bad))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestCache_fetch_queryError(t *testing.T) {
	c := newCacheWithCorruptSrc(t)
	ctx := context.Background()

	_, err := c.DBProperties(ctx, "@corrupt")
	require.Error(t, err)

	_, err = c.TableNames(ctx, "@corrupt")
	require.Error(t, err)

	_, err = c.SourceMeta(ctx, "@corrupt", driver.MetadataOpts{})
	require.Error(t, err)

	_, err = c.TableMeta(ctx, source.Table{Handle: "@corrupt", Name: sakila.TblActor}, driver.MetadataOpts{})
	require.Error(t, err)
}

// TestCache_fetch_driverError exercises the error branches inside the
// fetch functions that occur after db()/grip resolution succeeds but the
// driver metadata call itself fails. It primes the grip with a successful
// call (so the grip is cached and db() returns the already-open handle),
// then issues fetches with a canceled context: db() still succeeds, but
// the driver query fails with a non-NotExist error.
func TestCache_fetch_driverError(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	coll := th.NewCollection(sakila.SL3)

	// Prime the grip via one cache so the underlying *sql.DB is open
	// and cached in th.Grips().
	primer := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = primer.Close() })
	_, err := primer.DBProperties(context.Background(), src.Handle)
	require.NoError(t, err)

	// Use a fresh cache (empty) over the same grips, with a canceled
	// context. db() resolves the cached grip without re-pinging, then
	// the driver query fails with "context canceled".
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = c.DBProperties(ctx, src.Handle)
	require.Error(t, err)

	_, err = c.TableNames(ctx, src.Handle)
	require.Error(t, err)

	_, err = c.SourceMeta(ctx, src.Handle, driver.MetadataOpts{})
	require.Error(t, err)

	_, err = c.TableMeta(ctx, source.Table{Handle: src.Handle, Name: sakila.TblActor}, driver.MetadataOpts{})
	require.Error(t, err)
}

// TestCache_SourceMeta_brokenView verifies that SourceMeta preserves the
// available metadata and the error of a SQLite view whose underlying table
// was dropped. See #2482.
func TestCache_SourceMeta_brokenView(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@broken_view",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "broken_view.db")),
	}
	for _, stmt := range []string{
		"CREATE TABLE gone (v INTEGER)",
		"CREATE VIEW broken AS SELECT * FROM gone",
		"DROP TABLE gone",
	} {
		th.ExecSQL(src, stmt)
	}

	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })

	md, err := c.SourceMeta(th.Context, src.Handle, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md)
	view := md.Table("broken")
	require.NotNil(t, view)
	require.Equal(t, int64(-1), view.RowCount)
	require.Contains(t, view.Error, "no such table: main.gone")
	require.NotEmpty(t, view.ViewDefinition)
}

// TestCache_SourceMeta_notExist keeps the #1563 regression guard for a
// source whose metadata query itself fails as not found.
func TestCache_SourceMeta_notExist(t *testing.T) {
	th := testh.New(t)
	src := newFakeRqliteSrc(t, "@fake_rq", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"error":"no such table: sqlite_master"}]}`))
	})
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })

	md, err := c.SourceMeta(th.Context, src.Handle, driver.MetadataOpts{})
	require.ErrorContains(t, err, "sqlite_master")
	require.Nil(t, md)
	require.ErrorAs(t, err, new(*driver.NotExistError))
}

// A failed properties query on both sides must not make sq diff report equality.
func TestCache_DBPropertiesPair_notExist(t *testing.T) {
	th := testh.New(t)
	missing := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"error":"no such table: main.missing"}]}`))
	}
	left := newFakeRqliteSrc(t, "@left", missing)
	right := newFakeRqliteSrc(t, "@right", missing)
	coll := &source.Collection{}
	require.NoError(t, coll.Add(left))
	require.NoError(t, coll.Add(right))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })

	_, _, err := c.DBPropertiesPair(th.Context, left, right)
	require.ErrorAs(t, err, new(*driver.NotExistError))
	require.ErrorContains(t, err, "main.missing")
}

// TestCache_TableNames_notExist verifies that TableNames returns an error, not
// an empty list, when listing the source's tables fails as not found. An empty
// list would present every table in the source as absent, so that sq diff
// would treat a table that can't be read as empty. See #1563.
func TestCache_TableNames_notExist(t *testing.T) {
	th := testh.New(t)
	src := newFakeRqliteSrc(t, "@fake_rq", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"error":"no such table: sqlite_master"}]}`))
	})
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })

	names, err := c.TableNames(th.Context, src.Handle)
	require.Error(t, err)
	require.Nil(t, names)
	require.True(t, errz.Has[*driver.NotExistError](err), "want the driver's not-found error: %v", err)
}

// TestCache_TableNamesPair_failsFast verifies that when one fetch of a pair
// fails, the pair returns that error without waiting for the other fetch,
// and that the other fetch, canceled by the failure, isn't cached as failed.
// Here the left source's catalog query fails at once, and the right source's
// stalls until its request is canceled. The canceled request's error is the
// left source's error (the context's cause), not a context error, so it would
// otherwise be cached as the right source's result. See #1563.
func TestCache_TableNamesPair_failsFast(t *testing.T) {
	const stall = 10 * time.Second

	th := testh.New(t)
	bad := newFakeRqliteSrc(t, "@fake_rq_bad", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"error":"permission denied: sqlite_master"}]}`))
	})
	// The slow source's catalog query stalls until the pair has returned.
	var stalling atomic.Bool
	stalling.Store(true)
	slow := newFakeRqliteSrc(t, "@fake_rq_slow", func(w http.ResponseWriter, r *http.Request) {
		if stalling.Load() {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(stall):
			}
		}
		_, _ = w.Write([]byte(`{"results":[{"columns":["name"],"types":["text"],"values":[["t"]]}]}`))
	})

	coll := &source.Collection{}
	require.NoError(t, coll.Add(bad))
	require.NoError(t, coll.Add(slow))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })

	start := time.Now()
	_, _, err := c.TableNamesPair(th.Context, bad, slow)
	elapsed := time.Since(start)
	require.Error(t, err)
	require.Contains(t, err.Error(), "permission denied")
	require.False(t, errz.IsErrContext(err), "want the fetch error, not a context error: %v", err)
	require.Less(t, elapsed, stall/2, "the failure must not wait for the stalled fetch")
	stalling.Store(false)

	names, err := c.TableNames(th.Context, slow.Handle)
	require.NoError(t, err, "the canceled fetch must not be cached as failed")
	require.Equal(t, []string{"t"}, names)
}

// newFakeRqliteSrc returns an rqlite source with handle, pointed at a local
// fake rqlite server. The server answers catalog and pragma discovery
// queries with catalogFn and other queries, such as the ping, with a single row.
func newFakeRqliteSrc(t *testing.T, handle string, catalogFn http.HandlerFunc) *source.Source {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/db/query" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		query := r.URL.RawQuery + string(body)
		if strings.Contains(query, "sqlite_version") && strings.Contains(query, "pragma_database_list") {
			_, _ = w.Write([]byte(`{"results":[{"columns":["sqlite_version()","name"],` +
				`"types":["text","text"],"values":[["3.50.0","main"]]}]}`))
			return
		}
		if strings.Contains(query, "sqlite_master") || strings.Contains(query, "pragma_pragma_list") {
			catalogFn(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"columns":["1"],"types":["integer"],"values":[[1]]}]}`))
	}))
	t.Cleanup(server.Close)

	return &source.Source{
		Handle: handle,
		Location: location.Parse(drivertype.Rqlite,
			"rqlite://"+server.Listener.Addr().String()+"?disableClusterDiscovery=true"),
	}
}

// TestCache_TableMetaPair_failureDoesNotCancelPeer verifies that when one
// fetch of a pair fails, the other fetch isn't canceled, and so isn't cached
// as canceled. Previously, the first failure canceled the peer fetch, and the
// cache kept the cancellation as the peer's result: a later fetch of the peer
// returned "context canceled", and a later fetch of the pair combined the real
// error with that cancellation, so that the CLI printed only "canceled". See
// #1563.
func TestCache_TableMetaPair_failureDoesNotCancelPeer(t *testing.T) {
	th := testh.New(t)
	good := th.Source(sakila.SL3)
	coll := th.NewCollection(sakila.SL3)
	bad := &source.Source{
		Handle:   "@bad",
		Location: location.Parse(drivertype.SQLite, "sqlite3:/missing-prefix/foo.db"),
	}
	require.NoError(t, coll.Add(bad))
	c := mdcache.New(th.Log(), coll, th.Grips())
	t.Cleanup(func() { _ = c.Close() })

	badTbl := source.Table{Handle: bad.Handle, Name: sakila.TblActor}
	goodTbl := source.Table{Handle: good.Handle, Name: sakila.TblActor}

	_, _, err := c.TableMetaPair(th.Context, badTbl, goodTbl, driver.MetadataOpts{})
	require.Error(t, err)
	require.False(t, errz.IsErrContext(err), "want the fetch error, not a context error: %v", err)

	r, err := c.TableMeta(th.Context, goodTbl, driver.MetadataOpts{})
	require.NoError(t, err, "the peer fetch must not be cached as canceled")
	require.NotNil(t, r.Meta)

	_, _, err = c.TableMetaPair(th.Context, badTbl, goodTbl, driver.MetadataOpts{})
	require.Error(t, err)
	require.False(t, errz.IsErrContext(err), "want the fetch error, not a context error: %v", err)
}
