package sqlite3

import (
	"strings"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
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
	case strings.HasPrefix(err.Error(), "no such table:"):
		// The sqlite driver always returns sqlite3.ErrError(1), so
		// we need to search by string. Needs further investigation.
		name, _ := sqlparser.NoSuchTableName(err.Error())
		return driver.NewNotExistError(err, name)
	default:
		return errz.Err(err)
	}
}
