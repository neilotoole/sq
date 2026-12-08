// Package sqlparser contains SQL parsing functionality for SQLite.
package sqlparser

//go:generate ./generate.sh

import (
	"fmt"
	"strings"
	"sync"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser/sqlite"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// EqualIdent reports whether identifiers a and b name the same object in
// SQLite, which compares identifiers case-insensitively but folds only
// ASCII letters. Unlike strings.EqualFold, which applies Unicode case
// folding, it treats "widget_K" (with a Kelvin sign, U+212A) and
// "widget_k" as different names, as SQLite does (gh1311). The comparison
// is byte-wise, which is safe for UTF-8 because ASCII bytes never occur
// inside a multi-byte sequence.
func EqualIdent(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// trimIdentQuotes trims any of the legal quote characters from s.
// These are double quote, single quote, backtick, and square brackets.
//
//	[actor] -> actor
//	"actor" -> actor
//	`actor` -> actor
//	'actor' -> actor
//
// Within a quoted identifier, SQLite escapes the quote character by
// doubling it, and trimIdentQuotes collapses the escape:
//
//	"my""col" -> my"col
//	'my''col' -> my'col
//	`my``col` -> my`col
//
// Square brackets have no escape mechanism in SQLite (a ] cannot appear
// inside [..]), so bracket content is returned verbatim.
//
// If s is empty, unquoted, or is malformed, it is returned unchanged.
func trimIdentQuotes(s string) string {
	if len(s) < 2 {
		return s
	}

	switch q := s[0]; q {
	case '"', '`', '\'':
		if s[len(s)-1] == q {
			body := s[1 : len(s)-1]
			return strings.ReplaceAll(body, string([]byte{q, q}), string(q))
		}
	case '[':
		if s[len(s)-1] == ']' {
			return s[1 : len(s)-1]
		}
	default:
	}
	return s
}

// parseMu serializes SQLite statement parsing. The ANTLR Go runtime shares the
// generated parser's DFA cache across all parser instances, and isn't safe for
// concurrent use: while one parser adds a DFA state, it rewrites ATNConfig
// contexts that another parser may be reading. See antlr/antlr4#2040 and sq
// #1514.
var parseMu sync.Mutex

// ruleFunc invokes a parser rule (the entry point for the parse) on p,
// e.g. p.Create_table_stmt().
type ruleFunc func(p *sqlite.SQLiteParser) antlr.ParserRuleContext

// parseRule parses input with rule, and returns the parse tree.
//
// If twoStage is true, it first parses in SLL prediction mode, which is much
// faster for this grammar: in the default LL mode, the parser keeps falling
// back to full-context prediction, whose results ANTLR doesn't cache. If the
// SLL parse reports any lexer or parser error, or doesn't consume all of
// input, parseRule throws it away and parses input again from scratch in LL
// mode, so the outcome for invalid input and the errors it reports are the
// same as for a plain LL parse. This is the two-stage strategy described in
// the ALL(*) paper. See #1520.
//
// The check that the SLL parse consumed all of input matters because the
// CREATE rules don't end with EOF. Where SLL resolves an expr ambiguity
// differently than LL, it can stop early without error, e.g. it parses the
// partial index condition "a IS NOT NULL AND b > 0" as "a IS NOT", with NOT
// as a column name, and leaves the rest of the input unread.
//
// The SLL stage doesn't use antlr.BailErrorStrategy, which would stop the
// parse at the first error: in the Go runtime (v4.13.1), the generated rule
// code clears the cancellation that BailErrorStrategy sets, and its
// DefaultErrorStrategy.ReportError prints "unknown recognition error type" to
// stdout. The SLL stage uses the default strategy, and checks for errors
// afterward. That only costs anything for input that takes the LL retry.
//
// If twoStage is false, parseRule parses only in LL mode. That's for a rule
// whose typical input fails the SLL stage, where the SLL attempt only adds
// cost, and for tests that check that both modes produce the same tree.
func parseRule(input string, rule ruleFunc, twoStage bool) (antlr.ParserRuleContext, error) {
	parseMu.Lock()
	defer parseMu.Unlock()

	if twoStage {
		tree, atEOF, err := parseOnce(input, rule, antlr.PredictionModeSLL)
		if err == nil && atEOF {
			return tree, nil
		}
	}

	tree, _, err := parseOnce(input, rule, antlr.PredictionModeLL)
	if err != nil {
		return nil, err
	}
	return tree, nil
}

// parseOnce lexes and parses input with rule, using the given ANTLR
// prediction mode. It returns the parse tree, and whether the parse consumed
// all of input. A lexer error takes precedence over a parser error. The
// caller must hold parseMu.
func parseOnce(input string, rule ruleFunc, predictionMode int) (tree antlr.ParserRuleContext,
	atEOF bool, err error,
) {
	lex := sqlite.NewSQLiteLexer(antlr.NewInputStream(input))
	lex.RemoveErrorListeners() // the generated lexer has default listeners we don't want
	lexErrs := &antlrErrorListener{name: "lexer"}
	lex.AddErrorListener(lexErrs)

	tokens := antlr.NewCommonTokenStream(lex, 0)
	p := sqlite.NewSQLiteParser(tokens)
	p.GetInterpreter().SetPredictionMode(predictionMode)
	p.RemoveErrorListeners() // the generated parser has default listeners we don't want
	parseErrs := &antlrErrorListener{name: "parser"}
	p.AddErrorListener(parseErrs)

	tree = rule(p)

	if err = lexErrs.error(); err != nil {
		return nil, false, errz.Err(err)
	}
	if err = parseErrs.error(); err != nil {
		return nil, false, errz.Err(err)
	}
	return tree, tokens.LA(1) == antlr.TokenEOF, nil
}

var _ antlr.ErrorListener = (*antlrErrorListener)(nil)

// antlrErrorListener implements antlr.ErrorListener.
// TODO: this is a copy of the same-named type in libsq/ast/parser.go.
// It should be moved to a common package.
type antlrErrorListener struct {
	err      error
	name     string
	errs     []string
	warnings []string
}

// SyntaxError implements antlr.ErrorListener.
//
//nolint:revive
func (el *antlrErrorListener) SyntaxError(recognizer antlr.Recognizer, offendingSymbol any,
	line, column int, msg string, e antlr.RecognitionException,
) {
	text := fmt.Sprintf("%s: syntax error: [%d:%d] %s", el.name, line, column, msg)
	el.errs = append(el.errs, text)
}

// ReportAmbiguity implements antlr.ErrorListener.
//
//nolint:revive
func (el *antlrErrorListener) ReportAmbiguity(recognizer antlr.Parser, dfa *antlr.DFA,
	startIndex, stopIndex int, exact bool, ambigAlts *antlr.BitSet, configs *antlr.ATNConfigSet,
) {
	tok := recognizer.GetCurrentToken()
	text := fmt.Sprintf("%s: syntax ambiguity: [%d:%d]", el.name, startIndex, stopIndex)
	text = text + "  >>" + tok.GetText() + "<<"
	el.warnings = append(el.warnings, text)
}

// ReportAttemptingFullContext implements antlr.ErrorListener.
//
//nolint:revive
func (el *antlrErrorListener) ReportAttemptingFullContext(recognizer antlr.Parser, dfa *antlr.DFA,
	startIndex, stopIndex int, conflictingAlts *antlr.BitSet, configs *antlr.ATNConfigSet,
) {
	text := fmt.Sprintf("%s: attempting full context: [%d:%d]", el.name, startIndex, stopIndex)
	el.warnings = append(el.warnings, text)
}

// ReportContextSensitivity implements antlr.ErrorListener.
//
//nolint:revive
func (el *antlrErrorListener) ReportContextSensitivity(recognizer antlr.Parser, dfa *antlr.DFA,
	startIndex, stopIndex, prediction int, configs *antlr.ATNConfigSet,
) {
	text := fmt.Sprintf("%s: context sensitivity: [%d:%d]", el.name, startIndex, stopIndex)
	el.warnings = append(el.warnings, text)
}

func (el *antlrErrorListener) error() error {
	if el.err == nil && len(el.errs) > 0 {
		msg := strings.Join(el.errs, "\n")
		el.err = &parseError{msg: msg}
	}
	return el.err
}

func (el *antlrErrorListener) String() string {
	if len(el.errs)+len(el.warnings) == 0 {
		return el.name + ": no issues"
	}

	strs := make([]string, 0, len(el.errs)+len(el.warnings))
	strs = append(strs, el.errs...)
	strs = append(strs, el.warnings...)

	return strings.Join(strs, "\n")
}

// parseError represents an error in lexing/parsing input.
type parseError struct {
	msg string
	// TODO: parse error should include more detail, such as
	// the offending token, position, etc.
}

// Error implements error.
func (p *parseError) Error() string {
	return p.msg
}
