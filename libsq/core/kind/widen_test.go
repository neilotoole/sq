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
		{name: "str_leading_zero_text", vals: []any{"0001", "foo"}},
		// A sample of only blanks or nulls decides nothing: the column is
		// created as text, but must still take the kind of later values.
		{name: "str_empty_int", vals: []any{"", "42"}},
		{name: "nil_int", vals: []any{nil, int64(42)}},
		{name: "nil_str_int", vals: []any{nil, "42"}},
		{name: "nil_str_text", vals: []any{nil, "abc"}},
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
			wantKind := detectAll(t, tc.vals...)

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

					kinds := []kind.Kind{firstKind}
					mungeFns := make([]kind.MungeFunc, 1)
					w := kind.NewWidener(kinds, []*kind.Detector{first})
					checkFn(w)

					changed, err := w.Apply(kinds, mungeFns)
					require.NoError(t, err)
					require.Equal(t, wantKind != firstKind, changed)
					require.Equal(t, wantKind, kinds[0])
				})
			}
		})
	}
}

// TestWidener_Misfit verifies that a value that a column's MungeFunc can't
// parse widens the column, and that Apply returns the widened column's
// MungeFunc.
func TestWidener_Misfit(t *testing.T) {
	d := kind.NewDetector()
	d.Sample("2025-01-01")
	k, mungeFn, err := d.Detect()
	require.NoError(t, err)
	require.Equal(t, kind.Date, k)
	require.NotNil(t, mungeFn)

	kinds := []kind.Kind{k}
	mungeFns := []kind.MungeFunc{mungeFn}
	w := kind.NewWidener(kinds, []*kind.Detector{d})

	// Check leaves a time kind column to its MungeFunc.
	w.CheckStrings([]string{"unknown"})
	changed, err := w.Apply(append([]kind.Kind(nil), kinds...), make([]kind.MungeFunc, 1))
	require.NoError(t, err)
	require.False(t, changed)

	_, err = mungeFn("unknown")
	require.Error(t, err)
	require.True(t, w.Misfit(0, "unknown"))

	changed, err = w.Apply(kinds, mungeFns)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, kind.Text, kinds[0])
	require.Nil(t, mungeFns[0])
}

// TestWidener_Columns verifies that a Widener tracks each column separately,
// ignores a value beyond the last column, and that a nil Widener does
// nothing.
func TestWidener_Columns(t *testing.T) {
	detectors := []*kind.Detector{kind.NewDetector(), kind.NewDetector(), kind.NewDetector()}
	for i, v := range []any{"1", "1", "abc"} {
		detectors[i].Sample(v)
	}

	kinds := []kind.Kind{kind.Int, kind.Int, kind.Text}
	w := kind.NewWidener(kinds, detectors)
	w.Check([]any{"2", "1.5", "3", "extra"})
	w.CheckStrings([]string{"3", "4", "5", "extra"})

	changed, err := w.Apply(kinds, make([]kind.MungeFunc, len(kinds)))
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, []kind.Kind{kind.Int, kind.Decimal, kind.Text}, kinds)

	var nilW *kind.Widener
	nilW.Check([]any{"1.5"})
	nilW.CheckStrings([]string{"1.5"})
	require.False(t, nilW.Misfit(0, "1.5"))
	changed, err = nilW.Apply(kinds, nil)
	require.NoError(t, err)
	require.False(t, changed)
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
