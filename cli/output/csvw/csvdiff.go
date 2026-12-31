package csvw

import (
	"context"
	"errors"
	"io"
	"slices"

	"github.com/neilotoole/sq/cli/diff"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
)

// NewCommaDiffWriter returns a diff.RecordHunkWriter for CSV.
func NewCommaDiffWriter(pr *output.Printing) diff.RecordHunkWriter {
	pr = pr.Scoped(theme.ScopeCSV)
	return newDiffWriter(pr, NewCommaRecordWriter)
}

// NewTabDiffWriter returns a diff.RecordHunkWriter for TSV.
func NewTabDiffWriter(pr *output.Printing) diff.RecordHunkWriter {
	pr = pr.Scoped(theme.ScopeCSV)
	return newDiffWriter(pr, NewTabRecordWriter)
}

func newDiffWriter(pr *output.Printing, rw output.NewRecordWriterFunc) diff.RecordHunkWriter {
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
		newWriterFn:   rw,
		sectionSeqs:   sectionSeqs,
		contextPrefix: slices.Clip(append(contextSeqs.Prefix, ' ')),
		contextSuffix: slices.Clip(append(contextSeqs.Suffix, '\n')),
		insertPrefix:  slices.Clip(append(insertSeqs.Prefix, '+')),
		insertSuffix:  slices.Clip(append(insertSeqs.Suffix, '\n')),
		deletePrefix:  slices.Clip(append(deleteSeqs.Prefix, '-')),
		deleteSuffix:  slices.Clip(append(deleteSeqs.Suffix, '\n')),
	}
}

// diffWriter is an implementation of diff.RecordHunkWriter for CSV/TSV. It
// still delegates its CSV record generation to this package's RecordWriter
// implementation, which itself delegates to stdlib encoding/csv, resulting in
// way too many allocations. The entire thing needs to be reimplemented.
type diffWriter struct {
	pr            *output.Printing
	newWriterFn   output.NewRecordWriterFunc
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
	log := lg.FromContext(ctx)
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

	buf1 := dw.pr.NewBufferFn()
	defer lg.WarnIfCloseError(log, lgm.CloseBuffer, buf1)
	csv1 := dw.newWriterFn(buf1, dw.pr)
	if err = csv1.Open(ctx, rm1); err != nil {
		return
	}
	buf2 := dw.pr.NewBufferFn()
	defer lg.WarnIfCloseError(log, lgm.CloseBuffer, buf2)
	csv2 := dw.newWriterFn(buf2, dw.pr)
	if err = csv2.Open(ctx, rm2); err != nil {
		return
	}

	var i int
	for i = 0; i < len(pairs) && ctx.Err() == nil; i++ {
		if pairs[i].Equal() {
			// The record pair is equal, so we just need to print the record once.
			if err = writeRecord(ctx, dest, csv1, buf1, pairs[i].Rec1(), dw.contextPrefix, dw.contextSuffix); err != nil {
				return
			}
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
		//
		// -38,TOM,MCKELLEN,2006-02-15T04:34:33Z
		// -39,GOLDIE,BRODY,2006-02-15T04:34:33Z
		for p := i; ctx.Err() == nil && p < end; p++ {
			rec := pairs[p].Rec1()
			if rec == nil {
				continue
			}
			if err = writeRecord(ctx, dest, csv1, buf1, rec, dw.deletePrefix, dw.deleteSuffix); err != nil {
				return
			}
		}

		// Insertion pass: every pair with a right side (added + changed).
		//
		// +38,THOMAS,MCKELLEN,2006-02-15T04:34:33Z
		// +39,GOLDIE,LOCKS,2006-02-15T04:34:33Z
		for p := i; ctx.Err() == nil && p < end; p++ {
			rec := pairs[p].Rec2()
			if rec == nil {
				continue
			}
			if err = writeRecord(ctx, dest, csv2, buf2, rec, dw.insertPrefix, dw.insertSuffix); err != nil {
				return
			}
		}

		// Adjust the main loop index to skip over the differing
		// records that we've just processed.
		i = end - 1
	}

	if ctx.Err() != nil {
		err = context.Cause(ctx)
		return
	}

	leftCount, rightCount := 0, 0
	for i := range pairs {
		if pairs[i].Rec1() != nil {
			leftCount++
		}
		if pairs[i].Rec2() != nil {
			rightCount++
		}
	}
	offset := dest.Offset() + 1
	headerText := "@@ -" + diffdoc.HunkRange(offset, leftCount) + " +" + diffdoc.HunkRange(offset, rightCount) + " @@"

	hunkHeader = dw.sectionSeqs.Appendln(hunkHeader, []byte(headerText))
}

// writeRecord writes rec to dest, with prefix and suffix around each line. The
// record has more than one line if a value does. Arg w must write to buf, which
// is empty again when writeRecord returns without an error.
func writeRecord(ctx context.Context, dest io.Writer, w output.RecordWriter, buf ioz.Buffer,
	rec record.Record, prefix, suffix []byte,
) error {
	if err := w.WriteRecords(ctx, []record.Record{rec}); err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			// WriteRecords returns the plain context error.
			return context.Cause(ctx)
		}
		return err
	}
	if err := w.Flush(ctx); err != nil {
		return err
	}

	text, err := io.ReadAll(buf)
	if err != nil {
		return errz.Err(err)
	}
	buf.Reset()
	return diffdoc.WriteLines(dest, prefix, text, suffix)
}
