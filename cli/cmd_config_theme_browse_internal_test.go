package cli

import (
	"bytes"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/colorz"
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

// TestNoUserThemes checks the browser's pane for when there are no user
// themes: the reload key is bold, the link text is short, and the example
// is colored as YAML, unless color is off.
func TestNoUserThemes(t *testing.T) {
	t.Parallel()

	for _, color := range []bool{true, false} {
		pr := output.NewPrinting()
		pr.EnableColor(color)
		item := noUserThemes(pr)
		body := noUserThemesBody(pr, "~/.config/sq/themes")

		plain := ansi.Strip(body)
		require.Contains(t, plain, "How to:      "+ownThemeText)
		require.Contains(t, plain, "For example, ~/.config/sq/themes/personal.yml:")
		require.Contains(t, plain, "  title: Personal\n")
		require.Contains(t, ansi.Strip(item.Description), "press r to see it here")

		if color {
			bold := colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrBold}).Sprint("r")
			require.Contains(t, item.Description, bold)
			require.Contains(t, body, pr.Key.Sprint("title"), "the example's keys are styled as keys")
			require.Contains(t, body, "\x1b]8;;"+ownThemeURL, "the link text links to the docs")
		} else {
			require.Equal(t, plain, body)
			require.Equal(t, ansi.Strip(item.Description), item.Description)
		}
	}
}
