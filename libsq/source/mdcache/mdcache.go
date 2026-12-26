// Package mdcache contains a [Cache] that caches source metadata.
package mdcache

import (
	"context"
	"log/slog"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/oncecache"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Cache caches source metadata. Note that the accessor methods return the
// actual internal cache values, not copies, so the caller MUST NOT modify
// the returned values.
type Cache struct {
	coll     *source.Collection
	grips    *driver.Grips
	tblMeta  *oncecache.Cache[source.Table, TableMetaResult]
	srcMeta  *oncecache.Cache[string, *metadata.Source]
	tblNames *oncecache.Cache[string, []string]
	dbProps  *oncecache.Cache[string, map[string]any]
}

// New returns a new [Cache]. The log parameter is currently unused but
// reserved for future logging of cache events.
func New(_ *slog.Logger, coll *source.Collection, grips *driver.Grips) *Cache {
	c := &Cache{coll: coll, grips: grips}

	c.tblMeta = newOnceCache(c.fetchTableMeta, "mdcache.tblMeta")
	c.srcMeta = newOnceCache(c.fetchSourceMeta, "mdcache.srcMeta")
	c.tblNames = newOnceCache(c.fetchTableNames, "mdcache.tblNames")
	c.dbProps = newOnceCache(c.fetchDBProps, "mdcache.dbProps")

	return c
}

// newOnceCache returns an [oncecache.Cache] that doesn't keep a fetch that
// failed after its ctx ended: see [dropCtxDoneFill].
func newOnceCache[K comparable, V any](fetch oncecache.FetchFunc[K, V], name string) *oncecache.Cache[K, V] {
	return oncecache.New[K, V](
		fetch,
		oncecache.Name(name),
		oncecache.OnFill(dropCtxDoneFill[K, V]),
		// oncecache.Log(log, slog.LevelDebug),
	)
}

// dropCtxDoneFill is an [oncecache.OnFill] callback that removes an entry
// whose fetch failed after the fetch's ctx ended. Such an error is most
// likely that ctx's, and says nothing about the key, so a later fetch of the
// key, with a live ctx, should try again rather than get the stale error.
//
// The ctx is that of the call that ran the fetch, not of the other callers
// waiting on it, or of later callers that get the cached entry. The callback
// runs before the waiting callers get the result, and they still get the
// error. Delete removes the key's current entry, which is the one being
// filled, unless that one was removed during the fetch and the key requested
// again since. Removing the new entry instead only costs another fetch.
func dropCtxDoneFill[K comparable, V any](ctx context.Context, key K, _ V, err error) {
	if err == nil || ctx.Err() == nil {
		return
	}
	if c := oncecache.FromContext[K, V](ctx); c != nil {
		c.Delete(ctx, key)
		if dropped, ok := ctx.Value(droppedKey{}).(*atomic.Bool); ok {
			dropped.Store(true)
		}
	}
}

// droppedKey is the ctx key of an *atomic.Bool that [dropCtxDoneFill] sets when
// it calls Delete for the entry of a fetch that ran with that ctx.
type droppedKey struct{}

// Close closes the cache.
func (c *Cache) Close() error {
	if c == nil {
		return nil
	}

	return errz.Combine(
		c.tblNames.Close(),
		c.tblMeta.Close(),
		c.srcMeta.Close(),
		c.dbProps.Close(),
	)
}

// TableMetaResult is the result of fetching a table's metadata. If the table
// isn't found, Meta is nil and NotExist is the driver's not-found error, which
// isn't returned as an error: a missing table is a normal case for a caller
// such as sq diff, and a pair fetch fails on its first error (see
// [Cache.TableMetaPair]).
type TableMetaResult struct {
	// Meta is the table's metadata, or nil if the table isn't found.
	Meta *metadata.Table

	// NotExist is the driver's error if the table isn't found, else nil.
	// Its Name field may say which table or view wasn't found, which isn't
	// necessarily the table itself: see [driver.NotExistError].
	NotExist *driver.NotExistError
}

// TableMeta returns the metadata for tbl. The returned value's Meta is the
// internal cache entry, so the caller MUST NOT modify it. Use
// [metadata.Table.Clone] if necessary. If tbl isn't found, no error is
// returned: see [TableMetaResult].
func (c *Cache) TableMeta(ctx context.Context, tbl source.Table) (TableMetaResult, error) {
	return c.tblMeta.Get(ctx, tbl)
}

// SourceMeta returns the metadata for the source. The returned value is the
// internal cache entry, so the caller MUST NOT modify it. Use
// [metadata.Source.Clone] if necessary.
func (c *Cache) SourceMeta(ctx context.Context, handle string) (*metadata.Source, error) {
	return c.srcMeta.Get(ctx, handle)
}

// TableNames returns the table names for the source. The returned value is the
// internal cache entry, so the caller MUST NOT modify it.
func (c *Cache) TableNames(ctx context.Context, handle string) ([]string, error) {
	return c.tblNames.Get(ctx, handle)
}

// DBProperties returns the DB properties for the source. The returned value is the
// internal cache entry, so the caller MUST NOT modify it.
func (c *Cache) DBProperties(ctx context.Context, handle string) (map[string]any, error) {
	return c.dbProps.Get(ctx, handle)
}

// TableMetaPair returns the metadata of tbl1 and tbl2. The returned values'
// Meta fields are the internal cache entries, so the caller MUST NOT modify
// them. Use [metadata.Table.Clone] if necessary. A table that isn't found isn't
// an error: see [TableMetaResult].
func (c *Cache) TableMetaPair(ctx context.Context, tbl1, tbl2 source.Table) (r1, r2 TableMetaResult, err error) {
	return getPair(ctx, c.tblMeta, tbl1, tbl2)
}

// SourceMetaPair returns the [metadata.Source] pair for src1 and src2. The
// returned values are the internal cache entries, so the caller MUST NOT modify
// them. Use [metadata.Source.Clone] if necessary.
func (c *Cache) SourceMetaPair(ctx context.Context, src1, src2 *source.Source) (md1, md2 *metadata.Source, err error) {
	if src1 == nil || src2 == nil {
		return nil, nil, errz.New("src1 and src2 must not be nil")
	}
	return getPair(ctx, c.srcMeta, src1.Handle, src2.Handle)
}

// TableNamesPair returns the table names for src1 and src2. The returned
// values are the internal cache entries, so the caller MUST NOT modify them.
func (c *Cache) TableNamesPair(ctx context.Context, src1, src2 *source.Source) (tbls1, tbls2 []string, err error) {
	if src1 == nil || src2 == nil {
		return nil, nil, errz.New("src1 and src2 must not be nil")
	}
	return getPair(ctx, c.tblNames, src1.Handle, src2.Handle)
}

// DBPropertiesPair returns the DB properties for src1 and src2. The returned
// values are the internal cache entries, so the caller MUST NOT modify them.
func (c *Cache) DBPropertiesPair(ctx context.Context,
	src1, src2 *source.Source,
) (dbp1, dbp2 map[string]any, err error) {
	if src1 == nil || src2 == nil {
		return nil, nil, errz.New("src1 and src2 must not be nil")
	}
	return getPair(ctx, c.dbProps, src1.Handle, src2.Handle)
}

// db is a convenience method that gets the sqlz.DB and driver.SQLDriver for
// src.
func (c *Cache) db(ctx context.Context, src *source.Source) (sqlz.DB, driver.SQLDriver, error) {
	grip, err := c.grips.Open(ctx, src, driver.ModeReadOnly)
	if err != nil {
		return nil, nil, err
	}
	d, err := grip.DB(ctx)
	if err != nil {
		return nil, nil, err
	}

	return d, grip.SQLDriver(), nil
}

func (c *Cache) fetchDBProps(ctx context.Context, handle string) (map[string]any, error) {
	src, err := c.coll.Get(handle)
	if err != nil {
		return nil, err
	}

	db, drvr, err := c.db(ctx, src)
	if err != nil {
		return nil, err
	}

	dbProps, err := drvr.DBProperties(ctx, db)
	if err != nil {
		if errz.Has[*driver.NotExistError](err) {
			return nil, nil //nolint:nilnil
		}
		return nil, err
	}
	return dbProps, nil
}

func (c *Cache) fetchTableNames(ctx context.Context, handle string) ([]string, error) {
	src, err := c.coll.Get(handle)
	if err != nil {
		return nil, err
	}

	db, drvr, err := c.db(ctx, src)
	if err != nil {
		return nil, err
	}

	// A not-found error isn't reported as an empty list: the source exists, so
	// the error is for the catalog query, and an empty list would present every
	// table as absent.
	tbls, err := drvr.ListTableNames(ctx, db, src.Schema, true, true)
	if err != nil {
		return nil, err
	}
	return tbls, nil
}

func (c *Cache) fetchTableMeta(ctx context.Context, tbl source.Table) (TableMetaResult, error) {
	grip, err := c.gripForTable(ctx, tbl)
	if err != nil {
		return TableMetaResult{}, err
	}

	md, err := grip.TableMetadata(ctx, tbl.Name)
	if err != nil {
		if nfe, ok := errz.As[*driver.NotExistError](err); ok {
			return TableMetaResult{NotExist: nfe}, nil
		}
		return TableMetaResult{}, err
	}
	return TableMetaResult{Meta: md}, nil
}

func (c *Cache) fetchSourceMeta(ctx context.Context, handle string) (*metadata.Source, error) {
	grip, err := c.gripForHandle(ctx, handle)
	if err != nil {
		return nil, err
	}

	// Unlike the table fetches, a not-found error isn't reported as nil
	// metadata: the source exists, so the error is for something in it, such
	// as a SQLite view whose underlying table was dropped. Nil metadata would
	// present the source as empty.
	md, err := grip.SourceMetadata(ctx, false)
	if err != nil {
		return nil, err
	}
	if src := grip.Source(); md != nil && src != nil && src.SecretsResolved && md.Location == src.Location {
		md.SecretsResolved = true
	}
	return md, nil
}

func (c *Cache) gripForTable(ctx context.Context, tbl source.Table) (grip driver.Grip, err error) {
	src, err := c.coll.Get(tbl.Handle)
	if err != nil {
		return nil, err
	}

	return c.grips.Open(ctx, src, driver.ModeReadOnly)
}

func (c *Cache) gripForHandle(ctx context.Context, handle string) (grip driver.Grip, err error) {
	src, err := c.coll.Get(handle)
	if err != nil {
		return nil, err
	}

	return c.grips.Open(ctx, src, driver.ModeReadOnly)
}

// getPair is a helper that fetches a pair of values from the cache. If both
// values are absent from the cache, they are fetched in parallel.
func getPair[K comparable, V any](ctx context.Context, c *oncecache.Cache[K, V],
	key1, key2 K,
) (val1, val2 V, err error) {
	has1, has2 := c.Has(key1), c.Has(key2)

	if has1 || has2 {
		// We've got at least one of the pair, so there's no need for parallel
		// fetching, as one of them will come quickly from the Cache, and the other
		// will do the long fetch from the DB.
		var err1, err2 error
		val1, err1 = c.Get(ctx, key1)
		val2, err2 = c.Get(ctx, key2)
		return val1, val2, errz.Combine(err1, err2)
	}

	// We've got neither. Fetch both in parallel. The first failure cancels the
	// other fetch, so that the error isn't held up by it. The other fetch's
	// error can't be told apart from a real one: the context's cause is the
	// first fetch's error, and a canceled fetch can return that cause, wrapped
	// or as is. So each fetch that fails claims to be first, and the first to
	// claim it failed before any cancellation. Its error is returned, and the
	// other fetch's entry, if that fetch failed too, is removed from the cache,
	// so that a later fetch of that key retries it. If this call ran that fetch,
	// and it failed after the cancellation, dropCtxDoneFill already removed its
	// entry, and the key may have been fetched again since, so it isn't removed
	// here too. But that fetch can also fail on its own just before the
	// cancellation, or be one that another caller ran. In the last case, this
	// can remove a newer entry, which only costs another fetch.
	const (
		noneFailed = iota
		key1Failed
		key2Failed
	)
	var (
		firstFailed        atomic.Int32
		dropped1, dropped2 atomic.Bool
		err1, err2         error
	)
	g, gCtx := errgroup.WithContext(ctx)
	ch1 := make(chan V, 1)
	g.Go(func() error {
		v, gErr := c.Get(context.WithValue(gCtx, droppedKey{}, &dropped1), key1)
		if gErr != nil {
			firstFailed.CompareAndSwap(noneFailed, key1Failed)
		}
		ch1 <- v
		err1 = gErr
		return gErr
	})
	ch2 := make(chan V, 1)
	g.Go(func() error {
		v, gErr := c.Get(context.WithValue(gCtx, droppedKey{}, &dropped2), key2)
		if gErr != nil {
			firstFailed.CompareAndSwap(noneFailed, key2Failed)
		}
		ch2 <- v
		err2 = gErr
		return gErr
	})
	_ = g.Wait()
	val1, val2 = <-ch1, <-ch2

	switch firstFailed.Load() {
	case key1Failed:
		if err2 != nil && ctx.Err() == nil && !dropped2.Load() {
			c.Delete(ctx, key2)
		}
		return val1, val2, err1
	case key2Failed:
		if err1 != nil && ctx.Err() == nil && !dropped1.Load() {
			c.Delete(ctx, key1)
		}
		return val1, val2, err2
	default:
		return val1, val2, nil
	}
}
