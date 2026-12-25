package kind_test

import (
	stdj "encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
)

// TestWidener verifies that, for a column whose kind is detected from only its
// first value, checking the remaining values with a Widener produces the kind
// that would have been detected from every value.
func TestWidener(t *testing.T) {
	testCases := []struct {
		name string
		vals []any
	}{
		{name: "str_int", vals: []any{"1", "2", "3"}},
		{name: "str_int_empty", vals: []any{"1", "", "3"}},
		{name: "str_int_nil", vals: []any{"1", nil, "3"}},
		{name: "str_int_decimal", vals: []any{"1", "2", "1.5"}},
		{name: "str_int_exponent", vals: []any{"1", "2", "1e3"}},
		{name: "str_int_overflow", vals: []any{"1", "12345678901234567890"}},
		{name: "str_int_text", vals: []any{"1", "abc"}},
		{name: "str_int_bool", vals: []any{"1", "true"}},
		// "2" fits Int, but sampling it rules out Bool, which "1" left as a
		// candidate. Skipping it would make "true" widen the column to Bool.
		{name: "str_int_int_bool", vals: []any{"1", "2", "true"}},
		{name: "str_huge_decimal_exponent", vals: []any{"1.5", "1" + strings.Repeat("0", 400) + ".5", "1e3"}},
		{name: "str_decimal", vals: []any{"1.5", "2"}},
		{name: "str_decimal_exponent", vals: []any{"1.5", "1e3"}},
		{name: "str_decimal_text", vals: []any{"1.5", "abc"}},
		{name: "str_int_binary_exponent", vals: []any{"1", "2", "1p2"}},
		{name: "str_float_hex", vals: []any{"1e3", "0x1p-2"}},
		{name: "str_float_digit_separator", vals: []any{"1e3", "1_000e2"}},
		{name: "nil_str_digit_separator", vals: []any{nil, "1_000e2"}},
		{name: "str_decimal_out_of_range", vals: []any{"1.5", strings.Repeat("9", 309)}},
		{name: "nil_str_binary_exponent", vals: []any{nil, "1p2"}},
		{name: "nil_str_out_of_range", vals: []any{nil, strings.Repeat("9", 309)}},
		// A JSON number leaves Decimal as the only candidate, so only the
		// decimal check rules the value out.
		{name: "json_num_str_out_of_range", vals: []any{stdj.Number("1.5"), strings.Repeat("9", 309)}},
		{name: "str_float", vals: []any{"1e3", "1.5", "2"}},
		{name: "str_float_text", vals: []any{"1e3", "abc"}},
		{name: "str_bool", vals: []any{"true", "false", "TRUE"}},
		{name: "str_bool_text", vals: []any{"true", "abc"}},
		{name: "date_text", vals: []any{"2025-01-01", "unknown"}},
		{name: "date_other_layout", vals: []any{"2025-01-01", "2025/01/02"}},
		{name: "str_text", vals: []any{"abc", "1"}},
		{name: "str_leading_zero_text", vals: []any{"0001", "foo"}},
		// A sample of only blanks or nulls decides nothing: the column is
		// created as text, but must still take the kind of later values.
		{name: "str_empty_int", vals: []any{"", "42"}},
		{name: "nil_int", vals: []any{nil, int64(42)}},
		{name: "nil_str_int", vals: []any{nil, "42"}},
		{name: "nil_str_text", vals: []any{nil, "abc"}},
		{name: "nil_str_bool", vals: []any{nil, "yes"}},
		{name: "str_empty_bool", vals: []any{"", "true"}},
		{name: "nil_str_date", vals: []any{nil, "2025-01-01"}},
		{name: "nil_str_time", vals: []any{nil, "2:30 PM"}},
		{name: "nil_str_datetime", vals: []any{nil, "2025-01-01T00:00:00Z"}},
		{name: "nil_bool", vals: []any{nil, true}},
		{name: "int", vals: []any{int64(1), int64(2)}},
		{name: "int_float", vals: []any{int64(1), 1.5}},
		{name: "int_decimal", vals: []any{int64(1), decimal.RequireFromString("1.5")}},
		{name: "int_bool", vals: []any{int64(1), true}},
		{name: "int_str", vals: []any{int64(1), "abc"}},
		{name: "float", vals: []any{1.5, int64(2)}},
		{name: "float_str", vals: []any{1.5, "abc"}},
		{name: "bool", vals: []any{true, false}},
		{name: "bool_int", vals: []any{true, int64(1)}},
		// A UUID column widens to text for a later value that isn't a UUID,
		// such as 00123, or a value that isn't a string.
		{name: "str_uuid", vals: []any{"F47AC10B-58CC-4372-A567-0E02B2C3D479", "6ba7b810-9dad-11d1-80b4-00c04fd430c8"}},
		{name: "str_uuid_empty", vals: []any{"f47ac10b-58cc-4372-a567-0e02b2c3d479", ""}},
		{name: "str_uuid_text", vals: []any{"f47ac10b-58cc-4372-a567-0e02b2c3d479", "00123"}},
		{name: "str_uuid_int", vals: []any{"f47ac10b-58cc-4372-a567-0e02b2c3d479", int64(1)}},
		{name: "nil_str_uuid", vals: []any{nil, "f47ac10b-58cc-4372-a567-0e02b2c3d479"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			d := kind.NewDetector()
			d.Sample(tc.vals[0])
			k, fn, err := d.Detect()
			require.NoError(t, err)
			cur := kind.IngestKind(k)
			w := kind.NewWidener([]kind.Kind{cur}, []*kind.Detector{d})
			fns := []kind.MungeFunc{fn}

			// Compare after every row, including intermediate kinds.
			full := kind.NewDetector()
			full.Sample(tc.vals[0])
			for _, v := range tc.vals[1:] {
				full.Sample(v)
				want, _, err := full.Detect()
				require.NoError(t, err)
				want = kind.IngestKind(want)

				_, err = w.Munge(fns, 0, v, v)
				require.NoError(t, err)
				if cur == want {
					require.Empty(t, w.Changes())
					continue
				}

				require.Equal(t, []kind.Change{{Index: 0, From: cur, To: want}}, w.Changes())
				cur = want
			}
		})
	}
}

// TestWidener_Munge checks that each value uses the latest munge func,
// including when the kind stays the same.
func TestWidener_Munge(t *testing.T) {
	newWidener := func(t *testing.T, sample string) (*kind.Widener, []kind.MungeFunc) {
		t.Helper()
		d := kind.NewDetector()
		d.Sample(sample)
		k, mungeFn, err := d.Detect()
		require.NoError(t, err)
		require.NotNil(t, mungeFn)
		return kind.NewWidener([]kind.Kind{k}, []*kind.Detector{d}), []kind.MungeFunc{mungeFn}
	}

	t.Run("fits", func(t *testing.T) {
		w, fns := newWidener(t, "2025-01-01")
		got, err := w.Munge(fns, 0, "2025-01-02", "2025-01-02")
		require.NoError(t, err)
		require.Equal(t, "2025-01-02", got)

		require.Empty(t, w.Changes())
	})

	t.Run("widens", func(t *testing.T) {
		w, fns := newWidener(t, "yes")
		got, err := w.Munge(fns, 0, "maybe", "maybe")
		require.NoError(t, err)
		require.Equal(t, "maybe", got)

		require.Equal(t, []kind.Change{{Index: 0, From: kind.Bool, To: kind.Text}}, w.Changes())
		got, err = w.Munge(fns, 0, "yes", "yes")
		require.NoError(t, err)
		require.Equal(t, "yes", got)
		require.Empty(t, w.Changes())
	})

	t.Run("bool_after_blank", func(t *testing.T) {
		d := kind.NewDetector()
		d.Sample(true)
		d.Sample("")
		w := kind.NewWidener([]kind.Kind{kind.Bool}, []*kind.Detector{d})
		fns := []kind.MungeFunc{nil}
		got, err := w.Munge(fns, 0, "yes", "yes")
		require.NoError(t, err)
		require.Equal(t, "true", got)
		require.Empty(t, w.Changes())
	})

	t.Run("other_layout", func(t *testing.T) {
		// The sampled value is UTC, so the first layout that parses it
		// requires a literal "Z". A later value with an offset fits a more
		// general layout, which parses both.
		const utc, offset = "2025-01-01T00:00:00Z", "2025-01-02T01:00:00+01:00"
		w, fns := newWidener(t, utc)
		_, err := fns[0](offset)
		require.Error(t, err)
		ogFn := fns[0]

		got, err := w.Munge(fns, 0, offset, offset)
		require.NoError(t, err)
		require.Equal(t, time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC), got.(time.Time).UTC())

		require.Empty(t, w.Changes(), "the column stays Datetime")

		// The new MungeFunc is kept for later values, and parses the
		// sampled value as the old one did.
		_, err = fns[0](offset)
		require.NoError(t, err)
		got, err = fns[0](utc)
		require.NoError(t, err)
		want, err := ogFn(utc)
		require.NoError(t, err)
		require.True(t, want.(time.Time).Equal(got.(time.Time)))
	})

	t.Run("nil_widener", func(t *testing.T) {
		_, fns := newWidener(t, "2025-01-01")
		var w *kind.Widener
		_, err := w.Munge(fns, 0, "unknown", "unknown")
		require.Error(t, err)

		got, err := w.Munge(fns, 0, "2025-01-02", "2025-01-02")
		require.NoError(t, err)
		require.Equal(t, "2025-01-02", got)
	})
}

// TestWidener_NilDetector verifies that a column without a detector keeps its
// kind and its values, whatever they are, while a column with a detector
// still widens.
func TestWidener_NilDetector(t *testing.T) {
	d := kind.NewDetector()
	d.Sample("1")
	k, fn, err := d.Detect()
	require.NoError(t, err)
	require.Equal(t, kind.Int, k)

	w := kind.NewWidener([]kind.Kind{kind.Text, k}, []*kind.Detector{nil, d})
	fns := []kind.MungeFunc{nil, fn}
	for _, v := range []any{"1.5", "abc", "2025-01-01", "001"} {
		got, err := w.Munge(fns, 0, v, v)
		require.NoError(t, err)
		require.Equal(t, v, got)
	}
	require.Empty(t, w.Changes())

	_, err = w.Munge(fns, 1, "1.5", "1.5")
	require.NoError(t, err)
	changes := w.Changes()
	require.Len(t, changes, 1)
	require.Equal(t, 1, changes[0].Index)
	require.Equal(t, kind.Int, changes[0].From)
}

// TestWidener_NumericBindings checks the native arguments for a scratch
// column with ClickHouse's Decimal(18,4) range.
func TestWidener_NumericBindings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		samples []any
		want    []any
	}{
		{"int", []any{"42", nil}, []any{int64(42), nil}},
		{"float", []any{int64(1), "0.12345"}, []any{float64(1), 0.12345}},
		{"decimal", []any{int64(1), "12345678901234.1234", 1.5}, []any{"1", "12345678901234.1234", "1.5"}},
		{
			"text",
			[]any{int64(9007199254740993), "0.1234567890123456789", 1.5},
			[]any{"9007199254740993", "0.1234567890123456789", "1.5"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := kind.NewDetectorWithDecimal(kind.DecimalRange{IntegerDigits: 14, FractionalDigits: 4})
			for _, v := range tc.samples {
				d.Sample(v)
			}
			k, fn, err := d.Detect()
			require.NoError(t, err)
			w := kind.NewWidener([]kind.Kind{k}, []*kind.Detector{d})
			fns := []kind.MungeFunc{fn}
			for i, v := range tc.samples {
				got, err := w.Munge(fns, 0, v, v)
				require.NoError(t, err)
				require.Equal(t, tc.want[i], got)
			}
			require.Empty(t, w.Changes())
		})
	}
}

// TestWidener_Columns checks that changes are grouped by row. A new kind's
// munge func applies to the value that triggered it and subsequent values.
func TestWidener_Columns(t *testing.T) {
	detectors := []*kind.Detector{kind.NewDetector(), kind.NewDetector()}
	detectors[0].Sample("1")
	detectors[1].Sample("")
	w := kind.NewWidener([]kind.Kind{kind.Int, kind.Text}, detectors)
	fns := make([]kind.MungeFunc, 2)

	munge := func(a, b string) []any {
		t.Helper()
		row := []any{a, b}
		for i, v := range row {
			var err error
			row[i], err = w.Munge(fns, i, v, v)
			require.NoError(t, err)
		}
		return row
	}

	require.Equal(t, []any{"1.5", "2025-01-02"}, munge("1.5", "02 Jan 2025"))
	require.Equal(t, []kind.Change{
		{Index: 0, From: kind.Int, To: kind.Decimal},
		{Index: 1, From: kind.Text, To: kind.Date},
	}, w.Changes())

	require.Equal(t, []any{"2.5", "2025-01-03"}, munge("2.5", "03 Jan 2025"))
	require.Empty(t, w.Changes())

	require.Equal(t, []any{"word", "007"}, munge("word", "007"))
	require.Equal(t, []kind.Change{
		{Index: 0, From: kind.Decimal, To: kind.Text},
		{Index: 1, From: kind.Date, To: kind.Text},
	}, w.Changes())
	require.Equal(t, []any{"0002", "04 Jan 2025"}, munge("0002", "04 Jan 2025"))
	require.Empty(t, w.Changes())
}

// BenchmarkWidener_Munge measures checking a record of five integer fields
// that fit their columns, the common case for a CSV ingest.
func BenchmarkWidener_Munge(b *testing.B) {
	rec := []any{"1", "123456", "-4999", "7000000", "42"}
	kinds := make([]kind.Kind, len(rec))
	detectors := make([]*kind.Detector, len(rec))
	for i := range rec {
		detectors[i] = kind.NewDetector()
		detectors[i].Sample(rec[i])
		detectors[i].Sample("2")
		kinds[i] = kind.Int
	}
	w := kind.NewWidener(kinds, detectors)

	fns := make([]kind.MungeFunc, len(rec))
	b.ReportAllocs()
	for b.Loop() {
		for i, v := range rec {
			if _, err := w.Munge(fns, i, v, v); err != nil {
				b.Fatal(err)
			}
		}
		w.Changes()
	}
}
