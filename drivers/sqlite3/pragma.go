package sqlite3

import (
	"context"
	"errors"

	sqlite3 "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/drivers/sqlite3/pragma"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

func getDBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	return pragma.Properties(ctx, db, errw, func(err error) bool {
		// The explicit read-only authorizer rejects even reads of query_only.
		sqliteErr, ok := errors.AsType[sqlite3.Error](err)
		return ok && sqliteErr.Code == sqlite3.ErrAuth
	}, isColumnCountErr)
}

// isColumnCountErr reports whether err, from a query that counts the columns of one
// view or virtual table, means that they can't be counted. It's the isColumnCountErr
// argument of [pragma.Properties].
//
// It's true for most of SQLite's codes, unlike [isUnreadableErr]. A virtual table's
// module can return any of them when SQLite opens the table, and the extended code
// that tells damage to that table from damage to the whole database is lost, because
// the query uses a pragma function.
func isColumnCountErr(err error) bool {
	sqliteErr, ok := errors.AsType[sqlite3.Error](err)
	if !ok {
		return false
	}
	switch sqliteErr.Code {
	case sqlite3.ErrBusy, sqlite3.ErrInterrupt, sqlite3.ErrNomem:
		return false
	default:
		return true
	}
}
