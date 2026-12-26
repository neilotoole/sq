package stringz_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/google/uuid"
	runewidth "github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh/tu"
)

// stringerImpl implements fmt.Stringer for testing the Stringer
// branch of Strings and StringsD.
type stringerImpl struct {
	s string
}

func (x stringerImpl) String() string { return x.s }

func TestGenerateAlphaColName(t *testing.T) {
	quantity := 704
	colNames := make([]string, quantity)

	for i := range quantity {
		colNames[i] = stringz.GenerateAlphaColName(i, false)
	}

	items := []struct {
		index   int
		colName string
	}{
		{0, "A"},
		{1, "B"},
		{25, "Z"},
		{26, "AA"},
		{27, "AB"},
		{51, "AZ"},
		{52, "BA"},
		{53, "BB"},
		{77, "BZ"},
		{78, "CA"},
		{701, "ZZ"},
		{702, "AAA"},
		{703, "AAB"},
	}

	for _, item := range items {
		assert.Equal(t, item.colName, colNames[item.index])
	}

	// Verify the lower-case variant.
	lowerCases := map[int]string{0: "a", 1: "b", 25: "z", 26: "aa", 701: "zz", 702: "aaa"}
	for index, want := range lowerCases {
		assert.Equal(t, want, stringz.GenerateAlphaColName(index, true))
	}
}

func TestUUID(t *testing.T) {
	for range 100 {
		u := stringz.Uniq32()
		require.Equal(t, 32, len(u))
	}

	for range 100 {
		u := stringz.UUID()
		require.Equal(t, 36, len(u))
		_, err := uuid.Parse(u)
		require.NoError(t, err)
	}
}

func TestUniqSuffixPrefix(t *testing.T) {
	const s = "hello"
	suffixed := stringz.UniqSuffix(s)
	require.True(t, strings.HasPrefix(suffixed, s+"_"))
	require.Equal(t, len(s)+1+8, len(suffixed))

	prefixed := stringz.UniqPrefix(s)
	require.True(t, strings.HasSuffix(prefixed, "_"+s))
	require.Equal(t, 8+1+len(s), len(prefixed))
}

func TestUniqN(t *testing.T) {
	require.Equal(t, "", stringz.UniqN(0))
	require.Equal(t, "", stringz.UniqN(-1))

	one := stringz.UniqN(1)
	require.Equal(t, 1, len(one))
	require.True(t, unicode.IsLetter(rune(one[0])), "first element must be a letter")

	for _, n := range []int{2, 8, 16, 32} {
		got := stringz.UniqN(n)
		require.Equal(t, n, len(got))
		require.True(t, unicode.IsLetter(rune(got[0])), "first element must be a letter")
	}
}

func TestTrimLen(t *testing.T) {
	testCases := []struct {
		s    string
		i    int
		want string
	}{
		{s: "", i: -1, want: ""},
		{s: "abc", i: -1, want: ""},
		{s: "", i: 0, want: ""},
		{s: "", i: 1, want: ""},
		{s: "abc", i: 0, want: ""},
		{s: "abc", i: 1, want: "a"},
		{s: "abc", i: 2, want: "ab"},
		{s: "abc", i: 3, want: "abc"},
		{s: "abc", i: 4, want: "abc"},
		{s: "abc", i: 5, want: "abc"},
	}

	for _, tc := range testCases {
		got := stringz.TrimLen(tc.s, tc.i)
		require.Equal(t, tc.want, got)
	}
}

func TestRepeatJoin(t *testing.T) {
	testCases := []struct {
		s     string
		count int
		sep   string
		want  string
	}{
		{s: "", count: 0, sep: ",", want: ""},
		{s: "", count: 1, sep: ",", want: ""},
		{s: "?", count: 1, sep: ",", want: "?"},
		{s: "?", count: 2, sep: ",", want: "?,?"},
		{s: "?", count: 3, sep: ",", want: "?,?,?"},
		{s: "?", count: 3, sep: "", want: "???"},
		{s: "?", count: 0, sep: "", want: ""},
		{s: "?", count: 1, sep: "", want: "?"},
		{s: "?", count: 2, sep: "", want: "??"},
		{s: "?", count: 3, sep: "", want: "???"},
	}

	for _, tc := range testCases {
		got := stringz.RepeatJoin(tc.s, tc.count, tc.sep)
		require.Equal(t, tc.want, got)
	}
}

func TestSurround(t *testing.T) {
	testCases := []struct {
		s    string
		w    string
		want string
	}{
		{s: "", w: "__", want: "____"},
		{s: "hello", w: "__", want: "__hello__"},
	}

	for _, tc := range testCases {
		got := stringz.Surround(tc.s, tc.w)
		require.Equal(t, tc.want, got)
	}
}

func TestSurroundSlice(t *testing.T) {
	testCases := []struct {
		a    []string
		w    string
		want []string
	}{
		{a: nil, w: "__", want: nil},
		{a: []string{}, w: "__", want: []string{}},
		{a: []string{""}, w: "__", want: []string{"____"}},
		{a: []string{"hello", "world"}, w: "__", want: []string{"__hello__", "__world__"}},
		{a: []string{"hello", "world"}, w: "", want: []string{"hello", "world"}},
	}

	for _, tc := range testCases {
		got := stringz.SurroundSlice(tc.a, tc.w)
		require.Equal(t, tc.want, got)
	}
}

func TestPrefixSlice(t *testing.T) {
	testCases := []struct {
		a    []string
		w    string
		want []string
	}{
		{a: nil, w: "__", want: nil},
		{a: []string{}, w: "__", want: []string{}},
		{a: []string{""}, w: "__", want: []string{"__"}},
		{a: []string{"hello", "world"}, w: "__", want: []string{"__hello", "__world"}},
		{a: []string{"hello", "world"}, w: "", want: []string{"hello", "world"}},
	}

	for _, tc := range testCases {
		got := stringz.PrefixSlice(tc.a, tc.w)
		require.Equal(t, tc.want, got)
	}
}

func TestSuffixSlice(t *testing.T) {
	testCases := []struct {
		a    []string
		w    string
		want []string
	}{
		{a: nil, w: "__", want: nil},
		{a: []string{}, w: "__", want: []string{}},
		{a: []string{""}, w: "__", want: []string{"__"}},
		{a: []string{"hello", "world"}, w: "__", want: []string{"hello__", "world__"}},
		{a: []string{"hello", "world"}, w: "", want: []string{"hello", "world"}},
	}

	for _, tc := range testCases {
		got := stringz.SuffixSlice(tc.a, tc.w)
		require.Equal(t, tc.want, got)
	}

	// SuffixSlice must not mutate the caller's input slice.
	input := []string{"a", "b"}
	_ = stringz.SuffixSlice(input, "/")
	require.Equal(t, []string{"a", "b"}, input, "input slice must be unchanged")
}

// TestSliceIndex_InSlice tests SliceIndex and InSlice.
func TestSliceIndex_InSlice(t *testing.T) {
	const needle = "hello"

	testCases := []struct {
		haystack []string
		needle   string
		want     int
	}{
		{haystack: nil, needle: needle, want: -1},
		{haystack: []string{}, needle: needle, want: -1},
		{haystack: []string{needle}, needle: needle, want: 0},
		{haystack: []string{"a", needle}, needle: needle, want: 1},
		{haystack: []string{"a", needle, "c"}, needle: needle, want: 1},
		{haystack: []string{"a", "b", needle}, needle: needle, want: 2},
	}

	for _, tc := range testCases {
		require.Equal(t, tc.want, stringz.SliceIndex(tc.haystack, tc.needle))
		// Also test sister func InSlice
		require.Equal(t, tc.want >= 0, stringz.InSlice(tc.haystack, tc.needle))
	}
}

func TestUniqTableName(t *testing.T) {
	t.Parallel()

	testCases := []string{
		"",
		"a",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}

	for _, inputTblName := range testCases {
		gotTblName := stringz.UniqTableName(inputTblName)
		require.True(t, len(gotTblName) > 0)
		require.True(t, len(gotTblName) < 64)
		t.Logf("%d: %s", len(gotTblName), gotTblName)
	}
}

func TestSanitizeAlphaNumeric(t *testing.T) {
	testCases := map[string]string{
		"":         "",
		" ":        "_",
		"_":        "_",
		"abc123":   "abc123",
		"_abc_123": "_abc_123",
		"a#2%3.4_": "a_2_3_4_",
		"😀abc123😀": "_abc123_",
	}

	for input, want := range testCases {
		got := stringz.SanitizeAlphaNumeric(input, '_')
		require.Equal(t, want, got)
	}
}

func TestValidIdent(t *testing.T) {
	testCases := []struct {
		in      string
		wantErr bool
	}{
		{in: "", wantErr: true},
		{in: "hello world", wantErr: true},
		{in: "hello", wantErr: false},
		{in: "1", wantErr: true},
		{in: "$hello", wantErr: true},
		{in: "_hello", wantErr: true},
		{in: "hello_", wantErr: false},
		{in: "Hello_", wantErr: false},
		{in: "Hello_1", wantErr: false},
		{in: "Hello_!!", wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			gotErr := stringz.ValidIdent(tc.in)
			if tc.wantErr {
				require.Error(t, gotErr)
			} else {
				require.NoError(t, gotErr)
			}
		})
	}
}

func TestStrings(t *testing.T) {
	testCases := []struct {
		in   []any
		want []any
	}{
		{
			in:   nil,
			want: []any{},
		},
		{
			in:   []any{"hello", 1, true},
			want: []any{"hello", "1", "true"},
		},
		{
			// fmt.Stringer is rendered via String(); a typed-nil pointer
			// does not match the nil case, so it renders as "<nil>".
			in:   []any{stringerImpl{s: "stringer"}, (*string)(nil)},
			want: []any{"stringer", "<nil>"},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			got := stringz.Strings(tc.in)
			require.Len(t, got, len(tc.in))

			for j, v := range got {
				require.Equal(t, tc.want[j], v)
			}
		})
	}
}

func TestStringsD(t *testing.T) {
	testCases := []struct {
		in   []any
		want []any
	}{
		{
			in:   nil,
			want: []any{},
		},
		{
			in:   []any{"hello", new("hello"), 1, new(1), true, new(true)},
			want: []any{"hello", "hello", "1", "1", "true", "true"},
		},
		{
			// StringsD dereferences first: a *Stringer hits the Stringer
			// branch, and a typed-nil pointer derefs to nil, becoming "".
			in:   []any{stringerImpl{s: "stringer"}, new(stringerImpl{s: "ptr"}), (*string)(nil)},
			want: []any{"stringer", "ptr", ""},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			got := stringz.StringsD(tc.in)
			require.Len(t, got, len(tc.in))

			for j, v := range got {
				require.Equal(t, tc.want[j], v)
			}
		})
	}
}

func TestShellEscape(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{" ", `' '`},
		{"huzzah", "huzzah"},
		{"huz zah", `'huz zah'`},
		{`huz ' zah`, `'huz '"'"' zah'`},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc), func(t *testing.T) {
			got := stringz.ShellEscape(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestEllipsify verifies that Ellipsify measures in terminal columns, and
// never returns more than it was asked for. It isn't parallel, because it sets
// the global runewidth.DefaultCondition.
func TestEllipsify(t *testing.T) {
	eastAsian := runewidth.DefaultCondition.EastAsianWidth
	t.Cleanup(func() { runewidth.DefaultCondition.EastAsianWidth = eastAsian })

	testCases := []struct {
		input  string
		maxLen int
		want   string

		// eastAsian is true for an East Asian locale, where the ellipsis is
		// two columns wide.
		eastAsian bool
	}{
		{input: "", maxLen: 0, want: ""},
		{input: "", maxLen: 1, want: ""},
		{input: "abc", maxLen: 1, want: "…"},
		{input: "abc", maxLen: 2, want: "a…"},
		{input: "abcdefghijk", maxLen: 1, want: "…"},
		{input: "abcdefghijk", maxLen: 2, want: "a…"},
		{input: "abcdefghijk", maxLen: 3, want: "a…k"},
		{input: "abcdefghijk", maxLen: 4, want: "ab…k"},
		{input: "abcdefghijk", maxLen: 5, want: "ab…jk"},
		{input: "abcdefghijk", maxLen: 6, want: "abc…jk"},
		{input: "abcdefghijk", maxLen: 7, want: "abc…ijk"},
		{input: "abcdefghijk", maxLen: 8, want: "abcd…ijk"},
		{input: "abcdefghijk", maxLen: 9, want: "abcd…hijk"},
		{input: "日本語テキストです", maxLen: 1, want: "…"},
		{input: "日本語テキストです", maxLen: 2, want: "…"},
		{input: "日本語テキストです", maxLen: 3, want: "…す"},
		{input: "日本語テキストです", maxLen: 5, want: "日…す"},
		{input: "日本語テキストです", maxLen: 6, want: "日…す"},
		{input: "日本語テキストです", maxLen: 9, want: "日本…です"},
		{input: "日本語テキストです", maxLen: 17, want: "日本語テ…ストです"},
		{input: "日本語テキストです", maxLen: 18, want: "日本語テキストです"},
		{input: "👩‍👩‍👧family👩‍👩‍👧", maxLen: 7, want: "👩‍👩‍👧f…y👩‍👩‍👧"},
		{input: "données", maxLen: 7, want: "données"},
		{input: "données_clients", maxLen: 6, want: "don…ts"},
		{input: "ab\xff", maxLen: 3, want: "ab\uFFFD"},
		{input: "abcdefghij\xff", maxLen: 3, want: "a…\uFFFD"},
		{input: "abcdefghijk", maxLen: 1, eastAsian: true, want: ""},
		{input: "abcdefghijk", maxLen: 2, eastAsian: true, want: "…"},
		{input: "abcdefghijk", maxLen: 5, eastAsian: true, want: "ab…k"},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.input, tc.maxLen), func(t *testing.T) {
			runewidth.DefaultCondition.EastAsianWidth = tc.eastAsian
			got := stringz.Ellipsify(tc.input, tc.maxLen)
			t.Logf("%12q  -->  %12q", tc.input, got)
			assert.Equal(t, tc.want, got)
			assert.LessOrEqual(t, runewidth.StringWidth(got), tc.maxLen)
		})
	}

	t.Run("test negative", func(t *testing.T) {
		got := stringz.Ellipsify("abc", -1)
		require.Equal(t, "", got)
	})
}

// TestEllipsifyASCII tests EllipsifyASCII. It verifies that
// the function trims the middle of a string, leaving the
// start and end intact.
func TestEllipsifyASCII(t *testing.T) {
	testCases := []struct {
		input  string
		maxLen int
		want   string
	}{
		{input: "", maxLen: 0, want: ""},
		{input: "", maxLen: 1, want: ""},
		{input: "abc", maxLen: 1, want: "a"},
		{input: "abcdefghijk", maxLen: 1, want: "a"},
		{input: "abc", maxLen: 2, want: "ac"},
		{input: "abcdefghijk", maxLen: 2, want: "ak"},
		{input: "abcdefghijk", maxLen: 3, want: "a.k"},
		{input: "abcdefghijk", maxLen: 4, want: "a..k"},
		{input: "abcdefghijk", maxLen: 5, want: "a...k"},
		{input: "abcdefghijk", maxLen: 6, want: "a...k"},
		{input: "abcdefghijk", maxLen: 7, want: "ab...jk"},
		{input: "abcdefghijk", maxLen: 8, want: "ab...jk"},
		{input: "abcdefghijk", maxLen: 9, want: "abc...ijk"},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.input, tc.maxLen), func(t *testing.T) {
			got := stringz.EllipsifyASCII(tc.input, tc.maxLen)
			require.True(t, len(got) <= tc.maxLen)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSanitizeFilename(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: " ", want: " "},
		{in: "a", want: "a"},
		{in: "a b", want: "a b"},
		{in: "a b c", want: "a b c"},
		{in: "a b c.txt", want: "a b c.txt"},
		{in: "conin$", want: "conin_"},
		{in: "a+b", want: "a+b"},
		{in: "some (file).txt", want: "some (file).txt"},
		{in: ".", want: "_"},
		{in: "..", want: "__"},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			got := stringz.SanitizeFilename(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestTypeNames(t *testing.T) {
	errs := []error{errors.New("stdlib"), errz.New("errz")}
	names := stringz.TypeNames(errs...)
	require.Equal(t, []string{"*errors.errorString", "*errz.errz"}, names)

	a := []any{1, "hello", true, errs}
	names = stringz.TypeNames(a...)
	require.Equal(t, []string{"int", "string", "bool", "[]error"}, names)
}

func TestType(t *testing.T) {
	require.Equal(t, "int", stringz.Type(1))
	require.Equal(t, "string", stringz.Type("hello"))
	require.Equal(t, "bool", stringz.Type(true))
	require.Equal(t, "<nil>", stringz.Type(nil))
	// Assert only the stable package/pointer prefix; the concrete type
	// name is an unexported errz implementation detail.
	require.True(t, strings.HasPrefix(stringz.Type(errz.New("x")), "*errz."),
		"want a pointer to a type in the errz package")
}

func TestSprintJSON(t *testing.T) {
	got := stringz.SprintJSON(map[string]any{"a": 1, "b": "two"})
	require.Equal(t, "{\n  \"a\": 1,\n  \"b\": \"two\"\n}", got)

	require.Equal(t, "null", stringz.SprintJSON(nil))

	// A channel cannot be marshaled, so SprintJSON panics.
	require.Panics(t, func() {
		_ = stringz.SprintJSON(make(chan int))
	})
}

func TestFilterPrefix(t *testing.T) {
	testCases := []struct {
		prefix string
		a      []string
		want   []string
	}{
		{prefix: "a", a: nil, want: []string{}},
		{prefix: "a", a: []string{}, want: []string{}},
		{prefix: "a", a: []string{"apple", "banana", "avocado"}, want: []string{"apple", "avocado"}},
		{prefix: "z", a: []string{"apple", "banana"}, want: []string{}},
		{prefix: "", a: []string{"apple", "banana"}, want: []string{"apple", "banana"}},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.prefix), func(t *testing.T) {
			got := stringz.FilterPrefix(tc.prefix, tc.a...)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestVal(t *testing.T) {
	require.Nil(t, stringz.Val(nil))
	require.Nil(t, stringz.Val((*string)(nil)))
	require.Nil(t, stringz.Val((**string)(nil)))

	var nilIface fmt.Stringer
	require.Nil(t, stringz.Val(nilIface))

	require.Equal(t, "hello", stringz.Val("hello"))
	require.Equal(t, "hello", stringz.Val(new("hello")))
	require.Equal(t, "hello", stringz.Val(new(new("hello"))))
	require.Equal(t, 42, stringz.Val(42))
}

func TestUnsafeBytesString(t *testing.T) {
	testCases := []string{"", "a", "hello world", "日本語"}
	for i, s := range testCases {
		t.Run(tu.Name(i, s), func(t *testing.T) {
			b := stringz.UnsafeBytes(s)
			require.Equal(t, len(s), len(b))
			// Round-trip back to a string must equal the original.
			require.Equal(t, s, stringz.UnsafeString(b))
		})
	}

	// UnsafeString of an empty slice returns "".
	require.Equal(t, "", stringz.UnsafeString(nil))
	require.Equal(t, "", stringz.UnsafeString([]byte{}))
}

func TestUniqTableName_Sanitize(t *testing.T) {
	// Input is lower-cased and "@" / "/" are replaced with "_".
	got := stringz.UniqTableName("My@Tbl/Name")
	require.True(t, strings.HasPrefix(got, "my_tbl_name__"))
	require.NotContains(t, got, "@")
	require.NotContains(t, got, "/")
	require.Equal(t, got, strings.ToLower(got))
}

func TestHasUniqTableNameSuffix(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in   string
		want bool
	}{
		// The name from the gh1160 flake report.
		{"vdef_view__bhx8wuhv", true},
		{"tbl__a1234567", true},
		// UniqTableName falls back to "tbl" for an empty input.
		{"tbl__abcdefgh", true},
		// Sakila's permanent views and tables must never match.
		{"actor_info", false},
		{"customer_list", false},
		{"film_list", false},
		{"nicer_but_slower_film_list", false},
		{"sales_by_film_category", false},
		{"sales_by_store", false},
		{"staff_list", false},
		{"actor", false},
		{"", false},
		// Single underscore, not the double that UniqTableName appends.
		{"vdef_view_bhx8wuhv", false},
		// Uniq8's first rune is a letter, so a leading digit is not a match.
		{"vdef_view__1bx8wuhv", false},
		// Suffix must be exactly 8 runes.
		{"vdef_view__bhx8wuh", false},
		{"vdef_view__bhx8wuhvv", false},
		// Oracle upper-cases unquoted identifiers, so its tests pass
		// UniqTableName output through strings.ToUpper.
		{"vdef_view__BHX8WUHV", true},
		{"VIOT_VIEW__BHX8WUHV", true},
		// Oracle's permanent Sakila views are upper-case and must never match.
		{"ACTOR_INFO", false},
		{"CUSTOMER_LIST", false},
		{"NICER_BUT_SLOWER_FILM_LIST", false},
		// Must be a suffix, not a substring. A name derived from a
		// UniqTableName value must keep the token last.
		{"vdef_view__bhx8wuhv_x", false},
		{"VDEF_BASE__BHX8WUHV_V", false},
		{"VDEF_BASE__BHX8WUHV_MV", false},
	}

	for _, tc := range testCases {
		require.Equal(t, tc.want, stringz.HasUniqTableNameSuffix(tc.in), tc.in)
	}
}

// TestHasUniqTableNameSuffix_gh1160 replays the exact ListTableNames result
// from the gh1160 flake, where a concurrently-created view from another test
// package pushed the count from 7 to 8. This is the filter that
// TestSQLDriver_ListTableNames_ArgSchemaNotEmpty applies; that test needs live
// Sakila databases, so the filtering logic is covered here instead.
func TestHasUniqTableNameSuffix_gh1160(t *testing.T) {
	t.Parallel()

	// Verbatim from the failure: "should have 7 item(s), but has 8".
	got := []string{
		"actor_info",
		"customer_list",
		"film_list",
		"nicer_but_slower_film_list",
		"sales_by_film_category",
		"sales_by_store",
		"staff_list",
		"vdef_view__bhx8wuhv",
	}

	gotViews := slices.DeleteFunc(slices.Clone(got), stringz.HasUniqTableNameSuffix)

	require.Len(t, gotViews, 7)
	require.Equal(t, []string{
		"actor_info",
		"customer_list",
		"film_list",
		"nicer_but_slower_film_list",
		"sales_by_film_category",
		"sales_by_store",
		"staff_list",
	}, gotViews, "the seven permanent Sakila views must survive filtering")
}

// TestHasUniqTableNameSuffix_gh1160_Oracle covers the Oracle leg of
// TestSQLDriver_ListTableNames_ArgSchemaNotEmpty. Oracle returns upper-case
// view names, and its metadata tests create upper-cased UniqTableName views
// in the shared SAKILA schema. They must be filtered, leaving the seven
// permanent views.
func TestHasUniqTableNameSuffix_gh1160_Oracle(t *testing.T) {
	t.Parallel()

	got := []string{
		"ACTOR_INFO",
		"CUSTOMER_LIST",
		"FILM_LIST",
		"NICER_BUT_SLOWER_FILM_LIST",
		"SALES_BY_FILM_CATEGORY",
		"SALES_BY_STORE",
		"STAFF_LIST",
		"VDEF_VIEW__BHX8WUHV",
		"VIOT_VIEW__KR2S5AGH",
	}

	gotViews := slices.DeleteFunc(slices.Clone(got), stringz.HasUniqTableNameSuffix)

	require.Equal(t, []string{
		"ACTOR_INFO",
		"CUSTOMER_LIST",
		"FILM_LIST",
		"NICER_BUT_SLOWER_FILM_LIST",
		"SALES_BY_FILM_CATEGORY",
		"SALES_BY_STORE",
		"STAFF_LIST",
	}, gotViews, "the seven permanent Oracle Sakila views must survive filtering")
}

// TestHasUniqTableNameSuffix_MatchesGenerator guards the coupling between
// UniqTableName and HasUniqTableNameSuffix: if the suffix format changes,
// the predicate must change with it.
func TestHasUniqTableNameSuffix_MatchesGenerator(t *testing.T) {
	t.Parallel()

	for _, tbl := range []string{"", "a", "vdef_view", "My@Tbl/Name", strings.Repeat("a", 88)} {
		got := stringz.UniqTableName(tbl)
		require.True(t, stringz.HasUniqTableNameSuffix(got),
			"UniqTableName(%q) = %q, which HasUniqTableNameSuffix does not match", tbl, got)

		// The Oracle tests pass UniqTableName values through
		// strings.ToUpper.
		upper := strings.ToUpper(got)
		require.True(t, stringz.HasUniqTableNameSuffix(upper),
			"strings.ToUpper(UniqTableName(%q)) = %q, which HasUniqTableNameSuffix does not match",
			tbl, upper)
	}
}
