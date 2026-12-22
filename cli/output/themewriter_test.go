package output_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
)

// TestThemeInfo_Colors checks how a theme's colors are described, for
// each combination of the depths a theme can need and the terminal's depth.
func TestThemeInfo_Colors(t *testing.T) {
	t.Parallel()

	const (
		terminal    = "from your terminal's color scheme"
		same        = "set by the theme, the same in any terminal"
		approx      = "set by the theme, approximated in 256 colors"
		cantShow    = "set by the theme; needs 256 colors, so default is used here"
		truecolor   = "truecolor"
		depth256    = "256"
		depth16     = "16"
		unknownTerm = ""
	)
	testCases := []struct {
		minDepth, fullDepth, termDepth string
		want                           string
	}{
		{"", "", truecolor, terminal},
		{depth16, depth16, truecolor, terminal},
		{depth16, depth16, depth16, terminal},
		{depth256, truecolor, truecolor, same},
		{depth256, truecolor, unknownTerm, same},
		{depth256, truecolor, depth256, approx},
		{depth256, truecolor, depth16, cantShow},
		// A theme with only 256-index colors shows them as they are on a
		// 256-color terminal.
		{depth256, depth256, depth256, same},
		{depth256, depth256, depth16, cantShow},
	}
	for _, tc := range testCases {
		t.Run(tc.minDepth+"/"+tc.fullDepth+"/"+tc.termDepth, func(t *testing.T) {
			t.Parallel()
			info := output.ThemeInfo{MinDepth: tc.minDepth, FullDepth: tc.fullDepth}
			require.Equal(t, tc.want, info.Colors(tc.termDepth))
		})
	}

	// The background shown takes precedence over both backgrounds.
	info := output.ThemeInfo{MinDepth: depth256, FullDepth: truecolor, ShownMinDepth: depth16, ShownFullDepth: depth16}
	require.Equal(t, terminal, info.Colors(truecolor))
	info = output.ThemeInfo{MinDepth: depth256, FullDepth: truecolor, ShownMinDepth: depth256, ShownFullDepth: depth256}
	require.Equal(t, same, info.Colors(depth256))
}
