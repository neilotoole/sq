// Package xlsxw implements output writers for Microsoft Excel.
// It uses the https://github.com/qax-os/excelize library.
// See docs: https://xuri.me/excelize
package xlsxw

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/shopspring/decimal"
	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// Workbook is an XLSX file with a worksheet for each of several results. The
// file is held in memory until Write. The results must be written one after
// another.
type Workbook struct {
	out io.Writer
	pr  *output.Printing

	// xfile is nil if there are no worksheets.
	xfile *excelize.File

	// mDecimalPlacesStyles maps decimal places to
	// the excelize style ID that should be used for that
	// precision. For example, if the decimal has a places
	// value of 2, then the style ID for that precision will be
	// mDecimalPlacesStyles[2].
	//
	// The values are populated on-demand by getDecimalStyle.
	// The map should not be directly accessed; instead use
	// getDecimalStyle.
	mDecimalPlacesStyles map[int]int
	timeStyle            int
	dateStyle            int
	datetimeStyle        int
	headerStyle          int
}

// NewWorkbook returns a Workbook without any worksheets, for out.
func NewWorkbook(out io.Writer, pr *output.Printing) *Workbook {
	return &Workbook{out: out, pr: pr}
}

// NewRecordWriter returns the writer for the next result. Its Open adds the
// worksheet, and its Close doesn't write the file: see Write.
func (b *Workbook) NewRecordWriter() output.RecordWriter {
	return &recordWriter{book: b, header: b.pr.ShowHeader}
}

// Write writes the file, unless there are no worksheets. It must be called after
// the last result is closed, and the Workbook can't be used for more results.
// Calling it again does nothing.
func (b *Workbook) Write() error {
	if b.xfile == nil {
		return nil
	}
	xfile := b.xfile
	b.xfile = nil
	defer func() { _ = xfile.Close() }()
	escapeSharedStrings(xfile)
	if err := xfile.Write(b.out); err != nil {
		return errz.Wrap(err, "excel: unable to write XLSX")
	}
	return nil
}

// addSheet adds a worksheet, and returns its name. The first is SheetName, and a
// number follows that name for the others, from 2.
func (b *Workbook) addSheet() (name string, err error) {
	if b.xfile != nil {
		name = SheetName + strconv.Itoa(b.xfile.SheetCount+1)
		_, err = b.xfile.NewSheet(name)
		return name, errw(err)
	}

	if b.xfile, err = NewFile(); err != nil {
		return "", err
	}
	b.mDecimalPlacesStyles = map[int]int{}
	if err = b.initStyles(); err != nil {
		_ = b.xfile.Close()
		b.xfile = nil
		return "", err
	}
	return SheetName, nil
}

// dropSheet removes the last worksheet, which is named name.
func (b *Workbook) dropSheet(name string) {
	if b.xfile.SheetCount > 1 {
		_ = b.xfile.DeleteSheet(name)
		return
	}
	// A file must have a worksheet.
	_ = b.xfile.Close()
	b.xfile = nil
}

type recordWriter struct {
	book *Workbook

	// sheet is the name of the worksheet. It's set by Open.
	sheet   string
	recMeta record.Meta
	nextRow int

	mu     sync.Mutex
	header bool

	// writeBook is true if Close writes book.
	writeBook bool
}

var _ output.NewRecordWriterFunc = NewRecordWriter

// NewRecordWriter returns an output.RecordWriter instance for XLSX. It writes a
// file with one worksheet. For several, see Workbook.
func NewRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	return &recordWriter{book: NewWorkbook(out, pr), header: pr.ShowHeader, writeBook: true}
}

// initStyles sets up the datetime styles. See:
//
// - https://xuri.me/excelize/en/cell.html#SetCellStyle
// - https://exceljet.net/articles/custom-number-formats
// - https://support.microsoft.com/en-gb/office/format-numbers-as-dates-or-times-418bd3fe-0577-47c8-8caa-b4d30c528309#bm2
//
//nolint:lll
func (b *Workbook) initStyles() error {
	var err error

	if b.headerStyle, err = b.xfile.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true},
	}); err != nil {
		return errw(err)
	}

	if b.pr.ExcelDatetimeFormat != "" {
		if b.datetimeStyle, err = b.xfile.NewStyle(&excelize.Style{
			CustomNumFmt: &b.pr.ExcelDatetimeFormat,
		}); err != nil {
			return errz.Wrap(err, "excel: failed to set excel datetime style")
		}
	}

	if b.pr.ExcelDateFormat != "" {
		if b.dateStyle, err = b.xfile.NewStyle(&excelize.Style{
			CustomNumFmt: &b.pr.ExcelDateFormat,
		}); err != nil {
			return errz.Wrap(err, "excel: failed to set excel date style")
		}
	}

	if b.pr.ExcelTimeFormat != "" {
		if b.timeStyle, err = b.xfile.NewStyle(&excelize.Style{
			CustomNumFmt: &b.pr.ExcelTimeFormat,
		}); err != nil {
			return errz.Wrap(err, "excel: failed to set excel time style")
		}
	}

	return nil
}

// getDecimalStyle returns the Excel style ID that should be used
// for the given decimal.Decimal value. For each distinct precision (number
// of digits after the decimal point), a style is created and cached.
func (b *Workbook) getDecimalStyle(dec decimal.Decimal) (int, error) {
	const (
		// See: github.com/xuri/excelize/v2/numfmt.go
		// There's a bunch of built-in number formats found
		// in the builtinNumFmt map.
		builtinNumFmtZeroPlaces = 1 // e.g. "77"
		builtinNumFmtTwoPlaces  = 2 // e.g. "77.00"
	)

	// Derive the displayed scale from the trimmed rendering (FormatDecimal),
	// not the decimal's raw exponent, so xlsx matches the trailing-zero
	// trimming that every text format applies. Otherwise a fixed-scale cast
	// (e.g. sum() -> DECIMAL(38,6)) would show trailing zeros in xlsx that
	// the other formats drop. See issue #839.
	places := 0
	s := stringz.FormatDecimal(dec)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		places = len(s) - i - 1
	}
	if styleID, ok := b.mDecimalPlacesStyles[places]; ok {
		return styleID, nil
	}

	style := &excelize.Style{
		DecimalPlaces: &places,
	}

	switch places {
	case 0:
		style.NumFmt = builtinNumFmtZeroPlaces
	case 2:
		style.NumFmt = builtinNumFmtTwoPlaces
	default:
		// We need to create a custom format string, such as 0.00000
		style.CustomNumFmt = new("0." + strings.Repeat("0", places))
	}

	styleID, err := b.xfile.NewStyle(style)
	if err != nil {
		return 0, errw(err)
	}
	b.mDecimalPlacesStyles[places] = styleID
	return styleID, nil
}

// Open implements output.RecordWriter.
func (w *recordWriter) Open(_ context.Context, recMeta record.Meta) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.recMeta = recMeta
	var err error
	if w.sheet, err = w.book.addSheet(); err != nil {
		return err
	}
	if err = w.initSheet(); err != nil {
		w.book.dropSheet(w.sheet)
		return err
	}
	return nil
}

// initSheet writes the header row, and sets the column widths.
func (w *recordWriter) initSheet() error {
	if w.header {
		w.nextRow++
		for i, colName := range w.recMeta.MungedNames() {
			cell := cellName(i, 0)
			// If sq ingests the file, SQLite can't have a column with a NUL in its name.
			text, err := cellText(strings.ReplaceAll(colName, "\x00", "\ufffd"))
			if err != nil {
				return errz.Wrapf(err, "excel: cell %s: column name", cell)
			}
			if err = w.book.xfile.SetCellStr(w.sheet, cell, text); err != nil {
				return errw(err)
			}

			if err = w.book.xfile.SetCellStyle(w.sheet, cell, cell, w.book.headerStyle); err != nil {
				return errw(err)
			}
		}
	}

	for i, field := range w.recMeta {
		wantWidth := -1
		switch field.Kind() { //nolint:exhaustive
		case kind.Datetime:
			// TODO: These widths could be configurable?
			wantWidth = 20
		case kind.Date:
			wantWidth = 12
		case kind.Time:
			wantWidth = 16
		case kind.Text:
			wantWidth = 32
		case kind.UUID:
			wantWidth = 36
		case kind.Decimal:
			wantWidth = 20
		default:
		}

		if wantWidth != -1 {
			if err := w.setColWidth(i, wantWidth); err != nil {
				return err
			}
		}
	}

	return nil
}

// setColWidth takes the zero-indexed col, and sets its width.
func (w *recordWriter) setColWidth(col, width int) error {
	colName, err := excelize.ColumnNumberToName(col + 1)
	if err != nil {
		return errw(err)
	}
	return errw(w.book.xfile.SetColWidth(w.sheet, colName, colName, float64(width)))
}

// Flush implements output.RecordWriter.
func (w *recordWriter) Flush(context.Context) error {
	return nil
}

// Close implements output.RecordWriter.
func (w *recordWriter) Close(context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.writeBook {
		return w.book.Write()
	}
	return nil
}

// WriteRecords implements output.RecordWriter. If a record can't be written, the
// worksheet has the records before it, and none of its values.
func (w *recordWriter) WriteRecords(ctx context.Context, recs []record.Record) error { //nolint:gocognit
	w.mu.Lock()
	defer w.mu.Unlock()
	var partial bool // True if the row at nextRow may have only some of its cells.
	defer func() {
		if partial {
			// With only some of its cells, the row would look like a record that has
			// NULL for the others.
			_ = w.book.xfile.RemoveRow(w.sheet, w.nextRow+1)
		}
	}()

	for _, rec := range recs {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		rowi := w.nextRow
		partial = true

		for j, val := range rec {
			cellIndex := cellName(j, rowi)

			switch val := val.(type) {
			case nil:
				// Do nothing for nil
			case []byte:
				if len(val) != 0 {
					b64 := base64.StdEncoding.EncodeToString(val)
					if err := w.setText(j, cellIndex, b64); err != nil {
						return err
					}
				}

			case string:
				// It seems that kind.Time values are supplied as string (at least
				// by some backend database drivers). However, Excel won't honor the
				// time format style unless the cell value is set as a float.
				if w.recMeta[j].Kind() == kind.Time {
					if timeFloat, err := timeOnlyStringToExcelFloat(val); err == nil {
						if err = w.book.xfile.SetCellStyle(w.sheet, cellIndex, cellIndex, w.book.timeStyle); err != nil {
							return errw(err)
						}

						if err = w.book.xfile.SetCellValue(w.sheet, cellIndex, timeFloat); err != nil {
							return errw(err)
						}

						break
					}

					// If there's an error, just continue below, using a plain ol' string.
				}

				if err := w.setText(j, cellIndex, val); err != nil {
					return err
				}
			case bool:
				if err := w.book.xfile.SetCellBool(w.sheet, cellIndex, val); err != nil {
					return errw(err)
				}
			case int64:
				if err := w.book.xfile.SetCellInt(w.sheet, cellIndex, val); err != nil {
					return errw(err)
				}
			case float64:
				if err := w.book.xfile.SetCellFloat(w.sheet, cellIndex, val, -1, 64); err != nil {
					return errw(err)
				}
			case decimal.Decimal:
				styleID, err := w.book.getDecimalStyle(val)
				if err != nil {
					return err
				}

				if err = w.book.xfile.SetCellStyle(w.sheet, cellIndex, cellIndex, styleID); err != nil {
					return errw(err)
				}

				if stringz.DecimalFloatOK(val) {
					if err = w.book.xfile.SetCellFloat(w.sheet, cellIndex, val.InexactFloat64(), -1, 64); err != nil {
						return errw(err)
					}
				} else {
					// The decimal can't be stored as a float without losing precision.
					// We need to use a string instead.
					if err = w.setText(j, cellIndex, val.String()); err != nil {
						return err
					}
				}

			case time.Time:
				switch w.recMeta[j].Kind() { //nolint:exhaustive
				default:
					// Shouldn't happen
					if err := w.book.xfile.SetCellValue(w.sheet, cellIndex, val); err != nil {
						return errw(err)
					}

				case kind.Datetime:
					if err := w.book.xfile.SetCellStyle(w.sheet, cellIndex, cellIndex, w.book.datetimeStyle); err != nil {
						return errw(err)
					}

					if err := w.book.xfile.SetCellValue(w.sheet, cellIndex, val); err != nil {
						return errw(err)
					}
				case kind.Date:
					if err := w.book.xfile.SetCellStyle(w.sheet, cellIndex, cellIndex, w.book.dateStyle); err != nil {
						return errw(err)
					}

					if err := w.book.xfile.SetCellValue(w.sheet, cellIndex, val); err != nil {
						return errw(err)
					}

				case kind.Time:
					if err := w.book.xfile.SetCellStyle(w.sheet, cellIndex, cellIndex, w.book.timeStyle); err != nil {
						return errw(err)
					}

					// Excel prefers that time-only values be represented as float, so
					// we try that first.
					if timeFloat, err := timeOnlyToExcelFloat(val); err == nil {
						if err = w.book.xfile.SetCellValue(w.sheet, cellIndex, timeFloat); err != nil {
							return errw(err)
						}

						// Success, we can break out of the switch.
						break
					}

					// No success with the float approach. Just default to setting
					// the time.Time value, and let Excel figure it out.
					if err := w.book.xfile.SetCellValue(w.sheet, cellIndex, val); err != nil {
						return errw(err)
					}
				}
			default:
				// should never happen
				s := fmt.Sprintf("%v", val)
				if err := w.setText(j, cellIndex, s); err != nil {
					return err
				}
			}
		}

		w.nextRow++
		partial = false
	}

	return nil
}

// setText sets the text of cell, which is in the zero-indexed col. It returns an
// error if the text is too long.
func (w *recordWriter) setText(col int, cell, text string) error {
	text, err := cellText(text)
	if err != nil {
		// The name can be as long as the text: for example, SQLite names an
		// unaliased column after its expression.
		const maxNameWidth = 64
		colName := stringz.Ellipsify(w.recMeta[col].MungedName(), maxNameWidth)
		return errz.Wrapf(err, "excel: column {%s}: cell %s", colName, cell)
	}
	return errw(w.book.xfile.SetCellStr(w.sheet, cell, text))
}

// cellText returns text as it must be passed to excelize: see hideEscapes. It returns
// an error if the text is too long for a cell. Without that check, excelize would cut
// the text, and not return an error. The escapes that the text will have in the file
// don't count. Excel's own files have them too, so its limit should be for the text
// itself, but that's not tested in Excel.
func cellText(text string) (string, error) {
	const maxLen = excelize.TotalCellChars
	// Text never has more characters than bytes, so most text needn't be counted.
	if len(text) > maxLen {
		if n := utf16Len(text); n > maxLen {
			return "", errz.Errorf("text has %d characters, but Excel allows %d", n, maxLen)
		}
	}
	return hideEscapes(text), nil
}

// utf16Len returns the number of UTF-16 code units in s, which is how Excel counts
// characters. For example, an emoji is two.
func utf16Len(s string) int {
	var n int
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// SheetName is the name of the first worksheet.
const SheetName = "data"

// NewFile returns a new file with a single, empty sheet named "data".
func NewFile() (*excelize.File, error) {
	f := excelize.NewFile()
	if err := f.SetSheetName("Sheet1", SheetName); err != nil {
		_ = f.Close()
		return nil, errw(err)
	}

	return f, nil
}

func errw(err error) error {
	return errz.Wrap(err, "excel")
}

// cellName accepts zero-index cell coordinates, and returns the call name.
// For example, {0,0} returns "A1".
func cellName(col, row int) string {
	s, _ := excelize.ColumnNumberToName(col + 1)
	s += strconv.Itoa(row + 1)
	return s
}
