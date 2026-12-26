package diff

import (
	"bytes"
	"context"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// RecordHunkWriter generates a diff hunk for pairs of records in a particular
// diff output format.
type RecordHunkWriter interface {
	// WriteHunk writes a diff hunk to dest for the given record pairs.
	WriteHunk(ctx context.Context, dest *diffdoc.Hunk, rm1, rm2 record.Meta, pairs []record.Pair)
}

// NewRecordHunkWriterAdapter bridges [RecordHunkWriter] and
// [output.RecordWriter] for diff output formats that don't implement a native
// [RecordHunkWriter].
func NewRecordHunkWriterAdapter(pr *output.Printing, rw output.NewRecordWriterFunc, lines int) RecordHunkWriter {
	return &recordHunkWriterAdapter{pr: pr, recWriterFn: rw, lines: lines}
}

type recordHunkWriterAdapter struct {
	pr          *output.Printing
	recWriterFn output.NewRecordWriterFunc
	// lines specifies the number of lines of context surrounding a diff.
	lines int
}

// WriteHunk implements RecordHunkWriter.
func (wa *recordHunkWriterAdapter) WriteHunk(ctx context.Context, hunk *diffdoc.Hunk,
	rm1, rm2 record.Meta, pairs []record.Pair,
) {
	var (
		hunkHeader string
		err        error
	)

	defer func() {
		// We always seal the hunk. Note that hunkHeader is populated at the bottom
		// of the function. But if an error occurs and the function is returning
		// early, it's ok if hunkHeader is empty.
		hunk.Seal([]byte(hunkHeader), err)
	}()

	// A changed record that renders the same as its counterpart in this
	// format, for example a time that changed by less than format.datetime
	// shows, doesn't show in a diff of the rendered text. The native diff
	// writers for text, CSV and TSV print every changed record, so that the
	// diff reports a change whatever the format. If the hunk has such a
	// record, do the same here: print each run of changed records as
	// removed, and then as added, without the unchanged records.
	var hidden bool
	if hidden, err = wa.hasHiddenChange(ctx, rm1, rm2, pairs); err != nil {
		return
	}

	if !hidden {
		if hunkHeader, err = wa.writeTextDiffHunk(ctx, hunk, rm1, rm2, pairs); err != nil {
			return
		}

		// If the text diff is empty but a record changed, the hunk's
		// changes render the same, such as a removed record and an added
		// record that render alike.
		hidden = hunkHeader == "" && anyChanged(pairs)
	}

	if hidden {
		var hunkBody string
		if hunkHeader, hunkBody, err = wa.changedRunsHunk(ctx, rm1, rm2, pairs, hunk.Offset()); err != nil {
			return
		}
		if err = diffdoc.ColorizeHunks(ctx, hunk, wa.pr.Diff, hunkBody); err != nil {
			return
		}
	}

	if hunkHeader != "" {
		hunkHeader = wa.pr.Diff.Section.Sprintln(hunkHeader)
	}
}

// writeTextDiffHunk writes the diff of the rendered text and returns its
// row-based header. The header is empty if the text is the same.
func (wa *recordHunkWriterAdapter) writeTextDiffHunk(ctx context.Context, hunk *diffdoc.Hunk,
	rm1, rm2 record.Meta, pairs []record.Pair,
) (string, error) {
	recs1 := make([]record.Record, 0)
	recs2 := make([]record.Record, 0)
	for i := range pairs {
		if rec := pairs[i].Rec1(); rec != nil {
			recs1 = append(recs1, rec)
		}
		if rec := pairs[i].Rec2(); rec != nil {
			recs2 = append(recs2, rec)
		}
	}

	var body1, body2 []byte
	g, gCtx := errgroup.WithContext(ctx)
	if len(recs1) > 0 {
		g.Go(func() error {
			var bodyErr error
			body1, bodyErr = wa.renderRecords(gCtx, rm1, recs1)
			return bodyErr
		})
	}

	if len(recs2) > 0 {
		g.Go(func() error {
			var bodyErr error
			body2, bodyErr = wa.renderRecords(gCtx, rm2, recs2)
			return bodyErr
		})
	}

	if err := g.Wait(); err != nil {
		return "", err
	}

	unified, err := diffdoc.ComputeUnified(
		ctx,
		"recs1", // not actually used
		"recs2", // not actually used
		wa.lines,
		stringz.UnsafeString(body1),
		stringz.UnsafeString(body2),
	)
	if err != nil {
		return "", err
	}

	if unified == "" {
		return "", nil
	}

	// Skip the two file headers without reading the body line by line.
	var ok bool
	for range 2 {
		if _, unified, ok = strings.Cut(unified, "\n"); !ok {
			return "", errz.New("file header not found")
		}
	}

	// One row hunk can span several text hunks, even for adjacent rows
	// in pretty-printed JSON. Keep each body, but discard all the text
	// headers. Data lines always start with a space, "-" or "+".
	for unified != "" {
		if _, unified, ok = strings.Cut(unified, "\n"); !ok {
			return "", errz.New("hunk header not found")
		}
		end := len(unified)
		if i := strings.Index(unified, "\n@@ "); i >= 0 {
			end = i + 1
		}
		if err = diffdoc.ColorizeHunks(ctx, hunk, wa.pr.Diff, unified[:end]); err != nil {
			return "", err
		}
		unified = unified[end:]
	}

	return recordHunkHeader(hunk.Offset()+1, len(recs1), len(recs2)), nil
}

// changedRunsHunk returns the header and body of a hunk that prints each run
// of consecutive changed pairs as a section of its own: the run's records in
// rm1, each line prefixed with "-", then its records in rm2, prefixed with
// "+". The unchanged pairs are left out. Each section has a header giving
// the run's first row and row counts. The first section's header is
// returned as header; the others are in body.
func (wa *recordHunkWriterAdapter) changedRunsHunk(ctx context.Context,
	rm1, rm2 record.Meta, pairs []record.Pair, offset int,
) (header, body string, err error) {
	sb := &strings.Builder{}
	for i := 0; i < len(pairs); {
		if ctx.Err() != nil {
			return "", "", errz.Err(context.Cause(ctx))
		}
		if pairs[i].Equal() {
			i++
			continue
		}

		start := i
		var recs1, recs2 []record.Record
		for ; i < len(pairs) && !pairs[i].Equal(); i++ {
			if rec := pairs[i].Rec1(); rec != nil {
				recs1 = append(recs1, rec)
			}
			if rec := pairs[i].Rec2(); rec != nil {
				recs2 = append(recs2, rec)
			}
		}

		var body1, body2 []byte
		if body1, err = wa.renderRecords(ctx, rm1, recs1); err != nil {
			return "", "", err
		}
		if body2, err = wa.renderRecords(ctx, rm2, recs2); err != nil {
			return "", "", err
		}
		if ctx.Err() != nil {
			return "", "", errz.Err(context.Cause(ctx))
		}

		sectionHeader := recordHunkHeader(offset+start+1, len(recs1), len(recs2))
		if header == "" {
			header = sectionHeader
		} else {
			sb.WriteString(sectionHeader)
			sb.WriteString("\n")
		}

		for _, line := range splitLines(body1) {
			sb.WriteString("-")
			sb.WriteString(line)
			sb.WriteString("\n")
		}
		for _, line := range splitLines(body2) {
			sb.WriteString("+")
			sb.WriteString(line)
			sb.WriteString("\n")
		}
	}

	return header, sb.String(), nil
}

// anyChanged returns true if any of pairs is not equal.
func anyChanged(pairs []record.Pair) bool {
	for i := range pairs {
		if !pairs[i].Equal() {
			return true
		}
	}
	return false
}

// hasHiddenChange returns true if any of pairs has two records that are not
// equal, but that render the same, each with its own record meta. It renders
// each such pair on its own, so the comparison includes anything in the
// rendered document that comes from the meta, such as a column name in a
// markdown header: if the tables' columns differ in that way, a pair can
// render the same in the hunk without hasHiddenChange detecting it.
func (wa *recordHunkWriterAdapter) hasHiddenChange(ctx context.Context,
	rm1, rm2 record.Meta, pairs []record.Pair,
) (bool, error) {
	for i := range pairs {
		if ctx.Err() != nil {
			return false, errz.Err(context.Cause(ctx))
		}

		rec1, rec2 := pairs[i].Rec1(), pairs[i].Rec2()
		if pairs[i].Equal() || rec1 == nil || rec2 == nil {
			continue
		}

		b1, err := wa.renderRecords(ctx, rm1, []record.Record{rec1})
		if err != nil {
			return false, err
		}
		b2, err := wa.renderRecords(ctx, rm2, []record.Record{rec2})
		if err != nil {
			return false, err
		}
		if bytes.Equal(b1, b2) {
			return true, nil
		}
	}
	return false, nil
}

// splitLines splits b into lines, without the trailing newline.
func splitLines(b []byte) []string {
	s := strings.TrimSuffix(stringz.UnsafeString(b), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func (wa *recordHunkWriterAdapter) renderRecords(ctx context.Context,
	recMeta record.Meta, recs []record.Record,
) ([]byte, error) {
	if len(recs) == 0 {
		return nil, nil
	}

	pr := wa.pr.Clone()
	pr.EnableColor(false)
	pr.ShowHeader = false
	buf := &bytes.Buffer{}
	recw := wa.recWriterFn(buf, pr)

	var err error
	if err = recw.Open(ctx, recMeta); err != nil {
		return nil, err
	}
	if err = recw.WriteRecords(ctx, recs); err != nil {
		return nil, err
	}
	if err = recw.Flush(ctx); err != nil {
		return nil, err
	}
	if err = recw.Close(ctx); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func recordHunkHeader(row, leftCount, rightCount int) string {
	return "@@ -" + diffdoc.HunkRange(row, leftCount) + " +" + diffdoc.HunkRange(row, rightCount) + " @@"
}
