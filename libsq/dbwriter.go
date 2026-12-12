package libsq

import (
	"context"
	"database/sql"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// MsgIngestRecords is the typical message used with libsq.NewDBWriter
// to indicate that records are being ingested.
const MsgIngestRecords = "Ingesting records"

// DBWriter implements RecordWriter, writing
// records to a database table.
type DBWriter struct {
	msg      string
	wg       *sync.WaitGroup
	cancelFn context.CancelFunc

	// openDest returns the destination grip. Open calls it, and sets
	// destGrip from it.
	openDest func(ctx context.Context) (driver.Grip, error)
	destGrip driver.Grip
	destTbl  string
	recordCh chan record.Record
	bi       *driver.BatchInsert
	errCh    chan error
	errs     []error

	// preWriteHook, when non-nil, is invoked by the Open method before any
	// records are written. This is useful when the recMeta or tx are
	// needed to perform actions before insertion, such as creating
	// the dest table on the fly.
	preWriteHooks []DBWriterPreWriteHook
}

// DBWriterPreWriteHook is a function that is invoked before DBWriter
// begins writing.
type DBWriterPreWriteHook func(ctx context.Context, recMeta record.Meta, destGrip driver.Grip, tx sqlz.DB) error

// DBWriterCreateTableIfNotExistsHook returns a hook that
// creates destTblName if it does not exist.
func DBWriterCreateTableIfNotExistsHook(destTblName string) DBWriterPreWriteHook {
	return func(ctx context.Context, recMeta record.Meta, destGrip driver.Grip, tx sqlz.DB) error {
		db, err := destGrip.DB(ctx)
		if err != nil {
			return err
		}
		tblExists, err := destGrip.SQLDriver().TableExists(ctx, db, destTblName)
		if err != nil {
			return errz.Err(err)
		}

		if tblExists {
			return nil
		}

		destColNames := recMeta.Names()
		destColKinds := recMeta.Kinds()
		destTblDef := schema.NewTable(destTblName, destColNames, destColKinds)

		err = destGrip.SQLDriver().CreateTable(ctx, tx, destTblDef)
		if err != nil {
			return errz.Wrapf(err, "failed to create dest table %s.%s", destGrip.Source().Handle, destTblName)
		}

		return nil
	}
}

// NewDBWriter returns a new writer than implements RecordWriter.
// The writer writes records from recordCh to destTbl
// in destGrip. The recChSize param controls the size of recordCh
// returned by the writer's Open method.
//
// See also: NewLazyDBWriter.
func NewDBWriter(msg string, destGrip driver.Grip, destTbl string, recChSize int,
	preWriteHooks ...DBWriterPreWriteHook,
) *DBWriter {
	openDest := func(context.Context) (driver.Grip, error) { return destGrip, nil }
	return NewLazyDBWriter(msg, openDest, destTbl, recChSize, preWriteHooks...)
}

// NewLazyDBWriter is like NewDBWriter, but instead of an open destination
// grip, it takes openDest, which the writer's Open method calls to get the
// grip. If openDest returns neither a grip nor an error, Open returns an
// error. QuerySQL calls Open only once it has scanned the query's first row
// (or found that there are no rows) without error, so a query that fails
// before then doesn't open the destination. Opening a SQLite destination
// whose file doesn't exist creates the file, so this keeps most failed inserts from
// leaving an empty database file behind (gh1599). A query that fails on a
// later row fails after Open, so the file is still created then (gh1607).
func NewLazyDBWriter(msg string, openDest func(ctx context.Context) (driver.Grip, error),
	destTbl string, recChSize int, preWriteHooks ...DBWriterPreWriteHook,
) *DBWriter {
	return &DBWriter{
		msg:           msg,
		openDest:      openDest,
		destTbl:       destTbl,
		recordCh:      make(chan record.Record, recChSize),
		errCh:         make(chan error, 3),
		wg:            &sync.WaitGroup{},
		preWriteHooks: preWriteHooks,
	}

	// Note: at most 2 errs are sent on errCh. Frequently only one err
	// is sent, but a rollback sends its cause err followed by any
	// rollback err, e.g. when ctx is done, we send ctx.Err, then the
	// rollback err. errCh has size 3 to leave a spare slot: a send to
	// a full errCh blocks if nothing is reading it.
}

// Open implements RecordWriter.
func (w *DBWriter) Open(ctx context.Context, cancelFn context.CancelFunc, recMeta record.Meta) (
	chan<- record.Record, <-chan error, error,
) {
	w.cancelFn = cancelFn

	var err error
	if w.destGrip, err = w.openDest(ctx); err != nil {
		return nil, nil, err
	}
	if w.destGrip == nil {
		return nil, nil, errz.Errorf("%s: no destination grip for table %s", w.msg, w.destTbl)
	}

	db, err := w.destGrip.DB(ctx)
	if err != nil {
		return nil, nil, err
	}

	// The tx must end, and its connection be back in the pool, before Wait
	// returns: a caller may close the DB and delete its file next, which on
	// Windows fails while the file is still open (gh1463).
	//
	// So the tx is begun with a non-cancelable ctx, and the goroutine below is
	// the only thing that ends it. With a cancelable ctx, database/sql's own
	// Tx.awaitDone goroutine also rolls back the tx when ctx is canceled,
	// racing our rollback. When it wins, our tx.Rollback returns ErrTxDone at
	// once, while that goroutine still holds (and then closes) the connection.
	//
	// Cancellation is still honored. The connection is acquired with ctx, so
	// waiting for a pooled connection can be canceled. After that, the
	// goroutine below watches ctx and rolls back, it checks ctx again before
	// committing, and the inserts execute with ctx. The one step that ctx
	// cannot interrupt is the driver's BEGIN itself.
	//
	// The tx runs on a dedicated conn so that the goroutine can close the
	// conn, returning it to the pool, before it signals Wait.
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, nil, errz.Wrapf(err, "failed to get connection for %s.%s", w.destGrip.Source().Handle, w.destTbl)
	}

	// REVISIT: tx could potentially be passed to NewDBWriter?
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseConn, conn)
		return nil, nil, errz.Wrapf(err, "failed to open tx for %s.%s", w.destGrip.Source().Handle, w.destTbl)
	}

	for _, hook := range w.preWriteHooks {
		err = hook(ctx, recMeta, w.destGrip, tx)
		if err != nil {
			w.rollback(ctx, tx, err)
			lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseConn, conn)
			return nil, nil, err
		}
	}

	w.bi, err = w.destGrip.SQLDriver().NewBatchInsert(
		ctx,
		w.msg,
		tx,
		w.destGrip.Source(),
		w.destTbl,
		recMeta.Names(),
	)
	if err != nil {
		w.rollback(ctx, tx, err)
		lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseConn, conn)
		return nil, nil, err
	}

	w.wg.Add(1)
	go func() {
		defer func() {
			// When the inserter goroutine finishes, the tx has been committed
			// or rolled back. Then:
			// - we return conn to the pool
			// - we close errCh (indicates that the DBWriter is done)
			// - and mark wg as done, which the Wait method depends upon.
			lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseConn, conn)
			close(w.errCh)
			w.wg.Done()
		}()

		for {
			select {
			case <-ctx.Done():
				// ctx is done (e.g. cancelled), so we're going to rollback.
				w.rollback(ctx, tx, ctx.Err())
				return

			case err = <-w.bi.ErrCh:
				// The batch inserter stops before its RecordCh is closed only
				// if an insert fails, e.g. on a constraint violation, or ctx is
				// done. Without this case, a failure isn't seen until the next
				// record arrives, and the source query may never produce one
				// (gh1841).
				if err == nil {
					err = errz.Errorf("%s: batch insert to %s stopped early", w.msg, w.destTbl)
				}
				w.fail(ctx, tx, err)
				return

			case rec := <-w.recordCh:
				if rec == nil {
					// No more results on recordCh, it has been closed.

					// A closed recordCh alone is ambiguous: QuerySQL closes it
					// (via defer) on both success and failure, and on failure it
					// cancels ctx *before* the close. So if ctx is cancelled here,
					// the source read failed (or was cancelled); roll back rather
					// than committing a partially-written table. Checking ctx.Err
					// makes commit-vs-rollback deterministic even when this
					// select picks recordCh over the ctx.Done case above (gh1017).
					if ctxErr := ctx.Err(); ctxErr != nil {
						w.rollback(ctx, tx, ctxErr)
						return
					}

					// It's time to commit the tx.
					// Note that Commit automatically closes any stmts
					// that were prepared by tx.

					// Tell batch inserter that we're done sending records
					close(w.bi.RecordCh)

					err = <-w.bi.ErrCh // Wait for batch inserter to complete
					if err != nil {
						// rollback logs err and adds it to w.errs.
						w.rollback(ctx, tx, err)
						return
					}

					// The tx ctx can't be canceled (see above), so tx.Commit
					// won't refuse on ctx's behalf. Check ctx here so that a
					// cancel that arrived while the final batch was written
					// still rolls back.
					if ctxErr := ctx.Err(); ctxErr != nil {
						w.rollback(ctx, tx, ctxErr)
						return
					}

					commitErr := errz.Err(tx.Commit())
					if commitErr != nil {
						lg.FromContext(ctx).Error(commitErr.Error())
						w.addErrs(commitErr)
					} else {
						lg.FromContext(ctx).Debug("Tx commit success",
							lga.Target, source.Target(w.destGrip.Source(), w.destTbl))
					}

					return
				}

				// rec is not nil, therefore we write it to the db
				err = w.doInsert(ctx, rec)
				if err != nil {
					w.fail(ctx, tx, err)
					return
				}

				// Otherwise, we successfully wrote rec to tx.
				// Therefore continue to wait/select for the next
				// element on recordCh (or for recordCh to close)
				// or for ctx.Done indicating timeout or cancel etc.
			}
		}
	}()

	return w.recordCh, w.errCh, nil
}

// Wait implements RecordWriter.
func (w *DBWriter) Wait() (written int64, err error) {
	w.wg.Wait()
	if w.cancelFn != nil {
		w.cancelFn()
	}

	if w.bi != nil {
		written = w.bi.Written()
	}

	return written, errz.Combine(w.errs...)
}

// addErrs handles any non-nil err in errs by appending it to w.errs
// and sending it on w.errCh.
func (w *DBWriter) addErrs(errs ...error) {
	for _, err := range errs {
		if err != nil {
			w.errs = append(w.errs, err)
			w.errCh <- err
		}
	}
}

// fail handles err, an insert error: it reports err, cancels the source query
// that feeds w via the cancelFn passed to Open, and then rolls back tx. The
// query may be blocked waiting for its next row, and so wouldn't otherwise
// see err until that row arrives, if ever (gh1841).
//
// err is sent on errCh before the cancel, so that QuerySQL reports err rather
// than the cancellation. Other code that sends records to w should report
// Wait's error in place of a cancellation, via PreferWriterErr. The rollback
// comes last: it waits for any insert statement that is still running, and
// the cancel stops that statement too.
func (w *DBWriter) fail(ctx context.Context, tx *sql.Tx, err error) {
	w.logRollback(ctx, err)
	w.addErrs(err)

	if w.cancelFn != nil {
		w.cancelFn()
	}

	w.addErrs(w.rollbackTx(ctx, tx))
}

// rollback rolls back tx, and then reports causeErrs, of which there's at
// least one, and any rollback error. Note that rollback or commit of the tx
// will close each of the tx's prepared statements, so we don't need to close
// those manually.
func (w *DBWriter) rollback(ctx context.Context, tx *sql.Tx, causeErrs ...error) {
	w.logRollback(ctx, causeErrs[0])
	rollbackErr := w.rollbackTx(ctx, tx)
	w.addErrs(causeErrs...)
	w.addErrs(rollbackErr)
}

// logRollback logs that the insert failed with cause, and that the tx will be
// rolled back.
func (w *DBWriter) logRollback(ctx context.Context, cause error) {
	lg.FromContext(ctx).Error("failed to insert data: tx will rollback",
		lga.Target, w.destGrip.Source().Handle+"."+w.destTbl,
		lga.Err, cause)
}

// rollbackTx rolls back tx, and returns any error, which it also logs.
func (w *DBWriter) rollbackTx(ctx context.Context, tx *sql.Tx) error {
	rollbackErr := errz.Err(tx.Rollback())
	lg.WarnIfError(lg.FromContext(ctx), lgm.TxRollback, rollbackErr)
	return rollbackErr
}

func (w *DBWriter) doInsert(ctx context.Context, rec record.Record) error {
	err := w.bi.Munge(rec)
	if err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err = <-w.bi.ErrCh:
		return err
	case w.bi.RecordCh <- rec:
		return nil
	}
}
