package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// TestDetectBackgroundNow checks that the theme browser's background is
// settled before it starts: a background that startup didn't detect (as for
// a theme with colors for one background only) is detected and saved, and
// one that was detected is kept.
func TestDetectBackgroundNow(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	ru := &run.Run{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	o := options.Options{}

	ru.ThemeBackground = &termz.Background{Method: "pinned"}
	detectBackgroundNow(ru, o)
	require.NotNil(t, ru.ThemeBackground)
	require.True(t, isDetected(ru.ThemeBackground.Method), ru.ThemeBackground.Method)

	ru.ThemeBackground = nil
	detectBackgroundNow(ru, o)
	require.NotNil(t, ru.ThemeBackground)

	detected := &termz.Background{Method: "osc11", Light: true}
	ru.ThemeBackground = detected
	detectBackgroundNow(ru, o)
	require.Same(t, detected, ru.ThemeBackground)
}
