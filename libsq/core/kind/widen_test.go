package kind_test

import (
	"strings"
	"testing"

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
		{name: "str_float", vals: []any{"1e3", "1.5", "2"}},
		{name: "str_float_text", vals: []any{"1e3", "abc"}},
		{name: "str_bool", vals: []any{"true", "false", "TRUE"}},
		{name: "str_bool_text", vals: []any{"true", "abc"}},
		{name: "str_text", vals: []any{"abc", "1"}},
		{name: "int", vals: []any{int64(1), int64(2)}},
		{name: "int_float", vals: []any{int64(1), 1.5}},
		{name: "int_decimal", vals: []any{int64(1), decimal.RequireFromString("1.5")}},
		{name: "int_bool", vals: []any{int64(1), true}},
		{name: "int_str", vals: []any{int64(1), "abc"}},
		{name: "float", vals: []any{1.5, int64(2)}},
		{name: "float_str", vals: []any{1.5, "abc"}},
		{name: "bool", vals: []any{true, false}},
		{name: "bool_int", vals: []any{true, int64(1)}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			all := kind.NewDetector()
			for _, v := range tc.vals {
				all.Sample(v)
			}
			wantKind, _, err := all.Detect()
			require.NoError(t, err)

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
					firstKind, _, err := first.Detect()
					require.NoError(t, err)

					w := kind.NewWidener([]kind.Kind{firstKind}, []*kind.Detector{first})
					checkFn(w)

					cols, kinds, err := w.Widened()
					require.NoError(t, err)
					if wantKind == firstKind {
						require.Empty(t, cols)
						require.Empty(t, kinds)
						return
					}

					require.Equal(t, []int{0}, cols)
					require.Equal(t, []kind.Kind{wantKind}, kinds)
				})
			}
		})
	}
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

// TestWidener_Columns verifies that a Widener tracks each column separately,
// and ignores a value beyond the last column.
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
