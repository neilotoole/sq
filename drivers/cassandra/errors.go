package cassandra

import (
	"context"
	"errors"
	"strings"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// errw wraps an error returned by the database or by gocql.
func errw(err error) error {
	if err == nil || errz.Has[*driver.NotExistError](err) {
		return err
	}
	if name, ok := missingTable(err); ok {
		return driver.NewNotExistError(err, name)
	}
	if errors.Is(err, gocql.ErrUseStmt) {
		// The driver executes a valid one itself: see conn.use.
		return errz.New("cassandra: invalid USE statement")
	}
	if errors.Is(err, gocql.ErrTimeoutNoResponse) && !errz.Has[*timeoutError](err) {
		return errz.Err(&timeoutError{err})
	}
	return errz.Err(err)
}

// timeoutError is a gocql.ErrTimeoutNoResponse that says which limit the
// response exceeded.
type timeoutError struct{ error }

// Error implements error.
func (e *timeoutError) Error() string {
	return `no response from Cassandra within the "` + paramTimeout + `" of the source's location`
}

// Unwrap returns the wrapped error.
func (e *timeoutError) Unwrap() error { return e.error }

// missingTable returns the name of the table that err says doesn't exist.
// Cassandra has no error code for that, only the message "table tbl does not
// exist", or "unconfigured table tbl" for some statements.
func missingTable(err error) (string, bool) {
	reqErr, ok := errors.AsType[gocql.RequestError](err)
	if !ok || reqErr.Code() != gocql.ErrCodeInvalid {
		return "", false
	}
	msg := reqErr.Message()
	if name, ok := strings.CutPrefix(msg, "unconfigured table "); ok {
		return name, true
	}
	name, hasPrefix := strings.CutPrefix(msg, "table ")
	name, hasSuffix := strings.CutSuffix(name, " does not exist")
	return name, hasPrefix && hasSuffix && !strings.Contains(name, " ")
}

// isInvalid returns true if err means that the server doesn't accept the
// statement, rather than that it couldn't be sent, or isn't authorized.
func isInvalid(err error) bool {
	reqErr, ok := errors.AsType[gocql.RequestError](err)
	return ok && reqErr.Code() == gocql.ErrCodeInvalid
}

// isRejected returns true if err means that the server didn't execute the
// statement. An error such as "unavailable" doesn't: it can be the error of a
// retry, after a first attempt whose outcome isn't known.
func isRejected(err error) bool {
	reqErr, ok := errors.AsType[gocql.RequestError](err)
	if !ok {
		return false
	}
	switch reqErr.Code() {
	case gocql.ErrCodeInvalid, gocql.ErrCodeSyntax, gocql.ErrCodeUnauthorized, gocql.ErrCodeConfig,
		gocql.ErrCodeAlreadyExists:
		return true
	default:
		return false
	}
}

// classifyExecErr is the driver's driver.ExecErrClassifier.
func classifyExecErr(err error, submitted bool) driver.ExecErrClass {
	switch {
	case !submitted, errors.Is(err, errors.ErrUnsupported), errz.Has[*valueError](err),
		errors.Is(err, gocql.ErrNoConnections):
		return driver.ExecErrLocal
	case isRejected(err):
		return driver.ExecErrRejected
	default:
		return driver.ExecErrUnconfirmed
	}
}

const (
	maxRetries = 5
	retryDelay = 200 * time.Millisecond
)

var _ gocql.RetryPolicy = retryPolicy{}

// retryPolicy retries a statement that failed for a reason that may pass. gocql
// consults it only for a statement that's marked idempotent.
type retryPolicy struct {
	// isTableAggregate means that the statement aggregates the rows of a whole
	// table: see aggregatesTable. If the server times out or is overloaded, it
	// isn't sent again. It would start from the beginning, and probably fail
	// again, while adding to the load. A statement that returns pages of rows only
	// repeats one of them.
	isTableAggregate bool
}

// Attempt implements gocql.RetryPolicy.
func (retryPolicy) Attempt(q gocql.RetryableQuery) bool {
	return q.Attempts() <= maxRetries && q.Context().Err() == nil
}

// GetRetryType implements gocql.RetryPolicy.
func (p retryPolicy) GetRetryType(err error) gocql.RetryType {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errz.Has[*valueError](err):
		return gocql.Rethrow
	case errors.Is(err, gocql.ErrTimeoutNoResponse):
		// The server may still be executing it, such as a count of a large table.
		return gocql.Rethrow
	}
	reqErr, ok := errors.AsType[gocql.RequestError](err)
	if !ok {
		// The connection failed.
		return gocql.RetryNextHost
	}
	code := reqErr.Code()
	if p.isTableAggregate && (code == gocql.ErrCodeReadTimeout || code == gocql.ErrCodeOverloaded) {
		return gocql.Rethrow
	}
	switch code {
	case gocql.ErrCodeBootstrapping:
		return gocql.RetryNextHost
	case gocql.ErrCodeUnavailable, gocql.ErrCodeOverloaded, gocql.ErrCodeReadTimeout,
		gocql.ErrCodeWriteTimeout:
		// gocql has no delay of its own between attempts.
		time.Sleep(retryDelay)
		return gocql.Retry
	default:
		return gocql.Rethrow
	}
}
