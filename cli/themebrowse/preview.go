package themebrowse

import (
	"bytes"
	"context"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/sqlw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/record"
)

const (
	// sectionGap separates the parts of the preview: two blank lines.
	sectionGap = "\n\n"

	previewSQL = `SELECT "id", "name" FROM "actor" WHERE "active" = TRUE`

	previewHunk = `@@ -1,3 +1,3 @@
 id  name      notes
-2   NICK      Comedy
+2   NICK      Drama
`
)

// Preview renders example output styled by pr, using sq's own writers: a
// table, a record as JSON, a SQL statement, and a diff hunk. Each example is
// labeled with its format ("text", "json", "sql", "diff") in chrome's muted
// style: the labels belong to the browser, not the theme. No line is wider
// than 56 columns.
func Preview(pr, chrome *output.Printing) (string, error) {
	ctx := context.Background()
	meta, recs := tablew.SampleRecords()
	buf := &bytes.Buffer{}
	label := func(s string) {
		buf.WriteString(chrome.Muted.Sprint(s) + "\n")
	}

	pr = pr.Clone()
	pr.ShowHeader = true
	label("text")
	tw := tablew.NewRecordWriter(buf, pr)
	if err := writeRecords(ctx, tw, meta, recs); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
	label("json")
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
	label("sql")
	if err := sqlw.NewTextWriter(buf, pr).Render(output.SQLPayload{SQL: previewSQL}); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
	label("diff")
	if err := diffdoc.ColorizeHunks(ctx, buf, pr.Diff, previewHunk); err != nil {
		return "", err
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
