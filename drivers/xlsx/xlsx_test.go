package xlsx_test

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"
	"golang.org/x/exp/maps"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

var sakilaSheets = []string{
	"actor",
	"address",
	"category",
	"city",
	"country",
	"customer",
	"film",
	"film_actor",
	"film_category",
	"film_text",
	"inventory",
	"language",
	"payment",
	"rental",
	"staff",
	"store",
}

func TestSakilaInspectSource(t *testing.T) {
	t.Parallel()
	tu.SkipShort(t, true)

	th := testh.New(t)
	src := th.Source(sakila.XLSX)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

	err := tr.Exec("inspect", "--json", src.Handle)
	require.NoError(t, err)
}

func TestSakilaInspectSheets(t *testing.T) {
	t.Parallel()
	tu.SkipShort(t, true)

	for _, sheet := range sakilaSheets {
		t.Run(sheet, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(sakila.XLSX)

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

			err := tr.Exec("inspect", "--json", src.Handle+"."+sheet)
			require.NoError(t, err)
		})
	}
}

func BenchmarkInspectSheets(b *testing.B) {
	tu.SkipShort(b, true)

	for _, sheet := range sakilaSheets {
		b.Run(sheet, func(b *testing.B) {
			for n := 0; n < b.N; n++ {
				th := testh.New(b)
				src := th.Source(sakila.XLSX)

				tr := testrun.New(th.Context, b, nil).Hush().Add(*src)

				err := tr.Exec("inspect", "--json", src.Handle+"."+sheet)
				if err != nil {
					b.Error(err)
				}
			}
		})
	}
}

func TestSakila_query_cmd(t *testing.T) {
	t.Parallel()
	tu.SkipShort(t, true)

	for _, sheet := range sakilaSheets {
		t.Run(sheet, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(sakila.XLSX)

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

			err := tr.Exec("--jsonl", "."+sheet)
			require.NoError(t, err)
			t.Log("\n", tr.Out.String())
		})
	}
}

// TestOpenFileFormats verifies that each Excel format variant in
// testdata/file_formats opens, and that its actor sheet holds the same data
// as the canonical sakila.xlsx fixture. The variants are trimmed to the actor
// sheet by genxlsx; see testdata/README.md.
func TestOpenFileFormats(t *testing.T) {
	t.Parallel()
	tu.SkipShort(t, true)

	const actorQuery = "SELECT * FROM actor ORDER BY actor_id"

	th := testh.New(t)
	wantSink, err := th.QuerySQL(th.Source(sakila.XLSX), nil, actorQuery)
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(wantSink.Recs))
	require.Equal(t, record.Record{
		int64(1), "PENELOPE", "GUINESS",
		time.Date(2006, time.February, 15, 4, 34, 33, 0, time.UTC),
	}, wantSink.Recs[0])

	testCases := []struct {
		filename string
		wantErr  bool
	}{
		{"sakila.xlsx", false},
		{"sakila.xlam", false},
		{"sakila.xlsm", false},
		{"sakila.xltm", false},
		{"sakila.xltx", false},
		{"sakila.strict_openxml.xlsx", false},

		// .xls and .xlsb aren't supported. Perhaps one day we'll incorporate
		// support via a library such as https://github.com/extrame/xls.
		{"sakila.xls", true},
		{"sakila.xlsb", true},
	}

	for _, tc := range testCases {
		t.Run(tc.filename, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Add(&source.Source{
				Handle:   "@excel",
				Location: location.Parse(drivertype.XLSX, filepath.Join("testdata", "file_formats", tc.filename)),
			})

			grip, err := th.Grips().Open(th.Context, src, driver.ModeReadWrite)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			err = db.PingContext(th.Context)
			require.NoError(t, err)

			sink, err := th.QuerySQL(src, nil, actorQuery)

			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCols(), sink.RecMeta.MungedNames())
			require.Equal(t, sakila.TblActorColKinds(), sink.RecMeta.Kinds())
			require.Equal(t, wantSink.Recs, sink.Recs)
		})
	}
}

// TestFileFormatsContentType verifies that each Excel format variant in
// testdata/file_formats still declares the workbook content type (and, for
// Strict OOXML, the namespace) of its format. Without this, regenerating the
// variants as plain .xlsx would go unnoticed: sq opens them all the same way.
func TestFileFormatsContentType(t *testing.T) {
	t.Parallel()

	const (
		transitionalNS = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
		strictNS       = `xmlns="http://purl.oclc.org/ooxml/spreadsheetml/main"`
	)

	testCases := []struct {
		filename        string
		wantContentType string
		wantNamespace   string
	}{
		{
			"sakila.xlsx",
			"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml",
			transitionalNS,
		},
		{
			"sakila.xlam",
			"application/vnd.ms-excel.addin.macroEnabled.main+xml",
			transitionalNS,
		},
		{
			"sakila.xlsm",
			"application/vnd.ms-excel.sheet.macroEnabled.main+xml",
			transitionalNS,
		},
		{
			"sakila.xltm",
			"application/vnd.ms-excel.template.macroEnabled.main+xml",
			transitionalNS,
		},
		{
			"sakila.xltx",
			"application/vnd.openxmlformats-officedocument.spreadsheetml.template.main+xml",
			transitionalNS,
		},
		{
			"sakila.strict_openxml.xlsx",
			"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml",
			strictNS,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.filename, func(t *testing.T) {
			t.Parallel()

			zr, err := zip.OpenReader(filepath.Join("testdata", "file_formats", tc.filename))
			require.NoError(t, err)
			t.Cleanup(func() { _ = zr.Close() })

			readPart := func(name string) string {
				b, err := fs.ReadFile(zr, name)
				require.NoError(t, err)
				return string(b)
			}

			wantOverride := `<Override PartName="/xl/workbook.xml" ContentType="` + tc.wantContentType + `"/>`
			require.Contains(t, readPart("[Content_Types].xml"), wantOverride)
			require.Contains(t, readPart("xl/workbook.xml"), tc.wantNamespace)
		})
	}
}

func TestSakila_query(t *testing.T) {
	t.Parallel()
	tu.SkipShort(t, true)

	testCases := []struct {
		sheet     string
		wantCols  []string
		wantCount int
		wantKinds []kind.Kind
		wantRec0  record.Record
	}{
		{
			sheet:     sakila.TblActor,
			wantCols:  sakila.TblActorCols(),
			wantCount: sakila.TblActorCount,
			wantKinds: sakila.TblActorColKinds(),
			wantRec0: record.Record{
				int64(1), "PENELOPE", "GUINESS",
				time.Date(2006, time.February, 15, 4, 34, 33, 0, time.UTC),
			},
		},
		{
			sheet:     sakila.TblFilmActor,
			wantCols:  sakila.TblFilmActorCols(),
			wantCount: sakila.TblFilmActorCount,
			wantKinds: sakila.TblFilmActorColKinds(),
			wantRec0: record.Record{
				int64(1), int64(1),
				time.Date(2006, time.February, 15, 5, 5, 3, 0, time.UTC),
			},
		},
		{
			sheet:     sakila.TblPayment,
			wantCols:  sakila.TblPaymentCols(),
			wantCount: sakila.TblPaymentCount,
			wantKinds: sakila.TblPaymentColKinds(),
			wantRec0: record.Record{
				int64(1), int64(1), int64(1), int64(76), decimal.New(299, -2),
				time.Date(2005, time.May, 25, 11, 30, 37, 0, time.UTC),
				time.Date(2006, time.February, 15, 22, 12, 30, 0, time.UTC),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.sheet, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(sakila.XLSX)

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+tc.sheet)
			require.NoError(t, err)
			require.Equal(t, tc.wantCols, sink.RecMeta.MungedNames())
			require.Equal(t, tc.wantCount, len(sink.Recs))
			require.Equal(t, tc.wantKinds, sink.RecMeta.Kinds())
			require.Equal(t, tc.wantRec0, sink.Recs[0])
		})
	}
}

func Test_XLSX_BadDateRecognition(t *testing.T) {
	t.Parallel()

	th := testh.New(t)

	src := &source.Source{
		Handle:   "@xlsx_bad_date",
		Location: location.Parse(drivertype.XLSX, proj.Abs("drivers/xlsx/testdata/problem_with_recognizing_date_colA.xlsx")),
		Options:  options.Options{driver.OptIngestHeader.Key(): true},
	}

	require.True(t, src.Options.IsSet(driver.OptIngestHeader))

	hasHeader := driver.OptIngestHeader.Get(src.Options)
	require.True(t, hasHeader)

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM Summary")
	require.NoError(t, err)
	require.Equal(t, 21, len(sink.Recs))
}

// TestHandleSomeSheetsEmpty verifies that sq can import XLSX
// when there are some empty sheets.
func TestHandleSomeSheetsEmpty(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle:   "@xlsx_empty_sheets",
		Location: location.Parse(drivertype.XLSX, "testdata/some_sheets_empty.xlsx"),
	})

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	tblNames := srcMeta.TableNames()
	require.Len(t, tblNames, 1)
	require.Equal(t, []string{"Sheet1"}, tblNames)

	for _, tblName := range []string{"Sheet2Empty, Sheet3Empty"} {
		_, err = th.TableMetadata(src, tblName)
		require.Error(t, err)
		require.True(t, errz.Has[*driver.NotExistError](err))
	}
}

func TestIngestDuplicateColumns(t *testing.T) {
	actorDataRow0 := []string{"1", "PENELOPE", "GUINESS", "2006-02-15T04:34:33Z", "1"}

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()

	err := tr.Exec(
		"add",
		"--handle", "@actor_dup",
		"--ingest.header=true",
		filepath.Join("testdata", "actor_duplicate_cols.xlsx"),
	)
	require.NoError(t, err)

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", ".actor"))
	wantHeaders := []string{"actor_id", "first_name", "last_name", "last_update", "actor_id_1"}
	data := tr.BindCSV()
	require.Equal(t, wantHeaders, data[0])

	// Make sure the data is correct
	require.Len(t, data, sakila.TblActorCount+1) // +1 for header row
	require.Equal(t, actorDataRow0, data[1])

	// Verify that changing the template works
	const tpl2 = "x_{{.Name}}{{with .Recurrence}}_{{.}}{{end}}"

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec(
		"config",
		"set",
		driver.OptIngestColRename.Key(),
		tpl2,
	))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", ".actor"))
	wantHeaders = []string{"x_actor_id", "x_first_name", "x_last_name", "x_last_update", "x_actor_id_1"}
	data = tr.BindCSV()
	require.Equal(t, wantHeaders, data[0])
}

func TestDetectHeaderRow(t *testing.T) {
	actorRows := [][]string{
		{"1", "PENELOPE", "GUINESS", "2006-02-15T04:34:33Z"},
		{"2", "NICK", "WAHLBERG", "2006-02-15T04:34:33Z"},
		{"3", "ED", "CHASE", "2006-02-15T04:34:33Z"},
	}
	abcd := []string{"A", "B", "C", "D"}

	testCases := []struct {
		filename        string
		wantRecordCount int
		matchRecords    [][]string
	}{
		{
			filename:        "actor_header.xlsx",
			wantRecordCount: sakila.TblActorCount + 1,
			matchRecords:    [][]string{sakila.TblActorCols(), actorRows[0], actorRows[1], actorRows[2]},
		},
		{
			filename:        "actor_no_header.xlsx",
			wantRecordCount: sakila.TblActorCount + 1,
			matchRecords:    [][]string{abcd, actorRows[0], actorRows[1], actorRows[2]},
		},
		{
			filename:        "actor_double_header.xlsx",
			wantRecordCount: sakila.TblActorCount + 3,
			matchRecords:    [][]string{abcd, sakila.TblActorCols(), sakila.TblActorCols(), actorRows[0]},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.filename, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join("testdata", tc.filename)

			tr := testrun.New(ctx, t, nil).Hush()
			err := tr.Exec("add", fp)
			require.NoError(t, err)

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", "--header", ".actor"))

			data := tr.BindCSV()

			for _, rec := range data {
				t.Log(rec)
			}

			require.Equal(t, tc.wantRecordCount, len(data))

			require.True(t, len(data) >= len(tc.matchRecords))
			for i, wantRec := range tc.matchRecords {
				gotRec := data[i]
				require.Equal(t, wantRec, gotRec, "record %d", i)
			}
		})
	}
}

// TestIngestNumericHeader checks automatic header detection for numeric
// values, including those that need text storage (gh1486).
func TestIngestNumericHeader(t *testing.T) {
	withNames := func(first, second, third string) [][]string {
		return [][]string{{first, "Alice"}, {second, "Bob"}, {third, "Carol"}}
	}
	numbers := withNames("9007199254740993", "1e3", "1e3")
	withHeader := slices.Concat([][]string{{"amount", "name"}}, numbers)

	// The Decimal check overflows for n alone, but "1e3" rules out
	// Decimal before n is sampled, so it parses as a finite Float.
	n := "17976931348623158079" + strings.Repeat("0", 289)
	for _, tc := range []struct {
		name string
		rows [][]string
		want [][]string // Defaults to all input rows with generated column names.
	}{
		{"no_header", numbers, nil},
		{"header", withHeader, withHeader},
		{"overflow_exponent", withNames("1e309", "", ""), nil},
		{"overflow_integer", withNames(strings.Repeat("9", 309), "", ""), nil},
		{"rounding", withNames("9007199254740993", "1e3", n), nil},
		{"blank_then_int", [][]string{{"Alice", ""}, {"Bob", "2"}, {"Carol", "3"}}, nil},
		{"rounding_reordered", withNames("9007199254740993", n, "1e3"), nil},
		{
			"int_then_bool",
			withNames("1", "yes", "no"),
			[][]string{{"A", "B"}, {"true", "Alice"}, {"true", "Bob"}, {"false", "Carol"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sheet = "Sheet1"
			xf := excelize.NewFile()
			t.Cleanup(func() { assert.NoError(t, xf.Close()) })
			for i, row := range tc.rows {
				require.NoError(t, xf.SetSheetRow(sheet, fmt.Sprintf("A%d", i+1), &row))
			}
			fp := filepath.Join(tu.TempDir(t), "numbers.xlsx")
			require.NoError(t, xf.SaveAs(fp))

			tr := testrun.New(t.Context(), t, nil).Hush()
			require.NoError(t, tr.Exec("add", fp))
			tr = testrun.New(t.Context(), t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "."+sheet))
			want := tc.want
			if want == nil {
				want = slices.Concat([][]string{{"A", "B"}}, tc.rows)
			}
			require.Equal(t, want, tr.BindCSV())
		})
	}
}

var datetimeFormats = map[string]string{
	"RFC3339":              time.RFC3339,
	"RFC3339Z":             timez.RFC3339Z,
	"ISO8601":              timez.ISO8601,
	"ISO8601Z":             timez.ISO8601Z,
	"RFC3339Nano":          time.RFC3339Nano,
	"RFC3339NanoZ":         timez.RFC3339NanoZ,
	"ANSIC":                time.ANSIC,
	"UnixDate":             time.UnixDate,
	"RubyDate":             time.RubyDate,
	"RFC8222":              time.RFC822,
	"RFC8222Z":             time.RFC822Z,
	"RFC850":               time.RFC850,
	"RFC1123":              time.RFC1123,
	"RFC1123Z":             time.RFC1123Z,
	"Stamp":                time.Stamp,
	"StampMilli":           time.StampMilli,
	"StampMicro":           time.StampMicro,
	"StampNano":            time.StampNano,
	"DateHourMinuteSecond": timez.DateHourMinuteSecond,
	"DateHourMinute":       timez.DateHourMinute,
}

func TestDates(t *testing.T) {
	denver, err := time.LoadLocation("America/Denver")
	require.NoError(t, err)
	tm := time.Date(1989, 11, 9, 15, 17, 59, 123456700, denver)

	keys := maps.Keys(datetimeFormats)
	slices.Sort(keys)

	for _, k := range keys {
		format := datetimeFormats[k]
		s := tm.Format(format)
		t.Logf("%25s    %s", k, s)
	}

	t.Logf("%#v", keys)
}

func TestDatetime(t *testing.T) {
	t.Parallel()

	src := &source.Source{
		Handle:   "@excel/datetime",
		Location: location.Parse(drivertype.XLSX, "testdata/datetime.xlsx"),
	}

	wantNanoUTC := time.Unix(0, fixt.TimestampUnixNano1989).UTC()
	wantMilliUTC := wantNanoUTC.Truncate(time.Millisecond)
	wantSecUTC := wantNanoUTC.Truncate(time.Second)
	wantMinUTC := wantNanoUTC.Truncate(time.Minute)

	testCases := []struct {
		sheet       string
		wantHeaders []string
		wantKinds   []kind.Kind
		wantVals    []any
	}{
		{
			sheet:       "date",
			wantHeaders: []string{"Long", "Short", "d-mmm-yy", "mm-dd-yy", "mmmm d, yyyy"},
			wantKinds:   langz.Make(5, kind.Date),
			wantVals: lo.ToAnySlice(langz.Make(5,
				time.Date(1989, time.November, 9, 0, 0, 0, 0, time.UTC))),
		},
		{
			sheet:       "time",
			wantHeaders: []string{"time1", "time2", "time3", "time4", "time5", "time6"},
			wantKinds:   langz.Make(6, kind.Time),
			wantVals:    []any{"15:17:00", "15:17:00", "15:17:00", "15:17:00", "15:17:00", "15:17:59"},
		},
		{
			sheet: "datetime",
			wantHeaders: []string{
				"ANSIC",
				"DateHourMinute",
				"DateHourMinuteSecond",
				"ISO8601",
				"ISO8601Z",
				"RFC1123",
				"RFC1123Z",
				"RFC3339",
				"RFC3339Nano",
				"RFC3339NanoZ",
				"RFC3339Z",
				"RFC8222",
				"RFC8222Z",
				"RFC850",
				"RubyDate",
				"Stamp",
				"StampMicro",
				"StampMilli",
				"StampNano",
				"UnixDate",
			},
			wantKinds: langz.Make(20, kind.Datetime),
			wantVals: lo.ToAnySlice([]time.Time{
				wantSecUTC,   // ANSIC
				wantMinUTC,   // DateHourMinute
				wantSecUTC,   // DateHourMinuteSecond
				wantMilliUTC, // ISO8601
				wantMilliUTC, // ISO8601Z
				wantSecUTC,   // RFC1123
				wantSecUTC,   // RFC1123Z
				wantSecUTC,   // RFC3339
				wantNanoUTC,  // RFC3339Nano
				wantNanoUTC,  // RFC3339NanoZ
				wantSecUTC,   // RFC3339Z
				wantMinUTC,   // RFC8222
				wantMinUTC,   // RFC8222Z
				wantSecUTC,   // RFC850
				wantSecUTC,   // RubyDate
				wantSecUTC,   // Stamp
				wantSecUTC,   // StampMicro
				wantSecUTC,   // StampMilli
				wantSecUTC,   // StampNano
				wantSecUTC,   // UnixDate
			}),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.sheet, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Add(src)

			sink, err := th.QuerySLQ(src.Handle+"."+tc.sheet, nil)
			require.NoError(t, err)

			assert.Equal(t, tc.wantHeaders, sink.RecMeta.MungedNames())
			require.Len(t, sink.Recs, 1)
			t.Log(sink.Recs[0])

			for i, col := range sink.RecMeta.MungedNames() {
				t.Run(col, func(t *testing.T) {
					assert.Equal(t, tc.wantKinds[i].String(), sink.RecMeta.Kinds()[i].String())
					if gotTime, ok := sink.Recs[0][i].(time.Time); ok {
						// REVISIT: If it's a time value, we want to compare UTC times.
						// This may actually be a bug.
						wantTime, ok := tc.wantVals[i].(time.Time)
						require.True(t, ok)
						require.Equal(t, wantTime.Unix(), gotTime.Unix())
						require.Equal(t, wantTime.UTC(), gotTime.UTC())
					} else {
						assert.EqualValues(t, tc.wantVals[i], sink.Recs[0][i])
					}
				})
			}
		})
	}
}

// TestIngestSampleSizeOne verifies that with ingest.sample-size set to 1 and
// --ingest.header, the header row does not use up the sample, so column kinds
// are still detected from the data.
func TestIngestSampleSizeOne(t *testing.T) {
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec(
		"add",
		"--handle", "@actor_s1",
		"--ingest.header=true",
		filepath.Join("testdata", "actor_header.xlsx"),
	))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--src", "@actor_s1",
		driver.OptIngestSampleSize.Key(), "1"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("inspect", "--json", "@actor_s1.actor"))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	require.Equal(t, int64(sakila.TblActorCount), tblMeta.RowCount)
	actorID := tblMeta.Column("actor_id")
	require.NotNil(t, actorID)
	require.Equal(t, kind.Int, actorID.Kind)
}

// TestIngestSampleSkipsBlankRows verifies that a blank row doesn't use up the
// type-detection sample. Here the sample is a single data row, and a blank
// row sits between the header and the data, so the sample must skip the
// blank row to see the data and detect the column as int.
func TestIngestSampleSkipsBlankRows(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	const sheet = "Sheet1"
	require.NoError(t, xf.SetSheetRow(sheet, "A1", &[]any{"num"}))
	// Row 2 is left blank.
	require.NoError(t, xf.SetSheetRow(sheet, "A3", &[]any{1}))
	require.NoError(t, xf.SetSheetRow(sheet, "A4", &[]any{10}))
	require.NoError(t, xf.SetSheetRow(sheet, "A5", &[]any{9}))
	fp := filepath.Join(tu.TempDir(t), "blank_row.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", "@blank", "--ingest.header=true", fp))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--src", "@blank",
		driver.OptIngestSampleSize.Key(), "1"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("inspect", "--json", "@blank."+sheet))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	col := tblMeta.Column("num")
	require.NotNil(t, col)
	require.Equal(t, kind.Int, col.Kind)
}

// TestIngestLateValue verifies that a cell value after the sample that doesn't
// fit its column's detected kind changes the column's kind, instead of being
// stored in a column it doesn't fit, which made every query of the sheet fail
// with a scan error. Each case is ingested with ingest.sample-size set to 1, so
// that only the first data row is sampled, and must produce the same kinds as
// when every row is sampled, and the same data, unless the case sets lossyData.
func TestIngestLateValue(t *testing.T) {
	testCases := []struct {
		name      string
		header    []any
		rows      [][]any
		wantKinds []kind.Kind
		// lossyData, if set, is the data ingested with sample size 1, where
		// it differs from the data ingested with every row sampled. The
		// sheet is read once, so values inserted before the column widened
		// keep their conversion to the sampled kind.
		lossyData [][]string
	}{
		// Excelize formats a General numeric cell with 15 significant digits.
		{"excel_general", []any{"a"}, [][]any{{2}, {int64(1234567890123451234)}}, []kind.Kind{kind.Float}, nil},
		{"int_then_decimal", []any{"a"}, [][]any{{1}, {2}, {1.5}}, []kind.Kind{kind.Decimal}, nil},
		{"int_then_text", []any{"a"}, [][]any{{1}, {2}, {"abc"}}, []kind.Kind{kind.Text}, nil},
		{
			"widen_before_insert",
			[]any{"a", "b"},
			[][]any{{1, "2025-01-01"}, {"word", "007"}, {"0002", "1e5"}},
			[]kind.Kind{kind.Text, kind.Text},
			nil,
		},
		{
			"leading_zero_then_text",
			[]any{"a"},
			[][]any{{"0001"}, {"foo"}},
			[]kind.Kind{kind.Text},
			[][]string{{"1"}, {"foo"}},
		},
		{"bool_then_text", []any{"a"}, [][]any{{true}, {false}, {"abc"}}, []kind.Kind{kind.Text}, nil},
		{"date_then_text", []any{"a"}, [][]any{{"2025-01-01"}, {"unknown"}}, []kind.Kind{kind.Text}, nil},
		{
			// The sampled value fits a layout that requires "Z", and the
			// later one a more general layout that parses both.
			"datetime_offset",
			[]any{"a"},
			[][]any{{"2025-01-01T00:00:00Z"}, {"2025-01-02T01:00:00+01:00"}},
			[]kind.Kind{kind.Datetime},
			nil,
		},
		{"blank_then_int", []any{"a", "b"}, [][]any{{nil, 1}, {42, 2}}, []kind.Kind{kind.Int, kind.Int}, nil},
		{
			"blank_then_date",
			[]any{"a", "b"},
			[][]any{{nil, 1}, {"02 Jan 2025", 2}, {"03 Jan 2025", 3}},
			[]kind.Kind{kind.Date, kind.Int},
			nil,
		},
		{"int_fits", []any{"a"}, [][]any{{1}, {2}, {3}}, []kind.Kind{kind.Int}, nil},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			xf := excelize.NewFile()
			t.Cleanup(func() { assert.NoError(t, xf.Close()) })
			const sheet = "Sheet1"
			require.NoError(t, xf.SetSheetRow(sheet, "A1", &tc.header))
			for i, row := range tc.rows {
				for j, v := range row {
					if v == nil {
						continue
					}
					cell, err := excelize.CoordinatesToCellName(j+1, i+2)
					require.NoError(t, err)
					require.NoError(t, xf.SetCellValue(sheet, cell, v))
				}
			}
			fp := filepath.Join(tu.TempDir(t), "late.xlsx")
			require.NoError(t, xf.SaveAs(fp))

			wantKinds, wantData := ingestXLSXKindsData(t, fp, sheet, 0)
			require.Equal(t, tc.wantKinds, wantKinds)

			gotKinds, gotData := ingestXLSXKindsData(t, fp, sheet, 1)
			require.Equal(t, wantKinds, gotKinds)
			if tc.lossyData != nil {
				require.NotEqual(t, wantData, tc.lossyData)
				wantData = tc.lossyData
			}
			require.Equal(t, wantData, gotData)
		})
	}
}

// ingestXLSXKindsData ingests the file at fp, which has a header row, and
// returns the kinds of sheet's columns, and its data as CSV records. If
// sampleSize is non-zero, it sets ingest.sample-size on the source.
func ingestXLSXKindsData(t *testing.T, fp, sheet string, sampleSize int) ([]kind.Kind, [][]string) {
	t.Helper()
	ctx := context.Background()
	// A distinct handle per ingest keeps one ingest from reusing another's
	// cached result.
	handle := "@late_" + strconv.Itoa(sampleSize)

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", handle, "--ingest.header=true", fp))
	if sampleSize != 0 {
		tr = testrun.New(ctx, t, tr)
		require.NoError(t, tr.Exec("config", "set", "--src", handle,
			driver.OptIngestSampleSize.Key(), strconv.Itoa(sampleSize)))
	}

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("inspect", "--json", handle+"."+sheet))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	kinds := make([]kind.Kind, len(tblMeta.Columns))
	for i, col := range tblMeta.Columns {
		kinds[i] = col.Kind
	}

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", "--header=false", handle+"."+sheet))
	return kinds, tr.BindCSV()
}

// TestIngestSampleSizeMax verifies that the largest accepted
// ingest.sample-size works with an explicit header: the header adjustment
// must not overflow and leave the sample empty.
func TestIngestSampleSizeMax(t *testing.T) {
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec(
		"add",
		"--handle", "@actor_max",
		"--ingest.header=true",
		filepath.Join("testdata", "actor_header.xlsx"),
	))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--src", "@actor_max",
		driver.OptIngestSampleSize.Key(), strconv.Itoa(math.MaxInt)))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("inspect", "--json", "@actor_max.actor"))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	require.Equal(t, int64(sakila.TblActorCount), tblMeta.RowCount)
	actorID := tblMeta.Column("actor_id")
	require.NotNil(t, actorID)
	require.Equal(t, kind.Int, actorID.Kind)
}

// TestIngestLeadingBlankRows verifies that blank rows above the header row
// are skipped, and that the header row is not inserted as data, whether the
// header is set with --ingest.header or detected. See #1420.
//
// A blank row can be absent from the sheet XML, which is how excelize writes
// a row that was never set, or it can be present with formatting but no
// values, as Excel writes a styled empty row. The formatted cases cover the
// latter.
func TestIngestLeadingBlankRows(t *testing.T) {
	headerSet := []string{"--ingest.header=true"}

	testCases := []struct {
		name       string
		headerArgs []string
		blankRows  int
		// formatted gives each blank row a fill, a border and a custom height,
		// with no cell values.
		formatted bool
		// sampleSize, if non-zero, sets ingest.sample-size on the source.
		sampleSize int
	}{
		{name: "one_blank_header_set", headerArgs: headerSet, blankRows: 1},
		{name: "three_blank_header_set", headerArgs: headerSet, blankRows: 3},
		{name: "one_blank_header_set_sample_1", headerArgs: headerSet, blankRows: 1, sampleSize: 1},
		{name: "one_blank_header_detected", blankRows: 1},
		{name: "three_blank_header_detected", blankRows: 3},
		{name: "one_formatted_header_set", headerArgs: headerSet, blankRows: 1, formatted: true},
		{name: "three_formatted_header_set", headerArgs: headerSet, blankRows: 3, formatted: true},
		{name: "one_formatted_header_detected", blankRows: 1, formatted: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			xf := excelize.NewFile()
			t.Cleanup(func() { assert.NoError(t, xf.Close()) })
			const sheet = "Sheet1"

			if tc.formatted {
				style, err := xf.NewStyle(&excelize.Style{
					Fill:   excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFFF00"}},
					Border: []excelize.Border{{Type: "bottom", Color: "000000", Style: 1}},
				})
				require.NoError(t, err)
				for r := 1; r <= tc.blankRows; r++ {
					require.NoError(t, xf.SetCellStyle(sheet, fmt.Sprintf("A%d", r), fmt.Sprintf("B%d", r), style))
					require.NoError(t, xf.SetRowHeight(sheet, r, 30))
				}
			}

			// Rows 1 to tc.blankRows have no values.
			rows := [][]any{{"name", "age"}, {"alice", 30}, {"bob", 40}}
			for i, row := range rows {
				cell, err := excelize.CoordinatesToCellName(1, tc.blankRows+1+i)
				require.NoError(t, err)
				require.NoError(t, xf.SetSheetRow(sheet, cell, &row))
			}
			fp := filepath.Join(tu.TempDir(t), "leading_blank.xlsx")
			require.NoError(t, xf.SaveAs(fp))

			if tc.formatted {
				// Confirm the saved file holds the styled empty cell, so that
				// the case tests what it claims to.
				saved, err := excelize.OpenFile(fp)
				require.NoError(t, err)
				styleID, err := saved.GetCellStyle(sheet, "A1")
				require.NoError(t, err)
				require.NotZero(t, styleID, "A1 must carry a style")
				val, err := saved.GetCellValue(sheet, "A1")
				require.NoError(t, err)
				require.Empty(t, val, "A1 must have no value")
				require.NoError(t, saved.Close())
			}

			ctx := context.Background()
			tr := testrun.New(ctx, t, nil).Hush()
			args := append([]string{"add", "--handle", "@lead"}, tc.headerArgs...)
			require.NoError(t, tr.Exec(append(args, fp)...))

			if tc.sampleSize > 0 {
				tr = testrun.New(ctx, t, tr)
				require.NoError(t, tr.Exec("config", "set", "--src", "@lead",
					driver.OptIngestSampleSize.Key(), strconv.Itoa(tc.sampleSize)))
			}

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("inspect", "--json", "@lead."+sheet))
			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
			require.Equal(t, int64(2), tblMeta.RowCount)
			age := tblMeta.Column("age")
			require.NotNil(t, age)
			require.Equal(t, kind.Int, age.Kind)

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", "@lead."+sheet))
			require.Equal(t, [][]string{{"name", "age"}, {"alice", "30"}, {"bob", "40"}}, tr.BindCSV())
		})
	}
}

// TestIngestCellValues verifies that ingest reads the value of a number or date
// cell, and not the text that Excel displays for the cell's number format.
func TestIngestCellValues(t *testing.T) {
	const sheet = "Sheet1"
	birthday := time.Date(1950, time.April, 3, 0, 0, 0, 0, time.UTC)
	moment := time.Date(2024, time.April, 3, 14, 30, 15, 0, time.UTC)
	const clock = 0.6043402777777778 // 14:30:15

	testCases := []struct {
		value any
		want  string
		name  string
		// numFmt is a built-in number format ID. It is used if custom is empty.
		numFmt int
		custom string
		bold   bool
		kind   kind.Kind
	}{
		{name: "general", value: 3.14159, want: "3.14159", kind: kind.Decimal},
		{name: "two_places", numFmt: 2, value: 3.14159, want: "3.14159", kind: kind.Decimal},
		{name: "thousands", numFmt: 3, value: 1234567.891, want: "1234567.891", kind: kind.Decimal},
		{name: "percent", numFmt: 9, value: 0.125, want: "0.125", kind: kind.Decimal},
		{name: "scientific", numFmt: 11, value: 123456789, want: "123456789", kind: kind.Int},
		{name: "fraction", numFmt: 12, value: 0.3, want: "0.3", kind: kind.Decimal},
		{name: "accounting", numFmt: 44, value: -1234.5, want: "-1234.5", kind: kind.Decimal},
		{
			name: "custom_currency", custom: `[$€-407]#,##0.00;[Red]-[$€-407]#,##0.00`,
			value: 1234.567, want: "1234.567", kind: kind.Decimal,
		},
		{name: "custom_unit", custom: `0.0" days"`, value: 2.25, want: "2.25", kind: kind.Decimal},

		// Excelize rounds a long number to 10 digits if its format is General.
		{name: "long_int", numFmt: 1, value: 123456789012, want: "123456789012", kind: kind.Int},
		{name: "long_places", numFmt: 2, value: 3.14159265358979, want: "3.14159265358979", kind: kind.Decimal},
		{name: "long_thousands", numFmt: 4, value: 1234567890.12, want: "1234567890.12", kind: kind.Decimal},
		{name: "long_custom", custom: "0000", value: 123456789012345, want: "123456789012345", kind: kind.Int},
		{name: "long_general_bold", bold: true, value: 123456789012, want: "123456789012", kind: kind.Int},

		{name: "short_date", numFmt: 14, value: birthday, want: "1950-04-03", kind: kind.Date},
		{name: "day_month", numFmt: 16, value: birthday, want: "1950-04-03", kind: kind.Date},
		{name: "month_year", numFmt: 17, value: birthday, want: "1950-04-03", kind: kind.Date},
		{name: "day_first", custom: "dd-mm-yyyy", value: birthday, want: "1950-04-03", kind: kind.Date},
		{name: "day_first_slash", custom: `dd\/mm\/yyyy;@`, value: birthday, want: "1950-04-03", kind: kind.Date},
		{name: "long_date", custom: `[$-F800]dddd\,\ mmmm\ dd\,\ yyyy`, value: birthday, want: "1950-04-03", kind: kind.Date},
		{name: "minutes", numFmt: 20, value: clock, want: "14:30:15", kind: kind.Time},
		{name: "am_pm", custom: "h:mm AM/PM", value: clock, want: "14:30:15", kind: kind.Time},
		{name: "time_half", numFmt: 21, value: clock + 0.5/86400, want: "14:30:15.5", kind: kind.Time},
		{name: "time_millis", custom: "hh:mm:ss.000", value: clock + 0.12/86400, want: "14:30:15.12", kind: kind.Time},
		{name: "time_tens", numFmt: 47, value: 20.0 / 86400, want: "00:00:20", kind: kind.Time},
		{name: "time_last", numFmt: 21, value: 86399.9 / 86400, want: "23:59:59.9", kind: kind.Time},
		// A time that Excel computes can be slightly less than a whole second. This
		// is 2024-04-04 01:42:13 minus 2024-04-03 19:07:34.
		{name: "time_computed", numFmt: 21, value: 0.2740624999933061, want: "06:34:39", kind: kind.Time},
		{name: "time_round", numFmt: 21, value: 15.9996 / 86400, want: "00:00:16", kind: kind.Time},
		{name: "time_round_once", numFmt: 21, value: 15.9994999 / 86400, want: "00:00:15.999", kind: kind.Time},
		// This is 24 hours, as the difference of two datetimes.
		{name: "time_computed_day", numFmt: 21, value: 0.999999999992724, want: "00:00:00", kind: kind.Time},
		{name: "time_last_milli", numFmt: 21, value: 86399.9994 / 86400, want: "23:59:59.999", kind: kind.Time},
		// A date and time is rounded to seconds, even if its format shows only the
		// time. Adding 5 minutes to a date many times gives these numbers for
		// midnight, and for 10:00 on the eighth day.
		{name: "datetime_midnight", numFmt: 21, value: 45385.99999999907, want: "00:00:00", kind: kind.Time},
		{name: "datetime_step", numFmt: 21, value: 45392.41666665976, want: "10:00:00", kind: kind.Time},
		{name: "datetime_half", numFmt: 21, value: 45385.5 + 0.7/86400, want: "12:00:01", kind: kind.Time},
		{name: "datetime_second_day", numFmt: 21, value: 1.5 + 0.7/86400, want: "12:00:01", kind: kind.Time},
		{name: "time_negative", numFmt: 21, value: -0.25, want: "-0.25", kind: kind.Decimal},
		{
			name: "time_negative_tiny", numFmt: 21, value: -7.275957614183426e-12,
			want: "-7.27595761418342e-12", kind: kind.Float,
		},
		{name: "time_text", numFmt: 49, value: "14:30:15.5", want: "14:30:15.5", kind: kind.Time},
		{name: "datetime", numFmt: 22, value: moment, want: "2024-04-03T14:30:15Z", kind: kind.Datetime},
		{
			name: "day_first_datetime", custom: "dd/mm/yyyy hh:mm",
			value: moment, want: "2024-04-03T14:30:15Z", kind: kind.Datetime,
		},

		// An elapsed time isn't a time of day, so its text is unchanged.
		{name: "elapsed", custom: "[h]:mm", value: 1.5, want: "36:00", kind: kind.Text},
		{name: "text", numFmt: 2, value: "a 1.234", want: "a 1.234", kind: kind.Text},
	}

	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	for i, tc := range testCases {
		header, err := excelize.CoordinatesToCellName(i+1, 1)
		require.NoError(t, err)
		require.NoError(t, xf.SetCellValue(sheet, header, tc.name))

		style := &excelize.Style{NumFmt: tc.numFmt}
		if tc.custom != "" {
			style.CustomNumFmt = &tc.custom
		}
		if tc.bold {
			style.Font = &excelize.Font{Bold: true}
		}
		styleID, err := xf.NewStyle(style)
		require.NoError(t, err)
		cell, err := excelize.CoordinatesToCellName(i+1, 2)
		require.NoError(t, err)
		require.NoError(t, xf.SetCellValue(sheet, cell, tc.value))
		require.NoError(t, xf.SetCellStyle(sheet, cell, cell, styleID))
	}
	fp := filepath.Join(tu.TempDir(t), "cell_values.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", "@vals", "--ingest.header=true", fp))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("inspect", "--json", "@vals."+sheet))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", "@vals."+sheet))
	recs := tr.BindCSV()
	require.Len(t, recs, 2)

	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.name, recs[0][i])
			assert.Equal(t, tc.want, recs[1][i])
			assert.Equal(t, tc.kind, tblMeta.Column(tc.name).Kind)
		})
	}
}

// TestIngestCellValues_MixedTime verifies that a time cell in a column of text
// has no trailing zeros, and that the text of the other cells is unchanged.
func TestIngestCellValues_MixedTime(t *testing.T) {
	const sheet = "Sheet1"
	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	style, err := xf.NewStyle(&excelize.Style{NumFmt: 21})
	require.NoError(t, err)
	for i, val := range []any{"val", 0.5, 0.5 + 0.5/86400, "12:00:00.000", "1.50", "0.5\ue000", true} {
		cell := fmt.Sprintf("A%d", i+1)
		require.NoError(t, xf.SetCellValue(sheet, cell, val))
		require.NoError(t, xf.SetCellStyle(sheet, cell, cell, style))
	}
	fp := filepath.Join(tu.TempDir(t), "mixed.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	tr := testrun.New(t.Context(), t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", "@mixed", "--ingest.header=true", fp))
	tr = testrun.New(t.Context(), t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", "@mixed."+sheet))
	want := [][]string{{"val"}, {"12:00:00"}, {"12:00:00.5"}, {"12:00:00.000"}, {"1.50"}, {"0.5\ue000"}, {"TRUE"}}
	require.Equal(t, want, tr.BindCSV())
}

// TestIngestHeaderText verifies that a column whose header cell is a date or a
// number is named by the text that Excel displays.
func TestIngestHeaderText(t *testing.T) {
	const sheet = "Sheet1"
	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })

	require.NoError(t, xf.SetSheetRow(sheet, "A2", &[]any{
		"name", time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC), 0.5,
	}))
	require.NoError(t, xf.SetSheetRow(sheet, "A3", &[]any{"alice", 10, 20}))
	month, err := xf.NewStyle(&excelize.Style{NumFmt: 17})
	require.NoError(t, err)
	require.NoError(t, xf.SetCellStyle(sheet, "B2", "B2", month))
	percent, err := xf.NewStyle(&excelize.Style{NumFmt: 9})
	require.NoError(t, err)
	require.NoError(t, xf.SetCellStyle(sheet, "C2", "C2", percent))
	fp := filepath.Join(tu.TempDir(t), "header_text.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", "@hdr", fp))
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", "@hdr."+sheet))
	require.Equal(t, [][]string{{"name", "Jan-24", "50%"}, {"alice", "10", "20"}}, tr.BindCSV())
}

// TestIngestBoolFilter verifies that a filter on a boolean column matches,
// whether the cells are Excel booleans or text (#2552).
func TestIngestBoolFilter(t *testing.T) {
	const sheet = "Sheet1"
	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	for i, row := range [][]any{
		{"name", "cell", "txt"},
		{"a", true, "yes"},
		{"b", false, "no"},
		{"c", nil, nil},
		{"d", true, "yes"},
	} {
		require.NoError(t, xf.SetSheetRow(sheet, "A"+strconv.Itoa(i+1), &row))
	}
	fp := filepath.Join(tu.TempDir(t), "bool.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", "@bool_filter", "--ingest.header=true", fp))

	for _, col := range []string{".cell", ".txt"} {
		for _, tc := range []struct{ where, want string }{
			{col + " == true", "a d"},
			{col, "a d"},
			{col + " == false", "b"},
			{"!" + col, "b"},
		} {
			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "--header=false",
				"@bool_filter."+sheet+" | where("+tc.where+") | .name"))
			require.Equal(t, tc.want, strings.Join(strings.Fields(tr.Out.String()), " "), tc.where)
		}
	}
}

// TestIngestHeaderDisplayedText verifies that the header row is detected from
// the text that Excel displays, and that this text names the columns only if it
// comes from the first row that has values.
func TestIngestHeaderDisplayedText(t *testing.T) {
	const sheet = "Sheet1"

	testCases := []struct {
		name string
		// numFmt is the custom number format of the first row, or of every row if
		// allRows is true.
		numFmt  string
		allRows bool
		rows    [][]any
		addArgs []string
		want    [][]string
	}{
		{
			name:   "prefix",
			numFmt: `"FY"0`,
			rows:   [][]any{{2023, 2024}, {10, 20}, {30, 40}},
			want:   [][]string{{"FY2023", "FY2024"}, {"10", "20"}, {"30", "40"}},
		},
		{
			name:   "percent",
			numFmt: "0%",
			rows:   [][]any{{0.25, 0.5}, {1.5, 2.5}, {3.5, 4.5}},
			want:   [][]string{{"25%", "50%"}, {"1.5", "2.5"}, {"3.5", "4.5"}},
		},
		{
			// The first row is data: the rows below are displayed in the same way.
			name:    "percent_no_header",
			numFmt:  "0%",
			allRows: true,
			rows:    [][]any{{0.25, 0.5}, {1.5, 2.5}, {3.5, 4.5}},
			want:    [][]string{{"A", "B"}, {"0.25", "0.5"}, {"1.5", "2.5"}, {"3.5", "4.5"}},
		},
		{
			name:    "currency_no_header",
			numFmt:  `"$"#,##0.00`,
			allRows: true,
			rows:    [][]any{{1234.5, 2}, {10.25, 20}, {30.75, 40}},
			want:    [][]string{{"A", "B"}, {"1234.5", "2"}, {"10.25", "20"}, {"30.75", "40"}},
		},
		{
			// Excel displays nothing for the first row, so the first text that it
			// displays is in the second row, which is data.
			name:    "blank_first_row",
			numFmt:  ";;;",
			rows:    [][]any{{1, 2}, {"alice", "x"}, {"bob", "y"}},
			addArgs: []string{"--ingest.header=true"},
			want:    [][]string{{"1", "2"}, {"alice", "x"}, {"bob", "y"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			xf := excelize.NewFile()
			t.Cleanup(func() { assert.NoError(t, xf.Close()) })
			for i, row := range tc.rows {
				cell, err := excelize.CoordinatesToCellName(1, i+1)
				require.NoError(t, err)
				require.NoError(t, xf.SetSheetRow(sheet, cell, &row))
			}
			styleID, err := xf.NewStyle(&excelize.Style{CustomNumFmt: &tc.numFmt})
			require.NoError(t, err)
			lastRow := 1
			if tc.allRows {
				lastRow = len(tc.rows)
			}
			require.NoError(t, xf.SetCellStyle(sheet, "A1", fmt.Sprintf("B%d", lastRow), styleID))
			fp := filepath.Join(tu.TempDir(t), "header_displayed.xlsx")
			require.NoError(t, xf.SaveAs(fp))

			ctx := context.Background()
			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec(append([]string{"add", "--handle", "@hdr", fp}, tc.addArgs...)...))
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", "@hdr."+sheet))
			require.Equal(t, tc.want, tr.BindCSV())
		})
	}
}

// TestIngestKindUUID verifies that an XLSX column of UUIDs is detected as
// kind.UUID, that the header row is detected, that values are stored
// lowercase, and that a filter in the sheet's (uppercase) case matches.
//
// Header detection counts kind.UUID as kind.Text, so the header row is
// detected from the age column, whose kind differs between the header and
// the data rows.
func TestIngestKindUUID(t *testing.T) {
	const (
		sheet  = "Sheet1"
		handle = "@uuid_xlsx"
		upper1 = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
		upper2 = "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11"
	)

	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	require.NoError(t, xf.SetSheetRow(sheet, "A1", &[]any{"id", "name", "age"}))
	require.NoError(t, xf.SetSheetRow(sheet, "A2", &[]any{upper1, "Alice", 30}))
	require.NoError(t, xf.SetSheetRow(sheet, "A3", &[]any{upper2, "Bob", 40}))
	fp := filepath.Join(tu.TempDir(t), "uuid.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", handle, fp))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("inspect", "--json", handle+"."+sheet))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	col := tblMeta.Column("id")
	require.NotNil(t, col)
	require.Equal(t, kind.UUID, col.Kind)

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", handle+"."+sheet))
	want := [][]string{
		{"id", "name", "age"},
		{"f47ac10b-58cc-4372-a567-0e02b2c3d479", "Alice", "30"},
		{"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", "Bob", "40"},
	}
	require.Equal(t, want, tr.BindCSV())

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", handle+"."+sheet+` | where(.id == "`+upper2+`")`))
	require.Equal(t, [][]string{want[0], want[2]}, tr.BindCSV())
}

// TestIngestKindUUIDTextFirstRow verifies that free text in the first row,
// above a column of UUIDs, is taken for a header if the other columns are text
// too. Header detection counts kind.UUID as kind.Text, and can't tell
// "local-key" above UUIDs from a column name such as "id". See #2458.
func TestIngestKindUUIDTextFirstRow(t *testing.T) {
	const (
		sheet  = "Sheet1"
		handle = "@uuid_text_first_xlsx"
		uuid1  = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		uuid2  = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	)

	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	require.NoError(t, xf.SetSheetRow(sheet, "A1", &[]any{"local-key", "Alice"}))
	require.NoError(t, xf.SetSheetRow(sheet, "A2", &[]any{uuid1, "Bob"}))
	require.NoError(t, xf.SetSheetRow(sheet, "A3", &[]any{uuid2, "Cara"}))
	fp := filepath.Join(tu.TempDir(t), "uuid_text_first.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", handle, fp))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", handle+"."+sheet))
	want := [][]string{
		{"local-key", "Alice"},
		{uuid1, "Bob"},
		{uuid2, "Cara"},
	}
	require.Equal(t, want, tr.BindCSV())
}

// TestIngest_Header_AllText_Sheets verifies that header detection judges each
// sheet of a workbook on its own when every column is text. See #2458.
func TestIngest_Header_AllText_Sheets(t *testing.T) {
	const handle = "@all_text_xlsx"

	sheets := map[string][][]any{
		"people": {{"name", "city"}, {"alice", "Paris"}, {"bob", "Oslo"}},
		"emails": {{"a@x.com", "Paris"}, {"b@x.com", "Oslo"}},
	}
	want := map[string][][]string{
		"people": {{"name", "city"}, {"alice", "Paris"}, {"bob", "Oslo"}},
		"emails": {{"A", "B"}, {"a@x.com", "Paris"}, {"b@x.com", "Oslo"}},
	}

	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	for sheet, rows := range sheets {
		_, err := xf.NewSheet(sheet)
		require.NoError(t, err)
		for i, row := range rows {
			require.NoError(t, xf.SetSheetRow(sheet, "A"+strconv.Itoa(i+1), &row))
		}
	}
	fp := filepath.Join(tu.TempDir(t), "all_text.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", handle, fp))

	for sheet := range sheets {
		tr = testrun.New(ctx, t, tr).Hush()
		require.NoError(t, tr.Exec("--csv", handle+"."+sheet))
		require.Equal(t, want[sheet], tr.BindCSV(), sheet)
	}
}

// TestIngestKindUUIDFirstRowHeaderless verifies that a headerless sheet
// whose first row has the only UUID in a column, over blank cells, is not
// taken to have a header row. Column A is kind.UUID across all the sample
// rows but kind.Text without the first row, so the first data row is kept
// only because header detection counts kind.UUID as kind.Text.
func TestIngestKindUUIDFirstRowHeaderless(t *testing.T) {
	const (
		sheet  = "Sheet1"
		handle = "@uuid_first_noheader_xlsx"
		uuid1  = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	)

	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	require.NoError(t, xf.SetSheetRow(sheet, "A1", &[]any{uuid1, "Alice"}))
	require.NoError(t, xf.SetCellStr(sheet, "B2", "Bob"))
	require.NoError(t, xf.SetCellStr(sheet, "B3", "Cara"))
	fp := filepath.Join(tu.TempDir(t), "uuid_first_noheader.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", handle, fp))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--csv", handle+"."+sheet))
	want := [][]string{
		{"A", "B"},
		{uuid1, "Alice"},
		{"", "Bob"},
		{"", "Cara"},
	}
	require.Equal(t, want, tr.BindCSV())
}

// TestIngestKindUUIDNonUUIDText verifies that a non-UUID cell beyond the
// sample, in a column detected as kind.UUID, widens the column to text, and
// is stored unchanged. The cell 00123 looks like a number: the UUID column in
// the ingest cache must have TEXT affinity, or SQLite would store it as the
// integer 123 before the column widens.
func TestIngestKindUUIDNonUUIDText(t *testing.T) {
	const (
		sheet  = "Sheet1"
		handle = "@uuid_nonuuid_xlsx"
		uuid1  = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	)

	xf := excelize.NewFile()
	t.Cleanup(func() { assert.NoError(t, xf.Close()) })
	require.NoError(t, xf.SetSheetRow(sheet, "A1", &[]any{uuid1}))
	// SetCellStr stores 00123 as a string cell, so excelize doesn't turn
	// it into the number 123.
	require.NoError(t, xf.SetCellStr(sheet, "A2", "00123"))
	fp := filepath.Join(tu.TempDir(t), "uuid_nonuuid.xlsx")
	require.NoError(t, xf.SaveAs(fp))

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", "--handle", handle, "--ingest.header=false", fp))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--src", handle,
		driver.OptIngestSampleSize.Key(), "1"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("inspect", "--json", handle+"."+sheet))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	col := tblMeta.Column("A")
	require.NotNil(t, col)
	require.Equal(t, kind.Text, col.Kind)

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("--json", handle+"."+sheet))
	var got []map[string]any
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
	require.Equal(t, []map[string]any{{"A": uuid1}, {"A": "00123"}}, got)
}

// TestIngestKindNumericHeaderless verifies that a headerless sheet whose first
// row has a decimal or scientific-notation float over whole numbers (or whole
// numbers over decimals) is not taken to have a header row, while a real text
// header over mixed numeric columns is still detected. See #1760.
func TestIngestKindNumericHeaderless(t *testing.T) {
	testCases := []struct {
		name     string
		rows     [][]any
		want     [][]string
		wantCol  string
		wantKind kind.Kind
	}{
		{
			name:     "decimal_then_int",
			rows:     [][]any{{3, 1.5}, {4, 1}, {5, 2}},
			want:     [][]string{{"A", "B"}, {"3", "1.5"}, {"4", "1"}, {"5", "2"}},
			wantCol:  "B",
			wantKind: kind.Decimal,
		},
		{
			name:     "int_then_decimal",
			rows:     [][]any{{3, 1}, {4, 1.5}, {5, 2.25}},
			want:     [][]string{{"A", "B"}, {"3", "1"}, {"4", "1.5"}, {"5", "2.25"}},
			wantCol:  "B",
			wantKind: kind.Decimal,
		},
		{
			name:     "scientific_then_decimal",
			rows:     [][]any{{3, "1e5"}, {4, 1.5}, {5, 2.25}},
			want:     [][]string{{"A", "B"}, {"3", "100000"}, {"4", "1.5"}, {"5", "2.25"}},
			wantCol:  "B",
			wantKind: kind.Float,
		},
		{
			name:     "header_over_mixed_numeric",
			rows:     [][]any{{"x", "y"}, {3, 1}, {4, 1.5}},
			want:     [][]string{{"x", "y"}, {"3", "1"}, {"4", "1.5"}},
			wantCol:  "y",
			wantKind: kind.Decimal,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			const (
				sheet  = "Sheet1"
				handle = "@numeric_xlsx"
			)

			xf := excelize.NewFile()
			t.Cleanup(func() { assert.NoError(t, xf.Close()) })
			for i, row := range tc.rows {
				cell := fmt.Sprintf("A%d", i+1)
				r := row
				require.NoError(t, xf.SetSheetRow(sheet, cell, &r))
			}

			fp := filepath.Join(tu.TempDir(t), tc.name+".xlsx")
			require.NoError(t, xf.SaveAs(fp))

			ctx := context.Background()
			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("add", "--handle", handle, fp))

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("inspect", "--json", handle+"."+sheet))
			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
			col := tblMeta.Column(tc.wantCol)
			require.NotNil(t, col)
			require.Equal(t, tc.wantKind, col.Kind)

			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("--csv", handle+"."+sheet))
			require.Equal(t, tc.want, tr.BindCSV())
		})
	}
}

// TestHeaderDetectionParity verifies that the CSV and XLSX drivers reach
// the same header decision for the same values, written to the sheet as
// text cells. Both use driver.DetectHeaderRow. See #2078.
func TestHeaderDetectionParity(t *testing.T) {
	testCases := []struct {
		name string
		rows [][]string
		want [][]string
	}{
		{
			name: "number_over_text",
			rows: [][]string{{"42"}, {"Alice"}, {"Bob"}},
			want: [][]string{{"A"}, {"42"}, {"Alice"}, {"Bob"}},
		},
		{
			name: "mixed_date_layouts",
			rows: [][]string{{"2024/01/01"}, {"2024-01-02"}, {"2024-01-03"}},
			want: [][]string{{"A"}, {"2024/01/01"}, {"2024-01-02"}, {"2024-01-03"}},
		},
		{
			name: "blank_over_ints",
			rows: [][]string{{"", "1"}, {"2", "3"}, {"4", "5"}},
			want: [][]string{{"A", "B"}, {"", "1"}, {"2", "3"}, {"4", "5"}},
		},
		{
			name: "typed_over_blanks",
			rows: [][]string{{"1", "Alice"}, {"", "Bob"}, {"", "Cara"}},
			want: [][]string{{"A", "B"}, {"1", "Alice"}, {"", "Bob"}, {"", "Cara"}},
		},
		{
			name: "header",
			rows: [][]string{{"id", "name"}, {"1", "Alice"}, {"2", "Bob"}},
			want: [][]string{{"id", "name"}, {"1", "Alice"}, {"2", "Bob"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			const sheet = "Sheet1"
			ctx := context.Background()
			dir := tu.TempDir(t)

			var sb strings.Builder
			for _, row := range tc.rows {
				sb.WriteString(strings.Join(row, ",") + "\n")
			}
			csvPath := filepath.Join(dir, tc.name+".csv")
			require.NoError(t, os.WriteFile(csvPath, []byte(sb.String()), 0o600))

			xf := excelize.NewFile()
			t.Cleanup(func() { assert.NoError(t, xf.Close()) })
			for i, row := range tc.rows {
				for j, val := range row {
					if val == "" {
						continue
					}
					cell, err := excelize.CoordinatesToCellName(j+1, i+1)
					require.NoError(t, err)
					require.NoError(t, xf.SetCellStr(sheet, cell, val))
				}
			}
			xlsxPath := filepath.Join(dir, tc.name+".xlsx")
			require.NoError(t, xf.SaveAs(xlsxPath))

			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("add", csvPath, "--handle", "@parity_csv"))
			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("add", xlsxPath, "--handle", "@parity_xlsx"))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "@parity_csv.data"))
			require.Equal(t, tc.want, tr.BindCSV(), "csv")

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "@parity_xlsx."+sheet))
			require.Equal(t, tc.want, tr.BindCSV(), "xlsx")
		})
	}
}
