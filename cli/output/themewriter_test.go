package output_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
)

// TestThemeInfo_ColorKind checks the kind of colors reported for each
// combination of color depths a theme can need.
func TestThemeInfo_ColorKind(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		minDepth, fullDepth string
		wantKind, wantNote  string
	}{
		{"", "", "palette", "your terminal's 16 colors"},
		{"16", "16", "palette", "your terminal's 16 colors"},
		{"256", "truecolor", "hex", "needs 256 colors"},
		{"256", "256", "256", "needs 256 colors"},
	}
	for _, tc := range testCases {
		t.Run(tc.minDepth+"/"+tc.fullDepth, func(t *testing.T) {
			t.Parallel()
			kind, note := output.ThemeInfo{MinDepth: tc.minDepth, FullDepth: tc.fullDepth}.ColorKind()
			require.Equal(t, tc.wantKind, kind)
			require.Equal(t, tc.wantNote, note)
		})
	}
}
