package sl3shared

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"

	_ "github.com/mattn/go-sqlite3" // Backs the scratch database.

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

// copyTriggers returns the statements that create copies of triggers, the
// triggers of table srcName in schema srcSchema, on toTbl. srcIndexes are
// the source table's indexes, which the caller copies.
//
// A trigger body must be retargeted only where a name resolves to the
// source table, as SQLite resolves it: not where an alias or CTE has the
// same name, and with a qualifier bound to whichever FROM item has the
// column it names. Rather than reimplement SQLite's name resolution,
// copyTriggers lets SQLite do it. It loads a stand-in of the source schema
// into a private in-memory database (the scratch database), then runs
// ALTER TABLE ... RENAME there, which rewrites every reference that
// resolves to the renamed table, and fails if the renamed schema no longer
// resolves. It then renames what ALTER TABLE doesn't (the trigger itself,
// and INDEXED BY index names), and validates the result with the same
// resolution check. Nothing is written to db.
func copyTriggers(ctx context.Context, db sqlz.DB, srcSchema, srcName string, toTbl tablefq.T,
	srcIndexes, triggers []namedDDL,
) ([]string, error) {
	sc, err := openScratch(ctx)
	if err != nil {
		return nil, err
	}
	defer sc.close(ctx)

	dst := toTbl.Table
	if err = sc.loadSchema(ctx, db, srcSchema, dst); err != nil {
		return nil, err
	}
	for _, trg := range triggers {
		if err = sc.exec(ctx, trg.ddl); err != nil {
			return nil, errz.Wrapf(err, "load trigger {%s}", trg.name)
		}
	}

	renamed, err := sc.renameChecked(ctx, srcName, dst, triggers)
	if err != nil {
		return nil, err
	}

	indexIdents := make(map[string]string, len(srcIndexes))
	for _, idx := range srcIndexes {
		indexIdents[idx.name] = stringz.DoubleQuote(companionName(toTbl, idx.name))
	}

	stmts := make([]string, 0, len(triggers))
	checks := make([]string, 0, len(triggers))
	for _, trg := range triggers {
		ddl, ok := renamed[trg.name]
		if !ok {
			return nil, errz.Errorf("trigger {%s} missing after rename", trg.name)
		}
		stmt, rewriteErr := sqlparser.RewriteCreateTriggerStmt(ddl, companionIdent(toTbl, trg.name), indexIdents)
		if rewriteErr != nil {
			return nil, errz.Wrapf(rewriteErr, "rename trigger {%s}", trg.name)
		}
		stmts = append(stmts, stmt)

		// The copy that the scratch database validates is unqualified,
		// because the scratch database's main schema stands in for the
		// source's.
		check, rewriteErr := sqlparser.RewriteCreateTriggerStmt(ddl,
			stringz.DoubleQuote(companionName(toTbl, trg.name)), indexIdents)
		if rewriteErr != nil {
			return nil, errz.Wrapf(rewriteErr, "rename trigger {%s}", trg.name)
		}
		checks = append(checks, check)
	}

	if err = sc.validate(ctx, toTbl, srcIndexes, triggers, checks); err != nil {
		return nil, errz.Wrap(err, "validate copied triggers")
	}
	return stmts, nil
}

// renameChecked renames table srcName to dst in the scratch database, and
// returns the DDL of each trigger afterward, by trigger name. triggers are
// the triggers loaded into the scratch database.
//
// ALTER TABLE ... RENAME rewrites each reference that resolves to the
// table, but doesn't check what the rewritten reference resolves to.
// Where a CTE or alias named dst is in scope, the reference resolves to
// the CTE or alias instead of the table: in
//
//	SELECT id FROM (WITH dst AS (SELECT 99 AS id) SELECT id FROM widget)
//
// renaming widget to dst makes the inner SELECT read the CTE. So the
// rename goes by way of two fresh names that appear nowhere in the
// triggers, u and v: srcName to u, then u to dst, then dst to v, then back
// to dst. Renaming dst to v rewrites only the references that still
// resolve to the table. Without a capture, every u reference becomes a v
// reference; a captured reference stays dst, and the trigger differs.
//
// Where a trigger body has two FROM items named dst after the rename (an
// alias named dst, say, alongside the renamed table), SQLite can't track
// a qualifier through the rename, and the dst-to-v rename fails. Then
// renameChecked can't show that the trigger is unchanged, and fails.
func (sc *scratch) renameChecked(ctx context.Context, srcName, dst string, triggers []namedDDL,
) (map[string]string, error) {
	texts := make([]string, 0, len(triggers)+1)
	for _, trg := range triggers {
		texts = append(texts, trg.ddl)
	}
	u, err := sc.freshName(ctx, "sq_copy_src", texts)
	if err != nil {
		return nil, err
	}
	texts = append(texts, u)
	v, err := sc.freshName(ctx, "sq_copy_dst", texts)
	if err != nil {
		return nil, err
	}

	rename := func(from, to string) error {
		return sc.exec(ctx, fmt.Sprintf("ALTER TABLE %s RENAME TO %s",
			stringz.DoubleQuote(from), stringz.DoubleQuote(to)))
	}

	if err = rename(srcName, u); err != nil {
		return nil, err
	}
	viaU, err := sc.triggerDDL(ctx)
	if err != nil {
		return nil, err
	}
	if err = rename(u, dst); err != nil {
		return nil, err
	}
	renamed, err := sc.triggerDDL(ctx)
	if err != nil {
		return nil, err
	}

	if err = rename(dst, v); err != nil {
		return nil, errz.Wrapf(err,
			"check that a CTE or alias named {%s} doesn't hide the copied table", dst)
	}
	viaV, err := sc.triggerDDL(ctx)
	if err != nil {
		return nil, err
	}
	for _, trg := range triggers {
		if viaV[trg.name] != strings.ReplaceAll(viaU[trg.name], u, v) {
			return nil, errz.Errorf(
				"in trigger {%s}, a CTE or alias named {%s} would hide the copied table", trg.name, dst,
			)
		}
	}

	if err = rename(v, dst); err != nil {
		return nil, err
	}
	return renamed, nil
}

// freshName returns a name, starting with prefix, that no object in the
// scratch database has, and that doesn't occur in any of texts, ignoring
// ASCII case.
func (sc *scratch) freshName(ctx context.Context, prefix string, texts []string) (string, error) {
	existing, err := sc.names(ctx)
	if err != nil {
		return "", err
	}
	folded := make([]string, len(texts))
	for i, s := range texts {
		folded[i] = foldIdent(s)
	}
	inUse := func(name string) bool {
		if existing[name] {
			return true
		}
		for _, s := range folded {
			if strings.Contains(s, name) {
				return true
			}
		}
		return false
	}

	name := prefix
	for i := 1; inUse(name); i++ {
		name = fmt.Sprintf("%s_%d", prefix, i)
	}
	return name, nil
}

// scratch is a private in-memory SQLite database.
type scratch struct {
	db   *sql.DB
	conn *sql.Conn

	// cols maps each stand-in table's folded name (see foldIdent) to its
	// column names.
	cols map[string][]string
}

// openScratch opens a scratch database. Each connection to ":memory:" is a
// separate database, so all work uses a single connection.
func openScratch(ctx context.Context) (*scratch, error) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return nil, errz.Wrap(err, "open scratch database")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		lg.WarnIfCloseError(lg.FromContext(ctx), "close scratch database", db)
		return nil, errz.Wrap(err, "open scratch database")
	}
	sc := &scratch{db: db, conn: conn, cols: map[string][]string{}}

	// ALTER TABLE ... RENAME rewrites trigger bodies only when
	// legacy_alter_table is off. That's SQLite's default, but some builds
	// change it (macOS's sqlite3 shell turns it on), so don't depend on it.
	if err = sc.exec(ctx, "PRAGMA legacy_alter_table = OFF"); err != nil {
		sc.close(ctx)
		return nil, err
	}
	return sc, nil
}

func (sc *scratch) close(ctx context.Context) {
	log := lg.FromContext(ctx)
	lg.WarnIfCloseError(log, "close scratch connection", sc.conn)
	lg.WarnIfCloseError(log, "close scratch database", sc.db)
}

func (sc *scratch) exec(ctx context.Context, stmt string) error {
	_, err := sc.conn.ExecContext(ctx, stmt)
	return errz.Err(err)
}

// virtualTableRegex matches the start of a CREATE VIRTUAL TABLE statement.
var virtualTableRegex = regexp.MustCompile(`(?i)^\s*CREATE\s+VIRTUAL\s+TABLE\b`)

// schemaObject is a row of sqlite_master.
type schemaObject struct {
	typ     string
	name    string
	tblName string
	ddl     string
}

// loadSchema loads a stand-in of db's schema srcSchema into the scratch
// database: every table and view, and every index. Name resolution needs
// names and columns, not the real DDL, and the real DDL can fail in the
// scratch database (a custom collation in a column definition, or a CHECK
// constraint calling an app-defined function). So each table and view
// becomes a plain table with the same columns, which also makes rowid
// resolve. That includes SQLite's internal tables that a trigger can read,
// such as sqlite_sequence and sqlite_stat1.
//
// Nothing is loaded under the name dst. If db has an object of that name,
// the caller fails when it creates the destination table.
//
// Other tables' triggers aren't loaded, because one broken trigger anywhere
// in the schema would make ALTER TABLE ... RENAME fail.
func (sc *scratch) loadSchema(ctx context.Context, db sqlz.DB, srcSchema, dst string) error {
	pragmaSchema := srcSchema
	if pragmaSchema == "" {
		pragmaSchema = "main"
	}

	objs, err := listSchemaObjects(ctx, db, srcSchema)
	if err != nil {
		return err
	}

	// Virtual tables come first, because creating one also creates its
	// shadow tables (such as docs_data for an FTS5 table docs), which are
	// listed in sqlite_master as ordinary tables.
	for _, obj := range objs {
		if obj.typ == "table" && !sqlparser.EqualIdent(obj.name, dst) && virtualTableRegex.MatchString(obj.ddl) {
			sc.loadVirtualTable(ctx, db, obj, pragmaSchema)
		}
	}

	cols := standInColumns(ctx, db, srcSchema, pragmaSchema, objs)

	existing, err := sc.names(ctx)
	if err != nil {
		return err
	}

	for _, obj := range objs {
		if obj.typ != "table" && obj.typ != "view" {
			continue
		}
		key := foldIdent(obj.name)
		colNames := cols[key]
		if existing[key] || len(colNames) == 0 || sqlparser.EqualIdent(obj.name, dst) {
			continue
		}
		if err = sc.createStandIn(ctx, obj.name, colNames); err != nil {
			return err
		}
	}

	for _, obj := range objs {
		if obj.typ == "index" {
			sc.loadIndex(ctx, obj.name, obj.tblName, obj.ddl)
		}
	}
	return nil
}

// loadVirtualTable loads virtual table obj into the scratch database: its
// real DDL, if the scratch database has the module; otherwise a stand-in
// with its columns, as db reports them if db has the module (the rqlite
// server may, for example), or else as its module arguments declare them
// (see moduleColumns). If neither works, it loads nothing, and a trigger
// that references the virtual table fails the rename with "no such table".
func (sc *scratch) loadVirtualTable(ctx context.Context, db sqlz.DB, obj schemaObject, pragmaSchema string) {
	log := lg.FromContext(ctx)
	err := sc.exec(ctx, obj.ddl)
	if err == nil {
		return
	}
	log.Debug("Scratch database can't create virtual table", lga.Table, obj.name, lga.Err, err)

	colNames, err := tableColumns(ctx, db, obj.name, pragmaSchema)
	if err != nil || len(colNames) == 0 {
		log.Debug("Can't read virtual table's columns", lga.Table, obj.name, lga.Err, err)
		if colNames = moduleColumns(obj.name, obj.ddl); len(colNames) == 0 {
			return
		}
	}
	if err = sc.createStandIn(ctx, obj.name, colNames); err != nil {
		log.Debug("Can't create virtual table stand-in", lga.Table, obj.name, lga.Err, err)
	}
}

// loadIndex creates index name on table tblName's stand-in from its real
// DDL, so that INDEXED BY clauses resolve. If the DDL fails in the scratch
// database (for example, an expression index calling an app-defined
// function), loadIndex falls back to an index of the same name on the
// table's first column, which is enough for INDEXED BY to resolve.
func (sc *scratch) loadIndex(ctx context.Context, name, tblName, ddl string) {
	if err := sc.exec(ctx, ddl); err == nil {
		return
	}
	colNames := sc.cols[foldIdent(tblName)]
	if len(colNames) == 0 {
		return
	}
	stmt := fmt.Sprintf("CREATE INDEX %s ON %s (%s)", stringz.DoubleQuote(name),
		stringz.DoubleQuote(tblName), stringz.DoubleQuote(colNames[0]))
	if err := sc.exec(ctx, stmt); err != nil {
		lg.FromContext(ctx).Debug("Can't create index stand-in", lga.Name, name, lga.Err, err)
	}
}

// createStandIn creates a plain table name with columns colNames.
func (sc *scratch) createStandIn(ctx context.Context, name string, colNames []string) (err error) {
	quoted := make([]string, len(colNames))
	for i, c := range colNames {
		quoted[i] = stringz.DoubleQuote(c)
	}

	if strings.HasPrefix(foldIdent(name), "sqlite_") {
		// SQLite reserves names starting with sqlite_ for the internal
		// tables it creates itself, such as sqlite_sequence and the
		// sqlite_stat tables that ANALYZE writes. writable_schema lifts
		// that, and works whether or not this build of SQLite would create
		// the table (sqlite_stat4 needs build tag sqlite_stat4).
		if err = sc.exec(ctx, "PRAGMA writable_schema = ON"); err != nil {
			return err
		}
		defer func() {
			if offErr := sc.exec(ctx, "PRAGMA writable_schema = OFF"); err == nil {
				err = offErr
			}
		}()
	}

	stmt := fmt.Sprintf("CREATE TABLE %s (%s)", stringz.DoubleQuote(name), strings.Join(quoted, ", "))
	if err = sc.exec(ctx, stmt); err != nil {
		return errz.Wrapf(err, "create stand-in for {%s}", name)
	}
	sc.cols[foldIdent(name)] = colNames
	return nil
}

// triggerDDL returns the DDL of each trigger in the scratch database, by
// trigger name.
func (sc *scratch) triggerDDL(ctx context.Context) (map[string]string, error) {
	rows, err := sc.conn.QueryContext(ctx, "SELECT name, sql FROM sqlite_master WHERE type = 'trigger'")
	if err != nil {
		return nil, errz.Err(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	ddl := map[string]string{}
	for rows.Next() {
		var name, stmt string
		if err = rows.Scan(&name, &stmt); err != nil {
			return nil, errz.Err(err)
		}
		ddl[name] = stmt
	}
	return ddl, errz.Err(rows.Err())
}

// names returns the folded names (see foldIdent) of every table, view and
// index in the scratch database.
func (sc *scratch) names(ctx context.Context) (map[string]bool, error) {
	rows, err := sc.conn.QueryContext(ctx, "SELECT name FROM sqlite_master")
	if err != nil {
		return nil, errz.Err(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, errz.Err(err)
		}
		names[foldIdent(name)] = true
	}
	return names, errz.Err(rows.Err())
}

// unusedName returns a name, starting with prefix, that no object in the
// scratch database has.
func (sc *scratch) unusedName(ctx context.Context, prefix string) (string, error) {
	existing, err := sc.names(ctx)
	if err != nil {
		return "", err
	}
	name := prefix
	for i := 1; existing[foldIdent(name)]; i++ {
		name = fmt.Sprintf("%s_%d", prefix, i)
	}
	return name, nil
}

// validate checks the copied triggers with the same resolution check as the
// rename: it replaces the source table's triggers and indexes in the
// scratch database with their copies (checks are the copied triggers'
// DDL), then renames the destination table away and back. That catches a
// mistake in the edits made after the rename, such as an INDEXED BY left
// naming the source's index. It doesn't compile the triggers (as EXPLAIN
// would), because compiling also requires every function and collation to
// exist: an app-defined function or collation in a trigger would fail the
// copy, although the trigger is correct for the database it lives in.
func (sc *scratch) validate(ctx context.Context, toTbl tablefq.T, srcIndexes, triggers []namedDDL,
	checks []string,
) error {
	dst := toTbl.Table
	for _, trg := range triggers {
		if err := sc.exec(ctx, "DROP TRIGGER "+stringz.DoubleQuote(trg.name)); err != nil {
			return err
		}
	}
	for _, idx := range srcIndexes {
		if err := sc.exec(ctx, "DROP INDEX IF EXISTS "+stringz.DoubleQuote(idx.name)); err != nil {
			return err
		}
		name := companionName(toTbl, idx.name)
		ddl, err := sqlparser.RewriteCreateIndexStmt(idx.ddl, stringz.DoubleQuote(name),
			stringz.DoubleQuote(dst))
		if err != nil {
			return errz.Wrapf(err, "rewrite index {%s}", idx.name)
		}
		sc.loadIndex(ctx, name, dst, ddl)
	}
	for _, check := range checks {
		if err := sc.exec(ctx, check); err != nil {
			return err
		}
	}

	tmp, err := sc.unusedName(ctx, "sq_copy_check")
	if err != nil {
		return err
	}
	if err = sc.exec(ctx, fmt.Sprintf("ALTER TABLE %s RENAME TO %s",
		stringz.DoubleQuote(dst), stringz.DoubleQuote(tmp))); err != nil {
		return err
	}
	return sc.exec(ctx, fmt.Sprintf("ALTER TABLE %s RENAME TO %s",
		stringz.DoubleQuote(tmp), stringz.DoubleQuote(dst)))
}

// listSchemaObjects returns the tables, views and indexes in db's schema
// srcSchema that have DDL. Automatic indexes have none, and aren't
// returned.
func listSchemaObjects(ctx context.Context, db sqlz.DB, srcSchema string) ([]schemaObject, error) {
	q := fmt.Sprintf("SELECT type, name, tbl_name, sql FROM %s "+
		"WHERE type IN ('table', 'view', 'index') AND sql IS NOT NULL ORDER BY name",
		masterTable(srcSchema))
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errz.Wrap(err, "read schema")
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var objs []schemaObject
	for rows.Next() {
		var obj schemaObject
		if err = rows.Scan(&obj.typ, &obj.name, &obj.tblName, &obj.ddl); err != nil {
			return nil, errz.Err(err)
		}
		objs = append(objs, obj)
	}
	return objs, errz.Err(rows.Err())
}

// standInColumns returns the column names of each table and view in objs,
// except virtual tables, keyed by folded name
// (see foldIdent). It reads all of them in one query, which matters for
// rqlite, where each query is an HTTP round trip. If that query fails, for
// example because a view is broken, it reads each table and view on its
// own, and leaves out those it can't read.
func standInColumns(ctx context.Context, db sqlz.DB, srcSchema, pragmaSchema string,
	objs []schemaObject,
) map[string][]string {
	q := fmt.Sprintf(`SELECT m.name, p.name FROM %s AS m
JOIN pragma_table_xinfo(m.name, ?) AS p
WHERE m.type IN ('table', 'view') AND m.sql NOT LIKE 'CREATE VIRTUAL%%'
ORDER BY m.name, p.cid`, masterTable(srcSchema))

	cols, err := queryColumns(ctx, db, q, pragmaSchema)
	if err == nil {
		return cols
	}
	lg.FromContext(ctx).Debug("Reading columns per table", lga.Err, err)

	cols = map[string][]string{}
	for _, obj := range objs {
		if (obj.typ != "table" && obj.typ != "view") || virtualTableRegex.MatchString(obj.ddl) {
			continue
		}
		colNames, err := tableColumns(ctx, db, obj.name, pragmaSchema)
		if err != nil {
			lg.FromContext(ctx).Debug("Can't read columns", lga.Table, obj.name, lga.Err, err)
			continue
		}
		cols[foldIdent(obj.name)] = colNames
	}
	return cols
}

// queryColumns runs q, which returns (table name, column name) rows, and
// returns the column names keyed by folded table name.
func queryColumns(ctx context.Context, db sqlz.DB, q string, args ...any) (map[string][]string, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errz.Err(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	cols := map[string][]string{}
	for rows.Next() {
		var tbl, col string
		if err = rows.Scan(&tbl, &col); err != nil {
			return nil, errz.Err(err)
		}
		key := foldIdent(tbl)
		cols[key] = append(cols[key], col)
	}
	return cols, errz.Err(rows.Err())
}

// tableColumns returns the column names of table or view name, including
// hidden columns.
func tableColumns(ctx context.Context, db sqlz.DB, name, pragmaSchema string) ([]string, error) {
	cols, err := queryColumns(ctx, db, "SELECT ?, name FROM pragma_table_xinfo(?, ?) ORDER BY cid",
		name, name, pragmaSchema)
	if err != nil {
		return nil, err
	}
	return slices.Clip(cols[foldIdent(name)]), nil
}

// foldIdent folds s as SQLite folds identifiers for comparison: ASCII
// letters only. See sqlparser.EqualIdent.
func foldIdent(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
