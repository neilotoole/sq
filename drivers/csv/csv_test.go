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
						Type:     drvr,
						Location: filepath.Join("testdata", "sakila-"+drvr.String(), tc.file+"."+drvr.String()),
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
			require.Equal(t, int64(0), tblMeta.RowCount)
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
			require.Equal(t, tc.wantRows, tblMeta.RowCount)
			require.Len(t, tblMeta.Columns, len(tc.wantKinds))
			for i, wantKind := range tc.wantKinds {
				require.Equal(t, wantKind, tblMeta.Columns[i].Kind, "column %s", tblMeta.Columns[i].Name)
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
		{"blank_then_int", "a,b\n,1\n42,2\n", []kind.Kind{kind.Int, kind.Int}, nil},
		{"int_fits", "a\n1\n2\n3\n", []kind.Kind{kind.Int}, nil},
		{"decimal_then_inf", "a\n1.5\n2.5\nInf\n", []kind.Kind{kind.Text}, nil},
		{"int_then_binary_exponent", "a\n1\n2\n1p2\n", []kind.Kind{kind.Text}, nil},
		{
			// The value is inserted while the column is int, and SQLite
			// stores a number beyond the range of a float64 as infinity.
			"int_then_out_of_range", "a\n1\n2\n" + strings.Repeat("9", 309) + "\n",
			[]kind.Kind{kind.Text},
			[][]string{{"1"}, {"2"}, {"Inf"}},
		},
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
			require.Equal(t, tc.wantRows, tblMeta.RowCount)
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
				Type:     drivertype.TSV,
				Location: filepath.Join("testdata", tc.file+".tsv"),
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
				Type:     drivertype.TSV,
				Location: filepath.Join("testdata", tc.file+".tsv"),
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
				Type:     drivertype.TSV,
				Location: filepath.Join("testdata", tc.file+".tsv"),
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

// TestIngest_Kind_UUID_EmptyAsNull verifies that driver.csv.empty-as-null
// applies to a blank cell in a column detected as kind.UUID, as it does for
// a text column: when true (the default), the blank cell is ingested as
// NULL; when false, it is ingested as the empty string.
func TestIngest_Kind_UUID_EmptyAsNull(t *testing.T) {
	content := "id,name,age\n" +
		"F47AC10B-58CC-4372-A567-0E02B2C3D479,Alice,30\n" +
		",Bob,40\n"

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
			require.Equal(t, kind.UUID, inspectColKind(t, tr, handle, "id"))

			tr = testrun.New(ctx, t, tr).Hush()
			require.NoError(t, tr.Exec("--json", handle+".data"))
			require.Equal(t, "f47ac10b-58cc-4372-a567-0e02b2c3d479", tr.JQ(".[0].id"))
			require.Equal(t, tc.want, tr.JQ(".[1].id"))
		})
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

	sum, err := checksum.ForFile(src.Location)
	require.NoError(t, err)
	require.NoError(t, checksum.WriteFile(filepath.Join(leafDir, "checksums.txt"), sum, src.Location))

	require.Equal(t, kind.UUID, inspectColKind(t, tr, handle, "id"))

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--csv", handle+".data"))
	data := tr.BindCSV()
	require.Len(t, data, 4)
	require.Equal(t, "f47ac10b-58cc-4372-a567-0e02b2c3d479", data[1][0])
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
