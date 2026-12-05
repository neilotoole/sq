package stringz_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh/tu"
)

func TestDoubleQuote(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: ``, want: `""`},
		{in: `"hello"`, want: `"""hello"""`},
		// Numeric identifiers (issue #470: numeric schemas)
		{in: `123`, want: `"123"`},
		{in: `456abc`, want: `"456abc"`},
		{in: `789_schema`, want: `"789_schema"`},
		{in: `0`, want: `"0"`},
		{in: `9876543210`, want: `"9876543210"`},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got := stringz.DoubleQuote(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestStripDoubleQuote(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: ``, want: ``},
		{in: `"`, want: `"`},
		{in: `""`, want: ``},
		{in: `"a`, want: `"a`},
		{in: `"a"`, want: `a`},
		{in: `"abc"`, want: `abc`},
		{in: `"hello "" world"`, want: `hello "" world`},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			got := stringz.StripDoubleQuote(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestBacktickQuote(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: "", want: "``"},
		{in: "`world`", want: "```world```"},
		// Numeric identifiers (issue #470: numeric schemas)
		{in: "123", want: "`123`"},
		{in: "456abc", want: "`456abc`"},
		{in: "789_schema", want: "`789_schema`"},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got := stringz.BacktickQuote(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSingleQuote(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: "", want: "''"},
		{in: "jessie's girl", want: "'jessie''s girl'"},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got := stringz.SingleQuote(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestDecodeStringLiteralBody(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		in      string
		want    string
		wantErr string
	}{
		{in: ``, want: ``},
		{in: `plain`, want: `plain`},
		{in: `a\"b`, want: `a"b`},
		{in: `c\\d`, want: `c\d`},
		{in: `a\/b`, want: `a/b`},
		{in: `a\bb\fb\nb\rb\tb`, want: "a\bb\fb\nb\rb\tb"},
		{in: `\u0061`, want: `a`},
		{in: `\uD83D\uDE00`, want: "\U0001F600"},
		{in: `\uD800`, want: "\uFFFD"},
		{in: `dangling\`, wantErr: "dangling backslash"},
		{in: `bad\x`, wantErr: `invalid escape \x`},
		{in: `short\u12`, wantErr: `short \u escape`},
		{in: `bad\uZZZZ`, wantErr: `invalid \u escape`},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			got, err := stringz.DecodeStringLiteralBody(tc.in)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestEncodeStringLiteral(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		in   string
		want string
	}{
		{in: ``, want: `""`},
		{in: `plain`, want: `"plain"`},
		{in: `a"b`, want: `"a\"b"`},
		{in: `path\name`, want: `"path\\name"`},
		{in: "a\bb\fb\nb\rb\tb", want: `"a\bb\fb\nb\rb\tb"`},
		{in: "x\x00y\x1fz", want: `"x\u0000y\u001fz"`},
		{in: "café 😀", want: `"café 😀"`},
		{in: `a/b`, want: `"a/b"`},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.in), func(t *testing.T) {
			t.Parallel()
			got := stringz.EncodeStringLiteral(tc.in)
			require.Equal(t, tc.want, got)

			// EncodeStringLiteral must round-trip through the decoder used by
			// the SLQ AST and renderer.
			decoded, err := stringz.DecodeStringLiteralBody(got[1 : len(got)-1])
			require.NoError(t, err)
			require.Equal(t, tc.in, decoded)
		})
	}
}
