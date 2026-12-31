package mysql

import (
	"errors"
	"fmt"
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
	// errNumTxInProgress is ER_CANT_CHANGE_TX_CHARACTERISTICS: "Transaction
	// characteristics can't be changed while a transaction is in progress".
	errNumTxInProgress = uint16(1568)
	// errNumUnknownSysVar is ER_UNKNOWN_SYSTEM_VARIABLE: "Unknown system variable
	// 'X'".
	errNumUnknownSysVar = uint16(1193)
	// errNumUnknownColumn is ER_BAD_FIELD_ERROR: "Unknown column 'X' in 'field list'".
	errNumUnknownColumn = uint16(1054)
	// errNumUnknownTable is ER_UNKNOWN_TABLE: "Unknown table 'X' in Y". MySQL 5.6
	// returns this (rather than 1146) for a missing information_schema table,
	// such as CHECK_CONSTRAINTS.
	errNumUnknownTable = uint16(1109)
	// errNumQueryInterrupted is ER_QUERY_INTERRUPTED: "Query execution was
	// interrupted". It's what a statement that was stopped with KILL QUERY returns.
	errNumQueryInterrupted = uint16(1317)
	// errNumConnKilled is MariaDB's ER_CONNECTION_KILLED, and errNumSessionKilled
	// is MySQL's ER_SESSION_WAS_KILLED: "The session was killed".
	errNumConnKilled    = uint16(1927)
	errNumSessionKilled = uint16(3169)
	// errNumClientTimeout is ER_CLIENT_INTERACTION_TIMEOUT: "The client was
	// disconnected by the server because of inactivity".
	errNumClientTimeout = uint16(4031)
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
		return userLimitResource(myErr.Message) == "max_user_connections"
	}
	return false
}

// userLimitResource returns the resource named in msg, the message of an
// ER_USER_LIMIT_REACHED (1226) error, such as max_user_connections, or
// max_questions on MySQL and max_queries_per_hour on MariaDB for an hourly
// limit. The message is in the server's lc_messages language, such as
// "User 'u' has exceeded the 'max_questions' resource (current value: 1)"
// or "Benutzer 'u' hat die Ressourcenbeschränkung 'max_questions'
// überschritten (aktueller Wert: 1)". In every language MySQL 8.4 and
// MariaDB 12 have, the user name is quoted first and the resource last, so
// the resource is the last quoted text, whatever the user name holds.
func userLimitResource(msg string) string {
	end := strings.LastIndexByte(msg, '\'')
	if end <= 0 {
		return ""
	}
	start := strings.LastIndexByte(msg[:end], '\'')
	if start < 0 {
		return ""
	}
	return msg[start+1 : end]
}

// causeErr returns the error to return for err, which an operation returned
// after its context ended with cause: err itself if it wraps cause, keeping
// its stack trace, and otherwise cause, wrapped with errz. A read that
// returns a generic context.Canceled, or an error that's otherwise tolerated,
// for a context ended with a custom cause doesn't wrap it.
func causeErr(err, cause error) error {
	if err != cause && errors.Is(err, cause) { //nolint:errorlint // Identity: cause itself has no stack.
		return err
	}
	return errz.Err(cause)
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

// Format implements fmt.Formatter, formatting the error that was retried,
// so that %+v prints its stack trace (see errz).
func (e *retriedError) Format(s fmt.State, verb rune) {
	_, _ = fmt.Fprintf(s, fmt.FormatString(s, verb), e.error)
}

// isRetryable reports whether doRetry retries err: a too-many-connections
// error (see isErrTooManyConnections) that a doRetry inside it hasn't already
// given up on.
func isRetryable(err error) bool {
	var re *retriedError
	return isErrTooManyConnections(err) && !errors.As(err, &re)
}
