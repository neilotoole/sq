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
// that would have been detected from every value, unless that kind needs a
// MungeFunc, in which case the column widens to Text.
func TestWidener(t *testing.T) {
	testCases := []struct {
		name string
		vals []any
		// want, if set, is the kind the column widens to, where it differs
		// from the kind detected from every value.
		want kind.Kind
	}{
		{name: "str_int", vals: []any{"1", "2", "3"}},
		{name: "str_int_empty", vals: []any{"1", "", "3"}},
		{name: "str_int_nil", vals: []any{"1", nil, "3"}},
		{name: "str_int_decimal", vals: []any{"1", "2", "1.5"}},
		{name: "str_int_exponent", vals: []any{"1", "2", "1e3"}},
		{name: "str_int_overflow", vals: []any{"1", "12345678901234567890"}},
		{name: "str_int_text", vals: []any{"1", "abc"}},
		// Every value is a bool, but "1" was inserted as an int.
		{name: "str_int_bool", vals: []any{"1", "true"}, want: kind.Text},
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
		{name: "str_text", vals: []any{"abc", "1"}},
		{name: "str_leading_zero_text", vals: []any{"0001", "foo"}},
		// A sample of only blanks or nulls decides nothing: the column is
		// created as text, but must still take the kind of later values.
		{name: "str_empty_int", vals: []any{"", "42"}},
		{name: "nil_int", vals: []any{nil, int64(42)}},
		{name: "nil_str_int", vals: []any{nil, "42"}},
		{name: "nil_str_text", vals: []any{nil, "abc"}},
		// Bool and the time kinds need a MungeFunc, which the values inserted
		// before the column widens didn't get.
		{name: "nil_str_bool", vals: []any{nil, "yes"}, want: kind.Text},
		{name: "str_empty_bool", vals: []any{"", "true"}, want: kind.Text},
		{name: "nil_str_date", vals: []any{nil, "2025-01-01"}, want: kind.Text},
		{name: "nil_bool", vals: []any{nil, true}, want: kind.Text},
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
		// UUID needs a MungeFunc to lowercase its values, which the values
		// inserted before the column widens didn't get.
		{name: "nil_str_uuid", vals: []any{nil, "f47ac10b-58cc-4372-a567-0e02b2c3d479"}, want: kind.Text},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			wantKind := tc.want
			if wantKind == kind.Unknown {
				wantKind = detectAll(t, tc.vals...)
			}

			// checkFns are the ways of passing the values after the first to
			// a Widener: Check always, and CheckStrings if every value is a
			// string.
			checkFns := map[string]func(w *kind.Widener){
				"check": func(w *kind.Widener) {
					for _, v := range tc.vals[1:] {
						w.Check([]any{v})
					}
				},
			}
			if strs, ok := allStrings(tc.vals); ok {
				checkFns["check_strings"] = func(w *kind.Widener) {
					for _, s := range strs[1:] {
						w.CheckStrings([]string{s})
					}
				}
			}

			for name, checkFn := range checkFns {
				t.Run(name, func(t *testing.T) {
					first := kind.NewDetector()
					first.Sample(tc.vals[0])
					firstKind := detectedKind(t, first)

					w := kind.NewWidener([]kind.Kind{firstKind}, []*kind.Detector{first})
					checkFn(w)

					cols, kinds, err := w.Widened()
					require.NoError(t, err)
					if wantKind == firstKind {
						require.Empty(t, cols)
						return
					}
					require.Equal(t, []int{0}, cols)
					require.Equal(t, []kind.Kind{wantKind}, kinds)
				})
			}
		})
	}
}

// TestWidener_Misfit verifies that a value that a column's MungeFunc can't
// parse widens the column.
func TestWidener_Misfit(t *testing.T) {
	testCases := []struct {
		name   string
		sample string
		misfit string
	}{
		{name: "date_text", sample: "2025-01-01", misfit: "unknown"},
		// A valid date, but no one layout parses both values.
		{name: "date_other_layout", sample: "2025-01-01", misfit: "2025/01/02"},
		{name: "bool_text", sample: "yes", misfit: "maybe"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			d := kind.NewDetector()
			d.Sample(tc.sample)
			k, mungeFn, err := d.Detect()
			require.NoError(t, err)
			require.NotNil(t, mungeFn)

			w := kind.NewWidener([]kind.Kind{k}, []*kind.Detector{d})

			// Check leaves a time kind column to its MungeFunc.
			w.CheckStrings([]string{tc.misfit})
			if k == kind.Date {
				cols, _, err := w.Widened()
				require.NoError(t, err)
				require.Empty(t, cols)
			}

			_, err = mungeFn(tc.misfit)
			require.Error(t, err)
			widened, _ := w.Misfit(0, tc.misfit)
			require.True(t, widened)

			cols, kinds, err := w.Widened()
			require.NoError(t, err)
			require.Equal(t, []int{0}, cols)
			require.Equal(t, []kind.Kind{kind.Text}, kinds)
		})
	}
}

// TestWidener_Munge verifies that Widener.Munge munges a value with a
// column's MungeFunc, keeps a value whose column widens as it is, and, for a
// value of the column's kind that the MungeFunc can't parse, switches to a
// MungeFunc that parses every value of the column.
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

		cols, _, err := w.Widened()
		require.NoError(t, err)
		require.Empty(t, cols)
	})

	t.Run("widens", func(t *testing.T) {
		w, fns := newWidener(t, "yes")
		got, err := w.Munge(fns, 0, "maybe", "maybe")
		require.NoError(t, err)
		require.Equal(t, "maybe", got)

		cols, kinds, err := w.Widened()
		require.NoError(t, err)
		require.Equal(t, []int{0}, cols)
		require.Equal(t, []kind.Kind{kind.Text}, kinds)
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

		cols, _, err := w.Widened()
		require.NoError(t, err)
		require.Empty(t, cols, "the column stays Datetime")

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

// TestWidener_Columns verifies that a Widener tracks each column separately,
// ignores a value beyond the last column, and that a nil Widener does
// nothing.
func TestWidener_Columns(t *testing.T) {
	detectors := []*kind.Detector{kind.NewDetector(), kind.NewDetector(), kind.NewDetector()}
	for i, v := range []any{"1", "1", "abc"} {
		detectors[i].Sample(v)
	}

	w := kind.NewWidener([]kind.Kind{kind.Int, kind.Int, kind.Text}, detectors)
	w.Check([]any{"2", "1.5", "3", "extra"})
	w.CheckStrings([]string{"3", "4", "5", "extra"})

	cols, kinds, err := w.Widened()
	require.NoError(t, err)
	require.Equal(t, []int{1}, cols)
	require.Equal(t, []kind.Kind{kind.Decimal}, kinds)

	var nilW *kind.Widener
	nilW.Check([]any{"1.5"})
	nilW.CheckStrings([]string{"1.5"})
	widened, mungeFn := nilW.Misfit(0, "1.5")
	require.False(t, widened)
	require.Nil(t, mungeFn)
	cols, kinds, err = nilW.Widened()
	require.NoError(t, err)
	require.Nil(t, cols)
	require.Nil(t, kinds)
}

// TestWidener_NilDetector verifies that a column without a detector keeps its
// kind: Check, CheckStrings and Misfit don't widen it, whatever its values.
func TestWidener_NilDetector(t *testing.T) {
	d := kind.NewDetector()
	d.Sample("1")

	w := kind.NewWidener([]kind.Kind{kind.Text, kind.Int}, []*kind.Detector{nil, d})
	w.Check([]any{"1.5", "2"})
	w.CheckStrings([]string{"abc", "1.5"})
	widened, mungeFn := w.Misfit(0, "2025-01-01")
	require.False(t, widened)
	require.Nil(t, mungeFn)

	cols, kinds, err := w.Widened()
	require.NoError(t, err)
	require.Equal(t, []int{1}, cols)
	require.Equal(t, []kind.Kind{kind.Decimal}, kinds)
	require.Equal(t, kind.Text, w.Kind(0))
}

// detectAll returns the kind detected from vals, with Null reported as Text,
// as ingesters create a column of nulls.
func detectAll(t *testing.T, vals ...any) kind.Kind {
	t.Helper()
	d := kind.NewDetector()
	for _, v := range vals {
		d.Sample(v)
	}
	return detectedKind(t, d)
}

// detectedKind returns the kind d detects, with Null reported as Text.
func detectedKind(t *testing.T, d *kind.Detector) kind.Kind {
	t.Helper()
	k, _, err := d.Detect()
	require.NoError(t, err)
	if k == kind.Null {
		k = kind.Text
	}
	return k
}

// allStrings returns vals as a []string, and true, if every element of vals
// is a string.
func allStrings(vals []any) ([]string, bool) {
	strs := make([]string, len(vals))
	for i, v := range vals {
		s, ok := v.(string)
		if !ok {
			return nil, false
		}
		strs[i] = s
	}
	return strs, true
}

// BenchmarkWidener_CheckStrings measures checking a record of five integer
// fields that fit their columns, the common case for a CSV ingest.
func BenchmarkWidener_CheckStrings(b *testing.B) {
	rec := []string{"1", "123456", "-4999", "7000000", "42"}
	kinds := make([]kind.Kind, len(rec))
	detectors := make([]*kind.Detector, len(rec))
	for i := range rec {
		detectors[i] = kind.NewDetector()
		detectors[i].Sample(rec[i])
		detectors[i].Sample("2")
		kinds[i] = kind.Int
	}
	w := kind.NewWidener(kinds, detectors)

	b.ReportAllocs()
	for b.Loop() {
		w.CheckStrings(rec)
	}
}
