package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.Scripter = (*driveri)(nil)

// errNotUTF8 is the error for a script in another encoding, such as Windows-1252.
var errNotUTF8 = errors.New("input is not UTF-8 SQL text")

// ScriptSupport implements driver.Scripter. A statement of a script is a batch, which
// can have any number of statements. See sqlsplit.SQLServer.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	batch := &batchResult{}
	return driver.ScriptSupport{
		Rules: sqlsplit.SQLServer(),
		Classify: func(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
			if !utf8.ValidString(stmt.Text) {
				// go-mssqldb would send "?" instead of each invalid byte.
				return driver.StmtClass{}, errz.Err(errNotUTF8)
			}
			switch stmt.Verb {
			case "INSERT", "UPDATE", "DELETE", "MERGE":
				batch.changesFirst = true
			default:
				batch.changesFirst = false
			}
			return driver.StmtClass{Query: true, ChangesRows: true}, nil
		},
		TxOpen:    txOpen,
		QueryArgs: func(*sql.Conn) ([]any, error) { return []any{batch}, nil },
		Affected:  func() int64 { return batch.affected },
		ErrLine:   scriptErrLine,
	}
}

// txOpen implements driver.ScriptSupport.TxOpen.
func txOpen(ctx context.Context, conn *sql.Conn) (open bool, err error) {
	var count int
	err = conn.QueryRowContext(ctx, "SELECT @@TRANCOUNT").Scan(&count)
	return count > 0, errw(err)
}

// scriptErrLine implements driver.ScriptSupport.ErrLine. The server numbers the lines
// of an error from the start of the batch, or of the procedure that it's in.
func scriptErrLine(stmt sqlsplit.Stmt, err error) int {
	if errors.Is(err, errNotUTF8) {
		valid := stmt.Text
		for i, r := range stmt.Text {
			if _, size := utf8.DecodeRuneInString(stmt.Text[i:]); r == utf8.RuneError && size == 1 {
				valid = stmt.Text[:i]
				break
			}
		}
		return stmt.TextLine + strings.Count(valid, "\n")
	}
	msErr, ok := errors.AsType[mssql.Error](err)
	if !ok || msErr.ProcName != "" || msErr.LineNo < 1 {
		return 0
	}
	line := int(msErr.LineNo)
	if line > strings.Count(stmt.Text, "\n")+1 {
		return 0 // It's that of a batch that EXEC ran.
	}
	return stmt.TextLine + line - 1
}
