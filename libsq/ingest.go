package libsq

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
)

// IngestOptions describes how to check and convert rows for an ingest table.
type IngestOptions struct {
	// SampleValue, if set, converts a value for detection only. For example,
	// JSONA samples a whole float as an integer.
	SampleValue func(any) any

	// Detectors and MungeFuncs hold the results of sampling each column.
	Detectors  []*kind.Detector
	MungeFuncs []kind.MungeFunc

	// KeepEmpty preserves empty CSV fields in columns stored as text.
	KeepEmpty bool
}

// NewIngestWriter returns a DBWriter for a table created from a sample.
// The writer takes ownership of the detectors and munge funcs in opts.
func NewIngestWriter(msg string, dest driver.Grip, tbl *schema.Table, opts IngestOptions) *DBWriter {
	if opts.MungeFuncs == nil {
		opts.MungeFuncs = make([]kind.MungeFunc, len(tbl.Cols))
	}
	w := NewDBWriter(msg, dest, tbl.Name, tuning.OptRecBufSize.Get(dest.Source().Options))
	w.ingest = &ingestState{
		opts:    opts,
		names:   tbl.ColNames(),
		widener: kind.NewWidener(tbl.ColKinds(), opts.Detectors),
		strBool: make([]bool, len(tbl.Cols)),
	}
	return w
}

type ingestState struct {
	widener *kind.Widener
	names   []string
	strBool []bool // Whether a string was written to the column while its kind was Bool.
	opts    IngestOptions
	row     int
	written int64 // Rows written by batch inserters closed before an ALTER.
	acked   int64 // Rows acknowledged by those inserters, for PartialWriteError.
}

// prepareIngest runs in the writer goroutine, in record order. It holds
// back the current record while the old batch finishes, so even a buffered
// record channel can't put rows on the wrong side of an ALTER.
func (w *DBWriter) prepareIngest(ctx context.Context, conn *sql.Conn, db sqlz.DB, rec record.Record) error {
	s := w.ingest
	s.row++
	if len(rec) != len(s.names) {
		return errz.Errorf("ingest: row %d has %d values, expected %d", s.row, len(rec), len(s.names))
	}

	for i, v := range rec {
		if s.opts.KeepEmpty && v == "" {
			// The insert statement knows which kinds store empty strings.
			continue
		}

		sample := v
		if s.opts.SampleValue != nil {
			sample = s.opts.SampleValue(v)
		}
		mv, err := s.widener.Munge(s.opts.MungeFuncs, i, v, sample)
		if err != nil {
			return errz.Wrapf(err, "column %q, row %d", s.names[i], s.row)
		}
		rec[i] = mv
		if s.widener.Kind(i) == kind.Bool && !s.strBool[i] {
			_, s.strBool[i] = mv.(string)
		}
	}

	changes := s.widener.Changes()
	if len(changes) == 0 {
		return nil
	}

	// Closing the batch flushes its pending rows and releases its prepared
	// statements. The replacement must read the new column kinds, since
	// the insert munge func depends on them.
	if err := w.flushBatch(); err != nil {
		return err
	}

	drvr := w.destGrip.SQLDriver()
	cols := make([]driver.IngestColChange, len(changes))
	for i, c := range changes {
		cols[i] = driver.IngestColChange{Name: s.names[c.Index], From: c.From, To: c.To}
	}
	if err := driver.AlterIngestColKinds(ctx, drvr, db, w.destTbl, cols, s.opts.KeepEmpty); err != nil {
		return err
	}

	bi, err := drvr.NewBatchInsert(ctx, w.msg, conn, db, w.destGrip.Source(), w.destTbl, s.names)
	if err != nil {
		return err
	}
	counts := w.insertCounts()
	s.written += counts.written
	s.acked += counts.acked
	w.bi, w.sent, w.biDone = bi, 0, false
	return nil
}

// finishIngest runs after the last row is written, and before the commit. It
// has the driver convert the strings written to the columns whose kind is still
// Bool. That can't be done sooner: if a later value changes the column to Text,
// the column must have each value as it was in the source, such as "TRUE" or "F".
func (w *DBWriter) finishIngest(ctx context.Context, db sqlz.DB) error {
	s := w.ingest
	if s == nil {
		return nil
	}
	c, ok := w.destGrip.SQLDriver().(driver.IngestBoolConverter)
	if !ok {
		return nil
	}

	var names []string
	for i, isStr := range s.strBool {
		if isStr && s.widener.Kind(i) == kind.Bool {
			names = append(names, s.names[i])
		}
	}
	if len(names) == 0 {
		return nil
	}
	return c.ConvertIngestBools(ctx, db, w.destTbl, names)
}

// WriteIngestRecords feeds rows to w and returns the number of rows written.
// The read func must give send a fresh record for each row and stop on error.
// If read can block on input, interrupt must unblock it on writer failure
// or cancellation. WriteIngestRecords waits for interrupt before returning.
// A reader that never blocks can pass nil for interrupt.
func WriteIngestRecords(ctx context.Context, w RecordWriter, tbl *schema.Table,
	interrupt func(), read func(context.Context, func(record.Record) error) error,
) (int64, error) {
	meta := make(record.Meta, len(tbl.Cols))
	for i, c := range tbl.Cols {
		meta[i] = record.NewFieldMeta(&record.ColumnTypeData{Name: c.Name, Kind: c.Kind}, "")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, errCh, err := w.Open(ctx, cancel, meta)
	if err != nil {
		return 0, err
	}

	// Only this goroutine reads errCh. A RecordWriter can defer cancel
	// until Wait, and a producer blocked on a pipe may never call send again.
	readDone := make(chan struct{})
	waitDone := make(chan struct{})
	interrupted := make(chan error)
	go func() {
		var cause error
		select {
		case <-readDone:
		case <-ctx.Done():
			cause = errz.Err(ctx.Err())
		case cause = <-errCh:
			if cause == nil {
				cause = errz.New("ingest: writer stopped before the end of input")
			}
			cancel()
		}
		if cause != nil && interrupt != nil {
			interrupt()
		}
		interrupted <- cause

		// The writer may send more errors during rollback. Keep receiving
		// until Wait has collected them, even if errCh is unbuffered.
		for {
			select {
			case <-waitDone:
				return
			case _, ok := <-errCh:
				if !ok {
					return
				}
			}
		}
	}()

	send := func(rec record.Record) error {
		select {
		case <-ctx.Done():
			return errz.Err(ctx.Err())
		case ch <- rec:
			return nil
		}
	}
	// If read panics, handle that as any other read error, so that the writer
	// rolls back, and releases its connection.
	readErr := errz.Guard(lg.FromContext(ctx), "ingest: read records", func() error { return read(ctx, send) })
	close(readDone)
	cause := <-interrupted

	// Cancel before closing the channel so that a read failure rolls back
	// a transaction. Wait for the writer to release its connection (gh1463).
	if readErr != nil {
		cancel()
	}
	close(ch)
	n, err := w.Wait()
	close(waitDone)
	if cause != nil {
		// Wait includes any further errors. If it only reports cancellation,
		// preserve the original cause instead of a closed pipe error.
		if err == nil || isBareCtxErr(err) {
			return 0, cause
		}
		return 0, err
	}
	if readErr != nil {
		// Without a transaction, earlier batches may already have committed.
		// Keep the counts and report the read error that canceled the writer.
		if p, ok := errors.AsType[*PartialWriteError](err); ok && p.MayHaveChanged() {
			if !isBareCtxErr(p.Cause) {
				return 0, errz.Combine(readErr, err)
			}
			partial := *p
			partial.Cause = readErr
			return 0, errz.Err(&partial)
		}
		if errz.Has[*errz.PanicError](err) && !errors.Is(readErr, context.Canceled) {
			// The writer panicked while it was stopping. Leave out the cancellation
			// that stopped it, or the whole error would read as a canceled command.
			if p, ok := errors.AsType[*PartialWriteError](err); ok {
				err = p.Cause
			}
			writerErrs := slices.DeleteFunc(errz.Errors(err), isBareCtxErr)
			return 0, errz.Combine(append([]error{readErr}, writerErrs...)...)
		}
		return 0, PreferWriterErr(readErr, err)
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}
