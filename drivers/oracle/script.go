package oracle

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"fmt"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.Scripter = (*driveri)(nil)

// ScriptSupport implements driver.Scripter.
func (d *driveri) ScriptSupport() driver.ScriptSupport {
	s := &script{}
	return driver.ScriptSupport{
		Rules:    sqlsplit.Oracle(),
		Classify: s.classify,
		Start:    startScript,
		TxOpen:   scriptTxOpen,
		Check:    s.check,
	}
}

// startScript implements driver.ScriptSupport.Start. In Oracle, a transaction
// starts with the first change after the last one ended. But go-ora has the server
// commit each statement, unless it's in a transaction of database/sql. A ROLLBACK
// in the script would then do nothing. So this uses go-ora's BeginTx, which only
// turns that off, and sends nothing.
//
// When a connection closes, the server commits its transaction. So the returned
// function rolls back what the script didn't commit, as other databases do.
func startScript(conn *sql.Conn) (end func(ctx context.Context), err error) {
	var tx sqldriver.Tx
	err = conn.Raw(func(driverConn any) error {
		beginner, ok := driverConn.(sqldriver.ConnBeginTx)
		if !ok {
			return errz.Errorf("auto-commit can't be turned off for %T", driverConn)
		}
		// The context of the script isn't used, so that a canceled one doesn't matter.
		var txErr error
		tx, txErr = beginner.BeginTx(context.Background(), sqldriver.TxOptions{})
		return errw(txErr)
	})
	if err != nil {
		return nil, errz.Err(err)
	}

	return func(ctx context.Context) {
		if err := conn.Raw(func(any) error { return tx.Rollback() }); err != nil {
			lg.FromContext(ctx).Warn(lgm.TxRollback, lga.Err, err)
		}
	}, nil
}

// scriptTxOpen implements driver.ScriptSupport.TxOpen.
func scriptTxOpen(ctx context.Context, conn *sql.Conn) (bool, error) {
	var id sql.NullString
	err := conn.QueryRowContext(ctx, "SELECT DBMS_TRANSACTION.LOCAL_TRANSACTION_ID FROM dual").Scan(&id)
	return id.String != "", errw(err)
}

// script is what ScriptSupport needs to remember about one script.
type script struct {
	// schema is what the script last set CURRENT_SCHEMA to, if it did.
	schema string

	// compiled has the objects that the script compiled.
	compiled []plsqlObject
}

// plsqlObject is an object that has PL/SQL.
type plsqlObject struct {
	schema string // Empty for the schema that the script started with.
	typ    string // As in ALL_ERRORS, such as "PACKAGE BODY".
	name   string
}

// classify implements driver.ScriptSupport.Classify.
func (s *script) classify(stmt sqlsplit.Stmt) (driver.StmtClass, error) {
	// The Verb of a WITH clause can't be used. If the clause has a PL/SQL function,
	// it can be a word in that. Oracle has WITH only in front of a query.
	const with = "WITH"
	if len(stmt.Text) > len(with) && strings.EqualFold(stmt.Text[:len(with)], with) {
		return driver.StmtClass{Query: true}, nil
	}
	switch stmt.Verb {
	case "INSERT", "UPDATE", "DELETE", "MERGE":
		return driver.StmtClass{ChangesRows: true}, nil
	case "SELECT", "BEGIN", "DECLARE", "":
		// A block can return results with DBMS_SQL.RETURN_RESULT. Without a verb, it's a
		// block with a label, or a query in parentheses.
		return driver.StmtClass{Query: true}, nil
	case "CREATE", "ALTER":
		s.addCompiled(stmt)
	}
	return driver.StmtClass{}, nil
}

// addCompiled adds what stmt compiles to s.compiled, if anything.
func (s *script) addCompiled(stmt sqlsplit.Stmt) {
	toks, err := sqlsplit.Tokens(stmt.Text, sqlsplit.Oracle())
	if err != nil {
		return // It has Java or JavaScript in it.
	}
	// next returns true if toks starts with words, and skips those.
	next := func(words ...string) bool {
		if len(toks) < len(words) || !slices.EqualFunc(toks[:len(words)], words, strings.EqualFold) {
			return false
		}
		toks = toks[len(words):]
		return true
	}
	// name returns the name that toks starts with, and skips it.
	name := func() (name string) {
		if len(toks) > 0 {
			name, toks = toks[0], toks[1:]
		}
		if strings.HasPrefix(name, `"`) {
			return strings.Trim(name, `"`)
		}
		return strings.ToUpper(name)
	}

	isAlter := next("ALTER")
	if isAlter && next("SESSION", "SET") {
		for ; len(toks) > 0; toks = toks[1:] {
			if next("CURRENT_SCHEMA", "=") {
				s.schema = name()
				return
			}
		}
		return
	}
	if !isAlter {
		next("CREATE")
		next("OR", "REPLACE")
		_ = next("EDITIONABLE") || next("NONEDITIONABLE")
	}

	obj := plsqlObject{schema: s.schema, typ: name()}
	switch obj.typ {
	case "FUNCTION", "PROCEDURE", "PACKAGE", "TRIGGER", "TYPE":
	default:
		return
	}
	hasBody := obj.typ == "PACKAGE" || obj.typ == "TYPE"
	if !isAlter && hasBody && next("BODY") {
		obj.typ += " BODY"
	}
	_ = next("IF", "NOT", "EXISTS") || next("IF", "EXISTS")
	obj.name = name()
	if next(".") {
		obj.schema, obj.name = obj.name, name()
	}
	if isAlter && !next("COMPILE") {
		return
	}

	s.compiled = append(s.compiled, obj)
	if isAlter && hasBody {
		obj.typ += " BODY"
		s.compiled = append(s.compiled, obj)
	}
}

// check implements driver.ScriptSupport.Check. If PL/SQL doesn't compile, Oracle
// still creates the object. The statement succeeds, with a warning that go-ora
// doesn't pass on. So this looks for the errors of what the script compiled.
func (s *script) check(ctx context.Context, conn *sql.Conn) error {
	if len(s.compiled) == 0 {
		return nil
	}
	startSchema := "CURRENT_SCHEMA"
	if s.schema != "" {
		startSchema = "SESSION_USER"
	}
	rows, err := conn.QueryContext(ctx, `SELECT CASE owner WHEN SYS_CONTEXT('USERENV', '`+startSchema+`')
  THEN 1 ELSE 0 END, owner, type, name, line, text
FROM all_errors WHERE attribute = 'ERROR' ORDER BY owner, type, name, sequence`)
	if err != nil {
		return errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	first := map[plsqlObject]string{} // The first error of each object.
	for rows.Next() {
		var (
			obj     plsqlObject
			isStart int // 1 or 0.
			line    int
			text    string
		)
		if err = rows.Scan(&isStart, &obj.schema, &obj.typ, &obj.name, &line, &text); err != nil {
			return errw(err)
		}
		msg := fmt.Sprintf("line %d: %s", line, strings.TrimSpace(text))
		for _, o := range []plsqlObject{obj, {typ: obj.typ, name: obj.name}} {
			if _, ok := first[o]; !ok && (o.schema != "" || isStart == 1) {
				first[o] = msg
			}
		}
	}
	if err = rows.Err(); err != nil {
		return errw(err)
	}

	for _, obj := range s.compiled {
		if msg, ok := first[obj]; ok {
			return errz.Errorf("%s %s has compilation errors: %s", strings.ToLower(obj.typ), obj.name, msg)
		}
	}
	return nil
}
