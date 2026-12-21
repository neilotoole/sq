package databricks

import (
	"context"
	"errors"

	dbsqlerr "github.com/databricks/databricks-sql-go/v2/errors"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// sqlStateTableNotFound is the SQLSTATE of error class
// TABLE_OR_VIEW_NOT_FOUND.
const sqlStateTableNotFound = "42P01"

// sqlStateSchemaNotFound is the SQLSTATE of error class SCHEMA_NOT_FOUND. It's
// shared by other classes, such as AMBIGUOUS_REFERENCE, FIELD_NOT_FOUND and a
// missing catalog, so it means a missing schema only for DESCRIBE SCHEMA of a
// schema in the session's catalog, which exists (see checkSchemaExists).
const sqlStateSchemaNotFound = "42704"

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

// realTimeError is the error of a connection to a Real-Time warehouse. Such a
// warehouse rejects the Thrift protocol, and databricks-sql-go then retries on
// its kernel backend, which sq's pure-Go build doesn't include. The driver's
// error joins two errors over several lines; realTimeError replaces that text
// with one line, and unwraps to the driver's error.
type realTimeError struct {
	// err is the driver's error, wrapped by sq.
	err error

	// op is the failed operation, such as "open ping @dbx".
	op string

	// id is the warehouse ID, if known.
	id string
}

// Error implements error.
func (e *realTimeError) Error() string {
	if e.id == "" {
		return e.op + ": databricks: Real-Time warehouses aren't supported"
	}
	return e.op + ": databricks: warehouse " + e.id + " is a Real-Time warehouse, which isn't supported"
}

// Unwrap returns the driver's error.
func (e *realTimeError) Unwrap() error { return e.err }

// diagnoseOpenErr returns err, the error of the failed operation op of Open
// or Ping, with a diagnosis. sq never asks databricks-sql-go for its kernel
// backend, so an error that wraps dbsqlerr.ErrKernelNotCompiled means the
// driver fell back to it for a Real-Time warehouse: on the first connect, and
// on every later connect in the process, since the driver caches the warehouse
// as Real-Time. Otherwise the error goes to diagnoseColdStart.
func diagnoseOpenErr(ctx context.Context, p dsnParts, op string, err error) error {
	if errors.Is(err, dbsqlerr.ErrKernelNotCompiled) {
		id, _ := warehouseID(p.httpPath)
		return errz.Err(&realTimeError{err: err, op: op, id: id})
	}
	return diagnoseColdStart(ctx, p, err)
}
