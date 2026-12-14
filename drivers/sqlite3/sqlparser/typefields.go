package sqlparser

import (
	"regexp"
	"strconv"
	"strings"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser/sqlite"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// ColumnTypeFields splits the type reported by pragma_table_xinfo. SQLite
// accepts arbitrary names and numeric arguments. Only recognized names with
// arguments that fit the field vocabulary get type parameters.
func ColumnTypeFields(decl string) (base string, params *sqlz.TypeParams) {
	if !strings.ContainsRune(decl, '(') {
		return decl, nil
	}
	input, tokens, _ := lexSQL(decl)
	if len(tokens) < 4 || tokens[len(tokens)-1].GetTokenType() != sqlite.SQLiteLexerCLOSE_PAR {
		return decl, nil
	}
	argsEnd := len(tokens) - 1
	open := argsEnd - 1
	for open > 0 && tokens[open].GetTokenType() != sqlite.SQLiteLexerOPEN_PAR {
		open--
	}
	if open == 0 {
		return decl, nil
	}
	first, rest, ok := typeNumber(tokens[open+1 : argsEnd])
	if !ok {
		return decl, nil
	}
	var second string
	if len(rest) > 0 {
		if rest[0].GetTokenType() != sqlite.SQLiteLexerCOMMA {
			return decl, nil
		}
		second, rest, ok = typeNumber(rest[1:])
		if !ok || len(rest) > 0 {
			return decl, nil
		}
	}
	base = strings.TrimSpace(input.GetText(0, tokens[open].GetStart()-1))
	p, ok := typeInteger(first)
	if !ok {
		return base, nil
	}
	switch strings.ToUpper(strings.Join(strings.Fields(base), " ")) {
	case "CHAR", "CHARACTER", "VARCHAR", "CHARACTER VARYING", "VARYING CHARACTER",
		"NCHAR", "NATIVE CHARACTER", "NVARCHAR":
		if second == "" {
			return base, &sqlz.TypeParams{Length: &p}
		}
	case "DECIMAL", "NUMERIC":
		if second == "" {
			return base, &sqlz.TypeParams{Precision: &p}
		}
		if s, valid := typeInteger(second); valid {
			return base, &sqlz.TypeParams{Precision: &p, Scale: &s}
		}
	}
	return base, nil
}

// typeNumber consumes one SQLite numeric argument, including a separate sign.
func typeNumber(tokens []antlr.Token) (number string, rest []antlr.Token, ok bool) {
	var sign string
	if len(tokens) > 0 && isSign(tokens[0]) {
		sign = tokens[0].GetText()
		tokens = tokens[1:]
	}
	if len(tokens) == 0 || tokens[0].GetTokenType() != sqlite.SQLiteLexerNUMERIC_LITERAL {
		return "", nil, false
	}
	end := 1
	for end < len(tokens) && tokens[end].GetTokenType() != sqlite.SQLiteLexerCOMMA &&
		tokens[end].GetStart() == tokens[end-1].GetStop()+1 {
		end++
	}
	if end == 1 {
		return sign + tokens[0].GetText(), tokens[1:], true
	}
	// The lexer predates SQLite's digit separators. Check the adjacent
	// tokens as one number before treating them as part of the suffix.
	start, stop := tokens[0], tokens[end-1]
	literal := start.GetInputStream().GetText(start.GetStart(), stop.GetStop())
	return sign + literal, tokens[end:], sqliteNumber.MatchString(literal)
}

const decimalDigits = `[0-9](?:_?[0-9])*`

var sqliteNumber = regexp.MustCompile(`(?i)^[+-]?\s*(?:0x[0-9a-f](?:_?[0-9a-f])*|` +
	`(?:` + decimalDigits + `(?:\.(?:` + decimalDigits + `)?)?|\.` + decimalDigits + `)` +
	`(?:e[+-]?` + decimalDigits + `)?)$`)

func typeInteger(number string) (int64, bool) {
	// A padded decimal such as 05 is decimal in SQLite.
	base := 10
	if strings.HasPrefix(strings.ToLower(strings.TrimLeft(number, "+-")), "0x") {
		base = 0
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(number, "_", ""), base, 64)
	return n, err == nil
}

func isSign(token antlr.Token) bool {
	return token.GetTokenType() == sqlite.SQLiteLexerPLUS || token.GetTokenType() == sqlite.SQLiteLexerMINUS
}

// lexSQL returns the significant tokens and the last token, including trivia.
func lexSQL(text string) (*antlr.InputStream, []antlr.Token, antlr.Token) {
	parseMu.Lock()
	defer parseMu.Unlock()
	input := antlr.NewInputStream(text)
	lexer := sqlite.NewSQLiteLexer(input)
	lexer.RemoveErrorListeners()
	var significant []antlr.Token
	var last antlr.Token
	for _, token := range lexer.GetAllTokens() {
		last = token
		if token.GetChannel() == antlr.TokenDefaultChannel {
			significant = append(significant, token)
		}
	}
	return input, significant, last
}

// RebuildColumnType formats the supported fields in SQLite's canonical order.
func RebuildColumnType(base string, params *sqlz.TypeParams) string {
	if params == nil {
		return base
	}
	if params.Length != nil {
		return base + "(" + strconv.FormatInt(*params.Length, 10) + ")"
	}
	if params.Precision != nil {
		numbers := strconv.FormatInt(*params.Precision, 10)
		if params.Scale != nil {
			numbers += "," + strconv.FormatInt(*params.Scale, 10)
		}
		return base + "(" + numbers + ")"
	}
	return base
}
