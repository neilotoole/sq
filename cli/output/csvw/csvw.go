// Package csvw implements writers for CSV.
package csvw

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

const (
	// Tab is the tab rune.
	Tab = '\t'

	// Comma is the comma rune.
	Comma = ','
)

// RecordWriter implements output.RecordWriter.
type RecordWriter struct {
	cw          *csv.Writer
	pr          *output.Printing
	recMeta     record.Meta
	mu          sync.Mutex
	needsHeader bool
}

var (
	_ output.NewRecordWriterFunc = NewCommaRecordWriter
	_ output.NewRecordWriterFunc = NewTabRecordWriter
)

// NewCommaRecordWriter returns writer instance that uses csvw.Comma.
func NewCommaRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	pr = pr.Scoped(theme.ScopeCSV)
	return newRecordWriter(out, pr, Comma)
}

// NewTabRecordWriter returns writer instance that uses csvw.Comma.
func NewTabRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	pr = pr.Scoped(theme.ScopeCSV)
	return newRecordWriter(out, pr, Tab)
}

// newRecordWriter returns a writer instance using sep.
func newRecordWriter(out io.Writer, pr *output.Printing, sep rune) output.RecordWriter {
	cw := csv.NewWriter(out)
	cw.Comma = sep
	return &RecordWriter{needsHeader: pr.ShowHeader, cw: cw, pr: pr}
}

// SetComma sets the CSV writer comma value.
func (w *RecordWriter) SetComma(c rune) {
	w.cw.Comma = c
}

// Open implements output.RecordWriter.
func (w *RecordWriter) Open(_ context.Context, recMeta record.Meta) error {
	w.recMeta = recMeta
	return nil
}

// Flush implements output.RecordWriter.
func (w *RecordWriter) Flush(context.Context) error {
	w.cw.Flush()
	return nil
}

// Close implements output.RecordWriter.
func (w *RecordWriter) Close(context.Context) error {
	w.cw.Flush()
	return w.cw.Error()
}

// WriteRecords implements output.RecordWriter.
func (w *RecordWriter) WriteRecords(ctx context.Context, recs []record.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.needsHeader {
		headerRow := w.recMeta.MungedNames()
		for i := range headerRow {
			headerRow[i] = w.pr.Header.Sprint(headerRow[i])
		}
		err := w.cw.Write(headerRow)
		if err != nil {
			return errz.Wrap(err, "failed to write header record")
		}
		w.needsHeader = false
	}

	done := ctx.Done()
	fields := make([]string, len(w.recMeta))

	for _, rec := range recs {
		select {
		case <-done:
			return ctx.Err()
		default:
		}

		for i, val := range rec {
			// An actual null is never styled. Otherwise the column's kind
			// picks the style; for a column of unknown kind, the value's Go
			// type does.
			style := w.pr.ForValue(val)
			if k := w.recMeta[i].Kind(); k != kind.Unknown && k != kind.Null {
				style = w.pr.ForKind(k)
			}

			switch val := w.pr.TimeValue(w.recMeta[i].Kind(), val).(type) {
			default:
				// should never happen
				fields[i] = fmt.Sprintf("%v", val)
			case nil:
				// nil is rendered as empty string, which this cell already is
				fields[i] = ""
			case int64:
				fields[i] = style.Sprint(strconv.FormatInt(val, 10))
			case decimal.Decimal:
				fields[i] = style.Sprint(stringz.FormatDecimal(val))
			case string:
				fields[i] = style.Sprint(val)
			case bool:
				fields[i] = style.Sprint(val)
			case float64:
				fields[i] = style.Sprintf("%v", val)
			case []byte:
				var size int
				if val != nil {
					size = len(val)
				}
				fields[i] = style.Sprintf("[%d bytes]", size)
			case time.Time:
				switch w.recMeta[i].Kind() { //nolint:exhaustive
				default:
					fields[i] = style.Sprint(w.pr.FormatDatetime(val))
				case kind.Time:
					fields[i] = style.Sprint(w.pr.FormatTime(val))
				case kind.Date:
					fields[i] = style.Sprint(w.pr.FormatDate(val))
				}
			}
		}

		err := w.cw.Write(fields)
		if err != nil {
			return errz.Wrap(err, "failed to write records")
		}
	}

	w.cw.Flush()
	return errz.Err(w.cw.Error())
}
