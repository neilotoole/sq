package themebrowse

import (
	"bytes"
	"context"
	"io"
	"strings"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/sqlw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
)

const (
	// sectionGap separates the parts of the preview: two blank lines.
	sectionGap = "\n\n"

	// The examples are what these commands print for the Sakila sample
	// database in Postgres, so that they can be tried out (the diff: with a
	// copy whose actor table has only these two rows, and where NICK's last
	// name was changed). The rows of the first are tablew.SampleRecords.
	cmdText = `$ sq '.payment | join(.staff, .staff_id) | .[0:2] |
  .amount, .username, .active, .picture, .payment_date'`
	cmdJSON = `$ sq '.staff | .staff_id, .username, .picture' --jsonl`
	cmdSQL  = `$ sq '.film | where(.length > 90) | .title' --render-sql`
	cmdDiff = `$ sq diff @prod.actor @dev.actor --data`

	previewSQL = `SELECT "title" FROM "film" WHERE "length" > 90`

	previewDiff = `--- @prod.actor
+++ @dev.actor
@@ -1,2 +1,2 @@
 1  PENELOPE  GUINESS   2006-02-15T04:34:33Z
-2  NICK      WAHLBERG  2006-02-15T04:34:33Z
+2  NICK      BERGMAN   2026-12-19T16:20:05Z
`
)

// Preview renders example output styled by pr, using sq's own writers: a
// table, records as JSON, a SQL statement, and a diff. Each example is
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
	jmeta, jrecs := staffRecords()
	jw := jsonw.NewObjectRecordWriter(buf, pr)
	if err := writeRecords(ctx, jw, jmeta, jrecs); err != nil {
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

// staffRecords returns the records that cmdJSON prints, and their metadata:
// a number, a string and a null.
func staffRecords() (record.Meta, []record.Record) {
	field := func(name string, k kind.Kind) *record.FieldMeta {
		return record.NewFieldMeta(&record.ColumnTypeData{Name: name, Kind: k, Nullable: true}, "")
	}
	meta := record.Meta{
		field("staff_id", kind.Int),
		field("username", kind.Text),
		field("picture", kind.Bytes),
	}
	return meta, []record.Record{
		{int64(1), "Mike", nil},
		{int64(2), "Jon", nil},
	}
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
// color, all quieted (see Quiet), and everything else muted. Each line of a
// query that spans lines is styled separately, since the browser lays out
// the preview line by line.
func commandLine(pr *output.Printing, cmd string) string {
	prompt := browse.Quiet(pr, pr.Tag)
	str := browse.Quiet(pr, pr.String)
	handle := browse.Quiet(pr, pr.Handle)

	var sb strings.Builder
	for i, word := range splitCommand(cmd) {
		if i > 0 {
			sb.WriteByte(' ')
		}
		switch {
		case word == "$":
			sb.WriteString(prompt(word))
		case strings.HasPrefix(word, "'"):
			for j, line := range strings.Split(word, "\n") {
				if j > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(str(line))
			}
		case strings.HasPrefix(word, "@"):
			sb.WriteString(handle(word))
		default:
			sb.WriteString(pr.Muted.Sprint(word))
		}
	}
	return sb.String()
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
