package duckdb

import (
	"slices"

	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.QueryWriteDetector = (*driveri)(nil)

// QueryMayWrite implements driver.QueryWriteDetector. DuckDB has saved what a statement
// such as INSERT ... RETURNING writes before it returns the first row. If it's canceled
// before that, nothing is saved in the database. But a COPY with the option USE_TMP_FILE
// false can leave a part of its file, which QueryMayWrite doesn't say.
func (d *driveri) QueryMayWrite(query string, started bool) bool {
	return started && mayWrite(query)
}

// readPragmas are the pragmas that only read.
var readPragmas = []string{
	"collations", "database_list", "database_size", "functions", "metadata_info", "platform", "show", "show_databases",
	"show_tables", "show_tables_expanded", "storage_info", "table_info", "user_agent", "version",
}

// mayWrite returns true if any statement in query isn't known to only read. It doesn't
// know what a function does.
func mayWrite(query string) bool {
	// An INSERT can have a lot of data, and sq is about to exit, so don't read it.
	if tok, ok := firstSQLToken(query); ok && tok.kind == tokWord &&
		!tok.isWord("EXPLAIN") && !tok.isWord("PRAGMA") && !isQuery([]sqlToken{tok}) {
		return true
	}
	return slices.ContainsFunc(splitSQL(query), stmtMayWrite)
}

// firstSQLToken returns the first token of the first statement in sql, if there's one.
func firstSQLToken(sql string) (tok sqlToken, ok bool) {
	for len(sql) != 0 {
		n := sqlSpaceLen(sql)
		if n == 0 && sql[0] == ';' {
			n = 1
		}
		if n == 0 {
			tok, _ = nextSQLToken(sql)
			return tok, true
		}
		sql = sql[n:]
	}
	return tok, false
}

// stmtMayWrite returns true if the statement toks isn't known to only read.
func stmtMayWrite(toks []sqlToken) bool {
	switch {
	case toks[0].isWord("EXPLAIN"):
		stmt := explainedStmt(toks)
		before := toks[:len(toks)-len(stmt)]
		runs := slices.ContainsFunc(before, func(tok sqlToken) bool {
			return tok.isName("ANALYZE") || tok.isName("ANALYSE")
		})
		return runs && stmtMayWrite(stmt)
	case toks[0].isWord("PRAGMA"):
		return len(toks) > 1 && !slices.ContainsFunc(readPragmas, toks[1].isName)
	case isQuery(toks):
		return queryWrites(toks)
	default:
		return true
	}
}

// queryWrites returns true if toks, which starts like a query, has a statement that
// writes. That can be in a WITH clause or after it, as in "WITH x AS (DELETE FROM t
// RETURNING a) SELECT a FROM x". Anywhere else, the verb is the name of a column.
func queryWrites(toks []sqlToken) bool {
	verbs := []string{"INSERT", "UPDATE", "DELETE", "MERGE", "TRUNCATE", "COPY"}
	var inWith []bool // For each open parenthesis, whether its statement is that of a WITH clause.
	for i, tok := range toks[:len(toks)-1] {
		starts := false // True if a statement can start after tok.
		switch {
		case tok.isSymbol("("):
			starts = i > 0 && (toks[i-1].isWord("AS") || toks[i-1].isWord("MATERIALIZED"))
			inWith = append(inWith, starts)
		case tok.isSymbol(")") && len(inWith) != 0:
			starts = inWith[len(inWith)-1]
			inWith = inWith[:len(inWith)-1]
		}
		if starts && slices.ContainsFunc(verbs, toks[i+1].isWord) {
			return true
		}
	}
	return false
}
