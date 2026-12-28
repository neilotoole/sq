package libsq

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
)

// This file exports internal symbols for white-box testing
// from the external libsq_test package (which can import testh; the internal
// libsq test package cannot, as testh imports libsq).

// CopyBuffer is exported for testing.
type CopyBuffer = copyBuffer

// NewCopyBuffer is exported for testing.
func NewCopyBuffer(bufSize int) *CopyBuffer { return newCopyBuffer(bufSize) }

// FinishRead is exported for testing; it records the terminal read error.
func (b *copyBuffer) FinishRead(err error) { b.finish(err) }

// JoinCopyTask is exported for testing.
type JoinCopyTask = joinCopyTask

// NewJoinCopyTask is exported for testing.
func NewJoinCopyTask(fromGrip driver.Grip, fromTbl tablefq.T,
	toGrip driver.Grip, toTbl tablefq.T,
) *JoinCopyTask {
	plan, err := driver.PlanTableRead(context.Background(), fromGrip, &driver.TableRead{Table: fromTbl, Limit: -1})
	if err != nil {
		panic(err) // Only a driver.TableReadPlanner can return an error.
	}
	return &joinCopyTask{
		plannedRead: &plannedRead{fromGrip: fromGrip, plan: plan, fromTbl: fromTbl, toTbl: toTbl},
		toGrip:      toGrip,
	}
}

// WriteCopyTable is exported for testing.
func WriteCopyTable(ctx context.Context, task *JoinCopyTask, buf *CopyBuffer) error {
	return writeCopyTable(ctx, task, buf)
}

// ExecuteCopyTasksFanIn is exported for testing.
func ExecuteCopyTasksFanIn(ctx context.Context, tasks []*JoinCopyTask) error {
	return executeCopyTasksFanIn(ctx, tasks)
}

// ExecuteCopyTask is exported for testing.
func ExecuteCopyTask(ctx context.Context, task *JoinCopyTask) error {
	return task.executeTask(ctx)
}

// CopyNames returns the names of the tables that query copies to a scratch
// database: a map of the name in the source's SQL to the name of the copy.
func CopyNames(ctx context.Context, qc *QueryContext, query string) (map[tablefq.T]tablefq.T, error) {
	plan, err := newQueryPlan(ctx, qc, query, nil)
	if err != nil {
		return nil, err
	}
	names := map[tablefq.T]tablefq.T{}
	for _, read := range plan.reads {
		names[read.fromTbl] = read.toTbl
	}
	return names, nil
}

// CloseQueryConn is exported for testing.
func CloseQueryConn(log *slog.Logger, conn *sql.Conn, queryErr error) {
	closeQueryConn(log, conn, queryErr)
}

// ExecutePipeline is exported for testing. It executes query against grip
// as the SLQ pipeline does, running the statements of qc first: its
// PreExecStmts on the same connection, or, if it has TxStmts, those and its
// PreExecStmts in the same transaction.
func ExecutePipeline(ctx context.Context, grip driver.Grip, qc *QueryContext,
	query string, recw RecordWriter,
) (retErr error) {
	var session querySession
	defer func() { session.close(lg.FromContext(ctx), retErr) }()
	plan := &queryPlan{qc: qc, target: queryTarget{grip: grip}, query: sqlQuery{text: query}}
	return plan.execute(ctx, &session, recw)
}
