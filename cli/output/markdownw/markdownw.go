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

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// RecordWriter implements output.RecordWriter.
type RecordWriter struct {
	out     io.Writer
	pr      *output.Printing
	buf     *bytes.Buffer
	recMeta record.Meta
	mu      sync.Mutex
}

var _ output.NewRecordWriterFunc = NewRecordWriter

// NewRecordWriter returns a writer instance.
func NewRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	return &RecordWriter{out: out, pr: pr}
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
	var s string
	for i, field := range rec {
		w.buf.WriteString("| ")

		switch val := field.(type) {
		default:
			// should never happen
			s = escapeMarkdown(fmt.Sprintf("%v", val))

		case nil:
			// nil is rendered as empty string, which this cell already is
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
// pipe character, and replaces each line ending ("\r\n", "\n", or a lone
// "\r", all of which CommonMark treats as line endings) with "<br/>" so the
// text can't split a table row or a paragraph. It also backslash-escapes
// the characters that start a link, an image, or a code span (see
// mdInlineEscaper).
func escapeMarkdown(s string) string {
	s = html.EscapeString(s)
	s = mdInlineEscaper.Replace(s)
	s = strings.ReplaceAll(s, "|", "&vert;")
	s = strings.ReplaceAll(s, "\r\n", "<br/>")
	s = strings.ReplaceAll(s, "\n", "<br/>")
	s = strings.ReplaceAll(s, "\r", "<br/>")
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
// anchors[i] is the link target for tables[i], assigned by an
// anchorTracker that has seen every heading sq writes, in document order,
// so each target matches the ID a GitHub-style renderer generates for the
// corresponding per-table heading.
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

// githubSlug returns the heading anchor a GitHub-style Markdown renderer
// generates for a heading with the given text: lower-cased (Unicode case
// folding), with spaces turned into hyphens and every character that is
// not a Unicode letter, mark, number, connector punctuation (which
// includes "_"), hyphen, or space dropped. For ordinary snake_case
// identifiers this is just the lower-cased name.
func githubSlug(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range strings.ToLower(text) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.Pc):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// anchorTracker assigns unique heading anchors the way GitHub does: the
// first heading with a given slug keeps it, and each later heading with
// the same slug gets "-1", "-2", and so on appended. Headings must be
// registered with next in document order, including headings that have no
// TOC link (the document title, the Tables heading, and the repeated
// Entity Relationship Diagram headings), because they claim their slugs
// ahead of the per-table headings the TOC links to.
type anchorTracker struct {
	seen   map[string]bool
	counts map[string]int
}

func newAnchorTracker() *anchorTracker {
	return &anchorTracker{
		seen:   make(map[string]bool),
		counts: make(map[string]int),
	}
}

// next registers a heading with the given text and returns its unique
// anchor.
func (t *anchorTracker) next(heading string) string {
	base := githubSlug(heading)
	slug := base
	for t.seen[slug] {
		t.counts[base]++
		slug = base + "-" + strconv.Itoa(t.counts[base])
	}
	t.seen[slug] = true
	return slug
}

// clone returns a copy of t with independent seen and counts maps.
func (t *anchorTracker) clone() *anchorTracker {
	seen := make(map[string]bool, len(t.seen))
	for slug := range t.seen {
		seen[slug] = true
	}
	counts := make(map[string]int, len(t.counts))
	for base, n := range t.counts {
		counts[base] = n
	}
	return &anchorTracker{seen: seen, counts: counts}
}

// tableTOCAnchors returns the TOC link target for each table, in order.
// anchors already holds every heading written before the TOC (the title,
// the source ERD heading, and the Tables heading). hasERD reports whether
// a table's section contains an "Entity Relationship Diagram" heading.
// The TOC is written before the per-table headings, so this replays the
// per-table heading sequence (each table heading followed by its optional
// ERD heading) on a clone of anchors to learn which slug each heading
// claims, without consuming the real tracker.
func tableTOCAnchors(
	tables []*metadata.Table, anchors *anchorTracker,
	hasERD func(*metadata.Table) bool,
) []string {
	sim := anchors.clone()
	out := make([]string, len(tables))
	for i, tbl := range tables {
		out[i] = sim.next(codeSpanText(oneLine(tbl.Name)))
		if hasERD(tbl) {
			sim.next("Entity Relationship Diagram")
		}
	}
	return out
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
