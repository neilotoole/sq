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
		// After a WITH, which this isn't for, an INTO could be that of an INSERT.
		isInto, err := isSelectInto(stmt)
		return driver.StmtClass{Query: !isInto}, err
	}
	if stmt.Verb != "COPY" {
		return driver.DefaultStmtClass(stmt, dialect.DefaultExecModeFor), nil
	}
	intoTable, toStdout, err := sqlsplit.CopyTarget(stmt, sqlsplit.Postgres())
	if err == nil && toStdout {
		err = sqlsplit.NewClientDataError("COPY ... TO STDOUT is not supported")
	}
	return driver.StmtClass{ChangesRows: intoTable}, err
}

// isSelectInto returns true if stmt, which starts with SELECT, creates a table, as in
// "SELECT a INTO t FROM u".
func isSelectInto(stmt sqlsplit.Stmt) (bool, error) {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.Postgres())
	if err != nil {
		return false, err
	}
	depth := 0
	for i, tok := range toks {
		switch {
		case tok == "(":
			depth++
		case tok == ")":
			depth--
		case depth > 0 || !strings.EqualFold(tok, "INTO"):
			// In parentheses, INTO can only be a name, as in "xmlelement(name into)".
		case toks[i-1] != "." && !strings.EqualFold(toks[i-1], "AS"):
			// After one of those, it would be a name too.
			return true, nil
		}
	}
	return false, nil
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
