package tablew

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew/internal"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
)

var _ output.NewRecordWriterFunc = NewVerticalRecordWriter

// verticalGap is the space between a column name and its value.
const verticalGap = "  "

// verticalNameReplacer keeps a column name on one line, and its width known, by
// replacing line breaks and tabs. A name can have them if it's the text of an
// expression, as in SQLite.
var verticalNameReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

// verticalWriter implements output.RecordWriter for the "vertical" format. It
// prints a line for each column, with the column's name and value, and a blank
// line between records:
//
//	actor_id    1
//	first_name  PENELOPE
//
//	actor_id    2
//	first_name  NICK
//
// It always prints the names, whatever Printing.ShowHeader says, because they're
// what the format is for.
//
// Unlike the text table, it needs only the column names to lay out the output,
// so it doesn't hold all the records in memory.
type verticalWriter struct {
	out io.Writer
	tbl *table

	// indent is what goes before the second and later lines of a value. Each of
	// pads is the end of it.
	indent string

	// names has each column's styled name.
	names []string

	// pads has the spaces between each name and its value.
	pads []string

	// hasRecords is true if there's a record before the next one, which then needs
	// a blank line. The writers for the results of a script share it.
	hasRecords *bool

	kinds []kind.Kind
	buf   bytes.Buffer
	mu    sync.Mutex
}

// NewVerticalRecordWriter returns a RecordWriter that prints one column per
// line.
func NewVerticalRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	return NewVerticalScriptWriters(out, pr)()
}

// NewVerticalScriptWriters returns a function that returns a RecordWriter for
// each result of a script. A blank line goes between the results, as it does
// between records. A result with no rows prints nothing. Close each writer
// before getting the next.
func NewVerticalScriptWriters(out io.Writer, pr *output.Printing) func() output.RecordWriter {
	tbl := &table{pr: pr.Scoped(theme.ScopeTable)}
	hasRecords := new(bool)
	return func() output.RecordWriter {
		return &verticalWriter{out: out, tbl: tbl, hasRecords: hasRecords}
	}
}

// Open implements output.RecordWriter.
func (w *verticalWriter) Open(_ context.Context, recMeta record.Meta) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.kinds = recMeta.Kinds()
	names := recMeta.MungedNames()
	widths := make([]int, len(names))
	var maxWidth int
	for i := range names {
		names[i] = verticalNameReplacer.Replace(names[i])
		widths[i] = internal.DisplayWidth(names[i])
		maxWidth = max(maxWidth, widths[i])
	}

	w.names = make([]string, len(names))
	w.pads = make([]string, len(names))
	w.indent = strings.Repeat(" ", maxWidth) + verticalGap
	for i := range names {
		w.names[i] = w.tbl.pr.Header.Sprint(names[i])
		w.pads[i] = w.indent[widths[i]:]
	}
	return nil
}

// WriteRecords implements output.RecordWriter.
func (w *verticalWriter) WriteRecords(ctx context.Context, recs []record.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(w.names) == 0 {
		// Postgres allows a query with no columns. Without this, each row would
		// print a blank line.
		return nil
	}

	for _, rec := range recs {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if *w.hasRecords {
			w.buf.WriteByte('\n')
		}
		*w.hasRecords = true

		for i, val := range rec {
			w.writeField(i, val)
		}

		if w.buf.Len() >= w.tbl.pr.FlushThreshold {
			if err := w.flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeField writes the name and value of column i to the buffer. Each line of
// the value is styled separately, so that a background color doesn't cover the
// indent. No line ends with padding.
func (w *verticalWriter) writeField(i int, val any) {
	style, text := w.tbl.cellText(w.kinds[i], val)
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	w.buf.WriteString(w.names[i])
	first := true
	for line := range strings.SplitSeq(text, "\n") {
		if line != "" {
			if first {
				w.buf.WriteString(w.pads[i])
			} else {
				w.buf.WriteString(w.indent)
			}
			w.buf.WriteString(style.Sprint(line))
		}
		w.buf.WriteByte('\n')
		first = false
	}
}

// Flush implements output.RecordWriter.
func (w *verticalWriter) Flush(context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flush()
}

// Close implements output.RecordWriter.
func (w *verticalWriter) Close(context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flush()
}

// flush writes the buffer to w.out. The caller must hold w.mu.
func (w *verticalWriter) flush() error {
	if w.buf.Len() == 0 {
		return nil
	}
	_, err := w.out.Write(w.buf.Bytes())
	w.buf.Reset()
	return errz.Err(err)
}
