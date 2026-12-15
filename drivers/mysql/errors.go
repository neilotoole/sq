package mysql

import (
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// errw wraps any error from the db. It should be called at
// every interaction with the db. If err is nil, nil is returned.
// Certain errors will be wrapped in specific error types,
// e.g, errz.NotExistError.
func errw(err error) error {
	switch {
	case err == nil:
		return nil
	case hasErrCode(err, errNumTableNotExist):
		return driver.NewNotExistError(err, "")
	default:
		return errz.Err(err)
	}
}

// hasErrCode returns true if err (or its cause error)
// is of type *mysql.MySQLError and err.Number equals code.
func hasErrCode(err error, code uint16) bool {
	if err == nil {
		return false
	}

	if mysqlErr, ok := errors.AsType[*mysql.MySQLError](err); ok {
		return mysqlErr.Number == code
	}

	return false
}

// https://dev.mysql.com/doc/mysql-errors/8.0/en/server-error-reference.html
const (
	errNumTableNotExist = uint16(1146)
	errNumConCount      = uint16(1040)
	// errNumUserConCount is ER_TOO_MANY_USER_CONNECTIONS: the account has
	// reached its max_user_connections.
	errNumUserConCount = uint16(1203)
	// errNumUserLimitReached is ER_USER_LIMIT_REACHED: the account has
	// exceeded a resource limit, such as its own MAX_USER_CONNECTIONS, or
	// MAX_QUERIES_PER_HOUR.
	errNumUserLimitReached = uint16(1226)
	// errNumUnknownColumn is ER_BAD_FIELD_ERROR: "Unknown column 'X' in 'field list'".
	errNumUnknownColumn = uint16(1054)
	// errNumUnknownTable is ER_UNKNOWN_TABLE: "Unknown table 'X' in Y". MySQL 5.6
	// returns this (rather than 1146) for a missing information_schema table,
	// such as CHECK_CONSTRAINTS.
	errNumUnknownTable = uint16(1109)
)

// isMissingInfoSchemaTable reports whether err indicates that a queried
// information_schema table does not exist on this server version. MySQL 8.0+
// returns ER_NO_SUCH_TABLE (1146); MySQL 5.6 returns ER_UNKNOWN_TABLE (1109)
// for a missing information_schema table such as CHECK_CONSTRAINTS.
func isMissingInfoSchemaTable(err error) bool {
	return hasErrCode(err, errNumTableNotExist) || hasErrCode(err, errNumUnknownTable)
}

// isErrTooManyConnections reports whether err is the server refusing a
// connection because it has too many: ER_CON_COUNT_ERROR (1040), for the
// server's max_connections; ER_TOO_MANY_USER_CONNECTIONS (1203), for the
// max_user_connections system variable; or ER_USER_LIMIT_REACHED (1226) for
// the account's MAX_USER_CONNECTIONS. Error 1226 for another of the
// account's limits, which are per hour, isn't one.
func isErrTooManyConnections(err error) bool {
	if hasErrCode(err, errNumConCount) || hasErrCode(err, errNumUserConCount) {
		return true
	}
	if myErr, ok := errors.AsType[*mysql.MySQLError](err); ok && myErr.Number == errNumUserLimitReached {
		// "User 'u' has exceeded the 'max_user_connections' resource (...)".
		// The resource is read from the last such phrase, after the user
		// name, which can be anything.
		const phrase = " has exceeded the '"
		i := strings.LastIndex(myErr.Message, phrase)
		return i >= 0 && strings.HasPrefix(myErr.Message[i+len(phrase):], "max_user_connections' ")
	}
	return false
}

// retriedError is a retryable error that doRetry has given up retrying, so
// that a doRetry around it doesn't retry it again. See isRetryable.
type retriedError struct {
	error
}

// Unwrap returns the error that was retried.
func (e *retriedError) Unwrap() error {
	return e.error
}

// isRetryable reports whether doRetry retries err: a too-many-connections
// error (see isErrTooManyConnections) that a doRetry inside it hasn't already
// given up on.
func isRetryable(err error) bool {
	var re *retriedError
	return isErrTooManyConnections(err) && !errors.As(err, &re)
}
