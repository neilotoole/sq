package libsq

import (
	"context"
	"fmt"

	"github.com/samber/lo"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
)

// joinEngine makes the tables that a query reads available in the scratch
// database that executes the query. The driver.ScratchEngine is what that
// database is. The joinEngine is how the tables get there.
type joinEngine interface {
	// open opens scratch, and returns a grip on it, in which the rows of each of
	// reads are in a table, or a view, whose name is plannedRead.toTbl. There are
	// no reads if the query has no table.
	//
	// The sources of reads are already open, and stay open until after scratch is
	// closed. An engine that reads a source's file in place, instead of copying
	// it, can rely on that. See driver.Grip.BackingSource for where the file is.
	open(ctx context.Context, scratch *driver.Scratch, reads []*plannedRead) (driver.Grip, error)
}

// copyEngine is a joinEngine that copies the rows of each read to a table of the
// scratch database. It works with every driver.ScratchEngine.
type copyEngine struct{}

var _ joinEngine = copyEngine{}

// open implements joinEngine.
func (copyEngine) open(ctx context.Context, scratch *driver.Scratch, reads []*plannedRead) (driver.Grip, error) {
	grip, err := scratch.Open(ctx)
	if err != nil {
		return nil, err
	}
	if err = copyReads(ctx, grip, scratch.Engine(), reads); err != nil {
		return nil, scratch.SQLDriver().ErrWrapFunc()(err)
	}
	return grip, nil
}

// attachEngine is a joinEngine that attaches the tables that the scratch database
// can read where they are, and copies the others.
type attachEngine struct {
	attacher driver.TableAttacher
}

var _ joinEngine = attachEngine{}

// open implements joinEngine.
func (e attachEngine) open(ctx context.Context, scratch *driver.Scratch, reads []*plannedRead) (driver.Grip, error) {
	grip, err := scratch.Open(ctx)
	if err != nil {
		return nil, err
	}
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, err
	}

	// A read that the source's driver planned isn't of the whole table.
	tableReads, copies := lo.FilterReject(reads, func(read *plannedRead, _ int) bool { return !read.isNative })
	tbls := lo.Map(tableReads, func(read *plannedRead, _ int) driver.AttachTable {
		return driver.AttachTable{Grip: read.fromGrip, From: read.fromTbl, To: read.toTbl}
	})
	attached, err := e.attacher.AttachTables(ctx, db, tbls)
	if err != nil {
		return nil, err
	}
	for i, read := range tableReads {
		if !attached[i] {
			copies = append(copies, read)
		}
	}

	if err = copyReads(ctx, grip, scratch.Engine(), copies); err != nil {
		return nil, scratch.SQLDriver().ErrWrapFunc()(err)
	}
	return grip, nil
}

// newJoinEngine returns the joinEngine for a scratch database whose engine is
// engine.
func newJoinEngine(engine driver.ScratchEngine) joinEngine {
	if attacher, ok := engine.(driver.TableAttacher); ok {
		return attachEngine{attacher: attacher}
	}
	return copyEngine{}
}

// copyReads copies the rows of each of reads to a table of the scratch database
// that grip is on, and whose engine is engine.
func copyReads(ctx context.Context, grip driver.Grip, engine driver.ScratchEngine, reads []*plannedRead) error {
	tasks := make([]*joinCopyTask, len(reads))
	for i, read := range reads {
		tasks[i] = &joinCopyTask{plannedRead: read, toGrip: grip, toEngine: engine}
	}

	switch {
	case len(tasks) == 0:
		return nil
	case len(tasks) == 1:
		return tasks[0].executeTask(ctx)
	case grip.SQLDriver().Dialect().SingleWriter:
		// A single-writer scratch DB (SQLite) permits only one write tx at a time.
		// Fan the copies in: run the source reads concurrently but funnel them
		// through a single serialized writer, so the copies don't contend on the
		// write lock (gh975) yet still overlap their reads (#995).
		return executeCopyTasksFanIn(ctx, tasks)
	default:
		// A multi-writer scratch DB tolerates concurrent writers, so the copies
		// run concurrently up to the errgroup limit.
		return runConcurrently(ctx, lo.Map(tasks, func(jt *joinCopyTask, _ int) func(context.Context) error {
			return jt.executeTask
		}))
	}
}

// runConcurrently runs fns concurrently, up to the errgroup limit.
func runConcurrently(ctx context.Context, fns []func(context.Context) error) error {
	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(tuning.OptErrgroupLimit.Get(options.FromContext(ctx)))

	for _, fn := range fns {
		g.Go(func() error {
			select {
			case <-gCtx.Done():
				return gCtx.Err()
			default:
			}
			return fn(gCtx)
		})
	}

	return g.Wait()
}

// joinCopyTask copies the rows of a read to a table of the scratch database that
// toGrip is on, and whose engine is toEngine.
type joinCopyTask struct {
	*plannedRead
	toGrip   driver.Grip
	toEngine driver.ScratchEngine
}

// read reads the rows to copy from the source, writing them to recw.
func (jt *joinCopyTask) read(ctx context.Context, recw RecordWriter) error {
	query := sqlQuery{text: jt.plan.Stmt, args: jt.plan.Args}
	if jt.isNative {
		lg.FromContext(ctx).Debug("Read table", lga.Src, jt.fromGrip.Source(), lga.SQL, jt.plan.Stmt)
	}
	if jt.isNative || jt.toEngine.ChecksCopies() {
		query.newCheck = scratchCheck(jt.fromGrip, jt.toGrip, jt.toEngine)
	}
	return querySQL(ctx, jt.fromGrip, nil, recw, nil, query)
}

// executeTask copies the rows of jt.fromTbl to jt.toTbl.
func (jt *joinCopyTask) executeTask(ctx context.Context) error {
	log := lg.FromContext(ctx)
	destGrip, destTbl := jt.toGrip, jt.toTbl

	inserter := NewDBWriter(
		"Copy records",
		destGrip,
		destTbl.Table,
		tuning.OptRecBufSize.Get(destGrip.Source().Options),
		newJoinDestTableHook(jt.toEngine, destTbl),
	)

	queryErr := jt.read(ctx, inserter)
	// Wait for the inserter even if the query failed: it may still be rolling
	// back its tx, and the join DB may be closed and its file deleted next,
	// which on Windows fails while the file is still open (gh1463).
	affected, err := inserter.Wait() // Stop for the writer to finish processing
	if queryErr != nil {
		return errz.Wrapf(queryErr, "insert %s.%s failed", destGrip.Source().Handle, destTbl)
	}
	if err != nil {
		return errz.Wrapf(err, "insert %s.%s failed", destGrip.Source().Handle, destTbl)
	}
	log.Debug("Copied rows to dest", lga.Count, affected,
		lga.From, fmt.Sprintf("%s.%s", jt.fromGrip.Source().Handle, jt.fromTbl),
		lga.To, fmt.Sprintf("%s.%s", destGrip.Source().Handle, destTbl))
	return nil
}
