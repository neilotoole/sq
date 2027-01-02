package csv_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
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
	"golang.org/x/exp/maps"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/checksum"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestSmoke(t *testing.T) {
	t.Parallel()

	testCases := []string{sakila.CSVActor, sakila.TSVActor, sakila.CSVActorHTTP}

	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
			require.NoError(t, err)
			require.Equal(t, len(sakila.TblActorCols()), len(sink.RecMeta))
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))
		})
	}
}

func TestSakila_query(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		file      string
		wantCols  []string
		wantCount int
		wantKinds []kind.Kind
		wantRec0  record.Record
	}{
		{
			file:      sakila.TblActor,
			wantCols:  sakila.TblActorCols(),
			wantCount: sakila.TblActorCount,
			wantKinds: sakila.TblActorColKinds(),
			wantRec0: record.Record{
				int64(1), "PENELOPE", "GUINESS",
				time.Date(2006, time.February, 15, 4, 34, 33, 0, time.UTC),
			},
		},
		{
			file:      sakila.TblFilmActor,
			wantCols:  sakila.TblFilmActorCols(),
			wantCount: sakila.TblFilmActorCount,
			wantKinds: sakila.TblFilmActorColKinds(),
			wantRec0: record.Record{
				int64(1), int64(1),
				time.Date(2006, time.February, 15, 5, 5, 3, 0, time.UTC),
			},
		},
		{
			file:      sakila.TblPayment,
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

	for _, drvr := range []drivertype.Type{drivertype.CSV, drivertype.TSV} {
		t.Run(drvr.String(), func(t *testing.T) {
			t.Parallel()

			for _, tc := range testCases {
				t.Run(tc.file, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src := th.Add(&source.Source{
						Handle:   "@" + tc.file,
						Location: location.Parse(drvr, filepath.Join("testdata", "sakila-"+drvr.String(), tc.file+"."+drvr.String())),
					})

					sink, err := th.QuerySLQ(src.Handle+".data", nil)
					require.NoError(t, err)
					gotCols, gotKinds := sink.RecMeta.MungedNames(), sink.RecMeta.Kinds()
					require.Equal(t, tc.wantCols, gotCols)
					assert.Equal(t, tc.wantKinds, gotKinds)
					assert.Equal(t, tc.wantCount, len(sink.Recs))
					if tc.wantRec0 != nil {
						require.EqualValues(t, tc.wantRec0, sink.Recs[0])
					}
				})
			}
		})
	}
}

func TestQuerySQL_Count(t *testing.T) {
	t.Parallel()

	testCases := []string{sakila.CSVActor, sakila.TSVActor}
	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))

			sink, err = th.QuerySQL(src, nil, "SELECT COUNT(*) FROM data")
			require.NoError(t, err)
			require.EqualValues(t, int64(sakila.TblActorCount), sink.Result())
		})
	}
}

func TestEmptyAsNull(t *testing.T) {
	t.Parallel()

	// We've added a bunch of tu.OpenFileCount calls to debug
	// windows file close ordering issues. These should be
	// removed when done.

	t.Cleanup(func() {
		tu.OpenFileCount(t, true, "earliest cleanup (last exec)") // FIXME: delete this line
	})

	th := testh.New(t)
	tu.OpenFileCount(t, true, "top") // FIXME: delete this line

	sink, err := th.QuerySLQ(sakila.CSVAddress+`| .data | .[0:1]`, nil)
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	tu.OpenFileCount(t, true, "after sink") // FIXME: delete this line

	// phone is now restored to real phone numbers; CSV/TSV has no schema, so the
	// driver infers phone as int (it is text in the SQL schema). All other kinds
	// match the shared helper.
	require.Equal(t,
		[]string{"int", "text", "text", "text", "int", "int", "int", "datetime"},
		stringz.Strings(sink.RecMeta.Kinds()))

	ts, err := timez.ParseTimestampUTC("2006-02-15T04:45:30Z")
	require.NoError(t, err)

	rec0 := sink.Recs[0]
	want := []any{
		int64(1),
		"47 MySakila Drive",
		nil,
		"Alberta",
		int64(300),
		nil,
		nil,
		ts,
	}

	for i := range want {
		require.EqualValues(t, want[i], rec0[i], "field [%d]", i)
	}
	tu.OpenFileCount(t, true, "bottom") // FIXME: delete this line
}

func TestIngest_DuplicateColumns(t *testing.T) {
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil)

	err := tr.Exec(
		"add", filepath.Join("testdata", "actor_duplicate_cols.csv"),
		"--handle", "@actor_dup",
	)
	require.NoError(t, err)

	tr = testrun.New(ctx, t, tr).Hush()
	err = tr.Exec("--csv", ".data")
	require.NoError(t, err)
	wantHeaders := []string{"actor_id", "first_name", "last_name", "last_update", "actor_id_1"}
	data := tr.BindCSV()
	gotOut := tr.OutString()
	_ = gotOut
	require.Equal(t, wantHeaders, data[0])

	// Make sure the data is correct
	require.Len(t, data, sakila.TblActorCount+1) // +1 for header row
	wantFirstDataRecord := []string{"1", "PENELOPE", "GUINESS", "2006-02-15T04:34:33Z", "1"}
	require.Equal(t, wantFirstDataRecord, data[1])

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
	require.NoError(t, tr.Exec("--csv", ".data"))
	wantHeaders = []string{"x_actor_id", "x_first_name", "x_last_name", "x_last_update", "x_actor_id_1"}
	data = tr.BindCSV()
	require.Equal(t, wantHeaders, data[0])
}

// TestIngest_BOM verifies that a leading UTF-8 byte order mark (as written by
// Excel's "CSV UTF-8" export) is not treated as part of the first column name.
func TestIngest_BOM(t *testing.T) {
	const bom = "\xef\xbb\xbf"

	testCases := []struct {
		name    string
		file    string
		content string
	}{
		{"csv", "bom.csv", bom + "id,name\n1,alice\n2,bob\n"},
		{"csv_quoted_header", "bom_quoted.csv", bom + "\"id\",\"name\"\n1,alice\n2,bob\n"},
		{"tsv", "bom.tsv", bom + "id\tname\n1\talice\n2\tbob\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), tc.file)
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil)
			require.NoError(t, tr.Exec("add", fp, "--handle", "@bom"))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", ".data"))
			data := tr.BindCSV()
			require.Equal(t, [][]string{{"id", "name"}, {"1", "alice"}, {"2", "bob"}}, data)
		})
	}
}

// TestIngest_Empty verifies that an empty CSV or TSV source yields an
// error, not a panic, including when the header row is explicitly specified.
func TestIngest_Empty(t *testing.T) {
	testCases := []struct {
		name    string
		file    string
		content string
		args    []string
	}{
		{"csv", "empty.csv", "", nil},
		{"tsv", "empty.tsv", "", nil},
		{"csv_header", "empty_header.csv", "", []string{"--ingest.header"}},
		{"csv_newline", "newline.csv", "\n", nil},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), tc.file)
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil)
			args := append([]string{"add", fp, "--handle", "@empty"}, tc.args...)
			require.NoError(t, tr.Exec(args...))

			tr = testrun.New(ctx, t, tr).Hush()
			err := tr.Exec("--csv", ".data")
			require.Error(t, err)
			require.True(t, errz.Has[driver.EmptyDataError](err), "got: %v", err)
		})
	}
}

// TestIngest_HeaderOnly verifies that a CSV or TSV source holding only a
// header row, with --ingest.header set, ingests as an empty table whose
// columns are named from the header and have kind text. See #1414.
func TestIngest_HeaderOnly(t *testing.T) {
	testCases := []struct {
		name    string
		file    string
		content string
	}{
		{"csv", "header_only.csv", "a,b\n"},
		{"csv_no_trailing_newline", "header_only_nonl.csv", "a,b"},
		{"csv_crlf", "header_only_crlf.csv", "a,b\r\n"},
		{"tsv", "header_only.tsv", "a\tb\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), tc.file)
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil)
			require.NoError(t, tr.Exec("add", fp, "--handle", "@hdr", "--ingest.header"))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("inspect", "--json", "@hdr.data"))
			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
			require.Equal(t, new(int64(0)), tblMeta.RowCount)
			require.Len(t, tblMeta.Columns, 2)
			for i, wantName := range []string{"a", "b"} {
				require.Equal(t, wantName, tblMeta.Columns[i].Name)
				require.Equal(t, kind.Text, tblMeta.Columns[i].Kind)
			}

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--json", ".data"))
			require.Empty(t, tr.BindSliceMap())
		})
	}
}

// TestIngest_SampleSizeOne verifies that with ingest.sample-size set to 1 and
// --ingest.header, the header row does not use up the sample: column kinds
// are still detected from the data, and a header-only source still ingests as
// an empty table.
func TestIngest_SampleSizeOne(t *testing.T) {
	testCases := []struct {
		name      string
		file      string
		content   string
		wantKinds []kind.Kind
		wantRows  int64
	}{
		{"csv", "data.csv", "a,b\n1,x\n10,y\n9,z\n", []kind.Kind{kind.Int, kind.Text}, 3},
		{"tsv", "data.tsv", "a\tb\n1\tx\n10\ty\n9\tz\n", []kind.Kind{kind.Int, kind.Text}, 3},
		{"csv_header_only", "header_only.csv", "a,b\n", []kind.Kind{kind.Text, kind.Text}, 0},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), tc.file)
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil)
			require.NoError(t, tr.Exec("add", fp, "--handle", "@s1", "--ingest.header"))
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "set", "--src", "@s1",
				driver.OptIngestSampleSize.Key(), "1"))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("inspect", "--json", "@s1.data"))
			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
			require.Equal(t, new(tc.wantRows), tblMeta.RowCount)
			require.Len(t, tblMeta.Columns, len(tc.wantKinds))
			for i, wantKind := range tc.wantKinds {
				require.Equal(t, wantKind, tblMeta.Columns[i].Kind, "column %s", tblMeta.Columns[i].Name)
			}
		})
	}
}

// TestIngest_NumberPrecision checks both header detection and storage of
// numbers that would round in a numeric column (gh1517).
func TestIngest_NumberPrecision(t *testing.T) {
	for _, format := range []string{"csv", "tsv"} {
		for _, size := range []int{1, 100} {
			t.Run(format+"/"+strconv.Itoa(size), func(t *testing.T) {
				input := "a,b,c\n" +
					"12345678901234567890123,0.1234567890123456,1e3\n" +
					"0.1234567890123456789,0.1234567890123456789,-1.234567890123456789e+12\n" +
					"1.5,2,3\n"
				if format == "tsv" {
					input = strings.ReplaceAll(input, ",", "\t")
				}
				tr := testrun.New(t.Context(), t, nil).Hush()
				require.NoError(t, tr.Exec("config", "set", driver.OptIngestSampleSize.Key(), strconv.Itoa(size)))
				tr = testrun.New(t.Context(), t, tr).Hush().PipeStdin(input)
				args := []string{"--ingest.driver", format, "--csv", ".data"}
				wantC := "1e3"
				if size == 1 {
					args = append(args, "--ingest.header")
					// The first value was stored as REAL before widening.
					wantC = "1000"
				}
				require.NoError(t, tr.Exec(args...))
				require.Equal(t, [][]string{
					{"a", "b", "c"},
					{"12345678901234567890123", "0.1234567890123456", wantC},
					{"0.1234567890123456789", "0.1234567890123456789", "-1.234567890123456789e+12"},
					{"1.5", "2", "3"},
				}, tr.BindCSV())
			})
		}
	}
}

func TestIngest_DistinctDecimals(t *testing.T) {
	const input = "a\n-2175.9952394839715\n-2175.9952394839716\n"
	for _, size := range []int{0, 1} {
		kinds, rows := ingestCSVKindsData(t, input, size)
		require.Equal(t, []kind.Kind{kind.Text}, kinds)
		require.Equal(t, [][]string{{"-2175.9952394839715"}, {"-2175.9952394839716"}}, rows)
	}
}

func TestIngest_DuckDBDecimal(t *testing.T) {
	for _, size := range []string{"100", "1"} {
		t.Run(size, func(t *testing.T) {
			ctx := t.Context()
			tr := testrun.New(ctx, t, nil).Hush().UseDuckDBScratch()
			require.NoError(t, tr.Exec("config", "set", driver.OptIngestSampleSize.Key(), size))
			run := testrun.New(ctx, t, tr).Hush().PipeStdin("a,b\n1,1.5\n12345678901234567890123,0.1234567890123456789\n0,1.5\n")
			require.NoError(t, run.Exec("--ingest.driver", "csv", "--ingest.header", "--csv", "--header=false",
				".data | sum(.a), min(.b), max(.b)"))
			require.Equal(t, [][]string{{"12345678901234567890124", "0.1234567890123456789", "1.5"}}, run.BindCSV())
		})
	}
}

// TestIngest_NumericHeader checks automatic header detection when a column
// of numbers needs text storage to preserve a large integer (gh1486).
func TestIngest_NumericHeader(t *testing.T) {
	const input = "1e3,Alice\n1e3,Bob\n9007199254740993,Carol\n"
	want := [][]string{
		{"A", "B"},
		{"1e3", "Alice"},
		{"1e3", "Bob"},
		{"9007199254740993", "Carol"},
	}
	wantHeader := slices.Concat([][]string{{"amount", "name"}}, want[1:])

	// After "1e3" rules out Decimal, n parses as a finite Float.
	// Sampled alone, it rounds to infinity in the Decimal check.
	n := "17976931348623158079" + strings.Repeat("0", 289)
	rounding := input + n + ",Dave\n"
	wantRounding := slices.Concat(want, [][]string{{n, "Dave"}})

	for _, tc := range []struct {
		name, format, data string
		want               [][]string
	}{
		{"csv", "csv", input, want},
		{"tsv", "tsv", input, want},
		{"header", "csv", "amount,name\n" + input, wantHeader},
		{"tsv_header", "tsv", "amount,name\n" + input, wantHeader},
		{"csv_rounding", "csv", rounding, wantRounding},
		{"tsv_rounding", "tsv", rounding, wantRounding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.data
			if tc.format == "tsv" {
				data = strings.ReplaceAll(data, ",", "\t")
			}
			tr := testrun.New(t.Context(), t, nil).Hush().PipeStdin(data)
			require.NoError(t, tr.Exec("--ingest.driver", tc.format, "--csv", ".data"))
			require.Equal(t, tc.want, tr.BindCSV())
		})
	}
}

// TestIngest_NumericHeaderOverflow checks that a number outside float64
// range followed by empty cells doesn't turn the first row into a header.
func TestIngest_NumericHeaderOverflow(t *testing.T) {
	nines := strings.Repeat("9", 309)
	for _, tc := range []struct {
		name, format, value string
	}{
		{"csv_exponent", "csv", "1e309"},
		{"tsv_exponent", "tsv", "1e309"},
		{"csv_integer", "csv", nines},
		{"tsv_integer", "tsv", nines},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.value + ",Alice\n,Bob\n,Carol\n"
			if tc.format == "tsv" {
				input = strings.ReplaceAll(input, ",", "\t")
			}
			tr := testrun.New(t.Context(), t, nil).Hush().PipeStdin(input)
			require.NoError(t, tr.Exec("--ingest.driver", tc.format, "--csv", ".data"))
			require.Equal(t, [][]string{
				{"A", "B"},
				{tc.value, "Alice"},
				{"", "Bob"},
				{"", "Carol"},
			}, tr.BindCSV())
		})
	}
}

// TestIngest_MidstreamWiden checks both the row that changes the kind and
// later rows. SQLite would convert the number-like strings on insert if the
// column still had its sampled kind (gh1486).
func TestIngest_MidstreamWiden(t *testing.T) {
	testCases := []struct {
		name   string
		format string
		input  string
		want   [][]string
	}{
		{"int", "csv", "a\n1\nword\n0002\n", [][]string{{"1"}, {"word"}, {"0002"}}},
		{
			// Both integers fit in float64, but SQLite rounds them when
			// converting an intermediate REAL column to TEXT.
			"large_integers", "csv", "a,b\n4611686018427387904,2\n3,-4611686018427387904\n1e3,1e3\nword,word\n",
			[][]string{{"4611686018427387904", "2"}, {"3", "-4611686018427387904"}, {"1e3", "1e3"}, {"word", "word"}},
		},
		{
			"date", "csv", "a\n2025-01-01\n2025-01-02\n007\n1e5\n",
			[][]string{{"2025-01-01"}, {"2025-01-02"}, {"007"}, {"1e5"}},
		},
		{
			"both_columns", "tsv", "a\tb\n1\t2025-01-01\nword\t007\n0002\t1e5\n",
			[][]string{{"1", "2025-01-01"}, {"word", "007"}, {"0002", "1e5"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("config", "set", driver.OptIngestSampleSize.Key(), "1"))
			tr = testrun.New(ctx, t, tr).Hush().PipeStdin(tc.input)
			require.NoError(t, tr.Exec("--ingest.driver", tc.format, "--ingest.header", "--csv", "--header=false", ".data"))
			require.Equal(t, tc.want, tr.BindCSV())
		})
	}
}

// TestIngest_MidstreamWidenBatch changes kind on each of the last two rows
// of a batch and the first two of the next. SQLite batches 500 values, so
// a single column gives 500 rows per batch.
func TestIngest_MidstreamWidenBatch(t *testing.T) {
	const batchSize = 500
	for _, before := range []int{batchSize - 2, batchSize - 1, batchSize, batchSize + 1} {
		t.Run(strconv.Itoa(before), func(t *testing.T) {
			var input strings.Builder
			input.WriteString("a\n")
			for i := 1; i <= before; i++ {
				fmt.Fprintln(&input, i)
			}
			input.WriteString("word\n")
			for i := 1; i <= batchSize; i++ {
				fmt.Fprintf(&input, "%04d\n", i)
			}

			kinds, rows := ingestCSVKindsData(t, input.String(), 1)
			require.Equal(t, []kind.Kind{kind.Text}, kinds)
			want := strings.Split(strings.TrimSuffix(input.String(), "\n"), "\n")[1:]
			require.Len(t, rows, len(want))
			for i, val := range want {
				require.Equal(t, []string{val}, rows[i], "row %d", i+1)
			}
		})
	}
}

// TestIngest_LateValue verifies that a value after the sample that doesn't fit
// its column's detected kind changes the column's kind, instead of being stored
// in a column it doesn't fit, which made every query of the source fail with a
// scan error. Each case is ingested with ingest.sample-size set to 1, so that
// only the first row is sampled, and must produce the same kinds as when every
// row is sampled, and the same data, unless the case sets lossyData.
func TestIngest_LateValue(t *testing.T) {
	testCases := []struct {
		name      string
		content   string
		wantKinds []kind.Kind
		// lossyData, if set, is the data ingested with sample size 1, where
		// it differs from the data ingested with every row sampled. The
		// input is read once, so values inserted before the column widened
		// keep their conversion to the sampled kind.
		lossyData [][]string
	}{
		{"int_then_decimal", "a\n1\n2\n1.5\n", []kind.Kind{kind.Decimal}, nil},
		{"int_then_exponent", "a\n1\n2\n1e3\n", []kind.Kind{kind.Float}, nil},
		{"bigint_then_exponent", "a\n2\n9007199254740993\n1e3\n", []kind.Kind{kind.Text}, nil},
		{"int_then_text", "a\n1\n2\nabc\n", []kind.Kind{kind.Text}, nil},
		{"leading_zero_then_text", "a\n0001\nfoo\n", []kind.Kind{kind.Text}, [][]string{{"1"}, {"foo"}}},
		{"decimal_then_text", "a\n1.5\n2.5\nabc\n", []kind.Kind{kind.Text}, nil},
		{"bool_then_text", "a\ntrue\nfalse\nabc\n", []kind.Kind{kind.Text}, nil},
		// "yes" and "no" are inserted as "true" and "false", which a bool
		// column can be read as.
		{"bool_spelled_yes", "a\nyes\nno\n", []kind.Kind{kind.Bool}, nil},
		{
			"bool_spelled_yes_then_text", "a\nyes\nno\nmaybe\n",
			[]kind.Kind{kind.Text},
			[][]string{{"true"}, {"false"}, {"maybe"}},
		},
		{"date_then_text", "a\n2025-01-01\nunknown\n", []kind.Kind{kind.Text}, nil},
		// The sampled value fits a layout that requires "Z", and the later
		// one a more general layout that parses both.
		{
			"datetime_offset", "a\n2025-01-01T00:00:00Z\n2025-01-02T01:00:00+01:00\n",
			[]kind.Kind{kind.Datetime},
			nil,
		},
		// The first value, inserted while the column was datetime, keeps its
		// offset. IST isn't a known abbreviation.
		{
			"datetime_zone_then_unknown", "a\n02 Jan 20 13:14 EST\n02 Jan 20 13:14 IST\n",
			[]kind.Kind{kind.Text},
			[][]string{{"2020-01-02 13:14:00-05:00"}, {"02 Jan 20 13:14 IST"}},
		},
		{"blank_then_int", "a,b\n,1\n42,2\n", []kind.Kind{kind.Int, kind.Int}, nil},
		{"blank_then_bool", "a,b\n,1\nyes,2\nno,3\n", []kind.Kind{kind.Bool, kind.Int}, nil},
		{"blank_then_date", "a,b\n,1\n02 Jan 2025,2\n03 Jan 2025,3\n", []kind.Kind{kind.Date, kind.Int}, nil},
		{"int_then_bool", "a\n1\nyes\nno\n", []kind.Kind{kind.Bool}, nil},
		{
			"bool_text_then_yes", "a\nyes\nmaybe\nyes\n",
			[]kind.Kind{kind.Text},
			[][]string{{"true"}, {"maybe"}, {"yes"}},
		},
		{"int_fits", "a\n1\n2\n3\n", []kind.Kind{kind.Int}, nil},
		{"decimal_then_inf", "a\n1.5\n2.5\nInf\n", []kind.Kind{kind.Text}, nil},
		{"int_then_binary_exponent", "a\n1\n2\n1p2\n", []kind.Kind{kind.Text}, nil},
		{"int_then_out_of_range", "a\n1\n2\n" + strings.Repeat("9", 309) + "\n", []kind.Kind{kind.Text}, nil},
		// The UUID, inserted while the column was uuid, keeps its conversion
		// to lowercase. 00123 is kept as text, not stored as the integer 123.
		{
			"uuid_then_text", "a\nF47AC10B-58CC-4372-A567-0E02B2C3D479\n00123\n",
			[]kind.Kind{kind.Text},
			[][]string{{"f47ac10b-58cc-4372-a567-0e02b2c3d479"}, {"00123"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			wantKinds, wantData := ingestCSVKindsData(t, tc.content, 0)
			require.Equal(t, tc.wantKinds, wantKinds)

			gotKinds, gotData := ingestCSVKindsData(t, tc.content, 1)
			require.Equal(t, wantKinds, gotKinds)
			if tc.lossyData != nil {
				require.NotEqual(t, wantData, tc.lossyData)
				wantData = tc.lossyData
			}
			require.Equal(t, wantData, gotData)
		})
	}
}

// TestIngest_BoolFilter verifies that a filter on a boolean column matches,
// however the file spells true and false (#2552).
func TestIngest_BoolFilter(t *testing.T) {
	testCases := []struct {
		name        string
		yes, no     string
		firstActive string // The active value of the first row, if not blank.
		args        []string
	}{
		{name: "lower", yes: "true", no: "false"},
		{name: "upper", yes: "TRUE", no: "FALSE"},
		{name: "title", yes: "True", no: "False"},
		{name: "lower_letter", yes: "t", no: "f"},
		{name: "upper_letter", yes: "T", no: "F"},
		{name: "yes_no", yes: "yes", no: "no"},
		{name: "y_n", yes: "Y", no: "N"},
		{name: "on_off", yes: "on", no: "off"},
		{name: "mixed", yes: "TRUE", no: "n"},
		{name: "mixed_with_digits", yes: "1", no: "false"},
		// With a sample of one row, the column's kind changes to bool later.
		{name: "late_after_blank", yes: "yes", no: "F", args: []string{"--ingest.sample-size=1"}},
		{name: "late_after_int", yes: "yes", no: "F", firstActive: "1", args: []string{"--ingest.sample-size=1"}},
		{name: "blank_not_null", yes: "yes", no: "F", args: []string{"--driver.csv.empty-as-null=false"}},
	}

	for ext, sep := range map[string]string{"csv": ",", "tsv": "\t"} {
		for _, tc := range testCases {
			t.Run(tu.Name(ext, tc.name), func(t *testing.T) {
				rows := [][]string{
					{"name", "active"}, {"x", tc.firstActive}, {"a", tc.yes}, {"b", tc.no}, {"c", tc.yes}, {"d", ""},
				}
				var sb strings.Builder
				for _, row := range rows {
					sb.WriteString(strings.Join(row, sep) + "\n")
				}
				fp := filepath.Join(tu.TempDir(t), "data."+ext)
				require.NoError(t, os.WriteFile(fp, []byte(sb.String()), 0o600))

				ctx := context.Background()
				tr := testrun.New(ctx, t, nil).Hush()
				require.NoError(t, tr.Exec("add", fp, "--handle", "@bool_filter", "--ingest.header"))
				for _, arg := range tc.args {
					key, val, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
					tr = testrun.New(ctx, t, tr)
					require.NoError(t, tr.Exec("config", "set", "--src", "@bool_filter", key, val))
				}

				query := func(q string) string {
					tr = testrun.New(ctx, t, tr).Hush()
					require.NoError(t, tr.Exec("--csv", "--header=false", "@bool_filter.data | "+q))
					return strings.Join(strings.Fields(tr.Out.String()), " ")
				}

				wantTrue := "a c"
				wantSum := "2"
				if tc.firstActive == "1" {
					wantTrue, wantSum = "x a c", "3"
				}
				require.Equal(t, wantTrue, query("where(.active == true) | .name"))
				require.Equal(t, wantTrue, query("where(.active) | .name"))
				require.Equal(t, "b", query("where(.active == false) | .name"))
				require.Equal(t, "b", query("where(!.active) | .name"))
				require.Equal(t, wantSum, query("sum(.active)"))
			})
		}
	}
}

// TestIngest_LateValueBoolSpelling verifies that if a value after the sample
// changes a boolean column to text, the earlier values keep the spelling that
// they have in the file, other than those such as "yes" that were converted.
func TestIngest_LateValueBoolSpelling(t *testing.T) {
	const content = "a\nTRUE\nF\nTrue\n0\nf\nmaybe\n"
	for _, sampleSize := range []int{0, 1} {
		kinds, data := ingestCSVKindsData(t, content, sampleSize)
		require.Equal(t, []kind.Kind{kind.Text}, kinds)
		require.Equal(t, [][]string{{"TRUE"}, {"F"}, {"True"}, {"0"}, {"f"}, {"maybe"}}, data)
	}
}

// TestIngest_LateValueBlankNotNull verifies that with empty-as-null off, a
// column of blanks that widens to int after the sample holds null for each
// blank, as when every row is sampled. Otherwise the blanks, inserted while
// the column was text, couldn't be read as int.
func TestIngest_LateValueBlankNotNull(t *testing.T) {
	const content = "a,b\n1,\n2,\n3,42\n"
	optArg := "--" + csv.OptEmptyAsNull.Key() + "=false"

	wantKinds, wantData := ingestCSVKindsData(t, content, 0, optArg)
	require.Equal(t, []kind.Kind{kind.Int, kind.Int}, wantKinds)

	gotKinds, gotData := ingestCSVKindsData(t, content, 1, optArg)
	require.Equal(t, wantKinds, gotKinds)
	require.Equal(t, wantData, gotData)
}

// TestIngest_LateValueStdin verifies that a source piped on stdin, which is
// read once, ingests when a value after the sample changes a column's kind.
// The values inserted before the change keep their conversion to the sampled
// kind: "0001" becomes "1".
func TestIngest_LateValueStdin(t *testing.T) {
	ctx := context.Background()

	var sb strings.Builder
	sb.WriteString("name,code,n\n")
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&sb, "n%d,%04d,%d\n", i, i, i)
	}
	sb.WriteString("n11,foo,11\n")

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("config", "set", driver.OptIngestSampleSize.Key(), "1"))

	tr = testrun.New(ctx, t, tr).Hush().PipeStdin(sb.String())
	require.NoError(t, tr.Exec("--ingest.header", "--csv", "--header=false", ".data | .code"))

	got := tr.BindCSV()
	require.Len(t, got, 11)
	require.Equal(t, []string{"1"}, got[0])
	require.Equal(t, []string{"foo"}, got[10])
}

// TestIngest_LateValueNewlineInHeader verifies that a value after the sample
// can widen a column when a column name contains a newline, whether or not it's
// the widened column.
func TestIngest_LateValueNewlineInHeader(t *testing.T) {
	testCases := []struct {
		name     string
		content  string
		wantCols []string
		wantData [][]string
	}{
		{
			name:     "other_column",
			content:  "id,\"na\nme\"\n1,x\n2,y\noops,z\n",
			wantCols: []string{"id", "na\nme"},
			wantData: [][]string{{"1", "x"}, {"2", "y"}, {"oops", "z"}},
		},
		{
			name:     "widened_column",
			content:  "\"i\nd\",name\n1,x\n2,y\noops,z\n",
			wantCols: []string{"i\nd", "name"},
			wantData: [][]string{{"1", "x"}, {"2", "y"}, {"oops", "z"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			handle := "@newline_" + stringz.Uniq8()
			fp := filepath.Join(tu.TempDir(t), "data.csv")
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("add", fp, "--handle", handle, "--ingest.header"))
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "set", "--src", handle,
				driver.OptIngestSampleSize.Key(), "1"))

			// A panic while widening the column hangs the ingest, and canceling
			// ctx doesn't end it. So run it in a goroutine, and stop waiting.
			tr = testrun.New(ctx, t, tr).Hush()
			errCh := make(chan error, 1)
			go func() { errCh <- tr.Exec("inspect", "--json", handle+".data") }()
			select {
			case err := <-errCh:
				require.NoError(t, err)
			case <-time.After(30 * time.Second):
				require.FailNow(t, "ingest didn't finish")
			}

			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
			require.Len(t, tblMeta.Columns, len(tc.wantCols))
			for i, wantCol := range tc.wantCols {
				require.Equal(t, wantCol, tblMeta.Columns[i].Name)
				require.Equal(t, kind.Text, tblMeta.Columns[i].Kind)
			}

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "--header=false", handle+".data"))
			require.Equal(t, tc.wantData, tr.BindCSV())
		})
	}
}

// inventoryCSV is the example of #1886: IDs that look numeric, some of which
// differ only by leading zeros.
const inventoryCSV = `ExternalID,Quantity,Item
001,6,Bolt
1,14,Nut
010,6,Washer
10,14,Screw
9876543210987654,8,Pin
`

// TestIngest_TextColumns_Stdin verifies that a column named by
// driver.csv.text-columns keeps its values as they are in CSV data piped on
// stdin, while the kinds of the other columns are still detected.
func TestIngest_TextColumns_Stdin(t *testing.T) {
	ctx := context.Background()
	optArg := "--" + csv.OptTextColumns.Key() + "=ExternalID"

	tr := testrun.New(ctx, t, nil).Hush().PipeStdin(inventoryCSV)
	require.NoError(t, tr.Exec("inspect", "--json", optArg))
	srcMeta := &metadata.Source{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), srcMeta))
	tblMeta := srcMeta.Table(source.MonotableName)
	require.NotNil(t, tblMeta)
	require.Equal(t, kind.Text, tblMeta.Column("ExternalID").Kind)
	require.Equal(t, kind.Int, tblMeta.Column("Quantity").Kind)
	require.Equal(t, kind.Text, tblMeta.Column("Item").Kind)

	tr = testrun.New(ctx, t, nil).Hush().PipeStdin(inventoryCSV)
	require.NoError(t, tr.Exec("--csv", "--header=false", optArg, ".data"))
	require.Equal(t, [][]string{
		{"001", "6", "Bolt"},
		{"1", "14", "Nut"},
		{"010", "6", "Washer"},
		{"10", "14", "Screw"},
		{"9876543210987654", "8", "Pin"},
	}, tr.BindCSV())
}

// TestIngest_TextColumns_Join verifies that a join on a column named by
// driver.csv.text-columns tells 001 from 1. When the column is detected as
// int, both are stored as 1, and order 001 matches both Bolt and Nut.
func TestIngest_TextColumns_Join(t *testing.T) {
	ctx := context.Background()
	dir := tu.TempDir(t)
	invPath := filepath.Join(dir, "inventory.csv")
	ordPath := filepath.Join(dir, "orders.csv")
	require.NoError(t, os.WriteFile(invPath, []byte(inventoryCSV), 0o600))
	require.NoError(t, os.WriteFile(ordPath, []byte("ExternalID,Ordered\n001,3\n10,5\n"), 0o600))

	optArg := "--" + csv.OptTextColumns.Key() + "=ExternalID"
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", invPath, "--handle", "@inv", optArg))
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("add", ordPath, "--handle", "@ord", optArg))

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", "--header=false",
		"@inv.data | join(@ord.data, .ExternalID) | .Item, .Ordered | order_by(.Item)"))
	require.Equal(t, [][]string{{"Bolt", "3"}, {"Screw", "5"}}, tr.BindCSV())
}

// TestIngest_TextColumns verifies driver.csv.text-columns against kind
// detection and widening, a header-less file, and a list of names.
func TestIngest_TextColumns(t *testing.T) {
	testCases := []struct {
		name       string
		content    string
		textCols   string
		sampleSize int
		noHeader   bool
		wantKinds  []kind.Kind
		wantData   [][]string
	}{
		{
			name:      "one_of_two",
			content:   "a,b\n001,1\n002,2\n",
			textCols:  "a",
			wantKinds: []kind.Kind{kind.Text, kind.Int},
			wantData:  [][]string{{"001", "1"}, {"002", "2"}},
		},
		{
			name:      "list_with_spaces",
			content:   "a,b,c\n001,002,3\n",
			textCols:  " a , b ,",
			wantKinds: []kind.Kind{kind.Text, kind.Text, kind.Int},
			wantData:  [][]string{{"001", "002", "3"}},
		},
		{
			// Values after the sample that would widen a detected column to
			// decimal don't change a text column, nor the values inserted
			// before them.
			name:       "late_values",
			content:    "a,b\n0001,1\n1.5,2\n2.50,3\n",
			textCols:   "a",
			sampleSize: 1,
			wantKinds:  []kind.Kind{kind.Text, kind.Int},
			wantData:   [][]string{{"0001", "1"}, {"1.5", "2"}, {"2.50", "3"}},
		},
		{
			name:      "other_kinds",
			content:   "a,b,c\ntrue,2025-01-01,F47AC10B-58CC-4372-A567-0E02B2C3D479\n",
			textCols:  "a,b,c",
			wantKinds: []kind.Kind{kind.Text, kind.Text, kind.Text},
			wantData:  [][]string{{"true", "2025-01-01", "F47AC10B-58CC-4372-A567-0E02B2C3D479"}},
		},
		{
			name:      "no_header",
			content:   "001,1\n002,2\n",
			textCols:  "A",
			noHeader:  true,
			wantKinds: []kind.Kind{kind.Text, kind.Int},
			wantData:  [][]string{{"001", "1"}, {"002", "2"}},
		},
		{
			name:      "header_only",
			content:   "a,b\n",
			textCols:  "b",
			wantKinds: []kind.Kind{kind.Text, kind.Text},
			wantData:  [][]string{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			handle := "@text_" + stringz.Uniq8()
			fp := filepath.Join(tu.TempDir(t), "data.csv")
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("add", fp, "--handle", handle,
				"--ingest.header="+strconv.FormatBool(!tc.noHeader),
				"--"+csv.OptTextColumns.Key()+"="+tc.textCols))
			if tc.sampleSize != 0 {
				tr = testrun.New(ctx, t, tr)
				require.NoError(t, tr.Exec("config", "set", "--src", handle,
					driver.OptIngestSampleSize.Key(), strconv.Itoa(tc.sampleSize)))
			}

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("inspect", "--json", handle+".data"))
			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
			gotKinds := make([]kind.Kind, len(tblMeta.Columns))
			for i, col := range tblMeta.Columns {
				gotKinds[i] = col.Kind
			}
			require.Equal(t, tc.wantKinds, gotKinds)

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", "--header=false", handle+".data"))
			gotData := tr.BindCSV()
			if len(tc.wantData) == 0 {
				require.Empty(t, gotData)
				return
			}
			require.Equal(t, tc.wantData, gotData)
		})
	}
}

// TestIngest_TextColumns_Empty verifies that an empty field in a column named
// by driver.csv.text-columns is ingested per driver.csv.empty-as-null: as NULL
// by default, or as an empty string.
func TestIngest_TextColumns_Empty(t *testing.T) {
	const content = "a,b\n001,1\n,2\n"
	testCases := []struct {
		emptyAsNull bool
		want        any
	}{
		{true, nil},
		{false, ""},
	}

	for _, tc := range testCases {
		t.Run("empty-as-null="+strconv.FormatBool(tc.emptyAsNull), func(t *testing.T) {
			ctx := context.Background()
			tr := testrun.New(ctx, t, nil).Hush().PipeStdin(content)
			// The input is too short for sq to detect that it's CSV.
			require.NoError(t, tr.Exec("--json", "--ingest.driver=csv",
				"--"+csv.OptTextColumns.Key()+"=a",
				"--"+csv.OptEmptyAsNull.Key()+"="+strconv.FormatBool(tc.emptyAsNull),
				".data"))
			var rows []map[string]any
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &rows))
			require.Len(t, rows, 2)
			require.Equal(t, "001", rows[0]["a"])
			require.Equal(t, tc.want, rows[1]["a"])
		})
	}
}

// TestIngest_TextColumns_NoSuchColumn verifies that a name in
// driver.csv.text-columns that isn't a column is an error that names it and
// lists the columns.
func TestIngest_TextColumns_NoSuchColumn(t *testing.T) {
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush().PipeStdin(inventoryCSV)
	err := tr.Exec("--csv", "--"+csv.OptTextColumns.Key()+"=ExternalId", ".data")
	require.Error(t, err)
	require.Contains(t, err.Error(), "{ExternalId}")
	require.Contains(t, err.Error(), "ExternalID, Quantity, Item")
}

// TestIngest_TextColumns_Cache verifies that setting driver.csv.text-columns
// on a source that was already ingested and cached ingests it again, into a
// new cache, rather than using the cached ingest in which the column is int.
func TestIngest_TextColumns_Cache(t *testing.T) {
	ctx := context.Background()
	const handle = "@inv_cache"
	fp := filepath.Join(tu.TempDir(t), "inventory.csv")
	require.NoError(t, os.WriteFile(fp, []byte(inventoryCSV), 0o600))

	// cacheDB returns the path of the source's cache DB, which must exist.
	cacheDB := func(tr *testrun.TestRun) string {
		t.Helper()
		src, err := tr.Run.Config.Collection.Get(handle)
		require.NoError(t, err)
		_, dbPath, _, err := tr.Run.Files.CachePaths(src)
		require.NoError(t, err)
		require.FileExists(t, dbPath)
		return dbPath
	}

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", fp, "--handle", handle))
	require.Equal(t, kind.Int, inspectColKind(t, tr, handle, "ExternalID"))
	intCacheDB := cacheDB(tr)

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("config", "set", "--src", handle, csv.OptTextColumns.Key(), "ExternalID"))
	require.Equal(t, kind.Text, inspectColKind(t, tr, handle, "ExternalID"))
	require.NotEqual(t, intCacheDB, cacheDB(tr))

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", "--header=false", handle+".data | .ExternalID"))
	require.Equal(t, [][]string{{"001"}, {"1"}, {"010"}, {"10"}, {"9876543210987654"}}, tr.BindCSV())
}

// ingestCSVKindsData ingests content as a CSV source with a header row, and
// returns the kinds of its columns, and its data as CSV records. If sampleSize
// is non-zero, it sets ingest.sample-size on the source.
func ingestCSVKindsData(t *testing.T, content string, sampleSize int, addArgs ...string) ([]kind.Kind, [][]string) {
	t.Helper()
	ctx := context.Background()
	// A distinct handle per ingest keeps one ingest from reusing another's
	// cached result.
	handle := "@late_" + stringz.Uniq8()
	fp := filepath.Join(tu.TempDir(t), "data.csv")
	require.NoError(t, os.WriteFile(fp, []byte(content), 0o600))

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec(append([]string{"add", fp, "--handle", handle, "--ingest.header"}, addArgs...)...))
	if sampleSize != 0 {
		tr = testrun.New(ctx, t, tr)
		require.NoError(t, tr.Exec("config", "set", "--src", handle,
			driver.OptIngestSampleSize.Key(), strconv.Itoa(sampleSize)))
	}

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("inspect", "--json", handle+".data"))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	kinds := make([]kind.Kind, len(tblMeta.Columns))
	for i, col := range tblMeta.Columns {
		kinds[i] = col.Kind
	}

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", "--header=false", handle+".data"))
	return kinds, tr.BindCSV()
}

// TestIngest_SampleSizeMax verifies that the largest accepted
// ingest.sample-size works, with or without an explicit header: the header
// adjustment must not overflow, and the sample buffer must not be
// preallocated from the configured size.
func TestIngest_SampleSizeMax(t *testing.T) {
	testCases := []struct {
		name     string
		args     []string
		content  string
		wantRows int64
	}{
		{"header", []string{"--ingest.header"}, "a,b\n1,x\n10,y\n", 2},
		{"no_header", []string{"--ingest.header=false"}, "1,x\n10,y\n", 2},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), "data.csv")
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil)
			require.NoError(t, tr.Exec(append([]string{"add", fp, "--handle", "@max"}, tc.args...)...))
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "set", "--src", "@max",
				driver.OptIngestSampleSize.Key(), strconv.Itoa(math.MaxInt)))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("inspect", "--json", "@max.data"))
			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
			require.Equal(t, new(tc.wantRows), tblMeta.RowCount)
			require.Len(t, tblMeta.Columns, 2)
			require.Equal(t, kind.Int, tblMeta.Columns[0].Kind)
			require.Equal(t, kind.Text, tblMeta.Columns[1].Kind)
		})
	}
}

// TestIngest_BOM_ExcelExport ingests a genuine Excel "CSV UTF-8 (Comma
// delimited)" export of the sakila actor table. Excel writes a leading UTF-8
// BOM and CRLF line endings, which must not leak into the column names or data.
func TestIngest_BOM_ExcelExport(t *testing.T) {
	ctx := context.Background()
	fp := filepath.Join("testdata", "actor_excel_csv_utf8_bom.csv")

	// Guard against the fixture losing its BOM, e.g. via an editor or a git
	// line-ending conversion, which would make this test pass vacuously.
	raw, err := os.ReadFile(fp)
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(raw, []byte("\xef\xbb\xbfactor_id,")), "fixture must start with a UTF-8 BOM")
	require.True(t, bytes.Contains(raw, []byte("\r\n")), "fixture must have CRLF line endings")

	tr := testrun.New(ctx, t, nil)
	require.NoError(t, tr.Exec("add", fp, "--handle", "@actor_excel"))

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", ".data"))
	data := tr.BindCSV()
	require.Len(t, data, sakila.TblActorCount+1) // +1 for header row
	require.Equal(t, []string{"actor_id", "first_name", "last_name", "last_update"}, data[0])
	require.Equal(t, []string{"1", "PENELOPE", "GUINESS", "2006-02-15T04:34:33Z"}, data[1])

	// Selecting the first column by name must return its values. Before the
	// fix, the column was really named "\ufeffactor_id", and SQLite resolved
	// the unknown identifier as the string literal "actor_id".
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", "--no-header", ".data | .actor_id | .[0:2]"))
	require.Equal(t, [][]string{{"1"}, {"2"}}, tr.BindCSV())
}

// TestIngest_TimeZoneAbbreviation verifies that datetimes with a time zone
// abbreviation are ingested with that zone's offset, both in the sample and
// after it.
func TestIngest_TimeZoneAbbreviation(t *testing.T) {
	const input = "a\n02 Jan 20 13:14 EST\n02 Jan 20 13:14 PST\n02 Jan 20 13:14 GMT\n"
	want := [][]string{{"2020-01-02T13:14:00-05:00"}, {"2020-01-02T13:14:00-08:00"}, {"2020-01-02T13:14:00Z"}}

	for _, sampleSize := range []int{0, 1} {
		kinds, data := ingestCSVKindsData(t, input, sampleSize)
		require.Equal(t, []kind.Kind{kind.Datetime}, kinds)
		require.Equal(t, want, data)
	}
}

func TestIngest_Kind_Timestamp(t *testing.T) {
	t.Parallel()

	wantNanoUTC := time.Unix(0, fixt.TimestampUnixNano1989).UTC()
	wantMilliUTC := wantNanoUTC.Truncate(time.Millisecond)
	wantSecUTC := wantNanoUTC.Truncate(time.Second)
	wantMinUTC := wantNanoUTC.Truncate(time.Minute)

	testCases := []struct {
		file        string
		wantHeaders []string
		wantVals    []time.Time
	}{
		{
			file: "test_timestamp",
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
				"UnixDate",
			},
			wantVals: []time.Time{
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
				wantSecUTC,   // UnixDate
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := &source.Source{
				Handle:   "@tsv/" + tc.file,
				Location: location.Parse(drivertype.TSV, filepath.Join("testdata", tc.file+".tsv")),
			}
			src = th.Add(src)

			sink, err := th.QuerySLQ(src.Handle+".data", nil)
			require.NoError(t, err)

			assert.Equal(t, tc.wantHeaders, sink.RecMeta.MungedNames())
			require.Len(t, sink.Recs, 1)
			t.Log(sink.Recs[0])

			for i, col := range sink.RecMeta.MungedNames() {
				t.Run(col, func(t *testing.T) {
					t.Logf("[%d] %s", i, col)
					assert.Equal(t, kind.Datetime.String(), sink.RecMeta.Kinds()[i].String())
					wantTime := tc.wantVals[i]
					gotTime, ok := sink.Recs[0][i].(time.Time)
					require.True(t, ok)
					t.Logf(
						"wantTime: %s  |  %s  |  %d  ",
						wantTime.Format(time.RFC3339Nano),
						wantTime.Location(),
						wantTime.Unix(),
					)
					t.Logf(
						" gotTime: %s  |  %s  |  %d  ",
						gotTime.Format(time.RFC3339Nano),
						gotTime.Location(),
						gotTime.Unix(),
					)
					assert.Equal(t, wantTime.Unix(), gotTime.Unix())
					assert.Equal(t, wantTime.UTC(), gotTime.UTC())
				})
			}
		})
	}
}

func TestIngest_Kind_Date(t *testing.T) {
	t.Parallel()

	wantDate := time.Date(1989, time.November, 9, 0, 0, 0, 0, time.UTC)

	testCases := []struct {
		file        string
		wantHeaders []string
		wantVals    []time.Time
	}{
		{
			file:        "test_date",
			wantHeaders: []string{"Long", "Short", "d-mmm-yy", "mm-dd-yy", "mmmm d, yyyy"},
			wantVals:    langz.Make(5, wantDate),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := &source.Source{
				Handle:   "@tsv/" + tc.file,
				Location: location.Parse(drivertype.TSV, filepath.Join("testdata", tc.file+".tsv")),
			}
			src = th.Add(src)

			sink, err := th.QuerySLQ(src.Handle+".data", nil)
			require.NoError(t, err)

			assert.Equal(t, tc.wantHeaders, sink.RecMeta.MungedNames())
			require.Len(t, sink.Recs, 1)
			t.Log(sink.Recs[0])

			for i, col := range sink.RecMeta.MungedNames() {
				t.Run(col, func(t *testing.T) {
					t.Logf("[%d] %s", i, col)
					assert.Equal(t, kind.Date.String(), sink.RecMeta.Kinds()[i].String())
					gotTime, ok := sink.Recs[0][i].(time.Time)
					require.True(t, ok)
					wantTime := tc.wantVals[i]
					t.Logf("wantTime: %s  |  %s  |  %d  ", wantTime.Format(time.RFC3339Nano), wantTime.Location(), wantTime.Unix())
					t.Logf(" gotTime: %s  |  %s  |  %d  ", gotTime.Format(time.RFC3339Nano), gotTime.Location(), gotTime.Unix())
					assert.Equal(t, wantTime.Unix(), gotTime.Unix())
					assert.Equal(t, wantTime.UTC(), gotTime.UTC())
				})
			}
		})
	}
}

func TestIngest_Kind_Time(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		file        string
		wantHeaders []string
		wantVals    []string
	}{
		{
			file:        "test_time",
			wantHeaders: []string{"time1", "time2", "time3", "time4", "time5", "time6"},
			wantVals:    []string{"15:17:00", "15:17:00", "15:17:00", "15:17:00", "15:17:00", "15:17:59"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := &source.Source{
				Handle:   "@tsv/" + tc.file,
				Location: location.Parse(drivertype.TSV, filepath.Join("testdata", tc.file+".tsv")),
			}
			src = th.Add(src)

			sink, err := th.QuerySLQ(src.Handle+".data", nil)
			require.NoError(t, err)

			assert.Equal(t, tc.wantHeaders, sink.RecMeta.MungedNames())
			require.Len(t, sink.Recs, 1)
			t.Log(sink.Recs[0])

			for i, col := range sink.RecMeta.MungedNames() {
				t.Run(col, func(t *testing.T) {
					t.Logf("[%d] %s", i, col)
					assert.Equal(t, kind.Time.String(), sink.RecMeta.Kinds()[i].String())
					gotTime, ok := sink.Recs[0][i].(string)
					require.True(t, ok)
					wantTime := tc.wantVals[i]
					t.Logf("wantTime: %s", wantTime)
					t.Logf(" gotTime: %s", gotTime)
					assert.Equal(t, wantTime, gotTime)
				})
			}
		})
	}
}

// inspectColKind returns the kind that "sq inspect" reports for col in
// handle's .data table.
func inspectColKind(t *testing.T, tr *testrun.TestRun, handle, col string) kind.Kind {
	t.Helper()
	tr = testrun.New(context.Background(), t, tr).Hush()
	require.NoError(t, tr.Exec("inspect", "--json", handle+".data"))
	tblMeta := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tblMeta))
	colMeta := tblMeta.Column(col)
	require.NotNil(t, colMeta, "column {%s}", col)
	return colMeta.Kind
}

// TestIngest_Kind_UUID verifies that a CSV column of UUIDs is detected as
// kind.UUID, that the header row is still detected, that values are
// stored lowercase, and that a filter in the file's (uppercase) case
// matches.
func TestIngest_Kind_UUID(t *testing.T) {
	const (
		handle = "@uuid_csv"
		upper1 = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
	)

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", filepath.Join("testdata", "test_uuid.csv"), "--handle", handle))

	require.Equal(t, kind.UUID, inspectColKind(t, tr, handle, "id"))
	require.Equal(t, kind.Text, inspectColKind(t, tr, handle, "name"))
	require.Equal(t, kind.Int, inspectColKind(t, tr, handle, "age"))

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", handle+".data"))
	want := [][]string{
		{"id", "name", "age"},
		{"f47ac10b-58cc-4372-a567-0e02b2c3d479", "Alice", "30"},
		{"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", "Bob", "40"},
		{"6ba7b810-9dad-11d1-80b4-00c04fd430c8", "Carol", "50"},
	}
	require.Equal(t, want, tr.BindCSV())

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", handle+`.data | where(.id == "`+upper1+`")`))
	require.Equal(t, want[0:2], tr.BindCSV())
}

// TestIngest_Kind_UUID_Blank verifies that a blank cell in a CSV column of
// UUIDs doesn't stop the column being detected as kind.UUID, and that the
// blank cell is ingested as NULL.
func TestIngest_Kind_UUID_Blank(t *testing.T) {
	const handle = "@uuid_blank"
	content := "id,name,age\n" +
		"F47AC10B-58CC-4372-A567-0E02B2C3D479,Alice,30\n" +
		",Bob,40\n" +
		"6ba7b810-9dad-11d1-80b4-00c04fd430c8,Carol,50\n"

	ctx := context.Background()
	fp := filepath.Join(tu.TempDir(t), "uuid_blank.csv")
	require.NoError(t, os.WriteFile(fp, []byte(content), 0o600))

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", fp, "--handle", handle))
	require.Equal(t, kind.UUID, inspectColKind(t, tr, handle, "id"))

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--json", handle+".data"))
	require.Equal(t, "f47ac10b-58cc-4372-a567-0e02b2c3d479", tr.JQ(".[0].id"))
	require.Nil(t, tr.JQ(".[1].id"))
	require.Equal(t, "6ba7b810-9dad-11d1-80b4-00c04fd430c8", tr.JQ(".[2].id"))
}

// TestIngest_Kind_UUID_EmptyAsNull checks that driver.csv.empty-as-null
// applies to blanks before and after a column becomes a UUID column.
func TestIngest_Kind_UUID_EmptyAsNull(t *testing.T) {
	const uuid = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
	content := "id,late,name\n" + uuid + ",,Alice\n," + uuid + ",Bob\n,,Carol\n"

	testCases := []struct {
		name string
		args []string
		want any
	}{
		{name: "default", want: nil},
		{name: "true", args: []string{"--" + csv.OptEmptyAsNull.Key() + "=true"}, want: nil},
		{name: "false", args: []string{"--" + csv.OptEmptyAsNull.Key() + "=false"}, want: ""},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			const handle = "@uuid_empty"
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), "uuid_empty.csv")
			require.NoError(t, os.WriteFile(fp, []byte(content), 0o600))

			tr := testrun.New(ctx, t, nil).Hush()
			args := append([]string{"add", fp, "--handle", handle, "--ingest.header"}, tc.args...)
			require.NoError(t, tr.Exec(args...))
			tr = testrun.New(ctx, t, tr)
			require.NoError(t, tr.Exec("config", "set", "--src", handle, driver.OptIngestSampleSize.Key(), "1"))
			require.Equal(t, kind.UUID, inspectColKind(t, tr, handle, "id"))
			require.Equal(t, kind.UUID, inspectColKind(t, tr, handle, "late"))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--json", handle+".data"))
			require.Equal(t, strings.ToLower(uuid), tr.JQ(".[0].id"))
			require.Equal(t, tc.want, tr.JQ(".[1].id"))
			require.Equal(t, tc.want, tr.JQ(".[0].late"))
			require.Equal(t, strings.ToLower(uuid), tr.JQ(".[1].late"))
			require.Equal(t, tc.want, tr.JQ(".[2].late"))
		})
	}
}

// TestIngest_LateUUIDDuckDB checks that blanks on either side of a late
// UUID match the blanks in a column sampled as a native UUID.
func TestIngest_LateUUIDDuckDB(t *testing.T) {
	const uuid = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	const input = "id,late,name\n" + uuid + ",,Alice\n," + uuid + ",Bob\n,,Carol\n"
	ctx := t.Context()
	tr := testrun.New(ctx, t, nil).Hush().UseDuckDBScratch()
	require.NoError(t, tr.Exec("config", "set", driver.OptIngestSampleSize.Key(), "1"))

	tr = testrun.New(ctx, t, tr).Hush().PipeStdin(input)
	require.NoError(t, tr.Exec("--ingest.driver", "csv", "--ingest.header",
		"--"+csv.OptEmptyAsNull.Key()+"=false", "--json", ".data"))
	require.Equal(t, uuid, tr.JQ(".[0].id"))
	require.Nil(t, tr.JQ(".[1].id"))
	require.Nil(t, tr.JQ(".[0].late"))
	require.Equal(t, uuid, tr.JQ(".[1].late"))
	require.Nil(t, tr.JQ(".[2].late"))
}

// TestIngest_Header_AllText verifies that the header row of a CSV or TSV file
// is detected when every column is text, unless the first row looks like data,
// and that --ingest.header overrides detection. See #2458.
func TestIngest_Header_AllText(t *testing.T) {
	testCases := []struct {
		name    string
		content string
		addArgs []string
		want    [][]string
	}{
		{
			name:    "header",
			content: "name,city\nalice,Paris\nbob,Oslo\ncarol,Rome\n",
			want:    [][]string{{"name", "city"}, {"alice", "Paris"}, {"bob", "Oslo"}, {"carol", "Rome"}},
		},
		{
			name:    "dup_names",
			content: "name,city,name\nalice,Paris,bob\n",
			want:    [][]string{{"name", "city", "name_1"}, {"alice", "Paris", "bob"}},
		},
		{
			name:    "dup_name_collision",
			content: "name,name,name_1\nalice,bob,carol\n",
			want:    [][]string{{"name", "name_2", "name_1"}, {"alice", "bob", "carol"}},
		},
		{
			name:    "emails",
			content: "a@x.com,https://x.com/1\nb@x.com,https://x.com/2\n",
			want:    [][]string{{"A", "B"}, {"a@x.com", "https://x.com/1"}, {"b@x.com", "https://x.com/2"}},
		},
		{
			name:    "override_false",
			content: "name,city\nalice,Paris\n",
			addArgs: []string{"--ingest.header=false"},
			want:    [][]string{{"A", "B"}, {"name", "city"}, {"alice", "Paris"}},
		},
	}

	for _, format := range []string{"csv", "tsv"} {
		for _, tc := range testCases {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				ctx := context.Background()
				content := tc.content
				if format == "tsv" {
					content = strings.ReplaceAll(content, ",", "\t")
				}
				fp := filepath.Join(tu.TempDir(t), "data."+format)
				require.NoError(t, os.WriteFile(fp, []byte(content), 0o600))

				tr := testrun.New(ctx, t, nil).Hush()
				args := append([]string{"add", fp, "--handle", "@txt", "--driver", format}, tc.addArgs...)
				require.NoError(t, tr.Exec(args...))

				tr = testrun.New(ctx, t, tr).Hush()
				require.NoError(t, tr.Exec("--csv", ".data"))
				require.Equal(t, tc.want, tr.BindCSV())

				if tc.name != "header" {
					return
				}

				// These queries gave wrong results, without an error, when the
				// header was read as data.
				tr = testrun.New(ctx, t, tr).Hush()
				require.NoError(t, tr.Exec("--csv", "--header=false", ".data | count"))
				require.Equal(t, [][]string{{"3"}}, tr.BindCSV())

				tr = testrun.New(ctx, t, tr).Hush()
				require.NoError(t, tr.Exec("--csv", "--header=false", `.data | where(.city == "Oslo") | .name`))
				require.Equal(t, [][]string{{"bob"}}, tr.BindCSV())
			})
		}
	}
}

// TestIngest_Kind_UUID_NoHeader verifies that a UUID column doesn't make a
// headerless CSV or TSV file look like it has a header: the generated
// column names, the row count, and the first row are as they were before
// UUID detection existed.
func TestIngest_Kind_UUID_NoHeader(t *testing.T) {
	const upper1 = "F47AC10B-58CC-4372-A567-0E02B2C3D479"

	testCases := []struct {
		name    string
		file    string
		content string
		wantRow []string
		wantN   int
	}{
		{
			name:    "csv_uuid_then_freeform",
			file:    "noheader.csv",
			content: upper1 + ",Alice\nfreeform,Bob\n",
			wantRow: []string{upper1, "Alice"},
			wantN:   2,
		},
		{
			name:    "tsv_uuid_then_freeform",
			file:    "noheader.tsv",
			content: upper1 + "\tAlice\nfreeform\tBob\n",
			wantRow: []string{upper1, "Alice"},
			wantN:   2,
		},
		{
			name:    "csv_blank_then_uuids",
			file:    "noheader_blank.csv",
			content: ",Alice\n" + upper1 + ",Bob\na0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11,Carol\n",
			wantRow: []string{"", "Alice"},
			wantN:   3,
		},
		{
			name:    "tsv_blank_then_uuids",
			file:    "noheader_blank.tsv",
			content: "\tAlice\n" + upper1 + "\tBob\na0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11\tCarol\n",
			wantRow: []string{"", "Alice"},
			wantN:   3,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fp := filepath.Join(tu.TempDir(t), tc.file)
			require.NoError(t, os.WriteFile(fp, []byte(tc.content), 0o600))

			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("add", fp, "--handle", "@noheader"))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", ".data"))
			data := tr.BindCSV()
			require.Len(t, data, tc.wantN+1) // +1 for the header row sq writes
			require.Equal(t, []string{"A", "B"}, data[0])
			require.Equal(t, tc.wantRow, data[1])
		})
	}
}

// TestIngest_Kind_UUID_StaleCache verifies that an ingest cache written by
// an older sq, under the unversioned file names and holding the UUID column
// as text, isn't used: sq ingests the unchanged CSV afresh and reports the
// column as kind.UUID.
func TestIngest_Kind_UUID_StaleCache(t *testing.T) {
	const handle = "@uuid_stale"

	ctx := context.Background()
	fp := filepath.Join(tu.TempDir(t), "test_uuid.csv")
	b, err := os.ReadFile(filepath.Join("testdata", "test_uuid.csv"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fp, b, 0o600))

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", fp, "--handle", handle))
	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)

	// Build the old-style cache: cache.sqlite.db holding a text-typed
	// table, and checksums.txt recording the CSV's current checksum.
	leafDir, _, _, err := tr.Run.Files.CachePaths(src)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(leafDir, 0o700))

	oldDB, err := sql.Open("sqlite3", filepath.Join(leafDir, "cache.sqlite.db"))
	require.NoError(t, err)
	_, err = oldDB.ExecContext(ctx, `CREATE TABLE "data" ("id" TEXT, "name" TEXT, "age" INTEGER)`)
	require.NoError(t, err)
	_, err = oldDB.ExecContext(ctx, `INSERT INTO "data" VALUES ('F47AC10B-58CC-4372-A567-0E02B2C3D479', 'Alice', 30)`)
	require.NoError(t, err)
	require.NoError(t, oldDB.Close())

	sum, err := checksum.ForFile(src.Location.Reveal())
	require.NoError(t, err)
	require.NoError(t, checksum.WriteFile(filepath.Join(leafDir, "checksums.txt"), sum, src.Location.Reveal()))

	require.Equal(t, kind.UUID, inspectColKind(t, tr, handle, "id"))

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", handle+".data"))
	data := tr.BindCSV()
	require.Len(t, data, 4)
	require.Equal(t, "f47ac10b-58cc-4372-a567-0e02b2c3d479", data[1][0])
}

// TestIngest_Headerless_Numeric verifies that headerless CSV and TSV data
// whose first row has whole numbers over decimal values (or vice versa)
// keeps all data rows with generated column names A, B, ... and still
// detects each column's actual kind. See #1760.
func TestIngest_Headerless_Numeric(t *testing.T) {
	ctx := context.Background()

	wantCSV := [][]string{
		{"A", "B"},
		{"3", "1"},
		{"4", "1.5"},
		{"5", "2.25"},
	}

	t.Run("csv_file", func(t *testing.T) {
		const handle = "@nums_csv"
		fp := filepath.Join(tu.TempDir(t), "nums.csv")
		require.NoError(t, os.WriteFile(fp, []byte("3,1\n4,1.5\n5,2.25\n"), 0o600))

		tr := testrun.New(ctx, t, nil).Hush()
		require.NoError(t, tr.Exec("add", fp, "--handle", handle))

		require.Equal(t, kind.Int, inspectColKind(t, tr, handle, "A"))
		require.Equal(t, kind.Decimal, inspectColKind(t, tr, handle, "B"))

		tr = testrun.New(ctx, t, tr).Hush()
		require.NoError(t, tr.Exec("--csv", handle+".data"))
		require.Equal(t, wantCSV, tr.BindCSV())
	})

	t.Run("csv_stdin", func(t *testing.T) {
		tr := testrun.New(ctx, t, nil).Hush().PipeStdin("3,1\n4,1.5\n5,2.25\n")
		require.NoError(t, tr.Exec("--ingest.driver", "csv", "--csv", ".data"))
		require.Equal(t, wantCSV, tr.BindCSV())
	})

	t.Run("tsv_file", func(t *testing.T) {
		const handle = "@nums_tsv"
		fp := filepath.Join(tu.TempDir(t), "nums.tsv")
		require.NoError(t, os.WriteFile(fp, []byte("3\t1\n4\t1.5\n5\t2.25\n"), 0o600))

		tr := testrun.New(ctx, t, nil).Hush()
		require.NoError(t, tr.Exec("add", fp, "--handle", handle))

		require.Equal(t, kind.Int, inspectColKind(t, tr, handle, "A"))
		require.Equal(t, kind.Decimal, inspectColKind(t, tr, handle, "B"))

		tr = testrun.New(ctx, t, tr).Hush()
		require.NoError(t, tr.Exec("--csv", handle+".data"))
		require.Equal(t, wantCSV, tr.BindCSV())
	})

	t.Run("decimal_then_int", func(t *testing.T) {
		const handle = "@nums_dec_int"
		fp := filepath.Join(tu.TempDir(t), "nums_dec_int.csv")
		require.NoError(t, os.WriteFile(fp, []byte("3,1.5\n4,1\n5,2\n"), 0o600))

		tr := testrun.New(ctx, t, nil).Hush()
		require.NoError(t, tr.Exec("add", fp, "--handle", handle))

		require.Equal(t, kind.Int, inspectColKind(t, tr, handle, "A"))
		require.Equal(t, kind.Decimal, inspectColKind(t, tr, handle, "B"))

		tr = testrun.New(ctx, t, tr).Hush()
		require.NoError(t, tr.Exec("--csv", handle+".data"))
		require.Equal(t, [][]string{
			{"A", "B"},
			{"3", "1.5"},
			{"4", "1"},
			{"5", "2"},
		}, tr.BindCSV())
	})
}

// TestIngest_Headerless_NumberOverText verifies that a headerless column
// whose first value is a number over text keeps that first row as data, as
// the number fits a text column. See #2078.
func TestIngest_Headerless_NumberOverText(t *testing.T) {
	ctx := context.Background()
	const input = "42\nAlice\nBob\n"
	want := [][]string{{"A"}, {"42"}, {"Alice"}, {"Bob"}}

	for _, ext := range []string{"csv", "tsv"} {
		t.Run(ext+"_file", func(t *testing.T) {
			handle := "@num_text_" + ext
			fp := filepath.Join(tu.TempDir(t), "num_text."+ext)
			require.NoError(t, os.WriteFile(fp, []byte(input), 0o600))

			tr := testrun.New(ctx, t, nil).Hush()
			require.NoError(t, tr.Exec("add", fp, "--handle", handle))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--csv", handle+".data"))
			require.Equal(t, want, tr.BindCSV())
		})
	}

	t.Run("csv_stdin", func(t *testing.T) {
		tr := testrun.New(ctx, t, nil).Hush().PipeStdin(input)
		require.NoError(t, tr.Exec("--ingest.driver", "csv", "--csv", ".data"))
		require.Equal(t, want, tr.BindCSV())
	})
}

// TestIngest_HeaderOverride_PandasIndex verifies that --ingest.header
// recovers a header that detection doesn't find: pandas writes a blank name
// for its index column, and the other names fit the text columns below.
// See #2078.
func TestIngest_HeaderOverride_PandasIndex(t *testing.T) {
	ctx := context.Background()
	const input = ",name,city\n0,Alice,Paris\n1,Bob,Oslo\n"

	t.Run("detected", func(t *testing.T) {
		tr := testrun.New(ctx, t, nil).Hush().PipeStdin(input)
		require.NoError(t, tr.Exec("--ingest.driver", "csv", "--csv", ".data"))
		require.Equal(t, [][]string{
			{"A", "B", "C"},
			{"", "name", "city"},
			{"0", "Alice", "Paris"},
			{"1", "Bob", "Oslo"},
		}, tr.BindCSV())
	})

	t.Run("override", func(t *testing.T) {
		tr := testrun.New(ctx, t, nil).Hush().PipeStdin(input)
		require.NoError(t, tr.Exec("--ingest.driver", "csv", "--ingest.header", "--csv", ".data"))
		require.Equal(t, [][]string{
			{"", "name", "city"},
			{"0", "Alice", "Paris"},
			{"1", "Bob", "Oslo"},
		}, tr.BindCSV())
	})
}

// TestGenerateTimestampVals is a utility test that prints out a bunch
// of timestamp values in various time formats and locations.
// It was used to generate values for use in testdata/test_timestamp.tsv.
// It can probably be deleted when we're satisfied with date/time testing.
func TestGenerateTimestampVals(t *testing.T) {
	canonicalTimeUTC := time.Unix(0, fixt.TimestampUnixNano1989).UTC()
	_ = canonicalTimeUTC

	names := maps.Keys(timez.TimestampLayouts)
	slices.Sort(names)

	for _, loc := range []*time.Location{time.UTC, fixt.LosAngeles, fixt.Denver} {
		fmt.Fprintf(os.Stdout, "\n\n%s\n\n", loc.String())
		tm := canonicalTimeUTC.In(loc)

		for _, name := range names {
			layout := timez.TimestampLayouts[name]
			fmt.Fprintf(os.Stdout, "%32s: %s\n", name, tm.Format(layout))
		}
	}

	t.Logf("\n\n")
}

// TestTableMetadata_NoTable verifies that getting the metadata of a table is an
// error, and not a panic, if the ingest cache has no table (gh2296).
func TestTableMetadata_NoTable(t *testing.T) {
	const handle = "@no_table"

	ctx := context.Background()
	fp := filepath.Join(tu.TempDir(t), "data.csv")
	require.NoError(t, os.WriteFile(fp, []byte("a,b\n1,2\n"), 0o600))

	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("add", fp, "--handle", handle))
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("inspect", handle+".data"))

	src, err := tr.Run.Config.Collection.Get(handle)
	require.NoError(t, err)
	_, cacheDB, _, err := tr.Run.Files.CachePaths(src)
	require.NoError(t, err)
	db, err := sql.Open("sqlite3", cacheDB)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DROP TABLE "data"`)
	require.NoError(t, errz.Append(err, db.Close()))

	tr = testrun.New(ctx, t, tr).Hush()
	err = tr.Exec("inspect", handle+".data")
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
}
