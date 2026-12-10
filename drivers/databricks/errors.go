package databricks

import (
	"errors"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// errw wraps an error returned by the database or by databricks-sql-go, so
// that the stack trace anchors at the sq call site.
func errw(err error) error {
	return errz.Err(err)
}

// errUnsupported returns an error, wrapping errors.ErrUnsupported, for an
// operation that the driver doesn't support. The driver is read-only for now,
// so this covers every write operation.
func errUnsupported(op string) error {
	return errz.Wrapf(errors.ErrUnsupported, "databricks: %s", op)
}
