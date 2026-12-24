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
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
)

// NewDiffWriter returns a diff.RecordHunkWriter for format "text".
func NewDiffWriter(pr *output.Printing) diff.RecordHunkWriter {
	pr = pr.Scoped(theme.ScopeTable)

	// Whether color is enabled must be decided from the printing config as
	// given, before the clone below disables it: ExtractSeqs returns a
	// color's sequences even when the color is disabled, so extracting from
	// the disabled clone would emit sequences into monochrome output. A
	// strip writer downstream removes them per Write call, and a sequence
	// split across writes leaks its tail as text (issue #1780).
	colorEnabled := !pr.IsMonochrome()

	pr = pr.Clone()
	pr.EnableColor(false)
	pr.ShowHeader = false

	dw := &diffWriter{
		pr: pr,
	}

	if colorEnabled {
		seq := colorz.ExtractSeqs(pr.Diff.Context)
		dw.contextPrefix = slices.Clip(append(seq.Prefix, ' '))
		dw.contextSuffix = slices.Clip(append(seq.Suffix, '\n'))
		seq = colorz.ExtractSeqs(pr.Diff.Insertion)
		dw.insertPrefix = slices.Clip(append(seq.Prefix, '+'))
		dw.insertSuffix = slices.Clip(append(seq.Suffix, '\n'))
		seq = colorz.ExtractSeqs(pr.Diff.Deletion)
		dw.deletePrefix = slices.Clip(append(seq.Prefix, '-'))
		dw.deleteSuffix = slices.Clip(append(seq.Suffix, '\n'))
		dw.sectionSeqs = colorz.ExtractSeqs(pr.Diff.Section)
	} else {
		dw.contextPrefix = []byte{' '}
		dw.contextSuffix = []byte{'\n'}
		dw.insertPrefix = []byte{'+'}
		dw.insertSuffix = []byte{'\n'}
		dw.deletePrefix = []byte{'-'}
		dw.deleteSuffix = []byte{'\n'}
	}

	return dw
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
	if rm1.Equalish(rm2) {
		dw.writeEqualish(ctx, dest, rm1, rm2, pairs)
		return
	}

	dw.writeDifferent(ctx, dest, rm1, rm2, pairs)
}

//nolint:dupl
func (dw *diffWriter) writeDifferent(ctx context.Context, dest *diffdoc.Hunk,
	rm1, rm2 record.Meta, pairs []record.Pair,
) {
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

	if ctx.Err() != nil {
		err = context.Cause(ctx)
		return
	}

	recs1 := make([]record.Record, 0)
	recs2 := make([]record.Record, 0)

	for i := 0; i < len(pairs) && ctx.Err() == nil; i++ {
		if rec := pairs[i].Rec1(); rec != nil {
			recs1 = append(recs1, rec)
		}
		if rec := pairs[i].Rec2(); rec != nil {
			recs2 = append(recs2, rec)
		}
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
		return
	}

	buf1 := dw.pr.NewBufferFn()
	defer lg.WarnIfCloseError(log, lgm.CloseBuffer, buf1)

	tw := NewRecordWriter(buf1, dw.pr)
	if err = tw.Open(ctx, rm1); err != nil {
		return
	}
	if err = tw.WriteRecords(ctx, recs1); err != nil {
		return
	}
	if err = tw.Flush(ctx); err != nil {
		return
	}
	if err = tw.Close(ctx); err != nil {
		return
	}
	buf2 := dw.pr.NewBufferFn()
	defer lg.WarnIfCloseError(log, lgm.CloseBuffer, buf2)
	tw = NewRecordWriter(buf2, dw.pr)
	if err = tw.Open(ctx, rm2); err != nil {
		return
	}
	if err = tw.WriteRecords(ctx, recs2); err != nil {
		return
	}
	if err = tw.Flush(ctx); err != nil {
		return
	}
	if err = tw.Close(ctx); err != nil {
		return
	}

	sc1 := scannerz.NewScanner(ctx, buf1)
	sc2 := scannerz.NewScanner(ctx, buf2)
	var line []byte
	var i int
	for i = 0; i < len(pairs) && ctx.Err() == nil; i++ {
		if pairs[i].Equal() {
			_ = sc1.Scan()
			line = sc1.Bytes()
			_ = sc2.Scan()

			_, _ = dest.Write(dw.contextPrefix)
			_, _ = dest.Write(line)
			_, _ = dest.Write(dw.contextSuffix) // contains newline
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

		// Deletion pass: every pair with a left side (removed + changed). When
		// Rec1()==nil the pair contributed no line to sc1, so the short-circuit
		// skips it WITHOUT consuming a scan, keeping sc1 aligned to recs1.
		for p := i; ctx.Err() == nil && p < end; p++ {
			if pairs[p].Rec1() == nil || !sc1.Scan() {
				continue
			}
			line = sc1.Bytes()
			_, _ = dest.Write(dw.deletePrefix)
			_, _ = dest.Write(line)
			_, _ = dest.Write(dw.deleteSuffix)
		}
		if ctx.Err() != nil {
			err = context.Cause(ctx)
			return
		}

		// Insertion pass: every pair with a right side (added + changed).
		for p := i; ctx.Err() == nil && p < end; p++ {
			if pairs[p].Rec2() == nil || !sc2.Scan() {
				continue
			}
			line = sc2.Bytes()
			_, _ = dest.Write(dw.insertPrefix)
			_, _ = dest.Write(line)
			_, _ = dest.Write(dw.insertSuffix)
		}
		if ctx.Err() != nil {
			err = context.Cause(ctx)
			return
		}

		// Adjust the main loop index to skip over the differing
		// records that we've just processed.
		i = end - 1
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

// writeEqualish writes a hunk for records that are equal(ish). That is to say,
// the supplied record.Meta instances are effectively the same for our purposes.
//
//nolint:dupl
func (dw *diffWriter) writeEqualish(ctx context.Context, dest *diffdoc.Hunk,
	rm1, _ record.Meta, pairs []record.Pair,
) {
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

	recs1 := make([]record.Record, 0)
	recs2 := make([]record.Record, 0)

	for i := 0; i < len(pairs) && ctx.Err() == nil; i++ {
		if rec := pairs[i].Rec1(); rec != nil {
			recs1 = append(recs1, rec)
		}
		if rec := pairs[i].Rec2(); rec != nil {
			recs2 = append(recs2, rec)
		}
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
		return
	}

	count1 := len(recs1)
	count2 := len(recs2)
	allRecs := make([]record.Record, count1+count2)
	copy(allRecs, recs1)
	copy(allRecs[count1:], recs2)

	bufAllRecs := &bytes.Buffer{}
	tw := NewRecordWriter(bufAllRecs, dw.pr)
	if err = tw.Open(ctx, rm1); err != nil {
		return
	}
	if err = tw.WriteRecords(ctx, allRecs); err != nil {
		return
	}
	if err = tw.Flush(ctx); err != nil {
		return
	}
	if err = tw.Close(ctx); err != nil {
		return
	}

	buf1 := &bytes.Buffer{}
	buf2 := &bytes.Buffer{}

	sc := scannerz.NewScanner(ctx, bufAllRecs)
	var i int
	for i = 0; ctx.Err() == nil && i < len(recs1) && sc.Scan(); i++ {
		_, _ = buf1.Write(sc.Bytes())
		buf1.WriteByte('\n')
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
		return
	}

	for ; ctx.Err() == nil && i < len(allRecs) && sc.Scan(); i++ {
		_, _ = buf2.Write(sc.Bytes())
		buf2.WriteByte('\n')
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
		return
	}

	sc1 := scannerz.NewScanner(ctx, buf1)
	sc2 := scannerz.NewScanner(ctx, buf2)
	var line []byte

	for i = 0; i < len(pairs) && ctx.Err() == nil; i++ {
		if pairs[i].Equal() {
			_ = sc1.Scan()
			line = sc1.Bytes()
			_ = sc2.Scan()

			_, _ = dest.Write(dw.contextPrefix)
			_, _ = dest.Write(line)             // trim trailing newline
			_, _ = dest.Write(dw.contextSuffix) // contains newline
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

		// Deletion pass: every pair with a left side (removed + changed). When
		// Rec1()==nil the pair contributed no line to sc1, so the short-circuit
		// skips it WITHOUT consuming a scan, keeping sc1 aligned to recs1.
		for p := i; ctx.Err() == nil && p < end; p++ {
			if pairs[p].Rec1() == nil || !sc1.Scan() {
				continue
			}
			line = sc1.Bytes()
			_, _ = dest.Write(dw.deletePrefix)
			_, _ = dest.Write(line)
			_, _ = dest.Write(dw.deleteSuffix)
		}
		if ctx.Err() != nil {
			err = context.Cause(ctx)
			return
		}

		// Insertion pass: every pair with a right side (added + changed).
		for p := i; ctx.Err() == nil && p < end; p++ {
			if pairs[p].Rec2() == nil || !sc2.Scan() {
				continue
			}
			line = sc2.Bytes()
			_, _ = dest.Write(dw.insertPrefix)
			_, _ = dest.Write(line)
			_, _ = dest.Write(dw.insertSuffix)
		}
		if ctx.Err() != nil {
			err = context.Cause(ctx)
			return
		}

		// Adjust the main loop index to skip over the differing
		// records that we've just processed.
		i = end - 1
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
