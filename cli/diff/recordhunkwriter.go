package diff

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/xmlw"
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
//
// If showRows is true, each hunk header ends with the table rows that the hunk
// shows, e.g. "@@ -27,7 +27,7 @@ rows 12-14". Use it for a format that doesn't
// print exactly one line per row, where the line numbers don't identify the
// rows. The format's record writer must support a flush after each record.
func NewRecordHunkWriterAdapter(pr *output.Printing, rw output.NewRecordWriterFunc, lines int, showRows bool,
) RecordHunkWriter {
	return &recordHunkWriterAdapter{pr: pr, recWriterFn: rw, lines: lines, showRows: showRows}
}

type recordHunkWriterAdapter struct {
	pr          *output.Printing
	recWriterFn output.NewRecordWriterFunc
	// lines specifies the number of lines of context surrounding a diff.
	lines int
	// showRows is true if each hunk header gives the table rows that the hunk
	// shows.
	showRows bool
}

// WriteHunk implements RecordHunkWriter.
func (wa *recordHunkWriterAdapter) WriteHunk(ctx context.Context, hunk *diffdoc.Hunk,
	rm1, rm2 record.Meta, pairs []record.Pair,
) {
	var (
		hunkHeader, hunkBody string
		err                  error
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
		if hunkHeader, hunkBody, err = wa.textDiffHunk(ctx, rm1, rm2, pairs, hunk); err != nil {
			return
		}

		// If the text diff is empty but a record changed, the hunk's
		// changes render the same, such as a removed record and an added
		// record that render alike.
		hidden = hunkHeader == "" && anyChanged(pairs)
	}

	if hidden {
		if hunkHeader, hunkBody, err = wa.changedRunsHunk(ctx, rm1, rm2, pairs, hunk); err != nil {
			return
		}
	}

	if hunkHeader == "" {
		// No diff was found.
		return
	}

	if err = diffdoc.ColorizeHunks(ctx, hunk, wa.pr.Diff, hunkBody); err != nil {
		return
	}

	// hunkHeader will be passed to hunk.Seal in the top defer.
	sb := &strings.Builder{}
	if err = diffdoc.ColorizeHunks(ctx, sb, wa.pr.Diff, hunkHeader+"\n"); err != nil {
		return
	}
	hunkHeader = sb.String()
}

// textDiffHunk returns the header and body of a unified diff of the text that
// pairs render to. The header is empty if the text is the same. The diff can
// have several text hunks: the first one's header is returned as header, and
// the others are in body.
func (wa *recordHunkWriterAdapter) textDiffHunk(ctx context.Context,
	rm1, rm2 record.Meta, pairs []record.Pair, hunk *diffdoc.Hunk,
) (header, body string, err error) {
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

	var (
		body1, body2 []byte
		ends1, ends2 []int
	)
	g, gCtx := errgroup.WithContext(ctx)
	if len(recs1) > 0 {
		g.Go(func() error {
			var bodyErr error
			body1, ends1, bodyErr = wa.render(gCtx, rm1, recs1, wa.showRows)
			return bodyErr
		})
	}

	if len(recs2) > 0 {
		g.Go(func() error {
			var bodyErr error
			body2, ends2, bodyErr = wa.render(gCtx, rm2, recs2, wa.showRows)
			return bodyErr
		})
	}

	if err = g.Wait(); err != nil {
		return "", "", err
	}

	var unified string
	if unified, err = diffdoc.ComputeUnified(
		ctx,
		"recs1", // not actually used
		"recs2", // not actually used
		wa.lines,
		stringz.UnsafeString(body1),
		stringz.UnsafeString(body2),
	); err != nil {
		return "", "", err
	}

	if unified == "" {
		return "", "", nil
	}

	// Skip the two file headers without reading the body line by line.
	var ok bool
	for range 2 {
		if _, unified, ok = strings.Cut(unified, "\n"); !ok {
			return "", "", errz.New("file header not found")
		}
	}

	if wa.showRows {
		offset1, offset2 := hunk.SideOffsets()
		lines1 := newRowLines(body1, ends1, offset1)
		lines2 := newRowLines(body2, ends2, offset2)
		if unified, err = addHunkRows(unified, lines1, lines2); err != nil {
			return "", "", err
		}
	}

	if header, body, ok = strings.Cut(unified, "\n"); !ok {
		return "", "", errz.New("hunk header not found")
	}

	header, comment := cutHunkComment(header)
	if header, err = adjustHunkOffset(header, hunk.Offset()); err != nil {
		return "", "", err
	}

	return header + comment, body, nil
}

// changedRunsHunk returns the header and body of a hunk that prints each run
// of consecutive changed pairs as a section of its own: the run's records in
// rm1, each line prefixed with "-", then its records in rm2, prefixed with
// "+". The unchanged pairs are left out. Each section has a header giving
// the run's first row, as the other diff writers number rows, and its number
// of lines, plus the run's rows if wa.showRows is true. The first section's
// header is returned as header; the others are in body.
func (wa *recordHunkWriterAdapter) changedRunsHunk(ctx context.Context,
	rm1, rm2 record.Meta, pairs []record.Pair, hunk *diffdoc.Hunk,
) (header, body string, err error) {
	sb := &strings.Builder{}
	// row1 and row2 are the row numbers of the next record on each side.
	row1, row2 := hunk.SideOffsets()
	row1++
	row2++
	for i := 0; i < len(pairs); {
		if ctx.Err() != nil {
			return "", "", errz.Err(context.Cause(ctx))
		}
		if pairs[i].Equal() {
			i++
			row1++
			row2++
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

		lines1, lines2 := splitLines(body1), splitLines(body2)
		row := hunk.Offset() + start + 1
		sectionHeader := "@@ -" + diffdoc.HunkRange(row, len(lines1)) + " +" +
			diffdoc.HunkRange(row, len(lines2)) + " @@"
		if wa.showRows {
			sectionHeader += hunkRowsComment(
				rowRange{first: row1, count: len(recs1)},
				rowRange{first: row2, count: len(recs2)},
			)
		}
		row1 += len(recs1)
		row2 += len(recs2)

		if header == "" {
			header = sectionHeader
		} else {
			sb.WriteString(sectionHeader)
			sb.WriteString("\n")
		}

		for _, line := range lines1 {
			sb.WriteString("-")
			sb.WriteString(line)
			sb.WriteString("\n")
		}
		for _, line := range lines2 {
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

// renderRecords returns recs as a document in the adapter's format.
func (wa *recordHunkWriterAdapter) renderRecords(ctx context.Context,
	recMeta record.Meta, recs []record.Record,
) ([]byte, error) {
	body, _, err := wa.render(ctx, recMeta, recs, false)
	return body, err
}

// render returns recs as a document in the adapter's format. If withEnds is
// true, it also returns the length of the document before the first record,
// and after each record, so that recs[i] is body[ends[i]:ends[i+1]].
func (wa *recordHunkWriterAdapter) render(ctx context.Context,
	recMeta record.Meta, recs []record.Record, withEnds bool,
) (body []byte, ends []int, err error) {
	if len(recs) == 0 {
		return nil, nil, nil
	}

	pr := wa.pr.Clone()
	pr.EnableColor(false)
	pr.ShowHeader = false
	buf := &bytes.Buffer{}
	recw := wa.recWriterFn(buf, pr)

	if err = recw.Open(ctx, recMeta); err != nil {
		return nil, nil, err
	}
	if withEnds {
		ends = make([]int, 0, len(recs)+1)
		if err = recw.Flush(ctx); err != nil {
			return nil, nil, err
		}
		ends = append(ends, buf.Len())
		for i := range recs {
			if err = recw.WriteRecords(ctx, recs[i:i+1]); err != nil {
				return nil, nil, err
			}
			if err = recw.Flush(ctx); err != nil {
				return nil, nil, err
			}
			if i == 0 && bytes.HasPrefix(buf.Bytes()[ends[0]:], []byte(xmlw.RecordsStart)) {
				// The XML writer starts the list of records with the first
				// record, but that line isn't part of the record.
				ends[0] += len(xmlw.RecordsStart)
			}
			ends = append(ends, buf.Len())
		}
	} else {
		if err = recw.WriteRecords(ctx, recs); err != nil {
			return nil, nil, err
		}
		if err = recw.Flush(ctx); err != nil {
			return nil, nil, err
		}
	}
	if err = recw.Close(ctx); err != nil {
		return nil, nil, err
	}

	return buf.Bytes(), ends, nil
}

// adjustHunkOffset adjusts the offset of a diff hunk. The hunk input is
// expected to be a string of one of two basic forms. This is the long form:
//
//	@@ -44,7 +44,7 @@
//
// Given an offset of 10, this would become:
//
//	@@ -54,7 +54,7 @@
//
// The short form is:
//
//	@@ -44 +44 @@
//
// Given an offset of 10, this would become:
//
//	@@ -54 +54 @@
//
// The short form is used when there's no surrounding lines (-U=0).
//
// Annoyingly, it's actually possible to find hybrid forms, such as:
//
//	@@ -44 +44,7 @@
//	@@ -44,7 +44 @@
//
// These hybrid forms are handled as expected.
//
// Note that "-44,7 +44,7" means that the first line shown is line 44 and the
// number of lines compared is 7 (although 8 lines will be rendered, because the
// changed line is shown twice: the before and after versions of the line).
func adjustHunkOffset(hunk string, offset int) (string, error) {
	// https://unix.stackexchange.com/questions/81998/understanding-of-diff-output
	const fm1 = "@@ -%d,%d +%d,%d @@"
	const fm2 = "@@ -%d +%d,%d @@"
	const fm3 = "@@ -%d,%d +%d @@"
	const fm4 = "@@ -%d +%d @@"

	var i1, i2, i3, i4 int
	count, err := fmt.Fscanf(strings.NewReader(hunk), fm1, &i1, &i2, &i3, &i4)
	if err == nil {
		if count != 4 {
			return "", errz.Errorf("expected 4 values, got %d", count)
		}

		i1 += offset
		i3 += offset

		return fmt.Sprintf(fm1, i1, i2, i3, i4), nil
	}

	count, err = fmt.Fscanf(strings.NewReader(hunk), fm2, &i1, &i3, &i4)
	if err == nil {
		if count != 3 {
			return "", errz.Errorf("expected 3 values, got %d", count)
		}

		i1 += offset
		i3 += offset

		return fmt.Sprintf(fm2, i1, i3, i4), nil
	}

	count, err = fmt.Fscanf(strings.NewReader(hunk), fm3, &i1, &i2, &i3)
	if err == nil {
		if count != 3 {
			return "", errz.Errorf("expected 3 values, got %d", count)
		}

		i1 += offset
		i3 += offset

		return fmt.Sprintf(fm3, i1, i2, i3), nil
	}

	// Long format didn't work, try the short format.
	_, err = fmt.Fscanf(strings.NewReader(hunk), fm4, &i1, &i3)
	if err != nil {
		return "", errz.Errorf("failed to parse Hunk: %s", hunk)
	}

	i1 += offset
	i3 += offset

	return fmt.Sprintf(fm4, i1, i3), nil
}
