package ast

import (
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	antlr "github.com/antlr4-go/antlr/v4"
	"github.com/clipperhouse/uax29/v2/graphemes"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// parseMu serializes SLQ parsing. The ANTLR Go runtime shares the generated
// parser's DFA cache across all parser instances, and isn't safe for concurrent
// use: while one parser adds a DFA state, it rewrites ATNConfig contexts that
// another parser may be reading. See antlr/antlr4#2040 and sq #1514.
//
// Lexing alone (see Tokenize) doesn't need the lock: the runtime's own locks
// cover the lexer's DFA.
var parseMu sync.Mutex

// parseSLQ processes SLQ input text and returns a parse tree. It
// executes both lexer and parser phases. If catalogSchema is true, input is
// a --src.schema value that ParseCatalogSchema has made into SLQ, and the
// SLQ that has no place in one is a syntax error: see checkCatalogSchema.
func parseSLQ(log *slog.Logger, input string, catalogSchema bool) (*slq.QueryContext, error) {
	parseMu.Lock()
	defer parseMu.Unlock()

	stmt, tokens, lexErrs, parseErrs := antlrParse(log, input)
	lexErrs.logDiagnostics()
	parseErrs.logDiagnostics()

	// Gather the issues from every stage, so that the first issue reported is
	// the earliest problem in the input, whichever stage found it. The
	// post-parse checks run even when ANTLR reported errors: its recovered
	// parse tree still holds the input's real tokens.
	issues := make([]ParseIssue, 0, len(lexErrs.issues)+len(parseErrs.issues))
	issues = append(issues, lexErrs.issues...)
	parserIssues := parseErrs.issues
	if len(lexErrs.rejections) > 0 && len(parserIssues) > 0 {
		parserIssues = independentParserIssues(log, lexErrs.inputRuneSlice(), parserIssues, lexErrs.rejections)
	}
	issues = append(issues, parserIssues...)
	lastRejected := -1
	if n := len(lexErrs.rejections); n > 0 {
		lastRejected = lexErrs.rejections[n-1].span.Stop
	}
	placeEOFIssues(issues, tokens.GetAllTokens(), input, lastRejected)
	if catalogSchema {
		// Before checkStatement, so that, of two issues at one position, the
		// more specific one is kept: in "sales :x", the alias isn't allowed at
		// all, which matters more than the whitespace before it.
		issues = append(issues, checkCatalogSchema(stmt, input)...)
	}
	issues = append(issues, checkStatement(stmt, input)...)
	issues = append(issues, checkComments(tokens.GetAllTokens(), input, catalogSchema)...)
	if len(issues) > 0 {
		return nil, errz.Err(&ParseError{Input: input, Issues: orderIssues(issues)})
	}

	qCtx, ok := stmt.Query(0).(*slq.QueryContext)
	if !ok {
		return nil, errorf("expected *slq.QueryContext, but got %T", stmt.Query(0))
	}
	return qCtx, nil
}

// antlrParse runs the SLQ lexer and parser over input, and returns the parse
// tree, the lexer's tokens, and the listeners that collected the lexer's and
// the parser's errors. The caller must hold parseMu.
func antlrParse(log *slog.Logger, input string) (stmt slq.IStatementContext,
	tokens *antlr.CommonTokenStream, lexErrs, parseErrs *antlrErrorListener,
) {
	lex := slq.NewSLQLexer(antlr.NewInputStream(input))
	lex.RemoveErrorListeners() // the generated lexer has default listeners we don't want
	lexErrs = &antlrErrorListener{name: "lexer", log: log, input: input}
	lex.AddErrorListener(lexErrs)

	tokens = antlr.NewCommonTokenStream(lex, antlr.TokenDefaultChannel)
	p := slq.NewSLQParser(tokens)
	p.RemoveErrorListeners() // the generated parser has default listeners we don't want
	parseErrs = &antlrErrorListener{name: "parser", log: log, input: input}
	p.AddErrorListener(parseErrs)

	// Parse from the EOF-anchored statement rule rather than from query, so
	// that tokens after a complete query are a syntax error instead of being
	// silently dropped. See #1497.
	stmt = p.Statement()

	// The parser has read all of the input, so the lexer has too.
	lexErrs.finishRejections()
	return stmt, tokens, lexErrs, parseErrs
}

var _ antlr.ErrorListener = (*antlrErrorListener)(nil)

// antlrErrorListener collects lexer and parser errors emitted by ANTLR
// during parseSLQ and converts them into a structured ParseError. One
// instance is attached to the lexer and a separate instance to the
// parser; their issues are checked independently by parseSLQ.
type antlrErrorListener struct {
	// recognizer is the parser/lexer the listener is attached to. Used
	// to look up literal names when building did-you-mean suggestions.
	recognizer antlr.Recognizer
	log        *slog.Logger

	name     string // "lexer" or "parser"
	input    string
	issues   []ParseIssue
	warnings []string
	// inputRunes lazily caches []rune(input) so multiple lexer errors on the
	// same input don't each re-convert the whole string. See inputRuneSlice.
	inputRunes []rune

	// rejections holds, for the lexer, the text it rejected and dropped, in
	// input order. See lexerError.
	rejections []rejection
}

// rejection is a run of input the lexer rejected and dropped.
type rejection struct {
	// span is the rejected text, as rune offsets into the input.
	span Span

	// issue is the index into antlrErrorListener.issues of the issue that
	// reports the rejection.
	issue int

	// inError is true when the issue's last character is one that no token
	// can begin with, such as '日'. Only such characters join a run.
	inError bool
}

// inputRuneSlice returns input as a rune slice, converting once and caching
// the result for reuse across multiple lexer errors.
func (el *antlrErrorListener) inputRuneSlice() []rune {
	if el.inputRunes == nil {
		el.inputRunes = []rune(el.input)
	}
	return el.inputRunes
}

// SyntaxError implements antlr.ErrorListener.
func (el *antlrErrorListener) SyntaxError(recognizer antlr.Recognizer, offendingSymbol any,
	line, column int, msg string, _ antlr.RecognitionException,
) {
	if el.name == "lexer" && offendingSymbol == nil {
		el.lexerError(recognizer, line, column, msg)
		return
	}

	iss := ParseIssue{
		stage: el.name,
		Line:  line,
		Col:   column,
		Msg:   "",
	}

	if tok, ok := offendingSymbol.(antlr.Token); ok && tok != nil {
		iss.Token = tok.GetText()
		// The synthetic <EOF> token reports Stop == Start-1, yielding an
		// empty span (see Span.Empty) that marks the end-of-input position.
		iss.Span = &Span{Start: tok.GetStart(), Stop: tok.GetStop()}
	}

	iss.Msg = buildIssueMsg(iss.Token, msg)

	// Capture the recognizer on first call; used below to resolve expected
	// token IDs to literal names when computing did-you-mean suggestions.
	if el.recognizer == nil {
		el.recognizer = recognizer
	}

	// Compute did-you-mean Suggestion (parser stage only; lexer doesn't
	// expose an expected-token set). The expected-types slice is intentionally
	// local — it's only used here.
	if iss.Token != "" {
		if p, ok := recognizer.(antlr.Parser); ok {
			if set := p.GetExpectedTokens(); set != nil {
				ivs := set.GetIntervals()
				pairs := make([][2]int, 0, len(ivs))
				for _, iv := range ivs {
					pairs = append(pairs, [2]int{iv.Start, iv.Stop})
				}
				expectedTypes := collectExpectedTokenTypes(pairs)
				if len(expectedTypes) > 0 {
					literals := el.recognizer.GetLiteralNames()
					candidates := expectedTokenLiterals(expectedTypes, literals)
					iss.Suggestion = suggestForToken(iss.Token, candidates)
				}
			}
		}
	}

	el.issues = append(el.issues, iss)
}

// lexerError records an error from the lexer, which carries no token. The
// lexer fails on a character, having read the text from where the failed
// token began, at (line, column). When the failed-on character can't begin
// any token, as with '日', the lexer rejects the text through that
// character, and the issue names it rather than the start of the failed
// token: in ".日", the '.' is in error only because of the '日'. If that
// character is part of a user-perceived character that begins before it,
// as a combining mark is, the issue names that whole character. Otherwise,
// as in ".)", the failed-on character is fine on its own: the lexer rejects
// only the text before it, and the issue names the start of the failed
// token. A rejection whose named character can't begin any token, and
// directly follows the previous issue's last character, which can't either,
// extends that issue, so a run of such characters, such as "日本", is one
// issue.
func (el *antlrErrorListener) lexerError(recognizer antlr.Recognizer, line, column int, msg string) {
	runes := el.inputRuneSlice()

	// ANTLR reports the position as (line, column), where column is 0-based
	// within the line. The lexer, passed as recognizer, also holds the
	// failed token's absolute rune offset, and its input position is the
	// character it failed on.
	lex, ok := recognizer.(*antlr.BaseLexer)
	if !ok || lex.TokenStartCharIndex < 0 || lex.TokenStartCharIndex >= len(runes) {
		el.issues = append(el.issues, ParseIssue{
			stage: el.name,
			Line:  line,
			Col:   column,
			Msg:   buildIssueMsg("", msg),
		})
		return
	}
	start := lex.TokenStartCharIndex

	// bad is the character the issue names, and stop is the last rejected
	// character. When the lexer fails at the end of the input, as for an
	// unterminated string, there's no failed-on character.
	bad, stop := start, start
	var inError bool
	switch idx := lex.GetInputStream().Index(); {
	case idx == start && idx < len(runes):
		// The lexer rejected the character as soon as it saw it, so no
		// token can begin with it.
		bad, inError = idx, true
	case idx > start && idx < len(runes):
		if !canBeginToken(runes[idx]) {
			bad, stop, inError = idx, idx, true
			break
		}
		// The failed-on character is fine on its own: have the lexer resume
		// at it, so that in ".<=", the '<' still begins "<=".
		stop = idx
		if resumeAtFailedOnChar(lex) {
			stop = idx - 1
		}
	case idx >= len(runes):
		stop = len(runes) - 1
	}

	// Extend the previous issue when this one's character directly follows
	// it, and both are in error. In ". 日", the lexer rejects ". " and then
	// "日", but the space isn't in error, so "日" is an issue of its own.
	// Likewise in "^.日", the lexer rejects "^" and then ".日", and "日" is
	// an issue of its own. And in '日"', the '"' begins a string that the
	// lexer rejects as unterminated, but it isn't in error itself.
	if n := len(el.rejections); n > 0 && inError && el.rejections[n-1].inError &&
		bad == el.issues[el.rejections[n-1].issue].Span.Stop+1 {
		rej := &el.rejections[n-1]
		rej.span.Stop = stop
		el.issues[rej.issue].Span.Stop = bad
		return
	}

	// A character in error, such as a combining mark, can be part of a
	// user-perceived character that begins before it: in ".á" written as 'a'
	// and U+0301, the lexer accepts ".a" and rejects the mark, which is drawn
	// on the 'a'. The issue then reports that whole character, from its
	// first rune, though not overlapping the previous issue.
	issStart := bad
	if inError {
		issStart = graphemeStart(runes, bad)
		if n := len(el.issues); n > 0 && el.issues[n-1].Span != nil {
			issStart = max(issStart, el.issues[n-1].Span.Stop+1)
		}
	}

	// The issue's Token and Msg are set by finishRejections, once the run
	// that the issue reports is complete. Its position is that of start,
	// which ANTLR reports, moved to issStart. A user-perceived character
	// never spans lines, so moving back from start stays on its line.
	var issLine, issCol int
	if issStart >= start {
		issLine, issCol = advanceLineCol(line, column, runes[start:issStart])
	} else {
		issLine, issCol = line, column-(start-issStart)
	}
	el.rejections = append(el.rejections, rejection{
		span:    Span{Start: start, Stop: stop},
		issue:   len(el.issues),
		inError: inError,
	})
	el.issues = append(el.issues, ParseIssue{
		stage: el.name,
		Line:  issLine,
		Col:   issCol,
		Span:  &Span{Start: issStart, Stop: bad},
	})
}

// graphemeLookback bounds how many runes graphemeStart looks back for the
// start of a user-perceived character.
const graphemeLookback = 32

// graphemeStart returns the offset in runes of the first rune of the
// user-perceived character (Unicode grapheme cluster) that runes[i] is part
// of, looking back no more than graphemeLookback runes. For a combining mark
// after a base character, it's the base character's offset; for most runes,
// it's i.
func graphemeStart(runes []rune, i int) int {
	lo := max(0, i-graphemeLookback)
	off, last := lo, i
	iter := graphemes.FromString(string(runes[lo : i+1]))
	for iter.Next() {
		last = off
		off += utf8.RuneCountInString(iter.Value())
	}
	return last
}

// finishRejections sets the Token and Msg of each issue that reports
// rejected text, from the issue's span. It's called once the lexer has read
// all of the input, so that a run of rejected characters, which lexerError
// grows a character at a time, has its text built just once.
func (el *antlrErrorListener) finishRejections() {
	if len(el.rejections) == 0 {
		return
	}

	runes := el.inputRuneSlice()
	for _, rej := range el.rejections {
		iss := &el.issues[rej.issue]
		iss.Token = string(runes[iss.Span.Start : iss.Span.Stop+1])
		iss.Msg = buildIssueMsg(iss.Token, "")
	}
}

// resumeAtFailedOnChar makes lex, which has just failed on the character at
// its input position, a character that can begin a token, resume at that
// character, and reports whether it did. It's called from an error listener.
// After the listener returns, the lexer's recovery drops the character at
// its input position and resumes after it. So the input is stepped back one
// character, onto the already rejected character before it, for recovery to
// drop instead, and the lexer's column is stepped back with it. That
// character is never '\n', since no token but a string or comment holds one,
// and neither fails on a character that follows it. Should that ever not
// hold, lex is left as is, and recovery drops the failed-on character as
// ANTLR does by default. The characters are read from lex's input stream, so
// that the caller needn't have the input as runes.
func resumeAtFailedOnChar(lex *antlr.BaseLexer) bool {
	in := lex.GetInputStream()
	sim, ok := lex.Interpreter.(*antlr.LexerATNSimulator)
	if !ok || in.Index() <= lex.TokenStartCharIndex || in.LA(1) == antlr.TokenEOF || in.LA(-1) == '\n' {
		return false
	}
	in.Seek(in.Index() - 1)
	sim.CharPositionInLine--
	return true
}

// canBeginToken reports whether some token rule of the lexer accepts r as the
// first character of a token, even if the token needs more characters to
// complete. It's false for a character, such as '^' or '日', that the lexer
// rejects as soon as it sees it. Every token of the grammar begins with an
// ASCII character, so the answer for each is worked out once, by the lexer,
// and it's false for every other rune: TestCanBeginToken_NonASCII checks
// that against the lexer.
func canBeginToken(r rune) bool {
	return r >= 0 && r < utf8.RuneSelf && asciiTokenStarts()[r]
}

// asciiTokenStarts returns, for each ASCII rune, whether it can begin a
// token. See canBeginToken.
var asciiTokenStarts = sync.OnceValue(func() *[utf8.RuneSelf]bool {
	var starts [utf8.RuneSelf]bool
	for r := range starts {
		starts[r] = lexerCanBeginToken(rune(r))
	}
	return &starts
})

// lexerCanBeginToken reports whether the lexer, given r alone, accepts it as
// the first character of a token. See canBeginToken.
func lexerCanBeginToken(r rune) bool {
	lex := slq.NewSLQLexer(antlr.NewInputStream(string(r)))
	lex.RemoveErrorListeners()
	first := &firstCharErrListener{DefaultErrorListener: antlr.NewDefaultErrorListener()}
	lex.AddErrorListener(first)
	lex.GetAllTokens()
	return !first.rejected
}

// firstCharErrListener records whether the lexer rejected its input's first
// character without consuming it: that is, whether no token rule begins
// with that character. See lexerCanBeginToken.
type firstCharErrListener struct {
	*antlr.DefaultErrorListener
	rejected bool
}

// SyntaxError implements antlr.ErrorListener.
func (el *firstCharErrListener) SyntaxError(recognizer antlr.Recognizer, _ any, _, _ int, _ string,
	_ antlr.RecognitionException,
) {
	if lex, ok := recognizer.(*antlr.BaseLexer); ok && lex.GetInputStream().Index() == 0 {
		el.rejected = true
	}
}

// rejectionPlaceholder stands in for a run of rejected text when input is
// parsed again by independentParserIssues. It's a name, which fits most
// places a token can go. The spaces keep it from joining the tokens around
// it.
const rejectionPlaceholder = " .x "

// independentParserIssues returns those of issues, the parser's, that don't
// stem from text the lexer rejected. The lexer drops rejected text, so the
// parser can report an error that's only a consequence of the gap the text
// left: for "@q | .日本 | .b", the parser sees "@q | | .b" and reports the
// second '|'. runes is the input. It parses input again, so the caller must
// hold parseMu.
//
// An issue is dropped only if its token is the first after a run of rejected
// text, and the run could have filled the gap. To tell, the input is parsed
// again with each run replaced by a placeholder name. The run could have
// filled the gap if that parse reports no issue at all up to and including
// the dropped issue's place. For "@q | .日本 | .b", that parse, of
// "@q |  .x  | .b", reports nothing. But "@q | .a ^ )" keeps its ')', since
// "@q | .a  .x  )" fails at the ')', and "@q | 1 ^)" keeps its ')' too,
// since "@q | 1  .x )" fails at the placeholder, which doesn't fit there.
// Any earlier issue in that parse counts too, since the parser's recovery
// from it can hide a later error. That holds even for an issue the original
// parse also reports at the same place, such as the stray ')' in
// "@q | ) | .日本": both parses recover from it by skipping tokens, and once a
// placeholder adds a token the original lacks, the two can diverge. So that
// query keeps its spurious "unexpected end of input", rather than risk
// hiding a real error elsewhere.
func independentParserIssues(log *slog.Logger, runes []rune, issues []ParseIssue,
	rejections []rejection,
) []ParseIssue {
	// A run is adjacent rejections, which share one placeholder.
	type run struct {
		stop  int // offset in runes of the run's last rune
		next  int // offset in runes of the first token after the run
		shift int // shift of the offsets after the run, into the placeholder input
	}
	var (
		sb    strings.Builder
		runs  []run
		prev  int
		shift int
	)
	placeholderLen := utf8.RuneCountInString(rejectionPlaceholder)
	for i := 0; i < len(rejections); {
		start, stop := rejections[i].span.Start, rejections[i].span.Stop
		for i++; i < len(rejections) && rejections[i].span.Start == stop+1; i++ {
			stop = rejections[i].span.Stop
		}
		sb.WriteString(string(runes[prev:start]))
		sb.WriteString(rejectionPlaceholder)
		prev = stop + 1
		shift += placeholderLen - (stop - start + 1)
		runs = append(runs, run{
			stop:  stop,
			next:  skipBlank(runes, stop+1, len(runes)),
			shift: shift,
		})
	}
	sb.WriteString(string(runes[prev:]))

	// runBefore returns the run whose first following token is at off, if
	// there's one.
	runBefore := func(off int) (run, bool) {
		i := sort.Search(len(runs), func(i int) bool { return runs[i].stop >= off }) - 1
		if i < 0 || runs[i].next != off {
			return run{}, false
		}
		return runs[i], true
	}

	// The placeholder parse is needed only if some issue directly follows a
	// run.
	if !slices.ContainsFunc(issues, func(iss ParseIssue) bool {
		if iss.Span == nil {
			return false
		}
		_, ok := runBefore(iss.Span.Start)
		return ok
	}) {
		return issues
	}

	// firstReported is the offset of the placeholder parse's first issue.
	firstReported := math.MaxInt
	_, _, _, placeholderErrs := antlrParse(log, sb.String())
	for _, iss := range placeholderErrs.issues {
		if iss.Span != nil {
			firstReported = min(firstReported, iss.Span.Start)
		}
	}

	return slices.DeleteFunc(issues, func(iss ParseIssue) bool {
		if iss.Span == nil {
			return false
		}
		r, ok := runBefore(iss.Span.Start)
		return ok && firstReported > iss.Span.Start+r.shift
	})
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

// logDiagnostics emits the listener's collected issues and warnings to its
// logger at debug level. No-op when there's no logger or nothing to report.
func (el *antlrErrorListener) logDiagnostics() {
	if el.log == nil || len(el.issues)+len(el.warnings) == 0 {
		return
	}
	el.log.Debug("SLQ parse diagnostics", lga.Val, el.String())
}

func (el *antlrErrorListener) String() string {
	if len(el.issues)+len(el.warnings) == 0 {
		return el.name + ": no issues"
	}
	strs := make([]string, 0, len(el.issues)+len(el.warnings))
	for _, iss := range el.issues {
		strs = append(strs, fmt.Sprintf("%s: syntax error: [%d:%d] %s",
			iss.stage, iss.Line, iss.Col, iss.Msg))
	}
	strs = append(strs, el.warnings...)
	return strings.Join(strs, "\n")
}

var _ slq.SLQVisitor = (*parseTreeVisitor)(nil)

// parseTreeVisitor implements slq.SLQVisitor to
// generate the preliminary AST.
type parseTreeVisitor struct {
	log *slog.Logger

	// cur is the currently-active node of the AST.
	// This value is modified as the tree is descended.
	cur Node

	ast *AST
}

// using is a convenience function that sets v.cur to cur,
// executes fn, and then restores v.cur to its previous value.
// The type of the returned value is declared as "any" instead of
// error, because that's the generated antlr code returns "any".
func (v *parseTreeVisitor) using(node Node, fn func() any) any {
	prev := v.cur
	v.cur = node
	defer func() { v.cur = prev }()
	return fn()
}

// Visit implements antlr.ParseTreeVisitor.
func (v *parseTreeVisitor) Visit(ctx antlr.ParseTree) any {
	v.log.Debug(
		"Visit",
		lga.Type, stringz.Type(ctx),
		lga.Text, ctx.GetText(),
	)

	switch ctx := ctx.(type) {
	case *slq.SegmentContext:
		return v.VisitSegment(ctx)
	case *slq.ElementContext:
		return v.VisitElement(ctx)
	case *slq.HandleContext:
		return v.VisitHandle(ctx)
	case *slq.HandleTableContext:
		return v.VisitHandleTable(ctx)
	case *slq.SelectorContext:
		return v.VisitSelector(ctx)
	case *slq.FuncElementContext:
		return v.VisitFuncElement(ctx)
	case *slq.FuncContext:
		return v.VisitFunc(ctx)
	case *slq.FuncNameContext:
		return v.VisitFuncName(ctx)
	case *slq.JoinContext:
		return v.VisitJoin(ctx)
	case *slq.AliasContext:
		return v.VisitAlias(ctx)
	case *slq.JoinTableContext:
		return v.VisitJoinTable(ctx)
	case *slq.RowRangeContext:
		return v.VisitRowRange(ctx)
	case *slq.ExprElementContext:
		return v.VisitExprElement(ctx)
	case *slq.ExprContext:
		return v.VisitExpr(ctx)
	case *slq.GroupByContext:
		return v.VisitGroupBy(ctx)
	case *slq.GroupByTermContext:
		return v.VisitGroupByTerm(ctx)
	case *slq.HavingContext:
		return v.VisitHaving(ctx)
	case *slq.OrderByContext:
		return v.VisitOrderBy(ctx)
	case *slq.OrderByTermContext:
		return v.VisitOrderByTerm(ctx)
	case *slq.LiteralContext:
		return v.VisitLiteral(ctx)
	case *antlr.TerminalNodeImpl:
		return v.VisitTerminal(ctx)
	case *slq.SelectorElementContext:
		return v.VisitSelectorElement(ctx)
	case *slq.UniqueFuncContext:
		return v.VisitUniqueFunc(ctx)
	case *slq.CountFuncContext:
		return v.VisitCountFunc(ctx)
	case *slq.CountCallContext:
		return v.VisitCountCall(ctx)
	case *slq.WhereContext:
		return v.VisitWhere(ctx)
	case *slq.ArgContext:
		return v.VisitArg(ctx)
	case *slq.UnaryOperatorContext:
		return v.VisitUnaryOperator(ctx)
	}

	// should never be reached
	return errorf("unknown node type: %T", ctx)
}

// VisitChildren implements antlr.ParseTreeVisitor.
func (v *parseTreeVisitor) VisitChildren(ctx antlr.RuleNode) any {
	for _, child := range ctx.GetChildren() {
		tree, ok := child.(antlr.ParseTree)
		if !ok {
			return errorf("unknown child node type: %T(%s)", child, child.GetPayload())
		}

		err := v.Visit(tree)
		if err != nil {
			return err
		}
	}
	return nil
}

// VisitQuery implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitQuery(ctx *slq.QueryContext) any {
	v.ast = &AST{}
	v.ast.ctx = ctx
	v.ast.text = ctx.GetText()
	v.cur = v.ast

	for _, seg := range ctx.AllSegment() {
		err := v.VisitSegment(seg.(*slq.SegmentContext))
		if err != nil {
			return err
		}
	}

	return nil
}

// VisitElement implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitElement(ctx *slq.ElementContext) any {
	return v.VisitChildren(ctx)
}

// VisitStatement implements slq.SLQVisitor. It is never called: parseSLQ
// returns the statement's query, and buildAST visits that.
func (v *parseTreeVisitor) VisitStatement(_ *slq.StatementContext) any {
	return nil
}

// VisitUnaryOperator implements slq.SLQVisitor. It adds an OperatorNode for
// unary minus or plus to v.cur, ahead of the operand, so that `-.v` renders
// as `-"v"`. checkStatement has already rejected the other unary operators,
// which sq can't render.
func (v *parseTreeVisitor) VisitUnaryOperator(ctx *slq.UnaryOperatorContext) any {
	switch text := ctx.GetText(); text {
	case "-", "+":
		return v.VisitChildren(ctx)
	default:
		return errorf("unsupported operator '%s'", text)
	}
}

// VisitTerminal implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitTerminal(ctx antlr.TerminalNode) any {
	val := ctx.GetText()

	if isOperator(val) {
		op := &OperatorNode{}
		op.ctx = ctx
		op.text = ctx.GetText()

		err := op.SetParent(v.cur)
		if err != nil {
			return err
		}

		err = v.cur.AddChild(op)
		if err != nil {
			return err
		}
		return nil
	}

	// Unknown terminal, but that's not a problem.
	return nil
}

// VisitErrorNode implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitErrorNode(ctx antlr.ErrorNode) any {
	v.log.Debug("Error node", lga.Val, ctx.GetText())
	return nil
}

// lineColForOffset returns the position of the rune at offset off in runes,
// as ANTLR reports a position: a 1-based line, and a 0-based column within
// that line.
func lineColForOffset(runes []rune, off int) (line, col int) {
	return advanceLineCol(1, 0, runes[:off])
}

// advanceLineCol returns the position, as ANTLR reports a position, reached
// from position (fromLine, fromCol) by passing over runes.
func advanceLineCol(fromLine, fromCol int, runes []rune) (line, col int) {
	line, col = fromLine, fromCol
	for _, r := range runes {
		if r == '\n' {
			line, col = line+1, 0
		} else {
			col++
		}
	}
	return line, col
}

// buildIssueMsg produces a terse, sq-flavored error message. When token
// is non-empty it returns "unexpected '<token>'" (or "unexpected end of
// input" for the synthetic <EOF> token), ignoring antlrMsg. For lexer
// errors with no token, it falls back to antlrMsg with ANTLR's
// "token recognition error at: " prefix stripped.
func buildIssueMsg(token, antlrMsg string) string {
	if token != "" && token != "<EOF>" {
		return fmt.Sprintf("unexpected '%s'", token)
	}
	if token == "<EOF>" {
		return "unexpected end of input"
	}
	// Lexer error: no token formed. ANTLR's lexer messages are
	// usually compact and useful as-is (e.g. "token recognition
	// error at: '#'"). Strip the "token recognition error at: "
	// prefix to make it terser.
	const lexerPrefix = "token recognition error at: "
	if after, ok := strings.CutPrefix(antlrMsg, lexerPrefix); ok {
		return "unexpected " + after
	}
	return antlrMsg
}
