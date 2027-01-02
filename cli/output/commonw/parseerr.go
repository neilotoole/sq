package commonw

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	runewidth "github.com/mattn/go-runewidth"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

const (
	// parseErrIndent is the two-space prefix used before input and caret lines.
	parseErrIndent = "  "
	// parseErrCaret is the repeated character that marks the offending span.
	parseErrCaret = "~"
)

// writeIssueSummary writes the one-line "sq: syntax error ..." summary for a
// single issue. It is shared by [RenderParseError] and
// [RenderParseErrorSummary] so the two renderings can't drift. A control
// character in the issue's message, other than a tab, is shown as a symbol,
// as in the echoed query.
func writeIssueSummary(w io.Writer, pr *output.Printing, iss ast.ParseIssue) {
	pr.Error.Fprintf(w, "sq: syntax error at line %d, col %d: %s\n",
		iss.Line, iss.DisplayCol(), ShowControlCharsInText(iss.Msg))
}

// RenderParseErrorSummary writes only the one-line summary for pe's first
// issue, as [RenderParseError] shows only the first, e.g.:
//
//	sq: syntax error at line 1, col 10: unexpected 'mx'
//
// It omits the highlighted input line, caret, and "did you mean" suggestion
// that [RenderParseError] emits. This is the rendering used when the
// error.format.text.verbose option is false.
func RenderParseErrorSummary(w io.Writer, pr *output.Printing, pe *ast.ParseError) {
	if pe == nil || len(pe.Issues) == 0 {
		return
	}
	writeIssueSummary(w, pr, *pe.First())
}

// RenderParseError writes a multi-line, position-highlighted error
// rendering of pe's first issue to w. Later issues are often consequences of
// the first, and a report of several is long, so they're not shown; the JSON
// error format has every issue. The rendering is:
//
//	sq: syntax error at line L, col C: <msg>
//
//	  <input line>
//	  <caret line>
//	did you mean '<suggestion>'?  // only if Suggestion is set
//
// When pr's colors are enabled, the input line is colorized per-token
// using sq's standard palette (handle, key, keyword, number, string,
// punc, etc.), with pr.ErrorHilite overlaid on the offending span.
// The caret line uses pr.Error.
//
// Multi-line input falls back to plain text with hilite overlay only.
func RenderParseError(w io.Writer, pr *output.Printing, pe *ast.ParseError) {
	if pe == nil || len(pe.Issues) == 0 {
		return
	}
	pr = pr.Scoped(theme.ScopeSLQ)

	lines := strings.Split(pe.Input, "\n")

	// Tokenize for syntax-aware coloring of the input line.
	// Multi-line input uses the plain text + hilite fallback because
	// per-line slicing of tokens (which carry global rune offsets) is
	// not implemented.
	multiLine := strings.Contains(pe.Input, "\n")
	var tokens []ast.Token
	if !multiLine {
		tokens = ast.Tokenize(pe.Input)
	}

	iss := *pe.First()
	writeIssueSummary(w, pr, iss)
	fmt.Fprintln(w)

	// Pick the source line. Line is 1-based.
	lineIdx := iss.Line - 1
	if lineIdx < 0 || lineIdx >= len(lines) {
		return
	}
	srcLine := lines[lineIdx]

	// The rune offset in the input at which srcLine starts: each line before
	// it, plus its '\n'.
	lineStart := 0
	for _, ln := range lines[:lineIdx] {
		lineStart += utf8.RuneCountInString(ln) + 1
	}

	// Compute span within srcLine, mapping the issue's absolute span
	// offsets onto this line.
	start, stop := spanWithinLine(srcLine, lineStart, iss)
	if n := len([]rune(srcLine)); start > n {
		start = n
	}

	srcRunes := []rune(srcLine)
	showControlChars(srcRunes)

	// Expand tabs to spaces, so that the input line and the caret line
	// below it agree whatever the terminal's tab width. From here on,
	// offsets index the expanded line: pos maps an offset in srcRunes to
	// one in it.
	var pos []int
	srcRunes, pos = expandTabs(srcRunes)
	if start >= 0 {
		start, stop = expandedOffset(pos, start), expandedOffset(pos, stop)
		if iss.Span != nil && iss.Span.Empty() {
			// A position, such as the end of input, is marked with one
			// '~', even on a tab expanded to several columns.
			stop = start + 1
		}
		start = markBase(srcRunes, start)
	}

	// Emit the input line. For single-line input we use token-driven
	// colorization (handle/keyword/number/etc.) with pr.ErrorHilite
	// overlaid on the offending span. For multi-line input we fall
	// back to plain text plus hilite; per-line slicing of tokens
	// (which carry global rune offsets) is not implemented.
	fmt.Fprint(w, parseErrIndent)
	switch {
	case multiLine:
		if start >= 0 && stop >= start && stop <= len(srcRunes) {
			fmt.Fprint(w, string(srcRunes[:start]))
			pr.ErrorHilite.Fprint(w, string(srcRunes[start:stop]))
			fmt.Fprint(w, string(srcRunes[stop:]))
		} else {
			fmt.Fprint(w, string(srcRunes))
		}
	default:
		renderColorizedLine(w, pr, srcRunes, expandTokens(tokens, pos), start, stop)
	}
	fmt.Fprintln(w)

	// Caret line. start and stop are rune offsets, but the terminal
	// advances by display columns, so wide runes (CJK, emoji) would
	// otherwise pull the caret left of the offending span. The EOF span's
	// stop sits one past the end of the line, so clamp it before slicing.
	if start >= 0 && stop > start {
		end := min(stop, len(srcRunes))
		// A span of zero width, such as a zero-width space, is marked
		// with one '~' at its place.
		caretWidth := max(runewidth.StringWidth(string(srcRunes[start:end])), 1)
		fmt.Fprint(w, parseErrIndent)
		fmt.Fprint(w, strings.Repeat(" ", runewidth.StringWidth(string(srcRunes[:start]))))
		pr.Error.Fprint(w, strings.Repeat(parseErrCaret, caretWidth))
		fmt.Fprintln(w)
	}

	// "did you mean 'max'?" directly follows the caret line (no blank
	// line). The quotes take the quote style (slq.punc.quote) and the
	// suggestion itself the string style, so the candidate reads as the
	// focus.
	if iss.Suggestion != "" {
		fmt.Fprint(w, "did you mean ")
		pr.PuncQuote.Fprint(w, "'")
		pr.String.Fprint(w, iss.Suggestion)
		pr.PuncQuote.Fprint(w, "'")
		fmt.Fprintln(w, "?")
	}
}

// colorForKind returns the style to use when rendering a token of the given
// kind, or nil if the token should render in default color. pr is scoped to
// slq.
func colorForKind(pr *output.Printing, kind ast.TokenKind) *colorz.Style {
	switch kind {
	case ast.TokenHandle:
		return pr.Handle
	case ast.TokenName:
		return pr.Name
	case ast.TokenKeyword:
		return pr.Keyword
	case ast.TokenNumber:
		return pr.Number
	case ast.TokenString:
		return pr.String
	case ast.TokenBool:
		return pr.Bool
	case ast.TokenNull:
		return pr.Null
	case ast.TokenPunc:
		return pr.Punc
	case ast.TokenIdentifier, ast.TokenUnknown:
		// Render in default color (no ANSI codes).
		return nil
	}
	return nil
}

// renderColorizedLine writes srcRunes to w with per-token coloring from
// pr's palette, overlaying pr.ErrorHilite on the [hiliteStart, hiliteStop)
// span. tokens are the result of ast.Tokenize on the FULL input; the
// caller must ensure positions in tokens index directly into srcRunes
// (i.e., the input is single-line, or the line being rendered starts at
// rune offset 0).
func renderColorizedLine(
	w io.Writer,
	pr *output.Printing,
	srcRunes []rune,
	tokens []ast.Token,
	hiliteStart, hiliteStop int,
) {
	// Build per-rune color map.
	colors := make([]*colorz.Style, len(srcRunes))
	for _, tok := range tokens {
		c := colorForKind(pr, tok.Kind)
		if c == nil {
			continue
		}
		// Token positions are rune offsets in the full input; for
		// single-line use they index directly into srcRunes.
		hi := tok.Stop
		if hi >= len(srcRunes) {
			hi = len(srcRunes) - 1
		}
		for i := tok.Start; i <= hi; i++ {
			if i >= 0 {
				colors[i] = c
			}
		}
		// For string tokens (e.g. the SLQ literal "bob", whose double
		// quotes are part of the token), style the surrounding quote
		// characters as quotes, so the content reads as the focus.
		if tok.Kind == ast.TokenString {
			styleStringQuotes(colors, pr.PuncQuote, tok.Start, hi)
		}
	}
	// Overlay ErrorHilite for the offending span.
	if hiliteStart >= 0 && hiliteStop > hiliteStart {
		end := min(hiliteStop, len(srcRunes))
		for i := hiliteStart; i < end; i++ {
			colors[i] = pr.ErrorHilite
		}
	}
	// Walk runs of same color.
	i := 0
	for i < len(srcRunes) {
		j := i + 1
		for j < len(srcRunes) && colors[j] == colors[i] {
			j++
		}
		segment := string(srcRunes[i:j])
		if colors[i] != nil {
			colors[i].Fprint(w, segment)
		} else {
			fmt.Fprint(w, segment)
		}
		i = j
	}
}

// styleStringQuotes re-paints the first and last positions of a string
// token in colors with quote, so the surrounding quote characters are styled
// as quotes (faint by default) while the inner content keeps the string
// style. The guard hi > start avoids restyling a single-rune token (which
// can't be a valid quoted string, but is cheap defensive coding).
func styleStringQuotes(colors []*colorz.Style, quote *colorz.Style, start, hi int) {
	if hi <= start {
		return
	}
	if start >= 0 && start < len(colors) {
		colors[start] = quote
	}
	if hi >= 0 && hi < len(colors) {
		colors[hi] = quote
	}
}

// markBase returns where a span that starts at runes[start] is drawn from.
// A combining mark, or several, is drawn on the character before it, so a
// span that starts with one is drawn from that character, if it has width,
// such as the symbol for a control character, which the lexer saw as a
// character no mark joins. Otherwise, as for a mark after a zero-width
// character, it's start.
func markBase(runes []rune, start int) int {
	b := start
	for b > 0 && b < len(runes) && unicode.In(runes[b], unicode.Mn, unicode.Me) {
		b--
	}
	if b != start && runewidth.RuneWidth(runes[b]) > 0 {
		return b
	}
	return start
}

// showControlChars replaces each control character in runes, other than a
// tab, which expandTabs expands, and a carriage return that ends runes, as in
// CRLF input, with its symbol: see controlSymbol. Written as is, a control
// character would move the terminal's cursor, as a carriage return or
// backspace does, or start a control sequence, as an escape or U+009B does,
// and the text after it wouldn't line up with the caret.
func showControlChars(runes []rune) {
	for i, r := range runes {
		if r == '\t' || r == '\r' && i == len(runes)-1 {
			continue
		}
		if sym, ok := controlSymbol(r); ok {
			runes[i] = sym
		}
	}
}

// ShowControlCharsInText returns s with each control character other than a
// tab replaced with a symbol, as an SLQ syntax error's echoed query shows it:
// a C0 control character or DEL as its symbol from the Unicode Control
// Pictures block, such as '␍' for a carriage return or '␊' for a line feed,
// and a C1 control character or a line or paragraph separator as '␦'. It's
// for a message on one line, such as the summary line, where a carriage
// return would send the cursor back, and a line feed would split it.
func ShowControlCharsInText(s string) string {
	return strings.Map(func(r rune) rune {
		if sym, ok := controlSymbol(r); ok && r != '\t' {
			return sym
		}
		return r
	}, s)
}

// controlSymbol returns the symbol, one column wide, that's shown in place
// of control character r, and whether r is one. A C0 control character or
// DEL is shown as its symbol from the Control Pictures block, such as '␍' for
// a carriage return. A C1 control character, or a line or paragraph
// separator, none of which has a symbol of its own, is shown as
// substituteGlyph.
func controlSymbol(r rune) (rune, bool) {
	switch {
	case r >= 0 && r < 0x20:
		return 0x2400 + r, true
	case r == 0x7f:
		return '\u2421', true // ␡
	case r >= 0x80 && r < 0xa0, r == '\u2028', r == '\u2029':
		return substituteGlyph, true
	}
	return r, false
}

// substituteGlyph is shown in place of a control character that has no
// symbol of its own. U+FFFD would be the usual choice, but it's of ambiguous
// width, two columns in an East Asian locale, where this is one column in any.
const substituteGlyph = '\u2426' // ␦

// tabWidth is the tab stop interval to which tabs in the input line are
// expanded. See expandTabs.
const tabWidth = 4

// expandTabs returns runes with each tab replaced by spaces, up to the next
// column that's a multiple of tabWidth, counting display columns from the
// start of runes. The text between tabs is measured as a whole, so that a
// character of several runes, such as a joined emoji, counts as the caret
// line counts it. It also returns, for each offset i in runes and for
// len(runes), the offset in the result at which runes[i] begins.
func expandTabs(runes []rune) (expanded []rune, pos []int) {
	pos = make([]int, len(runes)+1)
	expanded = make([]rune, 0, len(runes))
	col, segStart := 0, 0 // col is the column at runes[segStart]
	for i, r := range runes {
		pos[i] = len(expanded)
		if r != '\t' {
			expanded = append(expanded, r)
			continue
		}
		col += runewidth.StringWidth(string(runes[segStart:i]))
		n := tabWidth - col%tabWidth
		for range n {
			expanded = append(expanded, ' ')
		}
		col += n
		segStart = i + 1
	}
	pos[len(runes)] = len(expanded)
	return expanded, pos
}

// expandedOffset maps offset i in the runes that expandTabs expanded to the
// offset in its result, given pos as it returned. An offset past the end of
// the runes, as the end-of-input span's stop is, keeps its distance past the
// end.
func expandedOffset(pos []int, i int) int {
	if last := len(pos) - 1; i > last {
		return pos[last] + i - last
	}
	return pos[i]
}

// expandTokens returns tokens with their rune offsets mapped through pos,
// as returned by expandTabs. A token's Stop is inclusive, so it maps to the
// last rune of what its last rune expanded to.
func expandTokens(tokens []ast.Token, pos []int) []ast.Token {
	out := make([]ast.Token, 0, len(tokens))
	for _, tok := range tokens {
		if tok.Start < 0 || tok.Stop+1 >= len(pos) {
			continue
		}
		tok.Start, tok.Stop = pos[tok.Start], pos[tok.Stop+1]-1
		out = append(out, tok)
	}
	return out
}

// spanWithinLine returns the [start, stop) rune offsets within srcLine that
// the issue's offending span covers, or (-1, -1) when no span is available.
// lineStart is the global rune offset of srcLine's first rune within the
// full input; it maps the issue's absolute Span offsets (per ParseIssue's
// contract) onto offsets local to srcLine.
func spanWithinLine(srcLine string, lineStart int, iss ast.ParseIssue) (start, stop int) {
	srcRunes := []rune(srcLine)

	// Prefer the precise span when available, converted to line-local
	// offsets. Span.Stop is inclusive, so the exclusive stop is Stop+1.
	// Clamp to the line length: Span.Stop can sit at end-of-line for
	// EOF-synthesized tokens.
	if iss.Span != nil {
		ls := iss.Span.Start - lineStart
		if ls >= 0 && ls <= len(srcRunes) {
			end := min(iss.Span.Stop-lineStart+1, len(srcRunes))
			if end <= ls {
				// Zero-width span (e.g. the synthetic <EOF> token, whose Stop
				// is Start-1): emit a single-rune caret at the position so the
				// error still gets a visible marker.
				end = ls + 1
			}
			return ls, end
		}
	}

	// Fall back to the line-local Col (+ token rune width). Col is
	// line-relative, so it needs no lineStart adjustment.
	if iss.Col < 0 || iss.Col > len(srcRunes) {
		return -1, -1
	}
	end := iss.Col + len([]rune(iss.Token))
	if end == iss.Col {
		end = iss.Col + 1 // no token text: highlight a single rune
	}
	return iss.Col, min(end, len(srcRunes))
}
