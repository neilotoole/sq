package xlsxw_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/xlsxw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
)

// writeTexts returns an XLSX file with each of texts in its own row, and no header.
func writeTexts(t *testing.T, texts ...string) []byte {
	t.Helper()
	pr := output.NewPrinting()
	pr.ShowHeader = false
	buf := &bytes.Buffer{}
	w := xlsxw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(t.Context(), newWorkbookMeta(kind.Text)))
	for _, text := range texts {
		require.NoError(t, w.WriteRecords(t.Context(), []record.Record{{text}}))
	}
	require.NoError(t, w.Close(t.Context()))
	return buf.Bytes()
}

// readTexts returns the text of each row of the file that writeTexts returned.
func readTexts(t *testing.T, data []byte, n int) []string {
	t.Helper()
	xl, err := excelize.OpenReader(bytes.NewReader(data))
	require.NoError(t, err)
	defer func() { require.NoError(t, xl.Close()) }()
	got := make([]string, n)
	for i := range got {
		got[i], err = xl.GetCellValue("data", "A"+strconv.Itoa(i+1))
		require.NoError(t, err)
	}
	return got
}

// storedTexts returns the shared strings in the file, as they are in its XML.
func storedTexts(t *testing.T, data []byte) []string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	f, err := zr.Open("xl/sharedStrings.xml")
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	b, err := io.ReadAll(f)
	require.NoError(t, err)
	var sst struct {
		Texts []string `xml:"si>t"`
	}
	require.NoError(t, xml.Unmarshal(b, &sst))
	return sst.Texts
}

// TestRecordWriter_Escape verifies that text is unchanged when it's read back, even
// if it has characters that XML can't have, or looks like Excel's escape for one.
func TestRecordWriter_Escape(t *testing.T) {
	testCases := []struct {
		name string
		text string
		// stored is the text in the file's XML.
		stored string
	}{
		{"plain", "abc", "abc"},
		{"xml", `<a b="c">&amp;`, `<a b="c">&amp;`},
		{"whitespace", " a\tb\nc\rd ", " a\tb\nc\rd "},
		{"control", "a\x01b", "a_x0001_b"},
		{"nul", "a\x00", "a_x0000_"},
		{"only_control", "\x1f", "_x001F_"},
		{"not_xml", "a\ufffe\uffff", "a_xFFFE__xFFFF_"},
		{"like_escape", "_x0041_", "_x005F_x0041_"},
		{"like_escape_lowercase", "a_x00e9_b", "a_x005F_x00e9_b"},
		{"like_escape_of_underscore", "_x005F_", "_x005F_x005F_"},
		{"like_escaped_escape", "_x005F_x0041_", "_x005F_x005F_x005F_x0041_"},
		{"two_underscores", "__x0041_", "__x005F_x0041_"},
		// The underscore in the middle belongs to both.
		{"like_escapes_overlap", "_x0041_x0042_", "_x005F_x0041_x005F_x0042_"},
		// The escape's underscore would complete the text before it.
		{"like_escape_then_control", "_x0041\x01", "_x005F_x0041_x0001_"},
		{"control_then_like_escape", "\x01x0041_", "_x0001_x0041_"},
		{"not_like_escape", "my_xface _x004 _x00410_ x0041_ _X0041_", "my_xface _x004 _x00410_ x0041_ _X0041_"},
		{"ends_early", "_x0041", "_x0041"},
		{"non_ascii", "é_x0041_😀\x02", "é_x005F_x0041_😀_x0002_"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			data := writeTexts(t, tc.text)
			require.Equal(t, []string{tc.stored}, storedTexts(t, data))
			require.Equal(t, []string{tc.text}, readTexts(t, data, 1))

			// Decode what's stored as the format says, apart from excelize's code.
			got := regexp.MustCompile("_x([0-9A-Fa-f]{4})_").ReplaceAllStringFunc(tc.stored, func(s string) string {
				r, err := strconv.ParseUint(s[2:6], 16, 16)
				require.NoError(t, err)
				return string(rune(r))
			})
			require.Equal(t, tc.text, got)
		})
	}

	// Equal strings are stored once. excelize's key for one string must not be
	// another's text, or the other's cell would have the wrong text.
	t.Run("together", func(t *testing.T) {
		var texts []string
		for range 2 {
			for _, tc := range testCases {
				texts = append(texts, tc.text)
			}
			texts = append(texts, "_x005F_x005F_x005F_x0041_")
		}
		data := writeTexts(t, texts...)
		require.Equal(t, texts, readTexts(t, data, len(texts)))
		require.Len(t, storedTexts(t, data), len(texts)/2)
	})
}

// TestRecordWriter_Escape_InvalidUTF8 verifies that each byte that isn't valid UTF-8,
// which XML can't have, becomes U+FFFD, including the one that stands for an x while
// the file is in memory.
func TestRecordWriter_Escape_InvalidUTF8(t *testing.T) {
	texts := []string{"a\xff\xfeb", "_\xff0041_", "_x0041_"}
	require.Equal(t, []string{"a\ufffd\ufffdb", "_\ufffd0041_", "_x0041_"},
		readTexts(t, writeTexts(t, texts...), len(texts)))
}

// TestRecordWriter_Escape_NoText verifies that a file without any text can be written.
func TestRecordWriter_Escape_NoText(t *testing.T) {
	pr := output.NewPrinting()
	pr.ShowHeader = false
	buf := &bytes.Buffer{}
	w := xlsxw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(t.Context(), newWorkbookMeta(kind.Int)))
	require.NoError(t, w.WriteRecords(t.Context(), []record.Record{{int64(7)}}))
	require.NoError(t, w.Close(t.Context()))
	require.Equal(t, []string{"7"}, readTexts(t, buf.Bytes(), 1))
}

// TestRecordWriter_Escape_ColumnName verifies that a column name is escaped too. But
// a NUL is replaced, because sq couldn't read the file: SQLite, which it's ingested
// into, can't have a column with a NUL in its name.
func TestRecordWriter_Escape_ColumnName(t *testing.T) {
	const name = "a\x01_x0041_\x00b"
	pr := output.NewPrinting()
	pr.ShowHeader = true
	buf := &bytes.Buffer{}
	w := xlsxw.NewRecordWriter(buf, pr)
	recMeta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: name, Kind: kind.Text}, name)}
	require.NoError(t, w.Open(t.Context(), recMeta))
	require.NoError(t, w.Close(t.Context()))
	require.Equal(t, []string{"a\x01_x0041_\ufffdb"}, readTexts(t, buf.Bytes(), 1))
}

// TestRecordWriter_Escape_LongText verifies that escapes don't count toward the limit
// for a cell's text, even though they make it longer in the file.
func TestRecordWriter_Escape_LongText(t *testing.T) {
	text := strings.Repeat("\x1b_x0041_", 4095) + strings.Repeat("x", 7)
	require.Len(t, text, 32767)
	require.True(t, text == readTexts(t, writeTexts(t, text), 1)[0], "the text should be unchanged")

	w := xlsxw.NewRecordWriter(&bytes.Buffer{}, output.NewPrinting())
	require.NoError(t, w.Open(t.Context(), newWorkbookMeta(kind.Text)))
	require.EqualError(t, w.WriteRecords(t.Context(), []record.Record{{text + "x"}}),
		"excel: column {text}: cell A2: text has 32768 characters, but Excel allows 32767")
}

// TestWorkbook_Escape verifies that text is escaped once if there are several
// worksheets, which share their strings. Each has text that the others have, and some
// of its own.
func TestWorkbook_Escape(t *testing.T) {
	shared := []string{"_x0041_", "a\x01b", "_x005F_x0041_"}
	sheets := []struct{ name, own string }{
		{"data", "_x0061_"},
		{"data2", "_x0062_\x02"},
		{"data3", "_x0063_\x03"},
	}
	buf := &bytes.Buffer{}
	book := xlsxw.NewWorkbook(buf, output.NewPrinting())
	for _, sheet := range sheets {
		w := book.NewRecordWriter()
		require.NoError(t, w.Open(t.Context(), newWorkbookMeta(kind.Text)))
		for _, text := range append([]string{sheet.own}, shared...) {
			require.NoError(t, w.WriteRecords(t.Context(), []record.Record{{text}}))
		}
		require.NoError(t, w.Close(t.Context()))
	}
	require.NoError(t, book.Write())

	xl, err := excelize.OpenReader(buf)
	require.NoError(t, err)
	defer func() { require.NoError(t, xl.Close()) }()
	for _, sheet := range sheets {
		rows, err := xl.GetRows(sheet.name)
		require.NoError(t, err)
		require.Equal(t, [][]string{{"text"}, {sheet.own}, {shared[0]}, {shared[1]}, {shared[2]}}, rows, sheet.name)
	}
}
