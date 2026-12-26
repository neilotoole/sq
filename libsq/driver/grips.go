package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// ScratchSrcFunc is a function that returns a scratch source.
// The caller is responsible for invoking cleanFn, which is nil if the
// scratch source belongs to the user, rather than being created by sq.
type ScratchSrcFunc func(ctx context.Context, name string) (src *source.Source, cleanFn func() error, err error)

// Grips provides a mechanism for getting Grip instances.
// Note that at this time instances returned by Open are cached
// and then closed by Close. This may be a bad approach.
type Grips struct {
	drvrs        Provider
	closeErr     error
	scratchSrcFn ScratchSrcFunc

	files *files.Files

	// secretReg resolves ${scheme:path} placeholders in source Locations
	// at open time (see ResolveSourceSecrets). It may be nil, in which
	// case the first (uncached) open of a source whose Location contains
	// placeholders fails; cache hits are served before resolution runs.
	secretReg *secret.Registry

	// grips caches open Grip instances by handle, catalog and schema
	// overrides, and access mode. Each connection is registered on clnup.
	grips map[gripCacheKey]Grip

	// openTimeouts holds the error of each source whose open timed out, so
	// that Open can return it again without waiting for another connection
	// attempt to time out. See rememberOpenTimeout.
	openTimeouts map[gripCacheKey]openTimeout

	clnup     *cleanup.Cleanup
	closeOnce sync.Once
	mu        sync.Mutex
}

type gripCacheKey struct {
	handle  string
	catalog string
	schema  string
	mode    string
}

// openTimeout is the error from an attempt to open a source that timed out.
type openTimeout struct {
	err error

	// location is the source's location, before any secret placeholders are
	// resolved. A source with the same handle but another location is tried.
	location string
}

func newGripCacheKey(src *source.Source, mode AccessMode) gripCacheKey {
	return gripCacheKey{handle: src.Handle, catalog: src.Catalog, schema: src.Schema, mode: mode.suffix()}
}

// scratchSrc returns the scratch source from gs.scratchSrcFn, with the
// secret placeholders in its location resolved, as Open does for any
// other source. A scratch source configured with "sq scratch @handle"
// can have a location such as ${env:SCRATCH_DSN}; the default SQLite
// scratch source is a literal and passes through as is. If err is
// non-nil, cleanFn is nil.
func (gs *Grips) scratchSrc(ctx context.Context, name string) (src *source.Source, cleanFn func() error, err error) {
	if src, cleanFn, err = gs.scratchSrcFn(ctx, name); err != nil {
		return nil, nil, err
	}

	resolved, err := ResolveSourceSecrets(ctx, gs.secretReg, src)
	if err != nil {
		lg.WarnIfFuncError(lg.FromContext(ctx), "Clean up scratch source", cleanFn)
		return nil, nil, err
	}
	return resolved, cleanFn, nil
}

// NewGrips returns a Grips instance. secretReg resolves secret
// placeholders in source Locations at open time; it may be nil if no
// source uses placeholders.
func NewGrips(drvrs Provider, fs *files.Files, secretReg *secret.Registry,
	scratchSrcFn ScratchSrcFunc,
) *Grips {
	return &Grips{
		drvrs:        drvrs,
		mu:           sync.Mutex{},
		scratchSrcFn: scratchSrcFn,
		files:        fs,
		secretReg:    secretReg,
		grips:        map[gripCacheKey]Grip{},
		openTimeouts: map[gripCacheKey]openTimeout{},
		clnup:        cleanup.New(),
	}
}

// Open returns an opened Grip for src. The returned Grip may be cached and
// returned on future invocations with the same source handle, catalog and
// schema overrides, and access mode. The cache key ignores src.Location and
// src.Options. The caller should typically leave the Grip open so [Grips.Close]
// can release it along with the other cached grips.
//
// The access mode is given by mode (pass ModeReadWrite for a normal open,
// ModeReadOnly or ModeReadOnlyExplicit for a read-only open). Separate
// namespace overrides and access modes yield independent grips. A cache hit
// returns the existing grip before secret resolution.
//
// If opening src times out, later calls for the same source return the same
// error without trying to connect again, until [Grips.Reset] is called. After
// any other error, a later call tries again.
//
// Arg mode is forwarded to Driver.Open.
//
// The options in ctx, which hold the base config, are merged into the options
// of the source that the driver gets (see SourceWithBaseOptions). The caller's
// src isn't changed.
//
// NOTE: This entire logic re caching/not-closing is a bit sketchy,
// and needs to be revisited.
func (gs *Grips) Open(ctx context.Context, src *source.Source, mode AccessMode) (Grip, error) {
	gs.mu.Lock()
	defer gs.mu.Unlock()

	// Merge here, and not in doOpen: openCachedGripFor calls doOpen for the
	// cache DB of a document source, with a ctx that has the document source's
	// own options, which must not apply to the cache DB.
	src = SourceWithBaseOptions(src, options.FromContext(ctx))

	key := newGripCacheKey(src, mode)
	if failed, ok := gs.openTimeouts[key]; ok && failed.location == src.Location {
		return nil, failed.err
	}

	g, err := gs.doOpen(ctx, src, mode)
	if err != nil {
		gs.rememberOpenTimeout(ctx, key, src, err)
		return nil, err
	}
	gs.clnup.AddC(g)
	gs.grips[key] = g
	return g, nil
}

// rememberOpenTimeout records err for Open to return it again, if err says that
// opening src timed out. If ctx itself is done, err may say nothing about src,
// so it isn't recorded. The caller must hold gs.mu.
func (gs *Grips) rememberOpenTimeout(ctx context.Context, key gripCacheKey, src *source.Source, err error) {
	if ctx.Err() != nil {
		return
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		gs.openTimeouts[key] = openTimeout{err: err, location: src.Location}
	}
}

// DriverFor returns the driver for typ.
func (gs *Grips) DriverFor(typ drivertype.Type) (Driver, error) {
	return gs.drvrs.DriverFor(typ)
}

// DriverOf returns the driver of the cached Grip for src, or else the driver for
// src's type. It doesn't open src. A cached Grip can have another driver than
// that of src's type, if the source behind the handle changed, or if it's a
// document source.
func (gs *Grips) DriverOf(src *source.Source, mode AccessMode) (Driver, error) {
	gs.mu.Lock()
	grip, ok := gs.grips[newGripCacheKey(src, mode)]
	gs.mu.Unlock()
	if ok {
		return grip.SQLDriver(), nil
	}
	return gs.drvrs.DriverFor(src.Type)
}

// RegisteredSQLDrivers returns the available SQL drivers without opening
// any connections. The second result is false for a provider that cannot
// enumerate its drivers.
func (gs *Grips) RegisteredSQLDrivers() ([]SQLDriver, bool) {
	reg, ok := gs.drvrs.(*Registry)
	if !ok {
		return nil, false
	}
	reg.mu.Lock()
	types := slices.Clone(reg.types)
	reg.mu.Unlock()
	var drivers []SQLDriver
	for _, typ := range types {
		drvr, err := reg.DriverFor(typ)
		if err != nil {
			return nil, false
		}
		if sqlDrvr, ok := drvr.(SQLDriver); ok {
			drivers = append(drivers, sqlDrvr)
		}
	}
	return drivers, true
}

// IsSQLSource returns true if src's driver is a SQLDriver.
func (gs *Grips) IsSQLSource(src *source.Source) bool {
	if src == nil {
		return false
	}

	drvr, err := gs.drvrs.DriverFor(src.Type)
	if err != nil {
		return false
	}

	if _, ok := drvr.(SQLDriver); ok {
		return true
	}

	return false
}

// SourceWithBaseOptions returns a clone of src whose options are those of base,
// typically the base config, overlaid with src's own options. Drivers read
// source.Source.Options, so without this they don't see an option that's set
// only in base config. Grips.Open calls it. A caller that invokes a Driver
// method such as Open or Ping directly must call it first.
// If src is nil, it returns nil.
func SourceWithBaseOptions(src *source.Source, base options.Options) *source.Source {
	if src == nil {
		return nil
	}

	src = src.Clone()
	src.Options = options.Merge(base, src.Options)
	return src
}

// ResolveSourceSecrets returns a clone of src with any ${scheme:path}
// placeholders in src.Location resolved via reg, and any $$ escapes
// reduced to a literal $. If src.Location contains no well-formed
// placeholders, the $$ escape is still honored (a clone is returned
// when the location changes; reg may be nil, since nothing resolves).
// This is what lets a literal location be stored escaped, e.g. by the
// v0.54.0 config upgrade, and reach the driver byte-identically. If
// placeholders are present but reg is nil, an error is returned: a
// placeholder on a source that has reached this point is always meant
// to be resolved, and a silent passthrough would surface later as a
// confusing "connection refused" or DSN-parse error from the driver.
//
// Detection uses secret.ExtractRefs rather than a `${`-substring scan
// so that literal "${" sequences (e.g. an escaped "$${env:X}" or a
// password that happens to contain "${") don't trigger resolution.
//
// When the location changes, the resolved value also receives the
// driver-specific canonicalization (location.MungeForDriver) that
// "sq add" applies to literal locations: a ${env:DB_PATH} placeholder
// resolving to a bare file path like /data/sakila.db becomes
// sqlite3:///data/sakila.db, which is the form the file-based drivers
// require. Munging is idempotent, so a secret value already in
// canonical form passes through unchanged. The munged form exists
// only on the returned clone; the stored template is never modified.
//
// ResolveSourceSecrets is idempotent: the returned clone is marked
// SecretsResolved, and an already-resolved source passes through
// unchanged, so accidental double-resolution cannot reinterpret
// resolved literal bytes as a template.
//
// Exposed (rather than unexported) so callers and tests can drive the
// resolution directly. Grips.doOpen calls it once at entry; drivers do
// not need to call it themselves.
func ResolveSourceSecrets(ctx context.Context, reg *secret.Registry,
	src *source.Source,
) (*source.Source, error) {
	if src == nil || src.SecretsResolved {
		// Already-resolved Locations hold literal bytes, not template
		// bytes; running them through resolution again would corrupt
		// any '$' they contain.
		return src, nil
	}
	refs, err := secret.ExtractRefs(src.Location)
	if err != nil {
		return nil, errz.Wrapf(err, "parse placeholders for %s", src.Handle)
	}

	var resolved string
	if len(refs) == 0 {
		if resolved = secret.Unescape(src.Location); resolved == src.Location {
			return src, nil
		}
	} else {
		if reg == nil {
			return nil, errz.Errorf("resolve placeholders for %s: no secret registry provided", src.Handle)
		}
		if resolved, err = reg.Expand(ctx, src.Location); err != nil {
			return nil, errz.Wrapf(err, "resolve secrets for %s", src.Handle)
		}
	}

	// At add time, a literal file-DB or Databricks location gets
	// driver-specific munging (e.g. /data/sakila.db ->
	// sqlite3:///data/sakila.db, or a Databricks JDBC URL -> its
	// databricks:// form), but a placeholder location is opaque then, so
	// it's stored unmunged. Apply the same munging to the resolved value
	// here, on the clone only: the stored template must remain untouched.
	// MungeForDriver is idempotent and a passthrough for the other driver
	// types, so an already-canonical location is unaffected. Munging is gated on
	// resolution actually changing the bytes: if expansion is a no-op
	// (a secret value byte-identical to its own placeholder), the
	// still-placeholder-shaped string must not be reinterpreted as a
	// file path; it passes through for the driver to reject.
	if resolved != src.Location {
		if resolved, err = location.MungeForDriver(src.Type, resolved); err != nil {
			// Don't echo the resolved location: it is secret material.
			if len(refs) > 0 {
				return nil, errz.Wrapf(err, "source %s: invalid location after resolving placeholders", src.Handle)
			}
			return nil, errz.Wrapf(err, "source %s: invalid location", src.Handle)
		}
	}

	clone := src.Clone()
	clone.Location = resolved
	clone.SecretsResolved = true
	return clone, nil
}

func (gs *Grips) doOpen(ctx context.Context, src *source.Source, mode AccessMode) (Grip, error) {
	grip, ok := gs.grips[newGripCacheKey(src, mode)]
	if ok {
		return grip, nil
	}

	// The opened grip retains its source. Snapshot its settings so later
	// changes to the caller's source do not affect the cached grip.
	src, err := ResolveSourceSecrets(ctx, gs.secretReg, src.Clone())
	if err != nil {
		return nil, err
	}

	drvr, err := gs.drvrs.DriverFor(src.Type)
	if err != nil {
		return nil, err
	}

	baseOptions := options.FromContext(ctx)
	o := options.Merge(baseOptions, src.Options)

	ctx = options.NewContext(ctx, o)
	grip, err = drvr.Open(ctx, src, mode)
	if err != nil {
		return nil, err
	}

	return grip, nil
}

// OpenEphemeral returns an ephemeral scratch Grip instance. It is not
// necessary for the caller to close the returned Grip as its Close method
// will be invoked by Grips.Close.
func (gs *Grips) OpenEphemeral(ctx context.Context) (Grip, error) {
	const msgCloseDB = "Close ephemeral db"
	gs.mu.Lock()
	defer gs.mu.Unlock()
	log := lg.FromContext(ctx)

	dir := filepath.Join(gs.files.TempDir(), fmt.Sprintf("ephemeraldb_%s_%d", stringz.Uniq8(), os.Getpid()))
	if err := ioz.RequireDir(dir); err != nil {
		return nil, err
	}

	clnup := cleanup.New()
	clnup.AddE(func() error {
		return errz.Wrap(os.RemoveAll(dir), "remove ephemeral db dir")
	})

	fp := filepath.Join(dir, "ephemeral.sqlite.db")
	src, cleanFn, err := gs.scratchSrc(ctx, fp)
	if err != nil {
		// if err is non-nil, cleanFn is guaranteed to be nil, but the
		// dir made above must still go.
		lg.WarnIfFuncError(log, msgCloseDB, clnup.Run)
		return nil, err
	}
	src.Handle = "@ephemeral_" + stringz.Uniq8()

	clnup.AddE(cleanFn)
	drvr, err := gs.drvrs.DriverFor(src.Type)
	if err != nil {
		lg.WarnIfFuncError(log, msgCloseDB, clnup.Run)
		return nil, err
	}

	var grip Grip
	if grip, err = drvr.Open(ctx, src, ModeReadWrite); err != nil {
		lg.WarnIfFuncError(log, msgCloseDB, clnup.Run)
		return nil, err
	}

	g := &cleanOnCloseGrip{
		Grip:  grip,
		clnup: clnup,
	}
	gs.clnup.AddC(g)
	log.Info("Opened ephemeral db", lga.Src, g.Source())
	gs.grips[newGripCacheKey(g.Source(), ModeReadWrite)] = g
	return g, nil
}

// openNewCacheGrip opens a new, empty cache DB in cacheDir, the cache dir
// for src that the caller has locked exclusive.
func (gs *Grips) openNewCacheGrip(ctx context.Context, src *source.Source, cacheDir string) (grip Grip,
	cleanFn func() error, err error,
) {
	const msgRemoveScratch = "Remove cache db"
	log := lg.FromContext(ctx)

	if err = gs.files.CacheClearDir(ctx, cacheDir, src.Handle, false); err != nil {
		return nil, nil, err
	}

	srcCacheDBFilepath := files.CacheDBPath(cacheDir)

	if err = ioz.RequireDir(cacheDir); err != nil {
		return nil, nil, err
	}

	scratchSrc, cleanFn, err := gs.scratchSrc(ctx, srcCacheDBFilepath)
	if err != nil {
		// if err is non-nil, cleanup is guaranteed to be nil
		return nil, nil, err
	}
	log.Debug("Opening scratch cache src", lga.Src, scratchSrc)

	backingDrvr, err := gs.drvrs.DriverFor(scratchSrc.Type)
	if err != nil {
		lg.WarnIfFuncError(log, msgRemoveScratch, cleanFn)
		return nil, nil, err
	}

	var backingGrip Grip
	if backingGrip, err = backingDrvr.Open(ctx, scratchSrc, ModeReadWrite); err != nil {
		lg.WarnIfFuncError(log, msgRemoveScratch, cleanFn)
		// The os.Remove call may be unnecessary, but doesn't hurt.
		lg.WarnIfError(log, msgRemoveScratch, os.Remove(srcCacheDBFilepath))
		return nil, nil, err
	}

	log.Info("Opened new cache db", lga.Src, backingGrip.Source())
	return backingGrip, cleanFn, nil
}

// OpenIngest implements driver.GripOpenIngester. It opens a Grip, ingesting
// the source's data into the Grip. If allowCache is true, the source's ingest
// cache DB is used if it's valid, and otherwise the source is ingested into
// it. If allowCache is false, or src is stdin, the source is ingested into a
// private cache DB (see files.Files.PrivateCacheDir), which is removed when
// the Grip is closed, and the ingest cache DB is left alone. A remote source
// with download caching disabled (files.OptDownloadCache) is ingested the
// same way: its download isn't kept on disk, so there's nothing to check the
// ingest cache against, or to compute the ingest cache's checksum from.
//
// The cache DB is opened read-only, or reopened read-only once it has been
// ingested, whatever the mode, so that a query can't change it (gh2037). If
// the user has set a scratch source, the data is ingested into that source's
// DB instead, which is reopened read-only only if mode is
// ModeReadOnlyExplicit, as it is for sq sql, which runs the user's own SQL.
// Other commands may need to open that DB for writing too, for example as the
// join DB, and DuckDB can't have one file open both ways in one process. A DB
// that its driver can't reopen read-only stays open for writing (see
// ReadOnlyReopener). As the DB can be reopened, ingestFn must not keep using
// the Grip it's given after it returns.
//
// The returned Grip holds the cache lock of its cache DB's dir until it's
// closed: shared for the ingest cache DB, so that other sq processes can read
// the cache DB too, but can't clear or rewrite it; and exclusive for a
// private cache DB, which no other process uses. Writing the ingest cache DB
// needs the lock exclusive, so it waits, up to files.OptCacheLockTimeout,
// for other processes to close the cache DB, and fails if this process has
// it open.
func (gs *Grips) OpenIngest(ctx context.Context, src *source.Source, mode AccessMode, allowCache bool,
	ingestFn func(ctx context.Context, dest Grip) error,
) (Grip, error) {
	log := lg.FromContext(ctx).With(lga.Handle, src.Handle)
	ctx = lg.NewContext(ctx, log)

	if !allowCache || src.Handle == source.StdinHandle || !downloadCacheEnabled(ctx, src) {
		// Note that we can never cache stdin, because it's a stream
		// that is effectively unique each time.
		return gs.openIngestGripNoCache(ctx, src, mode, ingestFn)
	}

	return gs.openIngestGripCache(ctx, src, mode, ingestFn)
}

// downloadCacheEnabled returns false if src is a remote source, and download
// caching is disabled for it. The option is read from ctx's options merged
// with src's own, as files.Files reads it, and as it has the downloader read
// it: if they disagreed, the ingest could go into the ingest cache while the
// download isn't kept on disk.
func downloadCacheEnabled(ctx context.Context, src *source.Source) bool {
	if location.TypeOf(src.Location) != location.TypeHTTP {
		return true
	}
	return files.OptDownloadCache.Get(options.Merge(options.FromContext(ctx), src.Options))
}

// openIngestGripNoCache ingests src into a private cache DB, which is removed
// when the returned Grip is closed. While a remote source is ingested, the
// lock of the source's cache dir is held shared, and the source's download
// lock is held, as the ingest reads the source's download.
func (gs *Grips) openIngestGripNoCache(ctx context.Context, src *source.Source, mode AccessMode,
	ingestFn func(ctx context.Context, destGrip Grip) error,
) (Grip, error) {
	log := lg.FromContext(ctx)

	if location.TypeOf(src.Location) == location.TypeHTTP {
		// The ingest reads src's download, which is in src's cache dir, and
		// not in the private dir. Hold the lock of src's cache dir shared
		// while the ingest reads it, so that clearing the cache doesn't
		// delete the download.
		srcCacheDir, err := gs.files.CacheDirFor(src)
		if err != nil {
			return nil, err
		}
		runlock, err := gs.files.CacheRLockAcquireDir(ctx, srcCacheDir, src.Handle)
		if err != nil {
			return nil, err
		}
		defer runlock()

		// The shared lock doesn't keep out another ingest of src with the
		// cache disabled, which could download src again, and replace the
		// download while this ingest reads it: on Windows it couldn't, and
		// would fail. So hold the download lock too, for the whole ingest.
		// (An ingest into the ingest cache holds the cache lock exclusive,
		// which keeps every other ingest of src out.)
		dlUnlock, err := gs.files.DownloadLockAcquire(ctx, src)
		if err != nil {
			return nil, err
		}
		defer dlUnlock()
	}

	// Hold the private dir's lock until the grip is closed, so that clearing
	// the cache doesn't delete the cache DB while it's open. Cleanup runs in
	// reverse order: the cache DB is removed, then the lock is released,
	// and then the emptied dir is removed.
	cacheDir := gs.files.PrivateCacheDir()
	unlock, err := gs.files.CacheLockAcquireDir(ctx, cacheDir, src.Handle)
	if err != nil {
		return nil, err
	}
	clnup := cleanup.New().
		Add(func() { _ = os.Remove(cacheDir) }).
		Add(unlock)

	impl, cleanFn, err := gs.openNewCacheGrip(ctx, src, cacheDir)
	if err != nil {
		lg.WarnIfFuncError(log, lga.Cleanup, clnup.Run)
		return nil, err
	}
	clnup.AddE(cleanFn)

	start := time.Now()
	err = ingestFn(ctx, impl)
	elapsed := time.Since(start)
	gs.files.EndIngest(ctx, src)

	// The ingest isn't cached, so the record of the downloads it read isn't
	// needed (see files.Files.ClearDownloadReads).
	gs.files.ClearDownloadReads(src)

	if err != nil {
		log.Error(
			"Ingest failed",
			lga.Src, src, lga.Dest, impl.Source(),
			lga.Elapsed, elapsed, lga.Err, err,
		)
		lg.WarnIfCloseError(log, lgm.CloseDB, impl)
		lg.WarnIfFuncError(log, "Remove cache DB after failed ingest", clnup.Run)
		return nil, err
	}

	if cleanFn != nil || mode == ModeReadOnlyExplicit {
		backingSrc := impl.Source()
		if impl, err = gs.reopenReadOnly(ctx, impl); err != nil {
			log.Error("Failed to reopen cache DB read-only", lga.Src, src, lga.Dest, backingSrc, lga.Err, err)
			lg.WarnIfFuncError(log, "Remove cache DB after failed reopen", clnup.Run)
			return nil, err
		}
	}

	// Because this is a no-cache situation, we need to clear the
	// cache db on close.
	g := &cleanOnCloseGrip{
		Grip:  impl,
		clnup: clnup,
	}

	log.Info("Ingest completed",
		lga.Src, src, lga.Dest, g.Source(),
		lga.Elapsed, elapsed)
	return g, nil
}

// openIngestGripCache opens src's ingest cache DB if it's valid, and
// otherwise ingests src into it.
func (gs *Grips) openIngestGripCache(ctx context.Context, src *source.Source, mode AccessMode,
	ingestFn func(ctx context.Context, destGrip Grip) error,
) (Grip, error) {
	log := lg.FromContext(ctx)

	cacheDir, err := gs.files.CacheDirFor(src)
	if err != nil {
		return nil, err
	}

	// Reading a valid cache DB needs the lock only shared, so that other sq
	// processes can read it too, but writing it needs the lock exclusive.
	// See files.Files.CacheLockAcquireIngest.
	//
	// Checking the cache of a remote source can mean downloading the
	// source, which takes the download lock, and holds it until the
	// download completes, which is during the ingest. If the cache were
	// checked under the shared lock, and the lock then released and taken
	// exclusive for the ingest, two processes could each wait for a lock
	// the other holds: one for the download lock, and the other for the
	// exclusive lock, held off by the first's shared lock. So a remote
	// source is checked against a fresh download only with the lock held
	// exclusive. With the lock held shared, while another process holds it,
	// the cache is checked against the download already on disk (see
	// files.Files.CachedBackingSourceOnDisk).
	remote := location.TypeOf(src.Location) == location.TypeHTTP
	var impl Grip
	unlock, excl, err := gs.files.CacheLockAcquireIngest(ctx, cacheDir, src.Handle, !remote,
		func() (ok bool, err error) {
			impl, ok, err = gs.openCachedGripFor(ctx, src, false)
			return ok, err
		},
	)
	if err != nil {
		return nil, err
	}
	if !excl {
		log.Info(
			"Ingest cache HIT: found cached ingest DB",
			lga.Src, src, "cached", impl.Source(),
		)
		return &cleanOnCloseGrip{Grip: impl, clnup: cleanup.New().AddE(unlock)}, nil
	}

	// The exclusive hold is released when this func returns, unless
	// readLockOnClose has taken it over: it releases the hold, which
	// downgrades the lock to the shared hold that the returned grip keeps.
	handedOff := false
	defer func() {
		if !handedOff {
			lg.WarnIfFuncError(log, "Release cache lock", unlock)
		}
	}()

	// Check the cache again: another process may have ingested src while
	// this one waited for the lock, and a remote source is checked against
	// a fresh download only now.
	impl, foundCached, err := gs.openCachedGripFor(ctx, src, true)
	if err != nil {
		return nil, err
	}
	if foundCached {
		log.Info(
			"Ingest cache HIT: found cached ingest DB",
			lga.Src, src, "cached", impl.Source(),
		)
		handedOff = true
		return gs.readLockOnClose(ctx, impl, cacheDir, src.Handle, unlock)
	}

	log.Info("Ingest cache MISS: no cache for source", lga.Src, src)

	var cleanFn func() error
	impl, cleanFn, err = gs.openNewCacheGrip(ctx, src, cacheDir)
	if err != nil {
		return nil, err
	}

	// The ingest cache's checksum is that of the download the ingest reads:
	// forget the downloads read before it.
	gs.files.ClearDownloadReads(src)

	start := time.Now()
	err = ingestFn(ctx, impl)
	elapsed := time.Since(start)
	gs.files.EndIngest(ctx, src)

	if err != nil {
		log.Error("Ingest failed", lga.Src, src, lga.Dest, impl.Source(), lga.Elapsed, elapsed, lga.Err, err)
		lg.WarnIfCloseError(log, lgm.CloseDB, impl)
		lg.WarnIfFuncError(log, "Remove cache DB after failed ingest", cleanFn)
		return nil, err
	}

	log.Info("Ingest completed", lga.Src, src, lga.Dest, impl.Source(), lga.Elapsed, elapsed)

	if err = gs.files.WriteIngestChecksum(ctx, src, impl.Source()); err != nil {
		log.Error("Failed to write checksum for cache DB",
			lga.Src, src, lga.Dest, impl.Source(), lga.Err, err)
		lg.WarnIfCloseError(log, lgm.CloseDB, impl)
		lg.WarnIfFuncError(log, "Remove cache DB after failed ingest checksum write", cleanFn)
		return nil, err
	}

	// If reopening the cache DB fails, it's still valid, so it's kept.
	if cleanFn != nil || mode == ModeReadOnlyExplicit {
		backingSrc := impl.Source()
		if impl, err = gs.reopenReadOnly(ctx, impl); err != nil {
			log.Error("Failed to reopen cache DB read-only", lga.Src, src, lga.Dest, backingSrc, lga.Err, err)
			return nil, err
		}
	}

	handedOff = true
	return gs.readLockOnClose(ctx, impl, cacheDir, src.Handle, unlock)
}

// reopenReadOnly closes grip, which holds the data ingested from a document
// source, and returns a new grip on the same database, opened with
// ModeReadOnlyExplicit, so that a query can't change the data (gh2037). If
// the driver can't do that (see ReadOnlyReopener), for example because the
// database is in memory, reopenReadOnly returns grip unchanged, and still
// open. If an error is returned, grip is closed.
func (gs *Grips) reopenReadOnly(ctx context.Context, grip Grip) (Grip, error) {
	src := grip.Source()
	drvr, err := gs.drvrs.DriverFor(src.Type)
	if err != nil {
		lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseDB, grip)
		return nil, err
	}
	if r, ok := drvr.(ReadOnlyReopener); !ok || !r.CanReopenReadOnly(src.Location) {
		return grip, nil
	}

	if err = grip.Close(); err != nil {
		return nil, err
	}
	return drvr.Open(ctx, src, ModeReadOnlyExplicit)
}

// readLockOnClose acquires the cache lock of cacheDir shared, and returns
// grip, a grip on the cache DB in cacheDir, wrapped to release the lock when
// it's closed. The caller holds the lock exclusive, so the shared lock is
// acquired at once. Then readLockOnClose releases the caller's exclusive hold
// by calling unlockExcl, which downgrades the lock to shared, with no other
// process able to take it in between. readLockOnClose always calls
// unlockExcl, once. If the shared lock can't be acquired, or the downgrade
// fails, which can lose the lock on Unix (see lockfile.Lockfile.Unlock),
// grip is closed, and an error is returned: the grip would be unprotected.
// On Windows, a failed downgrade leaves the lock exclusive, which would still
// protect the grip, but the open fails all the same: the failure is
// unexpected there, and failing is safe.
func (gs *Grips) readLockOnClose(ctx context.Context, grip Grip, cacheDir, handle string,
	unlockExcl func() error,
) (Grip, error) {
	log := lg.FromContext(ctx)
	runlock, err := gs.files.CacheRLockAcquireDir(ctx, cacheDir, handle)
	if err != nil {
		lg.WarnIfCloseError(log, lgm.CloseDB, grip)
		lg.WarnIfFuncError(log, "Release cache lock", unlockExcl)
		return nil, err
	}
	if err = unlockExcl(); err != nil {
		lg.WarnIfCloseError(log, lgm.CloseDB, grip)
		runlock()
		return nil, err
	}
	return &cleanOnCloseGrip{Grip: grip, clnup: cleanup.New().Add(runlock)}, nil
}

// openCachedGripFor returns the cached backing grip for src, opened read-only,
// so that a query can't change the cached data (gh2037). If not cached,
// exists returns false. If fetch is false, a remote source's cache is checked
// against its download already on disk, without contacting the server (see
// files.Files.CachedBackingSourceOnDisk).
func (gs *Grips) openCachedGripFor(ctx context.Context, src *source.Source, fetch bool) (backingGrip Grip,
	exists bool, err error,
) {
	var backingSrc *source.Source
	if fetch {
		backingSrc, exists, err = gs.files.CachedBackingSourceFor(ctx, src)
	} else {
		backingSrc, exists, err = gs.files.CachedBackingSourceOnDisk(ctx, src)
	}
	if err != nil {
		return nil, false, err
	}
	if !exists {
		return nil, false, nil
	}

	if backingGrip, err = gs.doOpen(ctx, backingSrc, ModeReadOnlyExplicit); err != nil {
		return nil, false, errz.Wrapf(err, "open cached DB for source %s", src.Handle)
	}

	return backingGrip, true, nil
}

// OpenJoin opens an appropriate Grip for use as a work DB for joining across sources.
//
// REVISIT: There is much work to be done on this method. Ultimately OpenJoin
// should be able to inspect the join srcs and use heuristics to determine
// the best location for the join to occur (to minimize copying of data for
// the join etc.).
func (gs *Grips) OpenJoin(ctx context.Context, srcs ...*source.Source) (Grip, error) {
	const msgCloseJoinDB = "Close join db"
	gs.mu.Lock()
	defer gs.mu.Unlock()

	log := lg.FromContext(ctx)

	var buf bytes.Buffer
	for _, src := range srcs {
		buf.WriteString(src.Handle)
	}

	sum := checksum.Sum(buf.Bytes())
	dir := filepath.Join(gs.files.TempDir(), fmt.Sprintf("joindb_%s_%s_%d", sum, stringz.Uniq8(), os.Getpid()))
	if err := ioz.RequireDir(dir); err != nil {
		return nil, err
	}

	clnup := cleanup.New()
	clnup.AddE(func() error {
		err := errz.Wrap(os.RemoveAll(dir), "remove join db dir")
		if err != nil {
			lg.FromContext(ctx).Warn("Failed to remove join db dir", lga.Path, dir, lga.Err, err)
			return err
		}

		lg.FromContext(ctx).Debug("Removed join db dir", lga.Path, dir)
		return nil
	})

	fp := filepath.Join(dir, "join.sqlite.db")
	joinSrc, cleanFn, err := gs.scratchSrc(ctx, fp)
	if err != nil {
		// if err is non-nil, cleanFn is guaranteed to be nil, but the
		// dir made above must still go.
		lg.WarnIfFuncError(log, msgCloseJoinDB, clnup.Run)
		return nil, err
	}
	joinSrc.Handle = "@join_" + stringz.Uniq8()

	clnup.AddE(cleanFn)
	drvr, err := gs.drvrs.DriverFor(joinSrc.Type)
	if err != nil {
		lg.WarnIfFuncError(log, msgCloseJoinDB, clnup.Run)
		return nil, err
	}

	log.Debug("Opening join db", lga.Path, fp)
	var grip Grip
	if grip, err = drvr.Open(ctx, joinSrc, ModeReadWrite); err != nil {
		lg.WarnIfFuncError(log, msgCloseJoinDB, clnup.Run)
		return nil, err
	}

	g := &cleanOnCloseGrip{
		Grip:  grip,
		clnup: clnup,
	}
	gs.clnup.AddC(g)
	gs.grips[newGripCacheKey(g.Source(), ModeReadWrite)] = g
	return g, nil
}

// Reset closes all open grips and clears the cache, including the errors of
// sources whose open timed out. Subsequent calls to Open acquire fresh grips.
// Callers must first stop all users of the grips.
func (gs *Grips) Reset() error {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	clear(gs.grips)
	clear(gs.openTimeouts)
	return gs.clnup.Run()
}

// Close closes gs, invoking any cleanup funcs.
func (gs *Grips) Close() error {
	gs.closeOnce.Do(func() {
		gs.closeErr = gs.clnup.Run()
	})
	return gs.closeErr
}

var _ Grip = (*cleanOnCloseGrip)(nil)

// cleanOnCloseGrip is Grip decorator, invoking clnup after the backing Grip is
// closed, thus permitting arbitrary cleanup on Grip.Close. Subsequent
// invocations of Close are no-ops and return the same error.
type cleanOnCloseGrip struct {
	Grip
	closeErr error
	clnup    *cleanup.Cleanup
	once     sync.Once
}

// Close implements Grip. It invokes the underlying Grip's Close
// method, and then the closeFn, returning a combined error.
func (g *cleanOnCloseGrip) Close() error {
	g.once.Do(func() {
		err1 := g.Grip.Close()
		err2 := g.clnup.Run()
		g.closeErr = errz.Append(err1, err2)
	})
	return g.closeErr
}
