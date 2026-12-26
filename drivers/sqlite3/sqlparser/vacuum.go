package sqlparser

import (
	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser/sqlite"
)

// IsVacuumStmt reports whether input contains exactly one VACUUM statement,
// allowing comments and trailing semicolons. A batch containing another
// statement must retain its transaction wrapper in the rqlite driver.
func IsVacuumStmt(input string) bool {
	tree, err := parseRule(input, func(p *sqlite.SQLiteParser) antlr.ParserRuleContext {
		return p.Parse()
	}, true)
	if err != nil {
		return false
	}
	lists := tree.(*sqlite.ParseContext).AllSql_stmt_list()
	if len(lists) != 1 {
		return false
	}
	stmts := lists[0].AllSql_stmt()
	return len(stmts) == 1 && stmts[0].EXPLAIN_() == nil && stmts[0].Vacuum_stmt() != nil
}
