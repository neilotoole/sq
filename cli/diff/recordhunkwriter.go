package diff

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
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
	if hidden, err = wa.hasHiddenChange(ctx, rm1, pairs); err != nil {
		return
	}

	if !hidden {
		if hunkHeader, hunkBody, err = wa.textDiffHunk(ctx, rm1, rm2, pairs, hunk.Offset()); err != nil {
			return
		}

		// If the text diff is empty but a record changed, the hunk's
		// changes render the same, such as a removed record and an added
		// record that render alike.
		hidden = hunkHeader == "" && anyChanged(pairs)
	}

	if hidden {
		if hunkHeader, hunkBody, err = wa.changedRunsHunk(ctx, rm1, rm2, pairs, hunk.Offset()); err != nil {
			return
		}
	}

	if hunkHeader == "" {
		// No diff was found.
		return
	}

	if err = diffdoc.ColorizeHunks(ctx, hunk, wa.pr.Diff, strings.NewReader(hunkBody)); err != nil {
		return
	}

	// hunkHeader will be passed to hunk.Seal in the top defer.
	hunkHeader = wa.pr.Diff.Section.Sprintln(hunkHeader)
}

// textDiffHunk returns the header and body of a unified diff of the text that
// pairs render to. The header is empty if the text is the same.
func (wa *recordHunkWriterAdapter) textDiffHunk(ctx context.Context,
	rm1, rm2 record.Meta, pairs []record.Pair, offset int,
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

	// Trim the diff "file header"... ultimately, we should change
	// ComputeUnified to not return this (e.g. add an arg "noHeader=true")
	trimmed := scannerz.TrimHead(ctx, unified, 2)

	var ok bool
	if header, body, ok = strings.Cut(trimmed, "\n"); !ok {
		return "", "", errz.New("hunk header not found")
	}

	if header, err = adjustHunkOffset(header, offset); err != nil {
		return "", "", err
	}

	return header, body, nil
}

// changedRunsHunk returns the header and body of a hunk that prints each run
// of consecutive changed pairs as a section of its own: the run's records in
// rm1, each line prefixed with "-", then its records in rm2, prefixed with
// "+". The unchanged pairs are left out. Each section has a header giving
// its first row and number of rows. The first section's header is returned
// as header; the others are in body.
func (wa *recordHunkWriterAdapter) changedRunsHunk(ctx context.Context,
	rm1, rm2 record.Meta, pairs []record.Pair, offset int,
) (header, body string, err error) {
	sb := &strings.Builder{}
	for i := 0; i < len(pairs); {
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

		row := offset + start + 1
		sectionHeader := "@@ " + hunkRange("-", row, len(recs1)) + " " +
			hunkRange("+", row, len(recs2)) + " @@"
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
// equal, but that render the same.
func (wa *recordHunkWriterAdapter) hasHiddenChange(ctx context.Context,
	rm1 record.Meta, pairs []record.Pair,
) (bool, error) {
	for i := range pairs {
		if ctx.Err() != nil {
			return false, context.Cause(ctx)
		}

		rec1, rec2 := pairs[i].Rec1(), pairs[i].Rec2()
		if pairs[i].Equal() || rec1 == nil || rec2 == nil || rendersDifferently(rec1, rec2) {
			continue
		}

		// Render both records with rm1, so that a difference in the column
		// metadata, such as a column name in a markdown header, doesn't mask
		// two records that render the same. They have the same number of
		// fields: see rendersDifferently.
		b1, err := wa.renderRecords(ctx, rm1, []record.Record{rec1})
		if err != nil {
			return false, err
		}
		b2, err := wa.renderRecords(ctx, rm1, []record.Record{rec2})
		if err != nil {
			return false, err
		}
		if bytes.Equal(b1, b2) {
			return true, nil
		}
	}
	return false, nil
}

// rendersDifferently returns true if a and b are sure to render differently
// in every format, without rendering them: they differ in length, or in an
// integer or bool value. This lets hasHiddenChange skip rendering the common
// change to such a value.
func rendersDifferently(a, b record.Record) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		switch va := a[i].(type) {
		case int64:
			if vb, ok := b[i].(int64); ok && va != vb {
				return true
			}
		case bool:
			if vb, ok := b[i].(bool); ok && va != vb {
				return true
			}
		}
	}
	return false
}

// hunkRange returns one side of a unified diff hunk header, such as "-4,3",
// for count lines starting at line start. As in diff, a count of 1 is
// omitted, and an empty range is given as the line before start.
func hunkRange(prefix string, start, count int) string {
	switch count {
	case 0:
		return prefix + strconv.Itoa(start-1) + ",0"
	case 1:
		return prefix + strconv.Itoa(start)
	default:
		return prefix + strconv.Itoa(start) + "," + strconv.Itoa(count)
	}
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
