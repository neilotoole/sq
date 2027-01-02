package postgres

import (
	"context"
	"database/sql"
	"io"
	"strings"

	pgx "github.com/jackc/pgx/v5"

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
		return driver.StmtClass{Query: !isInto, ChangesRows: isInto}, err
	}
	switch stmt.Verb {
	case "SELECT":
		// If "WITH x AS (SELECT 1) SELECT * INTO t FROM x" is run as a query, its number of
		// affected rows is lost.
		return driver.StmtClass{Query: true, Uncounted: true}, nil
	case "COPY":
	case "CREATE":
		// "CREATE TABLE t AS SELECT 1" has a number of affected rows. For others, it's zero.
		return driver.StmtClass{ChangesRows: true}, nil
	case "DO", "TRUNCATE":
		// Postgres doesn't count the rows that a block changes, or that TRUNCATE deletes.
		return driver.StmtClass{Uncounted: true}, nil
	default:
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
func txOpen(_ context.Context, sqlConn *sql.Conn) (open bool, err error) {
	err = withConn(sqlConn, func(c *conn) error {
		open = c.inTx()
		return nil
	})
	return open, err
}

// copyIn implements driver.ScriptSupport.CopyIn.
func copyIn(ctx context.Context, sqlConn *sql.Conn, stmt string, data io.Reader) (affected int64, err error) {
	err = withConn(sqlConn, func(c *conn) error {
		inTx := c.inTx()
		tag, copyErr := c.Conn().PgConn().CopyFrom(ctx, &cancelReader{ctx: ctx, r: data}, stmt)
		affected = tag.RowsAffected()
		return errw(canceledErr(ctx, stmt, inTx, copyErr))
	})
	return affected, err
}

// cancelReader reads from r until ctx is done. Then Read returns the error of ctx,
// even if r is still waiting for data, such as what the user types.
//
// CopyFrom needs that. If the server cancels the COPY, CopyFrom waits for its reader
// to return. And while the server waits for data, it doesn't act on a request to
// cancel. The error of the reader has CopyFrom tell it that the COPY failed.
type cancelReader struct {
	ctx context.Context
	r   io.Reader
	buf []byte
}

// Read implements io.Reader.
func (c *cancelReader) Read(p []byte) (n int, err error) {
	if err = c.ctx.Err(); err != nil {
		return 0, err
	}
	// If ctx is done first, r can still write to the buffer after Read returns. So it
	// can't be p, and it isn't used again.
	if len(c.buf) < len(p) {
		c.buf = make([]byte, len(p))
	}
	buf := c.buf[:len(p)]
	type result struct {
		err error
		n   int
	}
	done := make(chan result, 1)
	go func() {
		var res result
		res.n, res.err = c.r.Read(buf)
		done <- res
	}()
	select {
	case res := <-done:
		return copy(p, buf[:res.n]), res.err
	case <-c.ctx.Done():
		return 0, c.ctx.Err()
	}
}

// scriptQueryArgs implements driver.ScriptSupport.QueryArgs. By default, pgx
// caches the columns of each query. If a script then alters a table, and repeats
// a query of it, Postgres fails with "cached plan must not change result type".
func scriptQueryArgs(sqlConn *sql.Conn) ([]any, error) {
	var args []any
	err := withConn(sqlConn, func(c *conn) error {
		// The other modes don't cache anything. One of those can be set in the
		// location, because a proxy such as PgBouncer needs it.
		mode := c.Conn().Config().DefaultQueryExecMode
		if mode == pgx.QueryExecModeCacheStatement || mode == pgx.QueryExecModeCacheDescribe {
			args = []any{pgx.QueryExecModeDescribeExec}
		}
		return nil
	})
	return args, err
}

// withConn calls fn with the driver's own connection of sqlConn.
func withConn(sqlConn *sql.Conn, fn func(c *conn) error) error {
	return errz.Err(sqlConn.Raw(func(driverConn any) error {
		c, ok := driverConn.(*conn)
		if !ok {
			return errz.Errorf("unexpected Postgres connection type %T", driverConn)
		}
		return fn(c)
	}))
}
