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

	previewSQL = `SELECT "actor_id", "first_name", "rating" FROM "actor" WHERE "active" = TRUE LIMIT 2`

	previewHunk = `@@ -1,3 +1,3 @@
 actor_id  first_name  last_name
-2         NICK        WAHLBERG
+2         NICK        BERGER
`
)

// Preview renders sample output styled by pr, using sq's own writers: a
// table, a record as JSON, a SQL statement, and a diff hunk.
func Preview(pr *output.Printing) (string, error) {
	ctx := context.Background()
	meta, recs := tablew.SampleRecords()
	buf := &bytes.Buffer{}

	pr = pr.Clone()
	pr.ShowHeader = true
	tw := tablew.NewRecordWriter(buf, pr)
	if err := writeRecords(ctx, tw, meta, recs); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
	jw := jsonw.NewObjectRecordWriter(buf, pr)
	if err := writeRecords(ctx, jw, meta, recs[:1]); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
	if err := sqlw.NewTextWriter(buf, pr).Render(output.SQLPayload{SQL: previewSQL}); err != nil {
		return "", err
	}

	buf.WriteString(sectionGap)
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
