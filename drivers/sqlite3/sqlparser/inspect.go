package sqlparser

import (
	"strings"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser/sqlite"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// This file implements DDL extraction used by the sqlite3 (and rqlite)
// driver's inspect metadata path. SQLite has no catalog views for CHECK
// constraints or triggers: the structured detail lives only in the
// CREATE DDL text stored in sqlite_master.sql, so these functions parse
// that DDL with the vendored ANTLR grammar.

// CheckClause is a single CHECK constraint extracted from a CREATE TABLE
// statement. SQLite rarely names CHECK constraints, so Name is usually
// empty (it is only set when the DDL uses the CONSTRAINT <name> CHECK
// form). Clause is the raw expression text as it appeared between the
// CHECK parentheses, e.g. "price > 0".
type CheckClause struct {
	// Name is the constraint name, or empty if the CHECK was declared
	// without a CONSTRAINT <name> prefix (the common case in SQLite).
	Name string

	// Clause is the raw CHECK expression text, with quotes/whitespace
	// preserved as in the source DDL. It does not include the enclosing
	// parentheses or the CHECK keyword.
	Clause string
}

// TableDDLInfo is the metadata that [ExtractTableDDLInfo] extracts from a
// CREATE TABLE statement.
type TableDDLInfo struct {
	// Columns is keyed by unquoted column name, and holds the best-effort,
	// DDL-only column attributes. Columns with no such attributes are
	// omitted. It is never nil.
	Columns map[string]ColumnDDLInfo

	// Checks holds one CheckClause per CHECK constraint, in source order.
	// Both column-level (`price INTEGER CHECK (price > 0)`) and table-level
	// (`CHECK (price > discount)`) forms are included. It is nil when the
	// statement has no CHECK constraints.
	Checks []CheckClause
}

// ExtractTableDDLInfo parses a CREATE TABLE statement once, and returns its
// CHECK constraints and DDL-only column attributes.
//
// Returns an error if stmt cannot be parsed as a CREATE TABLE statement;
// callers should fall back to leaving the structured fields empty and
// keeping any raw DDL.
func ExtractTableDDLInfo(stmt string) (*TableDDLInfo, error) {
	// Keep offsets into the original DDL while giving the parser SQLite's
	// whitespace and line-comment rules.
	lexStmt := sqliteLexerWhitespace.Replace(stmt)
	stmtCtx, err := parseCreateTableStmt(lexStmt)
	if err != nil {
		return nil, err
	}

	input := stmtCtx.GetStart().GetInputStream()
	if lexStmt != stmt {
		input = antlr.NewInputStream(stmt)
	}
	info := &TableDDLInfo{Columns: collectColumnDDLInfo(stmtCtx, input)}
	collectCheckClauses(stmtCtx, input, &info.Checks)
	return info, nil
}

// ddlText reads the original text, including multiline tokens, by rune offset.
func ddlText(input antlr.CharStream, rule antlr.ParserRuleContext) string {
	return input.GetText(rule.GetStart().GetStart(), rule.GetStop().GetStop())
}

// collectCheckClauses descends node depth-first, appending one CheckClause
// per column- or table-constraint context that declares a CHECK.
func collectCheckClauses(node antlr.Tree, input antlr.CharStream, out *[]CheckClause) {
	switch ctx := node.(type) {
	case *sqlite.Column_constraintContext:
		if ctx.CHECK_() != nil && ctx.Expr() != nil {
			*out = append(*out, CheckClause{
				Name:   constraintName(ctx.CONSTRAINT_(), ctx.Name(), input),
				Clause: strings.TrimSpace(ddlText(input, ctx.Expr())),
			})
		}
		// A column_constraint has no nested constraint contexts worth
		// descending into for CHECK purposes.
		return
	case *sqlite.Table_constraintContext:
		if ctx.CHECK_() != nil && ctx.Expr() != nil {
			*out = append(*out, CheckClause{
				Name:   constraintName(ctx.CONSTRAINT_(), ctx.Name(), input),
				Clause: strings.TrimSpace(ddlText(input, ctx.Expr())),
			})
		}
		return
	}

	for _, child := range node.GetChildren() {
		collectCheckClauses(child, input, out)
	}
}

// constraintName returns the trimmed constraint name when both the
// CONSTRAINT keyword and a name context are present, else "".
func constraintName(kw antlr.TerminalNode, name sqlite.INameContext, input antlr.CharStream) string {
	if kw == nil || name == nil || name.IsEmpty() {
		return ""
	}
	return trimIdentQuotes(ddlText(input, name))
}

// ExtractTriggerTimingEvents parses a CREATE TRIGGER statement and returns
// its timing ("BEFORE", "AFTER", or "INSTEAD OF"; empty if none was
// declared) and its firing events (a subset of "INSERT", "UPDATE",
// "DELETE"). A SQLite trigger fires on exactly one event, so events
// usually has a single element, but the slice form matches the
// cross-driver metadata model.
//
// Returns an error if stmt cannot be parsed as a CREATE TRIGGER statement;
// callers should fall back to leaving Timing/Events empty and keeping the
// raw trigger DDL.
func ExtractTriggerTimingEvents(stmt string) (timing string, events []string, err error) {
	stmtCtx, err := parseCreateTriggerStmt(stmt)
	if err != nil {
		return "", nil, err
	}

	switch {
	case stmtCtx.INSTEAD_() != nil:
		timing = "INSTEAD OF"
	case stmtCtx.BEFORE_() != nil:
		timing = "BEFORE"
	case stmtCtx.AFTER_() != nil:
		timing = "AFTER"
	}

	// The DELETE_/INSERT_/UPDATE_ terminals on the trigger statement are
	// the event keyword that precedes ON <table>; body statements live in
	// nested delete/insert/update_stmt contexts, so these don't collide.
	if stmtCtx.INSERT_() != nil {
		events = append(events, "INSERT")
	}
	if stmtCtx.UPDATE_() != nil {
		events = append(events, "UPDATE")
	}
	if stmtCtx.DELETE_() != nil {
		events = append(events, "DELETE")
	}

	return timing, events, nil
}

// BuildTrigger constructs a [metadata.Trigger] from its raw parts, shared
// by the sqlite3 and rqlite drivers (rqlite mirrors the sqlite3 inspect
// path). ddl is parsed via [ExtractTriggerTimingEvents] for timing
// (BEFORE/AFTER/INSTEAD OF) and firing events (INSERT/UPDATE/DELETE).
//
// The returned trigger is always populated with the raw ddl as its
// Definition, even on parse failure: a non-nil error means the structured
// Timing/Events could not be derived and were left empty, but the caller
// should still surface the trigger (with its raw definition) rather than
// drop it. Trigger.Enabled stays nil; SQLite has no enabled/disabled
// concept. Callers log the error at debug with their own driver prefix.
func BuildTrigger(name, tblName, ddl string) (*metadata.Trigger, error) {
	trg := &metadata.Trigger{Name: name, Table: tblName, Definition: ddl}
	if ddl == "" {
		return trg, nil
	}
	timing, events, err := ExtractTriggerTimingEvents(ddl)
	if err != nil {
		return trg, err
	}
	trg.Timing = timing
	trg.Events = events
	return trg, nil
}

// ColumnDDLInfo carries column attributes supplied or disambiguated by the
// stored CREATE TABLE statement. The generated flag comes from
// pragma_table_xinfo, and the generated expression comes from the DDL.
type ColumnDDLInfo struct {
	// GeneratedExpr is the raw expression text of a GENERATED ALWAYS AS
	// (expr) / AS (expr) column, without the enclosing parentheses. Empty
	// for non-generated columns.
	GeneratedExpr string

	// ParenthesizedDefault includes the outer parentheses omitted by
	// pragma_table_xinfo. Empty for a bare literal or a column without a default.
	ParenthesizedDefault string

	// bareDefault is the original SQL text of a default without parentheses.
	bareDefault string

	// declaredType holds the raw type syntax when it contains comment markers.
	declaredType string

	// AutoIncrement reports whether the column carries the AUTOINCREMENT
	// keyword (only legal on an INTEGER PRIMARY KEY column).
	AutoIncrement bool
}

// collectColumnDDLInfo maps unquoted column names to attributes recovered from
// stored DDL. Columns without a default, generated expression, AUTOINCREMENT,
// or type declaration containing comment markers are omitted.
func collectColumnDDLInfo(stmtCtx *sqlite.Create_table_stmtContext, input antlr.CharStream) map[string]ColumnDDLInfo {
	out := map[string]ColumnDDLInfo{}

	for _, child := range stmtCtx.GetChildren() {
		defCtx, ok := child.(*sqlite.Column_defContext)
		if !ok || defCtx.Column_name() == nil {
			continue
		}
		name := trimIdentQuotes(ddlText(input, defCtx.Column_name()))

		var info ColumnDDLInfo
		if typ := defCtx.Type_name(); typ != nil {
			declared := ddlText(input, typ)
			if hasTypeCommentMarker(declared) {
				info.declaredType = declared
			}
		}
		for _, cc := range defCtx.AllColumn_constraint() {
			ccCtx, ok := cc.(*sqlite.Column_constraintContext)
			if !ok {
				continue
			}
			if ccCtx.AUTOINCREMENT_() != nil {
				info.AutoIncrement = true
			}
			if ccCtx.DEFAULT_() != nil {
				info.bareDefault = ""
				info.ParenthesizedDefault = ""
				switch {
				case ccCtx.Expr() != nil:
					open := ccCtx.OPEN_PAR().GetSymbol()
					end := ccCtx.CLOSE_PAR().GetSymbol()
					info.ParenthesizedDefault = input.GetText(open.GetStart(), end.GetStop())
				case ccCtx.Signed_number() != nil:
					info.bareDefault = ddlText(input, ccCtx.Signed_number())
				case ccCtx.Literal_value() != nil:
					info.bareDefault = ddlText(input, ccCtx.Literal_value())
				}
			}
			// A generated column uses [GENERATED ALWAYS] AS (expr); the
			// AS keyword with an expression is the reliable marker.
			if ccCtx.AS_() != nil && ccCtx.Expr() != nil {
				info.GeneratedExpr = strings.TrimSpace(ddlText(input, ccCtx.Expr()))
			}
		}

		if info.AutoIncrement || info.GeneratedExpr != "" || info.ParenthesizedDefault != "" ||
			info.bareDefault != "" || info.declaredType != "" {
			out[name] = info
		}
	}

	return out
}

// ApplyTableDDLInfo fills the metadata that pragma_table_xinfo leaves out.
// When the grammar cannot parse a table, recover commented types from each
// declaration that matches the pragma. Defaults the DDL cannot confirm are
// rendered from the pragma's text. The caller can log DDL parse errors.
func ApplyTableDDLInfo(ddl string, table *metadata.Table) error {
	info, err := ExtractTableDDLInfo(ddl)
	if err != nil {
		recoverCommentedTypes(ddl, table.Columns)
		for _, col := range table.Columns {
			col.DefaultValue = ddlReadyDefault(col.DefaultValue)
		}
		return err
	}
	for _, check := range info.Checks {
		table.CheckConstraints = append(table.CheckConstraints, &metadata.CheckConstraint{
			Name:   check.Name,
			Table:  table.Name,
			Clause: check.Clause,
		})
	}
	for _, col := range table.Columns {
		fields := info.Columns[col.Name]
		if fields.declaredType != "" && fields.declaredType == col.ColumnType {
			col.BaseType, col.TypeParams = parseColumnTypeFields(col.ColumnType)
		}
		col.AutoIncrement = fields.AutoIncrement
		if col.Generated {
			col.GeneratedExpr = fields.GeneratedExpr
		}
		if col.DefaultValue == "" {
			continue
		}
		declared := fields.ParenthesizedDefault
		switch {
		case declared != "" && strings.TrimSpace(declared[1:len(declared)-1]) == col.DefaultValue:
			col.DefaultValue = declared
		case col.DefaultValue != fields.bareDefault:
			// The reads can see different DDL, and the grammar can mistake
			// an untyped column's DEFAULT (number) for a type name.
			col.DefaultValue = ddlReadyDefault(col.DefaultValue)
		}
	}
	return nil
}

// ddlReadyDefault is the fallback for DDL outside the bundled grammar. Bare
// defaults are single tokens or signed numbers. Wrap compound expressions in
// the parentheses SQLite removed. Keep the closing parenthesis outside a
// trailing line comment even if the pragma removed the newline.
func ddlReadyDefault(catalog string) string {
	if catalog == "" {
		return ""
	}
	input, tokens, last := lexSQL(catalog)
	if len(tokens) == 1 && tokens[0].GetStart() == 0 && tokens[0].GetStop() == input.Size()-1 ||
		len(tokens) == 2 && last == tokens[1] && isSign(tokens[0]) &&
			tokens[1].GetTokenType() == sqlite.SQLiteLexerNUMERIC_LITERAL ||
		sqliteBareWord.MatchString(catalog) || sqliteNumber.MatchString(catalog) {
		return catalog
	}
	if last != nil && last.GetTokenType() == sqlite.SQLiteLexerSINGLE_LINE_COMMENT &&
		!strings.HasSuffix(last.GetText(), "\n") {
		return "(" + catalog + "\n)"
	}
	return "(" + catalog + ")"
}
