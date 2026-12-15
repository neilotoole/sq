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
// arguments that fit the field vocabulary get type parameters. Keep using the
// original declaration for affinity, since comments can affect SQLite's
// affinity rules. Comment markers in catalog text may come from a quoted
// type name. ApplyTableDDLInfo can distinguish those from actual comments.
func ColumnTypeFields(decl string) (string, *sqlz.TypeParams) {
	if hasTypeCommentMarker(decl) {
		return decl, nil
	}
	return parseColumnTypeFields(decl)
}

func hasTypeCommentMarker(decl string) bool {
	return strings.Contains(decl, "/*") || strings.Contains(decl, "--")
}

func parseColumnTypeFields(decl string) (base string, params *sqlz.TypeParams) {
	hasComment := hasTypeCommentMarker(decl)
	if !hasComment && !strings.ContainsRune(decl, '(') {
		return decl, nil
	}
	input, tokens, _ := lexSQL(decl)
	open, first, second := typeArguments(tokens)
	if open < 0 {
		if hasComment && len(tokens) > 0 {
			return typeName(input, tokens), nil
		}
		return decl, nil
	}
	base = typeName(input, tokens[:open])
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

// typeName copies the name with its original case and spacing between tokens.
// Comment gaps become whitespace so that neighboring words stay separate.
func typeName(input *antlr.InputStream, tokens []antlr.Token) string {
	var name strings.Builder
	start := 0
	for _, token := range tokens {
		gap := input.GetText(start, token.GetStart()-1)
		if strings.TrimSpace(gap) != "" {
			gap = " "
		}
		name.WriteString(gap)
		name.WriteString(input.GetText(token.GetStart(), token.GetStop()))
		start = token.GetStop() + 1
	}
	return name.String()
}

// typeArguments returns the index of the opening parenthesis and the numeric
// arguments. An index of -1 means there is no valid numeric suffix.
func typeArguments(tokens []antlr.Token) (open int, first, second string) {
	end := len(tokens) - 1
	if len(tokens) < 4 || tokens[end].GetTokenType() != sqlite.SQLiteLexerCLOSE_PAR {
		return -1, "", ""
	}
	open = end - 1
	for open > 0 && tokens[open].GetTokenType() != sqlite.SQLiteLexerOPEN_PAR {
		open--
	}
	if open == 0 {
		return -1, "", ""
	}
	first, rest, ok := typeNumber(tokens[open+1 : end])
	if !ok {
		return -1, "", ""
	}
	if len(rest) == 0 {
		return open, first, ""
	}
	if rest[0].GetTokenType() != sqlite.SQLiteLexerCOMMA {
		return -1, "", ""
	}
	second, rest, ok = typeNumber(rest[1:])
	if !ok || len(rest) > 0 {
		return -1, "", ""
	}
	return open, first, second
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

// The lexer splits some SQLite words into several tokens, including names
// containing non-ASCII characters or a dollar sign.
var sqliteBareWord = regexp.MustCompile(`(?i)^[a-z_\x{80}-\x{10ffff}][a-z0-9_$\x{80}-\x{10ffff}]*$`)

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

var sqliteLexerWhitespace = strings.NewReplacer("\r", " ", "\f", " ")

// lexSQL returns the original input, significant tokens, and final token
// including trivia. SQLite ends line comments at LF and treats form feed as
// whitespace. Substitute spaces for CR and form feed while lexing so the
// bundled lexer handles both rules. Token offsets still index the original
// text, including whitespace inside quoted names or literals.
func lexSQL(text string) (*antlr.InputStream, []antlr.Token, antlr.Token) {
	parseMu.Lock()
	defer parseMu.Unlock()
	input := antlr.NewInputStream(text)
	lexerInput := input
	if normalized := sqliteLexerWhitespace.Replace(text); normalized != text {
		lexerInput = antlr.NewInputStream(normalized)
	}
	lexer := sqlite.NewSQLiteLexer(lexerInput)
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
// Use the catalog's column_type for faithful replay, since text such as
// comments can affect the column's affinity.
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
