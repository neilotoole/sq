package xlsx

import (
	"context"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
)

// numFmtNone is a number format ID that no workbook defines. Excelize returns
// the value of a cell unchanged if it doesn't know the cell's format. Excel's
// General format (ID 0) isn't suitable, because excelize rounds a number of
// more than 11 digits to 10 digits for that format.
const numFmtNone = 1 << 30

// Number formats that show the whole value of a date or time cell. The formats
// with a date have a layout that kind.Detector recognizes. Excel's own short
// date format, by contrast, has a two-digit year.
//
// The format for a time shows the cell's number, which [cellIter] converts.
// Excelize has a format for milliseconds, but it cuts the other digits, and a
// time that Excel computes can be slightly less than a whole second. The second
// section is for a negative number, which has no time: excelize then returns
// the number as it is in the file.
const (
	isoDateFmt     = "yyyy-mm-dd"
	isoTimeFmt     = `0.00000000000000000"` + timeMarker + `";hh:mm:ss`
	isoDatetimeFmt = "yyyy-mm-dd hh:mm:ss"
)

// timeMarker ends the text of each cell that has isoTimeFmt and a number that
// isn't negative. Excelize doesn't add it to a text cell. The private-use
// characters are so that no text has it by chance.
const timeMarker = "\ue000sq-time\ue000"

// cellIter is a rowIter for a file that was changed by useCellValues. It
// converts the number in each time cell to text.
type cellIter struct{ rowIter }

// Columns implements rowIter.
func (it cellIter) Columns(opts ...excelize.Options) ([]string, error) {
	cells, err := it.rowIter.Columns(opts...)
	for i, cell := range cells {
		s, ok := strings.CutSuffix(cell, timeMarker)
		if !ok {
			continue
		}
		cells[i] = strings.TrimSpace(s)
		serial, parseErr := strconv.ParseFloat(cells[i], 64)
		// Inf and NaN aren't valid in XLSX, but a file can have them.
		if parseErr == nil && !math.IsInf(serial, 0) && !math.IsNaN(serial) {
			cells[i] = timeOfSerial(serial)
		}
	}
	return cells, err
}

// timeOfSerial returns the time of day of serial, a number of days that isn't
// negative, as text.
//
// A time without a date is rounded to milliseconds, and Excel shows no more
// digits than that. A date and time is rounded to seconds, as it is if the
// cell's format shows the date too. Its number has fewer digits for the time, so
// adding a step to it many times, as a schedule does, can give an error of more
// than a millisecond.
func timeOfSerial(serial float64) string {
	if serial >= 1 {
		// Excelize rounds all but the numbers of the first days of 1900 itself. The
		// date system doesn't change the time of day.
		if t, err := excelize.ExcelDateToTime(serial, false); err == nil {
			return t.Round(time.Second).Format(time.TimeOnly)
		}
	}

	const day = 24 * time.Hour
	_, frac := math.Modf(serial)
	// A time that rounds to 24:00:00 is midnight.
	t := time.Duration(math.Round(frac*float64(day/time.Millisecond))) * time.Millisecond % day
	return time.Time{}.Add(t).Format("15:04:05.999")
}

// excelBuiltinDateFmts holds the built-in number formats that show a date or a
// time, by format ID. The workbook doesn't store their format codes. IDs 27 to
// 36 and 50 to 58 are absent because their meaning depends on the locale, and
// ID 46 because it shows an elapsed time.
var excelBuiltinDateFmts = map[int]string{
	14: isoDateFmt,     // mm-dd-yy
	15: isoDateFmt,     // d-mmm-yy
	16: isoDateFmt,     // d-mmm
	17: isoDateFmt,     // mmm-yy
	18: isoTimeFmt,     // h:mm AM/PM
	19: isoTimeFmt,     // h:mm:ss AM/PM
	20: isoTimeFmt,     // h:mm
	21: isoTimeFmt,     // h:mm:ss
	22: isoDatetimeFmt, // m/d/yy h:mm
	45: isoTimeFmt,     // mm:ss
	47: isoTimeFmt,     // mm:ss.0
}

var (
	// numFmtElapsed matches an elapsed time field, such as "[h]".
	numFmtElapsed = regexp.MustCompile(`(?i)\[(h+|m+|s+)\]`)

	// numFmtLiteral matches the parts of a number format that aren't fields:
	// quoted text, an escaped, padding or fill character, and a color,
	// condition or locale in brackets.
	numFmtLiteral = regexp.MustCompile(`"[^"]*"|[\\_*].|\[[^\]]*\]`)
)

// useCellValues changes the number formats of xfile, in memory, so that reading
// a cell returns its value and not the text that Excel displays. The displayed
// text can be rounded (3.14159 as "3.14"), scaled (0.125 as "13%"), or lack
// part of a date.
//
// Changing the formats costs nothing per cell. The alternative, reading raw
// cells, gives a date as a serial number, and excelize's row iterator doesn't
// say which cells are dates.
func useCellValues(xfile *excelize.File) error {
	// GetStyle loads xfile.Styles. Its error is for a workbook without styles.
	if _, err := xfile.GetStyle(0); err != nil || xfile.Styles.CellXfs == nil {
		return nil //nolint:nilerr
	}

	custom := map[int]string{}
	if xfile.Styles.NumFmts != nil {
		for _, nf := range xfile.Styles.NumFmts.NumFmt {
			if _, ok := custom[nf.NumFmtID]; ok {
				continue
			}
			custom[nf.NumFmtID] = nf.FormatCode
			if nf.FormatCode16 != "" {
				custom[nf.NumFmtID] = nf.FormatCode16
			}
		}
	}

	// NewStyle, below, can append to CellXfs.
	styleCount := len(xfile.Styles.CellXfs.Xf)
	isoIDs := map[string]int{}
	for i := range styleCount {
		idPtr := xfile.Styles.CellXfs.Xf[i].NumFmtID
		if idPtr == nil {
			continue
		}

		var isoFmt string
		if code, ok := custom[*idPtr]; ok {
			if numFmtElapsed.MatchString(code) {
				continue
			}
			isoFmt = isoFmtFor(code)
		} else if isoFmt, ok = excelBuiltinDateFmts[*idPtr]; !ok && !isBuiltinNumberFmt(*idPtr) {
			continue
		}

		newID := numFmtNone
		if isoFmt != "" {
			var ok bool
			if newID, ok = isoIDs[isoFmt]; !ok {
				styleID, err := xfile.NewStyle(&excelize.Style{CustomNumFmt: &isoFmt})
				if err != nil {
					return errw(err)
				}
				newID = *xfile.Styles.CellXfs.Xf[styleID].NumFmtID
				isoIDs[isoFmt] = newID
			}
		}
		xfile.Styles.CellXfs.Xf[i].NumFmtID = &newID
	}

	return nil
}

// isBuiltinNumberFmt returns true if id is a built-in format for numbers,
// including General.
func isBuiltinNumberFmt(id int) bool {
	return (id >= 0 && id <= 13) || (id >= 37 && id <= 44) || id == 48
}

// isoFmtFor returns the ISO format with the same fields (date, time or both) as
// the number format code, or empty string if code isn't a date or time format.
func isoFmtFor(code string) string {
	code = numFmtLiteral.ReplaceAllString(code, "")
	// The sections after the first are for negative numbers, zero and text.
	code, _, _ = strings.Cut(strings.ToLower(code), ";")

	hasTime := strings.ContainsAny(code, "hs")
	// "m" is a month, or minutes if next to hours or seconds.
	hasDate := strings.ContainsAny(code, "yd") || (!hasTime && strings.Contains(code, "m"))

	switch {
	case hasDate && hasTime:
		return isoDatetimeFmt
	case hasDate:
		return isoDateFmt
	case hasTime:
		return isoTimeFmt
	default:
		return ""
	}
}

// loadDisplayed sets xs.displayed. It must be called before useCellValues.
func (xs *xSheet) loadDisplayed(ctx context.Context, srcIngestHeader *bool) error {
	sampleSize := driver.OptIngestSampleSize.Get(options.FromContext(ctx))
	if srcIngestHeader != nil {
		// The other rows are only for detecting whether there's a header.
		sampleSize = 1
	}

	rows, err := xs.file.Rows(xs.name)
	if err != nil {
		return errw(err)
	}
	defer lg.WarnIfCloseError(lg.FromContext(ctx), msgCloseRowIter, rows)

	xs.displayed = &xSheet{file: xs.file, name: xs.name}
	return xs.displayed.loadSampleRows(rows, sampleSize)
}

// isFirstRowDisplayed returns true if the first row of xs.sampleRows is also the
// first row of xs.displayed. It returns false if Excel displays the whole row as
// blank, because xs.displayed then starts at a later row.
func (xs *xSheet) isFirstRowDisplayed() bool {
	return xs.displayed != nil && len(xs.displayed.sampleRows) > 0 &&
		xs.displayed.firstSampleRow == xs.firstSampleRow
}

// firstRowText returns the first row of xs.sampleRows, with each cell as Excel
// displays it, or the cell's value if Excel displays it as blank.
func (xs *xSheet) firstRowText() []string {
	row := slices.Clone(xs.sampleRows[0])
	if !xs.isFirstRowDisplayed() {
		return row
	}
	for i, text := range xs.displayed.sampleRows[0] {
		if text != "" && i < len(row) {
			row[i] = text
		}
	}
	return row
}
