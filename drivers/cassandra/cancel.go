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

// sendingLimit is how long conn.write waits for gocql to notice that the statement's context is
// done.
const sendingLimit = 100 * time.Millisecond

// write calls fn, which sends query with the context that it gets, and returns when the server
// has answered.
//
// Cassandra has no way to stop a statement. If ctx is canceled, gocql only stops waiting for the
// answer, and the server completes the statement. So if query may write, write goes on waiting,
// for up to connector.cancelLimit. If there's still no answer, or it leaves the outcome open, the
// error is a driver.CanceledWriteError.
//
// Then fn may still be running, so if there's an error, the caller must not use what fn writes to.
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
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- errz.Guard(c.connector.log.log, "send Cassandra statement", func() error { return fn(sendCtx) })
	}()
	var err error
	select {
	case err = <-done:
	case <-sendCtx.Done():
		// This ends fn too, unless gocql is still sending the statement, which it does without
		// regard to sendCtx. That can take long if the statement is large, and the server has
		// stopped reading.
		select {
		case err = <-done:
		case <-time.After(sendingLimit):
			err = errz.Err(sendCtx.Err())
		}
	}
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
