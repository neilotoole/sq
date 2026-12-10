package databricks

import (
	"errors"

	dbsqlerr "github.com/databricks/databricks-sql-go/errors"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// sqlStateTableNotFound is the SQLSTATE of error class
// TABLE_OR_VIEW_NOT_FOUND.
const sqlStateTableNotFound = "42P01"

// errw wraps an error returned by the database or by databricks-sql-go, so
// that the stack trace anchors at the sq call site. A table or view that
// doesn't exist is returned as a driver.NotExistError. The mapping reads only
// the error's typed SQLSTATE, never its text, so the error's Name is empty.
func errw(err error) error {
	switch {
	case err == nil:
		return nil
	case hasSQLState(err, sqlStateTableNotFound):
		return driver.NewNotExistError(err, "")
	default:
		return errz.Err(err)
	}
}

// hasSQLState reports whether err's chain has a databricks-sql-go execution
// error with SQLSTATE state.
func hasSQLState(err error, state string) bool {
	var execErr dbsqlerr.DBExecutionError
	return errors.As(err, &execErr) && execErr.SqlState() == state
}

// errUnsupported returns an error, wrapping errors.ErrUnsupported, for an
// operation that the driver doesn't support. The driver is read-only for now,
// so this covers every write operation.
func errUnsupported(op string) error {
	return errz.Wrapf(errors.ErrUnsupported, "databricks: %s", op)
}
