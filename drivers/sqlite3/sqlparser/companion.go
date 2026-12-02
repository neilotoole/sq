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
// references must point at the destination table.

func parseCreateIndexStmt(input string) (*sqlite.Create_index_stmtContext, error) {
	lex := sqlite.NewSQLiteLexer(antlr.NewInputStream(input))
	lex.RemoveErrorListeners() // the generated lexer has default listeners we don't want
	lexErrs := &antlrErrorListener{name: "lexer"}
	lex.AddErrorListener(lexErrs)

	p := sqlite.NewSQLiteParser(antlr.NewCommonTokenStream(lex, 0))
	p.RemoveErrorListeners() // the generated parser has default listeners we don't want
	parseErrs := &antlrErrorListener{name: "parser"}
	p.AddErrorListener(parseErrs)

	qCtx := p.Create_index_stmt()

	if err := lexErrs.error(); err != nil {
		return nil, errz.Err(err)
	}

	if err := parseErrs.error(); err != nil {
		return nil, errz.Err(err)
	}

	return qCtx.(*sqlite.Create_index_stmtContext), nil
}

func parseCreateTriggerStmt(input string) (*sqlite.Create_trigger_stmtContext, error) {
	lex := sqlite.NewSQLiteLexer(antlr.NewInputStream(input))
	lex.RemoveErrorListeners() // the generated lexer has default listeners we don't want
	lexErrs := &antlrErrorListener{name: "lexer"}
	lex.AddErrorListener(lexErrs)

	p := sqlite.NewSQLiteParser(antlr.NewCommonTokenStream(lex, 0))
	p.RemoveErrorListeners() // the generated parser has default listeners we don't want
	parseErrs := &antlrErrorListener{name: "parser"}
	p.AddErrorListener(parseErrs)

	qCtx := p.Create_trigger_stmt()

	if err := lexErrs.error(); err != nil {
		return nil, errz.Err(err)
	}

	if err := parseErrs.error(); err != nil {
		return nil, errz.Err(err)
	}

	return qCtx.(*sqlite.Create_trigger_stmtContext), nil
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

// RewriteCreateTriggerStmt rewrites a CREATE TRIGGER statement (as read
// from sqlite_master) so that it applies to a different table. The
// trigger's own identifier, including any schema qualifier, is replaced
// with newTriggerIdent. The ON <table> target, and every reference in the
// trigger body to the same table (case-insensitively), are replaced with
// newTableIdent; body references to other tables are left untouched. This
// mirrors the self-FK rewrite semantics of CopyTable: the copied trigger
// operates on the copied table, while cross-table references (e.g. inserts
// into an audit table) continue to point at their original targets.
//
// A name in the body is rewritten only where it resolves to the table, as
// SQLite resolves it. A table alias or CTE that happens to share the
// table's name is left alone, as is a column qualifier bound to one, so
// that "SELECT widget.id FROM other AS widget" keeps reading from other.
//
// Both replacement arguments must be pre-rendered SQL identifier text
// (i.e. already quoted as needed). newTriggerIdent may carry a schema
// qualifier (`"sch"."trg_copy"`); newTableIdent must be a bare table
// identifier because SQLite's CREATE TRIGGER ... ON clause does not
// accept a schema qualifier (the table is resolved in the trigger's own
// schema).
func RewriteCreateTriggerStmt(stmt, newTriggerIdent, newTableIdent string) (string, error) {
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

	// The grammar's create_trigger_stmt rule has exactly one direct
	// table_name child: the ON <table> target. Body table references are
	// nested inside the body's update/insert/delete/select statements.
	onTblCtx, ok := stmtCtx.Table_name().(*sqlite.Table_nameContext)
	if !ok || !anyNameIsExtractable(onTblCtx.Any_name()) {
		return "", errz.Errorf("failed to extract table name from CREATE TRIGGER statement")
	}

	r := &tableRefRewriter{
		tokx:        tokx,
		src:         trimIdentQuotes(tokx.Extract(onTblCtx)),
		replacement: newTableIdent,
		edits:       []Edit{{Start: nameStart, End: nameEnd, Replacement: newTriggerIdent}},
	}

	// Walk the whole statement (the ON target included) and rewrite every
	// position that refers to the trigger's own table.
	r.walk(stmtCtx, nil)

	return ApplyEdits(stmt, r.edits)
}

// tableRefRewriter collects the edits that retarget references to table
// src at replacement, resolving each name against the SQL scopes that
// enclose it (see RewriteCreateTriggerStmt).
type tableRefRewriter struct {
	tokx        *antlrz.TokenExtractor
	src         string
	replacement string
	edits       []Edit
}

// nameScope is one level of SQL name scope: the CTE names that a WITH
// clause defines, and the correlation names that a FROM clause, or an
// UPDATE, DELETE or INSERT target, brings into scope.
type nameScope struct {
	parent *nameScope
	ctes   []string
	corrs  []correlation
}

// correlation is a name that a column qualifier (the t in t.col) can bind
// to. src reports whether it is an unaliased reference to the source
// table: only then is the qualifier spelled with the table's name, and so
// only then must it follow the rename.
type correlation struct {
	name string
	src  bool
}

// isCTE reports whether name refers to a CTE in scope s.
func (s *nameScope) isCTE(name string) bool {
	for ; s != nil; s = s.parent {
		for _, c := range s.ctes {
			if EqualIdent(c, name) {
				return true
			}
		}
	}
	return false
}

// lookup returns the innermost correlation named name, if any.
func (s *nameScope) lookup(name string) (correlation, bool) {
	for ; s != nil; s = s.parent {
		for _, c := range s.corrs {
			if EqualIdent(c.name, name) {
				return c, true
			}
		}
	}
	return correlation{}, false
}

// walk descends node depth-first, opening a scope for each statement and
// SELECT core, and records an edit for each table_name position that
// refers to the source table.
func (r *tableRefRewriter) walk(node antlr.Tree, sc *nameScope) {
	switch n := node.(type) {
	case *sqlite.Table_nameContext:
		// The only child is the name's any_name: there is nothing below.
		r.visitTableName(n, sc)
		return
	case *sqlite.Select_stmtContext:
		sc = &nameScope{parent: sc, ctes: r.cteNames(n.Common_table_stmt())}
		if cores := n.AllSelect_core(); len(cores) == 1 {
			// A simple SELECT's ORDER BY can refer to its FROM tables.
			sc.corrs = r.fromCorrelations(cores[0], sc)
		}
	case *sqlite.Select_coreContext:
		sc = &nameScope{parent: sc}
		sc.corrs = r.fromCorrelations(n, sc)
	case *sqlite.Update_stmtContext:
		sc = &nameScope{parent: sc, ctes: r.withNames(n.With_clause())}
		if q := n.Qualified_table_name(); q != nil && q.Table_name() != nil {
			sc.corrs = append(sc.corrs, r.refCorrelation(q.Table_name(), q.Alias(), q.Schema_name() != nil, sc))
		}
		sc.corrs = append(sc.corrs, r.fromCorrelations(n, sc)...)
	case *sqlite.Delete_stmtContext:
		sc = &nameScope{parent: sc, ctes: r.withNames(n.With_clause())}
		if q := n.Qualified_table_name(); q != nil && q.Table_name() != nil {
			sc.corrs = append(sc.corrs, r.refCorrelation(q.Table_name(), q.Alias(), q.Schema_name() != nil, sc))
		}
	case *sqlite.Insert_stmtContext:
		// The target is in scope for an upsert's DO UPDATE clause.
		sc = &nameScope{parent: sc, ctes: r.withNames(n.With_clause())}
		if n.Table_name() != nil {
			sc.corrs = append(sc.corrs, r.refCorrelation(n.Table_name(), n.Table_alias(), n.Schema_name() != nil, sc))
		}
	default:
	}

	for _, child := range node.GetChildren() {
		r.walk(child, sc)
	}
}

// visitTableName records an edit for tn if it refers to the source table.
func (r *tableRefRewriter) visitTableName(tn *sqlite.Table_nameContext, sc *nameScope) {
	name := r.text(tn)
	if !EqualIdent(name, r.src) {
		return
	}

	switch p := tn.GetParent().(type) {
	case *sqlite.Common_table_expressionContext, *sqlite.Cte_table_nameContext:
		// The name a CTE defines, not a reference to a table.
		return
	case *sqlite.Result_columnContext:
		// The t in "t.*".
		r.visitQualifier(tn, name, sc)
		return
	case *sqlite.ExprContext:
		// The t in "t.col", unlike "x IN t", is followed by a dot.
		if siblingIsDot(p, tn, 1) {
			r.visitQualifier(tn, name, sc)
			return
		}
	default:
	}

	// A table reference. A CTE of the same name shadows the table, unless
	// the reference is schema-qualified.
	if siblingIsDot(tn.GetParent(), tn, -1) || !sc.isCTE(name) {
		r.add(tn)
	}
}

// visitQualifier records an edit for column qualifier tn if it binds to
// an unaliased reference to the source table. A qualifier bound to an
// alias or CTE that shares the table's name is left alone, as is one that
// binds to nothing, such as NEW or OLD.
func (r *tableRefRewriter) visitQualifier(tn *sqlite.Table_nameContext, name string, sc *nameScope) {
	if c, ok := sc.lookup(name); ok && c.src {
		r.add(tn)
	}
}

func (r *tableRefRewriter) add(tn *sqlite.Table_nameContext) {
	raw := r.tokx.Extract(tn)
	offset, _ := r.tokx.Offset(tn)
	r.edits = append(r.edits, Edit{Start: offset, End: offset + len(raw), Replacement: r.replacement})
}

// text returns the unquoted name text of ctx.
func (r *tableRefRewriter) text(ctx antlr.ParserRuleContext) string {
	return trimIdentQuotes(r.tokx.Extract(ctx))
}

// refCorrelation returns the correlation that a reference to table tbl
// brings into scope: its alias if it has one, else the table name.
func (r *tableRefRewriter) refCorrelation(tbl sqlite.ITable_nameContext, alias antlr.ParserRuleContext,
	schemaQualified bool, sc *nameScope,
) correlation {
	if alias != nil {
		return correlation{name: r.text(alias)}
	}
	name := r.text(tbl)
	return correlation{
		name: name,
		src:  EqualIdent(name, r.src) && (schemaQualified || !sc.isCTE(name)),
	}
}

// fromCorrelations returns the correlations that the FROM items among
// node's children bring into scope. It descends into joins and
// parenthesized FROM lists, but not into subqueries, whose names are not
// visible outside them.
func (r *tableRefRewriter) fromCorrelations(node antlr.Tree, sc *nameScope) []correlation {
	var corrs []correlation
	for _, child := range node.GetChildren() {
		switch c := child.(type) {
		case *sqlite.Join_clauseContext:
			corrs = append(corrs, r.fromCorrelations(c, sc)...)
		case *sqlite.Table_or_subqueryContext:
			switch {
			case c.Table_name() != nil:
				corrs = append(corrs, r.refCorrelation(c.Table_name(), c.Table_alias(), c.Schema_name() != nil, sc))
			case c.Table_alias() != nil:
				// An aliased subquery or table-valued function.
				corrs = append(corrs, correlation{name: r.text(c.Table_alias())})
			case c.Table_function_name() != nil:
				corrs = append(corrs, correlation{name: r.text(c.Table_function_name())})
			default:
				// A parenthesized FROM list or join.
				corrs = append(corrs, r.fromCorrelations(c, sc)...)
			}
		default:
		}
	}
	return corrs
}

// cteNames returns the CTE names that a SELECT's WITH clause defines.
func (r *tableRefRewriter) cteNames(cts sqlite.ICommon_table_stmtContext) []string {
	if cts == nil {
		return nil
	}
	var names []string
	for _, cte := range cts.AllCommon_table_expression() {
		if tbl := cte.Table_name(); tbl != nil {
			names = append(names, r.text(tbl))
		}
	}
	return names
}

// withNames returns the CTE names that a statement's WITH clause defines.
// SQLite rejects a WITH clause on a trigger body's top-level statement, but
// the grammar admits one, so it is honored for completeness.
func (r *tableRefRewriter) withNames(wc sqlite.IWith_clauseContext) []string {
	if wc == nil {
		return nil
	}
	var names []string
	for _, cte := range wc.AllCte_table_name() {
		if tbl := cte.Table_name(); tbl != nil {
			names = append(names, r.text(tbl))
		}
	}
	return names
}

// siblingIsDot reports whether the sibling at offset from child, among
// parent's children, is a "." token.
func siblingIsDot(parent, child antlr.Tree, offset int) bool {
	kids := parent.GetChildren()
	for i, k := range kids {
		if k != child {
			continue
		}
		j := i + offset
		if j < 0 || j >= len(kids) {
			return false
		}
		t, ok := kids[j].(antlr.TerminalNode)
		return ok && t.GetSymbol().GetTokenType() == sqlite.SQLiteParserDOT
	}
	return false
}
