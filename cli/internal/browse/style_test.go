package browse_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

// TestSoftShade checks that SoftShade is a little lighter than a dark
// terminal's background color, and a little darker than a light one's, and that
// it's the same as Shade if that color isn't known.
func TestSoftShade(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		term  string // The terminal's background color.
		bg    theme.Background
		depth colorz.Depth
		want  string
	}{
		{term: "#282c34", bg: theme.Dark, depth: colorz.DepthTrue, want: "#353940"},
		{term: "#000000", bg: theme.Dark, depth: colorz.DepthTrue, want: "#0f0f0f"},
		{term: "#ffffff", bg: theme.Light, depth: colorz.DepthTrue, want: "#f0f0f0"},
		{term: "#fdf6e3", bg: theme.Light, depth: colorz.DepthTrue, want: "#eee7d5"},
		{term: "#282c34", bg: theme.Dark, depth: colorz.Depth256, want: "237"},
		{term: "#282c34", bg: theme.Dark, depth: colorz.Depth16, want: ""},
		{term: "", bg: theme.Dark, depth: colorz.DepthTrue, want: "#3b4252"},
		{term: "", bg: theme.Light, depth: colorz.DepthTrue, want: "#e6ecf4"},
		{term: "", bg: theme.Dark, depth: colorz.Depth16, want: ""},
	} {
		term, _ := colorz.ParseHex(tc.term)
		got := browse.SoftShade(term, tc.bg, tc.depth)
		require.Equal(t, tc.want, got.String(), "%+v", tc)
		if tc.term == "" {
			require.Equal(t, browse.Shade(tc.bg, tc.depth), got, "%+v", tc)
		}
	}
}
