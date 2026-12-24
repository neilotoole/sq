package sqlparser

import (
	"unicode/utf8"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser/sqlite"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// recoverCommentedTypes checks declarations individually when a different
// part of the CREATE TABLE statement is outside the bundled grammar.
func recoverCommentedTypes(ddl string, cols []*metadata.Column) {
	var ambiguous map[string]*metadata.Column
	for _, col := range cols {
		if hasTypeCommentMarker(col.ColumnType) {
			if ambiguous == nil {
				ambiguous = make(map[string]*metadata.Column)
			}
			ambiguous[col.Name] = col
		}
	}
	if len(ambiguous) == 0 {
		return
	}

	input, tokens, _ := lexSQL(ddl)
	tokens = tableDefinitionTokens(tokens)
	start, depth := 0, 0
	for i, token := range tokens {
		switch token.GetTokenType() {
		case sqlite.SQLiteLexerOPEN_PAR:
			depth++
		case sqlite.SQLiteLexerCLOSE_PAR:
			if depth == 0 {
				recoverCommentedType(input, tokens[start:i], ambiguous)
				return
			}
			depth--
		case sqlite.SQLiteLexerCOMMA:
			if depth == 0 {
				recoverCommentedType(input, tokens[start:i], ambiguous)
				start = i + 1
			}
		}
	}
}

// tableDefinitionTokens returns the tokens after CREATE TABLE's opening
// parenthesis. SQLite normalizes the opening words in sqlite_schema.sql.
func tableDefinitionTokens(tokens []antlr.Token) []antlr.Token {
	if len(tokens) < 4 || tokens[0].GetTokenType() != sqlite.SQLiteLexerCREATE_ ||
		tokens[1].GetTokenType() != sqlite.SQLiteLexerTABLE_ {
		return nil
	}
	for i := 2; i < len(tokens); i++ {
		switch tokens[i].GetTokenType() {
		case sqlite.SQLiteLexerAS_:
			return nil
		case sqlite.SQLiteLexerOPEN_PAR:
			return tokens[i+1:]
		}
	}
	return nil
}

// recoverCommentedType uses the catalog type to delimit the declaration in
// the original SQL. A quoted type name starts with a quote in the SQL even
// when pragma_table_xinfo returns the same text as a commented declaration.
func recoverCommentedType(input antlr.CharStream, tokens []antlr.Token, cols map[string]*metadata.Column) {
	if len(tokens) < 2 {
		return
	}
	name, rest := takeColumnName(input, tokens)
	col := cols[name]
	if col == nil || len(rest) == 0 {
		return
	}
	start := rest[0].GetStart()
	end := start + utf8.RuneCountInString(col.ColumnType) - 1
	if input.GetText(start, end) != col.ColumnType {
		return
	}
	for i, token := range rest {
		if token.GetStop() < end {
			continue
		}
		if token.GetStop() == end && (i+1 == len(rest) || startsColumnConstraint(rest[i+1])) {
			col.BaseType, col.TypeParams = parseColumnTypeFields(col.ColumnType)
		}
		return
	}
}

// takeColumnName also handles unquoted identifiers split by the lexer.
func takeColumnName(input antlr.CharStream, tokens []antlr.Token) (name string, rest []antlr.Token) {
	start := tokens[0].GetStart()
	end := tokens[0].GetStop()
	name = input.GetText(start, end)
	n := 1
	if sqliteBareWord.MatchString(name) {
		for n < len(tokens) && tokens[n].GetStart() == end+1 {
			candidate := input.GetText(start, tokens[n].GetStop())
			if !sqliteBareWord.MatchString(candidate) {
				break
			}
			name = candidate
			end = tokens[n].GetStop()
			n++
		}
	}
	return trimIdentQuotes(name), tokens[n:]
}

func startsColumnConstraint(token antlr.Token) bool {
	switch token.GetTokenType() {
	case sqlite.SQLiteLexerCONSTRAINT_, sqlite.SQLiteLexerPRIMARY_, sqlite.SQLiteLexerNOT_,
		sqlite.SQLiteLexerNULL_, sqlite.SQLiteLexerUNIQUE_, sqlite.SQLiteLexerCHECK_,
		sqlite.SQLiteLexerDEFAULT_, sqlite.SQLiteLexerCOLLATE_, sqlite.SQLiteLexerREFERENCES_,
		sqlite.SQLiteLexerGENERATED_, sqlite.SQLiteLexerAS_:
		return true
	default:
		return false
	}
}
