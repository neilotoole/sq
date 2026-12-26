package xlsx

import (
	"regexp"
	"strings"

	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// numFmtGeneral is the ID of Excel's General number format, which shows a
// number without rounding it or adding symbols.
const numFmtGeneral = 0

// Number formats that show the whole value of a date or time cell, in a layout
// that kind.Detector recognizes. Excel's own short date format, by contrast,
// has a two-digit year.
const (
	isoDateFmt     = "yyyy-mm-dd"
	isoTimeFmt     = "hh:mm:ss"
	isoDatetimeFmt = "yyyy-mm-dd hh:mm:ss"
)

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

		newID := numFmtGeneral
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

// isBuiltinNumberFmt returns true if id is a built-in format for numbers.
func isBuiltinNumberFmt(id int) bool {
	return (id >= 1 && id <= 13) || (id >= 37 && id <= 44) || id == 48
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

// loadHeaderText sets xs.headerText. It must be called before useCellValues.
func (xs *xSheet) loadHeaderText() error {
	rows, err := xs.file.Rows(xs.name)
	if err != nil {
		return errw(err)
	}

	for rows.Next() {
		cells, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			return errw(err)
		}
		if strings.Join(cells, "") != "" {
			xs.headerText = cells
			break
		}
	}

	return errz.Wrap(rows.Close(), "excel: sheet iterator")
}
