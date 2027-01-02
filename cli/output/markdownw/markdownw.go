// Package markdownw implements writers for Markdown.
package markdownw

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// RecordWriter implements output.RecordWriter.
type RecordWriter struct {
	out io.Writer
	pr  *output.Printing
	buf *bytes.Buffer
	// nullText is the already-escaped text printed for a NULL cell.
	nullText string
	recMeta  record.Meta
	mu       sync.Mutex
}

var _ output.NewRecordWriterFunc = NewRecordWriter

// NewRecordWriter returns a writer instance that prints a NULL cell as
// an empty cell.
func NewRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	return &RecordWriter{out: out, pr: pr}
}

// NewRecordWriterFunc returns an output.NewRecordWriterFunc whose writers
// print nullText in a NULL cell. The text is escaped like any other cell text.
// If nullText is empty, the writers are equivalent to NewRecordWriter.
func NewRecordWriterFunc(nullText string) output.NewRecordWriterFunc {
	return func(out io.Writer, pr *output.Printing) output.RecordWriter {
		return &RecordWriter{out: out, pr: pr, nullText: escapeMarkdown(nullText)}
	}
}

// Open implements output.RecordWriter.
func (w *RecordWriter) Open(_ context.Context, recMeta record.Meta) error {
	w.recMeta = recMeta
	w.buf = &bytes.Buffer{}

	// Write the header
	for i, field := range recMeta {
		w.buf.WriteString("| ")
		w.buf.WriteString(escapeMarkdown(field.MungedName()) + " ")

		if i == len(recMeta)-1 {
			w.buf.WriteString("|\n")
		}
	}

	// Write the header separator row
	for i := range recMeta {
		w.buf.WriteString("| --- ")

		if i == len(recMeta)-1 {
			w.buf.WriteString("|\n")
		}
	}

	return nil
}

// Flush implements output.RecordWriter.
func (w *RecordWriter) Flush(context.Context) error {
	_, err := w.buf.WriteTo(w.out) // resets buf
	return err
}

// Close implements output.RecordWriter.
func (w *RecordWriter) Close(ctx context.Context) error {
	return w.Flush(ctx)
}

func (w *RecordWriter) writeRecord(rec record.Record) error {
	for i, field := range rec {
		w.buf.WriteString("| ")

		// Declared per field, so that a nil field renders as the configured
		// NULL text (empty by default), and not as the previous field's value.
		var s string

		switch val := w.pr.TimeValue(w.recMeta[i].Kind(), field).(type) {
		default:
			// should never happen
			s = escapeMarkdown(fmt.Sprintf("%v", val))

		case nil:
			s = w.nullText
		case int64:
			s = strconv.FormatInt(val, 10)
		case string:
			s = escapeMarkdown(val)
		case decimal.Decimal:
			s = stringz.FormatDecimal(val)
		case bool:
			s = strconv.FormatBool(val)
		case float64:
			s = stringz.FormatFloat(val)
		case []byte:
			s = base64.StdEncoding.EncodeToString(val)
		case time.Time:
			switch w.recMeta[i].Kind() { //nolint:exhaustive
			default:
				s = w.pr.FormatDatetime(val)
			case kind.Time:
				s = w.pr.FormatTime(val)
			case kind.Date:
				s = w.pr.FormatDate(val)
			}
			// A custom format can have any characters in it.
			s = escapeMarkdown(s)
		}

		w.buf.WriteString(s + " ")
	}

	w.buf.WriteString("|\n")
	return nil
}

// WriteRecords implements output.RecordWriter.
func (w *RecordWriter) WriteRecords(ctx context.Context, recs []record.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	var err error
	for _, rec := range recs {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		err = w.writeRecord(rec)
		if err != nil {
			return err
		}
	}

	return nil
}

// escapeMarkdown escapes text for Markdown output, such as a table cell, the
// table summary line, or the table comment. It HTML-escapes s, escapes the
// pipe character, and replaces each line ending, all of which CommonMark
// treats as ending a line, so the text can't split a table row or a
// paragraph: "\r\n" and "\n" become "<br/>", and a lone "\r" becomes the
// character reference "&#13;". A lone "\r" isn't written as "<br/>", so that
// a value with one differs from the same value with "\n" instead, as in a
// diff of the output. It also backslash-escapes the characters that start a
// link, an image, or a code span (see mdInlineEscaper).
func escapeMarkdown(s string) string {
	s = html.EscapeString(s)
	s = mdInlineEscaper.Replace(s)
	s = strings.ReplaceAll(s, "|", "&vert;")
	s = strings.ReplaceAll(s, "\r\n", "<br/>")
	s = strings.ReplaceAll(s, "\n", "<br/>")
	s = strings.ReplaceAll(s, "\r", "&#13;")
	return s
}

// mdInlineEscaper backslash-escapes "[" and "]", so text can't render as a
// link or an image, and the backtick, so text can't start a code span, which
// would show a <br/> or &vert; written by escapeMarkdown literally. It also
// escapes the backslash itself, so a backslash in the text can't cancel one of
// these escapes, or escape the "<" of a <br/>. Other Markdown punctuation,
// such as "*" and "_", is left alone so that values like snake_case names stay
// readable in the raw output.
var mdInlineEscaper = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "`", "\\`")

// writeTablesTOC writes a compact one-line table of contents: a middot-
// separated list of links to each table/view section (in the given order).
// anchors[i] is the anchor of tables[i]'s heading (see headingSlugger).
func writeTablesTOC(buf *bytes.Buffer, tables []*metadata.Table, anchors []string) {
	links := make([]string, len(tables))
	for i, tbl := range tables {
		link := fmt.Sprintf("[%s](#%s)", mdCode(tbl.Name), anchors[i])
		if commonw.IsView(tbl) {
			// Markdown can't tint the link like HTML; italicize views instead.
			link = "*" + link + "*"
		}
		links[i] = link
	}
	buf.WriteString(strings.Join(links, " · ") + "\n")
}

// mdAnchor returns the anchor GitHub generates for a heading, given the
// text the heading shows (for a table, see oneLine and codeSpanText), before
// GitHub numbers repeated anchors (see headingSlugger). It keeps alphabetic
// characters, marks, decimal digits, connector punctuation, join controls,
// and hyphens. It turns spaces into hyphens.
func mdAnchor(text string) string {
	// GitHub uses context-independent lowercase mappings. This preserves the
	// combining dot in lowercase İ and maps Σ to σ even at the end of a word.
	lower := cases.Lower(language.Und, cases.HandleFinalSigma(false))
	var b strings.Builder
	for _, r := range lower.String(text) {
		switch {
		case unicode.IsLetter(r), unicode.IsMark(r), unicode.IsDigit(r),
			unicode.In(r, unicode.Nl, unicode.Other_Alphabetic, unicode.Pc, unicode.Join_Control), r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// headingSlugger assigns anchors to a document's headings in document order,
// as GitHub does: the first heading with a given anchor keeps it, and later
// ones get "-1", "-2" and so on, skipping any anchor already taken. A link
// can only find its heading if every heading before it went through the
// same headingSlugger, including the ones sq writes itself.
type headingSlugger map[string]int

// slug returns the anchor of the next heading, which shows text.
func (s headingSlugger) slug(text string) string {
	base := mdAnchor(text)
	anchor := base
	for {
		if _, taken := s[anchor]; !taken {
			break
		}
		s[base]++
		anchor = base + "-" + strconv.Itoa(s[base])
	}
	s[anchor] = 0
	return anchor
}

// checkMark returns "✓" when b is true, else "". It's used for centered
// boolean table cells such as an index's Unique / Primary columns.
func checkMark(b bool) string {
	if b {
		return "✓"
	}
	return ""
}

// mdCode renders s as a Markdown inline-code span (backtick-quoted), used
// for identifiers such as table and column names so they read as code
// rather than prose. Line endings in s are replaced with spaces (see
// oneLine), so s can't end a heading early. An empty string yields an empty
// span (no backticks).
func mdCode(s string) string {
	if s == "" {
		return ""
	}
	return mdCodeSpan(oneLine(s))
}

// mdCodeCell renders s as a Markdown inline-code span for use inside a
// table cell. It replaces line endings with spaces (see oneLine) and escapes
// the pipe character, either of which would otherwise break the cell. An
// empty string yields an empty cell (no backticks).
func mdCodeCell(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(oneLine(s), "|", `\|`)
	return mdCodeSpan(s)
}

// codeSpanText returns the text a CommonMark renderer shows for the code
// span that mdCodeSpan writes for s. When s starts and ends with a space and
// isn't all spaces, the renderer strips one space from each end.
func codeSpanText(s string) string {
	if len(s) >= 2 && s[0] == ' ' && s[len(s)-1] == ' ' && strings.Trim(s, " ") != "" {
		return s[1 : len(s)-1]
	}
	return s
}

// oneLine replaces each line ending in s ("\r\n", "\n", or a lone "\r", all
// of which CommonMark treats as line endings) with a space.
func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\r", " ")
}

// mdCodeSpan wraps non-empty s in a backtick-delimited inline-code span. The
// fence is one backtick longer than the longest backtick run in s, so embedded
// backticks can't close the span early; and when s starts or ends with a
// backtick it's padded with a space, which CommonMark strips as a matching
// leading/trailing pair. Ordinary identifiers (no backticks) get a plain
// single-backtick span.
func mdCodeSpan(s string) string {
	fence := strings.Repeat("`", longestBacktickRun(s)+1)
	pad := ""
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		pad = " "
	}
	return fence + pad + s + pad + fence
}

// mdCodeFence returns the backtick fence for a fenced code block holding s:
// one backtick longer than the longest backtick run in s, minimum three. A
// closing fence must be at least as long as the opening one, so no line in s
// can close the block early.
func mdCodeFence(s string) string {
	return strings.Repeat("`", max(3, longestBacktickRun(s)+1))
}

// longestBacktickRun returns the length of the longest run of consecutive
// backticks in s.
func longestBacktickRun(s string) int {
	longest, cur := 0, 0
	for _, r := range s {
		if r == '`' {
			cur++
			longest = max(longest, cur)
		} else {
			cur = 0
		}
	}
	return longest
}
