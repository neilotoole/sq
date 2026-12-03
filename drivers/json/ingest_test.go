package json_test

import (
	"bytes"
	"context"
	stdj "encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/json"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

const (
	citiesLargeObjCount = 146994
	citiesSmallObjCount = 3
)

func BenchmarkIngestJSONL_Flat(b *testing.B) {
	// $ go test -count=10 -benchtime=5s -bench BenchmarkIngestJSONL_Flat > old.bench.txt
	// # Make changes
	// $ go test -count=10 -benchtime=5s -bench BenchmarkIngestJSONL_Flat > new.bench.txt
	// $ benchstat old.bench.text new.bench.txt

	// Either fpath (testdata file path) or input should be provided.
	testCases := []struct {
		name      string
		fpath     string
		input     string
		wantRows  int
		wantCols  []string
		wantKinds []kind.Kind
		wantErr   bool
	}{
		{
			name:      "actor",
			fpath:     "actor.jsonl",
			wantRows:  sakila.TblActorCount,
			wantCols:  sakila.TblActorCols(),
			wantKinds: sakila.TblActorColKinds(),
		},
		{
			name:      "film_actor",
			fpath:     "film_actor.jsonl",
			wantRows:  sakila.TblFilmActorCount,
			wantCols:  sakila.TblFilmActorCols(),
			wantKinds: sakila.TblFilmActorColKinds(),
		},
		{
			name:      "actor_nested",
			fpath:     "jsonl_actor_nested.jsonl",
			wantRows:  4,
			wantCols:  []string{"actor_id", "name_first_name", "name_last_name", "last_update"},
			wantKinds: []kind.Kind{kind.Int, kind.Text, kind.Text, kind.Datetime},
		},
		{
			name: "recs_medium",
			input: `{"a": 1, "b": 1, "c": true, "d": "2020-06-11", "e": 2.0}
{"a": 1.0, "b": 1, "c": false, "d": "2020-06-12", "e":2.01}`,
			wantRows:  2,
			wantCols:  []string{"a", "b", "c", "d", "e"},
			wantKinds: []kind.Kind{kind.Int, kind.Int, kind.Bool, kind.Date, kind.Float},
		},
		{
			name: "recs_small",
			input: `{"b": 1}
{"a": 1.1, "b": 2}`,
			wantRows:  2,
			wantCols:  []string{"b", "a"},
			wantKinds: []kind.Kind{kind.Int, kind.Float},
		},
		{
			name: "recs_null",
			input: `{"a": null, "b": null}
{"a": 1.1, "b": 2.0000}`,
			wantRows:  2,
			wantCols:  []string{"a", "b"},
			wantKinds: []kind.Kind{kind.Float, kind.Int},
		},
	}

	for _, tc := range testCases {
		newRdrFn := func(_ context.Context) (io.ReadCloser, error) { //nolint:unparam
			return io.NopCloser(strings.NewReader(tc.input)), nil
		}

		if tc.fpath != "" {
			newRdrFn = func(_ context.Context) (io.ReadCloser, error) {
				return os.Open(filepath.Join("testdata", tc.fpath))
			}
		}

		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()

			for i := 0; i < b.N; i++ {
				b.StopTimer()
				th := testh.New(b, testh.OptNoLog())
				src := th.Source(testsrc.EmptyDB)
				grip := th.Open(src)

				job := json.NewIngestJob(src, newRdrFn, grip, 0, true)

				b.StartTimer()
				err := json.IngestJSONL(th.Context, job)
				if tc.wantErr {
					require.Error(b, err)
					return
				}
			}
		})
	}
}

func TestIngestJSONL_Flat(t *testing.T) {
	t.Parallel()

	// Either fpath (testdata file path) or input should be provided.
	testCases := []struct {
		name      string
		fpath     string
		input     string
		wantRows  int
		wantCols  []string
		wantKinds []kind.Kind
		wantErr   bool
	}{
		{
			name:      "actor",
			fpath:     "actor.jsonl",
			wantRows:  sakila.TblActorCount,
			wantCols:  sakila.TblActorCols(),
			wantKinds: sakila.TblActorColKinds(),
		},
		{
			name:      "film_actor",
			fpath:     "film_actor.jsonl",
			wantRows:  sakila.TblFilmActorCount,
			wantCols:  sakila.TblFilmActorCols(),
			wantKinds: sakila.TblFilmActorColKinds(),
		},
		{
			name:      "actor_nested",
			fpath:     "jsonl_actor_nested.jsonl",
			wantRows:  4,
			wantCols:  []string{"actor_id", "name_first_name", "name_last_name", "last_update"},
			wantKinds: []kind.Kind{kind.Int, kind.Text, kind.Text, kind.Datetime},
		},
		{
			name: "recs_medium",
			input: `{"a": 1, "b": 1, "c": true, "d": "2020-06-11", "e": 2.0}
{"a": 1.0, "b": 1, "c": false, "d": "2020-06-12", "e":2.01}`,
			wantRows:  2,
			wantCols:  []string{"a", "b", "c", "d", "e"},
			wantKinds: []kind.Kind{kind.Int, kind.Int, kind.Bool, kind.Date, kind.Float},
		},
		{
			name: "recs_small",
			input: `{"b": 1}
{"a": 1.1, "b": 2}`,
			wantRows:  2,
			wantCols:  []string{"b", "a"},
			wantKinds: []kind.Kind{kind.Int, kind.Float},
		},
		{
			name: "recs_null",
			input: `{"a": null, "b": null}
{"a": 1.1, "b": 2.0000}`,
			wantRows:  2,
			wantCols:  []string{"a", "b"},
			wantKinds: []kind.Kind{kind.Float, kind.Int},
		},
		{
			// One ingest that forces both an ALTER ADD COLUMN (new field "b"
			// on the second line) and an ALTER COLUMN KIND (field "a" goes
			// int -> float). With sampleSize 0 the schema is built after the
			// first line, so the second line triggers both alters in a single
			// execSchemaDelta while row 1 is already inserted. Guards the
			// schema-delta-inside-transaction edge cases (gh866).
			name: "add_col_and_kind_change",
			input: `{"a": 1}
{"a": 1.5, "b": 10}`,
			wantRows:  2,
			wantCols:  []string{"a", "b"},
			wantKinds: []kind.Kind{kind.Float, kind.Int},
		},
		{
			// A round number too large for an int64 used to be converted to
			// int64 (overflowing), so the column was int but held a float
			// and the query failed with a scan error.
			name:      "int_overflow",
			input:     `{"a": 12345678901234567890}`,
			wantRows:  1,
			wantCols:  []string{"a"},
			wantKinds: []kind.Kind{kind.Float},
		},
		{
			name: "int_overflow_later_row",
			input: `{"a": 1}
{"a": 12345678901234567890}`,
			wantRows:  2,
			wantCols:  []string{"a"},
			wantKinds: []kind.Kind{kind.Float},
		},
		{
			name: "int_max",
			input: `{"a": 9223372036854775807}
{"a": -9223372036854775808}`,
			wantRows:  2,
			wantCols:  []string{"a"},
			wantKinds: []kind.Kind{kind.Int},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(_ context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(tc.input)), nil
			}

			if tc.fpath != "" {
				newRdrFn = func(_ context.Context) (io.ReadCloser, error) {
					return os.Open(filepath.Join("testdata", tc.fpath))
				}
			}

			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, 0, true)

			err := json.IngestJSONL(th.Context, job)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
			require.NoError(t, err)
			require.Equal(t, tc.wantRows, len(sink.Recs))
			require.Equal(t, tc.wantCols, sink.RecMeta.Names())
			require.Equal(t, tc.wantCols, sink.RecMeta.MungedNames())
			require.Equal(t, tc.wantKinds, sink.RecMeta.Kinds())
		})
	}
}

func TestIngestJSON_Flat(t *testing.T) {
	t.Parallel()

	newRdrFn := func(context.Context) (io.ReadCloser, error) {
		return os.Open("testdata/actor.json")
	}

	th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
	job := json.NewIngestJob(src, newRdrFn, grip, 0, true)

	err := json.IngestJSON(th.Context, job)
	require.NoError(t, err)

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(sink.Recs))
}

// TestIngest_IntOverflow verifies that, for each of JSON, JSONL and JSONA,
// a round number outside the int64 range is ingested as a float (instead of
// overflowing an int64 column), and that numbers inside the range still
// ingest as int.
//
// Each case also runs with a sample size of 1, so that every row after the
// first arrives after the column kinds have been detected. A value that
// doesn't fit its column's kind must then change the column's kind.
func TestIngest_IntOverflow(t *testing.T) {
	t.Parallel()

	// Each test case is a single column "a", one row per element of nums.
	testCases := []struct {
		name     string
		nums     []string
		wantKind kind.Kind
		wantVals []any
	}{
		{
			name:     "fits",
			nums:     []string{"1", "9223372036854774784"},
			wantKind: kind.Int,
			wantVals: []any{int64(1), int64(9223372036854774784)},
		},
		{
			name:     "fits_negative",
			nums:     []string{"-1", "-9223372036854774784"},
			wantKind: kind.Int,
			wantVals: []any{int64(-1), int64(-9223372036854774784)},
		},
		{
			name:     "round_exponent_fits",
			nums:     []string{"1e18"},
			wantKind: kind.Int,
			wantVals: []any{int64(1e18)},
		},
		{
			name:     "overflow",
			nums:     []string{"12345678901234567890"},
			wantKind: kind.Float,
			wantVals: []any{12345678901234567890.0},
		},
		{
			name:     "overflow_negative",
			nums:     []string{"-12345678901234567890"},
			wantKind: kind.Float,
			wantVals: []any{-12345678901234567890.0},
		},
		{
			name:     "overflow_first_row",
			nums:     []string{"12345678901234567890", "1"},
			wantKind: kind.Float,
			wantVals: []any{12345678901234567890.0, 1.0},
		},
		{
			name:     "overflow_later_row",
			nums:     []string{"1", "12345678901234567890"},
			wantKind: kind.Float,
			wantVals: []any{1.0, 12345678901234567890.0},
		},
		{
			// Integers beyond 2^53 are not rounded by a float64 decode.
			name:     "int64_max",
			nums:     []string{"9223372036854775807"},
			wantKind: kind.Int,
			wantVals: []any{int64(math.MaxInt64)},
		},
		{
			name:     "int64_min",
			nums:     []string{"-9223372036854775808"},
			wantKind: kind.Int,
			wantVals: []any{int64(math.MinInt64)},
		},
		{
			// 2^53+1 is the smallest positive integer that a float64
			// can't represent exactly.
			name:     "beyond_2_53",
			nums:     []string{"9007199254740993", "-9007199254740993"},
			wantKind: kind.Int,
			wantVals: []any{int64(9007199254740993), int64(-9007199254740993)},
		},
		{
			name:     "int_and_float",
			nums:     []string{"1", "1.5"},
			wantKind: kind.Float,
			wantVals: []any{1.0, 1.5},
		},
		{
			// A round float such as 2.0 is an int, as it is in the sample.
			name:     "int_then_round_float",
			nums:     []string{"1", "2.0"},
			wantKind: kind.Int,
			wantVals: []any{int64(1), int64(2)},
		},
		{
			name:     "exponent_overflow",
			nums:     []string{"1e19", "-1e300"},
			wantKind: kind.Float,
			wantVals: []any{1e19, -1e300},
		},
	}

	for _, format := range singleColFormats {
		for _, sampleSize := range []int{0, 1} {
			for _, tc := range testCases {
				name := format.name + "/" + tc.name
				if sampleSize != 0 {
					name = format.name + "/sample_" + strconv.Itoa(sampleSize) + "/" + tc.name
				}

				t.Run(name, func(t *testing.T) {
					t.Parallel()

					gotKind, gotVals := ingestSingleCol(t, format, tc.nums, sampleSize)
					require.Equal(t, tc.wantKind, gotKind)
					require.Equal(t, tc.wantVals, gotVals)
				})
			}
		}
	}
}

// TestIngest_LateValue verifies, for each of JSON, JSONL and JSONA, that a
// value after the sample that doesn't fit its column's detected kind gives the
// same kind as when every row is sampled, and the same data, unless the case
// sets lossy for the sample size.
func TestIngest_LateValue(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		vals     []string
		wantKind kind.Kind
		// lossy holds, by sample size, the values ingested where they differ
		// from those ingested with every row sampled. The input is read
		// once, so values inserted before the column widened keep their
		// conversion to the sampled kind.
		lossy map[int][]any
		// formats, if set, are the names of the formats to run the case
		// for, where it doesn't apply to every format.
		formats []string
	}{
		{
			name:     "leading_zero_then_text",
			vals:     []string{`"0001"`, `"foo"`},
			wantKind: kind.Text,
			lossy:    map[int][]any{1: {"1", "foo"}},
		},
		{
			name:     "float_bigint_text",
			vals:     []string{`1.5`, `9007199254740993`, `"x"`},
			wantKind: kind.Text,
			lossy: map[int][]any{
				1: {"1.5", "9007199254740992.0", "x"},
				2: {"1.5", "9007199254740992.0", "x"},
			},
		},
		{name: "int_then_text", vals: []string{`1`, `2`, `"abc"`}, wantKind: kind.Text},
		{name: "null_then_int", vals: []string{`null`, `42`}, wantKind: kind.Int},
		{
			// The blanks, inserted while the column was text, become null
			// when it widens to int, as when every row is sampled.
			name:     "blank_then_int",
			vals:     []string{`""`, `""`, `42`},
			wantKind: kind.Int,
		},
		{name: "date_then_text", vals: []string{`"2025-01-01"`, `"unknown"`}, wantKind: kind.Text},
		{name: "date_other_layout", vals: []string{`"2025-01-01"`, `"2025/01/02"`}, wantKind: kind.Text},
		{
			// The sample is null, so the column is text: it can't widen to
			// bool, as "yes" was inserted without conversion to "true". JSON
			// and JSONL don't convert "yes" for a bool column at all, so the
			// case is for JSONA only.
			name:     "null_then_bool",
			vals:     []string{`null`, `null`, `"yes"`},
			wantKind: kind.Bool,
			lossy:    map[int][]any{1: {nil, nil, "yes"}, 2: {nil, nil, "yes"}},
			formats:  []string{"jsona"},
		},
		{name: "int_fits", vals: []string{`1`, `2`, `3`}, wantKind: kind.Int},
		{name: "null_then_inf", vals: []string{`null`, `null`, `"Inf"`}, wantKind: kind.Text},
		{
			// JSON and JSONL widen the column to text when "x" arrives, so the
			// blank after it stays blank: the insert no longer converts it as
			// for the int column that it was.
			name:     "int_text_blank",
			vals:     []string{`1`, `"x"`, `""`},
			wantKind: kind.Text,
			formats:  []string{"json", "jsonl"},
		},
		{
			// JSONA widens the column after the insert, so with a sample of
			// one row, the blank is inserted into the int column, as null.
			name:     "int_text_blank_jsona",
			vals:     []string{`1`, `"x"`, `""`},
			wantKind: kind.Text,
			lossy:    map[int][]any{1: {"1", "x", nil}},
			formats:  []string{"jsona"},
		},
		{
			// The sampled value fits a layout that requires "Z", and the
			// later one a more general layout that parses both.
			name:     "datetime_offset",
			vals:     []string{`"2025-01-01T00:00:00Z"`, `"2025-01-02T01:00:00+01:00"`},
			wantKind: kind.Datetime,
		},
	}

	for _, format := range singleColFormats {
		for _, tc := range testCases {
			if tc.formats != nil && !slices.Contains(tc.formats, format.name) {
				continue
			}

			t.Run(format.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				wantKind, wantVals := ingestSingleCol(t, format, tc.vals, 0)
				require.Equal(t, tc.wantKind, wantKind)

				for _, sampleSize := range []int{1, 2} {
					gotKind, gotVals := ingestSingleCol(t, format, tc.vals, sampleSize)
					if lossyVals, ok := tc.lossy[sampleSize]; ok {
						require.NotEqual(t, wantVals, lossyVals)
						require.Equal(t, lossyVals, gotVals, "sample size %d", sampleSize)
						continue
					}
					require.Equal(t, wantKind, gotKind, "sample size %d", sampleSize)
					require.Equal(t, wantVals, gotVals, "sample size %d", sampleSize)
				}
			})
		}
	}
}

// singleColFormat is a JSON format, with a func that returns input in that
// format holding one row per element of vals, with vals[i] as the JSON value
// of the row's column "a".
type singleColFormat struct {
	name     string
	ingestFn func(context.Context, *json.IngestJob) error
	inputFn  func(vals []string) string
}

var singleColFormats = []singleColFormat{
	{
		name:     "json",
		ingestFn: json.IngestJSON,
		inputFn: func(vals []string) string {
			objs := make([]string, len(vals))
			for i, v := range vals {
				objs[i] = `{"a": ` + v + `}`
			}
			return "[" + strings.Join(objs, ",\n") + "]"
		},
	},
	{
		name:     "jsonl",
		ingestFn: json.IngestJSONL,
		inputFn: func(vals []string) string {
			lines := make([]string, len(vals))
			for i, v := range vals {
				lines[i] = `{"a": ` + v + `}`
			}
			return strings.Join(lines, "\n")
		},
	},
	{
		name:     "jsona",
		ingestFn: json.IngestJSONA,
		inputFn: func(vals []string) string {
			lines := make([]string, len(vals))
			for i, v := range vals {
				lines[i] = "[" + v + "]"
			}
			return strings.Join(lines, "\n")
		},
	},
}

// ingestSingleCol ingests vals in format, with the given sample size (0 for
// the default), and returns the kind and values of column "a".
func ingestSingleCol(t *testing.T, format singleColFormat, vals []string, sampleSize int) (kind.Kind, []any) {
	t.Helper()

	input := format.inputFn(vals)
	newRdrFn := func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(input)), nil
	}

	th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
	job := json.NewIngestJob(src, newRdrFn, grip, sampleSize, true)
	require.NoError(t, format.ingestFn(th.Context, job))

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, sink.RecMeta.Names())

	gotVals := make([]any, len(sink.Recs))
	for i, rec := range sink.Recs {
		require.Len(t, rec, 1)
		gotVals[i] = rec[0]
	}
	return sink.RecMeta.Kinds()[0], gotVals
}

// TestIngest_InvalidNumbers verifies that malformed input is still rejected
// now that numbers are decoded using json.Number.
func TestIngest_InvalidNumbers(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
		wantErr  string
		// sampleSize is the ingest sample size; 0 means the default.
		sampleSize int
	}{
		{name: "json_out_of_range", ingestFn: json.IngestJSON, input: `[{"a": 1e400}]`, wantErr: "out of range"},
		{name: "jsonl_out_of_range", ingestFn: json.IngestJSONL, input: `{"a": 1e400}`, wantErr: "out of range"},
		{name: "jsona_out_of_range", ingestFn: json.IngestJSONA, input: `[1e400]`, wantErr: "out of range"},
		{
			name:     "jsona_trailing_garbage",
			ingestFn: json.IngestJSONA,
			input:    `[1, 2] garbage`,
			wantErr:  "after top-level value",
		},
		{
			name:     "jsona_trailing_value",
			ingestFn: json.IngestJSONA,
			input:    `[1, 2] [3]`,
			wantErr:  "after top-level value",
		},
		{
			// The second line is after the sample, which detectColKindsJSONA
			// checks the field count of.
			name:       "jsona_field_count_after_sample",
			ingestFn:   json.IngestJSONA,
			input:      "[1]\n[2, 3]",
			wantErr:    "jsona: inconsistent field count: expected 1 but got 2 at line 2",
			sampleSize: 1,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(tc.input)), nil
			}

			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, tc.sampleSize, true)
			require.ErrorContains(t, tc.ingestFn(th.Context, job), tc.wantErr)
		})
	}
}

func TestScanObjectsInArray(t *testing.T) {
	t.Parallel()

	var (
		m1 = []map[string]any{{"a": int64(1)}}
		m2 = []map[string]any{{"a": int64(1)}, {"a": int64(2)}}
		m3 = []map[string]any{{"a": int64(1)}, {"a": int64(2)}, {"a": int64(3)}}
		m4 = []map[string]any{
			{
				"a": int64(1), "b": []any{int64(1), int64(2), int64(3)}, "c": map[string]any{"c1": int64(1)},
				"d": "d1",
			},
			{
				"a": int64(2), "b": []any{int64(21), int64(22), int64(23)}, "c": map[string]any{"c1": int64(2)},
				"d": "d2",
			},
		}
	)

	testCases := []struct {
		in         string
		wantObjs   []map[string]any
		wantChunks []string
		wantErr    bool
	}{
		{in: ``, wantErr: true},
		{in: `[,]`, wantErr: true},
		{in: `[],`, wantErr: true},
		{in: `[]  ,`, wantErr: true},
		{in: `,[]`, wantErr: true},
		{in: `[]`},
		{in: ` []`},
		{in: ` [  ] `},
		{in: `[{"a":1}]`, wantObjs: m1, wantChunks: []string{`{"a":1}`}},
		{in: `{[{"a":1}]}`, wantErr: true},
		{in: `[,{"a":1}]`, wantErr: true},
		{in: `[{"a":1},]`, wantErr: true},
		{in: ` [{"a":1}]`, wantObjs: m1, wantChunks: []string{`{"a":1}`}},
		{in: `[ {"a":1} ]`, wantObjs: m1, wantChunks: []string{`{"a":1}`}},
		{in: `[  { "a" :  1   }  ]`, wantObjs: m1, wantChunks: []string{`{ "a" :  1   }`}},
		{in: `[{"a":1},{"a":2}]`, wantObjs: m2, wantChunks: []string{`{"a":1}`, `{"a":2}`}},
		{in: `[,{"a":1},{"a":2}]`, wantErr: true},
		{in: `[{"a":1},,{"a":2}]`, wantErr: true},
		{in: `  [{"a":1},{"a":2}]`, wantObjs: m2, wantChunks: []string{`{"a":1}`, `{"a":2}`}},
		{in: `[{"a":1}, {"a":2}]`, wantObjs: m2, wantChunks: []string{`{"a":1}`, `{"a":2}`}},
		{in: `[{"a":1} ,{"a":2}]`, wantObjs: m2, wantChunks: []string{`{"a":1}`, `{"a":2}`}},
		{in: `[{"a":1} , {"a":2}]`, wantObjs: m2, wantChunks: []string{`{"a":1}`, `{"a":2}`}},
		{in: `[{"a":1} , {"a":2} ]`, wantObjs: m2, wantChunks: []string{`{"a":1}`, `{"a":2}`}},
		{in: `[ {"a":1} , {"a":2} ]`, wantObjs: m2, wantChunks: []string{`{"a":1}`, `{"a":2}`}},
		{in: `[  { "a"  : 1} ,   {"a":  2 }  ]`, wantObjs: m2, wantChunks: []string{`{ "a"  : 1}`, `{"a":  2 }`}},
		{in: `[{"a":1},{"a":2},{"a":3}]`, wantObjs: m3, wantChunks: []string{`{"a":1}`, `{"a":2}`, `{"a":3}`}},
		{in: `[{"a":1} ,{"a":2},{"a":3}]`, wantObjs: m3, wantChunks: []string{`{"a":1}`, `{"a":2}`, `{"a":3}`}},
		{
			in: "[\n  {\"a\" : 1},\n  {\"a\"  : 2 \n}\n,\n  {\"a\":   3}\n]\n\n", wantObjs: m3,
			wantChunks: []string{"{\"a\" : 1}", "{\"a\"  : 2 \n}", "{\"a\":   3}"},
		},
		{
			in:       `[{"a":1,"b":[1,2,3],"c":{"c1":1},"d":"d1"}  ,  {"a":2,"b":[21,22,23],"c":{"c1":2},"d":"d2"}]`,
			wantObjs: m4, wantChunks: []string{
				`{"a":1,"b":[1,2,3],"c":{"c1":1},"d":"d1"}`,
				`{"a":2,"b":[21,22,23],"c":{"c1":2},"d":"d2"}`,
			},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			t.Parallel()
			log := lgt.New(t)

			r := bytes.NewReader([]byte(tc.in))
			gotObjs, gotChunks, err := json.ScanObjectsInArray(log, r)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.EqualValues(t, tc.wantObjs, gotObjs)
			require.Equal(t, len(tc.wantObjs), len(gotChunks))
			require.Equal(t, len(tc.wantChunks), len(gotChunks))
			for j := range tc.wantChunks {
				require.Equal(t, tc.wantChunks[j], string(gotChunks[j]))
			}
		})
	}
}

func TestScanObjectsInArray_Files(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		fname     string
		wantCount int
	}{
		{fname: "testdata/actor.json", wantCount: sakila.TblActorCount},
		{fname: "testdata/film_actor.json", wantCount: sakila.TblFilmActorCount},
		{fname: "testdata/payment.json", wantCount: sakila.TblPaymentCount},
		{fname: "testdata/cities.small.json", wantCount: citiesSmallObjCount},
		{fname: "testdata/cities.large.json", wantCount: citiesLargeObjCount},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.fname), func(t *testing.T) {
			t.Parallel()
			log := lgt.New(t)

			f, err := os.Open(tc.fname)
			require.NoError(t, err)
			defer f.Close()

			gotObjs, gotChunks, err := json.ScanObjectsInArray(log, f)
			require.NoError(t, err)
			require.Equal(t, tc.wantCount, len(gotObjs))
			require.Equal(t, tc.wantCount, len(gotChunks))
		})
	}
}

func TestColumnOrderFlat(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in      string
		want    []string
		wantErr bool
	}{
		{in: `{}`, want: nil},
		{in: `{"a":1}`, want: []string{"a"}},
		{in: `{"a":1, "b": {"c":2}}`, want: []string{"a", "b_c"}},
		{in: `{"a":1, "b": {"c":2}, "d":3}`, want: []string{"a", "b_c", "d"}},
		{in: `{"a":1, "b": {"c":2, "d":3}}`, want: []string{"a", "b_c", "b_d"}},
		{in: `{"a":1, "b": {"c":2}, "d":3, "e":4}`, want: []string{"a", "b_c", "d", "e"}},
		{in: `{"a":1, "b": {"c":2}, "d": [3,4], "e":5}`, want: []string{"a", "b_c", "d", "e"}},
		{in: `{"d": [3,4], "e":5}`, want: []string{"d", "e"}},
		{in: `{"d": [3], "e":5}`, want: []string{"d", "e"}},
		{in: `{"d": [3,[4,5]], "e":6}`, want: []string{"d", "e"}},
		{in: `{"d": [3,[4,5,[6,7,8]]], "e":9, "fname":[10,11,[12,13]]}`, want: []string{"d", "e", "fname"}},
		{in: `{"a":1, "b": {"c":2}, "d": 3, "e":4}`, want: []string{"a", "b_c", "d", "e"}},
		{in: `{"b":1,"a":2}`, want: []string{"b", "a"}},
		{
			in:   `{"a":1,"b":2,"c":{"c1":3,"c2":4,"c3":{"d1":5,"d2":6},"c5":7},"e":8}`,
			want: []string{"a", "b", "c_c1", "c_c2", "c_c3_d1", "c_c3_d2", "c_c5", "e"},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			t.Parallel()

			require.True(t, stdj.Valid([]byte(tc.in)))

			gotCols, err := json.ColumnOrderFlat([]byte(tc.in))
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, gotCols)
		})
	}
}

func TestJSONData_Cities(t *testing.T) {
	t.Parallel()
	tu.SkipWindows(t, "Takes too long on Windows CI")
	tu.SkipShort(t, true)

	// Every admin1 value of cities.small.json is an integer string, such as
	// "06", so the column is int. In cities.large.json, admin1 values after
	// the sample, such as "BRC", make the column text, but the values before
	// were inserted as ints, so "06" becomes "6" there too.
	const wantCSV = `name,lat,lng,country,admin1,admin2
Sant Julià de Lòria,42.46372,1.49129,AD,6,
Pas de la Casa,42.54277,1.73361,AD,3,
Ordino,42.55623,1.53319,AD,5,`

	testCases := []struct {
		name         string
		wantRowCount int
	}{
		{
			name:         "cities.small.json",
			wantRowCount: citiesSmallObjCount,
		},
		{
			name:         "cities.large.json",
			wantRowCount: citiesLargeObjCount,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tr := testrun.New(context.Background(), t, nil).Hush()
			src := &source.Source{
				Handle:   "@cities",
				Type:     drivertype.JSON,
				Location: proj.Abs(filepath.Join("drivers/json/testdata/", tc.name)),
			}
			tr = tr.Add(*src)
			err := tr.Exec("--csv", ".data | .[0:3]")
			require.NoError(t, err)
			require.Equal(t, wantCSV, tr.OutString())

			// FIXME: test inspect table row count
		})
	}
}

func Test_Cities_MixedFieldKind(t *testing.T) {
	src := &source.Source{
		Handle:   "@cities",
		Type:     drivertype.JSON,
		Location: proj.Abs("drivers/json/testdata/cities.sample-mixed-10.json"),
	}

	tr := testrun.New(context.Background(), t, nil).Hush()
	tr.Add(*src)

	require.NoError(t, tr.Exec("config", "set", driver.OptIngestSampleSize.Key(), "2"))

	err := tr.Reset().Exec("inspect", "-j")
	require.NoError(t, err)
	var md *metadata.Source
	tr.Bind(&md)
	t.Log(md.Name)
	colAdmin1 := md.Table("data").Column("admin1")
	require.NotNil(t, colAdmin1)
	require.Equal(t, kind.Text.String(), colAdmin1.Kind.String())
}
