package postgres

import (
	"context"
	"database/sql"
	"io"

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
		TxState:   txState,
		CopyIn:    copyIn,
		QueryArgs: scriptQueryArgs,
	}
}

// classifyStmt implements driver.ScriptSupport.Classify.
func classifyStmt(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	rules := sqlsplit.Postgres()
	if stmt.Verb != "COPY" {
		class := driver.DefaultStmtClass(stmt, dialect.DefaultExecModeFor)
		var err error
		if class.Query && !class.ChangesRows {
			class.MayChangeRows, err = driver.QueryMayChangeRows(stmt, rules)
		}
		return class, err
	}
	intoTable, toStdout, err := sqlsplit.CopyTarget(stmt, rules)
	if err == nil && toStdout {
		err = errz.New("COPY ... TO STDOUT is not supported")
	}
	return driver.StmtClass{ChangesRows: intoTable}, err
}

// txState implements driver.ScriptSupport.TxState.
func txState(_ context.Context, conn *sql.Conn) (state driver.TxState, err error) {
	err = withPgxConn(conn, func(pgxConn *pgx.Conn) error {
		const idle = 'I'
		if pgxConn.PgConn().TxStatus() != idle {
			state = driver.TxOpen
		}
		return nil
	})
	return state, err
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
