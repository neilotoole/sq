package ast

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

// TokenKind is a high-level classification of a lexed SLQ token, used by
// renderers to apply syntax-aware colorization without depending on
// ANTLR's raw token IDs.
type TokenKind int

// TokenKind values.
const (
	// TokenUnknown is the zero value; used when a token type doesn't fit
	// any of the other kinds.
	TokenUnknown TokenKind = iota

	// TokenHandle is a source handle like @sakila/local/sl3.
	TokenHandle

	// TokenName is a dotted identifier like .actor or .first_name.
	TokenName

	// TokenIdentifier is a bare identifier (no leading dot or @), including
	// $-prefixed argument references like $name.
	TokenIdentifier

	// TokenKeyword is a reserved word (sum, avg, max, WHERE, GROUP_BY, etc.).
	TokenKeyword

	// TokenNumber is a numeric literal, or a digit-led token the lexer treats
	// numerically (e.g. 007, 123abc).
	TokenNumber

	// TokenString is a quoted string literal.
	TokenString

	// TokenBool is a boolean literal (true/false).
	TokenBool

	// TokenNull is the null literal.
	TokenNull

	// TokenPunc is punctuation or an operator (| ( ) [ ] : , . + - etc.).
	TokenPunc
)

// String returns a human-readable name for the kind, suitable for
// logs and test failure messages. The strings are not part of any
// public API contract.
func (k TokenKind) String() string {
	switch k {
	case TokenHandle:
		return "handle"
	case TokenName:
		return "name"
	case TokenIdentifier:
		return "identifier"
	case TokenKeyword:
		return "keyword"
	case TokenNumber:
		return "number"
	case TokenString:
		return "string"
	case TokenBool:
		return "bool"
	case TokenNull:
		return "null"
	case TokenPunc:
		return "punc"
	case TokenUnknown:
		return "unknown"
	}
	return fmt.Sprintf("TokenKind(%d)", int(k))
}

// Token is a single lexed token from an SLQ input.
type Token struct {
	// Text is the raw token text from the input.
	Text string

	// Kind is the high-level classification.
	Kind TokenKind

	// Start is the 0-based rune offset of the token's first character
	// in the original input.
	Start int

	// Stop is the 0-based rune offset of the token's last character
	// (inclusive). For a one-character token, Stop == Start.
	Stop int

	// Line is the 1-based line number where the token begins.
	Line int
}

// Tokenize runs the SLQ lexer over input and returns visible (non-skipped)
// tokens. Whitespace and line comments are not returned: the lexer skips
// whitespace, and sends comments to the hidden channel, which Tokenize
// filters out. Lex errors aren't reported: on one (e.g., an unrecognized
// character), the lexer skips the offending input, recovering as parseSLQ's
// lexer does, so the tokens match what the parser saw, and Tokenize returns
// whatever tokens it produced, with no error indication. Tokenize is for
// presentation only (syntax-aware colorization); authoritative error
// reporting is done by parseSLQ.
func Tokenize(input string) []Token {
	if input == "" {
		return nil
	}
	lex := slq.NewSLQLexer(antlr.NewInputStream(input))
	lex.RemoveErrorListeners() // we don't surface lex errors here
	lex.AddErrorListener(&resumingListener{
		DefaultErrorListener: antlr.NewDefaultErrorListener(),
		input:                input,
	})
	literals := lex.LiteralNames

	var out []Token
	for {
		t := lex.NextToken()
		if t == nil {
			break
		}
		ttype := t.GetTokenType()
		if ttype == antlr.TokenEOF {
			break
		}
		if t.GetChannel() != antlr.TokenDefaultChannel {
			// A comment, which the lexer sends to the hidden channel.
			continue
		}
		var lit string
		if ttype >= 0 && ttype < len(literals) {
			lit = literals[ttype]
		}
		out = append(out, Token{
			Text:  t.GetText(),
			Kind:  tokenKindOf(ttype, lit),
			Start: t.GetStart(),
			Stop:  t.GetStop(),
			Line:  t.GetLine(),
		})
	}
	return out
}

// tokenKindOf classifies an ANTLR token type into a high-level TokenKind.
// For anonymous keyword/punctuation tokens (T__N), the lexer's literal
// name is inspected: alphabetic literals become keywords, non-alphabetic
// ones become punctuation.
func tokenKindOf(ttype int, literal string) TokenKind {
	switch ttype {
	case slq.SLQLexerHANDLE:
		return TokenHandle
	case slq.SLQLexerNAME:
		return TokenName
	case slq.SLQLexerID, slq.SLQLexerARG:
		return TokenIdentifier
	case slq.SLQLexerSTRING:
		return TokenString
	case slq.SLQLexerNUMBER, slq.SLQLexerNN, slq.SLQLexerDIGITS, slq.SLQLexerIDNUM:
		return TokenNumber
	case slq.SLQLexerBOOL:
		return TokenBool
	case slq.SLQLexerNULL:
		return TokenNull
	case slq.SLQLexerPROPRIETARY_FUNC_NAME,
		slq.SLQLexerJOIN_TYPE,
		slq.SLQLexerWHERE,
		slq.SLQLexerGROUP_BY,
		slq.SLQLexerHAVING,
		slq.SLQLexerORDER_BY,
		slq.SLQLexerALIAS_RESERVED:
		return TokenKeyword
	case slq.SLQLexerLPAR,
		slq.SLQLexerRPAR,
		slq.SLQLexerLBRA,
		slq.SLQLexerRBRA,
		slq.SLQLexerCOMMA,
		slq.SLQLexerPIPE,
		slq.SLQLexerCOLON,
		slq.SLQLexerLT,
		slq.SLQLexerLT_EQ,
		slq.SLQLexerGT,
		slq.SLQLexerGT_EQ,
		slq.SLQLexerNEQ,
		slq.SLQLexerEQ:
		return TokenPunc
	}

	// Anonymous literal tokens (T__N): use the literal text to decide.
	s := strings.Trim(literal, "'")
	if s == "" {
		return TokenUnknown
	}
	if isAlphaWord(s) {
		return TokenKeyword
	}
	return TokenPunc
}

// isAlphaWord reports whether s consists entirely of letters and
// underscores (i.e., looks like a keyword rather than punctuation).
func isAlphaWord(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && r != '_' {
			return false
		}
	}
	return true
}

// JoinQueryArgs joins the query args, as in sq '@src.actor' '| .first_name',
// into one query. It separates them with a space, unless the query so far
// ends inside a `#` comment: then it uses a newline, so that the comment
// ends at the end of its arg, rather than hiding the args after it. A space
// is kept elsewhere, such as inside a string literal that spans args, as in
// sq '"a' 'b"'.
func JoinQueryArgs(args []string) string {
	var sb strings.Builder
	// Lexing the whole query so far for every arg would take time quadratic
	// in the number of args. Instead, lex only from start, a point where the
	// lexer is in its initial state: after the newline that ends a comment,
	// or after an arg that lexed cleanly. And lex only after an arg with a
	// '#': only such an arg can leave a comment open. This is linear while
	// the query so far lexes cleanly. After a lex error, such as a string
	// literal still open across args, start can't advance, so each later
	// arg with a '#' lexes the query again from there: the cost grows with
	// the length of that part of the query and the number of such args.
	var start int
	var openComment, resync bool
	for i, arg := range args {
		if i > 0 {
			if openComment {
				sb.WriteByte('\n')
			} else {
				sb.WriteByte(' ')
			}
			if openComment || resync {
				start = sb.Len()
			}
		}
		sb.WriteString(arg)

		openComment, resync = false, false
		if strings.ContainsRune(arg, '#') {
			var clean bool
			openComment, clean = endsInComment(sb.String()[start:])
			resync = clean && !openComment
		}
	}
	return sb.String()
}

// endsInComment reports whether input, the start of an SLQ query, ends
// inside a `#` comment, so that text appended to it on the same line would
// be part of the comment. It also reports whether input lexed without
// error: if so, and input doesn't end in a comment, the lexer is in its
// initial state at the end of input. If input doesn't lex cleanly, as when
// it ends inside an unclosed string literal, comment is false: after a lex
// error, the lexer's recovery can make a `#` that isn't one look like a
// comment.
func endsInComment(input string) (comment, clean bool) {
	if input == "" {
		return false, true
	}

	lex := slq.NewSLQLexer(antlr.NewInputStream(input))
	lex.RemoveErrorListeners()
	errs := &lexErrorCounter{}
	lex.AddErrorListener(errs)

	var last antlr.Token
	for {
		t := lex.NextToken()
		if t == nil || t.GetTokenType() == antlr.TokenEOF {
			break
		}
		last = t
	}

	if errs.count > 0 {
		return false, false
	}

	// The lexer skips whitespace, so last can be a comment that a line
	// break follows: then the comment has ended.
	comment = last != nil && last.GetTokenType() == slq.SLQLexerLINECOMMENT &&
		last.GetStop() == utf8.RuneCountInString(input)-1
	return comment, true
}

// resumingListener is an antlr.ErrorListener for Tokenize's lexer. Like
// parseSLQ's lexer, it resumes at a failed-on character that can begin a
// token, rather than dropping it: see resumeAtFailedOnChar.
type resumingListener struct {
	*antlr.DefaultErrorListener
	starts tokenStarts
	input  string
	runes  []rune // input as runes, converted on the first error
}

// SyntaxError implements antlr.ErrorListener.
func (l *resumingListener) SyntaxError(recognizer antlr.Recognizer, _ any, _, _ int, _ string,
	_ antlr.RecognitionException,
) {
	lex, ok := recognizer.(*antlr.BaseLexer)
	if !ok {
		return
	}
	if l.runes == nil {
		l.runes = []rune(l.input)
	}
	start, idx := lex.TokenStartCharIndex, lex.GetInputStream().Index()
	if idx > start && idx < len(l.runes) && l.starts.canBegin(l.runes[idx]) {
		resumeAtFailedOnChar(lex, l.runes, idx)
	}
}

// lexErrorCounter is an antlr.ErrorListener that counts lexer errors.
type lexErrorCounter struct {
	*antlr.DefaultErrorListener
	count int
}

// SyntaxError implements antlr.ErrorListener.
func (c *lexErrorCounter) SyntaxError(antlr.Recognizer, any, int, int, string, antlr.RecognitionException) {
	c.count++
}
