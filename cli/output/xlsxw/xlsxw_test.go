package xlsxw_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/gif"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/xlsxw"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

func TestRecordWriter(t *testing.T) {
	testCases := []struct {
		name     string
		handle   string
		tbl      string
		numRecs  int
		fixtPath string
	}{
		{
			name:     "actor_0",
			handle:   sakila.SL3,
			tbl:      sakila.TblActor,
			numRecs:  0,
			fixtPath: "testdata/actor_0_rows.xlsx",
		},
		{
			name:     "actor_3",
			handle:   sakila.SL3,
			tbl:      sakila.TblActor,
			numRecs:  3,
			fixtPath: "testdata/actor_3_rows.xlsx",
		},
		{
			name:     "tbl_types_3",
			handle:   testsrc.MiscDB,
			tbl:      testsrc.TblTypes,
			numRecs:  -1,
			fixtPath: "testdata/miscdb_tbl_types.xlsx",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			recMeta, recs := testh.RecordsFromTbl(t, tc.handle, tc.tbl)
			if tc.numRecs >= 0 {
				recs = recs[0:tc.numRecs]
			}

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.ExcelDatetimeFormat = xlsxw.OptDatetimeFormat.Default()
			pr.ExcelDateFormat = xlsxw.OptDateFormat.Default()
			pr.ExcelTimeFormat = xlsxw.OptTimeFormat.Default()
			w := xlsxw.NewRecordWriter(buf, pr)
			require.NoError(t, w.Open(ctx, recMeta))

			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))

			_ = tu.WriteTemp(t, fmt.Sprintf("*.%s.test.xlsx", tc.name), buf.Bytes(), false)

			want, err := os.ReadFile(tc.fixtPath)
			require.NoError(t, err)
			requireEqualXLSX(t, want, buf.Bytes())
		})
	}
}

func TestBytesEncodedAsBase64(t *testing.T) {
	ctx := context.Background()
	recMeta, recs := testh.RecordsFromTbl(t, testsrc.BlobDB, "blobs")

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	w := xlsxw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))

	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))

	xl, err := excelize.OpenReader(buf)
	require.NoError(t, err)
	cellStr, err := xl.GetCellValue(source.MonotableName, "B2")
	require.NoError(t, err)

	b, err := base64.StdEncoding.DecodeString(cellStr)
	require.NoError(t, err)

	require.Equal(t, fixt.GopherSize, len(b))

	gopher, err := gif.Decode(bytes.NewReader(b))
	require.NoError(t, err)
	size := gopher.Bounds().Size()
	require.Equal(t, image.Point{X: 64, Y: 64}, size)
}

func requireEqualXLSX(t *testing.T, data1, data2 []byte) {
	t.Helper()
	xl1, err := excelize.OpenReader(bytes.NewReader(data1))
	require.NoError(t, err)

	xl2, err := excelize.OpenReader(bytes.NewReader(data2))
	require.NoError(t, err)

	require.Equal(t, xl1.SheetCount, xl2.SheetCount)

	sheetNames1, sheetNames2 := xl1.GetSheetList(), xl2.GetSheetList()
	require.Equal(t, sheetNames1, sheetNames2)

	for _, sheetName := range sheetNames1 {
		rows1, err := xl1.GetRows(sheetName)
		require.NoError(t, err)

		rows2, err := xl2.GetRows(sheetName)
		require.NoError(t, err)

		require.Equal(t, len(rows1), len(rows2),
			"sheet {%s}: number of rows not equal", sheetName)

		for i := range rows1 {
			row1 := rows1[i]
			row2 := rows2[i]
			require.Equal(t, row1, row2, "sheet {%s}: row[%d} not equal", sheetName, i)
		}
	}
}

func readCellValue(t *testing.T, fpath, sheet, cell string) string {
	t.Helper()
	xl, err := excelize.OpenFile(fpath)
	require.NoError(t, err)

	val, err := xl.GetCellValue(sheet, cell)
	require.NoError(t, err)

	return val
}

// TestXLSXRoundtrip tests writing XLSX output from a query and then
// reading it back with "sq inspect". This verifies that XLSX files
// created by sq can be correctly detected and read.
func TestXLSXRoundtrip(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	// Create a temp file path for the XLSX output
	xlsxPath := filepath.Join(tu.TempDir(t), "actor_roundtrip.xlsx")

	// Step 1: Query .actor table and write to XLSX file using --output flag
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec(".actor", "--xlsx", "--output", xlsxPath))

	// Step 2: Add the XLSX file as a source
	tr2 := testrun.New(th.Context, t, nil).Hush()
	require.NoError(t, tr2.Exec("add", xlsxPath))

	// Step 3: Inspect the added source
	require.NoError(t, tr2.Reset().Exec("inspect", "--json"))

	// Verify we got expected output - should show xlsx driver and "data" table
	require.Equal(t, "xlsx", tr2.JQ(".driver"))
	require.Equal(t, "data", tr2.JQ(".tables[0].name"))
	require.Equal(t, float64(sakila.TblActorCount), tr2.JQ(".tables[0].row_count"))
}

func TestOptDatetimeFormats(t *testing.T) {
	const query = `SELECT
'1989-11-09T16:07:01Z'::timestamp AS date_time,
'1989-11-09T16:07:01Z'::date AS date_only,
('1989-11-09T16:07:01Z'::timestamp)::time AS time_only`

	th := testh.New(t)
	src := th.Source(sakila.Pg)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("config", "set", xlsxw.OptDatetimeFormat.Key(), "yy/mm/dd - hh:mm:ss"))
	tr = testrun.New(th.Context, t, tr)
	require.NoError(t, tr.Exec("config", "set", xlsxw.OptDateFormat.Key(), "yy/mmm/dd"))
	tr = testrun.New(th.Context, t, tr)
	require.NoError(t, tr.Exec("config", "set", xlsxw.OptTimeFormat.Key(), "h:mm am/pm"))

	tr = testrun.New(th.Context, t, tr)
	require.NoError(t, tr.Exec("sql", "--xlsx", query))

	fpath := tu.WriteTemp(t, "*.xlsx", tr.Out.Bytes(), true)

	gotDatetime := readCellValue(t, fpath, source.MonotableName, "A2")
	gotDate := readCellValue(t, fpath, source.MonotableName, "B2")
	gotTime := readCellValue(t, fpath, source.MonotableName, "C2")

	assert.Equal(t, "89/11/09 - 16:07:01", gotDatetime)
	assert.Equal(t, "89/Nov/09", gotDate)
	assert.Equal(t, "4:07 pm", gotTime)
}

// newWorkbookMeta returns the metadata for records with a column of each kind.
func newWorkbookMeta(kinds ...kind.Kind) record.Meta {
	recMeta := make(record.Meta, len(kinds))
	for i, knd := range kinds {
		recMeta[i] = record.NewFieldMeta(&record.ColumnTypeData{Name: knd.String(), Kind: knd}, knd.String())
	}
	return recMeta
}

func TestWorkbook(t *testing.T) {
	ctx := t.Context()
	pr := output.NewPrinting()
	pr.ExcelDatetimeFormat = "yyyy-mm-dd hh:mm"
	pr.ExcelDateFormat = "yyyy/mm/dd"
	pr.ExcelTimeFormat = "hh:mm"
	buf := &bytes.Buffer{}
	book := xlsxw.NewWorkbook(buf, pr)

	recMeta := newWorkbookMeta(kind.Datetime, kind.Date, kind.Time, kind.Decimal)
	tm := time.Date(2026, 12, 29, 13, 45, 0, 0, time.UTC)
	// Each decimal has the style for its number of places, which the last
	// worksheet shares with the first.
	sheets := []struct{ name, dec, decFmt string }{
		{"data", "1.5", "0.0"},
		{"data2", "1.125", "0.000"},
		{"data3", "2.5", "0.0"},
	}
	for _, sheet := range sheets {
		w := book.NewRecordWriter()
		require.NoError(t, w.Open(ctx, recMeta))
		rec := record.Record{tm, tm, tm, decimal.RequireFromString(sheet.dec)}
		require.NoError(t, w.WriteRecords(ctx, []record.Record{rec}))
		require.NoError(t, w.Close(ctx))
	}
	require.Zero(t, buf.Len(), "nothing should be written before Write")
	require.NoError(t, book.Write())
	size := buf.Len()
	require.NoError(t, book.Write())
	require.Equal(t, size, buf.Len(), "the workbook should be written once")

	xl, err := excelize.OpenReader(buf)
	require.NoError(t, err)
	require.Equal(t, []string{"data", "data2", "data3"}, xl.GetSheetList())
	require.Zero(t, xl.GetActiveSheetIndex())
	cellStyle := func(sheet, cell string) *excelize.Style {
		id, err := xl.GetCellStyle(sheet, cell)
		require.NoError(t, err)
		style, err := xl.GetStyle(id)
		require.NoError(t, err)
		return style
	}
	for _, sheet := range sheets {
		// GetRows formats the dates and times by their style.
		rows, err := xl.GetRows(sheet.name)
		require.NoError(t, err)
		require.Equal(t, [][]string{
			{"datetime", "date", "time", "decimal"},
			{"2026-12-29 13:45", "2026/12/29", "13:45", sheet.dec},
		}, rows, sheet.name)
		// The other styles don't change the text.
		for _, cell := range []string{"A1", "B1", "C1", "D1"} {
			font := cellStyle(sheet.name, cell).Font
			require.NotNil(t, font, "%s %s", sheet.name, cell)
			require.True(t, font.Bold, "%s %s", sheet.name, cell)
		}
		decFmt := cellStyle(sheet.name, "D2").CustomNumFmt
		require.NotNil(t, decFmt, sheet.name)
		require.Equal(t, sheet.decFmt, *decFmt, sheet.name)
		width, err := xl.GetColWidth(sheet.name, "D")
		require.NoError(t, err)
		require.InDelta(t, 20, width, 0.01, sheet.name)
	}
}

func TestWorkbook_Empty(t *testing.T) {
	buf := &bytes.Buffer{}
	book := xlsxw.NewWorkbook(buf, output.NewPrinting())
	_ = book.NewRecordWriter() // It's not opened, so it has no worksheet.
	require.NoError(t, book.Write())
	require.Zero(t, buf.Len())
}

// TestWorkbook_OpenFails verifies that a result that can't be opened, because it
// has more columns than a worksheet can, leaves no worksheet behind.
func TestWorkbook_OpenFails(t *testing.T) {
	ctx := t.Context()
	tooWide := newWorkbookMeta(slices.Repeat([]kind.Kind{kind.Int}, excelize.MaxColumns+1)...)

	buf := &bytes.Buffer{}
	book := xlsxw.NewWorkbook(buf, output.NewPrinting())
	require.Error(t, book.NewRecordWriter().Open(ctx, tooWide))
	require.NoError(t, book.Write())
	require.Zero(t, buf.Len())

	w := book.NewRecordWriter()
	require.NoError(t, w.Open(ctx, newWorkbookMeta(kind.Int)))
	require.NoError(t, w.Close(ctx))
	require.Error(t, book.NewRecordWriter().Open(ctx, tooWide))
	require.NoError(t, book.Write())
	xl, err := excelize.OpenReader(buf)
	require.NoError(t, err)
	require.Equal(t, []string{"data"}, xl.GetSheetList())
}

// TestRecordWriter_LongText verifies that a value too long for a cell is an error.
// The limit is 32,767 UTF-16 code units, and excelize cuts longer text silently.
func TestRecordWriter_LongText(t *testing.T) {
	const wantErr = "excel: column {val}: cell B3: text has %d characters, but Excel allows 32767"
	testCases := []struct {
		name string
		kind kind.Kind
		val  any
		// want is the cell's text, if it fits.
		want string
		// wantLen is the length in the error, if the value is too long.
		wantLen int
	}{
		{name: "text_fits", kind: kind.Text, val: strings.Repeat("x", 32767), want: strings.Repeat("x", 32767)},
		{name: "text_long", kind: kind.Text, val: strings.Repeat("x", 32768), wantLen: 32768},
		// It's more than 32,767 bytes, but not characters.
		{name: "two_byte_fits", kind: kind.Text, val: strings.Repeat("é", 32767), want: strings.Repeat("é", 32767)},
		{name: "two_byte_long", kind: kind.Text, val: strings.Repeat("é", 32768), wantLen: 32768},
		// Excel counts an emoji as two characters.
		{name: "emoji_fits", kind: kind.Text, val: strings.Repeat("😀", 16383), want: strings.Repeat("😀", 16383)},
		{name: "emoji_long", kind: kind.Text, val: strings.Repeat("😀", 16384), wantLen: 32768},
		// Bytes are written as base64, which has four characters for three bytes.
		{name: "bytes_fit", kind: kind.Bytes, val: make([]byte, 24573), want: strings.Repeat("A", 32764)},
		{name: "bytes_long", kind: kind.Bytes, val: make([]byte, 24576), wantLen: 32768},
		// A decimal is written as text if a float can't represent it.
		{
			name: "decimal_long", kind: kind.Decimal,
			val: decimal.RequireFromString(strings.Repeat("7", 32768)), wantLen: 32768,
		},
		{name: "time_text_long", kind: kind.Time, val: strings.Repeat("x", 32768), wantLen: 32768},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			recMeta := record.Meta{
				record.NewFieldMeta(&record.ColumnTypeData{Name: "id", Kind: kind.Int}, "id"),
				record.NewFieldMeta(&record.ColumnTypeData{Name: "val", Kind: tc.kind}, "val"),
			}
			buf := &bytes.Buffer{}
			w := xlsxw.NewRecordWriter(buf, output.NewPrinting())
			require.NoError(t, w.Open(ctx, recMeta))
			require.NoError(t, w.WriteRecords(ctx, []record.Record{{int64(1), nil}}))

			err := w.WriteRecords(ctx, []record.Record{{int64(2), tc.val}})
			if tc.wantLen > 0 {
				require.EqualError(t, err, fmt.Sprintf(wantErr, tc.wantLen))
				return
			}
			require.NoError(t, err)
			require.NoError(t, w.Close(ctx))
			xl, err := excelize.OpenReader(buf)
			require.NoError(t, err)
			got, err := xl.GetCellValue("data", "B3")
			require.NoError(t, err)
			require.True(t, tc.want == got, "the text should be unchanged, but has length %d", len(got))
		})
	}
}

// TestRecordWriter_LongColumnName verifies that a column name too long for a cell
// is an error, unless there's no header row. The error doesn't repeat the name.
func TestRecordWriter_LongColumnName(t *testing.T) {
	name := strings.Repeat("x", 32768)
	recMeta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: name, Kind: kind.Int}, name)}

	pr := output.NewPrinting()
	pr.ShowHeader = true
	require.EqualError(t, xlsxw.NewRecordWriter(&bytes.Buffer{}, pr).Open(t.Context(), recMeta),
		"excel: cell A1: column name: text has 32768 characters, but Excel allows 32767")

	pr.ShowHeader = false
	require.NoError(t, xlsxw.NewRecordWriter(&bytes.Buffer{}, pr).Open(t.Context(), recMeta))
}

// TestRecordWriter_LongText_Row verifies that the row of a value that's too long
// isn't in the worksheet. Its other values would look as if they were the whole row.
func TestRecordWriter_LongText_Row(t *testing.T) {
	ctx := t.Context()
	long := strings.Repeat("x", 32768)
	buf := &bytes.Buffer{}
	book := xlsxw.NewWorkbook(buf, output.NewPrinting())
	w := book.NewRecordWriter()
	require.NoError(t, w.Open(ctx, newWorkbookMeta(kind.Int, kind.Text, kind.Bool)))
	require.Error(t, w.WriteRecords(ctx, []record.Record{
		{int64(1), "a", true},
		{int64(2), long, true},
		{int64(3), "c", true},
	}))
	require.NoError(t, w.Close(ctx))
	require.NoError(t, book.Write())

	xl, err := excelize.OpenReader(buf)
	require.NoError(t, err)
	rows, err := xl.GetRows("data")
	require.NoError(t, err)
	require.Equal(t, [][]string{{"int", "text", "bool"}, {"1", "a", "TRUE"}}, rows)
}

// TestRecordWriter_LongText_LongName verifies that the error doesn't have all of a
// long column name. For example, SQLite names an unaliased column after its
// expression, which can be the value itself.
func TestRecordWriter_LongText_LongName(t *testing.T) {
	ctx := t.Context()
	long := strings.Repeat("x", 32768)
	pr := output.NewPrinting()
	pr.ShowHeader = false
	w := xlsxw.NewRecordWriter(&bytes.Buffer{}, pr)
	recMeta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: long, Kind: kind.Text}, long)}
	require.NoError(t, w.Open(ctx, recMeta))
	err := w.WriteRecords(ctx, []record.Record{{long}})
	require.ErrorContains(t, err, "cell A1: text has 32768 characters, but Excel allows 32767")
	require.ErrorContains(t, err, "column {xxxxxxxx")
	require.Less(t, len(err.Error()), 200)
}

// TestRecordWriter_Time verifies that a cell has the value of a time with
// fractional seconds, and that sq reads the same time from the cell.
func TestRecordWriter_Time(t *testing.T) {
	testCases := []struct {
		in    string
		nanos float64 // The value in the cell, as nanoseconds since midnight.
		want  string  // What sq reads, which is in milliseconds at most.
	}{
		{"00:00:00", 0, "00:00:00"},
		{"00:00:00.001", 1e6, "00:00:00.001"},
		{"13:14:15", 47655e9, "13:14:15"},
		{"13:14:15.5", 47655.5e9, "13:14:15.5"},
		{"13:14:15.123456789", 47655.123456e9, "13:14:15.123"},
		{"23:59:59.9", 86399.9e9, "23:59:59.9"},
		{"23:59:59.9994", 86399.9994e9, "23:59:59.999"},
		{"23:59:59.9995", 86399.999e9, "23:59:59.999"},
		{"23:59:59.999999999", 86399.999e9, "23:59:59.999"},
	}

	ctx := t.Context()
	recMeta := testh.NewRecordMeta([]string{"text", "time"}, []kind.Kind{kind.Time, kind.Time})
	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.ExcelTimeFormat = xlsxw.OptTimeFormat.Default()
	w := xlsxw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	for _, tc := range testCases {
		tm, err := time.Parse(time.TimeOnly, tc.in)
		require.NoError(t, err)
		require.NoError(t, w.WriteRecords(ctx, []record.Record{{tc.in, tm}}))
	}
	require.NoError(t, w.Close(ctx))

	path := filepath.Join(tu.TempDir(t), "times.xlsx")
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
	xl, err := excelize.OpenFile(path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, xl.Close()) })
	rows, err := xl.GetRows("data", excelize.Options{RawCellValue: true})
	require.NoError(t, err)

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", path, "--handle=@times"))
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", "@times.data"))
	got := tr.BindCSV()

	for i, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			for _, cell := range rows[i+1] {
				f, err := strconv.ParseFloat(cell, 64)
				require.NoError(t, err)
				require.InDelta(t, tc.nanos, f*86400e9, 1)
			}
			require.Equal(t, []string{tc.want, tc.want}, got[i+1])
		})
	}
}
