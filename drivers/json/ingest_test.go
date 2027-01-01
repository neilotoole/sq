package json_test

import (
	"bytes"
	"context"
	"database/sql"
	stdj "encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/json"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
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
		newRdrFn := func(_ context.Context) (io.ReadCloser, error) {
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
			wantKinds: []kind.Kind{kind.Text},
		},
		{
			name: "int_overflow_later_row",
			input: `{"a": 1}
{"a": 12345678901234567890}`,
			wantRows:  2,
			wantCols:  []string{"a"},
			wantKinds: []kind.Kind{kind.Text},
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

// TestIngest_IntOverflow checks that integer literals within the int64
// range stay exact and numbers that would round use text storage.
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
			wantKind: kind.Text,
			wantVals: []any{"12345678901234567890"},
		},
		{
			name:     "overflow_negative",
			nums:     []string{"-12345678901234567890"},
			wantKind: kind.Text,
			wantVals: []any{"-12345678901234567890"},
		},
		{
			name:     "overflow_first_row",
			nums:     []string{"12345678901234567890", "1"},
			wantKind: kind.Text,
			wantVals: []any{"12345678901234567890", "1"},
		},
		{
			name:     "overflow_later_row",
			nums:     []string{"1", "12345678901234567890"},
			wantKind: kind.Text,
			wantVals: []any{"1", "12345678901234567890"},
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

// TestIngest_StringBools verifies that strings in a boolean column are stored
// as booleans, alone or with real booleans, so that filters match (#2552). If a
// later value changes the column to text, the strings keep their spelling.
func TestIngest_StringBools(t *testing.T) {
	t.Parallel()

	for _, format := range singleColFormats {
		for _, tc := range []struct {
			name       string
			vals       []string
			sampleSize int
			want       []any
		}{
			{"strings", []string{`"true"`, `"F"`, `"yes"`, `"no"`}, 0, []any{int64(1), int64(0), int64(1), int64(0)}},
			{
				"mixed",
				[]string{`true`, `"FALSE"`, `null`, `"yes"`, `false`},
				0,
				[]any{int64(1), int64(0), nil, int64(1), int64(0)},
			},
			{"late_string", []string{`true`, `false`, `"no"`}, 1, []any{int64(1), int64(0), int64(0)}},
			{"null_then_string", []string{`null`, `"T"`, `"off"`}, 1, []any{nil, int64(1), int64(0)}},
			{"then_text", []string{`"TRUE"`, `"F"`, `"maybe"`}, 1, []any{"TRUE", "F", "maybe"}},
		} {
			t.Run(tu.Name(format.name, tc.name), func(t *testing.T) {
				t.Parallel()

				th := testh.New(t)
				grip, err := th.Grips().OpenEphemeral(th.Context)
				require.NoError(t, err)
				newRdrFn := func(context.Context) (io.ReadCloser, error) {
					return io.NopCloser(strings.NewReader(format.inputFn(tc.vals))), nil
				}
				job := json.NewIngestJob(grip.Source(), newRdrFn, grip, tc.sampleSize, true)
				require.NoError(t, format.ingestFn(th.Context, job))

				db, err := grip.DB(th.Context)
				require.NoError(t, err)
				// The expression has no declared type, so the database driver
				// returns each value as it's stored.
				rows, err := db.QueryContext(th.Context, "SELECT coalesce(a, NULL) FROM data ORDER BY rowid")
				require.NoError(t, err)
				defer func() { require.NoError(t, rows.Close()) }()
				var got []any
				for rows.Next() {
					var v any
					require.NoError(t, rows.Scan(&v))
					got = append(got, v)
				}
				require.NoError(t, rows.Err())
				require.Equal(t, tc.want, got)
			})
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
		wantVals []any // If set, check the fully sampled values too.
		// lossy holds, by sample size, the values ingested where they differ
		// from those ingested with every row sampled. The input is read
		// once, so values inserted before the column widened keep their
		// conversion to the sampled kind.
		lossy map[int][]any
	}{
		{
			name:     "leading_zero_then_text",
			vals:     []string{`"0001"`, `"foo"`},
			wantKind: kind.Text,
			lossy:    map[int][]any{1: {"1", "foo"}},
		},
		{
			name:     "precision",
			vals:     []string{"12345678901234567890123", "0.1234567890123456789", "1.5"},
			wantKind: kind.Text,
			wantVals: []any{"12345678901234567890123", "0.1234567890123456789", "1.5"},
		},
		{
			name:     "distinct_decimals",
			vals:     []string{"-2175.9952394839715", "-2175.9952394839716"},
			wantKind: kind.Text,
			wantVals: []any{"-2175.9952394839715", "-2175.9952394839716"},
		},
		{
			name:     "mixed_float_text",
			vals:     []string{"1.5", "2.0", "1e300", `"x"`},
			wantKind: kind.Text,
			wantVals: []any{"1.5", "2", "1e+300", "x"},
		},
		{
			name:     "precision_before_and_after_widening",
			vals:     []string{"0.1234567890123456", "0.1234567890123456789", "0.1234567890123456"},
			wantKind: kind.Text,
			wantVals: []any{"0.1234567890123456", "0.1234567890123456789", "0.1234567890123456"},
		},
		{
			name:     "late_precision",
			vals:     []string{"1.5", "0.25", "0.1234567890123456789"},
			wantKind: kind.Text,
			wantVals: []any{"1.5", "0.25", "0.1234567890123456789"},
		},
		{
			name:     "exponent_precision",
			vals:     []string{"9007199254740993", "-1.234567890123456789e+12"},
			wantKind: kind.Text,
			wantVals: []any{"9007199254740993", "-1.234567890123456789e+12"},
		},
		{
			// Widening through float on the way to decimal must not
			// round two distinct integers to the same value (gh1486).
			name:     "bigint_float_decimal",
			vals:     []string{`null`, `9007199254740992`, `9007199254740993`, `1.5`, `"2"`},
			wantKind: kind.Decimal,
			wantVals: []any{
				nil, decimal.NewFromInt(9007199254740992), decimal.NewFromInt(9007199254740993),
				decimal.New(15, -1), decimal.NewFromInt(2),
			},
		},
		{
			name:     "float_bigint_text",
			vals:     []string{`1.5`, `9007199254740993`, `"x"`},
			wantKind: kind.Text,
		},
		{name: "int_then_text", vals: []string{`1`, `2`, `"abc"`}, wantKind: kind.Text},
		{name: "int_text_digits", vals: []string{`1`, `"word"`, `"0002"`}, wantKind: kind.Text},
		{name: "date_digits", vals: []string{`"2025-01-01"`, `"007"`, `"1e5"`}, wantKind: kind.Text},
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
			name:     "null_then_bool",
			vals:     []string{`null`, `null`, `"yes"`, `"no"`},
			wantKind: kind.Bool,
		},
		{name: "bool_then_strings", vals: []string{`true`, `"yes"`, `"no"`}, wantKind: kind.Bool},
		{name: "bool_blank_then_strings", vals: []string{`true`, `""`, `"yes"`, `"no"`}, wantKind: kind.Bool},
		{name: "blank_then_date", vals: []string{`""`, `"02 Jan 2025"`, `"03 Jan 2025"`}, wantKind: kind.Date},
		{name: "blank_then_time", vals: []string{`""`, `"2:30 PM"`, `"3:45 PM"`}, wantKind: kind.Time},
		{
			name:     "blank_then_uuid",
			vals:     []string{`""`, `"F47AC10B-58CC-4372-A567-0E02B2C3D479"`, `""`},
			wantKind: kind.UUID,
		},
		{
			// "Jan 12, 2025" matches both "Jan _2, 2006" and "Jan 2, 2006";
			// the later "Jan 2, 2025" narrows the layout to "Jan 2, 2006".
			name:     "date_narrow_layout",
			vals:     []string{`"Jan 12, 2025"`, `"Jan 2, 2025"`},
			wantKind: kind.Date,
		},
		{
			// "yes" and "no" are munged to "true"/"false" while the column is
			// bool, then "maybe" widens the column to text.
			name:     "bool_yes_then_text",
			vals:     []string{`"yes"`, `"no"`, `"maybe"`},
			wantKind: kind.Text,
			lossy: map[int][]any{
				1: {"true", "false", "maybe"},
				2: {"true", "false", "maybe"},
			},
		},
		{
			// "Jan 2, 2025" is munged to "2025-01-02" while the column is
			// date, then "unknown" widens the column to text.
			name:     "non_iso_date_then_text",
			vals:     []string{`"Jan 2, 2025"`, `"unknown"`},
			wantKind: kind.Text,
			lossy:    map[int][]any{1: {"2025-01-02", "unknown"}},
		},
		{
			// "2:30 PM" is munged to "14:30:00" while the column is time,
			// then "unknown" widens the column to text.
			name:     "time_then_text",
			vals:     []string{`"2:30 PM"`, `"unknown"`},
			wantKind: kind.Text,
			lossy:    map[int][]any{1: {"14:30:00", "unknown"}},
		},
		{
			// RFC 3339 values are inserted as datetimes while the column is
			// datetime, then "unknown" widens the column to text. The values
			// inserted before it read back in the form SQLite stores a
			// datetime in, not as given.
			name: "rfc3339_datetime_then_text",
			vals: []string{
				`"2025-01-02T10:00:00Z"`,
				`"2025-01-03T10:00:00+05:00"`,
				`"unknown"`,
			},
			wantKind: kind.Text,
			lossy: map[int][]any{
				1: {"2025-01-02 10:00:00+00:00", "2025-01-03 10:00:00+05:00", "unknown"},
				2: {"2025-01-02 10:00:00+00:00", "2025-01-03 10:00:00+05:00", "unknown"},
			},
		},
		{name: "int_fits", vals: []string{`1`, `2`, `3`}, wantKind: kind.Int},
		{name: "null_then_inf", vals: []string{`null`, `null`, `"Inf"`}, wantKind: kind.Text},
		{name: "null_then_binary_exponent", vals: []string{`null`, `null`, `"1p2"`}, wantKind: kind.Text},
		{name: "null_then_digit_separator", vals: []string{`null`, `null`, `"1_000e2"`}, wantKind: kind.Text},
		{
			name:     "null_then_out_of_range",
			vals:     []string{`null`, `null`, `"` + strings.Repeat("9", 309) + `"`},
			wantKind: kind.Text,
		},
		{
			// The new insert statement must keep the blank as text.
			name:     "int_text_blank",
			vals:     []string{`1`, `"x"`, `""`},
			wantKind: kind.Text,
		},
		{
			// The sampled value fits a layout that requires "Z", and the
			// later one a more general layout that parses both.
			name:     "datetime_offset",
			vals:     []string{`"2025-01-01T00:00:00Z"`, `"2025-01-02T01:00:00+01:00"`},
			wantKind: kind.Datetime,
		},
		{
			// The UUID, inserted while the column was uuid, keeps its
			// conversion to lowercase. 00123 is kept as text, not stored as
			// the integer 123.
			name:     "uuid_then_text",
			vals:     []string{`"F47AC10B-58CC-4372-A567-0E02B2C3D479"`, `"00123"`},
			wantKind: kind.Text,
			lossy:    map[int][]any{1: {"f47ac10b-58cc-4372-a567-0e02b2c3d479", "00123"}},
		},
	}

	for _, format := range singleColFormats {
		for _, tc := range testCases {
			t.Run(format.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				wantKind, wantVals := ingestSingleCol(t, format, tc.vals, 0)
				require.Equal(t, tc.wantKind, wantKind)
				if tc.wantVals != nil {
					require.Equal(t, tc.wantVals, wantVals)
				}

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

	th := testh.New(t)
	grip, err := th.Grips().OpenEphemeral(th.Context)
	require.NoError(t, err)
	src := grip.Source()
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
		{in: `[`, wantErr: true},
		{in: `[{"a":1}`, wantErr: true},
		{in: `[{"a":1},`, wantErr: true},
		{in: `[{"a":1} {"a":2}]`, wantErr: true},
		{in: `[{"a":1}}`, wantErr: true},
		{in: `[{"a":1}],`, wantErr: true},
		{in: `[{"a":1}] [{"a":2}]`, wantErr: true},
		{in: `[null]`, wantErr: true},
		{in: `[null,{"a":1}]`, wantErr: true},
		{in: `[{"a":1},null]`, wantErr: true},
		{in: `[{"a":1},null,{"a":2}]`, wantErr: true},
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
				Location: location.Parse(drivertype.JSON, proj.Abs(filepath.Join("drivers/json/testdata/", tc.name))),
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
		Location: location.Parse(drivertype.JSON, proj.Abs("drivers/json/testdata/cities.sample-mixed-10.json")),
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

// TestIngest_UUID verifies that, for each of JSON, JSONL and JSONA, a field
// of UUIDs is ingested as kind.UUID with lowercase values, that a JSON null
// stays NULL, and that a filter in the input's (uppercase) case matches.
func TestIngest_UUID(t *testing.T) {
	t.Parallel()

	const (
		upper1 = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
		upper2 = "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11"
		lower1 = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		lower2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	)

	formats := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			input: `[{"id": "` + upper1 + `", "n": 1},
{"id": null, "n": 2},
{"id": "` + upper2 + `", "n": 3}]`,
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			input: `{"id": "` + upper1 + `", "n": 1}
{"id": null, "n": 2}
{"id": "` + upper2 + `", "n": 3}`,
		},
		{
			name:     "jsona",
			ingestFn: json.IngestJSONA,
			input: `["` + upper1 + `", 1]
[null, 2]
["` + upper2 + `", 3]`,
		},
	}

	for _, format := range formats {
		t.Run(format.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(format.input)), nil
			}

			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, 1000, true)
			require.NoError(t, format.ingestFn(th.Context, job))

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
			require.NoError(t, err)
			require.Equal(t, []kind.Kind{kind.UUID, kind.Int}, sink.RecMeta.Kinds())
			require.Len(t, sink.Recs, 3)
			require.Equal(t, lower1, sink.Recs[0][0])
			require.Nil(t, sink.Recs[1][0])
			require.Equal(t, lower2, sink.Recs[2][0])

			colID := sink.RecMeta.Names()[0]
			sink, err = th.QuerySQL(src, nil, `SELECT * FROM data WHERE "`+colID+`" = ?`, upper2)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
			require.Equal(t, lower2, sink.Recs[0][0])
		})
	}
}

// TestIngest_UUID_LateField verifies that, for JSON and JSONL, a UUID field
// that first appears after the initial schema has been created is added
// as a UUID column, declared case-insensitive: a filter in the input's
// (uppercase) case matches the lowercased value.
func TestIngest_UUID_LateField(t *testing.T) {
	t.Parallel()

	const (
		upper = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
		lower = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	)

	formats := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			input:    `[{"n": 1}, {"n": 2}, {"n": 3, "u": "` + upper + `"}, {"n": 4}]`,
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			input:    "{\"n\": 1}\n{\"n\": 2}\n{\"n\": 3, \"u\": \"" + upper + "\"}\n{\"n\": 4}",
		},
	}

	for _, format := range formats {
		t.Run(format.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(format.input)), nil
			}

			// With sample size 1, the schema is created after the first
			// object, so "u" arrives via ALTER TABLE ADD COLUMN.
			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, 1, true)
			require.NoError(t, format.ingestFn(th.Context, job))

			sink, err := th.QuerySQL(src, nil, "SELECT n, u FROM data ORDER BY n")
			require.NoError(t, err)
			require.Equal(t, []kind.Kind{kind.Int, kind.UUID}, sink.RecMeta.Kinds())
			require.Len(t, sink.Recs, 4)
			require.Equal(t, lower, sink.Recs[2][1])

			sink, err = th.QuerySQL(src, nil, "SELECT n FROM data WHERE u = ?", upper)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
			require.Equal(t, int64(3), sink.Recs[0][0])
		})
	}
}

// TestIngest_UUID_LateNonUUID verifies that, for JSON and JSONL, a value
// that isn't a UUID, arriving after the schema has created a UUID column,
// widens the column to text rather than failing the ingest.
func TestIngest_UUID_LateNonUUID(t *testing.T) {
	t.Parallel()

	const upper = "F47AC10B-58CC-4372-A567-0E02B2C3D479"

	formats := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			input:    `[{"u": "` + upper + `"}, {"u": "hello"}]`,
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			input:    "{\"u\": \"" + upper + "\"}\n{\"u\": \"hello\"}",
		},
	}

	for _, format := range formats {
		t.Run(format.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(format.input)), nil
			}

			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, 1, true)
			require.NoError(t, format.ingestFn(th.Context, job))

			sink, err := th.QuerySQL(src, nil, "SELECT u FROM data")
			require.NoError(t, err)
			require.Equal(t, []kind.Kind{kind.Text}, sink.RecMeta.Kinds())
			require.Len(t, sink.Recs, 2)
			require.Equal(t, "hello", sink.Recs[1][0])
		})
	}
}

// TestIngest_UUID_WidenCaseSensitive verifies that, for JSON and JSONL, a
// UUID column widened to text by a later value compares case-sensitively, as
// a text column does when the whole input is sampled: the widened column
// doesn't keep the COLLATE NOCASE of the UUID column.
func TestIngest_UUID_WidenCaseSensitive(t *testing.T) {
	t.Parallel()

	const upper = "F47AC10B-58CC-4372-A567-0E02B2C3D479"

	formats := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			input:    `[{"n": 1, "u": "` + upper + `"}, {"n": 2, "u": "hello"}, {"n": 3, "u": "HELLO"}]`,
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			input: `{"n": 1, "u": "` + upper + `"}` + "\n" + `{"n": 2, "u": "hello"}` + "\n" +
				`{"n": 3, "u": "HELLO"}`,
		},
	}

	for _, format := range formats {
		t.Run(format.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(format.input)), nil
			}

			// With sample size 1, the column is created as UUID from the
			// first object, and "hello" widens it to text.
			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, 1, true)
			require.NoError(t, format.ingestFn(th.Context, job))

			sink, err := th.QuerySLQ(src.Handle+`.data | where(.u == "hello") | .n, .u`, nil)
			require.NoError(t, err)
			require.Equal(t, []kind.Kind{kind.Int, kind.Text}, sink.RecMeta.Kinds())
			require.Len(t, sink.Recs, 1)
			require.Equal(t, int64(2), sink.Recs[0][0])
			require.Equal(t, "hello", sink.Recs[0][1])
		})
	}
}

// TestIngest_WidenThenEmpty verifies that, for JSON and JSONL, a value
// inserted after a column is widened to text is munged for the widened
// column. The insert statement for the same fields is cached, so it must be
// dropped when the table's schema changes. Otherwise the cached statement,
// prepared for an int column, would munge "" to NULL instead of keeping it,
// as for a text column.
//
// The int case guards the cache drop. The UUID case pins the same outcome
// for a widened UUID column, but doesn't guard the drop: the SQLite insert
// munge keeps "" for kind.UUID too.
func TestIngest_WidenThenEmpty(t *testing.T) {
	t.Parallel()

	firsts := []struct {
		name string
		val  string // The first value of "u", as JSON.
	}{
		{name: "int", val: `7`},
		{name: "uuid", val: `"F47AC10B-58CC-4372-A567-0E02B2C3D479"`},
	}

	formats := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    func(first string) string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			input: func(first string) string {
				return `[{"n": 1, "u": ` + first + `}, {"n": 2, "u": "hello"}, {"n": 3, "u": ""}]`
			},
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			input: func(first string) string {
				return `{"n": 1, "u": ` + first + "}\n" + `{"n": 2, "u": "hello"}` + "\n" + `{"n": 3, "u": ""}`
			},
		},
	}

	for _, first := range firsts {
		for _, format := range formats {
			t.Run(first.name+"_"+format.name, func(t *testing.T) {
				t.Parallel()

				input := format.input(first.val)
				newRdrFn := func(context.Context) (io.ReadCloser, error) {
					return io.NopCloser(strings.NewReader(input)), nil
				}

				// With sample size 1, the column is created from the
				// first object, and "hello" widens it to text.
				th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
				job := json.NewIngestJob(src, newRdrFn, grip, 1, true)
				require.NoError(t, format.ingestFn(th.Context, job))

				sink, err := th.QuerySQL(src, nil, "SELECT n, u FROM data ORDER BY n")
				require.NoError(t, err)
				require.Equal(t, []kind.Kind{kind.Int, kind.Text}, sink.RecMeta.Kinds())
				require.Len(t, sink.Recs, 3)
				require.Equal(t, "hello", sink.Recs[1][1])
				require.Equal(t, "", sink.Recs[2][1])
			})
		}
	}
}

// TestIngest_LateLosslessFloat verifies that, for JSON and JSONL, a late
// value such as 4.0 that is a whole number doesn't widen an int column to
// float. The sample converts such a value to an int, and so must the check of
// a value against a column that already exists.
func TestIngest_LateLosslessFloat(t *testing.T) {
	t.Parallel()

	formats := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			input:    `[{"n": 1}, {"n": 2}, {"n": 3}, {"n": 4.0}]`,
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			input:    "{\"n\": 1}\n{\"n\": 2}\n{\"n\": 3}\n{\"n\": 4.0}\n",
		},
	}

	for _, format := range formats {
		t.Run(format.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(format.input)), nil
			}

			// With sample size 2, the column is created as int before 4.0
			// is read.
			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, 2, true)
			require.NoError(t, format.ingestFn(th.Context, job))

			sink, err := th.QuerySQL(src, nil, "SELECT n FROM data ORDER BY n")
			require.NoError(t, err)
			require.Equal(t, []kind.Kind{kind.Int}, sink.RecMeta.Kinds())
			require.Len(t, sink.Recs, 4)
			require.Equal(t, int64(4), sink.Recs[3][0])
		})
	}
}

// TestIngest_MixedDateLayouts verifies that, for JSON and JSONL, a date or
// datetime field whose values use more than one layout widens cleanly to text
// and still ingests.
func TestIngest_MixedDateLayouts(t *testing.T) {
	t.Parallel()

	inputs := []struct {
		name  string
		input string
	}{
		{name: "date", input: `[{"d":"2020-01-01"},{"d":"02 Jan 2020"}]`},
		{name: "datetime", input: `[{"d":"2020-01-01T00:00:00Z"},{"d":"Mon Jan 2 15:04:05 2006"}]`},
		{name: "date_late", input: `[{"d":"2020-01-01"},{"d":"2020-01-02"},{"d":"02 Jan 2020"}]`},
	}

	formats := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		inputFn  func(t *testing.T, objs []any) string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			inputFn: func(t *testing.T, objs []any) string {
				t.Helper()
				b, err := stdj.Marshal(objs)
				require.NoError(t, err)
				return string(b)
			},
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			inputFn: func(t *testing.T, objs []any) string {
				t.Helper()
				lines := make([]string, len(objs))
				for i, obj := range objs {
					b, err := stdj.Marshal(obj)
					require.NoError(t, err)
					lines[i] = string(b)
				}
				return strings.Join(lines, "\n")
			},
		},
	}

	for _, format := range formats {
		for _, in := range inputs {
			for _, sampleSize := range []int{1, 1000} {
				name := format.name + "/" + in.name + "/sample_" + strconv.Itoa(sampleSize)
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					var objs []any
					require.NoError(t, stdj.Unmarshal([]byte(in.input), &objs))
					input := format.inputFn(t, objs)
					newRdrFn := func(context.Context) (io.ReadCloser, error) {
						return io.NopCloser(strings.NewReader(input)), nil
					}

					th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
					job := json.NewIngestJob(src, newRdrFn, grip, sampleSize, true)
					require.NoError(t, format.ingestFn(th.Context, job))

					sink, err := th.QuerySQL(src, nil, "SELECT * FROM data")
					require.NoError(t, err)
					require.Equal(t, []kind.Kind{kind.Text}, sink.RecMeta.Kinds())
					require.Len(t, sink.Recs, len(objs))
				})
			}
		}
	}
}

// TestIngest_MungeFuncs verifies that JSON, JSONL and JSONA ingest apply the
// kind.Detector munge funcs for Date, Time, Datetime, Bool, and UUID columns,
// including when layouts narrow across rows, when a bool column transitions
// from native booleans to string booleans, and when a late value widens a
// column to text.
func TestIngest_MungeFuncs(t *testing.T) {
	t.Parallel()

	t.Run("values", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			name     string
			vals     []string
			wantKind kind.Kind
			wantVals []any
			// wantTimes, if set, compares each row's time.Time instant with
			// time.Time.Equal (ignoring Location pointer identity for fixed
			// zones returned by SQLite).
			wantTimes []time.Time
		}{
			{
				name:     "non_iso_dates",
				vals:     []string{`"Jan 2, 2025"`, `"Feb 3, 2025"`},
				wantKind: kind.Date,
				wantTimes: []time.Time{
					time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC),
					time.Date(2025, 2, 3, 0, 0, 0, 0, time.UTC),
				},
			},
			{
				name:     "date_layout_narrowing_space_day",
				vals:     []string{`"Jan 12, 2025"`, `"Jan 2, 2025"`, `"Feb 3, 2025"`},
				wantKind: kind.Date,
				wantTimes: []time.Time{
					time.Date(2025, 1, 12, 0, 0, 0, 0, time.UTC),
					time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC),
					time.Date(2025, 2, 3, 0, 0, 0, 0, time.UTC),
				},
			},
			{
				name:     "date_layout_narrowing_dash_day",
				vals:     []string{`"12-Jan-2025"`, `"2-Jan-2025"`},
				wantKind: kind.Date,
				wantTimes: []time.Time{
					time.Date(2025, 1, 12, 0, 0, 0, 0, time.UTC),
					time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC),
				},
			},
			{
				name:     "bool_yes_no",
				vals:     []string{`"yes"`, `"no"`, `"YES"`, `"NO"`},
				wantKind: kind.Bool,
				wantVals: []any{true, false, true, false},
			},
			{
				name:     "bool_native_then_yes_no",
				vals:     []string{`true`, `"yes"`, `"no"`, `false`},
				wantKind: kind.Bool,
				wantVals: []any{true, true, false, false},
			},
			{
				name:     "datetime_ansic",
				vals:     []string{`"Mon Jan 2 15:04:05 2006"`, `"Tue Jan 3 09:08:07 2006"`},
				wantKind: kind.Datetime,
				wantTimes: []time.Time{
					time.Date(2006, 1, 2, 15, 4, 5, 0, time.UTC),
					time.Date(2006, 1, 3, 9, 8, 7, 0, time.UTC),
				},
			},
			{
				name:     "datetime_no_seconds",
				vals:     []string{`"2025-01-02 15:04"`, `"2025-02-03 08:09"`},
				wantKind: kind.Datetime,
				wantTimes: []time.Time{
					time.Date(2025, 1, 2, 15, 4, 0, 0, time.UTC),
					time.Date(2025, 2, 3, 8, 9, 0, 0, time.UTC),
				},
			},
			{
				name:     "datetime_layout_narrowing_offset",
				vals:     []string{`"2025-01-01T00:00:00Z"`, `"2025-01-02T01:00:00+01:00"`},
				wantKind: kind.Datetime,
				wantTimes: []time.Time{
					time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
					time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC),
				},
			},
			{
				name:     "time_12h",
				vals:     []string{`"2:30 PM"`, `"9:05 AM"`},
				wantKind: kind.Time,
				wantVals: []any{"14:30:00", "09:05:00"},
			},
			{
				name:     "time_hhmm",
				vals:     []string{`"09:30"`, `"18:45"`},
				wantKind: kind.Time,
				wantVals: []any{"09:30:00", "18:45:00"},
			},
			{
				name:     "uuid_with_null_and_empty",
				vals:     []string{`"F47AC10B-58CC-4372-A567-0E02B2C3D479"`, `null`, `""`},
				wantKind: kind.UUID,
				wantVals: []any{"f47ac10b-58cc-4372-a567-0e02b2c3d479", nil, nil},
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

						gotKind, gotVals := ingestSingleCol(t, format, tc.vals, sampleSize)
						require.Equal(t, tc.wantKind, gotKind)

						if tc.wantTimes != nil {
							require.Len(t, gotVals, len(tc.wantTimes))
							for i, wantT := range tc.wantTimes {
								gotT, ok := gotVals[i].(time.Time)
								require.True(t, ok, "row %d: expected time.Time, got %T (%v)", i, gotVals[i], gotVals[i])
								require.True(t, wantT.Equal(gotT), "row %d: want %s, got %s", i, wantT, gotT)
							}
							return
						}

						require.Equal(t, tc.wantVals, gotVals)
					})
				}
			}
		}
	})

	t.Run("widen_and_clear_munge", func(t *testing.T) {
		t.Parallel()

		// With sampleSize 1, row 1 establishes the typed column and is munged.
		// Row 2 doesn't fit, so the column widens to text and its munge func
		// is cleared. Row 3 must then be inserted unmunged as plain text.
		testCases := []struct {
			name     string
			vals     []string
			wantVals []any
		}{
			{
				name:     "date_then_text_then_date",
				vals:     []string{`"Jan 2, 2025"`, `"not-a-date"`, `"Feb 3, 2025"`},
				wantVals: []any{"2025-01-02", "not-a-date", "Feb 3, 2025"},
			},
			{
				name:     "date_then_other_layout",
				vals:     []string{`"Jan 2, 2025"`, `"2025-02-03"`, `"Mar 4, 2025"`},
				wantVals: []any{"2025-01-02", "2025-02-03", "Mar 4, 2025"},
			},
			{
				name:     "date_then_number",
				vals:     []string{`"Jan 2, 2025"`, `42`, `"Feb 3, 2025"`},
				wantVals: []any{"2025-01-02", "42", "Feb 3, 2025"},
			},
			{
				name:     "bool_yes_then_maybe_then_no",
				vals:     []string{`"yes"`, `"maybe"`, `"no"`},
				wantVals: []any{"true", "maybe", "no"},
			},
			{
				name:     "bool_yes_then_number",
				vals:     []string{`"yes"`, `42`, `"no"`},
				wantVals: []any{"true", "42", "no"},
			},
			{
				name:     "time_then_text_then_time",
				vals:     []string{`"2:30 PM"`, `"noon"`, `"3:45 PM"`},
				wantVals: []any{"14:30:00", "noon", "3:45 PM"},
			},
		}

		for _, format := range singleColFormats {
			for _, tc := range testCases {
				t.Run(format.name+"/"+tc.name, func(t *testing.T) {
					t.Parallel()

					gotKind, gotVals := ingestSingleCol(t, format, tc.vals, 1)
					require.Equal(t, kind.Text, gotKind)
					require.Equal(t, tc.wantVals, gotVals)
				})
			}
		}
	})

	t.Run("null_and_missing_fields", func(t *testing.T) {
		t.Parallel()

		formats := []struct {
			name     string
			ingestFn func(context.Context, *json.IngestJob) error
			input    string
		}{
			{
				name:     "json",
				ingestFn: json.IngestJSON,
				input: `[
					{"n": 1, "d": "Jan 2, 2025", "b": "yes", "t": "2:30 PM", "u": "F47AC10B-58CC-4372-A567-0E02B2C3D479"},
					{"n": 2, "d": null, "b": null, "t": null, "u": null},
					{"n": 3},
					{"n": 4, "d": "Feb 3, 2025", "b": "no", "t": "9:05 AM", "u": "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11"}
				]`,
			},
			{
				name:     "jsonl",
				ingestFn: json.IngestJSONL,
				input: `{"n": 1, "d": "Jan 2, 2025", "b": "yes", "t": "2:30 PM", "u": "F47AC10B-58CC-4372-A567-0E02B2C3D479"}
{"n": 2, "d": null, "b": null, "t": null, "u": null}
{"n": 3}
{"n": 4, "d": "Feb 3, 2025", "b": "no", "t": "9:05 AM", "u": "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11"}`,
			},
		}

		for _, format := range formats {
			for _, sampleSize := range []int{0, 1} {
				name := format.name + "/sample_" + strconv.Itoa(sampleSize)
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					newRdrFn := func(context.Context) (io.ReadCloser, error) {
						return io.NopCloser(strings.NewReader(format.input)), nil
					}

					th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
					job := json.NewIngestJob(src, newRdrFn, grip, sampleSize, true)
					require.NoError(t, format.ingestFn(th.Context, job))

					sink, err := th.QuerySQL(src, nil, "SELECT n, d, b, t, u FROM data ORDER BY n")
					require.NoError(t, err)
					require.Equal(t, []kind.Kind{kind.Int, kind.Date, kind.Bool, kind.Time, kind.UUID},
						sink.RecMeta.Kinds())
					require.Len(t, sink.Recs, 4)

					require.Equal(t, time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC), sink.Recs[0][1])
					require.Equal(t, true, sink.Recs[0][2])
					require.Equal(t, "14:30:00", sink.Recs[0][3])
					require.Equal(t, "f47ac10b-58cc-4372-a567-0e02b2c3d479", sink.Recs[0][4])

					// Row 2 has explicit nulls; row 3 omits the fields.
					for _, rowIdx := range []int{1, 2} {
						for colIdx := 1; colIdx <= 4; colIdx++ {
							require.Nil(t, sink.Recs[rowIdx][colIdx], "row %d col %d", rowIdx, colIdx)
						}
					}

					require.Equal(t, time.Date(2025, 2, 3, 0, 0, 0, 0, time.UTC), sink.Recs[3][1])
					require.Equal(t, false, sink.Recs[3][2])
					require.Equal(t, "09:05:00", sink.Recs[3][3])
					require.Equal(t, "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", sink.Recs[3][4])
				})
			}
		}
	})

	t.Run("cli_jsonl_output", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			name     string
			srcType  drivertype.Type
			filename string
			content  string
			wantOut  string
		}{
			{
				name:     "dates_json",
				srcType:  drivertype.JSON,
				filename: "dates.json",
				content:  `[{"d":"Jan 2, 2025"},{"d":"Feb 3, 2025"}]`,
				wantOut:  "{\"d\": \"2025-01-02\"}\n{\"d\": \"2025-02-03\"}",
			},
			{
				name:     "dates_jsonl",
				srcType:  drivertype.JSONL,
				filename: "dates.jsonl",
				content:  "{\"d\":\"Jan 2, 2025\"}\n{\"d\":\"Feb 3, 2025\"}\n",
				wantOut:  "{\"d\": \"2025-01-02\"}\n{\"d\": \"2025-02-03\"}",
			},
			{
				name:     "yesno_json",
				srcType:  drivertype.JSON,
				filename: "yesno.json",
				content:  `[{"a":"yes"},{"a":"no"}]`,
				wantOut:  "{\"a\": true}\n{\"a\": false}",
			},
			{
				name:     "yesno_jsonl",
				srcType:  drivertype.JSONL,
				filename: "yesno.jsonl",
				content:  "{\"a\":\"yes\"}\n{\"a\":\"no\"}\n",
				wantOut:  "{\"a\": true}\n{\"a\": false}",
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				fpath := filepath.Join(tu.TempDir(t), tc.filename)
				require.NoError(t, os.WriteFile(fpath, []byte(tc.content), 0o600))

				tr := testrun.New(context.Background(), t, nil).Hush()
				tr = tr.Add(source.Source{
					Handle:   "@t",
					Location: location.Parse(tc.srcType, fpath),
				})
				require.NoError(t, tr.Exec("@t.data", "--jsonl"))
				require.Equal(t, tc.wantOut, tr.OutString())
			})
		}
	})
}

// TestIngest_DuckDBDecimal checks floats both before and after the value
// that requires an exact decimal column.
func TestIngest_DuckDBDecimal(t *testing.T) {
	const (
		f      = "123456789012345.5"
		n      = "12345678901234567890123"
		first  = `{"a":` + f + `}`
		second = `{"a":` + n + `}`
	)
	for format, data := range map[string]string{
		"json":  "[" + first + "," + second + "," + first + "]",
		"jsonl": first + "\n" + second + "\n" + first + "\n",
		"jsona": "[" + f + "]\n[" + n + "]\n[" + f + "]\n",
	} {
		for _, size := range []string{"1", "100"} {
			t.Run(format+"/"+size, func(t *testing.T) {
				ctx := t.Context()
				tr := testrun.New(ctx, t, nil).Hush().UseDuckDBScratch()
				require.NoError(t, tr.Exec("config", "set", driver.OptIngestSampleSize.Key(), size))
				tr = testrun.New(ctx, t, tr).Hush().PipeStdin(data)
				require.NoError(t, tr.Exec("--ingest.driver", format, "--csv", "--header=false", ".data"))
				require.Equal(t, [][]string{{f}, {n}, {f}}, tr.BindCSV())
			})
		}
	}
}

// cancelingObjectReader returns one JSON object per Read call. After
// cancelAfter objects, it cancels the ingest ctx and keeps producing objects,
// so that the ingest sees the cancel partway through its input.
type cancelingObjectReader struct {
	cancel      context.CancelFunc
	pending     []byte
	array       bool
	n           int
	cancelAfter int
}

func (r *cancelingObjectReader) Read(p []byte) (int, error) {
	if len(r.pending) == 0 {
		switch {
		case r.array && r.n == 0:
			r.pending = []byte(`[{"a": 0}`)
		case r.array:
			r.pending = []byte(`,{"a": ` + strconv.Itoa(r.n) + `}`)
		default:
			r.pending = []byte(`{"a": ` + strconv.Itoa(r.n) + "}\n")
		}
		r.n++
		if r.n == r.cancelAfter {
			r.cancel()
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// TestIngest_cancelReleasesConnBeforeReturn verifies that when a JSON or JSONL
// ingest is canceled partway through, the ingest does not return until its tx
// is rolled back and its connection is released back to the pool (gh1689).
//
// The ingest tx was begun with the cancelable ctx, so database/sql's own
// Tx.awaitDone goroutine also rolled back the tx on cancel, racing the
// ingest's deferred rollback. When awaitDone won, the deferred Rollback
// returned ErrTxDone immediately, and the ingest returned while that goroutine
// still held (and then closed) the connection. The caller then closes the
// cache DB and deletes its file, which on Windows fails while the file is
// still open. The race is timing dependent, so the test runs many iterations.
func TestIngest_cancelReleasesConnBeforeReturn(t *testing.T) {
	tu.SkipShort(t, true)

	testCases := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		array    bool
	}{
		{name: "json", ingestFn: json.IngestJSON, array: true},
		{name: "jsonl", ingestFn: json.IngestJSONL},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			grip, err := th.Grips().OpenEphemeral(th.Context)
			require.NoError(t, err)
			src := grip.Source()
			db, err := grip.DB(th.Context)
			require.NoError(t, err)

			const iterations = 100
			for i := range iterations {
				logBuf := &bytes.Buffer{}
				log := slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
				ctx, cancel := context.WithCancel(lg.NewContext(th.Context, log))

				rdr := &cancelingObjectReader{cancel: cancel, array: tc.array, cancelAfter: 500}
				newRdrFn := func(context.Context) (io.ReadCloser, error) {
					return io.NopCloser(rdr), nil
				}
				job := json.NewIngestJob(src, newRdrFn, grip, 0, true)

				err = tc.ingestFn(ctx, job)
				cancel()
				require.ErrorIs(t, err, context.Canceled, "iteration %d", i)
				require.Zero(t, db.Stats().InUse,
					"iteration %d: tx conn still in use after the ingest returned", i)
				require.NotContains(t, logBuf.String(), "already been committed or rolled back",
					"iteration %d: tx was rolled back by another goroutine", i)
				require.NotContains(t, logBuf.String(), "connection is already closed",
					"iteration %d: conn was closed by another goroutine", i)
			}
		})
	}
}

// cancelAtEOFReader reads from r, and cancels the ingest ctx when r is
// exhausted, just before reporting io.EOF.
type cancelAtEOFReader struct {
	r      io.Reader
	cancel context.CancelFunc
}

func (r *cancelAtEOFReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if errors.Is(err, io.EOF) {
		r.cancel()
	}
	return n, err
}

// TestIngest_cancelBeforeCommitRollsBack verifies that a cancel that arrives
// after the last object is inserted, but before the commit, still rolls back
// the ingest tx. The tx ctx can't be canceled (gh1689), so tx.Commit won't
// refuse on its own; the ingest must check ctx before committing.
func TestIngest_cancelBeforeCommitRollsBack(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
	}{
		{
			name:     "json",
			ingestFn: json.IngestJSON,
			input:    `[{"a": 1},{"a": 2},{"a": 3},{"a": 4},{"a": 5}]`,
		},
		{
			name:     "jsonl",
			ingestFn: json.IngestJSONL,
			input:    "{\"a\": 1}\n{\"a\": 2}\n{\"a\": 3}\n{\"a\": 4}\n{\"a\": 5}\n",
		},
		{
			// This must not be reported as empty input.
			name:     "jsonl_no_fields",
			ingestFn: json.IngestJSONL,
			input:    "{}\n{}\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			grip, err := th.Grips().OpenEphemeral(th.Context)
			require.NoError(t, err)
			src := grip.Source()

			ctx, cancel := context.WithCancel(th.Context)
			t.Cleanup(cancel)
			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(&cancelAtEOFReader{r: strings.NewReader(tc.input), cancel: cancel}), nil
			}
			// With a sample size of 1, each object is inserted as soon as it's
			// read, so nothing is left to write after the input is exhausted.
			job := json.NewIngestJob(src, newRdrFn, grip, 1, true)

			err = tc.ingestFn(ctx, job)
			require.ErrorIs(t, err, context.Canceled)

			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			var n int
			require.NoError(t, db.QueryRowContext(th.Context,
				"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'data'").Scan(&n))
			require.Zero(t, n, "a canceled ingest must not commit")
		})
	}
}

// batchCountGrip is a driver.Grip whose SQLDriver counts the ways that rows are
// inserted.
type batchCountGrip struct {
	driver.Grip
	drvr *batchCountDriver
}

func (g *batchCountGrip) SQLDriver() driver.SQLDriver { return g.drvr }

type batchCountDriver struct {
	driver.SQLDriver
	batches int // Calls of NewBatchInsert.
	stmts   int // Calls of PrepareInsertStmt, other than by NewBatchInsert.
}

func (d *batchCountDriver) NewBatchInsert(ctx context.Context, msg string, conn *sql.Conn, db sqlz.DB,
	src *source.Source, tbl string, cols []string,
) (*driver.BatchInsert, error) {
	d.batches++
	return d.SQLDriver.NewBatchInsert(ctx, msg, conn, db, src, tbl, cols)
}

func (d *batchCountDriver) PrepareInsertStmt(ctx context.Context, db sqlz.DB, tbl string, cols []string,
	numRows int,
) (*driver.StmtExecer, error) {
	d.stmts++
	return d.SQLDriver.PrepareInsertStmt(ctx, db, tbl, cols, numRows)
}

// TestIngest_DuckDBBatch verifies that JSON and JSONL ingest into DuckDB uses
// one batch insert, even if the objects have different fields, instead of an
// INSERT per object (gh2230).
func TestIngest_DuckDBBatch(t *testing.T) {
	t.Parallel()

	const (
		repeat   = 1000
		wantRows = repeat * 5
	)
	objs := make([]string, 0, wantRows)
	for range repeat {
		objs = append(
			objs,
			`{"i": 1, "s": "a", "n": {"x": 1.5}}`,
			`{}`,
			`{"i": null, "b": true}`,
			`{"n": {"x": 2}, "arr": [1, 2], "s": ""}`,
			`{"s": 7, "i": 2.0}`,
		)
	}
	want := [][]any{
		{int64(1), "a", 1.5, nil},
		{nil, nil, nil, nil},
		{nil, nil, nil, true},
		{nil, "", 2.0, nil},
		{int64(2), "7", nil, nil},
	}

	testCases := []struct {
		name     string
		ingestFn func(context.Context, *json.IngestJob) error
		input    string
	}{
		{name: "json", ingestFn: json.IngestJSON, input: "[" + strings.Join(objs, ",") + "]"},
		{name: "jsonl", ingestFn: json.IngestJSONL, input: strings.Join(objs, "\n")},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Add(&source.Source{
				Handle: "@duck_" + tc.name,
				Location: location.Parse(drivertype.DuckDB,
					"duckdb://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "scratch.duckdb"))),
			})
			grip := th.Open(src)
			drvr := &batchCountDriver{SQLDriver: grip.SQLDriver()}
			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(tc.input)), nil
			}

			job := json.NewIngestJob(src, newRdrFn, &batchCountGrip{Grip: grip, drvr: drvr}, 1, true)
			require.NoError(t, tc.ingestFn(th.Context, job))
			require.Equal(t, 1, drvr.batches)
			require.Zero(t, drvr.stmts)

			sink, err := th.QuerySQL(src, nil, "SELECT i, s, n_x, b FROM data ORDER BY rowid")
			require.NoError(t, err)
			require.Equal(t, []kind.Kind{kind.Int, kind.Text, kind.Float, kind.Bool}, sink.RecMeta.Kinds())
			require.Len(t, sink.Recs, wantRows)
			for i, rec := range sink.Recs {
				require.Equal(t, want[i%len(want)], []any(rec), "row %d", i)
			}
		})
	}
}

// emptyObjectFormats are the JSON formats that hold objects.
var emptyObjectFormats = []struct {
	name     string
	ingestFn func(context.Context, *json.IngestJob) error
	input    func(objs []string) string
	emptyErr string
}{
	{
		name:     "json",
		ingestFn: json.IngestJSON,
		input:    func(objs []string) string { return "[" + strings.Join(objs, ",") + "]" },
		emptyErr: "empty JSON input",
	},
	{
		name:     "jsonl",
		ingestFn: json.IngestJSONL,
		input:    func(objs []string) string { return strings.Join(objs, "\n") },
		emptyErr: "empty JSONL input",
	},
}

// emptyObjectSampleSizes are sample sizes that end the sample before, during
// and after the objects of the empty object tests.
var emptyObjectSampleSizes = []int{0, 1, 2, 100}

// newScratchSource returns a source for an empty database of type typ, which
// must be drivertype.SQLite or drivertype.DuckDB.
func newScratchSource(t *testing.T, th *testh.Helper, typ drivertype.Type) *source.Source {
	t.Helper()
	fp := filepath.Join(tu.TempDir(t), "scratch.db")
	if typ == drivertype.SQLite {
		// Unlike DuckDB, sq won't create a missing SQLite file.
		require.NoError(t, os.WriteFile(fp, nil, 0o600))
	}
	return th.Add(&source.Source{
		Handle:   "@scratch",
		Location: location.Parse(typ, typ.String()+"://"+filepath.ToSlash(fp)),
	})
}

// TestIngest_EmptyObjects verifies that an object with no fields to store is
// kept, in order, as a row of nulls, if another object has a field (gh2296).
func TestIngest_EmptyObjects(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		objs []string
		cols []string
		want [][]any
	}{
		{
			name: "middle",
			objs: []string{`{"a": 1, "b": "x"}`, `{}`, `{"a": 2, "b": "y"}`},
			cols: []string{"a", "b"},
			want: [][]any{{int64(1), "x"}, {nil, nil}, {int64(2), "y"}},
		},
		{
			name: "first",
			objs: []string{`{}`, `{}`, `{"a": 1}`},
			cols: []string{"a"},
			want: [][]any{{nil}, {nil}, {int64(1)}},
		},
		{
			name: "last",
			objs: []string{`{"a": 1}`, `{}`, `{}`},
			cols: []string{"a"},
			want: [][]any{{int64(1)}, {nil}, {nil}},
		},
		{
			name: "nested",
			objs: []string{`{"n": {}}`, `{"arr": []}`, `{"a": 1}`, `{"n": {}}`, `{"m": {}}`, `{"arr": [1]}`},
			cols: []string{"a"},
			want: [][]any{{nil}, {nil}, {int64(1)}, {nil}, {nil}, {nil}},
		},
		{
			name: "nested_gains_field",
			objs: []string{`{"n": {}}`, `{"n": {"x": 1}}`, `{}`, `{"b": "z"}`},
			cols: []string{"n_x", "b"},
			want: [][]any{{nil, nil}, {int64(1), nil}, {nil, nil}, {nil, "z"}},
		},
		{
			// A field that's first an empty object or array can still have a
			// regular value, or be an object that has fields.
			name: "field_gains_value",
			objs: []string{`{"a": {}}`, `{"a": {"x": [], "y": {}}}`, `{"b": []}`, `{"a": 7}`, `{"b": "z"}`, `{"a": {}}`},
			cols: []string{"a", "b"},
			want: [][]any{{nil, nil}, {nil, nil}, {nil, nil}, {int64(7), nil}, {nil, "z"}, {nil, nil}},
		},
		{
			// The empty array doesn't determine the position of column "a".
			name: "array_gains_value",
			objs: []string{`{"a": [], "b": 1}`, `{"a": 7}`},
			cols: []string{"b", "a"},
			want: [][]any{{int64(1), nil}, {nil, int64(7)}},
		},
		{
			// Nor does a value that a duplicate field replaces.
			name: "duplicate_field",
			objs: []string{`{"a": 1, "b": 2, "a": []}`, `{"a": 7}`},
			cols: []string{"b", "a"},
			want: [][]any{{int64(2), nil}, {nil, int64(7)}},
		},
	}

	for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
		for _, format := range emptyObjectFormats {
			for _, tc := range testCases {
				for _, sampleSize := range emptyObjectSampleSizes {
					t.Run(tu.Name(typ, format.name, tc.name, sampleSize), func(t *testing.T) {
						t.Parallel()

						newRdrFn := func(context.Context) (io.ReadCloser, error) {
							return io.NopCloser(strings.NewReader(format.input(tc.objs))), nil
						}
						th := testh.New(t)
						src := newScratchSource(t, th, typ)
						job := json.NewIngestJob(src, newRdrFn, th.Open(src), sampleSize, true)
						require.NoError(t, format.ingestFn(th.Context, job))

						sink, err := th.QuerySQL(src, nil, "SELECT * FROM data ORDER BY rowid")
						require.NoError(t, err)
						require.Equal(t, tc.cols, sink.RecMeta.MungedNames())
						require.Len(t, sink.Recs, len(tc.want))
						for i, rec := range sink.Recs {
							require.Equal(t, tc.want[i], []any(rec), "row %d", i)
						}
					})
				}
			}
		}
	}
}

// TestIngest_NoFields verifies that input whose objects have no fields to
// store is an error that says so, and not a panic or an error about a missing
// table (gh2296).
func TestIngest_NoFields(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		objs []string
	}{
		{name: "empty", objs: []string{`{}`, `{}`}},
		{name: "array", objs: []string{`{"a": [1]}`}},
		{name: "object", objs: []string{`{"a": {}}`, `{}`}},
		{name: "array_and_object", objs: []string{`{"a": [1], "b": {}}`}},
	}

	for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
		for _, format := range emptyObjectFormats {
			for _, tc := range testCases {
				for _, sampleSize := range emptyObjectSampleSizes {
					t.Run(tu.Name(typ, format.name, tc.name, sampleSize), func(t *testing.T) {
						t.Parallel()

						newRdrFn := func(context.Context) (io.ReadCloser, error) {
							return io.NopCloser(strings.NewReader(format.input(tc.objs))), nil
						}
						th := testh.New(t)
						src := newScratchSource(t, th, typ)
						job := json.NewIngestJob(src, newRdrFn, th.Open(src), sampleSize, true)
						require.ErrorContains(t, format.ingestFn(th.Context, job), format.emptyErr)
					})
				}
			}
		}
	}
}

// TestTableMetadata_NoTable verifies that getting the metadata of a table is an
// error, and not a panic, if the ingest cache has no table (gh2296).
func TestTableMetadata_NoTable(t *testing.T) {
	const handle = "@no_table"

	ctx := context.Background()
	fp := filepath.Join(tu.TempDir(t), "data.jsonl")
	require.NoError(t, os.WriteFile(fp, []byte(`{"a": 1}`), 0o600))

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

// TestIngest_NullElement verifies that a null in a JSON array of objects is an
// error, and neither a panic nor the end of the input.
func TestIngest_NullElement(t *testing.T) {
	t.Parallel()

	for _, input := range []string{`[null]`, `[null,{"a":1}]`, `[{"a":1},null]`, `[{"a":1},null,{"a":2}]`} {
		t.Run(tu.Name(input), func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(input)), nil
			}
			th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
			job := json.NewIngestJob(src, newRdrFn, grip, 1, true)
			require.ErrorContains(t, json.IngestJSON(th.Context, job), "expected object in array but got: null")
		})
	}
}

// TestScanObjectsInArray_ReadBoundary verifies that an array is scanned the
// same wherever a read of the input ends, and whatever its size. The end of
// the decoder's buffer can fall between an object and the comma or bracket
// that follows it (gh2296).
func TestScanObjectsInArray_ReadBoundary(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.DiscardHandler)
	want := []map[string]any{{"a": int64(1)}, {"a": int64(2)}}
	for pad := range 1100 {
		space := strings.Repeat(" ", pad)
		for _, input := range []string{
			"[\n" + space + "{\"a\":1}\n,\n{\"a\":2}\n]\n",
			"[{\"a\":1}" + space + "\n,{\"a\":2}" + space + "\n]\n" + space,
		} {
			for name, r := range map[string]io.Reader{
				"whole":    strings.NewReader(input),
				"one_byte": iotest.OneByteReader(strings.NewReader(input)),
			} {
				objs, chunks, err := json.ScanObjectsInArray(log, r)
				require.NoError(t, err, "pad %d, %s", pad, name)
				require.Equal(t, want, objs)
				require.Equal(t, `{"a":1}`, string(chunks[0]))
				require.Equal(t, `{"a":2}`, string(chunks[1]))
			}

			_, _, err := json.ScanObjectsInArray(log, strings.NewReader(input+"x"))
			require.Error(t, err, "pad %d: trailing input", pad)
		}
	}
}

// TestIngest_EmptyFieldName verifies that a field named "" isn't made the
// primary key, which would replace its nulls with generated numbers, and
// reject a repeated value (gh2296).
func TestIngest_EmptyFieldName(t *testing.T) {
	t.Parallel()

	const input = `[{}, {"": null}, {"": 1}, {"": 1}]`
	newRdrFn := func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(input)), nil
	}
	th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
	job := json.NewIngestJob(src, newRdrFn, grip, 1, true)
	require.NoError(t, json.IngestJSON(th.Context, job))

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM data ORDER BY rowid")
	require.NoError(t, err)
	require.Len(t, sink.Recs, 4)
	for i, want := range []any{nil, nil, int64(1), int64(1)} {
		require.Equal(t, want, sink.Recs[i][0], "row %d", i)
	}
}

// TestIngest_AmbiguousFieldNames verifies that objects whose field names join
// to the same text don't share an insert statement, which would put values in
// the wrong columns (gh2296).
func TestIngest_AmbiguousFieldNames(t *testing.T) {
	t.Parallel()

	const input = `{"ab": 1, "c": 2}
{"a": 3, "bc": 4}
{"": 5, "a": 6, "bc": 7}`
	newRdrFn := func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(input)), nil
	}
	for _, sampleSize := range []int{1, 100} {
		th, src, _, grip, _ := testh.NewWith(t, testsrc.EmptyDB)
		job := json.NewIngestJob(src, newRdrFn, grip, sampleSize, true)
		require.NoError(t, json.IngestJSONL(th.Context, job))

		sink, err := th.QuerySQL(src, nil, "SELECT * FROM data ORDER BY rowid")
		require.NoError(t, err)
		require.Equal(t, []string{"ab", "c", "a", "bc", ""}, sink.RecMeta.MungedNames())
		require.Len(t, sink.Recs, 3)
		require.Equal(t, []any{int64(1), int64(2), nil, nil, nil}, []any(sink.Recs[0]))
		require.Equal(t, []any{nil, nil, int64(3), int64(4), nil}, []any(sink.Recs[1]))
		require.Equal(t, []any{nil, nil, int64(6), int64(7), int64(5)}, []any(sink.Recs[2]))
	}
}

// TestIngest_DuckDBCancelNoFields verifies that canceling an ingest that has no
// fields to store is reported as such, and not as empty input.
func TestIngest_DuckDBCancelNoFields(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := newScratchSource(t, th, drivertype.DuckDB)
	ctx, cancel := context.WithCancel(th.Context)
	t.Cleanup(cancel)
	newRdrFn := func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(&cancelAtEOFReader{r: strings.NewReader("{}\n{}\n"), cancel: cancel}), nil
	}
	job := json.NewIngestJob(src, newRdrFn, th.Open(src), 1, true)
	require.ErrorIs(t, json.IngestJSONL(ctx, job), context.Canceled)
}

// dataErrReader returns err along with the last bytes of data, and io.EOF after
// that.
type dataErrReader struct {
	err  error
	data []byte
}

func (r *dataErrReader) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) > 0 {
		return n, nil
	}
	err := r.err
	r.err = io.EOF
	return n, err
}

// TestScanObjectsInArray_ReadError verifies that a read error isn't lost if it
// arrives with the end of the array.
func TestScanObjectsInArray_ReadError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("read failed")
	for _, input := range []string{`[]`, `[{"a":1}]`, `[{"a":1} ]`, `[{"a":1}`, `[{"a":1},`} {
		// The bracket is in the same read as the object, or in its own.
		for _, r := range []io.Reader{
			&dataErrReader{data: []byte(input), err: wantErr},
			io.MultiReader(
				strings.NewReader(input[:len(input)-1]),
				&dataErrReader{data: []byte(input[len(input)-1:]), err: wantErr},
			),
		} {
			_, _, err := json.ScanObjectsInArray(slog.New(slog.DiscardHandler), r)
			require.ErrorIs(t, err, wantErr, input)
		}
	}
}
