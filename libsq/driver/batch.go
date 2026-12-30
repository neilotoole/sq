package driver

import (
	"context"
	"log/slog"
	"sync"

	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// BatchInsert encapsulates inserting records to a db. The caller sends
// (munged) records on recCh; the record values should be munged via
// the Munge method prior to sending. Records are written to db in
// batches (the final batch may be smaller). The caller must close recCh
// to indicate that all records have been sent, or cancel the ctx passed
// to NewBatchInsert (or call Cancel) to stop the insertion goroutine. Any
// error is returned on errCh, including a panic: see RunBatchInsert. Processing
// is complete when errCh is closed: the caller must select on errCh.
type BatchInsert struct {
	// RecordCh is the channel that the caller sends records on. The
	// caller must close RecordCh when done.
	RecordCh chan<- []any

	// ErrCh returns any errors that occur during insert. ErrCh is
	// closed by BatchInsert when processing is complete.
	ErrCh <-chan error

	// written counts the rows inserted: see Written.
	written *atomic.Int64

	// acked counts the rows of the batches whose Exec succeeded. For a
	// BatchInsert from NewBatchInsert, it is written.
	acked *atomic.Int64

	// unconfirmed is the row count of a batch whose Exec panicked, or failed
	// with ExecErrUnconfirmed. For a BatchInsert from NewBatchInsert, it is the
	// counter set by WithUnconfirmed.
	unconfirmed *atomic.Int64

	// inFlight is true while a batch's Exec runs.
	inFlight *atomic.Bool

	mungeFn InsertMungeFunc

	// cancel cancels the insertion goroutine's ctx. It is nil for a
	// BatchInsert from NewBatchInsert.
	cancel context.CancelFunc

	// countsMu is held while a batch is added to both written and acked: see
	// Counts.
	countsMu sync.Mutex
}

// Counts returns what Written, Acknowledged and Unconfirmed do. If a batch ends
// during the call, it's either in both written and acked, or in neither. But
// unconfirmed may be from a moment earlier or later than those two. The values are
// final once ErrCh has returned an error or is closed.
func (bi *BatchInsert) Counts() (written, acked, unconfirmed int64) {
	unconfirmed = bi.unconfirmed.Load()
	if bi.acked == bi.written {
		written = bi.written.Load()
		return written, written, unconfirmed
	}

	bi.countsMu.Lock()
	defer bi.countsMu.Unlock()
	return bi.written.Load(), bi.acked.Load(), unconfirmed
}

// Written returns the number of records inserted (at the time of
// invocation). The value is final once ErrCh has returned an error or is
// closed.
//
// DefaultNewBatchInsert counts the affected rows that the driver reports,
// unless the driver's dialect sets dialect.Dialect.CountSubmittedRows, as a
// driver that reports a missing affected count as 0 does: then it counts the
// rows of each batch whose Exec succeeded.
func (bi *BatchInsert) Written() int64 {
	return bi.written.Load()
}

// Acknowledged returns the number of rows in the batches whose Exec
// succeeded (at the time of invocation). The value is final once ErrCh has
// returned an error or is closed. For a BatchInsert from NewBatchInsert,
// such as ClickHouse's, it is the same as Written.
func (bi *BatchInsert) Acknowledged() int64 {
	return bi.acked.Load()
}

// Unconfirmed returns the number of rows in the batch whose Exec panicked,
// or failed in a way that the driver classified as ExecErrUnconfirmed (see
// ExecErrClassifier): its rows may or may not have been written. It is 0 if
// no batch failed that way, and always 0 with full transactions. For a
// BatchInsert from NewBatchInsert, it is the counter set by WithUnconfirmed,
// or else 0. The value is final once ErrCh has returned an error or is closed.
func (bi *BatchInsert) Unconfirmed() int64 {
	return bi.unconfirmed.Load()
}

// addBatch counts a batch of rows whose Exec succeeded, of which the driver
// reported affected as inserted.
func (bi *BatchInsert) addBatch(rows, affected int64) {
	bi.countsMu.Lock()
	defer bi.countsMu.Unlock()
	bi.acked.Add(rows)
	bi.written.Add(affected)
}

// WithUnconfirmed sets the counter that Unconfirmed reports to unconfirmed,
// and returns bi. It is for a BatchInsert from NewBatchInsert, whose
// goroutine stores in unconfirmed the row count of a batch whose outcome is
// unknown, such as one whose send failed after its rows went out.
func (bi *BatchInsert) WithUnconfirmed(unconfirmed *atomic.Int64) *BatchInsert {
	bi.unconfirmed = unconfirmed
	return bi
}

// InFlight reports whether a batch's Exec is running. It is always false
// for a BatchInsert from NewBatchInsert.
func (bi *BatchInsert) InFlight() bool {
	return bi.inFlight.Load()
}

// Cancel stops the insertion goroutine, as canceling the ctx passed to
// DefaultNewBatchInsert does, without canceling that ctx. A running Exec is
// interrupted, and the error is returned on ErrCh. Cancel is a no-op for a
// BatchInsert from NewBatchInsert: cancel the ctx that its goroutine
// watches instead.
func (bi *BatchInsert) Cancel() {
	if bi.cancel != nil {
		bi.cancel()
	}
}

// Munge should be invoked on every record before sending
// on RecordCh.
func (bi *BatchInsert) Munge(rec []any) error {
	return bi.mungeFn(rec)
}

// NewBatchInsert is the low-level constructor for BatchInsert. It assembles
// a BatchInsert from pre-created channels, an atomic write counter, and a
// munge function. The caller is responsible for starting a goroutine that
// reads from recCh, writes errors to errCh, and closes errCh when done. The
// goroutine should do its work via RunBatchInsert, which also reports a panic.
//
// This constructor exists because BatchInsert has unexported fields (written,
// mungeFn) that external packages cannot set directly. Drivers that implement
// custom insertion logic (e.g. ClickHouse's native Batch API) use this
// constructor to wrap their own channel-based goroutine in a BatchInsert.
//
// For the standard multi-row INSERT approach, most drivers should instead
// delegate to DefaultNewBatchInsert, which creates the channels, starts the
// goroutine, and returns a ready-to-use BatchInsert.
//
// The returned BatchInsert doesn't see the goroutine's batches, so its
// Acknowledged method reports written, Unconfirmed is 0 unless the
// goroutine reports through a counter set by WithUnconfirmed, InFlight is
// always false, and Cancel is a no-op.
//
// See also: DefaultNewBatchInsert, SQLDriver.NewBatchInsert.
func NewBatchInsert(recCh chan<- []any, errCh <-chan error,
	written *atomic.Int64, mungeFn InsertMungeFunc,
) *BatchInsert {
	return &BatchInsert{
		RecordCh:    recCh,
		ErrCh:       errCh,
		written:     written,
		acked:       written,
		unconfirmed: atomic.NewInt64(0),
		inFlight:    atomic.NewBool(false),
		mungeFn:     mungeFn,
	}
}

// RunBatchInsert does the work of a BatchInsert's goroutine. It calls insert,
// which writes the records, and then cleanup, if non-nil, which releases what
// insert used. It sends at most one error on errCh, which must have room for it,
// and closes errCh once both have returned. The error is the first one. If cleanup
// fails too, that error is only logged, unless it's the only one that's from a
// panic. Then the error sent contains both.
//
// If either func panics, that's an error too, which contains an
// *errz.PanicError. If errCh were closed without the error, the writer would take
// it that every record was inserted, and commit. For the same reason, it's the same
// kind of error if either func calls runtime.Goexit.
//
// After a panic in insert, the database driver may be in a bad state, in which
// cleanup never returns. So RunBatchInsert sends that error before it calls
// cleanup, and whoever receives an *errz.PanicError must not wait forever for errCh
// to close. Until it does close, the inserter may still be using the connection.
// Once an error has been sent, insert has returned, so its counts are final.
//
// RunBatchInsert can't recover a panic on another goroutine that insert starts.
// The insert func must do that itself, with errz.Guard. If its counts depend on
// whether a statement was executing, it must guard that statement too.
func RunBatchInsert(log *slog.Logger, errCh chan<- error, insert, cleanup func() error) {
	var err error
	var sent, inserted, finished bool
	send := func(err error) {
		if err != nil && !sent {
			sent = true
			errCh <- err
		}
	}
	defer close(errCh) // On its own, in case cleanup calls runtime.Goexit below.
	defer func() {
		if finished {
			return
		}
		// Something called runtime.Goexit, which runs only the deferred funcs.
		send(errz.Combine(err, errz.NewPanicError("batch insert: did not finish")))
		if !inserted && cleanup != nil {
			lg.WarnIfError(log, lgm.CloseDBStmt, errz.Guard(log, "batch insert: clean up", cleanup))
		}
	}()

	err = errz.Guard(log, "batch insert", insert)
	inserted = true
	if errz.Has[*errz.PanicError](err) {
		send(err)
	}

	if cleanup != nil {
		cleanupErr := errz.Guard(log, "batch insert: clean up", cleanup)
		switch {
		case err == nil:
			err = cleanupErr
		case !sent && errz.Has[*errz.PanicError](cleanupErr):
			err = errz.Combine(err, cleanupErr)
		default:
			// The first error is the primary concern.
			lg.WarnIfError(log, lgm.CloseDBStmt, cleanupErr)
		}
	}
	send(err)
	finished = true
}

// BatchByteLimiter is implemented by a SQLDriver whose server caps the combined
// size of a statement's bound parameters. DefaultNewBatchInsert honors it.
type BatchByteLimiter interface {
	// MaxBatchParamBytes returns the budget for one statement's parameters.
	MaxBatchParamBytes() int64

	// ParamSize returns the size the server counts for value v bound to
	// destination column colIdx (after the driver's own conversion).
	ParamSize(colIdx int, v any) int64
}

// paramBudget tracks the size of a batch's pending rows, as counted by a
// BatchByteLimiter, against its MaxBatchParamBytes.
type paramBudget struct {
	limiter BatchByteLimiter
	max     int64
	pending int64
}

// newParamBudget returns the paramBudget of drvr, or nil if drvr doesn't
// implement BatchByteLimiter.
func newParamBudget(drvr SQLDriver) *paramBudget {
	l, ok := drvr.(BatchByteLimiter)
	if !ok {
		return nil
	}
	return &paramBudget{limiter: l, max: l.MaxBatchParamBytes()}
}

// add adds the size of row rec to the pending rows. If rec alone exceeds
// the budget, add returns oversize true and adds nothing. If the pending
// rows and rec together would exceed it, add returns flush true: the
// pending rows go as a batch before rec, which starts the next batch.
func (b *paramBudget) add(rec []any) (flush, oversize bool) {
	var size int64
	for i, v := range rec {
		size += b.limiter.ParamSize(i, v)
	}
	switch {
	case size > b.max:
		return false, true
	case b.pending+size > b.max:
		b.pending = size
		return true, false
	default:
		b.pending += size
		return false, false
	}
}

// reset empties the pending rows. It is a no-op on a nil b.
func (b *paramBudget) reset() {
	if b != nil {
		b.pending = 0
	}
}

// insertStmts holds the insert statements of a DefaultNewBatchInsert, by
// row count, prepared on demand: the statement for the full batch size, and
// at most one other, the most recent.
type insertStmts struct {
	byRows  map[int]*StmtExecer
	prepare func(numRows int) (*StmtExecer, error)

	// order holds the row counts of byRows, in the order prepared.
	order []int

	// fullRows is the full batch size.
	fullRows int
}

// has reports whether s holds the statement for numRows rows.
func (s *insertStmts) has(numRows int) bool {
	_, ok := s.byRows[numRows]
	return ok
}

// get returns the statement for numRows rows, preparing it if s doesn't
// hold it. Before it prepares a statement for other than the full batch
// size, it closes the one other statement that s holds, if any.
func (s *insertStmts) get(numRows int) (*StmtExecer, error) {
	if x, ok := s.byRows[numRows]; ok {
		return x, nil
	}
	if numRows != s.fullRows {
		for i, n := range s.order {
			if n == s.fullRows {
				continue
			}
			closeErr := errz.Err(s.byRows[n].Close())
			delete(s.byRows, n)
			s.order = append(s.order[:i], s.order[i+1:]...)
			if closeErr != nil {
				return nil, closeErr
			}
			break
		}
	}
	x, err := s.prepare(numRows)
	if err != nil {
		return nil, err
	}
	s.byRows[numRows] = x
	s.order = append(s.order, numRows)
	return x, nil
}

// closeAll closes the statements of s in the order prepared, and removes
// them. It returns the first error, and logs any other.
func (s *insertStmts) closeAll(log *slog.Logger) error {
	var firstErr error
	for _, n := range s.order {
		err := errz.Err(s.byRows[n].Close())
		if firstErr == nil {
			firstErr = err
		} else {
			lg.WarnIfError(log, lgm.CloseDBStmt, err)
		}
		delete(s.byRows, n)
	}
	s.order = nil
	return firstErr
}

// DefaultNewBatchInsert returns a new BatchInsert instance using the standard
// multi-row INSERT approach. It creates channels, prepares the INSERT
// statement via drvr.PrepareInsertStmt, and starts an internal goroutine
// that accumulates records into batches and executes them. The returned
// BatchInsert's internal goroutine is already running.
//
// Most SQL drivers (Postgres, MySQL, SQLite, SQL Server) delegate their
// SQLDriver.NewBatchInsert method to this function. Drivers that require
// custom insertion logic (e.g. ClickHouse) implement their own method
// and use the lower-level NewBatchInsert constructor instead.
//
// Note that the db arg must guarantee a single connection: that is,
// it must be a sql.Conn or sql.Tx. Otherwise, an error is returned.
//
// A batch holds at most dialect.Dialect.MaxBatchValues values. If drvr
// implements BatchByteLimiter, a batch is also kept within its
// MaxBatchParamBytes: the pending rows are executed as a batch before a row
// that would push them over it, with a statement prepared for that row
// count (the inserter keeps the full-size statement and the most recent
// other one, so consecutive batches of one row count share it). A row
// that alone exceeds the budget fails the insert before submission, without
// executing the pending rows.
//
// The goroutine runs with a child of ctx, which the BatchInsert's Cancel
// method cancels. For a destination without real transactions (see
// dialect.Dialect.TxSupport), the error of a failed batch's Exec is
// classified, as submitted, with the driver's ExecErrClassifier if drvr
// implements ExecErrClassifierProvider, or else with
// DefaultExecErrClassifier. See BatchInsert.Unconfirmed. A failure before
// Exec, such as preparing a batch's statement or a row over the
// BatchByteLimiter budget, writes none of the batch's rows, and isn't
// classified. A panic in Exec is always ExecErrUnconfirmed.
//
// See also: NewBatchInsert, SQLDriver.NewBatchInsert.
//
//nolint:gocognit
func DefaultNewBatchInsert(ctx context.Context, msg string, drvr SQLDriver, db sqlz.DB,
	destTbl string, destColNames []string,
) (*BatchInsert, error) {
	log := lg.FromContext(ctx)

	if err := sqlz.RequireSingleConn(db); err != nil {
		return nil, err
	}

	// Without real transactions, a batch that fails is classified. A
	// successful batch counts its rows, not the driver's affected count, only
	// if the dialect says so.
	noTx := drvr.Dialect().TxSupport != dialect.TxFull
	countSubmitted := drvr.Dialect().CountSubmittedRows
	classify := ExecErrClassifierFor(drvr)

	// If budget is non-nil, batches are also split by parameter size.
	budget := newParamBudget(drvr)

	// Compute the max rows per batch from the driver's MaxBatchValues limit
	// (total placeholder count) divided by the number of columns via floor
	// division. For example, with MaxBatchValues=1000 and 4 columns,
	// batchSize is 250. Floor division ensures the total placeholder count
	// (batchSize * cols) never exceeds MaxBatchValues.
	batchSize := drvr.Dialect().MaxBatchValues / len(destColNames)
	if batchSize == 0 {
		batchSize = 1
	}

	pbar := progress.FromContext(ctx).NewUnitCounter(msg, "rec")

	recCh := make(chan []any, batchSize*8)
	errCh := make(chan error, 1)
	rowLen := len(destColNames)

	ctx, cancel := context.WithCancel(ctx)
	inserter, err := drvr.PrepareInsertStmt(ctx, db, destTbl, destColNames, batchSize)
	if err != nil {
		cancel()
		return nil, err
	}

	stmts := &insertStmts{
		byRows:   map[int]*StmtExecer{batchSize: inserter},
		order:    []int{batchSize},
		fullRows: batchSize,
		prepare: func(numRows int) (*StmtExecer, error) {
			return drvr.PrepareInsertStmt(ctx, db, destTbl, destColNames, numRows)
		},
	}

	bi := &BatchInsert{
		RecordCh:    recCh,
		ErrCh:       errCh,
		written:     atomic.NewInt64(0),
		acked:       atomic.NewInt64(0),
		unconfirmed: atomic.NewInt64(0),
		inFlight:    atomic.NewBool(false),
		mungeFn:     inserter.mungeFn,
		cancel:      cancel,
	}

	// execBatch executes the batch in vals with the statement for its row
	// count, and records the outcome in bi.
	execBatch := func(vals []any) error {
		stmt, prepErr := stmts.get(len(vals) / rowLen)
		if prepErr != nil {
			return prepErr
		}

		rows := int64(len(vals) / rowLen)
		unconfirmed := noTx
		defer func() { // Deferred in case Exec calls runtime.Goexit.
			if unconfirmed {
				bi.unconfirmed.Store(rows)
			}
		}()

		var affected int64
		execErr := errz.Guard(log, "batch insert", func() (err error) {
			bi.inFlight.Store(true)
			defer bi.inFlight.Store(false)
			affected, err = stmt.Exec(ctx, vals...)
			return err
		})
		if execErr != nil {
			unconfirmed = noTx &&
				(errz.Has[*errz.PanicError](execErr) || classify(execErr, true) == ExecErrUnconfirmed)
			return execErr
		}

		unconfirmed = false
		if countSubmitted {
			affected = rows
		}
		affected = max(affected, 0)
		bi.addBatch(rows, affected)
		pbar.Incr(int(affected))
		debugz.DebugSleep(ctx)
		return nil
	}

	insert := func() error {
		defer pbar.Stop()

		// vals holds rows of values as a single slice. That is, vals is
		// a bunch of record fields appended to one big slice to pass
		// as args to the INSERT statement
		vals := make([]any, 0, rowLen*batchSize)

		var rec []any
		rowNum := 0 // The 1-based number of the latest row received.

		for {
			rec = nil //nolint:wastedassign

			select {
			case <-ctx.Done():
				return ctx.Err()
			case rec = <-recCh:
			}

			if rec != nil {
				if len(rec) != rowLen {
					return errz.Errorf("batch insert: record should have %d values but found %d", rowLen, len(rec))
				}
				rowNum++

				if budget != nil {
					flush, oversize := budget.add(rec)
					if oversize {
						return errz.Errorf("row %d exceeds the server's parameter size limit", rowNum)
					}
					if flush {
						if err := execBatch(vals); err != nil {
							return err
						}
						vals = vals[0:0]
					}
				}

				vals = append(vals, rec...)
			}

			if len(vals) == 0 {
				// Nothing to do here, we're done
				return nil
			}

			if len(vals)/rowLen == batchSize { // We've got a full batch to send
				if err := execBatch(vals); err != nil {
					return err
				}

				if rec == nil {
					// recCh is closed (coincidentally exactly on the
					// batch size), so we're successfully done.
					return nil
				}

				// reset vals for the next batch
				vals = vals[0:0]
				budget.reset()
				continue
			}

			if rec != nil {
				// recCh is not closed, so we loop to accumulate more records
				continue
			}

			// If we get this far, it means that rec is nil (indicating
			// no more records), but the number of remaining records
			// to write is less than batchSize. Unless a statement for
			// that row count is already prepared, we close the existing
			// statements, and prepare one for the remaining records.
			if !stmts.has(len(vals) / rowLen) {
				if err := stmts.closeAll(log); err != nil {
					return err
				}
			}

			// We're done
			return execBatch(vals)
		}
	}

	cleanup := func() error {
		err := stmts.closeAll(log)
		cancel() // Release the child ctx.
		return err
	}

	go func() {
		defer cancel() // In case cleanup doesn't finish.
		RunBatchInsert(log, errCh, insert, cleanup)
	}()

	return bi, nil
}
