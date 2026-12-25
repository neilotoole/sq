package jsonw

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/jsoncolor"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

// TestNewJSONColorPalette_NilOrMono returns nil for nil/monochrome
// Printing — the encoder treats nil Colors as "no colorization".
func TestNewJSONColorPalette_NilOrMono(t *testing.T) {
	require.Nil(t, newJSONColorPalette(nil))

	mono := output.NewPrinting()
	mono.EnableColor(false)
	require.True(t, mono.IsMonochrome())
	require.Nil(t, newJSONColorPalette(mono))
}

// TestNewJSONColorPalette_HasPrefixes verifies the adapter extracts the
// ANSI prefix bytes from each style of Printing. We do not compare against
// hardcoded escape sequences, but against the styles' own prefixes, so the
// test is robust to changes in the default theme.
func TestNewJSONColorPalette_HasPrefixes(t *testing.T) {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	require.False(t, pr.IsMonochrome())

	pal := newJSONColorPalette(pr)
	require.NotNil(t, pal)

	// Each field's Color (a []byte) should equal the style's prefix bytes.
	cases := []struct {
		name string
		fc   *colorz.Style
		got  jsoncolor.Color
	}{
		{"Null", pr.Null, pal.Null},
		{"Bool", pr.Bool, pal.Bool},
		{"Number", pr.Number, pal.Number},
		{"String", pr.String, pal.String},
		{"Key", pr.Key, pal.Key},
		{"Bytes", pr.Bytes, pal.Bytes},
		{"Time", pr.Datetime, pal.Time},
		{"Punc", pr.Punc, pal.Punc},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantPrefix := tc.fc.RawSeqs().Prefix
			require.NotEmpty(t, wantPrefix, "no prefix for %s", tc.name)
			require.Equal(t, string(wantPrefix), string(tc.got))
		})
	}
}
