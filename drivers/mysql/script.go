package mysql

import (
	"context"
	"database/sql"
	"strings"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// implicitCommit returns the value of dialect.Dialect.ImplicitCommit. See
// https://dev.mysql.com/doc/refman/8.4/en/implicit-commit.html.
func implicitCommit() []string {
	return []string{
		"ALTER", "ANALYZE", "BEGIN", "CACHE", "CHECK", "CREATE", "DROP", "FLUSH", "GRANT", "INSTALL", "LOCK",
		"OPTIMIZE", "RENAME", "REPAIR", "RESET", "REVOKE", "START", "TRUNCATE", "UNINSTALL",
	}
}

// execModeFor implements dialect.Dialect.ExecModeFor. Statements such as "CHECK
// TABLE t" return rows. That's also how they report an error.
func execModeFor(stmt string) (dialect.ExecMode, error) {
	first, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.MySQL()).Next()
	if err == nil {
		switch first.Verb {
		case "ANALYZE", "CACHE", "CHECK", "CHECKSUM", "HELP", "OPTIMIZE", "REPAIR":
			return dialect.ExecModeQuery, nil
		default:
		}
	}
	return dialect.DefaultExecModeFor(stmt)
}

var _ driver.OpenTxDetector = (*driveri)(nil)

// HasOpenTx implements driver.OpenTxDetector. MySQL has no function for this that
// every user can call, but it refuses to change the characteristics of a
// transaction that's in progress. This sets what is already the default for the
// next one.
func (d *driveri) HasOpenTx(ctx context.Context, conn *sql.Conn) (bool, error) {
	_, err := conn.ExecContext(ctx, "SET TRANSACTION READ WRITE")
	if hasErrCode(err, errNumTxInProgress) {
		return true, nil
	}
	return false, errw(err)
}
