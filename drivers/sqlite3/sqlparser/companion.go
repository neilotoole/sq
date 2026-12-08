package sqlparser

import (
	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser/sqlite"
	"github.com/neilotoole/sq/libsq/ast/antlrz"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// This file implements DDL rewrites for a table's companion objects:
// the indexes and triggers that accompany a table as separate
// sqlite_master rows. When a table is copied, its companion DDL must be
// re-targeted at the copy: the companion's own name must change (index
// and trigger names are schema-global in SQLite) and its table
// references must point at the destination table. A trigger body's
// table references are retargeted by SQLite itself, not here: see
// sl3shared.BuildCopyTableDDL.

func parseCreateIndexStmt(input string) (*sqlite.Create_index_stmtContext, error) {
	tree, err := parseRule(input, func(p *sqlite.SQLiteParser) antlr.ParserRuleContext {
		return p.Create_index_stmt()
	}, true)
	if err != nil {
		return nil, err
	}
	return tree.(*sqlite.Create_index_stmtContext), nil
}

// parseCreateTriggerStmt parses only in LL mode, not two-stage: trigger
// bodies commonly fail the SLL stage, e.g. on a function call such as
// DATETIME('NOW'), and then the SLL attempt is wasted work. Every Sakila
// trigger takes the LL retry, and two-stage parsing made them slower. See
// #1520.
func parseCreateTriggerStmt(input string) (*sqlite.Create_trigger_stmtContext, error) {
	tree, err := parseRule(input, func(p *sqlite.SQLiteParser) antlr.ParserRuleContext {
		return p.Create_trigger_stmt()
	}, false)
	if err != nil {
		return nil, err
	}
	return tree.(*sqlite.Create_trigger_stmtContext), nil
}

// RewriteCreateIndexStmt rewrites a CREATE INDEX statement (as read from
// sqlite_master) so that it applies to a different table. The index's own
// identifier, including any schema qualifier, is replaced with
// newIndexIdent, and the ON <table> target is replaced with
// newTableIdent.
//
// Both replacement arguments must be pre-rendered SQL identifier text
// (i.e. already quoted as needed). newIndexIdent may carry a schema
// qualifier (`"sch"."idx_copy"`); newTableIdent must be a bare table
// identifier because SQLite's CREATE INDEX ... ON clause does not accept
// a schema qualifier (the table is resolved in the index's own schema).
//
// Column references in the indexed-column list and in a partial index's
// WHERE clause are left untouched: SQLite does not permit table-qualified
// references there, so they cannot name the source table.
func RewriteCreateIndexStmt(stmt, newIndexIdent, newTableIdent string) (string, error) {
	stmtCtx, err := parseCreateIndexStmt(stmt)
	if err != nil {
		return "", err
	}

	tokx := antlrz.NewTokenExtractor(stmt)

	nameCtx, ok := stmtCtx.Index_name().(*sqlite.Index_nameContext)
	if !ok || !anyNameIsExtractable(nameCtx.Any_name()) {
		return "", errz.Errorf("failed to extract index name from CREATE INDEX statement")
	}
	nameOffset, _ := tokx.Offset(nameCtx)
	nameEnd := nameOffset + len(tokx.Extract(nameCtx))
	nameStart := nameOffset
	if sn, snOK := stmtCtx.Schema_name().(*sqlite.Schema_nameContext); snOK && anyNameIsExtractable(sn.Any_name()) {
		nameStart, _ = tokx.Offset(sn)
	}

	tblCtx, ok := stmtCtx.Table_name().(*sqlite.Table_nameContext)
	if !ok || !anyNameIsExtractable(tblCtx.Any_name()) {
		return "", errz.Errorf("failed to extract table name from CREATE INDEX statement")
	}
	tblOffset, _ := tokx.Offset(tblCtx)
	tblRaw := tokx.Extract(tblCtx)

	edits := []Edit{
		{Start: nameStart, End: nameEnd, Replacement: newIndexIdent},
		{Start: tblOffset, End: tblOffset + len(tblRaw), Replacement: newTableIdent},
	}
	return ApplyEdits(stmt, edits)
}

// RewriteCreateTriggerStmt renames a CREATE TRIGGER statement (as read from
// sqlite_master) and the indexes named by the INDEXED BY clauses in its
// body. The trigger's own identifier, including any schema qualifier, is
// replaced with newTriggerIdent. Each INDEXED BY index name that matches a
// key of indexIdents, compared as SQLite compares identifiers, is replaced
// with that key's value.
//
// Trigger and index names are global within a schema rather than scoped,
// so replacing their tokens is correct. RewriteCreateTriggerStmt doesn't
// retarget table references in the body, which needs SQLite's own name
// resolution: sl3shared.BuildCopyTableDDL gets those from ALTER TABLE ...
// RENAME, then calls RewriteCreateTriggerStmt for the rest.
//
// The replacement values must be pre-rendered SQL identifier text (i.e.
// already quoted as needed). newTriggerIdent may carry a schema qualifier
// (`"sch"."trg_copy"`). The indexIdents values must be bare identifiers,
// because an INDEXED BY clause doesn't accept a schema qualifier.
func RewriteCreateTriggerStmt(stmt, newTriggerIdent string, indexIdents map[string]string) (string, error) {
	stmtCtx, err := parseCreateTriggerStmt(stmt)
	if err != nil {
		return "", err
	}

	tokx := antlrz.NewTokenExtractor(stmt)

	nameCtx, ok := stmtCtx.Trigger_name().(*sqlite.Trigger_nameContext)
	if !ok || !anyNameIsExtractable(nameCtx.Any_name()) {
		return "", errz.Errorf("failed to extract trigger name from CREATE TRIGGER statement")
	}
	nameOffset, _ := tokx.Offset(nameCtx)
	nameEnd := nameOffset + len(tokx.Extract(nameCtx))
	nameStart := nameOffset
	if sn, snOK := stmtCtx.Schema_name().(*sqlite.Schema_nameContext); snOK && anyNameIsExtractable(sn.Any_name()) {
		nameStart, _ = tokx.Offset(sn)
	}

	edits := []Edit{{Start: nameStart, End: nameEnd, Replacement: newTriggerIdent}}

	if len(indexIdents) > 0 {
		// A trigger body can't contain CREATE INDEX, so every index_name in
		// the statement is the target of an INDEXED BY clause.
		for _, idx := range indexNames(stmtCtx) {
			name := trimIdentQuotes(tokx.Extract(idx))
			for old, replacement := range indexIdents {
				if !EqualIdent(name, old) {
					continue
				}
				offset, _ := tokx.Offset(idx)
				edits = append(edits, Edit{
					Start:       offset,
					End:         offset + len(tokx.Extract(idx)),
					Replacement: replacement,
				})
				break
			}
		}
	}

	return ApplyEdits(stmt, edits)
}

// indexNames returns every index_name node in the parse tree rooted at
// node, in order.
func indexNames(node antlr.Tree) []*sqlite.Index_nameContext {
	var names []*sqlite.Index_nameContext
	if n, ok := node.(*sqlite.Index_nameContext); ok {
		names = append(names, n)
	}
	for _, child := range node.GetChildren() {
		names = append(names, indexNames(child)...)
	}
	return names
}
