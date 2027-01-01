package diff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/semaphore"

	"github.com/neilotoole/tailbuf"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/mdcache"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// differsForAllTableData returns a slice containing a *diffdoc.Differ for the
// row data of each table in src1 and src2.
func differsForAllTableData(ctx context.Context, cfg *Config, src1, src2 *source.Source,
) (differs []*diffdoc.Differ, err error) {
	log := lg.FromContext(ctx).With(lga.Left, src1.Handle, lga.Right, src2.Handle)
	log.Info("Diffing source tables data")

	tbls1, tbls2, err := cfg.Run.MDCache.TableNamesPair(ctx, src1, src2)
	if err != nil {
		return nil, err
	}

	tblNames, listings := sourceTableListings(tbls1, tbls2)
	if len(tblNames) == 0 {
		return nil, nil
	}

	leftDB, left, err := cfg.readPool(ctx, src1)
	if err != nil {
		return nil, err
	}
	rightDB, right := leftDB, left
	if src1.Handle != src2.Handle {
		rightDB, right, err = cfg.readPool(ctx, src2)
		if err != nil {
			return nil, err
		}
	}
	concurrency, err := dataConcurrency(cfg.Concurrency, src1.Handle, leftDB == rightDB, left, right)
	if err != nil {
		return nil, err
	}
	var streamLimit *semaphore.Weighted
	if concurrency > 0 && (cfg.Concurrency < 0 || concurrency < cfg.Concurrency) {
		streamLimit = semaphore.NewWeighted(int64(concurrency))
	}

	differs = make([]*diffdoc.Differ, len(tblNames))
	for i, tblName := range tblNames {
		td1 := source.Table{Handle: src1.Handle, Name: tblName}
		td2 := source.Table{Handle: src2.Handle, Name: tblName}
		differs[i] = differForTableData(cfg, true, td1, td2, listings[i], streamLimit)
	}

	return differs, nil
}

// sourceTableListings returns the sorted union of tbls1 and tbls2, the table
// names of two sources, and for each name in it, the [tableListing] of that
// exact name in each source.
func sourceTableListings(tbls1, tbls2 []string) (tblNames []string, listings []tableListing) {
	set1 := make(map[string]struct{}, len(tbls1))
	for _, name := range tbls1 {
		set1[name] = struct{}{}
	}
	set2 := make(map[string]struct{}, len(tbls2))
	for _, name := range tbls2 {
		set2[name] = struct{}{}
	}

	tblNames = make([]string, 0, len(set1)+len(set2))
	for name := range set1 {
		tblNames = append(tblNames, name)
	}
	for name := range set2 {
		if _, ok := set1[name]; !ok {
			tblNames = append(tblNames, name)
		}
	}
	slices.Sort(tblNames)

	listingOf := func(set map[string]struct{}, name string) *sideListing {
		if _, ok := set[name]; ok {
			return listedPresent
		}
		return listedAbsent
	}

	listings = make([]tableListing, len(tblNames))
	for i, name := range tblNames {
		listings[i] = tableListing{left: listingOf(set1, name), right: listingOf(set2, name)}
	}

	return tblNames, listings
}

// listing reports what a source's table names say about a table.
type listing uint8

const (
	// listingUnknown means that the source's table names couldn't be fetched.
	// It's the zero value, so that a listing that wasn't determined is never
	// taken as proof that a table is absent.
	listingUnknown listing = iota

	// listingAbsent means that the source's table names don't include the
	// table.
	listingAbsent

	// listingPresent means that the source's table names include the table.
	listingPresent
)

// tableListing reports, for each side of a table diff, what the side's source
// metadata says about the table. When a table's data query, or its table
// metadata, isn't found, the table is treated as empty only if it's confirmed
// absent: the not-found error names the table (see [notExistNamesTable]), in
// which case the listing isn't needed, or else the listing is
// [listingAbsent]. Then a table that only one source has diffs as all added or
// all removed. For a listed table, not found is reported as an error, rather
// than treating the table as empty. The same applies to a table whose source's
// table names couldn't be fetched: a missing table can't be told apart from a
// listed table that can't be read. See [diffTableData], [diffTableMeta] and
// [errTableNoMeta].
//
// In a source diff, a table is listed if its exact name is in the side's table
// names, so it's expected to be queryable. In a table diff, the name the user
// gave is matched the way a query against the source resolves it: ignoring
// ASCII case on SQLite, rqlite, DuckDB and Databricks, uppercased on Oracle,
// and exactly elsewhere (see [tableNameListed]).
type tableListing struct {
	left, right *sideListing
	probe       *probeVerification
}

// sideListing reports what one side's source metadata says about a table. In
// a table diff, the source's table names are fetched only when they're
// needed, that is, when the table isn't found or has no metadata, and at most
// once: see [tableListingPair]. In a source diff, they're already known: see
// [listedPresent] and [listedAbsent].
type sideListing struct {
	// fetch fetches the listing. It's nil if the listing is already known.
	fetch func(ctx context.Context, allowPeer func()) (listing, error)

	// err is the error from fetching the source's table names, if l is
	// [listingUnknown].
	err error

	// probeErr is an ambiguous not-found error saved before a one-connection
	// diff. That side skips its streaming query while verification runs.
	probeErr error

	mu      sync.Mutex
	fetched bool
	l       listing

	// confirmedMissing is set if the probe verified the table is absent.
	confirmedMissing bool
}

// The listings of a source diff, in which each side's table names are known.
// They're never fetched, so they can be shared.
var (
	listedPresent   = &sideListing{l: listingPresent}
	listedAbsent    = &sideListing{l: listingAbsent}
	confirmedAbsent = &sideListing{l: listingAbsent, confirmedMissing: true}
)

// get returns the side's listing, fetching it with ctx if it isn't known yet,
// and the error from fetching the source's table names, if the listing is
// [listingUnknown]. Concurrent calls wait for the one that's fetching.
//
// If ctx is done, as when another differ of the diff failed and canceled it,
// the listing returned is [listingUnknown], and the error is the cause of
// ctx: see [errInterrupted]. That result isn't kept, since it says nothing
// about the source.
func (s *sideListing) get(ctx context.Context) (listing, error) {
	return s.getWithPeer(ctx, nil)
}

func (s *sideListing) getWithPeer(ctx context.Context, allowPeer func()) (listing, error) {
	if s.fetch == nil {
		return s.l, s.err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetched {
		return s.l, s.err
	}
	l, err := s.fetch(ctx, allowPeer)
	if ctx.Err() != nil {
		return listingUnknown, errz.Err(context.Cause(ctx))
	}
	s.l, s.err, s.fetched = l, err, true
	return l, err
}

// absent reports whether the side's source metadata confirms that the table
// is absent.
func (s *sideListing) absent(ctx context.Context) bool {
	l, _ := s.get(ctx)
	return l == listingAbsent
}

// probeVerification is shared by the schema and data differs for a table pair.
type probeVerification struct {
	side        *sideListing
	ready, done chan struct{}
	table       source.Table
	once        sync.Once
}

// start gives the catalog lookup first use of the shared pool, including any
// retries after a disconnect. An independent lookup can let peer work start
// sooner.
func (p *probeVerification) start(ctx context.Context, wg *sync.WaitGroup,
	cancel context.CancelCauseFunc,
) <-chan struct{} {
	if p == nil {
		return nil
	}
	p.once.Do(func() {
		wg.Go(func() {
			defer close(p.done)
			allowPeer := sync.OnceFunc(func() { close(p.ready) })
			defer allowPeer()
			l, _ := p.side.getWithPeer(ctx, allowPeer)
			if l != listingAbsent && ctx.Err() == nil {
				cancel(wrapNotExist(ctx, p.side.probeErr, p.table, p.side))
			}
		})
	})
	select {
	case <-p.ready:
	case <-ctx.Done():
	}
	return p.done
}

// errInterrupted returns the cause of ctx if ctx is done, else nil. A differ
// whose fetch of a source's table names was interrupted reports that cause,
// the error that canceled the diff, rather than reporting the interrupted
// fetch as an error of its own table.
func errInterrupted(ctx context.Context) error {
	if ctx.Err() == nil {
		return nil
	}
	return errz.Err(context.Cause(ctx))
}

func differForTableData(cfg *Config, title bool, td1, td2 source.Table, listed tableListing,
	streamLimit *semaphore.Weighted,
) *diffdoc.Differ {
	var cmdTitle diffdoc.Title
	if title {
		if cfg.StopAfter > 0 {
			cmdTitle = diffdoc.Titlef(cfg.Colors, "sq diff --data -U%d -n%d %s %s", cfg.Lines, cfg.StopAfter, td1, td2)
		} else {
			cmdTitle = diffdoc.Titlef(cfg.Colors, "sq diff --data -U%d %s %s", cfg.Lines, td1, td2)
		}
	}

	doc := diffdoc.NewHunkDoc(
		cmdTitle,
		diffdoc.Headerf(cfg.Colors, td1.String(), td2.String()),
		getBufFactory(cfg),
	)

	differ := diffdoc.NewDiffer(doc, func(ctx context.Context, cancelFn func(error)) {
		reads, limit := listed, streamLimit
		if limit != nil && cfg.probeUnlistedSide(ctx, td1, td2, &reads) {
			limit = nil
		}
		cfg.diffTableData(ctx, cancelFn, td1, td2, reads, doc, limit)
		if doc.Err() != nil {
			cancelFn(doc.Err())
		}
	})

	return differ
}

// diffTableData compares the row data in td1 and td2, writing the diff to doc.
// The doc is sealed via [diffdoc.HunkDoc.Seal] before the function returns. If
// an error occurs, the error is sealed into the doc, and can be checked via
// [diffdoc.HunkDoc.Err]. Any error should also be propagated via cancelFn, to
// cancel any peer goroutines. Note that the returned doc's [diffdoc.Doc.Read]
// method blocks until the doc is completed (or errors out).
//
// If a table's data query fails as not found, the table is treated as empty on
// that side, so that a table that only one source has diffs as all-added or
// all-removed. That applies only to a side whose metadata confirms that the
// table is absent (per listed): otherwise, not found is reported as an error.
// Else a listed table whose query fails as not found on both sides would
// compare as two empty sides, and diff would report no differences for data it
// never compared.
func (cfg *Config) diffTableData(ctx context.Context, cancelFn context.CancelCauseFunc,
	td1, td2 source.Table, listed tableListing, doc *diffdoc.HunkDoc,
	streamLimit *semaphore.Weighted,
) {
	log := lg.FromContext(ctx).With(lga.Left, td1.String(), lga.Right, td2.String())
	log.Info("Diffing table data")

	// Keep each worker within the lifetime of the differ.
	var wg sync.WaitGroup
	defer wg.Wait()
	probeDone := listed.probe.start(ctx, &wg, cancelFn)

	// Determine whether the two tables share a primary key that is eligible for
	// key-aware row merging. If so, pkColNames is non-nil, the DB queries are
	// PK-ordered, and collation aligns rows by key. Otherwise pkColNames is nil
	// and we fall back to the legacy positional alignment.
	var pkColNames []string
	var md1, md2 *metadata.Table
	r1, r2, mdErr := cfg.Run.MDCache.TableMetaPair(ctx, td1, td2, cfg.rowCounts())
	if mdErr == nil {
		md1, md2 = r1.Meta, r2.Meta
		if names, ok := pkMergeKey(md1, md2); ok {
			pkColNames = names
		}
	} else {
		// Metadata fetch failed; fall back to positional alignment rather than
		// failing the whole diff. A side whose stable read needs the metadata
		// is handled below.
		log.Warn("Diff: could not fetch table metadata; using positional alignment",
			lga.Err, mdErr)
	}

	// Positional alignment pairs the rows in the order each query returns
	// them, so each side reads its table in an order that repeats from one
	// read to the next, as its database's dialect.StableRead describes: some
	// databases otherwise return the rows in a different order each time. The
	// key-aware path is already ordered by the key. See sq#1598.
	//
	// If the database rejects the ORDER BY of a stable read, such as when the
	// sort exceeds a server limit, the diff fails. Reading the table unordered
	// instead could pair unrelated rows, and report differences between
	// identical tables. For the same reason, a side whose read would be sorted,
	// but that has no metadata or no result columns to give the order, fails
	// if its table has any rows (see unsortedReadErr and sortedColumns).
	query1, query2 := dataQuery(td1, pkColNames), dataQuery(td2, pkColNames)
	var sorted1, sorted2, sameOrder bool
	var txStmts1, txStmts2 []string
	var unsortedErr1, unsortedErr2 error

	if pkColNames == nil {
		sr1, sr2 := stableRead(ctx, cfg.Run, td1), stableRead(ctx, cfg.Run, td2)
		var mdErr1, mdErr2 error
		if mdErr != nil {
			// The pair's error doesn't say which side's fetch failed, so get
			// each sorted side's metadata on its own. The cache returns a
			// fetch that succeeded, and the first fetch that failed, with its
			// error; it repeats only the other side's fetch, if that failed
			// too, such as when the first failure canceled it. A side that
			// isn't sorted doesn't need its metadata.
			tableMeta := func(td source.Table) (*metadata.Table, error) {
				r, err := cfg.Run.MDCache.TableMeta(ctx, td, cfg.rowCounts())
				return r.Meta, err
			}
			if sr1.OrderByColumns {
				md1, mdErr1 = tableMeta(td1)
			}
			if sr2.OrderByColumns {
				md2, mdErr2 = tableMeta(td2)
			}
		}
		unsortedErr1 = unsortedReadErr(td1, sr1, md1, mdErr1)
		unsortedErr2 = unsortedReadErr(td2, sr2, md2, mdErr2)

		// A sorted read is ordered by the columns that it returns, which only
		// the database can tell: see resultColumns.
		var names1, names2 []string
		if sr1.OrderByColumns && md1 != nil {
			names1, unsortedErr1 = sortedColumns(ctx, cfg.newDataQueryContext(nil), td1)
		}
		if sr2.OrderByColumns && md2 != nil {
			names2, unsortedErr2 = sortedColumns(ctx, cfg.newDataQueryContext(nil), td2)
		}

		var terms1, terms2 []orderTerm
		terms1, terms2, sameOrder = stableOrders(md1, md2, names1, names2, sr1, sr2)
		if len(terms1) > 0 {
			query1, sorted1 = orderedDataQuery(td1, terms1), true
		}
		if len(terms2) > 0 {
			query2, sorted2 = orderedDataQuery(td2, terms2), true
		}
		txStmts1, txStmts2 = sr1.TxStmts, sr2.TxStmts
	}

	// Reserve capacity for both reads before starting either. Metadata
	// preparation runs before acquiring capacity, so a different table's
	// data query can start and cancel a slow lookup.
	if streamLimit != nil {
		if err := streamLimit.Acquire(ctx, 1); err != nil {
			doc.Seal(errz.Err(err))
			return
		}
	}
	bar := progress.FromContext(ctx).NewUnitCounter(
		fmt.Sprintf("Diff data %s, %s", td1.String(), td2.String()),
		"rec",
		progress.OptMemUsage,
	)

	recBufSize := tuning.OptRecBufSize.Get(options.FromContext(ctx))
	recPairsCh := make(chan record.Pair, recBufSize)

	// We create two dbResults instances (that implement libsq.RecordWriter), each
	// of which will capture the records returned from a query. On a separate
	// goroutine, those records will be collated into record.Pair instances, and
	// sent to recPairsCh. Then, those record pairs are used to generate the diff,
	// which is written to doc.
	//
	// The libsq.RecordWriter.Open method must return an error channel, on which
	// the writer reports its write errors. dbResults never fails to write, so
	// nothing is sent on errCh, which rs1 and rs2 share.
	errCh := make(chan error)
	rs1 := newDBResults(recBufSize, errCh)
	rs2 := newDBResults(recBufSize, errCh)
	pairResults(rs1, rs2)

	// Now we'll start two goroutines to execute the DB queries. The resulting
	// records from the DB queries will be sent to each dbResults.recCh.

	// We give the DB query goroutines their own context, dbCtx. This is so that
	// we can explicitly stop the queries using dbCancel(errz.ErrStop) if we reach
	// the diff stop-after limit.
	dbCtx, dbCancel := context.WithCancelCause(ctx)

	// query executes the data query for td, sending the records to rs, and then
	// hands the query's error, if any, to rs. With a --stop limit (above 0), the
	// collation decides whether the error is reported. It reports the error when
	// it reads past the last record the query sent, or sooner, if it's certain to
	// read that far (see dbResults.next). It can stop before then, which makes
	// the error moot. If the query canceled the diff itself, whether the error is
	// reported would depend on which goroutine got there first. See #1602.
	//
	// With --stop 0, the collation reads all the data, so the error is certain to
	// be reported, and the query cancels the diff at once. Otherwise, while the
	// collation is blocked handing a pair to the exec goroutine, as when the hunk
	// writer is slow, the error would wait for it.
	query := func(td source.Table, q string, sorted bool, txStmts []string, unsortedErr error,
		rs *dbResults, side *sideListing,
	) {
		if side.confirmedMissing || side.probeErr != nil {
			rs.signalNotExist()
			rs.finish(nil)
			return
		}

		err := cfg.execDataQuery(dbCtx, q, sorted, td, txStmts, unsortedErr, rs)
		notExist, err := cfg.classifyDataQueryErr(ctx, dbCtx, cancelFn, td, side, err)
		if notExist {
			// For diffing, it's ok if an absent table is not found: it's treated
			// as empty. The query engine never invoked rs.Open, so signal
			// end-of-data here, or the collation reports that the query
			// returned no results.
			log.Debug("Diff: table not found", lga.Table, td.String())
			rs.signalNotExist()
		}
		// Hand the error to rs before logging, so that a slow log write
		// doesn't hold it up.
		rs.finish(err)
		cfg.logDataQueryErr(log, td, err)
	}

	left := func() { query(td1, query1, sorted1, txStmts1, unsortedErr1, rs1, listed.left) }
	right := func() { query(td2, query2, sorted2, txStmts2, unsortedErr2, rs2, listed.right) }
	if cfg.serializeSameSourceKeylessPostgres(td1, td2, txStmts1, txStmts2) {
		// A keyless Postgres read holds its transaction until rollback. Two
		// concurrent FOR UPDATE reads of the same rows then wait on each
		// other (sq#1772). Read the left side to the end first, so its locks
		// are released, then stream the right side and replay the buffer.
		startSequentialTableReads(&wg, streamLimit, func() {
			cfg.readKeylessPostgresThenReplay(ctx, dbCtx, cancelFn, log, seqKeylessRead{
				td: td1, query: query1, sorted: sorted1, txStmts: txStmts1,
				unsortedErr: unsortedErr1, rs: rs1, side: listed.left,
				errCh: errCh, recBufSize: recBufSize, right: right,
			})
		})
	} else {
		startTableReads(&wg, streamLimit, left, right)
	}

	// At this point, both of our DB query goroutines have kicked off. This next
	// goroutine collates the records from rs1 and rs2 into record.Pair instances,
	// and sends those pairs to recPairsCh. The pairs will be consumed by the diff
	// exec goroutine further below.
	//
	// If the tables share an eligible PK (pkColNames != nil), we align rows by
	// key via collateByKey; otherwise we fall back to the legacy positional zip
	// via collatePositional.
	wg.Go(func() {
		c := collation{
			rs1:        rs1,
			rs2:        rs2,
			pkColNames: pkColNames,
			recPairsCh: recPairsCh,
			cfg:        cfg,
			incr:       func(n int64) { bar.Incr(int(n)) },
			dbCancel:   dbCancel,
			cancelFn:   cancelFn,
		}
		if pkColNames != nil {
			// collateByKey owns cancellation: it sets the cause via cancelFn before
			// it closes recPairsCh, so the exec goroutine can never observe a clean
			// close (and Seal a nil error) while an error is still in flight. So
			// we intentionally discard its error return here.
			_ = collateByKey(ctx, c)
			return
		}
		collatePositional(ctx, c)
	})

	// This final goroutine is the main action.
	wg.Go(func() {
		defer bar.Stop() // Now is as good a time as any to cancel the progress bar.

		recDiffer := &recordDiffer{
			cfg:        cfg,
			td1:        td1,
			td2:        td2,
			pkColNames: pkColNames,
			sorted:     sameOrder,
			cancelFn:   cancelFn,
			probeDone:  probeDone,
			recMetaFn: func() (meta1, meta2 record.Meta) {
				return rs1.recMeta, rs2.recMeta
			},
			// Read only after recPairsCh is drained: signalNotExist sets
			// notExist before closing recCh, which happens-before the collation
			// closes recPairsCh.
			notExistFn: func() (notExist1, notExist2 bool) {
				return rs1.notExist, rs2.notExist
			},
		}

		// execAndSeal drives exec, appends a stop-trailer if the collation was
		// cut short, and seals doc. dbCtx carries the stop signal
		// (dbCancel(errz.ErrStop)) set by collateByKey/collatePositional.
		recDiffer.execAndSeal(ctx, dbCtx, recPairsCh, doc)
	})

	// diffTableData returns once the goroutines are done (see the deferred
	// wg.Wait above). The caller doesn't need to wait for that before reading
	// doc: doc.Read blocks until the diff is written to doc and doc is sealed.
}

// startTableReads releases a reserved streaming slot when both queries finish.
// Collation and rendering can continue with the rows they already have.
func startTableReads(wg *sync.WaitGroup, streamLimit *semaphore.Weighted, left, right func()) {
	if streamLimit == nil {
		wg.Go(left)
		wg.Go(right)
		return
	}
	wg.Go(func() {
		var readers sync.WaitGroup
		readers.Go(left)
		readers.Go(right)
		readers.Wait()
		streamLimit.Release(1)
	})
}

// startSequentialTableReads runs run, which reads the two sides one after the
// other, and releases a reserved streaming slot when it returns.
func startSequentialTableReads(wg *sync.WaitGroup, streamLimit *semaphore.Weighted, fn func()) {
	if streamLimit == nil {
		wg.Go(fn)
		return
	}
	wg.Go(func() {
		fn()
		streamLimit.Release(1)
	})
}

// serializeSameSourceKeylessPostgres reports whether the two table reads must
// run one after the other: both tables are on the same Postgres source, and
// each keyless read holds a transaction until rollback (non-empty TxStmts).
// Diffs with a usable primary key, and diffs of two handles, stay concurrent.
func (cfg *Config) serializeSameSourceKeylessPostgres(td1, td2 source.Table, txStmts1, txStmts2 []string) bool {
	if td1.Handle != td2.Handle || len(txStmts1) == 0 || len(txStmts2) == 0 {
		return false
	}
	return cfg.sourceDriverType(td1.Handle) == drivertype.Pg &&
		cfg.sourceDriverType(td2.Handle) == drivertype.Pg
}

// sourceDriverType returns the driver type of handle, or drivertype.None if
// the source can't be looked up.
func (cfg *Config) sourceDriverType(handle string) drivertype.Type {
	if cfg == nil || cfg.Run == nil || cfg.Run.Config == nil || cfg.Run.Config.Collection == nil {
		return drivertype.None
	}
	src, err := cfg.Run.Config.Collection.Get(handle)
	if err != nil || src == nil {
		return drivertype.None
	}
	return src.Type()
}

// classifyDataQueryErr maps err, the error of a table-data query for td, the
// way the concurrent query path does. A missing absent table is treated as
// empty (notExist). A stop is not reported as a query error. If the error
// must cancel the diff at once, classifyDataQueryErr does so via cancelFn.
func (cfg *Config) classifyDataQueryErr(ctx, dbCtx context.Context, cancelFn context.CancelCauseFunc,
	td source.Table, side *sideListing, err error,
) (notExist bool, classified error) {
	switch {
	case err == nil:
	case notFoundAbsent(ctx, err, td, side):
		// For diffing, it's ok if an absent table is not found: it's treated
		// as empty.
		return true, nil
	case errors.Is(err, errz.ErrStop) || errz.IsContextStop(dbCtx):
		// We explicitly stopped the query, probably due to reaching the diff
		// stop-after limit. The collation doesn't read rs after a stop, so
		// the error couldn't be reported anyway: this case only keeps it
		// out of the logs.
		err = nil
	default:
		// The query failed, possibly before it executed.
		err = wrapNotExist(ctx, err, td, side)
	}

	if err != nil && cfg.StopAfter <= 0 {
		cancelFn(err)
	}
	return false, err
}

// logDataQueryErr logs err, a classified data-query error, as the concurrent
// query path does.
func (cfg *Config) logDataQueryErr(log *slog.Logger, td source.Table, err error) {
	cancelNow := err != nil && cfg.StopAfter <= 0
	switch {
	case err == nil || errz.IsErrContext(err):
		// No need to generate logs for context errors; the cause will be
		// logged elsewhere.
	case cancelNow:
		log.Error("Error executing query", lga.Table, td.String(), lga.Err, err)
	default:
		// The collation logs the error if it reports it.
		log.Debug("Diff: query failed", lga.Table, td.String(), lga.Err, err)
	}
}

// seqKeylessRead is the left-side read of a same-source keyless Postgres
// diff, plus the right-side query to start after that read ends.
type seqKeylessRead struct {
	unsortedErr error
	side        *sideListing
	rs          *dbResults
	right       func()
	errCh       chan error
	td          source.Table
	query       string
	txStmts     []string
	recBufSize  int
	sorted      bool
}

// readKeylessPostgresThenReplay reads the left side into memory until its
// query and transaction end, then starts the right side and replays the left
// records into the left dbResults. finish of the left side happens only after
// the replay, so peerErr still counts unread records with len(recCh).
func (cfg *Config) readKeylessPostgresThenReplay(ctx, dbCtx context.Context,
	cancelFn context.CancelCauseFunc, log *slog.Logger, rd seqKeylessRead,
) {
	buf := newRecBuffer(rd.errCh, rd.recBufSize)
	var err1 error
	var notExist1 bool
	switch {
	case rd.side.confirmedMissing || rd.side.probeErr != nil:
		notExist1 = true
	default:
		err1 = cfg.execDataQuery(dbCtx, rd.query, rd.sorted, rd.td, rd.txStmts, rd.unsortedErr, buf)
		buf.wait()
		notExist1, err1 = cfg.classifyDataQueryErr(ctx, dbCtx, cancelFn, rd.td, rd.side, err1)
		if notExist1 {
			log.Debug("Diff: table not found", lga.Table, rd.td.String())
		} else {
			cfg.logDataQueryErr(log, rd.td, err1)
		}
	}

	var readers sync.WaitGroup
	readers.Go(rd.right)
	readers.Go(func() {
		replayBufferedResults(ctx, dbCtx, rd.rs, buf, err1, notExist1)
	})
	readers.Wait()
}

// recBuffer is a libsq.RecordWriter that keeps every record in memory. A
// same-source keyless Postgres diff uses it for the first side, so that
// query can finish, and release its row locks, before the second side starts.
type recBuffer struct {
	errCh   chan error
	recCh   chan record.Record
	done    chan struct{}
	recMeta record.Meta
	recs    []record.Record
	opened  bool
}

var _ libsq.RecordWriter = (*recBuffer)(nil)

func newRecBuffer(errCh chan error, bufSize int) *recBuffer {
	if bufSize < 1 {
		bufSize = 1
	}
	return &recBuffer{
		errCh: errCh,
		recCh: make(chan record.Record, bufSize),
		done:  make(chan struct{}),
	}
}

// Open implements libsq.RecordWriter.
func (b *recBuffer) Open(_ context.Context, _ context.CancelFunc, recMeta record.Meta,
) (recCh chan<- record.Record, errCh <-chan error, err error) {
	b.recMeta = recMeta
	b.opened = true
	go func() {
		defer close(b.done)
		for rec := range b.recCh {
			b.recs = append(b.recs, rec)
		}
	}()
	return b.recCh, b.errCh, nil
}

// Wait implements libsq.RecordWriter. It isn't invoked.
func (b *recBuffer) Wait() (written int64, err error) {
	return 0, nil
}

// wait blocks until the drain of Open has received every record. The query
// engine closes the record channel before ExecSLQ returns.
func (b *recBuffer) wait() {
	if !b.opened {
		return
	}
	<-b.done
}

// replayBufferedResults sends buf's records to rs, then finishes rs. Each
// send observes ctx and dbCtx, so a --stop that fills rs.recCh cannot leave
// the replay blocked. finish runs only after the replay ends or is canceled.
func replayBufferedResults(ctx, dbCtx context.Context, rs *dbResults, buf *recBuffer, err error, notExist bool) {
	defer rs.finish(err)
	if notExist {
		rs.signalNotExist()
		return
	}
	if !buf.opened {
		return
	}

	recCh, _, openErr := rs.Open(ctx, nil, buf.recMeta)
	if openErr != nil {
		return
	}
	defer close(recCh)

	for _, rec := range buf.recs {
		select {
		case <-ctx.Done():
			return
		case <-dbCtx.Done():
			return
		case recCh <- rec:
		}
	}
}

// newDataQueryContext creates a read-only context for one query. The pipeline
// mutates the context while preparing the query, so concurrent queries need
// separate contexts. Read-only mode avoids write locks on sources like DuckDB.
func (cfg *Config) newDataQueryContext(txStmts []string) *libsq.QueryContext {
	qc := run.NewQueryContext(cfg.Run, nil)
	qc.AccessMode = driver.ModeReadOnly
	qc.TxStmts = txStmts
	return qc
}

// wrapNotExist adds context to err, the error from the data query for td, if
// err is a not-found error. The query goroutines in [diffTableData] treat an
// absent table that isn't found as empty (see [notFoundAbsent]), so a
// not-found error that reaches this function doesn't name td, and is for a
// table that td's source metadata listed, or for a table whose source's table
// names couldn't be fetched (per side). In the
// latter case, the error returned is the error from fetching the table names,
// with context, or if ctx is done, its cause (see [errInterrupted]).
// Otherwise err is returned unchanged.
func wrapNotExist(ctx context.Context, err error, td source.Table, side *sideListing) error {
	if !errz.Has[*driver.NotExistError](err) {
		return err
	}
	if l, listErr := side.get(ctx); l == listingUnknown {
		if intErr := errInterrupted(ctx); intErr != nil {
			return intErr
		}
		return errListingFailed(td, listErr)
	}
	return errz.Wrapf(err, "table %s matches a table in source metadata, but its query failed", td)
}

// notFoundAbsent reports whether err, the error from the data query for td,
// is a not-found error for a table that is absent: the error names td (see
// [notExistNamesTable]), or else td's source's table names don't include td.
// The table names are fetched only if the error doesn't name td.
func notFoundAbsent(ctx context.Context, err error, td source.Table, side *sideListing) bool {
	nfe, ok := errz.As[*driver.NotExistError](err)
	if !ok {
		return false
	}
	return notExistNamesTable(nfe, td) || side.absent(ctx)
}

// metaAbsent reports whether the table td, whose table metadata result is r,
// is absent: it has no metadata, and either its not-found error names it (see
// [notExistNamesTable]) or td's source's table names don't include it.
func metaAbsent(ctx context.Context, r mdcache.TableMetaResult, td source.Table, side *sideListing) bool {
	return r.Meta == nil && (notExistNamesTable(r.NotExist, td) || side.absent(ctx))
}

// notExistNamesTable reports whether nfe, a not-found error, says that the
// table td itself doesn't exist: its name is td's name, exactly. Then td is
// absent, and diff doesn't need td's source's table names to tell a missing
// table from a listed table that can't be read. A not-found error isn't
// necessarily for the queried table: querying a SQLite view whose underlying
// table was dropped fails as not found too, and that error doesn't name the
// view. A name that differs only in case doesn't match: the source's table
// names decide that case. See [driver.NotExistError].
func notExistNamesTable(nfe *driver.NotExistError, td source.Table) bool {
	return nfe != nil && nfe.Name != "" && nfe.Name == td.Name
}

// errTableNoMeta returns the error for a table td whose table metadata wasn't
// found, given the not-found error from reading it (nfe, which may be nil),
// and what td's source metadata says about the table (side). If nfe names td,
// the table is absent, and nil is returned without consulting side. Otherwise,
// for a listed table, or a table whose source's table names couldn't be
// fetched, the table can't be treated as absent: an error is returned. For a
// table that is absent, nil is returned.
//
// The not-found error isn't necessarily for the table itself: reading the
// metadata of an rqlite view whose underlying table was dropped fails as not
// found too, and that error doesn't name the view.
func errTableNoMeta(ctx context.Context, td source.Table, nfe *driver.NotExistError, side *sideListing) error {
	if notExistNamesTable(nfe, td) {
		return nil
	}
	l, listErr := side.get(ctx)
	switch l {
	case listingAbsent:
		return nil
	case listingUnknown:
		if intErr := errInterrupted(ctx); intErr != nil {
			return intErr
		}
		return errListingFailed(td, listErr)
	case listingPresent:
	}
	return errz.Errorf("table %s matches a table in source metadata, but its table metadata wasn't found", td)
}

// errListingFailed returns the error for a table td that wasn't found, when
// fetching the table names of td's source failed with listErr. Without the
// table names, a table that doesn't exist can't be told apart from a listed
// table that can't be read, so the error from fetching them is reported.
func errListingFailed(td source.Table, listErr error) error {
	if listErr == nil {
		listErr = errz.New("unknown error")
	}
	return errz.Wrapf(listErr, "table %s not found, and listing the tables of %s failed", td, td.Handle)
}

// errTableNotFoundEither returns the error for a table diff of td1 and td2
// when the table exists in neither source.
func errTableNotFoundEither(td1, td2 source.Table) error {
	return errz.Errorf("table not found in either source: %s, %s", td1, td2)
}

// collatePositional zips c.rs1 and c.rs2 by ordinal index into record.Pair
// values, sending them to c.recPairsCh. This is the legacy alignment used when
// no usable PK is available; c.pkColNames is unused. The --stop bookkeeping is
// shared with collateByKey via stopTracker. If a query failed, it sets the
// cause via c.cancelFn. It closes c.recPairsCh on every return path except
// when ctx is canceled, in which case the exec goroutine observes the
// cancellation itself.
func collatePositional(ctx context.Context, c collation) {
	rs1, rs2, recPairsCh := c.rs1, c.rs2, c.recPairsCh
	var rec1, rec2 record.Record
	var err error
	st := newStopTracker(c.cfg)

	// While the collation reads rs1 for a pair, rs2's read for the pair is
	// still to come, so a failed rs2 query's error is certain to be read if,
	// given the records of rs2 still unread, the collation reads the error by
	// the earliest pair at which it could stop: it reads both sides of a pair
	// before it decides whether to stop there. While it reads rs2, rs1's next
	// read is for the next pair. See dbResults.next.
	needs1 := func(unread int) bool { return unread < st.minPairsToStop() }
	needs2 := func(unread int) bool { return unread+1 < st.minPairsToStop() }

	for i := 0; ctx.Err() == nil; i++ {
		if rec1, err = rs1.next(ctx, needs1); err == nil {
			rec2, err = rs2.next(ctx, needs2)
		}
		if err != nil {
			if ctx.Err() == nil {
				// A query failed. Set the cause before the close of
				// recPairsCh becomes visible to the exec goroutine, and log
				// after both, so that a slow log write doesn't hold them up.
				c.cancelFn(err)
				close(recPairsCh)
				lg.FromContext(ctx).Error("Diff: error reading query results", lga.Err, err)
			}
			return
		}

		if rec1 == nil && rec2 == nil {
			// End of data
			close(recPairsCh)
			return
		}

		rp := record.NewPair(i, rec1, rec2)
		c.incr(1)
		switch st.next(rp) {
		case stopEmit:
			// If exec has stopped, nothing receives from recPairsCh: ctx is
			// canceled, so stop rather than block forever.
			select {
			case <-ctx.Done():
				return
			case recPairsCh <- rp:
			}
		case stopSkip:
		case stopTruncated:
			c.dbCancel(errz.ErrStop) // Explicit stop: a difference was truncated.
			close(recPairsCh)
			return
		case stopUnchecked:
			c.dbCancel(errStopUnchecked) // Explicit stop: the look-ahead cap was reached.
			close(recPairsCh)
			return
		}
	}
}

// stopLookaheadRows is the most rows the --stop look-ahead reads, after the
// last shown difference's trailing context, while looking for a further
// difference. It keeps --stop cheap on a large table: without the cap, a table
// with exactly N differences would be read to the end. The diff output can't
// be printed until the look-ahead ends, so the cap also bounds the delay
// before any output appears.
const stopLookaheadRows = 1000

// errStopUnchecked is the dbCancel cause when the --stop look-ahead reached
// stopLookaheadRows without finding a further difference. It wraps
// errz.ErrStop, so everything that treats errz.ErrStop as an explicit stop
// treats it the same way, while execAndSeal can tell the two apart to choose
// the trailer.
var errStopUnchecked = fmt.Errorf("%w: look-ahead limit reached", errz.ErrStop)

// stopAction is what a collation does with a pair, as decided by stopTracker.
type stopAction int

const (
	// stopEmit sends the pair to recPairsCh.
	stopEmit stopAction = iota

	// stopSkip reads the pair without sending it: the look-ahead.
	stopSkip

	// stopTruncated stops at a difference beyond the limit. The caller stops
	// the queries via dbCancel(errz.ErrStop), and the trailer says more
	// differences exist.
	stopTruncated

	// stopUnchecked stops because the look-ahead reached stopLookaheadRows. The
	// caller stops the queries via dbCancel(errStopUnchecked), and the trailer
	// says the remaining rows weren't compared.
	stopUnchecked
)

// stopTracker implements the --stop bookkeeping shared by collatePositional
// and collateByKey. Pairs are passed to next in order. Until cfg.StopAfter
// differing pairs have been seen, every pair is emitted. After that, up to
// cfg.Lines equal pairs are emitted as the last difference's trailing context.
// The first differing pair after the limit is a truncated difference, at which
// the caller stops the queries. Once the trailing context is complete, up to
// stopLookaheadRows further equal pairs are read but not emitted (the
// look-ahead), so that the "more exist" trailer is printed only if a further
// difference really exists. If the look-ahead reaches its cap first, the
// caller stops the queries with a trailer saying the rest wasn't compared. If
// the rest of the data is equal and within the cap, nothing was truncated and
// the stream ends normally.
type stopTracker struct {
	stopAfter    int
	ctxLeft      int // Trailing context pairs still to emit after the limit.
	lookaheadMax int // Look-ahead cap; stopLookaheadRows outside tests.
	lookahead    int // Pairs read so far by the look-ahead.
	diffCount    int
	limitReached bool
}

func newStopTracker(cfg *Config) *stopTracker {
	return &stopTracker{stopAfter: cfg.StopAfter, ctxLeft: cfg.Lines, lookaheadMax: stopLookaheadRows}
}

// minPairsToStop returns the fewest pairs, counting the next pair passed to
// next, after which the collation could stop: math.MaxInt if it never stops.
// Until the limit is reached, it takes the rest of the limit's differences,
// and one more. After that, any difference stops it.
func (st *stopTracker) minPairsToStop() int {
	switch {
	case st.stopAfter <= 0:
		return math.MaxInt
	case st.limitReached:
		return 1
	}
	n := st.stopAfter - st.diffCount
	if n == math.MaxInt {
		// n+1 would overflow, and the collation can't make that many pairs.
		return math.MaxInt
	}
	return n + 1
}

// next returns what the caller should do with rp.
func (st *stopTracker) next(rp record.Pair) stopAction {
	if !st.limitReached {
		if !rp.Equal() {
			st.diffCount++
		}
		if st.stopAfter > 0 && st.diffCount >= st.stopAfter {
			st.limitReached = true
		}
		return stopEmit
	}

	if !rp.Equal() {
		return stopTruncated
	}
	if st.ctxLeft > 0 {
		st.ctxLeft--
		return stopEmit
	}
	st.lookahead++
	if st.lookahead >= st.lookaheadMax {
		return stopUnchecked
	}
	return stopSkip
}

// collation bundles the wiring for collateByKey and collatePositional. It
// groups the inputs a collation needs (the two result streams, the PK column
// names, the output channel, config, and progress callback) together with the
// two cancel functions: dbCancel signals an explicit --stop to the DB queries,
// and cancelFn propagates a real error to the shared ctx so peer goroutines
// (and doc.Seal) observe the cause.
type collation struct {
	rs1, rs2   *dbResults
	recPairsCh chan<- record.Pair
	cfg        *Config
	incr       func(int64)
	dbCancel   context.CancelCauseFunc
	cancelFn   context.CancelCauseFunc

	// pkColNames is a slice, placed last to keep the struct's pointer region
	// compact (govet fieldalignment).
	pkColNames []string
}

// collateByKey merges kc.rs1 and kc.rs2 by primary key into record.Pair values,
// sending them to kc.recPairsCh. The records must arrive PK-ordered (the queries
// use order_by). The PK column positions are resolved independently for each
// side from rs1.recMeta and rs2.recMeta (the PK column may sit at a different
// ordinal position in each table). Both recMetas aren't known until the query
// engine invokes dbResults.Open on each side; collateByKey waits for both via
// dbResults.waitOpen before resolving. waitOpen instead returns a query's
// error if that query failed before Open, or the other side's error, early,
// if the collation is certain to read it.
//
// collateByKey owns both cancellation and channel close. On a non-context error
// it sets the cause via kc.cancelFn BEFORE closing kc.recPairsCh, so the exec
// goroutine ranging over recPairsCh can never observe a clean close (and Seal a
// nil error) while the error is still in flight. The caller must NOT also call
// cancelFn; collateByKey owns it.
//
// collateByKey shares the --stop bookkeeping of collatePositional (see
// stopTracker), stopping the DB queries via kc.dbCancel when a difference
// beyond the limit exists or the look-ahead reaches its cap.
func collateByKey(ctx context.Context, kc collation) (err error) {
	// Set the cause before the channel close becomes visible to the reader. A
	// plain `defer close` would let the exec goroutine finish its range over the
	// closed channel and Seal(nil) while the cause is still nil, masking err.
	defer func() {
		// If ctx is already done, its cause already decides the result, and
		// err is that cause or moot. Log after the cancel and the close, so
		// that a slow log write doesn't hold them up.
		logErr := err != nil && ctx.Err() == nil
		if err != nil {
			kc.cancelFn(err)
		}
		close(kc.recPairsCh)
		if logErr {
			lg.FromContext(ctx).Error("Diff: collation failed", lga.Err, err)
		}
	}()

	// The key merge reads a side again only after it has paired that side's
	// last record, and it can pair the other side's records with nothing, and
	// stop, before then. So a failed query's error is certain to be read only
	// if the merge reads that side before it pairs another record (pending),
	// and has no records of that side left to read. Or if it never stops
	// (--stop 0). See dbResults.next.
	st := newStopTracker(kc.cfg)
	needs := func(pending bool) func(unread int) bool {
		return func(unread int) bool {
			return kc.cfg.StopAfter <= 0 || (pending && unread == 0)
		}
	}
	needsPending, needsNotPending := needs(true), needs(false)
	read := func(rs *dbResults) func(context.Context, bool) (record.Record, error) {
		return func(ctx context.Context, otherPending bool) (record.Record, error) {
			if otherPending {
				return rs.next(ctx, needsPending)
			}
			return rs.next(ctx, needsNotPending)
		}
	}

	// recMeta isn't populated until the query engine invokes dbResults.Open on
	// another goroutine. Wait for both sides before resolving the PK column
	// indexes. The close of each opened channel happens-before the corresponding
	// receive, so both recMetas are safe to read once we proceed.
	// The merge reads both sides before it pairs a record, so while it waits
	// for one side to open, the other side's first read is still to come.
	if err = kc.rs1.waitOpen(ctx, needsPending); err != nil {
		return err
	}
	if err = kc.rs2.waitOpen(ctx, needsPending); err != nil {
		return err
	}

	// Resolve PK column indexes independently for each side. A mismatch is a
	// real bug (pkMergeKey already validated the PK against the table metadata),
	// not normal flow, so there's no mid-stream fallback: we return an error
	// that seals the doc. A side whose table doesn't exist (dropped after the
	// metadata fetch) has no recMeta; its stream is empty, so its key indexes
	// are never used.
	var keyIdxs1, keyIdxs2 []int
	if !kc.rs1.notExist {
		var ok bool
		if keyIdxs1, ok = pkColIndexes(kc.rs1.recMeta, kc.pkColNames); !ok {
			return errz.Errorf("diff: PK columns %v not found in left result columns %v",
				kc.pkColNames, kc.rs1.recMeta.Names())
		}
	}
	if !kc.rs2.notExist {
		var ok bool
		if keyIdxs2, ok = pkColIndexes(kc.rs2.recMeta, kc.pkColNames); !ok {
			return errz.Errorf("diff: PK columns %v not found in right result columns %v",
				kc.pkColNames, kc.rs2.recMeta.Names())
		}
	}

	err = mergeRecordsByKey(ctx, read(kc.rs1), read(kc.rs2), keyIdxs1, keyIdxs2, func(rp record.Pair) bool {
		kc.incr(1)
		switch st.next(rp) {
		case stopEmit:
			// If exec has stopped, nothing receives from kc.recPairsCh: ctx is
			// canceled, so stop rather than block forever.
			select {
			case <-ctx.Done():
				return false
			case kc.recPairsCh <- rp:
			}
		case stopSkip:
		case stopTruncated:
			kc.dbCancel(errz.ErrStop) // Explicit stop: a difference was truncated.
			return false
		case stopUnchecked:
			kc.dbCancel(errStopUnchecked) // Explicit stop: the look-ahead cap was reached.
			return false
		}
		return true
	})
	if err == nil && ctx.Err() != nil {
		// The merge stopped because ctx was canceled, not because it reached
		// the end of the data or an explicit stop (which cancels dbCtx, not
		// ctx): don't let the close of recPairsCh look like a complete diff.
		err = errz.Err(context.Cause(ctx))
	}
	return err
}

// recordDiffer encapsulates execution of diffing the records of two tables.
type recordDiffer struct {
	cfg *Config

	// recMetaFn returns the record.Meta for the query results for td1 and td2.
	// We use a function here because record.Meta is only available after the
	// query has been executed (the record.Meta is returned from the DB, and thus
	// isn't guaranteed to be available at the time of recordDiffer construction).
	recMetaFn func() (rm1, rm2 record.Meta)

	// notExistFn reports, for each side, whether the table doesn't exist (and
	// so is treated as empty). If nil, both tables are assumed to exist.
	notExistFn func() (notExist1, notExist2 bool)

	// cancelFn cancels the diff's peer goroutines with the cause when exec
	// fails. If nil, it's not called.
	cancelFn context.CancelCauseFunc

	// probeDone is closed once a saved not-found error has been verified.
	// The doc cannot publish a successful diff before then.
	probeDone <-chan struct{}

	td1, td2 source.Table

	// pkColNames holds the primary-key column names used for key-aware row
	// merging, as determined by pkMergeKey. A nil value means the diff fell back
	// to positional (ordinal) alignment because no usable integer PK was found.
	pkColNames []string

	// sorted is true if both tables were read sorted by every column the diff
	// compares, each sorted the same way in both (see stableOrders), so that
	// two tables that store the same rows in a different order line up. It
	// picks the positional note.
	sorted bool

	// hadDiffs is set to true by exec the first time a differing hunk is
	// created. execAndSeal uses it to decide whether to emit the positional
	// fallback note.
	hadDiffs bool

	// rows1 and rows2 are the number of records of td1 and td2 that exec has
	// got. exec uses them to number each hunk's rows, and execAndSeal omits the
	// positional fallback note if either is zero.
	rows1, rows2 int
}

// sawRecords adds the records of rp to rd.rows1 and rd.rows2.
func (rd *recordDiffer) sawRecords(rp record.Pair) {
	if rp.Rec1() != nil {
		rd.rows1++
	}
	if rp.Rec2() != nil {
		rd.rows2++
	}
}

// countRecords returns the number of records on each side of pairs.
func countRecords(pairs []record.Pair) (n1, n2 int) {
	for i := range pairs {
		if pairs[i].Rec1() != nil {
			n1++
		}
		if pairs[i].Rec2() != nil {
			n2++
		}
	}
	return n1, n2
}

// exec compares the record pairs from recPairsCh, writing the diff results to
// doc. This function does not invoke [HunkDoc.Seal], so the caller must do so,
// probably passing the returned err (if non-nil) to [HunkDoc.Seal].
func (rd *recordDiffer) exec(ctx context.Context, recPairsCh <-chan record.Pair, doc *diffdoc.HunkDoc) error {
	var (
		numLines = rd.cfg.Lines

		// We use a tailbuf to hang on to the last X record pairs. We'll need to
		// look back at those record pairs to construct the context lines preceding
		// any differing records we encounter.
		tb = tailbuf.New[record.Pair](numLines + 1)

		// hunkPairs is the slice of record pairs that will be used to generate the
		// actual diff hunk. It will contain the differing record pair, as well as
		// numLines of pairs before and after differing pair.
		hunkPairs []record.Pair

		// pendingHunk holds a hunk that has been created (via doc.NewHunk) but not
		// yet populated (and thus not yet sealed). It is cleared once populateHunk
		// seals it, and sealed explicitly at the end of the function if some exit
		// path (e.g. context cancellation) left it unpopulated.
		pendingHunk *diffdoc.Hunk

		rp      record.Pair
		ok      bool
		err     error
		ctxDone = ctx.Done()
	)

LOOP:
	for row := 0; ctx.Err() == nil; row++ {
		select {
		case <-ctxDone:
			err = errz.Err(context.Cause(ctx))
			break LOOP
		case rp, ok = <-recPairsCh:
			// Get the next record pair for processing.
		}

		if !ok {
			// We've reached the end of the record pairs.
			break
		}

		// We've got a record pair. We add it to the tailbuf.
		tb.Write(rp)
		rd.sawRecords(rp)

		if rp.Equal() {
			// The record pair is equal, so we loop until we find a differing pair.
			continue
		}

		// We've found a differing record pair. We need to generate a diff hunk.
		var hunk *diffdoc.Hunk

		// But, the hunk doesn't just contain the differing record pair. It may also
		// include context lines before and after the difference.

		// First, we get the before-the-difference record pairs from the tailbuf.
		// Conveniently, the tailbuf also already contains the differing record pair.
		hunkPairs = tailbuf.SliceNominal(tb, row-numLines, row+1)

		// Create a new hunk in doc. The actual diff text will get written to that
		// hunk.
		n1, n2 := countRecords(hunkPairs)
		if hunk, err = doc.NewHunk(row-(len(hunkPairs)-1), rd.rows1-n1, rd.rows2-n2); err != nil {
			break
		}
		pendingHunk = hunk
		rd.hadDiffs = true

		// Now we need to get the after-the-difference record pairs. We look for a
		// sequence of non-differing (matching) record pairs, appending each
		// pair to hunkPairs. We stop when:
		//
		//  - we've found numLines*2 of contiguous matching record pairs, or
		//  - we've reached the end of the record pairs, or
		//  - we've accumulated cfg.HunkMaxSize pairs.
		//
		// We look ahead for numLines*2 (instead of just numLines) to avoid the
		// situation where directly adjacent hunks duplicate the last line of the
		// earlier hunk as the first line of the later hunk, e.g.
		//
		//  -34        AUDREY      OLIVIER    2006-02-15T04:34:33Z
		//  +34        AUDREY      SWIFT      2006-02-15T04:34:33Z
		//   35        JUDY        DEAN       2006-02-15T04:34:33Z
		//   36        BURT        DUKAKIS    2006-02-15T04:34:33Z
		//  @@ -36,6 +36,6 @@
		//   36        BURT        DUKAKIS    2006-02-15T04:34:33Z
		//   37        VAL         BOLGER     2006-02-15T04:34:33Z
		//  -38        TOM         MCKELLEN   2006-02-15T04:34:33Z
		//
		// The cfg.HunkMaxSize limit exists to prevent unbounded growth of the hunk,
		// which could eventually lead to an OOM situation if the diff is huge. If
		// the limit is reached, the user will see adjacent hunks without any
		// non-differing context lines between them. But that's ok, it's still a
		// well-formed and valid diff, it'll be rare, and it's better than OOMing.
		var pairMatchSeq int
		for err = ctx.Err(); err == nil; {
			// Start looking ahead to get numLines of after-the-difference record
			// pairs.

			if len(hunkPairs) >= rd.cfg.HunkMaxSize {
				// We've reached the hard limit for the hunk size.
				break
			}

			select {
			case <-ctxDone:
				err = errz.Err(context.Cause(ctx))
				break LOOP
			case rp, ok = <-recPairsCh:
			}

			if !ok {
				// We've reached the end of the record pairs.
				break
			}

			row++
			tb.Write(rp)
			rd.sawRecords(rp)
			hunkPairs = append(hunkPairs, rp)
			if rp.Equal() {
				// Yay, we've found another matching record pair for our sequence.
				pairMatchSeq++
			} else {
				// Boo, the contiguous matching sequence has been broken.
				pairMatchSeq = 0
			}

			if numLines == 0 {
				// Special handling for zero context lines. We need to keep looking
				// ahead until we find the first non-differing record pair, so that we
				// don't end up with adjacent hunks. If all the records differ, we'll
				// probably run into the diff.stop or diff.hunk-max-size limit at some
				// point.
				if rp.Equal() {
					// We found a non-differing pair, but because we're showing zero
					// context lines, we need to trim it off.
					hunkPairs = hunkPairs[:len(hunkPairs)-1]
					break
				}
			} else {
				if pairMatchSeq >= numLines*2 {
					// We've looked ahead far enough to avoid the adjacent hunk line
					// duplication issue, so we can trim off those extra lookahead pairs.
					hunkPairs = hunkPairs[:len(hunkPairs)-numLines]
					break
				}
			}
		}

		// OK, now we've got enough record pairs to populate the hunk.
		// populateHunk seals the hunk (via RecordHunkWriter.WriteHunk), so it is
		// no longer pending.
		rd.populateHunk(ctx, hunkPairs, hunk)
		pendingHunk = nil

		if len(hunkPairs) >= rd.cfg.HunkMaxSize {
			// If we've hit the hunk max size, we need to clear the tailbuf, because
			// we don't want to carry over any of the tailbuf record pairs into the
			// next hunk, as they would be duplicates.
			tb.Clear()
		}

		if err = hunk.Err(); err != nil {
			// Uh-oh, something bad happened while populating the hunk.
			// Time to head for the exit.
			break
		}
	}

	// We're here because we either have generated the hunk, or an error occurred.
	if err == nil {
		// Even if err is nil, it's still possible that the context was canceled.
		err = errz.Err(context.Cause(ctx))
	}

	// If we exited with a hunk created but not yet populated (e.g. the context
	// was canceled in the look-ahead loop), it was never sealed. Seal it now so
	// the doc's reader never blocks on an unsealed hunk. See issue #906.
	//
	// This is deliberately a plain statement, not a defer: populateHunk seals the
	// hunk via RecordHunkWriter.WriteHunk's own defer, even when WriteHunk panics.
	// A defer here would therefore double-seal (and panic) on the populateHunk
	// panic path. A plain statement runs only on a normal return, by which point
	// populateHunk has either sealed the hunk and cleared pendingHunk, or been
	// skipped entirely.
	if pendingHunk != nil {
		pendingHunk.Seal(nil, err)
	}

	return err
}

// execAndSeal is the body of diffTableData's "main action" goroutine. It
// drives recordDiffer.exec, then, when the collation was cut short by an
// explicit stop (dbCtx cancelled with errz.ErrStop), appends a trailer hunk so
// truncation is never silent. Finally it seals doc. Factoring this out of the
// goroutine literal lets the test harness call it directly without a real
// database connection.
//
// dbCtx is the child context passed to dbCancel; it carries the stop cause
// independently of the outer ctx so that a stop does not look like an error.
func (rd *recordDiffer) execAndSeal(ctx, dbCtx context.Context,
	recPairsCh <-chan record.Pair, doc *diffdoc.HunkDoc,
) {
	log := lg.FromContext(ctx)

	// fail propagates err to the doc, when something bad happened.
	fail := func(err error) {
		if !errz.IsErrContext(err) {
			// No need to generate logs for context errors; the cause will be
			// logged elsewhere.
			log.Error("Error generating diff", lga.Err, err)
			// Stop the queries and the collation, which may be blocked sending
			// to recPairsCh, now that nothing receives from it.
			if rd.cancelFn != nil {
				rd.cancelFn(err)
			}
		}
		doc.Seal(err)
	}

	if err := rd.exec(ctx, recPairsCh, doc); err != nil {
		fail(err)
		return
	}

	if rd.probeDone != nil {
		<-rd.probeDone
		if err := errInterrupted(ctx); err != nil {
			doc.Seal(err)
			return
		}
	}

	var notExist1, notExist2 bool
	if rd.notExistFn != nil {
		notExist1, notExist2 = rd.notExistFn()
	}
	if notExist1 && notExist2 {
		// Both sides were treated as empty, so nothing was compared. Reporting
		// that as no differences would pass a diff that never looked at any
		// data.
		doc.Seal(errTableNotFoundEither(rd.td1, rd.td2))
		return
	}

	// The collation goroutine stops early via dbCancel only when it found a
	// difference beyond the --stop limit (errz.ErrStop), or when its look-ahead
	// reached the cap without finding one (errStopUnchecked). Either way, write
	// a trailer: the truncation is never silent.
	if errz.IsContextStop(dbCtx) {
		unchecked := errors.Is(context.Cause(dbCtx), errStopUnchecked)
		if err := writeNote(doc, stopTrailer(rd.cfg.StopAfter, unchecked)); err != nil {
			fail(err)
			return
		}
	}

	// If there were differences and no usable primary key was found, note that
	// rows were aligned by position: an inserted or deleted row puts the rows
	// after it out of step, and, unless both tables were sorted by every
	// column the diff compares (rd.sorted), the same rows in a different order
	// don't line up. If one side has no rows, as when its table doesn't exist,
	// every row is one-sided and nothing can be out of step, so the note is
	// omitted.
	if rd.pkColNames == nil && rd.hadDiffs && rd.rows1 > 0 && rd.rows2 > 0 {
		note := positionalNote
		if rd.sorted {
			note = positionalNoteSorted
		}
		if err := writeNote(doc, note); err != nil {
			fail(err)
			return
		}
	}

	// We didn't get an error from exec. Presumably we're on the happy path, and
	// doc.Seal should be nil. But if another goroutine encountered an error, that
	// error was propagated to ctx via cancelFn, and we pass it to doc.Seal.
	err := errz.Err(context.Cause(ctx))
	if err != nil {
		log.Error("Record differ: post-execution: error in ctx", lga.Err, err)
	}
	doc.Seal(err)
}

// writeNote adds a hunk to doc that has only the text of note.
func writeNote(doc *diffdoc.HunkDoc, note string) error {
	hunk, err := doc.NewHunk(0, 0, 0)
	if err != nil {
		return err
	}
	_, err = io.WriteString(hunk, note)
	hunk.Seal(nil, err)
	return err
}

// execDataQuery executes query, one side of a table-data diff of table td,
// sending its records to rs. If sorted is true, query orders the read of td
// for a stable order (see stableRead), and an error is wrapped to say so: the
// user didn't write that ORDER BY, and the database's error, such as a sort
// that exceeds a server limit, may not name the table.
// If unsortedErr is set, the read fails with that error if td has any rows.
func (cfg *Config) execDataQuery(ctx context.Context, query string, sorted bool,
	td source.Table, txStmts []string, unsortedErr error, rs libsq.RecordWriter,
) error {
	qc := cfg.newDataQueryContext(txStmts)
	if unsortedErr != nil {
		return readUnsorted(ctx, qc, query, td, unsortedErr, rs)
	}

	err := libsq.ExecSLQ(ctx, qc, query, rs)
	if err == nil || !sorted || errors.Is(err, errz.ErrStop) || errz.IsContextStop(ctx) ||
		errz.Has[*driver.NotExistError](err) {
		return err
	}
	return errz.Wrapf(err, "read %s in sorted order", td.String())
}

// unsortedReadErr returns the error of the side of a table-data diff that
// reads td, if sr sorts the read by the table's columns (OrderByColumns), but
// there's no metadata md to give the order: its fetch failed with mdErr, or
// the metadata reported that the table doesn't exist. Then td would be read
// unordered, which could pair unrelated rows, so the side fails with the
// error if td has a row (see readUnsorted). A table that doesn't exist, or
// has no rows, needs no order, and the diff goes on. It returns nil if sr
// doesn't sort the read, or md isn't nil.
func unsortedReadErr(td source.Table, sr dialect.StableRead, md *metadata.Table, mdErr error) error {
	if !sr.OrderByColumns || md != nil {
		return nil
	}
	if mdErr != nil {
		return errz.Wrapf(mdErr, "read %s in sorted order: fetch table metadata", td.String())
	}
	return errz.Errorf("read %s in sorted order: no table metadata", td.String())
}

// sortedColumns returns the names of the columns that the sorted read of td
// returns (see resultColumns), for the side of a table-data diff that reads
// td, whose read is sorted by the table's columns. If the names can't be
// had, the read has no order, as when the table has no metadata (see
// unsortedReadErr), and sortedColumns returns unsortedErr, the error that the
// side fails with if td has a row (see readUnsorted).
//
// unsortedErr has the message of the error that resultColumns returned, but
// doesn't wrap it. If it did, an error that says td doesn't exist would mark
// the side's failure as that of a table that doesn't exist, which the diff
// treats as a table with no rows (see notFoundAbsent). The read of td is what
// reports that td doesn't exist.
func sortedColumns(ctx context.Context, qc *libsq.QueryContext, td source.Table) (names []string,
	unsortedErr error,
) {
	names, err := resultColumns(ctx, qc, td)
	if err != nil {
		lg.FromContext(ctx).Warn("Diff: could not get the columns of the sorted read",
			lga.Table, td.String(), lga.Err, err)
		return nil, errz.Errorf("read %s in sorted order: get result columns: %v", td.String(), err)
	}
	return names, nil
}

// resultColumns returns the names of the columns that a read of td returns,
// in the order it returns them. Those are the columns that a table-data diff
// compares, each with the column at the same index in the other table, and
// so the columns that a sorted read is ordered by (see comparedColumns).
//
// The names come from the database, by way of a read of td that returns no
// rows: its result has the columns of the diff's own read of td, in the same
// order. The table's metadata can't give them, because which of a table's
// columns a read returns, and in what order, can depend on the settings of
// td's source. With no row to return, the database needn't read the table's
// data. BigQuery bills nothing for the read of a table, and ClickHouse usually
// reads no data. Some views do make ClickHouse read rows: one with a scalar
// subquery, or with an IN subquery in its WHERE, reads the rows that the
// subquery reads.
func resultColumns(ctx context.Context, qc *libsq.QueryContext, td source.Table) ([]string, error) {
	meta, hasRow, err := probeQuery(ctx, qc, dataQuery(td, nil)+" | .[0:0]")
	switch {
	case hasRow:
		return nil, errz.Errorf("read of no rows of %s returned a row", td.String())
	case err != nil:
		return nil, err
	}

	names := meta.Names()
	if len(names) == 0 {
		return nil, errz.Errorf("read of %s returned no columns", td.String())
	}
	return names, nil
}

// probeQuery reads a result's metadata and stops if the query returns a row.
func probeQuery(ctx context.Context, qc *libsq.QueryContext, query string) (record.Meta, bool, error) {
	readCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	probe := newRowProbe(stop)
	err := libsq.ExecSLQ(readCtx, qc, query, probe)
	return probe.recMeta, probe.hasRow(), err
}

// readUnsorted is the read of td, for a side of a table-data diff whose read
// has no order (see unsortedReadErr and sortedColumns). The side can't be
// compared unordered, but a table with no rows needs no order, so
// readUnsorted runs query, the side's read of td, and stops it at the first
// row, with unsortedErr as the side's error: it's reported at once, without a
// full read of td that the diff would only cancel. If the read returns no
// rows, rs gets the empty result, as from any read. The check for a row is
// the read itself, run once, so that it finds a row exactly when the read
// does.
//
// If the read fails before its first row, other than because td doesn't
// exist, the error includes unsortedErr: the read only ran to check for rows,
// and its own error may not name td. A table that doesn't exist needs no
// order either, so its error is returned as is, as from any read.
func readUnsorted(ctx context.Context, qc *libsq.QueryContext, query string, td source.Table,
	unsortedErr error, rs libsq.RecordWriter,
) error {
	readCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	probe := newRowProbe(stop)
	err := libsq.ExecSLQ(readCtx, qc, query, probe)
	// The query engine closes the probe's record channel before ExecSLQ
	// returns, so hasRow doesn't block.
	switch {
	case probe.hasRow():
		// An error after the stop is usually the stop's, but the read could
		// have failed on its own first. If the server fails the read just as
		// it's stopped, the stop's error can win, and then only unsortedErr is
		// reported: it's the cause of the side's failure either way.
		if err != nil && !errz.IsErrContext(err) {
			return errz.Append(unsortedErr, errz.Wrapf(err, "read %s", td.String()))
		}
		return unsortedErr
	case err == nil:
		recCh, _, _ := rs.Open(ctx, nil, probe.recMeta)
		close(recCh)
		return nil
	case errz.Has[*driver.NotExistError](err) || errz.IsContextStop(ctx):
		return err
	default:
		return errz.Append(unsortedErr, errz.Wrapf(err, "read %s", td.String()))
	}
}

// rowProbe is the libsq.RecordWriter of readUnsorted and probeQuery. It
// reports whether its query returned a record, and stops the query, with
// errz.ErrStop, at the first record. It reads every record it's sent until
// the query returns, so that the query never blocks on it, but keeps none.
type rowProbe struct {
	stop  context.CancelCauseFunc
	recCh chan record.Record
	errCh chan error
	done  chan struct{}

	// recMeta is set by Open. Open is invoked by the goroutine that runs the
	// query, so recMeta is safe to read once the query returns.
	recMeta record.Meta

	// n is the number of records received. It's safe to read after done is
	// closed.
	n int64

	opened atomic.Bool
}

func newRowProbe(stop context.CancelCauseFunc) *rowProbe {
	return &rowProbe{
		stop:  stop,
		recCh: make(chan record.Record, 1),
		errCh: make(chan error),
		done:  make(chan struct{}),
	}
}

// Open implements libsq.RecordWriter.
func (p *rowProbe) Open(_ context.Context, _ context.CancelFunc, recMeta record.Meta,
) (recCh chan<- record.Record, errCh <-chan error, err error) {
	if p.opened.CompareAndSwap(false, true) {
		p.recMeta = recMeta
		go func() {
			defer close(p.done)
			for range p.recCh {
				if p.n++; p.n == 1 {
					p.stop(errz.ErrStop)
				}
			}
		}()
	}
	return p.recCh, p.errCh, nil
}

// Wait implements libsq.RecordWriter. It isn't invoked.
func (p *rowProbe) Wait() (written int64, err error) {
	return 0, nil
}

// hasRow reports whether the query returned a record. It must be called only
// after the query returned, by which time the query engine has closed the
// record channel.
func (p *rowProbe) hasRow() bool {
	if !p.opened.Load() {
		return false
	}
	<-p.done
	return p.n > 0
}

// positionalNote is the trailer of a data diff whose rows were aligned by
// position, because the tables have no usable primary key. The rows of each
// table are read in an order that repeats from one read to the next (see
// stableRead), but rows are still paired by position: an insert or a delete
// shifts the rows after it, and two tables that store the same rows in a
// different order don't line up.
const positionalNote = "… (no usable primary key; rows aligned by position, " +
	"so an insert, a delete, or the same rows in a different order show as changes)\n"

// positionalNoteSorted is positionalNote for a diff whose tables were both
// read sorted by every column the diff compares, each sorted the same way in
// both, such as two ClickHouse tables with the same column types: the same
// rows in a different order line up, but an insert or a delete still shifts
// the rows after it, and so does a changed value that moves its row to
// another place in the sort. If a column was left out of the sort, rows that
// differ only in that column can still come out in a different order, so the
// diff ends with positionalNote instead.
const positionalNoteSorted = "… (no usable primary key; rows sorted, then aligned by position, " +
	"so an insert, a delete, or a changed value that moves a row shows as changes)\n"

// stopTrailer returns the trailer line written when the diff stopped after
// stopAfter differences: either because a further difference was found, or,
// if unchecked, because the look-ahead reached stopLookaheadRows first.
func stopTrailer(stopAfter int, unchecked bool) string {
	noun := "differences"
	if stopAfter == 1 {
		noun = "difference"
	}
	if unchecked {
		return fmt.Sprintf("… (stopped after %d %s; remaining rows not compared)\n", stopAfter, noun)
	}
	return fmt.Sprintf("… (stopped after %d %s; more exist)\n", stopAfter, noun)
}

func (rd *recordDiffer) populateHunk(ctx context.Context, pairs []record.Pair, hunk *diffdoc.Hunk) {
	rm1, rm2 := rd.recMetaFn()
	rd.cfg.RecordHunkWriter.WriteHunk(ctx, hunk, rm1, rm2, pairs)
}

var _ libsq.RecordWriter = (*dbResults)(nil)

// dbResults is a trivial [libsq.RecordWriter] impl, whose recCh field is
// used to capture records returned from a query. The collation reads the
// records with next, which also reports the query's error.
type dbResults struct {
	recCh chan record.Record
	errCh chan error

	// done is closed by finish once the query has returned, after err is set.
	done chan struct{}

	// opened is closed by Open once recMeta has been set, or by signalNotExist
	// when the table doesn't exist. The key-merge collation path (collateByKey)
	// must read recMeta to resolve the PK column indexes, but recMeta isn't known
	// until the query engine invokes Open, which happens on a separate goroutine.
	// collateByKey waits for opened via waitOpen, so it reads recMeta safely (the
	// close happens-before the receive). Both paths also use opened to tell the
	// end of the data from a query that returned without invoking Open: next and
	// waitOpen then return an error (see errNotOpened).
	opened chan struct{}

	// peer is the other side's dbResults, if set by pairResults. While next,
	// waitOpen or wait waits, it watches peer's query: see next.
	peer *dbResults

	// err is the query's error, set by finish. It's safe to read after
	// receiving from done.
	err error

	// recMeta is set by Open.
	recMeta record.Meta

	// openOnce guards the one-time close of opened (and, on the not-exist
	// path, of recCh): exactly one of Open or signalNotExist takes effect.
	openOnce sync.Once

	// notExist is set by signalNotExist, before opened is closed, when the
	// table doesn't exist. It's safe to read after receiving from opened.
	notExist bool

	// peerOK is true once next, waitOpen or wait has seen that peer's query
	// succeeded, so there's no need to watch it any more. Only the collation
	// goroutine uses it.
	peerOK bool
}

// newDBResults returns a new dbResults, whose record channel has a buffer of
// size bufSize, and which returns errCh from Open.
func newDBResults(bufSize int, errCh chan error) *dbResults {
	return &dbResults{
		recCh:  make(chan record.Record, bufSize),
		errCh:  errCh,
		opened: make(chan struct{}),
		done:   make(chan struct{}),
	}
}

// pairResults makes rs1 and rs2 each other's peer, so that a read of one
// can return the other's error: see dbResults.next.
func pairResults(rs1, rs2 *dbResults) {
	rs1.peer, rs2.peer = rs2, rs1
}

// peerDone returns peer's done channel, or nil if there's no peer to watch:
// there's no peer, or no needs function, or peer's query succeeded. A receive
// from nil blocks forever, so a select on the result ignores the peer.
func (rs *dbResults) peerDone(needs func(unread int) bool) <-chan struct{} {
	if rs.peer == nil || needs == nil || rs.peerOK {
		return nil
	}
	return rs.peer.done
}

// peerErr returns the error of peer's query, if it failed and needs reports
// that the collation is certain to read the error; otherwise nil. It must be
// called by the collation goroutine, after receiving from peer.done.
func (rs *dbResults) peerErr(needs func(unread int) bool) error {
	p := rs.peer
	if p.err == nil {
		rs.peerOK = true
		return nil
	}
	// The collation is the only reader of p, and p's query has returned, so
	// this is the number of p's records that the collation hasn't read.
	if !needs(len(p.recCh)) {
		return nil
	}
	return p.err
}

// finish records err, the query's error, if any, and signals that the query
// has returned. It must be called once, after the query returns. If the query
// invoked Open, the query engine closed recCh before it returned.
func (rs *dbResults) finish(err error) {
	rs.err = err
	close(rs.done)
}

// isOpened reports whether Open or signalNotExist has been invoked.
func (rs *dbResults) isOpened() bool {
	select {
	case <-rs.opened:
		return true
	default:
		return false
	}
}

// errNotOpened returns the error for a query that returned without invoking
// Open. It must be called after receiving from done.
func (rs *dbResults) errNotOpened() error {
	if rs.err != nil {
		return rs.err
	}
	// The query engine invokes Open unless the query fails.
	return errz.New("diff: data query returned no results")
}

// waitOpen waits until Open or signalNotExist has been invoked, and returns
// nil, or until the query returned without invoking Open, and returns an
// error (see errNotOpened). It watches peer's query as next does: it returns
// peer's error early only if needs reports that the collation is certain to
// read it. If rs's own query fails after Open, waitOpen returns nil, and next
// returns the error.
func (rs *dbResults) waitOpen(ctx context.Context, needs func(unread int) bool) error {
	peerDone := rs.peerDone(needs)
	for {
		select {
		case <-ctx.Done():
			return errz.Err(context.Cause(ctx))
		case <-rs.opened:
			return nil
		case <-rs.done:
			if rs.isOpened() {
				return nil
			}
			return rs.errNotOpened()
		case <-peerDone:
			if err := rs.peerErr(needs); err != nil {
				return err
			}
			peerDone = nil
		}
	}
}

// next returns the next record from the query, or nil at the end of the data.
// It returns an error if the query failed or ctx is done.
//
// When a query fails, the query engine closes recCh before it returns the
// error, so a closed recCh isn't the end of the data until the query has
// returned without error. And next returns every record the query sent
// before it reports the error, so that the records the collation reads don't
// depend on when the error arrives.
//
// While next waits, it watches peer's query, if needs is non-nil. If that
// query failed, next calls needs with the number of peer's records the
// collation hasn't read. If needs reports that the collation is certain to
// read peer's error anyway, before it could stop, next returns that error at
// once. Otherwise the collation would report the error only after this side
// produced its next record, which can take as long as this side's query
// does. Whether needs reports true depends on the collation's state, which
// doesn't change during the call, so next calls it at most once.
func (rs *dbResults) next(ctx context.Context, needs func(unread int) bool) (record.Record, error) {
	peerDone := rs.peerDone(needs)
	for {
		select {
		case <-ctx.Done():
			return nil, errz.Err(context.Cause(ctx))
		case rec, ok := <-rs.recCh:
			if ok {
				return rec, nil
			}
			return nil, rs.wait(ctx, needs, peerDone)
		case <-rs.done:
			if !rs.isOpened() {
				return nil, rs.errNotOpened()
			}
			// The query engine closed recCh before the query returned, so
			// this receive doesn't block.
			if rec, ok := <-rs.recCh; ok {
				return rec, nil
			}
			return nil, rs.err
		case <-peerDone:
			if err := rs.peerErr(needs); err != nil {
				return nil, err
			}
			peerDone = nil
		}
	}
}

// wait waits for the query to return, after recCh is closed, and returns its
// error. The query engine closes recCh before it closes the query's rows,
// which can take a while, so wait watches peer's query too, via peerDone, as
// next does.
func (rs *dbResults) wait(ctx context.Context, needs func(unread int) bool, peerDone <-chan struct{}) error {
	for {
		select {
		case <-ctx.Done():
			return errz.Err(context.Cause(ctx))
		case <-rs.done:
			return rs.err
		case <-peerDone:
			if err := rs.peerErr(needs); err != nil {
				return err
			}
			peerDone = nil
		}
	}
}

// signalNotExist marks rs's table as nonexistent and signals end-of-data, so
// that the table is treated as empty. It must be called instead of Open, which
// the query engine never invokes for a missing table: the engine only closes
// recCh after Open, so without this the collation would report that the query
// returned no results. If Open has already been invoked, signalNotExist is a
// no-op; the engine then owns recCh.
func (rs *dbResults) signalNotExist() {
	rs.openOnce.Do(func() {
		rs.notExist = true
		if rs.opened != nil {
			close(rs.opened)
		}
		close(rs.recCh)
	})
}

// Open implements libsq.RecordWriter.
func (rs *dbResults) Open(_ context.Context, _ context.CancelFunc, recMeta record.Meta,
) (recCh chan<- record.Record, errCh <-chan error, err error) {
	rs.recMeta = recMeta
	rs.openOnce.Do(func() {
		if rs.opened != nil {
			close(rs.opened)
		}
	})
	return rs.recCh, rs.errCh, nil
}

// Wait implements libsq.RecordWriter. It won't ever be invoked, so it's no-op
// and returns zero values.
func (rs *dbResults) Wait() (written int64, err error) {
	// We don't actually use Wait(), so just return zero values.
	return 0, nil
}
