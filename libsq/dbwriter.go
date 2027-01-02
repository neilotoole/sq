package libsq

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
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

	// destSrc and destDrvr are the destination's source and driver. Open
	// checks destDrvr's metadata before it calls openDest.
	destSrc  *source.Source
	destDrvr driver.Driver

	// openDest returns the destination grip. Open calls it, and sets
	// destGrip from it. It may be called more than once, because
	// checkConnLimit can call it too, and must return the same grip each time.
	openDest func(ctx context.Context) (driver.Grip, error)
	destGrip driver.Grip
	destTbl  string
	recordCh chan record.Record
	bi       *driver.BatchInsert

	// dateCols are the indexes of the columns to apply mungeDates to.
	dateCols []int

	ingest *ingestState
	errCh  chan error

	// querySrc is the source of the database that the query whose records are
	// written runs against, or nil if not known. QuerySQL sets it, via
	// setQuery, before it calls Open.
	querySrc *source.Source

	// conn is the destination connection that the writer writes through
	// when the destination has no real transactions (see
	// dialect.Dialect.TxSupport). It is nil on the tx path, and after
	// releaseConn.
	conn *sql.Conn

	// biCancel stops the batch inserter. For ingest the same context spans
	// every replacement batch.
	biCancel context.CancelFunc

	// lateCounts are the counts of bi if it didn't stop in time after a panic: see
	// leaveInserter.
	lateCounts *insertCounts

	// overdue is non-nil if a step that ends the write didn't return in time: see
	// cleanUp and leaveInserter. It's closed once that step, and any later one given
	// to cleanUp, has returned.
	overdue <-chan struct{}

	errs []error

	// preWriteHooks are run by the Open method before any records are
	// written. This is useful when the recMeta or tx are needed to perform
	// actions before insertion, such as creating the dest table on the fly.
	preWriteHooks []DBWriterPreWriteHook

	// mayHaveCreated is set when a pre-write hook reports that it created,
	// or may have created, the destination table.
	mayHaveCreated bool

	// txEnding is set when the tx's Commit or Rollback is called, and txEnded
	// when it returns. If the database driver panics in between, database/sql
	// never releases the tx's hold on its connection: see closeTxConn. Only a
	// step of cleanUp may use txEnded.
	txEnding bool
	txEnded  bool

	// biDone is set when bi sends an error, or closes its ErrCh. Its counts are
	// then final.
	biDone bool

	// panicked is set if a panic failed the write: see checkPanic. Then the
	// steps that end the write take at most panicWait each: see cleanUp.
	panicked bool

	// sent is the number of records sent to bi. Only ingest replaces bi, and then
	// it's reset.
	sent int64

	// panicWait is defaultPanicWait, except in tests.
	panicWait time.Duration
}

// defaultPanicWait is how long DBWriter waits, after a panic, for each step that
// ends the write: for the batch inserter to stop, the tx to roll back, and the
// connection to close. If the database driver panics while it executes a
// statement, database/sql may never release its lock on the connection, and then
// the calls that need it never return. Without a panic there's no limit, because
// a rollback can properly take a long time, such as when it waits for a statement
// that's still running.
const defaultPanicWait = 5 * time.Second

// DBWriterPreWriteHook is invoked before DBWriter begins writing.
type DBWriterPreWriteHook struct {
	// Check, if non-nil, reports whether Write is needed. It runs on conn, the
	// writer's own connection, before the writer begins its tx. It must not
	// use the pool, whose only connection the writer may hold, as with
	// conn.max-open=1. Nor could the check run in the tx: on SQLite, if the
	// location has _txlock=deferred, a tx that starts with a read and then
	// writes fails at once if another process is writing, instead of waiting
	// for the busy timeout. So, if the writer uses
	// a tx, every hook's Check runs before any hook's Write.
	Check func(ctx context.Context, destGrip driver.Grip, conn sqlz.DB) (needed bool, err error)

	// Write, if non-nil, does the hook's work. Arg tx is the writer's tx or, for a
	// destination without real transactions (see dialect.Dialect.TxSupport), the
	// connection that the writer writes through.
	//
	// Write returns created true if it ran a statement that created, or may
	// have created, the destination table, even if it then returns an error.
	// Without real transactions, nothing rolls back such a table, so DBWriter's
	// error for a failed write says that the table may have been created.
	Write func(ctx context.Context, recMeta record.Meta, destGrip driver.Grip,
		tx sqlz.DB) (created bool, err error)
}

// DBWriterCreateTableIfNotExistsHook returns a hook that
// creates destTblName if it does not exist.
func DBWriterCreateTableIfNotExistsHook(destTblName string) DBWriterPreWriteHook {
	check := func(ctx context.Context, destGrip driver.Grip, conn sqlz.DB) (bool, error) {
		exists, err := destGrip.SQLDriver().TableExists(ctx, conn, destTblName)
		if err != nil {
			return false, errz.Err(err)
		}
		return !exists, nil
	}

	write := func(ctx context.Context, recMeta record.Meta, destGrip driver.Grip, tx sqlz.DB) (bool, error) {
		destTblDef := schema.NewTable(destTblName, writerColNames(recMeta), recMeta.Kinds())

		// A failed create may still have created the table, e.g. when the
		// statement's status is lost. It didn't if the driver's classifier
		// reports that the server rejected the statement, or that it failed
		// before it was sent.
		err := destGrip.SQLDriver().CreateTable(ctx, tx, destTblDef)
		if err != nil {
			class := driver.ExecErrClassifierFor(destGrip.SQLDriver())(err, true)
			created := class != driver.ExecErrRejected && class != driver.ExecErrLocal
			return created, errz.Wrapf(err, "failed to create dest table %s.%s", destGrip.Source().Handle, destTblName)
		}

		return true, nil
	}

	return DBWriterPreWriteHook{Check: check, Write: write}
}

// needed reports whether h.Write must run. Arg conn is the writer's
// connection, with no tx begun.
func (h DBWriterPreWriteHook) needed(ctx context.Context, destGrip driver.Grip, conn sqlz.DB) (bool, error) {
	if h.Check != nil {
		if ok, err := h.Check(ctx, destGrip, conn); err != nil || !ok {
			return false, err
		}
	}
	return h.Write != nil, nil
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
	return NewLazyDBWriter(msg, destGrip.Source(), destGrip.SQLDriver(), openDest, destTbl, recChSize,
		preWriteHooks...)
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
//
// QuerySQL also calls openDest before the query runs, if the query is against
// destSrc too, and its pool is limited to one connection (see checkConnLimit).
// So openDest must return the same grip each time.
//
// destSrc is the destination source, and destDrvr its driver. If destDrvr
// is read-only (driver.Metadata.ReadOnly), Open refuses the destination
// before it calls openDest, so nothing connects to the destination.
func NewLazyDBWriter(msg string, destSrc *source.Source, destDrvr driver.Driver,
	openDest func(ctx context.Context) (driver.Grip, error),
	destTbl string, recChSize int, preWriteHooks ...DBWriterPreWriteHook,
) *DBWriter {
	return &DBWriter{
		msg:           msg,
		destSrc:       destSrc,
		destDrvr:      destDrvr,
		openDest:      openDest,
		destTbl:       destTbl,
		recordCh:      make(chan record.Record, recChSize),
		errCh:         make(chan error, 4),
		wg:            &sync.WaitGroup{},
		preWriteHooks: preWriteHooks,
		panicWait:     defaultPanicWait,
	}

	// Note: at most 3 errs are sent on errCh. Frequently only one err
	// is sent, but a rollback sends its cause err followed by any
	// rollback err, e.g. when ctx is done, we send ctx.Err, then the
	// rollback err. If the batch inserter panicked too, or if its insert may
	// have been saved, that err goes in between: see stopInserter. errCh has
	// size 4 to leave a spare slot: a send to
	// a full errCh blocks if nothing is reading it. Without real
	// transactions, a failed write sends one err (see endFailure).
}

// checkConnLimit returns an error if recw is a DBWriter, and it and the query to
// be run against queryGrip need two connections from a pool limited to one. The
// query holds its connection until its last row is read, and the writer needs
// another before it can accept a row, so the write would wait forever. The
// query must not have started: it could change data, as "DELETE ... RETURNING"
// does.
//
// The query and the writer can share a pool only if they use the same source. See
// driver.Grips.Open, which returns one grip for a given handle, catalog, schema
// and access mode. A query that joins sources runs against the join DB instead.
func checkConnLimit(ctx context.Context, queryGrip driver.Grip, recw RecordWriter) error {
	w, ok := recw.(*DBWriter)
	if !ok {
		return nil
	}

	src := queryGrip.Source()
	if src.Handle != w.destSrc.Handle || src.Catalog != w.destSrc.Catalog || src.Schema != w.destSrc.Schema {
		return nil
	}

	db, err := queryGrip.DB(ctx)
	if err != nil {
		return err
	}
	if db.Stats().MaxOpenConnections != 1 {
		return nil
	}

	// The access modes can still differ, as with "sq sql --readonly". Compare the
	// pools. The writer normally opens the destination only once the query has
	// returned a row, so that a failed query doesn't create a SQLite file. That
	// can't happen here, because the query's grip has the same source open. But
	// params in the destination's location, such as SQLite's _journal_mode, take
	// effect even if the query then fails.
	destGrip, err := w.openDest(ctx)
	if err != nil {
		return err
	}
	if destGrip == nil {
		return nil // Open returns an error for this.
	}
	destDB, err := destGrip.DB(ctx)
	if err != nil {
		return err
	}
	if destDB != db {
		return nil
	}
	return errz.Errorf("inserting into %s from a query of the same source needs two connections, but its %s is 1",
		src.Handle, driver.OptConnMaxOpen.Key())
}

// setQuery sets the source of the query whose records are written. For a query
// of a document source, src is the document, and dbSrc is the database that it
// was ingested into. Otherwise, they're the same. It returns an error if the
// query returned no columns, as input such as "SELECT 1; DELETE FROM t" can:
// there's no table to create, and nothing to insert.
func (w *DBWriter) setQuery(src, dbSrc *source.Source, recMeta record.Meta) error {
	if len(recMeta) == 0 {
		return errz.Errorf("query against %s returned no columns", src.Handle)
	}
	w.querySrc = dbSrc
	return nil
}

// Open implements RecordWriter.
func (w *DBWriter) Open(ctx context.Context, cancelFn context.CancelFunc, recMeta record.Meta) (
	chan<- record.Record, <-chan error, error,
) {
	w.cancelFn = cancelFn
	if s := w.ingest; s != nil && len(s.opts.MungeFuncs) != len(s.names) {
		return nil, nil, errz.Errorf("ingest: got %d munge funcs for %d columns", len(s.opts.MungeFuncs), len(s.names))
	}

	// A read-only destination must be refused before anything opens or
	// touches the DB.
	if err := w.destDrvr.DriverMetadata().CheckWritable(w.destSrc.Handle); err != nil {
		return nil, nil, err
	}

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
	// Windows fails while the file is still open (gh1463). The one exception is
	// a tx that can't end because the database driver panicked: see closeTxConn.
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
	//
	// The database driver, or a hook, can panic in any of the steps from here
	// on. The goroutine that cleans up hasn't started yet, so each step is
	// guarded, and a panic is handled as any other error is.
	var conn *sql.Conn
	err = w.guard(ctx, "connect", func() (err error) {
		conn, err = db.Conn(ctx)
		return err
	})
	if err != nil {
		return nil, nil, errz.Wrapf(err, "failed to get connection for %s.%s", w.destGrip.Source().Handle, w.destTbl)
	}

	if w.destGrip.SQLDriver().Dialect().TxSupport != dialect.TxFull {
		return w.openNoTx(ctx, conn, recMeta)
	}

	var (
		hooks []DBWriterPreWriteHook
		tx    *sql.Tx
	)
	err = w.guard(ctx, "begin", func() (err error) {
		hooks, tx, err = w.beginTx(ctx, conn)
		return err
	})
	if err != nil {
		w.checkPanic(err)
		w.closeConn(ctx, conn)
		return nil, nil, err
	}

	// Ingest must be able to stop and join the inserter even if Open was
	// given no cancelFn, and so must stopInserter. BatchInsert.Cancel can be a
	// no-op for a driver that supplies its own inserter.
	biCtx, biCancel := context.WithCancel(ctx)
	w.biCancel = biCancel
	err = w.guard(ctx, "prepare", func() (err error) {
		for _, hook := range hooks {
			if _, err = hook.Write(ctx, recMeta, w.destGrip, tx); err != nil {
				return err
			}
		}
		w.bi, err = w.newBatchInsert(biCtx, conn, tx, recMeta)
		return err
	})
	if err != nil {
		w.rollback(ctx, tx, err)
		w.closeTxConn(ctx, conn)
		return nil, nil, errz.Combine(w.errs...)
	}

	w.wg.Add(1)
	go func() {
		defer func() {
			w.biCancel()

			// When the inserter goroutine finishes, the tx has been committed
			// or rolled back, unless the database driver panicked. Then:
			// - we return conn to the pool, or leave it open if the tx didn't
			//   end: see closeTxConn
			// - we close errCh (indicates that the DBWriter is done)
			// - and mark wg as done, which the Wait method depends upon.
			w.closeTxConn(ctx, conn)
			close(w.errCh)
			w.wg.Done()
		}()

		// If anything here panics, fail the write, which rolls back the tx.
		// Otherwise, closing conn would wait forever for the tx to end, and
		// the panic would show up as a hang.
		if err := w.guard(ctx, "write records", func() error {
			w.writeTx(ctx, biCtx, conn, tx)
			return nil
		}); err != nil {
			w.fail(ctx, tx, err)
		}
	}()

	return w.recordCh, w.errCh, nil
}

// beginTx prepares conn for the write, and begins the tx on it. It returns the
// pre-write hooks whose Write must run in the tx.
func (w *DBWriter) beginTx(ctx context.Context, conn *sql.Conn) ([]DBWriterPreWriteHook, *sql.Tx, error) {
	// From here on, use only conn, and not the DB: see InsertConnPreparer.
	if p, ok := w.destGrip.SQLDriver().(driver.InsertConnPreparer); ok && w.querySrc != nil {
		if err := p.PrepareInsertConn(ctx, conn, w.destGrip.Source(), w.querySrc); err != nil {
			return nil, nil, err
		}
	}

	// All of the hooks' checks must run before the tx begins.
	var hooks []DBWriterPreWriteHook
	for _, hook := range w.preWriteHooks {
		needed, err := hook.needed(ctx, w.destGrip, conn)
		if err != nil {
			return nil, nil, err
		}
		if needed {
			hooks = append(hooks, hook)
		}
	}

	// REVISIT: tx could potentially be passed to NewDBWriter?
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return nil, nil, errz.Wrapf(err, "failed to open tx for %s.%s", w.destGrip.Source().Handle, w.destTbl)
	}
	return hooks, tx, nil
}

// newBatchInsert returns the batch inserter for records with recMeta. Arg db is
// conn, or the tx that was begun on it.
func (w *DBWriter) newBatchInsert(biCtx context.Context, conn *sql.Conn, db sqlz.DB, recMeta record.Meta) (
	*driver.BatchInsert, error,
) {
	w.dateCols = nil
	if w.destGrip.SQLDriver().Dialect().StoresUTC {
		for i := range recMeta {
			if recMeta[i].Kind() == kind.Date {
				w.dateCols = append(w.dateCols, i)
			}
		}
	}

	return w.destGrip.SQLDriver().NewBatchInsert(
		biCtx,
		w.msg,
		conn,
		db,
		w.destGrip.Source(),
		w.destTbl,
		writerColNames(recMeta),
	)
}

// writeTx writes the records received on recordCh through tx, until recordCh
// is closed, the write fails, or ctx is done. It then ends tx. The records are
// inserted with biCtx, the batch inserter's ctx.
func (w *DBWriter) writeTx(ctx, biCtx context.Context, conn *sql.Conn, tx *sql.Tx) {
	for {
		select {
		case <-ctx.Done():
			// ctx is done (e.g. cancelled), so we're going to rollback.
			w.rollback(ctx, tx, ctx.Err())
			return

		case err := <-w.bi.ErrCh:
			// The batch inserter stops before its RecordCh is closed only
			// if an insert fails, e.g. on a constraint violation, or ctx is
			// done. Without this case, a failure isn't seen until the next
			// record arrives, and the source query may never produce one
			// (gh1841).
			w.biDone = true
			if err == nil {
				err = errz.Errorf("%s: batch insert to %s stopped early", w.msg, w.destTbl)
			}
			w.fail(ctx, tx, err)
			return

		case rec, ok := <-w.recordCh:
			if !ok {
				w.commit(ctx, tx)
				return
			}

			if err := w.doInsert(biCtx, conn, tx, rec); err != nil {
				w.fail(ctx, tx, err)
				return
			}

			// Otherwise, we successfully wrote rec to tx.
			// Therefore continue to wait/select for the next
			// element on recordCh (or for recordCh to close)
			// or for ctx.Done indicating timeout or cancel etc.
		}
	}
}

// commit flushes the final batch and commits the transaction if the source
// and destination both succeeded.
func (w *DBWriter) commit(ctx context.Context, tx *sql.Tx) {
	// QuerySQL closes recordCh on both success and failure. On failure it
	// cancels ctx first, so check even if the select chose recordCh over
	// ctx.Done (gh1017).
	if err := ctx.Err(); err != nil {
		w.rollback(ctx, tx, err)
		return
	}

	if err := w.flushBatch(); err != nil {
		w.rollback(ctx, tx, err)
		return
	}

	if err := w.finishIngest(ctx, tx); err != nil {
		w.rollback(ctx, tx, err)
		return
	}

	// BeginTx used a non-cancelable context. Check again for cancellation
	// while writing the final batch before calling Commit.
	if err := ctx.Err(); err != nil {
		w.rollback(ctx, tx, err)
		return
	}

	if err := w.endTx(ctx, "commit tx", tx.Commit); err != nil {
		lg.FromContext(ctx).Error(err.Error())
		w.addErrs(err)
		return
	}
	lg.FromContext(ctx).Debug("Tx commit success",
		lga.Target, w.target())
}

// openNoTx is Open's path for a destination without real transactions
// (dialect.TxNoOp or dialect.TxNone). The writer writes through conn, and
// never begins, commits or rolls back a tx. Every exit ends in endSuccess or
// endFailure, which stop the batch inserter, wait for it to finish, and
// release conn before Wait returns. If Open fails here, it returns the error
// that endFailure recorded, so Wait returns the same error.
func (w *DBWriter) openNoTx(ctx context.Context, conn *sql.Conn, recMeta record.Meta) (
	chan<- record.Record, <-chan error, error,
) {
	w.conn = conn
	// The batch inserter gets its own ctx, so that endFailure can stop it
	// when the write fails while ctx is still live, e.g. when a record fails
	// to munge.
	biCtx, biCancel := context.WithCancel(ctx)
	w.biCancel = biCancel
	err := w.guard(ctx, "prepare", func() (err error) {
		if err = w.runHooksNoTx(ctx, conn, recMeta); err != nil {
			return err
		}
		w.bi, err = w.newBatchInsert(biCtx, conn, conn, recMeta)
		return err
	})
	if err != nil {
		w.endFailure(ctx, err)
		return nil, nil, errz.Combine(w.errs...)
	}

	w.wg.Add(1)
	go func() {
		defer func() {
			// The ending has released conn. Close errCh (indicating that the
			// DBWriter is done), and mark wg as done, which Wait depends upon.
			close(w.errCh)
			w.wg.Done()
		}()

		if err := w.guard(ctx, "write records", func() error {
			w.writeNoTx(ctx, biCtx, conn)
			return nil
		}); err != nil {
			w.failNoTx(ctx, err)
		}
	}()

	return w.recordCh, w.errCh, nil
}

// runHooksNoTx runs the pre-write hooks on the no-transaction path.
func (w *DBWriter) runHooksNoTx(ctx context.Context, conn *sql.Conn, recMeta record.Meta) error {
	for _, hook := range w.preWriteHooks {
		// There's no tx, so check right before the write: an earlier hook's
		// write can change the result.
		needed, err := hook.needed(ctx, w.destGrip, conn)
		if err != nil {
			return err
		}
		if !needed {
			continue
		}

		// If Write panics, it may already have created the table.
		mayHaveCreated := w.mayHaveCreated
		w.mayHaveCreated = true
		created, err := hook.Write(ctx, recMeta, w.destGrip, conn)
		w.mayHaveCreated = mayHaveCreated || created
		if err != nil {
			return err
		}
	}
	return nil
}

// writeNoTx is writeTx for the no-transaction path. It ends the write with
// endSuccess, endFailure or failNoTx.
func (w *DBWriter) writeNoTx(ctx, biCtx context.Context, conn *sql.Conn) {
	for {
		select {
		case <-ctx.Done():
			w.endFailure(ctx, ctx.Err())
			return

		case err := <-w.bi.ErrCh:
			// As on the tx path: the batch inserter stops before its
			// RecordCh is closed only if an insert fails or ctx is done,
			// and the source query may never produce the next record
			// (gh1841).
			w.biDone = true
			if err == nil {
				err = errz.Errorf("%s: batch insert to %s stopped early", w.msg, w.destTbl)
			}
			w.failNoTx(ctx, err)
			return

		case rec, ok := <-w.recordCh:
			if !ok {
				// recordCh is closed. That alone doesn't mean success:
				// see endSuccess.
				w.endSuccess(ctx)
				return
			}

			if err := w.doInsert(biCtx, conn, conn, rec); err != nil {
				w.failNoTx(ctx, err)
				return
			}
		}
	}
}

// endSuccess ends a write on the no-transaction path whose input is closed.
// QuerySQL closes the input on failure too, after canceling ctx, so if ctx is
// done, endSuccess ends the write with endFailure instead, and never flushes
// the pending records. (Any earlier error has already ended the write with
// endFailure, so none is recorded here.) Otherwise it closes the batch
// inserter's input, so that the inserter writes the final short batch, waits
// for the inserter to finish, and releases the conn.
func (w *DBWriter) endSuccess(ctx context.Context) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		w.endFailure(ctx, ctxErr)
		return
	}

	if err := w.flushBatch(); err != nil {
		w.endFailure(ctx, err)
		return
	}

	if err := w.finishIngest(ctx, w.conn); err != nil {
		w.endFailure(ctx, err)
		return
	}

	lg.FromContext(ctx).Debug("Insert success",
		lga.Target, w.target())
	w.releaseConn(ctx)
}

// failNoTx ends a write on the no-transaction path that failed with err, as
// endFailure does, and also cancels the source query that feeds w via the
// cancelFn passed to Open, as fail does on the tx path (gh1841). The error is
// sent on errCh before the cancel.
func (w *DBWriter) failNoTx(ctx context.Context, err error) {
	w.reportFailure(ctx, err)
	// Cancel before releasing the conn: releasing it may wait on the
	// destination, e.g. to close a remote session.
	if w.cancelFn != nil {
		w.cancelFn()
	}
	w.releaseConn(ctx)
}

// endFailure ends a failed write on the no-transaction path. It stops the
// batch inserter, waits for it to finish, records the one error that
// partialWriteErr builds from causes, and releases the conn. Rows that the
// inserter has already written stay written: there is no tx to roll back.
func (w *DBWriter) endFailure(ctx context.Context, causes ...error) {
	w.reportFailure(ctx, causes...)
	w.releaseConn(ctx)
}

// reportFailure is the part of endFailure before it releases the conn: it
// stops the batch inserter, waits for it to finish, and records the one error
// that partialWriteErr builds from causes.
func (w *DBWriter) reportFailure(ctx context.Context, causes ...error) {
	w.checkPanic(causes...)
	if w.bi != nil {
		w.biCancel()
		errs, overdueErr := w.drainInserter(ctx)
		for _, err := range append(errs, overdueErr) {
			// The inserter's error adds nothing if it's a cause already
			// recorded, or the cancellation that stopped it.
			if err == nil || slices.ContainsFunc(causes, func(c error) bool { return errors.Is(c, err) }) {
				continue
			}
			if len(causes) > 0 && !errz.Has[*errz.PanicError](err) &&
				(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				continue
			}
			causes = append(causes, err)
		}
	}

	err := w.partialWriteErr(causes...)
	if err != nil {
		lg.FromContext(ctx).Error("failed to insert data",
			lga.Target, w.target(),
			lga.Err, err)
		w.addErrs(err)
	}
}

// partialWriteErr returns the error of a failed write on the no-transaction
// path, a PartialWriteError that wraps causes with what was written. It
// returns nil if causes holds no error.
//
// The counts come from the batch inserter itself (see insertCounts), not from
// its errors: endFailure drops an inserter error that only reports the
// cancellation that stopped it, while the batch the cancellation interrupted is
// still unconfirmed.
func (w *DBWriter) partialWriteErr(causes ...error) error {
	cause := errz.Combine(causes...)
	if cause == nil {
		return nil
	}

	pwe := &PartialWriteError{
		Cause:          cause,
		Table:          w.destTbl,
		MayHaveCreated: w.mayHaveCreated,
	}
	counts := w.insertCounts()
	pwe.Written, pwe.Unconfirmed = counts.acked, counts.unconfirmed
	if w.ingest != nil {
		pwe.Written += w.ingest.acked
	}
	return errz.Err(pwe)
}

// PartialWriteError is the error of a failed write to a destination without
// real transactions (see dialect.Dialect.TxSupport), where nothing rolls back
// what was written. It wraps Cause with what was written: the rows of the
// batches that the destination acknowledged; the rows of a batch whose
// outcome is unknown, if any; and, if a pre-write hook may have created the
// destination table, that it may have.
type PartialWriteError struct {
	// Cause is the error that ended the write.
	Cause error

	// Table is the destination table.
	Table string

	// Written is the number of rows in the batches that the destination
	// acknowledged.
	Written int64

	// Unconfirmed is the number of rows in a batch whose outcome is unknown. If
	// the batch inserter didn't stop in time after a panic, it's the number of rows
	// that may still be written.
	Unconfirmed int64

	// MayHaveCreated is true if a pre-write hook created, or may have
	// created, the destination table.
	MayHaveCreated bool

	// SourceMayHaveChanged is true if the query that the rows are from may have
	// changed its source, as a DELETE ... RETURNING does. DBWriter doesn't set it.
	SourceMayHaveChanged bool
}

// Error implements error. It's the Report, followed by the Cause.
func (e *PartialWriteError) Error() string {
	if e.Cause == nil {
		return e.Report()
	}
	return e.Report() + ": " + e.Cause.Error()
}

// Report returns what the write did, without its cause: "insert into
// <table>: N rows written", and the unconfirmed batch, the table's possible
// creation, and the source's possible change, when there are any.
func (e *PartialWriteError) Report() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "insert into %s: %s written", e.Table, rowsPhrase(e.Written))
	if e.Unconfirmed > 0 {
		fmt.Fprintf(&sb, "; %s in an unconfirmed batch", rowsPhrase(e.Unconfirmed))
	}
	if e.MayHaveCreated {
		sb.WriteString("; the table may have been created by this command")
	}
	if e.SourceMayHaveChanged {
		sb.WriteString("; the source may have changed too")
	}
	return sb.String()
}

// Unwrap returns Cause.
func (e *PartialWriteError) Unwrap() error {
	return e.Cause
}

// MayHaveChanged reports whether the write may have changed the destination:
// rows were written, a batch's outcome is unknown, or the table may have
// been created.
func (e *PartialWriteError) MayHaveChanged() bool {
	return e.Written > 0 || e.Unconfirmed > 0 || e.MayHaveCreated
}

// rowsPhrase returns "1 row", or "n rows" for any other n.
func rowsPhrase(n int64) string {
	if n == 1 {
		return "1 row"
	}
	return fmt.Sprintf("%d rows", n)
}

// releaseConn returns the no-transaction path's conn to the pool, and
// releases the batch inserter's ctx.
func (w *DBWriter) releaseConn(ctx context.Context) {
	if w.biCancel != nil {
		w.biCancel()
	}
	if w.conn != nil {
		w.closeConn(ctx, w.conn)
		w.conn = nil
	}
}

// insertCounts are the row counts of a batch inserter.
type insertCounts struct {
	// written, acked and unconfirmed are what driver.BatchInsert.Counts returns.
	written, acked, unconfirmed int64
}

// insertCounts returns the counts of w.bi, which are all zero if that's nil. If the
// inserter didn't stop in time, they don't change even if it's still writing.
func (w *DBWriter) insertCounts() insertCounts {
	switch {
	case w.lateCounts != nil:
		return *w.lateCounts
	case w.bi != nil:
		var counts insertCounts
		counts.written, counts.acked, counts.unconfirmed = w.bi.Counts()
		return counts
	default:
		return insertCounts{}
	}
}

// Wait implements RecordWriter.
func (w *DBWriter) Wait() (written int64, err error) {
	w.wg.Wait()
	if w.cancelFn != nil {
		w.cancelFn()
	}

	written = w.insertCounts().written
	if w.ingest != nil {
		written += w.ingest.written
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
	w.checkPanic(err)
	w.addErrs(err)

	if w.cancelFn != nil {
		w.cancelFn()
	}

	w.addErrs(w.stopInserter(ctx, err))
	w.addErrs(w.rollbackTx(ctx, tx))
}

// rollback rolls back tx, and then reports causeErrs, of which there's at
// least one, any error from stopInserter, and any rollback error. Note that
// rollback or commit of the tx will close each of the tx's prepared statements,
// so we don't need to close those manually.
func (w *DBWriter) rollback(ctx context.Context, tx *sql.Tx, causeErrs ...error) {
	w.logRollback(ctx, causeErrs[0])
	w.checkPanic(causeErrs...)
	stopErr := w.stopInserter(ctx, causeErrs[0])
	rollbackErr := w.rollbackTx(ctx, tx)
	w.addErrs(causeErrs...)
	w.addErrs(stopErr, rollbackErr)
}

// stopInserter stops the batch inserter, and waits for it to finish, before the
// tx is rolled back (gh1463). It returns an error if the inserter didn't stop in
// time after a panic. If the inserter panicked, and the writer hadn't yet received
// that error, stopInserter returns it.
//
// Arg cause is why the write failed. If it was canceled, stopInserter also returns a
// driver.CanceledWriteError of the inserter: despite the rollback, the insert may have
// saved something, as when a trigger ends the tx. It ignores any other error: the
// write has already failed, and the usual one is the cancellation.
func (w *DBWriter) stopInserter(ctx context.Context, cause error) error {
	w.biCancel()
	if w.bi == nil {
		return nil
	}
	errs, overdueErr := w.drainInserter(ctx)
	canceled := errors.Is(cause, context.Canceled)
	errs = slices.DeleteFunc(errs, func(err error) bool {
		return !errz.Has[*errz.PanicError](err) && (!canceled || !errz.Has[*driver.CanceledWriteError](err))
	})
	return errz.Combine(append(errs, overdueErr)...)
}

// drainInserter waits for the batch inserter to finish, once it's been told to
// stop, and returns the errors that it sends. After a panic, its own or the
// writer's, drainInserter waits at most w.panicWait. If that isn't enough, it also
// returns overdueErr, which says so, and the inserter carries on in the background,
// as an overdue step of cleanUp does.
func (w *DBWriter) drainInserter(ctx context.Context) (errs []error, overdueErr error) {
	var expired <-chan struct{} // Blocks while it's nil.
	for {
		if w.panicked && expired == nil {
			waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.panicWait)
			defer cancel() //nolint:revive // It runs only once.
			expired = waitCtx.Done()
		}

		var (
			err  error
			open bool
		)
		select {
		case err, open = <-w.bi.ErrCh:
		case <-expired:
			// If both were ready, select could have chosen either.
			select {
			case err, open = <-w.bi.ErrCh:
			default:
				return errs, w.leaveInserter(ctx)
			}
		}

		w.biDone = true
		if !open {
			return errs, nil
		}
		errs = append(errs, err)
		w.checkPanic(err) // If so, the inserter may never close ErrCh.
	}
}

// leaveInserter is called when the batch inserter hasn't stopped in time after a
// panic. It makes the later steps of cleanUp wait for the inserter in the
// background, fixes the counts that the write reports, and returns an error that
// says what happened.
func (w *DBWriter) leaveInserter(ctx context.Context) error {
	const name = "stop batch insert"
	log := lg.FromContext(ctx)
	errCh, done := w.bi.ErrCh, make(chan struct{})
	w.overdue = done
	go func() {
		defer close(done)
		for err := range errCh {
			lg.WarnIfError(log, name, err)
		}
	}()

	// If the inserter has sent an error, it's only cleaning up. Otherwise, it may
	// still write any record that it was sent.
	counts := w.insertCounts()
	if !w.biDone {
		counts.unconfirmed = max(w.sent-counts.acked, 0)
	}
	w.lateCounts = &counts

	err := errz.Errorf("insert into %s: %s: did not return within %s", w.target(), name, w.panicWait)
	log.Warn("Batch inserter did not stop in time", lga.Err, err)
	return err
}

// checkPanic sets w.panicked if any of errs is from a panic.
func (w *DBWriter) checkPanic(errs ...error) {
	w.panicked = w.panicked || slices.ContainsFunc(errs, errz.Has[*errz.PanicError])
}

// logRollback logs that the insert failed with cause, and that the tx will be
// rolled back.
func (w *DBWriter) logRollback(ctx context.Context, cause error) {
	lg.FromContext(ctx).Error("failed to insert data: tx will rollback",
		lga.Target, w.destGrip.Source().Handle+"."+w.destTbl,
		lga.Err, cause)
}

// rollbackTx rolls back tx, and returns any error, which it also logs. It does
// nothing once the tx's Commit or Rollback has been called, even if that call
// panicked and the tx didn't end: see endTx.
func (w *DBWriter) rollbackTx(ctx context.Context, tx *sql.Tx) error {
	if w.txEnding {
		return nil
	}
	rollbackErr := w.endTx(ctx, "rollback tx", tx.Rollback)
	lg.WarnIfError(lg.FromContext(ctx), lgm.TxRollback, rollbackErr)
	return rollbackErr
}

// endTx calls end, which is the tx's Commit or Rollback, and records that the
// tx has ended. If end panics, endTx returns an error, and the tx hasn't ended.
// After an earlier panic, endTx may return before the tx has ended: see cleanUp.
func (w *DBWriter) endTx(ctx context.Context, name string, end func() error) error {
	w.txEnding = true
	err := w.cleanUp(ctx, name, func() error {
		err := errz.Err(end())
		w.txEnded = true
		return err
	})
	return err
}

// closeTxConn returns conn, on which the tx was begun, to the pool. It leaves
// conn open if the tx didn't end, because closing it would wait forever. That
// only follows a panic, and sq usually exits right after a failed write.
func (w *DBWriter) closeTxConn(ctx context.Context, conn *sql.Conn) {
	err := w.cleanUp(ctx, "close connection", func() error {
		if !w.txEnded {
			lg.FromContext(ctx).Warn("Leaving DB connection open: its tx didn't end",
				lga.Target, w.target())
			return nil
		}
		return conn.Close()
	})
	lg.WarnIfError(lg.FromContext(ctx), lgm.CloseConn, err)
}

// closeConn returns conn to the pool, and logs any error. After a panic, conn may
// still be open when it returns: see cleanUp.
func (w *DBWriter) closeConn(ctx context.Context, conn *sql.Conn) {
	err := w.cleanUp(ctx, "close connection", conn.Close)
	lg.WarnIfError(lg.FromContext(ctx), lgm.CloseConn, err)
}

// target returns the destination table, for logs and errors.
func (w *DBWriter) target() string {
	return source.Target(w.destGrip.Source(), w.destTbl)
}

// guard runs step, the part of a write that name describes, and returns an
// error if step panics. See errz.Guard.
func (w *DBWriter) guard(ctx context.Context, name string, step func() error) error {
	return errz.Guard(lg.FromContext(ctx), "insert into "+w.target()+": "+name, step)
}

// cleanUp is like guard, but for the steps that end the write once the batch
// inserter has stopped: ending the tx, and closing the connection. If the write
// failed with a panic, cleanUp waits at most w.panicWait for step to return. If
// step takes longer, cleanUp returns an error, and step carries on in the
// background.
//
// Each step must wait for the one before it. So once a step is overdue, which can
// also be the batch inserter (see leaveInserter), cleanUp only queues any later
// step to run in the background after it, and returns nil. Thus, if the overdue
// step does return, the connection is still released. If it never does, neither do
// the steps queued after it.
//
// The caller must not use anything that step writes to, because step may still be
// running.
func (w *DBWriter) cleanUp(ctx context.Context, name string, step func() error) error {
	if !w.panicked {
		return w.guard(ctx, name, step)
	}

	done := make(chan struct{})
	run := func() error {
		defer close(done)
		return step()
	}

	if overdue := w.overdue; overdue != nil {
		w.overdue = done
		log := lg.FromContext(ctx)
		log.Warn("Step must wait for an overdue step", lga.Target, w.target(), "step", name)
		go func() {
			<-overdue
			lg.WarnIfError(log, name, w.guard(ctx, name, run))
		}()
		return nil
	}

	returned, err := errz.GuardWithin(lg.FromContext(ctx), "insert into "+w.target()+": "+name, w.panicWait, run)
	if !returned {
		w.overdue = done
	}
	return err
}

// flushBatch finishes the current batch and waits for its statements to
// close before the writer alters the table or commits the transaction. If the
// inserter fails, flushBatch returns the error without waiting: the caller must
// then fail the write, which waits for the inserter to stop.
func (w *DBWriter) flushBatch() error {
	close(w.bi.RecordCh)
	err := <-w.bi.ErrCh // Nil if ErrCh is closed.
	w.biDone = true
	return err
}

func (w *DBWriter) doInsert(ctx context.Context, conn *sql.Conn, db sqlz.DB, rec record.Record) error {
	if w.ingest != nil {
		if err := w.prepareIngest(ctx, conn, db, rec); err != nil {
			return err
		}
	}

	mungeDates(rec, w.dateCols)
	err := w.bi.Munge(rec)
	if err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return errz.Err(ctx.Err())
	case err = <-w.bi.ErrCh:
		w.biDone = true
		if err == nil {
			return errz.Errorf("%s: batch insert to %s stopped early", w.msg, w.destTbl)
		}
		return err
	case w.bi.RecordCh <- rec:
		w.sent++
		return nil
	}
}

// mungeDates changes each date in cols of rec to midnight UTC of the same day. Some
// drivers return a date as midnight in another time zone: for example, ClickHouse
// uses the server's. It isn't a moment in time, so it mustn't be converted to UTC.
// See dialect.Dialect.StoresUTC.
//
// A value that isn't at midnight is left as is. SQLite can hold one in a DATE
// column. Midnight here is what time.Date returns for it, which isn't always
// 00:00:00: in Asia/Beirut, 2010-03-28 starts at 01:00, because the clocks change.
func mungeDates(rec record.Record, cols []int) {
	for _, i := range cols {
		t, ok := rec[i].(time.Time)
		if !ok {
			continue
		}
		midnight := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
		if t.Equal(midnight) {
			rec[i] = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		}
	}
}

// writerColNames returns the column names to use when creating a destination
// table or inserting records via DBWriter. When recMeta contains duplicate
// column names (e.g. from a join), SQL does not permit duplicate columns, so
// the deduplicated munged names are used. Otherwise, the original column names
// are preserved so that output-only rename options (such as
// result.column.rename) do not alter internal ingest or copy table schemas.
func writerColNames(recMeta record.Meta) []string {
	names := recMeta.Names()
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if _, dup := seen[name]; dup {
			return recMeta.MungedNames()
		}
		seen[name] = struct{}{}
	}
	return names
}
