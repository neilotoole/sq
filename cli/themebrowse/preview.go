package themebrowse

import (
	"bytes"
	"context"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/sqlw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
)

const (
	// sectionGap separates the parts of the preview: two blank lines.
	sectionGap = "\n\n"

	// The examples are what these commands print, for a table "actor" with
	// the rows of tablew.SampleRecords (the diff: in a copy where NICK's
	// notes are Drama).
	cmdText = `$ sq '.actor | .[0:2]'`
	cmdJSON = `$ sq '.actor | .[0:1] | .id, .name, .notes' --jsonl`
	cmdSQL  = `$ sq '.actor | where(.rating > 3) | .name' --render-sql`
	cmdDiff = `$ sq diff @prod.actor @dev.actor --data`

	previewSQL = `SELECT "name" FROM "actor" WHERE "rating" > 3`

	previewDiff = `--- @prod.actor
+++ @dev.actor
@@ -1,2 +1,2 @@
 1  PENELOPE  4.99  true   2026-12-19  NULL
-2  NICK      2.99  false  2026-12-19  Comedy
+2  NICK      2.99  false  2026-12-19  Drama
`
)

// Preview renders example output styled by pr, using sq's own writers: a
// table, a record as JSON, a SQL statement, and a diff. Each example is
// labeled with the command that prints it (see commandLine). No line is
// wider than 56 columns.
func Preview(pr *output.Printing) (string, error) {
	ctx := context.Background()
	meta, recs := tablew.SampleRecords()
	buf := &bytes.Buffer{}
	label := func(cmd string) {
		buf.WriteString(commandLine(pr, cmd) + "\n")
	}

	pr = pr.Clone()
	pr.ShowHeader = true
	label(cmdText)
	tw := tablew.NewRecordWriter(buf, pr)
	if err := writeRecords(ctx, tw, meta, recs); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
	label(cmdJSON)
	// The JSON line shows three of the fields, to keep it short: a number, a
	// string and a null.
	fields := []int{0, 1, 5}
	jmeta := make(record.Meta, len(fields))
	jrec := make(record.Record, len(fields))
	for i, f := range fields {
		jmeta[i], jrec[i] = meta[f], recs[0][f]
	}
	jw := jsonw.NewObjectRecordWriter(buf, pr)
	if err := writeRecords(ctx, jw, jmeta, []record.Record{jrec}); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
	label(cmdSQL)
	if err := sqlw.NewTextWriter(buf, pr).Render(output.SQLPayload{SQL: previewSQL}); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
	label(cmdDiff)
	// NewColorizer colors a whole diff, including the --- and +++ lines, as
	// sq diff does.
	if _, err := io.Copy(buf, diffdoc.NewColorizer(ctx, pr.Diff, strings.NewReader(previewDiff))); err != nil {
		return "", errz.Err(err)
	}
	return buf.String(), nil
}

func writeRecords(ctx context.Context, w output.RecordWriter, meta record.Meta, recs []record.Record) error {
	if err := w.Open(ctx, meta); err != nil {
		return err
	}
	if err := w.WriteRecords(ctx, recs); err != nil {
		return err
	}
	return w.Close(ctx)
}

// commandLine styles cmd, a shell command such as "$ sq diff @a.t @b.t
// --data", using pr, the previewed theme, so that it recedes behind the
// example it labels: the "$" prompt in the tag color (orange in most palette
// themes), a quoted query in the string color and handles in the handle
// color, all quieted (see Quiet), and everything else muted.
func commandLine(pr *output.Printing, cmd string) string {
	prompt := Quiet(pr, pr.Tag)
	str := Quiet(pr, pr.String)
	handle := Quiet(pr, pr.Handle)

	var sb strings.Builder
	for i, word := range splitCommand(cmd) {
		if i > 0 {
			sb.WriteByte(' ')
		}
		switch {
		case word == "$":
			sb.WriteString(prompt(word))
		case strings.HasPrefix(word, "'"):
			sb.WriteString(str(word))
		case strings.HasPrefix(word, "@"):
			sb.WriteString(handle(word))
		default:
			sb.WriteString(pr.Muted.Sprint(word))
		}
	}
	return sb.String()
}

// Subheading styles s as a subheading in the preview pane, well below the
// pane headers: chrome's header style, quieted (see Quiet).
func Subheading(chrome *output.Printing, s string) string {
	return Quiet(chrome, chrome.Header)(s)
}

// Quiet returns a function that prints with style's spec, without bold and
// de-emphasized the way pr's theme does it (see Deemphasis).
func Quiet(pr *output.Printing, style *colorz.Style) func(string) string {
	return Restyle(pr, style, Deemphasis(pr), colorz.AttrBold)
}

// Deemphasis returns the attribute that de-emphasizes text in pr's theme:
// faint, unless the theme avoids faint text, which it shows by giving its
// muted style an attribute and no color, as the contrast theme does with
// italic. Then it's that attribute.
func Deemphasis(pr *output.Printing) colorz.Attr {
	muted := pr.Muted.Spec()
	if muted.Attrs != 0 && muted.Attrs&colorz.AttrFaint == 0 && muted.Fg.IsZero() {
		return muted.Attrs &^ colorz.AttrBold
	}
	return colorz.AttrFaint
}

// Restyle returns a function that prints with style's spec, with the add
// attributes added and the remove attributes removed. If pr is monochrome,
// it prints plain text.
func Restyle(pr *output.Printing, style *colorz.Style, add, remove colorz.Attr) func(string) string {
	if pr.IsMonochrome() {
		return func(s string) string { return s }
	}
	spec := style.Spec()
	spec.Attrs = (spec.Attrs | add) &^ remove
	st := colorz.NewStyle(spec)
	return func(s string) string { return st.Sprint(s) }
}

// splitCommand splits cmd on spaces, keeping a single-quoted argument, with
// its quotes, as one word.
func splitCommand(cmd string) []string {
	var (
		words  []string
		cur    strings.Builder
		quoted bool
	)
	for _, r := range cmd {
		switch {
		case r == '\'':
			quoted = !quoted
			cur.WriteRune(r)
		case r == ' ' && !quoted:
			if cur.Len() > 0 {
				words = append(words, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	return words
}

// WrapPath splits path into lines at most width columns wide, breaking
// after a path separator where it can, so that a long path can be shown in
// full rather than cut. A segment wider than width is broken within it.
func WrapPath(path string, width int) []string {
	if width < 1 || ansi.StringWidth(path) <= width {
		return []string{path}
	}
	var lines []string
	var line string
	for _, seg := range splitAfterSeparators(path) {
		for ansi.StringWidth(seg) > width {
			if line != "" {
				lines, line = append(lines, line), ""
			}
			head := ansi.Truncate(seg, width, "")
			if head == "" {
				// A character wider than width: take it anyway, so the
				// loop always makes progress.
				_, size := utf8.DecodeRuneInString(seg)
				head = seg[:size]
			}
			lines, seg = append(lines, head), seg[len(head):]
		}
		if ansi.StringWidth(line+seg) > width {
			lines, line = append(lines, line), ""
		}
		line += seg
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// splitAfterSeparators splits path after each slash or backslash, keeping them.
func splitAfterSeparators(path string) []string {
	var segs []string
	start := 0
	for i, r := range path {
		if r == '/' || r == '\\' {
			segs, start = append(segs, path[start:i+1]), i+1
		}
	}
	if start < len(path) {
		segs = append(segs, path[start:])
	}
	return segs
}

// Printable returns s with characters that would change the terminal rather
// than print shown as visible ones: a tab as "→", and other control
// characters and invalid UTF-8 as "·". Text from a theme file, such as its
// description or the lines around an error, goes through it, so that a file
// can't move the cursor or change colors.
func Printable(s string) string {
	ok := true
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) {
			ok = false
			break
		}
	}
	if ok {
		return s
	}
	var sb strings.Builder
	for i, r := range s {
		_, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '\t':
			sb.WriteString("→")
		case r == utf8.RuneError && size == 1, unicode.IsControl(r):
			sb.WriteString("·")
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
