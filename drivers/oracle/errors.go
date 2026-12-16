package oracle

import (
	"errors"
	"strings"

	goora "github.com/sijms/go-ora/v2/network"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/oracle/orshared"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// queryError classifies ORA-00904 only when Oracle points at a projected alias in
// GROUP BY or HAVING. ORA-00904 alone could be any misspelled identifier.
func queryError(rc *render.Context, handle, sql string, err error) error {
	const minVersion = "v23.0.0"
	if !semver.IsValid(rc.DBSemver) || semver.Compare(rc.DBSemver, minVersion) >= 0 {
		return err
	}
	ora, ok := errors.AsType[*goora.OracleError](err)
	if !ok || ora.ErrCode != orshared.ErrCodeInvalidIdentifier {
		return err
	}

	// ErrPos is a zero-based byte offset into the complete statement,
	// even when the clause belongs to an inner SELECT.
	pos := ora.ErrPos()
	if pos <= 0 || pos >= len(sql) || sql[pos-1] == '.' {
		return err
	}
	for _, alias := range rc.GroupAliases {
		end := pos + len(alias.Identifier)
		if pos < alias.Start || end > alias.End || !strings.HasPrefix(sql[pos:], alias.Identifier) {
			continue
		}
		// A qualifier in "T"."COL" or a prefix of an escaped identifier
		// such as "T""COL" isn't a reference to "T".
		if end < len(sql) && (sql[end] == '.' || sql[end] == '"') {
			continue
		}
		return errz.Err(&driver.FeatureUnavailableError{
			Driver:      drivertype.Oracle,
			Handle:      handle,
			Feature:     "SELECT aliases in " + alias.Clause,
			Reason:      driver.ReasonVersion,
			DBMS:        "Oracle",
			DBSemver:    rc.DBSemver,
			MinDBSemver: minVersion,
			Err:         errz.WithHuman(err, strings.TrimSpace(ora.ErrMsg)),
		})
	}
	return err
}

// errw wraps Oracle errors, converting them to SQ error types.
func errw(err error) error {
	return orshared.Wrap(err)
}

// hasErrCode checks if error matches Oracle error code.
func hasErrCode(err error, code int) bool {
	return orshared.HasErrCode(err, code)
}

// isErrTableNotExist checks for ORA-00942.
func isErrTableNotExist(err error) bool {
	return orshared.IsErrTableNotExist(err)
}
