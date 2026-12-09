package diff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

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
	"github.com/neilotoole/sq/libsq/source"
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
	differs = make([]*diffdoc.Differ, len(tblNames))
	for i, tblName := range tblNames {
		td1 := source.Table{Handle: src1.Handle, Name: tblName}
		td2 := source.Table{Handle: src2.Handle, Name: tblName}
		differs[i] = differForTableData(cfg, true, td1, td2, listings[i])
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
// metadata says about the table. Only a table that is confirmed absent
// ([listingAbsent]) is treated as empty when its data query, or its table
// metadata, isn't found: then a table that only one source has diffs as all
// added or all removed. For a listed table, not found is reported as an error,
// rather than treating the table as empty. The same applies to a table whose
// source's table names couldn't be fetched: a missing table can't be told
// apart from a listed table that can't be read. See [diffTableData],
// [diffTableSchema] and [errTableNoMeta].
//
// In a source diff, a table is listed if its exact name is in the side's table
// names, so it's expected to be queryable. In a table diff, the name the user
// gave is matched the way the source's engine resolves it: ignoring ASCII case
// on SQLite, rqlite and DuckDB, and exactly elsewhere (see
// [foldsTableNameCase]).
type tableListing struct {
	left, right *sideListing
}

// sideListing reports what one side's source metadata says about a table. In
// a table diff, the source's table names are fetched only when they're
// needed, that is, when the table isn't found or has no metadata, and at most
// once: see [tableListingPair]. In a source diff, they're already known: see
// [listedPresent] and [listedAbsent].
type sideListing struct {
	// fetch fetches the listing. It's nil if the listing is already known.
	fetch func(ctx context.Context) (listing, error)

	// err is the error from fetching the source's table names, if l is
	// [listingUnknown].
	err error

	mu      sync.Mutex
	fetched bool
	l       listing
}

// The listings of a source diff, in which each side's table names are known.
// They're never fetched, so they can be shared.
var (
	listedPresent = &sideListing{l: listingPresent}
	listedAbsent  = &sideListing{l: listingAbsent}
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
	if s.fetch == nil {
		return s.l, s.err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetched {
		return s.l, s.err
	}
	l, err := s.fetch(ctx)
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

func differForTableData(cfg *Config, title bool, td1, td2 source.Table, listed tableListing) *diffdoc.Differ {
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
		diffTableData(ctx, cancelFn, cfg, td1, td2, listed, doc)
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
func diffTableData(ctx context.Context, cancelFn context.CancelCauseFunc,
	cfg *Config, td1, td2 source.Table, listed tableListing, doc *diffdoc.HunkDoc,
) {
	log := lg.FromContext(ctx).With(lga.Left, td1.String(), lga.Right, td2.String())
	log.Info("Diffing table data")

	// Determine whether the two tables share a primary key that is eligible for
	// key-aware row merging. If so, pkColNames is non-nil, the DB queries are
	// PK-ordered, and collation aligns rows by key. Otherwise pkColNames is nil
	// and we fall back to the legacy positional alignment.
	var pkColNames []string
	md1, md2, mdErr := cfg.Run.MDCache.TableMetaPair(ctx, td1, td2)
	if mdErr == nil {
		if names, ok := pkMergeKey(md1, md2); ok {
			pkColNames = names
		}
	} else {
		// Metadata fetch failed; fall back to positional alignment rather than
		// failing the whole diff. The bare query path is unaffected.
		log.Warn("Diff: could not fetch table metadata; using positional alignment",
			lga.Err, mdErr)
		md1, md2 = nil, nil
	}

	// Positional alignment pairs the rows in the order each query returns
	// them, so each side reads its table in an order that repeats from one
	// read to the next, as its database's dialect.StableRead describes: some
	// databases otherwise return the rows in a different order each time. The
	// key-aware path is already ordered by the key. See sq#1598.
	//
	// If a stable read orders the query, fallback1 or fallback2 is the plain
	// read of the table, which execDataQuery runs if the database rejects the
	// ORDER BY. The key-aware path has no fallback: it requires the order.
	query1, query2 := dataQuery(td1, pkColNames), dataQuery(td2, pkColNames)
	var fallback1, fallback2 string
	var txStmts1, txStmts2 []string
	if pkColNames == nil {
		sr1, sr2 := stableRead(ctx, cfg.Run, td1), stableRead(ctx, cfg.Run, td2)
		terms1, terms2 := stableOrders(md1, md2, sr1, sr2)
		if len(terms1) > 0 {
			query1, fallback1 = orderedDataQuery(td1, terms1), query1
		}
		if len(terms2) > 0 {
			query2, fallback2 = orderedDataQuery(td2, terms2), query2
		}
		txStmts1, txStmts2 = sr1.TxStmts, sr2.TxStmts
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

	rs1 := &dbResults{
		recCh:  make(chan record.Record, recBufSize),
		errCh:  errCh,
		opened: make(chan struct{}),
	}
	rs2 := &dbResults{
		recCh:  make(chan record.Record, recBufSize),
		errCh:  errCh,
		opened: make(chan struct{}),
	}

	// wg tracks the goroutines below that do the diff's work, and queries
	// tracks the two DB query goroutines among them. diffTableData returns only
	// once they're done, so that none of them outlives the differ: see
	// [diffdoc.Execute].
	var wg, queries sync.WaitGroup
	defer wg.Wait()

	// queryErrs holds the error from each DB query, if it failed: not an
	// explicit stop, or a not-found table that's treated as empty. Each is
	// written by its query goroutine, and read only after queries.Wait.
	var queryErrs [2]error

	// Now we'll start two goroutines to execute the DB queries. The resulting
	// records from the DB queries will be sent to each dbResults.recCh.

	// Each query gets its own QueryContext: the query pipeline appends to the
	// QueryContext's PreExecStmts and PostExecStmts while preparing the query,
	// so sharing one between the two concurrent queries is a data race.
	newQC := func(txStmts []string) *libsq.QueryContext {
		qc := run.NewQueryContext(cfg.Run, nil)
		// diff only reads source data; open the source grips read-only so the
		// pipeline's opens don't take a write lock (e.g. on DuckDB files).
		qc.AccessMode = driver.ModeReadOnly
		qc.TxStmts = txStmts
		return qc
	}

	// We give the DB query goroutines their own context, dbCtx. This is so that
	// we can explicitly stop the queries using dbCancel(errz.ErrStop) if we reach
	// the diff stop-after limit.
	dbCtx, dbCancel := context.WithCancelCause(ctx)
	queries.Add(2)
	wg.Go(func() {
		defer queries.Done()
		// Execute DB query1; records will be sent to rs1.recCh.
		newQC1 := func() *libsq.QueryContext { return newQC(txStmts1) }
		if err := execDataQuery(dbCtx, newQC1, query1, fallback1, rs1); err != nil {
			switch {
			case errz.Has[*driver.NotExistError](err) && listed.left.absent(ctx):
				// For diffing, it's ok if an absent table is not found: it's
				// treated as empty. The query engine never invoked rs1.Open, so
				// signal end-of-data here, or the collation blocks forever.
				log.Debug("Diff: table not found", lga.Table, td1.String())
				rs1.signalNotExist()
				return
			case errors.Is(err, errz.ErrStop) || errz.IsContextStop(dbCtx):
				// This means we explicitly stopped the query, probably due to reaching
				// the diff stop-after limit.
				return
			}

			// The query failed, possibly before it executed. Record the error for
			// execAndSeal, and cancel the diff's other goroutines with it.
			err = wrapNotExist(ctx, err, td1, listed.left)
			queryErrs[0] = err
			cancelFn(err)
			if !errz.IsErrContext(err) {
				// No need to generate logs for context errors; the cause will be
				// logged elsewhere.
				log.Error("Error executing query", lga.Table, td1.String(), lga.Err, err)
			}
		}
	})

	wg.Go(func() {
		defer queries.Done()
		// Execute DB query2; records will be sent to rs2.recCh.
		newQC2 := func() *libsq.QueryContext { return newQC(txStmts2) }
		if err := execDataQuery(dbCtx, newQC2, query2, fallback2, rs2); err != nil {
			switch {
			case errz.Has[*driver.NotExistError](err) && listed.right.absent(ctx):
				// For diffing, it's ok if an absent table is not found: it's
				// treated as empty. The query engine never invoked rs2.Open, so
				// signal end-of-data here, or the collation blocks forever.
				log.Debug("Diff: table not found", lga.Table, td2.String())
				rs2.signalNotExist()
				return
			case errors.Is(err, errz.ErrStop) || errz.IsContextStop(dbCtx):
				// This means we explicitly stopped the query, probably due to
				// reaching the diff stop-after limit.
				return
			default:
			}

			err = wrapNotExist(ctx, err, td2, listed.right)
			queryErrs[1] = err
			cancelFn(err)
			if !errz.IsErrContext(err) {
				// No need to generate logs for context errors; the cause will be
				// logged elsewhere.
				log.Error("Error executing query", lga.Table, td2.String(), lga.Err, err)
			}
		}
	})

	// At this point, both of our DB query goroutines have kicked off. This next
	// goroutine collates the records from rs1 and rs2 into record.Pair instances,
	// and sends those pairs to recPairsCh. The pairs will be consumed by the diff
	// exec goroutine further below.
	//
	// If the tables share an eligible PK (pkColNames != nil), we align rows by
	// key via collateByKey; otherwise we fall back to the legacy positional zip
	// via collatePositional.
	wg.Go(func() {
		incr := func(n int64) { bar.Incr(int(n)) }
		if pkColNames != nil {
			// collateByKey owns cancellation: it sets the cause via cancelFn before
			// it closes recPairsCh, so the exec goroutine can never observe a clean
			// close (and Seal a nil error) while an error is still in flight.
			kc := keyCollation{
				rs1:        rs1,
				rs2:        rs2,
				pkColNames: pkColNames,
				recPairsCh: recPairsCh,
				cfg:        cfg,
				incr:       incr,
				dbCancel:   dbCancel,
				cancelFn:   cancelFn,
			}
			// collateByKey owns cancellation (it calls cancelFn before closing
			// recPairsCh), so we intentionally discard its error return here.
			_ = collateByKey(ctx, kc)
			return
		}
		collatePositional(ctx, rs1, rs2, recPairsCh, cfg, incr, dbCancel)
	})

	// This final goroutine is the main action.
	wg.Go(func() {
		defer bar.Stop() // Now is as good a time as any to cancel the progress bar.

		recDiffer := &recordDiffer{
			cfg:        cfg,
			td1:        td1,
			td2:        td2,
			pkColNames: pkColNames,
			cancelFn:   cancelFn,
			recMetaFn: func() (meta1, meta2 record.Meta) {
				return rs1.recMeta, rs2.recMeta
			},
			// Read only after recPairsCh is drained: signalNotExist sets
			// notExist before closing recCh, which happens-before the collation
			// closes recPairsCh.
			notExistFn: func() (notExist1, notExist2 bool) {
				return rs1.notExist, rs2.notExist
			},
			// A query can fail after the engine has closed its record channel,
			// and so after the collation has closed recPairsCh as if all the
			// rows had been read. So the diff isn't complete until both queries
			// have returned without error.
			queryErrFn: func() error {
				queries.Wait()
				return errz.Combine(queryErrs[0], queryErrs[1])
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

// wrapNotExist adds context to err, the error from the data query for td, if
// err is a not-found error. The query goroutines in [diffTableData] treat an
// absent table that isn't found as empty, so a not-found error that reaches
// this function is for a table that td's source metadata listed, or for a
// table whose source's table names couldn't be fetched (per side). In the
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

// errTableNoMeta returns the error for a table td whose table metadata wasn't
// found, given what td's source metadata says about the table (side). For a
// listed table, or a table whose source's table names couldn't be fetched,
// the table can't be treated as absent: an error is returned. For a table that
// is absent, nil is returned.
//
// The metadata cache reports a not-found error from reading a table's metadata
// as no metadata. That error isn't necessarily for the table itself: reading
// the metadata of a SQLite view whose underlying table was dropped fails as
// not found too.
func errTableNoMeta(ctx context.Context, td source.Table, side *sideListing) error {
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

// collatePositional zips rs1 and rs2 by ordinal index into record.Pair values,
// sending them to recPairsCh. This is the legacy alignment used when no usable
// PK is available. The --stop bookkeeping is shared with collateByKey via
// stopTracker. It closes recPairsCh on every return path except when ctx is
// canceled, in which case the exec goroutine observes the cancellation itself.
func collatePositional(ctx context.Context, rs1, rs2 *dbResults, recPairsCh chan<- record.Pair,
	cfg *Config, incr func(int64), dbCancel context.CancelCauseFunc,
) {
	var rec1, rec2 record.Record
	st := newStopTracker(cfg)

	for i := 0; ctx.Err() == nil; i++ {
		select {
		case <-ctx.Done():
			return
		case rec1 = <-rs1.recCh:
		}

		select {
		case <-ctx.Done():
			return
		case rec2 = <-rs2.recCh:
		}

		if rec1 == nil && rec2 == nil {
			// End of data
			close(recPairsCh)
			return
		}

		rp := record.NewPair(i, rec1, rec2)
		incr(1)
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
			dbCancel(errz.ErrStop) // Explicit stop: a difference was truncated.
			close(recPairsCh)
			return
		case stopUnchecked:
			dbCancel(errStopUnchecked) // Explicit stop: the look-ahead cap was reached.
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

// keyCollation bundles the wiring for collateByKey. It groups the inputs the
// key-merge collation needs (the two result streams, the PK column names, the
// output channel, config, and progress callback) together with the two cancel
// functions: dbCancel signals an explicit --stop to the DB queries, and cancelFn
// propagates a real error to the shared ctx so peer goroutines (and doc.Seal)
// observe the cause.
type keyCollation struct {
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
// engine invokes dbResults.Open on each side; collateByKey waits on both
// rs1.opened and rs2.opened before resolving.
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
func collateByKey(ctx context.Context, kc keyCollation) (err error) {
	// Set the cause before the channel close becomes visible to the reader. A
	// plain `defer close` would let the exec goroutine finish its range over the
	// closed channel and Seal(nil) while the cause is still nil, masking err.
	defer func() {
		if err != nil {
			kc.cancelFn(err)
		}
		close(kc.recPairsCh)
	}()

	// recMeta isn't populated until the query engine invokes dbResults.Open on
	// another goroutine. Wait for both sides before resolving the PK column
	// indexes. The close of each opened channel happens-before the corresponding
	// receive, so both recMetas are safe to read once we proceed.
	select {
	case <-ctx.Done():
		return errz.Err(context.Cause(ctx))
	case <-kc.rs1.opened:
	}
	select {
	case <-ctx.Done():
		return errz.Err(context.Cause(ctx))
	case <-kc.rs2.opened:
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

	st := newStopTracker(kc.cfg)
	err = mergeRecordsByKey(ctx, kc.rs1.recCh, kc.rs2.recCh, keyIdxs1, keyIdxs2, func(rp record.Pair) bool {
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

	// queryErrFn waits for the DB queries to return, and returns their error,
	// if any. If nil, the queries are assumed to have succeeded.
	queryErrFn func() error

	// cancelFn cancels the diff's peer goroutines with the cause when exec
	// fails. If nil, it's not called.
	cancelFn context.CancelCauseFunc

	td1, td2 source.Table

	// pkColNames holds the primary-key column names used for key-aware row
	// merging, as determined by pkMergeKey. A nil value means the diff fell back
	// to positional (ordinal) alignment because no usable integer PK was found.
	pkColNames []string

	// hadDiffs is set to true by exec the first time a differing hunk is
	// created. execAndSeal uses it to decide whether to emit the positional
	// fallback note.
	hadDiffs bool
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
		if hunk, err = doc.NewHunk(row - (len(hunkPairs) - 1)); err != nil {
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

	if err := rd.exec(ctx, recPairsCh, doc); err != nil {
		// Something bad happened; propagate err to the doc and bail.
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
		return
	}

	if rd.queryErrFn != nil {
		if err := rd.queryErrFn(); err != nil {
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
		if h, hErr := doc.NewHunk(0); hErr == nil {
			unchecked := errors.Is(context.Cause(dbCtx), errStopUnchecked)
			_, _ = io.WriteString(h, stopTrailer(rd.cfg.StopAfter, unchecked))
			h.Seal(nil, nil)
		}
	}

	// If there were differences and no usable primary key was found, note that
	// rows were aligned by position: an inserted or deleted row puts the rows
	// after it out of step, and the same rows in a different order don't line
	// up. If one side's table doesn't exist, every row is one-sided and nothing
	// can cascade, so the note is omitted.
	if rd.pkColNames == nil && rd.hadDiffs && !notExist1 && !notExist2 {
		if h, hErr := doc.NewHunk(0); hErr == nil {
			_, _ = io.WriteString(h, positionalNote)
			h.Seal(nil, nil)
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

// execDataQuery executes query, one side of a table-data diff, sending its
// records to rs. If fallback is non-empty, query orders the read for a stable
// order (see stableRead), and fallback is the same read without the order. If
// query then fails before any record was sent, execDataQuery logs a warning and
// executes fallback instead. That covers a column of a type that the
// dialect's StableRead.Unsortable doesn't know can't be ordered, such as a type
// added in a later ClickHouse release: the database rejects the ORDER BY before
// it returns any row. The fallback reads the rows in the order the database
// returns them, as a diff without a stable read did. If query failed for some
// other reason, fallback fails too, and its error is returned.
func execDataQuery(ctx context.Context, newQC func() *libsq.QueryContext,
	query, fallback string, rs *dbResults,
) error {
	err := libsq.ExecSLQ(ctx, newQC(), query, rs)
	switch {
	case err == nil,
		fallback == "",
		rs.isOpened(),
		errors.Is(err, errz.ErrStop),
		errz.IsContextStop(ctx),
		errz.IsErrContext(err),
		errz.Has[*driver.NotExistError](err):
		return err
	default:
	}

	lg.FromContext(ctx).Warn("Diff: ordered read of table failed; reading it unordered",
		lga.SLQ, query, lga.Err, err)
	return libsq.ExecSLQ(ctx, newQC(), fallback, rs)
}

// positionalNote is the trailer of a data diff whose rows were aligned by
// position, because the tables have no usable primary key. The rows of each
// table are read in an order that repeats from one read to the next (see
// stableRead), but rows are still paired by position: an insert or a delete
// shifts the rows after it, and two tables that store the same rows in a
// different order don't line up.
const positionalNote = "… (no usable primary key; rows aligned by position, " +
	"so an insert, a delete, or the same rows in a different order show as changes)\n"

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
// used to capture records returned from a query.
type dbResults struct {
	recCh chan record.Record
	errCh chan error

	// opened is closed by Open once recMeta has been set. The key-merge collation
	// path (collateByKey) must read recMeta to resolve the PK column indexes, but
	// recMeta isn't known until the query engine invokes Open, which happens on a
	// separate goroutine. Waiting on opened lets collateByKey read recMeta safely
	// (the close happens-before the receive). The positional path doesn't need
	// this because it reads recMeta lazily, long after Open, at hunk-write time.
	opened chan struct{}

	// recMeta is set by Open. It's a slice, so it's placed last to keep the
	// struct's pointer region compact (govet fieldalignment).
	recMeta record.Meta

	// openOnce guards the one-time close of opened (and, on the not-exist
	// path, of recCh): exactly one of Open or signalNotExist takes effect.
	openOnce sync.Once

	// notExist is set by signalNotExist, before opened is closed, when the
	// table doesn't exist. It's safe to read after receiving from opened.
	notExist bool
}

// signalNotExist marks rs's table as nonexistent and signals end-of-data, so
// that the table is treated as empty. It must be called instead of Open, which
// the query engine never invokes for a missing table: the engine only closes
// recCh after Open, so without this the collation would block forever waiting
// for records (or, on the key-aware path, for opened). If Open has already been
// invoked, signalNotExist is a no-op; the engine then owns recCh.
func (rs *dbResults) signalNotExist() {
	rs.openOnce.Do(func() {
		rs.notExist = true
		if rs.opened != nil {
			close(rs.opened)
		}
		close(rs.recCh)
	})
}

// isOpened reports whether the query engine has invoked Open, or
// signalNotExist has been called. Before then, no record has been sent on
// rs.recCh.
func (rs *dbResults) isOpened() bool {
	select {
	case <-rs.opened:
		return true
	default:
		return false
	}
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
