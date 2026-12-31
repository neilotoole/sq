package tablew

import (
	"bytes"
	"context"
	"slices"

	"github.com/neilotoole/sq/cli/diff"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
)

// NewDiffWriter returns a diff.RecordHunkWriter for format "text".
func NewDiffWriter(pr *output.Printing) diff.RecordHunkWriter {
	pr = pr.Scoped(theme.ScopeTable)

	// Get the sequences before color is disabled on the clone below. Style.Seqs
	// returns none if color is off, so monochrome output has no sequences for a
	// strip writer to remove. That writer handles each Write call on its own, so
	// a sequence split across writes would leak its tail as text (issue #1780).
	contextSeqs, insertSeqs, deleteSeqs := pr.Diff.Context.Seqs(), pr.Diff.Insertion.Seqs(), pr.Diff.Deletion.Seqs()
	sectionSeqs := pr.Diff.Section.Seqs()

	pr = pr.Clone()
	pr.EnableColor(false)
	pr.ShowHeader = false

	return &diffWriter{
		pr:            pr,
		sectionSeqs:   sectionSeqs,
		contextPrefix: slices.Clip(append(contextSeqs.Prefix, ' ')),
		contextSuffix: slices.Clip(append(contextSeqs.Suffix, '\n')),
		insertPrefix:  slices.Clip(append(insertSeqs.Prefix, '+')),
		insertSuffix:  slices.Clip(append(insertSeqs.Suffix, '\n')),
		deletePrefix:  slices.Clip(append(deleteSeqs.Prefix, '-')),
		deleteSuffix:  slices.Clip(append(deleteSeqs.Suffix, '\n')),
	}
}

// diffWriter is an implementation of diff.RecordHunkWriter for the "text"
// format. It still delegates its record generation to this package's
// [output.RecordWriter] implementation, resulting in way too many allocations.
// It's actually pretty egregious in terms of resource usage. The entire thing
// needs to be rewritten.
type diffWriter struct {
	pr            *output.Printing
	sectionSeqs   colorz.Seqs
	contextPrefix []byte
	contextSuffix []byte
	insertPrefix  []byte
	insertSuffix  []byte
	deletePrefix  []byte
	deleteSuffix  []byte
}

// WriteHunk implements diff.RecordHunkWriter.
func (dw *diffWriter) WriteHunk(ctx context.Context, dest *diffdoc.Hunk, rm1, rm2 record.Meta, pairs []record.Pair) {
	var err error
	var hunkHeader []byte

	defer func() {
		// We always seal the hunk. Note that hunkHeader is populated at the bottom
		// of the function. But if an error occurs and the function is returning
		// early, it's ok if hunkHeader is empty.
		dest.Seal(hunkHeader, err)
	}()

	if len(pairs) == 0 {
		return
	}

	if ctx.Err() != nil {
		err = context.Cause(ctx)
		return
	}

	recs1 := make([]record.Record, 0, len(pairs))
	recs2 := make([]record.Record, 0, len(pairs))
	for i := range pairs {
		if rec := pairs[i].Rec1(); rec != nil {
			recs1 = append(recs1, rec)
		}
		if rec := pairs[i].Rec2(); rec != nil {
			recs2 = append(recs2, rec)
		}
	}

	// rows1 and rows2 have the text of each record in recs1 and recs2.
	var rows1, rows2 [][]byte
	if rm1.Equalish(rm2) {
		// The metas are effectively the same for our purposes. Render all the
		// records as one table, so that both sides have the same column widths.
		var rows [][]byte
		if rows, err = dw.renderRows(ctx, rm1, slices.Concat(recs1, recs2)); err != nil {
			return
		}
		rows1, rows2 = rows[:len(recs1)], rows[len(recs1):]
	} else {
		if rows1, err = dw.renderRows(ctx, rm1, recs1); err != nil {
			return
		}
		if rows2, err = dw.renderRows(ctx, rm2, recs2); err != nil {
			return
		}
	}

	// i1 and i2 are the indexes in rows1 and rows2 of the next record to print.
	var i1, i2 int
	for i := 0; i < len(pairs); {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
			return
		}

		if pairs[i].Equal() {
			writeLines(dest, dw.contextPrefix, rows1[i1], dw.contextSuffix)
			i++
			i1++
			i2++
			continue
		}

		// We've found a difference: a contiguous run of differing pairs. We print
		// all the run's "deletion" lines first, then all its "insertion" lines. A
		// pair may be single-sided (added: Rec1()==nil; removed: Rec2()==nil) or
		// two-sided (changed). We make TWO FULL passes over the run, SKIPPING (not
		// breaking on) the nil side, so a changed pair adjacent to an added/removed
		// pair still gets both its lines rendered (issue #947).

		// Find the end of this contiguous run of differing pairs.
		end := i
		for end < len(pairs) && !pairs[end].Equal() {
			end++
		}

		// Deletion pass: every pair with a left side (removed + changed).
		for p := i; p < end; p++ {
			if pairs[p].Rec1() != nil {
				writeLines(dest, dw.deletePrefix, rows1[i1], dw.deleteSuffix)
				i1++
			}
		}

		// Insertion pass: every pair with a right side (added + changed).
		for p := i; p < end; p++ {
			if pairs[p].Rec2() != nil {
				writeLines(dest, dw.insertPrefix, rows2[i2], dw.insertSuffix)
				i2++
			}
		}

		// Skip over the differing records that we've just processed.
		i = end
	}

	offset := dest.Offset() + 1
	headerText := "@@ -" + diffdoc.HunkRange(offset, len(recs1)) + " +" + diffdoc.HunkRange(offset, len(recs2)) + " @@"

	hunkHeader = dw.sectionSeqs.Appendln(hunkHeader, []byte(headerText))
}

// renderRows renders recs as a table, and returns the text of each record,
// including its final newline. A record has more than one line if any of its
// values do.
func (dw *diffWriter) renderRows(ctx context.Context, recMeta record.Meta, recs []record.Record) ([][]byte, error) {
	buf := &bytes.Buffer{}
	tw := newRecordWriter(buf, dw.pr)
	if err := tw.Open(ctx, recMeta); err != nil {
		return nil, err
	}
	if err := tw.WriteRecords(ctx, recs); err != nil {
		return nil, err
	}
	if err := tw.Close(ctx); err != nil {
		return nil, err
	}

	rows := make([][]byte, len(recs))
	rest := buf.Bytes()
	for i := range rows {
		var size int
		for range tw.tbl.tblImpl.RowHeight(i) {
			n := bytes.IndexByte(rest[size:], '\n')
			if n < 0 {
				// Shouldn't happen.
				return nil, errz.Errorf("text diff: row %d of %d is missing from the rendered table", i+1, len(rows))
			}
			size += n + 1
		}
		rows[i], rest = rest[:size], rest[size:]
	}
	return rows, nil
}

// writeLines writes each line of row to dest, between prefix and suffix. Arg
// suffix contains the newline.
func writeLines(dest *diffdoc.Hunk, prefix, row, suffix []byte) {
	for line := range bytes.Lines(row) {
		_, _ = dest.Write(prefix)
		_, _ = dest.Write(bytes.TrimSuffix(line, []byte{'\n'}))
		_, _ = dest.Write(suffix)
	}
}
