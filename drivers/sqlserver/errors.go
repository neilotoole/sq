package sqlserver

import (
	"errors"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// mssql error codes
//
//nolint:lll
const (
	// See: https://docs.microsoft.com/en-us/sql/relational-databases/errors-events/database-engine-events-and-errors?view=sql-server-ver15
	errCodeIdentityInsert int32 = 544
	errCodeObjectNotExist int32 = 15009
	errCodeBadObject      int32 = 208
	errCodeViewBindingErr int32 = 4413
	errCodeDeadlockVictim int32 = 1205
	errCodeObjectDenied   int32 = 229
	errCodeColumnDenied   int32 = 230
	errCodeDatabaseDenied int32 = 916
	errCodeActionDenied   int32 = 297
	errNoIdentityColumn   int32 = 7997
	errCodeDBCCObjectType int32 = 5239 // DBCC command doesn't support objects of this type.
)

// hasErrCode returns true if err (or its cause err) is
// of type mssql.Error and err.Number equals code.
func hasErrCode(err error, code int32) bool {
	if err == nil {
		return false
	}

	if msErr, ok := errors.AsType[mssql.Error](err); ok {
		return msErr.Number == code
	}

	return false
}

// isObjectVanishedErr reports whether err indicates that an object vanished
// mid-scan because of concurrent DDL. This surfaces as error 15009 ("object
// does not exist", from sp_spaceused) when the object itself is gone, as
// error 208 ("invalid object name", e.g. from the view row-count fallback's
// SELECT COUNT_BIG(*)) when it vanishes after resolution, or as error 4413
// ("could not use view or function because of binding errors") when a view's
// underlying object is what vanished. Code matching holds whether or not err
// has been wrapped (errw maps 208 to driver.NotExistError, which unwraps to
// the mssql.Error). A bare driver.NotExistError also matches: getTableMetadata
// returns one when sp_spaceused reports NULL fields for an object dropped
// mid-call. A source-wide metadata scan of a live database tolerates all of
// these rather than failing the whole scan over one dropped object.
func isObjectVanishedErr(err error) bool {
	return hasErrCode(err, errCodeObjectNotExist) ||
		hasErrCode(err, errCodeBadObject) ||
		hasErrCode(err, errCodeViewBindingErr) ||
		errz.Has[*driver.NotExistError](err)
}

// isErrReadDenied reports whether err indicates that the user isn't allowed to
// read an object (229), one of its columns (230), or a database that it reads
// from (916). Error 297 means that the object reads a dynamic management view,
// which needs a permission such as VIEW SERVER STATE. SQL Server names that
// permission in an earlier error, and go-mssqldb reports the number of the last.
func isErrReadDenied(err error) bool {
	return hasErrCode(err, errCodeObjectDenied) ||
		hasErrCode(err, errCodeColumnDenied) ||
		hasErrCode(err, errCodeDatabaseDenied) ||
		hasErrCode(err, errCodeActionDenied)
}

// isErrDeadlockVictim reports whether err is mssql error 1205: the query was
// chosen as a deadlock victim. Catalog metadata queries can lose a lock race
// against concurrent DDL; error 1205 is retryable by definition ("Rerun the
// transaction").
func isErrDeadlockVictim(err error) bool {
	return hasErrCode(err, errCodeDeadlockVictim)
}

// errw wraps any error from the db. It should be called at
// every interaction with the db. If err is nil, nil is returned.
// Certain errors will be wrapped in specific error types,
// e.g, errz.NotExistError.
func errw(err error) error {
	switch {
	case err == nil:
		return nil
	case hasErrCode(err, errCodeBadObject):
		return driver.NewNotExistError(err, "")
	default:
		if mssqlErr, ok := errors.AsType[mssql.Error](err); ok {
			return errz.Wrapf(err, "ERROR %d", mssqlErr.Number)
		}

		return errz.Err(err)
	}
}
