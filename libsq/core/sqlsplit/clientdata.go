package sqlsplit

import (
	"errors"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// clientDataError is the error of NewClientDataError.
type clientDataError struct {
	msg string
}

// Error implements error.
func (e *clientDataError) Error() string { return e.msg }

// NewClientDataError returns an error for a statement whose data the client has to send
// to the database, or has to save, in a way that sq doesn't support. For example, "COPY t
// FROM STDIN" has no data after it, or "SELECT 1 INTO OUTFILE 'a'" is only for
// ClickHouse's own client.
//
// Such a statement must not be sent to the database, although it may be valid there. The
// database could wait for the data without end, or the data would be lost without an
// error. See IsClientDataError.
func NewClientDataError(msg string) error { return errz.Err(&clientDataError{msg: msg}) }

// IsClientDataError returns true if err contains an error from NewClientDataError.
func IsClientDataError(err error) bool {
	_, ok := errors.AsType[*clientDataError](err)
	return ok
}
