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
	}, isUnreadableErr)
}
