package cassandra

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// defaultCancelLimit is how long the driver waits for the outcome of a write that was
// canceled. It must be less than shutdown.HoldLimit.
const defaultCancelLimit = 8 * time.Second

// write calls fn, which sends query with the context that it gets, and returns when the server
// has answered.
//
// Cassandra has no way to stop a statement. If ctx is canceled, gocql only stops waiting for the
// answer, and the server completes the statement. So if query may write, write goes on waiting,
// for up to connector.cancelLimit. If there's still no answer, or it leaves the outcome open, the
// error is a driver.CanceledWriteError.
func (c *conn) write(ctx context.Context, query string, fn func(context.Context) error) error {
	if !mayWrite(query) {
		return fn(ctx)
	}
	if isPrepared(query) {
		// gocql does this too, before it sends the statement, and remembers the result. If ctx is
		// canceled meanwhile, the statement must not be sent.
		if _, err := c.session.StatementMetadata(ctx, query, ""); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	sendCtx, stop := c.connector.grace.Extend(ctx, c.connector.cancelLimit,
		"Waiting for Cassandra to finish the statement")
	err := fn(sendCtx)
	stop()
	if err != nil && errors.Is(ctx.Err(), context.Canceled) &&
		classifyExecErr(err, true) == driver.ExecErrUnconfirmed {
		return driver.NewCanceledWriteError(errz.Wrap(ctx.Err(), err.Error()))
	}
	return err
}

// isPrepared returns true if gocql prepares cql, which may write, before it sends it.
func isPrepared(cql string) bool {
	words := keywords(cql)
	return len(words) > 0 && slices.Contains([]string{"INSERT", "UPDATE", "DELETE", "BEGIN"}, words[0])
}

// QueryMayWrite implements driver.QueryWriteDetector.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	// If the query hasn't started to return its result, its error says it: see conn.write.
	return started && mayWrite(query)
}
