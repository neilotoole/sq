package sl3shared

import (
	"context"
	"fmt"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

// CopyTableDDL holds the statements that copy a table's definition.
type CopyTableDDL struct {
	// CreateTable creates the destination table.
	CreateTable string

	// Companions recreate the source table's indexes and triggers on the
	// destination. Run them after any data copy, so that copied triggers
	// don't fire on the copied rows.
	Companions []string
}

// BuildCopyTableDDL returns the DDL that copies fromTbl's definition to
// toTbl. It reads from db, and writes nothing to it, so a caller that
// builds the DDL before its first write leaves nothing behind when
// BuildCopyTableDDL fails.
//
// The CREATE TABLE statement is the source's own, with the table
// identifier replaced by toTbl, and with each foreign key that references
// the source table itself retargeted at the destination (gh759). Other
// foreign keys are left alone. The rewrite preserves the rest of the
// original text: constraints, DEFAULT expressions, WITHOUT ROWID, and
// comments.
//
// The source table's companions, its indexes and triggers (gh758), are
// renamed "<name>_<toTbl>", because index and trigger names are global
// within a schema. A trigger's table references are retargeted using
// SQLite's own ALTER TABLE ... RENAME, so that a reference is retargeted
// exactly where SQLite resolves it to the source table. If SQLite can't
// retarget a trigger, BuildCopyTableDDL fails with SQLite's error. See
// copyTriggers.
//
// fromTbl's name is matched as SQLite matches identifiers: ignoring ASCII
// case (gh1311).
func BuildCopyTableDDL(ctx context.Context, db sqlz.DB, fromTbl, toTbl tablefq.T) (*CopyTableDDL, error) {
	srcName, createStmt, err := buildCreateTableStmt(ctx, db, fromTbl, toTbl)
	if err != nil {
		return nil, err
	}

	companions, err := buildCompanionDDL(ctx, db, fromTbl, srcName, toTbl)
	if err != nil {
		return nil, err
	}

	return &CopyTableDDL{CreateTable: createStmt, Companions: companions}, nil
}

// buildCreateTableStmt returns the source table's name as stored in
// sqlite_master, and the CREATE TABLE statement for toTbl.
func buildCreateTableStmt(ctx context.Context, db sqlz.DB, fromTbl, toTbl tablefq.T,
) (srcName, stmt string, err error) {
	q := fmt.Sprintf("SELECT name, sql FROM %s WHERE type='table' AND name = ? COLLATE NOCASE",
		masterTable(fromTbl.Schema))
	var ogStmt string
	if err = db.QueryRowContext(ctx, q, fromTbl.Table).Scan(&srcName, &ogStmt); err != nil {
		return "", "", errz.Wrapf(err, "read DDL of {%s}", fromTbl.Table)
	}

	// Extract the table identifier with byte offsets, so that the new
	// identifier is spliced in place. strings.Replace would be fragile
	// where the identifier recurs elsewhere in the DDL, such as in CHECK
	// expressions, default literals, or column names.
	ogIdent, err := sqlparser.ExtractTableIdentFromCreateTableStmt(ogStmt)
	if err != nil {
		return "", "", err
	}
	identStart := ogIdent.TableOffset
	if ogIdent.SchemaOffset >= 0 {
		identStart = ogIdent.SchemaOffset
	}
	edits := []sqlparser.Edit{{
		Start:       identStart,
		End:         ogIdent.TableOffset + len(ogIdent.RawTable),
		Replacement: toTbl.Render(stringz.DoubleQuote),
	}}

	// Retarget self-referencing foreign keys at the destination (gh759).
	// SQLite's foreign_table grammar rule is a single any_name, with no
	// schema qualifier, so the replacement is the destination's bare table
	// identifier even when the CREATE TABLE identifier above carries a
	// schema.
	fkRefs, err := sqlparser.ExtractForeignTableRefsFromCreateTableStmt(ogStmt)
	if err != nil {
		return "", "", err
	}
	destTable := stringz.DoubleQuote(toTbl.Table)
	for _, r := range fkRefs {
		if !sqlparser.EqualIdent(r.Table, ogIdent.Table) {
			continue
		}
		edits = append(edits, sqlparser.Edit{
			Start:       r.TableOffset,
			End:         r.TableOffset + len(r.RawTable),
			Replacement: destTable,
		})
	}

	if stmt, err = sqlparser.ApplyEdits(ogStmt, edits); err != nil {
		return "", "", errz.Wrap(err, "apply DDL rewrites")
	}
	return srcName, stmt, nil
}

// namedDDL is a schema object's name and its DDL.
type namedDDL struct {
	name string
	ddl  string
}

// buildCompanionDDL returns the statements that recreate the indexes and
// triggers of table srcName on toTbl. Rows with NULL sql are automatic
// indexes (backing a UNIQUE or PRIMARY KEY constraint), which the copied
// CREATE TABLE statement recreates, so they're excluded. The tbl_name match
// ignores case: a trigger's tbl_name holds the table name as spelled in its
// ON clause, which may differ in case from the table's own (gh1311).
func buildCompanionDDL(ctx context.Context, db sqlz.DB, fromTbl tablefq.T, srcName string,
	toTbl tablefq.T,
) ([]string, error) {
	q := fmt.Sprintf("SELECT name, type, sql FROM %s WHERE tbl_name = ? COLLATE NOCASE "+
		"AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY name",
		masterTable(fromTbl.Schema))
	rows, err := db.QueryContext(ctx, q, srcName)
	if err != nil {
		return nil, errz.Wrapf(err, "read companions of {%s}", srcName)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var indexes, triggers []namedDDL
	for rows.Next() {
		var name, typ, ddl string
		if err = rows.Scan(&name, &typ, &ddl); err != nil {
			return nil, errz.Err(err)
		}
		if typ == "index" {
			indexes = append(indexes, namedDDL{name: name, ddl: ddl})
		} else {
			triggers = append(triggers, namedDDL{name: name, ddl: ddl})
		}
	}
	if err = rows.Err(); err != nil {
		return nil, errz.Err(err)
	}

	destTable := stringz.DoubleQuote(toTbl.Table)
	stmts := make([]string, 0, len(indexes)+len(triggers))
	for _, idx := range indexes {
		stmt, rewriteErr := sqlparser.RewriteCreateIndexStmt(idx.ddl, companionIdent(toTbl, idx.name), destTable)
		if rewriteErr != nil {
			return nil, errz.Wrapf(rewriteErr, "rewrite index {%s}", idx.name)
		}
		stmts = append(stmts, stmt)
	}

	if len(triggers) == 0 {
		return stmts, nil
	}

	triggerStmts, err := copyTriggers(ctx, db, fromTbl.Schema, srcName, toTbl, indexes, triggers)
	if err != nil {
		return nil, errz.Wrapf(err, "copy triggers of {%s}", srcName)
	}
	return append(stmts, triggerStmts...), nil
}

// companionName returns the name of the copy of companion name: an index
// or trigger of the source table, copied to table toTbl.
func companionName(toTbl tablefq.T, name string) string {
	return name + "_" + toTbl.Table
}

// companionIdent returns the rendered identifier of the copy of companion
// name, qualified by toTbl's schema, if any.
func companionIdent(toTbl tablefq.T, name string) string {
	return tablefq.T{Schema: toTbl.Schema, Table: companionName(toTbl, name)}.
		Render(stringz.DoubleQuote)
}

// masterTable returns the rendered name of schema's sqlite_master table.
// If schema is empty, the table is unqualified, which SQLite resolves in
// the main schema.
func masterTable(schema string) string {
	return tablefq.T{Schema: schema, Table: "sqlite_master"}.Render(stringz.DoubleQuote)
}
