package postgres

import (
	"context"
	"database/sql"
	"io"
	"strings"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	return driver.ScriptSupport{
		Rules:     sqlsplit.Postgres(),
		Classify:  classifyStmt,
		TxOpen:    txOpen,
		CopyIn:    copyIn,
		QueryArgs: scriptQueryArgs,
	}
}

// classifyStmt implements driver.ScriptSupport.Classify.
func classifyStmt(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	if s := stmt.Verb; s == "SELECT" && len(stmt.Text) >= len(s) && strings.EqualFold(stmt.Text[:len(s)], s) {
		// "SELECT a INTO t FROM u" creates a table. A name can be INTO only in quotes. After
		// a WITH, which this isn't for, it could be that of an INSERT.
		isInto, err := sqlsplit.HasWord(stmt, sqlsplit.Postgres(), "INTO")
		return driver.StmtClass{Query: !isInto}, err
	}
	if stmt.Verb != "COPY" {
		return driver.DefaultStmtClass(stmt, dialect.DefaultExecModeFor), nil
	}
	intoTable, toStdout, err := sqlsplit.CopyTarget(stmt, sqlsplit.Postgres())
	if err == nil && toStdout {
		err = errz.New("COPY ... TO STDOUT is not supported")
	}
	return driver.StmtClass{ChangesRows: intoTable}, err
}

// txOpen implements driver.ScriptSupport.TxOpen.
func txOpen(_ context.Context, conn *sql.Conn) (open bool, err error) {
	err = withPgxConn(conn, func(pgxConn *pgx.Conn) error {
		const idle = 'I'
		open = pgxConn.PgConn().TxStatus() != idle
		return nil
	})
	return open, err
}

// copyIn implements driver.ScriptSupport.CopyIn.
func copyIn(ctx context.Context, conn *sql.Conn, stmt string, data io.Reader) (affected int64, err error) {
	err = withPgxConn(conn, func(pgxConn *pgx.Conn) error {
		tag, copyErr := pgxConn.PgConn().CopyFrom(ctx, data, stmt)
		affected = tag.RowsAffected()
		return errw(copyErr)
	})
	return affected, err
}

// scriptQueryArgs implements driver.ScriptSupport.QueryArgs. By default, pgx
// caches the columns of each query. If a script then alters a table, and repeats
// a query of it, Postgres fails with "cached plan must not change result type".
func scriptQueryArgs(conn *sql.Conn) ([]any, error) {
	var args []any
	err := withPgxConn(conn, func(pgxConn *pgx.Conn) error {
		// The other modes don't cache anything. One of those can be set in the
		// location, because a proxy such as PgBouncer needs it.
		mode := pgxConn.Config().DefaultQueryExecMode
		if mode == pgx.QueryExecModeCacheStatement || mode == pgx.QueryExecModeCacheDescribe {
			args = []any{pgx.QueryExecModeDescribeExec}
		}
		return nil
	})
	return args, err
}

// withPgxConn calls fn with the pgx connection of conn.
func withPgxConn(conn *sql.Conn, fn func(pgxConn *pgx.Conn) error) error {
	return errz.Err(conn.Raw(func(driverConn any) error {
		stdlibConn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return errz.Errorf("unexpected Postgres connection type %T", driverConn)
		}
		return fn(stdlibConn.Conn())
	}))
}
