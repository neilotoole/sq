package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
)

// variantsDir holds the Excel format variants used by the format-detection
// tests (TestOpenFileFormats, TestDetectXLSX).
const variantsDir = dstDir + "/file_formats"

// variantFiles are the Excel-saved workbooks that trimVariants rewrites. Each
// carries a different workbook content type (or, for Strict OOXML, different
// namespaces). sq doesn't support the .xls and .xlsb files in variantsDir, so
// they are left alone.
var variantFiles = []string{
	"sakila.xlsx",
	"sakila.xlam",
	"sakila.xlsm",
	"sakila.xltm",
	"sakila.xltx",
	"sakila.strict_openxml.xlsx",
}

// variantSheet is the only sheet the variants keep.
const variantSheet = "actor"

// trimVariants rewrites each of variantFiles so that it contains only the
// variantSheet sheet, holding the faithful data from db. Everything else
// Excel wrote (content types, namespaces, theme, styles, docProps, and the
// sheet's own layout) is kept, so the files still exercise the formats Excel
// produces. It is idempotent: running it on already-trimmed files rewrites the
// sheet data and changes nothing else.
func trimVariants(ctx context.Context, db *sql.DB) error {
	cols, rows, err := readTable(ctx, db, variantSheet)
	if err != nil {
		return err
	}
	sst, sheetData, err := encodeSheet(cols, rows)
	if err != nil {
		return err
	}

	for _, name := range variantFiles {
		fp := filepath.Join(variantsDir, name)
		if err = trimVariant(fp, len(cols), len(rows), sst, sheetData); err != nil {
			return errz.Wrapf(err, "%s", fp)
		}
		fmt.Fprintf(os.Stdout, "wrote %s (%s sheet only)\n", fp, variantSheet)
	}
	return nil
}

// readTable returns the columns and all rows of table, in rowid order.
func readTable(ctx context.Context, db *sql.DB, table string) ([]column, [][]sql.NullString, error) {
	cols, err := tableColumns(ctx, db, table)
	if err != nil {
		return nil, nil, err
	}
	colNames := make([]string, len(cols))
	for j, c := range cols {
		colNames[j] = c.name
	}
	// table + column names are hardcoded fixture identifiers, not user input.
	query := "SELECT " + strings.Join(colNames, ", ") + //nolint:gosec // G202: hardcoded
		" FROM " + table + " ORDER BY rowid"
	dataRows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, nil, errz.Err(err)
	}
	defer dataRows.Close()

	var rows [][]sql.NullString
	for dataRows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for j := range vals {
			ptrs[j] = &vals[j]
		}
		if err = dataRows.Scan(ptrs...); err != nil {
			return nil, nil, errz.Err(err)
		}
		rows = append(rows, vals)
	}
	if err = dataRows.Err(); err != nil {
		return nil, nil, errz.Err(err)
	}
	return cols, rows, errz.Err(dataRows.Close())
}

// encodeSheet returns the shared strings (in order of first use, as Excel
// writes them) and the <row> elements for a sheet holding a header row
// followed by rows. The cell encoding matches writeCell. The <row> elements
// contain a "{{ROWATTRS}}" placeholder for the attributes copied from the
// Excel-written sheet.
func encodeSheet(cols []column, rows [][]sql.NullString) (sst []string, sheetData string, err error) {
	sstIdx := map[string]int{}
	strCell := func(ref, s string) string {
		idx, ok := sstIdx[s]
		if !ok {
			idx = len(sst)
			sstIdx[s] = idx
			sst = append(sst, s)
		}
		return `<c r="` + ref + `" t="s"><v>` + strconv.Itoa(idx) + `</v></c>`
	}

	var sb strings.Builder
	writeRow := func(rowNum int, cells []string) {
		sb.WriteString(`<row r="`)
		sb.WriteString(strconv.Itoa(rowNum))
		sb.WriteString(`"{{ROWATTRS}}>`)
		for _, c := range cells {
			sb.WriteString(c)
		}
		sb.WriteString(`</row>`)
	}

	cells := make([]string, 0, len(cols))
	for j, c := range cols {
		ref, _ := excelize.CoordinatesToCellName(j+1, 1)
		cells = append(cells, strCell(ref, c.name))
	}
	writeRow(1, cells)

	for i, row := range rows {
		rowNum := i + 2
		cells = cells[:0]
		for j, c := range cols {
			if !row[j].Valid {
				continue // NULL: omit the cell
			}
			v := row[j].String
			ref, _ := excelize.CoordinatesToCellName(j+1, rowNum)
			switch {
			case c.timestamp:
				cells = append(cells, strCell(ref, isoDatetime(v)))
			case c.decimal:
				n, perr := strconv.ParseFloat(v, 64)
				if perr != nil {
					return nil, "", errz.Wrapf(perr, "%s: parse decimal %q", c.name, v)
				}
				cells = append(cells, `<c r="`+ref+`"><v>`+strconv.FormatFloat(n, 'f', -1, 64)+`</v></c>`)
			case c.numeric:
				n, perr := strconv.ParseInt(v, 10, 64)
				if perr != nil {
					return nil, "", errz.Wrapf(perr, "%s: parse int %q", c.name, v)
				}
				cells = append(cells, `<c r="`+ref+`"><v>`+strconv.FormatInt(n, 10)+`</v></c>`)
			default:
				cells = append(cells, strCell(ref, v))
			}
		}
		writeRow(rowNum, cells)
	}
	return sst, sb.String(), nil
}

var (
	reSheetElem    = regexp.MustCompile(`<sheet [^>]*/>`)
	reSheets       = regexp.MustCompile(`(?s)<sheets>.*?</sheets>`)
	reActiveTab    = regexp.MustCompile(`activeTab="\d+"`)
	reDefinedRange = regexp.MustCompile(`>` + variantSheet + `!\$A\$2:\$[A-Z]+\$\d+<`)
	reRelElem      = regexp.MustCompile(`<Relationship [^>]*/>`)
	reOverrideElem = regexp.MustCompile(`<Override [^>]*/>`)
	reSstRoot      = regexp.MustCompile(`(?s)<sst [^>]*>.*</sst>`)
	reSstCounts    = regexp.MustCompile(`\s(count|uniqueCount)="\d+"`)
	reDimension    = regexp.MustCompile(`<dimension ref="[^"]*"/>`)
	reFirstRow     = regexp.MustCompile(`<row r="1"([^>]*)>`)
	reSpans        = regexp.MustCompile(`spans="[^"]*"`)
	reSheetData    = regexp.MustCompile(`(?s)<sheetData>.*</sheetData>`)
	reWorksheetCnt = regexp.MustCompile(
		`(<vt:lpstr>Worksheets</vt:lpstr></vt:variant><vt:variant><vt:i4>)\d+(</vt:i4>)`,
	)
	reTitles = regexp.MustCompile(
		`(?s)<TitlesOfParts><vt:vector size="\d+" baseType="lpstr">(.*?)</vt:vector></TitlesOfParts>`,
	)
	reLpstr = regexp.MustCompile(`<vt:lpstr>([^<]*)</vt:lpstr>`)
)

// attr returns the value of attribute name in the XML element elem, or empty
// string if absent.
func attr(elem, name string) string {
	m := regexp.MustCompile(`\s` + regexp.QuoteMeta(name) + `="([^"]*)"`).FindStringSubmatch(elem)
	if m == nil {
		return ""
	}
	return m[1]
}

// replaceOnce replaces the single match of re in s with repl, failing if re
// doesn't match exactly once. Unlike regexp.ReplaceAllString, repl is literal.
func replaceOnce(s string, re *regexp.Regexp, repl, what string) (string, error) {
	locs := re.FindAllStringIndex(s, -1)
	if len(locs) != 1 {
		return "", errz.Errorf("%s: want 1 match of %s, got %d", what, re, len(locs))
	}
	return s[:locs[0][0]] + repl + s[locs[0][1]:], nil
}

// trimVariant rewrites the Excel package at fp in place. See trimVariants.
func trimVariant(fp string, numCols, numRows int, sst []string, sheetData string) error {
	data, err := os.ReadFile(fp)
	if err != nil {
		return errz.Err(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return errz.Err(err)
	}
	parts := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, oerr := f.Open()
		if oerr != nil {
			return errz.Wrap(oerr, f.Name)
		}
		var buf bytes.Buffer
		_, oerr = buf.ReadFrom(rc)
		_ = rc.Close()
		if oerr != nil {
			return errz.Wrap(oerr, f.Name)
		}
		parts[f.Name] = buf.String()
	}

	// workbook.xml: keep only the sheet's <sheet> element.
	const wbPart = "xl/workbook.xml"
	wb := parts[wbPart]
	var keepSheet, sheetRID string
	dropNames := map[string]bool{}
	for _, el := range reSheetElem.FindAllString(wb, -1) {
		if attr(el, "name") == variantSheet {
			keepSheet, sheetRID = el, attr(el, "r:id")
		} else {
			dropNames[xmlUnescape(attr(el, "name"))] = true
		}
	}
	if keepSheet == "" || sheetRID == "" {
		return errz.Errorf("%s: no %q sheet", wbPart, variantSheet)
	}
	if wb, err = replaceOnce(wb, reSheets, "<sheets>"+keepSheet+"</sheets>", wbPart); err != nil {
		return err
	}
	wb = reActiveTab.ReplaceAllLiteralString(wb, `activeTab="0"`)
	// The last cell of the header plus data rows: "D201" for the sheet's
	// dimension, "$D$201" for the defined name.
	lastCell, _ := excelize.CoordinatesToCellName(numCols, numRows+1)
	lastCellAbs, _ := excelize.CoordinatesToCellName(numCols, numRows+1, true)
	// The sheet's defined name (Excel's name for the imported data range)
	// covers the data rows, so it must track the row count.
	wb = reDefinedRange.ReplaceAllLiteralString(wb, ">"+variantSheet+"!$A$2:"+lastCellAbs+"<")
	parts[wbPart] = wb

	// workbook.xml.rels: find the sheet's part; drop the other worksheets.
	const relsPart = "xl/_rels/workbook.xml.rels"
	var sheetPart string
	parts[relsPart] = reRelElem.ReplaceAllStringFunc(parts[relsPart], func(el string) string {
		if attr(el, "Id") == sheetRID {
			sheetPart = "xl/" + strings.TrimPrefix(attr(el, "Target"), "/xl/")
			return el
		}
		if strings.HasSuffix(attr(el, "Type"), "/worksheet") {
			return ""
		}
		return el
	})
	if sheetPart == "" {
		return errz.Errorf("%s: no relationship %q", relsPart, sheetRID)
	}
	sheetRelsPart := "xl/worksheets/_rels/" + filepath.Base(sheetPart) + ".rels"
	isDropped := func(name string) bool {
		return strings.HasPrefix(name, "xl/worksheets/") && name != sheetPart && name != sheetRelsPart
	}

	// [Content_Types].xml: drop the overrides for the dropped worksheets.
	const ctPart = "[Content_Types].xml"
	parts[ctPart] = reOverrideElem.ReplaceAllStringFunc(parts[ctPart], func(el string) string {
		if isDropped(strings.TrimPrefix(attr(el, "PartName"), "/")) {
			return ""
		}
		return el
	})

	// docProps/app.xml: one worksheet; drop the dropped sheets' titles.
	const appPart = "docProps/app.xml"
	app := reWorksheetCnt.ReplaceAllString(parts[appPart], "${1}1${2}")
	m := reTitles.FindStringSubmatch(app)
	if m == nil {
		return errz.Errorf("%s: no TitlesOfParts", appPart)
	}
	var titles []string
	for _, t := range reLpstr.FindAllStringSubmatch(m[1], -1) {
		if !dropNames[xmlUnescape(t[1])] {
			titles = append(titles, t[0])
		}
	}
	newTitles := `<TitlesOfParts><vt:vector size="` + strconv.Itoa(len(titles)) + `" baseType="lpstr">` +
		strings.Join(titles, "") + `</vt:vector></TitlesOfParts>`
	if parts[appPart], err = replaceOnce(app, reTitles, newTitles, appPart); err != nil {
		return err
	}

	// sharedStrings.xml: only the sheet's strings.
	const sstPart = "xl/sharedStrings.xml"
	sstXML := parts[sstPart]
	root := regexp.MustCompile(`<sst [^>]*>`).FindString(sstXML)
	if root == "" {
		return errz.Errorf("%s: no <sst> element", sstPart)
	}
	root = reSstCounts.ReplaceAllString(root, "")
	root = strings.TrimSuffix(root, ">") + fmt.Sprintf(` count="%d" uniqueCount="%d">`, countStrCells(sheetData), len(sst))
	var sb strings.Builder
	sb.WriteString(root)
	for _, s := range sst {
		sb.WriteString("<si>")
		if strings.TrimSpace(s) != s {
			sb.WriteString(`<t xml:space="preserve">`)
		} else {
			sb.WriteString("<t>")
		}
		sb.WriteString(xmlEscape(s))
		sb.WriteString("</t></si>")
	}
	sb.WriteString("</sst>")
	if parts[sstPart], err = replaceOnce(sstXML, reSstRoot, sb.String(), sstPart); err != nil {
		return err
	}

	// The worksheet: new dimension and sheet data, with Excel's row attributes.
	sheet, ok := parts[sheetPart]
	if !ok {
		return errz.Errorf("missing part %s", sheetPart)
	}
	m = reFirstRow.FindStringSubmatch(sheet)
	if m == nil {
		return errz.Errorf("%s: no first row", sheetPart)
	}
	rowAttrs := reSpans.ReplaceAllLiteralString(m[1], `spans="1:`+strconv.Itoa(numCols)+`"`)
	if sheet, err = replaceOnce(sheet, reDimension, `<dimension ref="A1:`+lastCell+`"/>`, sheetPart); err != nil {
		return err
	}
	newData := "<sheetData>" + strings.ReplaceAll(sheetData, "{{ROWATTRS}}", rowAttrs) + "</sheetData>"
	if sheet, err = replaceOnce(sheet, reSheetData, newData, sheetPart); err != nil {
		return err
	}
	parts[sheetPart] = sheet

	// Write the package back, keeping Excel's entry order and timestamps.
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		if isDropped(f.Name) {
			continue
		}
		w, werr := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Deflate, Modified: f.Modified})
		if werr != nil {
			return errz.Wrap(werr, f.Name)
		}
		if _, werr = w.Write([]byte(parts[f.Name])); werr != nil {
			return errz.Wrap(werr, f.Name)
		}
	}
	if err = zw.Close(); err != nil {
		return errz.Err(err)
	}
	// fp is also the input, so replace it atomically: a failed write must not
	// leave a truncated workbook that the next run can't read.
	return ioz.WriteFileAtomic(fp, out.Bytes(), 0o644)
}

// countStrCells returns the number of shared-string cells in sheetData, which
// is what the count attribute of <sst> records.
func countStrCells(sheetData string) int {
	return strings.Count(sheetData, `t="s"`)
}

func xmlEscape(s string) string {
	var sb strings.Builder
	_ = xml.EscapeText(&sb, []byte(s))
	return sb.String()
}

func xmlUnescape(s string) string {
	var v string
	if err := xml.Unmarshal([]byte("<x>"+s+"</x>"), &v); err != nil {
		return s
	}
	return v
}
