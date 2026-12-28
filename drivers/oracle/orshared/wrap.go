// Package orshared holds Oracle error translation shared by database/sql
// wire drivers (e.g. go-ora).
package orshared

import (
	"errors"

	goora "github.com/sijms/go-ora/v2/network"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// Oracle error codes used by Wrap and HasErrCode. Wrap maps
// ErrCodeTableNotFound and ErrCodeNotAllowedHere to driver.NotExistError, but
// not ErrCodeInvalidIdentifier, which is usually about a column, not a table.
const (
	ErrCodeTableNotFound          = 942  // ORA-00942: table or view does not exist
	ErrCodeInvalidIdentifier      = 904  // ORA-00904: invalid identifier
	ErrCodeInsufficientPrivileges = 1031 // ORA-01031: insufficient privileges

	// ErrCodeNotAllowedHere is ORA-04044: procedure, function, package, or
	// type is not allowed here. A query gets it for a name, in place of a
	// table, that resolves to such an object, such as the public synonym JOB
	// for a type: there's no table of that name.
	ErrCodeNotAllowedHere = 4044
)

// errCode reports the ORA-NNNNN code carried by err, or 0 if err does not
// originate from a recognized Oracle wire driver.
//
// go-ora exposes the code as the exported field network.OracleError.ErrCode
// (no Code() accessor), so a method-set type assertion does not match.
func errCode(err error) int {
	if oraErr, ok := errors.AsType[*goora.OracleError](err); ok {
		return oraErr.ErrCode
	}
	return 0
}

// Wrap converts driver errors to sq error types where applicable.
func Wrap(err error) error {
	if err == nil {
		return nil
	}

	if IsErrTableNotExist(err) || HasErrCode(err, ErrCodeNotAllowedHere) {
		return driver.NewNotExistError(err, "")
	}

	return errz.Err(err)
}

// HasErrCode reports whether err is an Oracle error with the given code.
func HasErrCode(err error, code int) bool {
	if err == nil || code == 0 {
		return false
	}
	return errCode(err) == code
}

// IsErrTableNotExist reports ORA-00942.
func IsErrTableNotExist(err error) bool {
	return HasErrCode(err, ErrCodeTableNotFound)
}
