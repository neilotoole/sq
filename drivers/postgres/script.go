package postgres

import (
	"context"
	"database/sql"
	"io"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

var (
	_ driver.OpenTxDetector   = (*driveri)(nil)
	_ driver.CopyInExecer     = (*driveri)(nil)
	_ driver.ScriptQueryArger = (*driveri)(nil)
)

// HasOpenTx implements driver.OpenTxDetector.
func (d *driveri) HasOpenTx(_ context.Context, conn *sql.Conn) (bool, error) {
	var open bool
	err := withPgxConn(conn, func(pgxConn *pgx.Conn) error {
		const idle = 'I'
		open = pgxConn.PgConn().TxStatus() != idle
		return nil
	})
	return open, err
}

// ExecCopyIn implements driver.CopyInExecer.
func (d *driveri) ExecCopyIn(ctx context.Context, conn *sql.Conn, stmt string, data io.Reader) (
	affected int64, err error,
) {
	err = withPgxConn(conn, func(pgxConn *pgx.Conn) error {
		tag, copyErr := pgxConn.PgConn().CopyFrom(ctx, data, stmt)
		affected = tag.RowsAffected()
		return errw(copyErr)
	})
	return affected, err
}

// ScriptQueryArgs implements driver.ScriptQueryArger. By default, pgx caches the
// columns of each query. If a script then alters a table, and repeats a query of
// it, Postgres fails with "cached plan must not change result type".
func (d *driveri) ScriptQueryArgs(conn *sql.Conn) ([]any, error) {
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
