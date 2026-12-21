package cli

import (
	"bytes"
	"strings"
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
		body := noUserThemesBody(pr, "~/.config/sq/themes", 80)

		plain := ansi.Strip(body)
		require.Contains(t, plain, "How to:      "+ownThemeText)
		require.Contains(t, plain, "Directory:   ~/.config/sq/themes\n")
		require.Contains(t, plain, "For example, personal.yml:")
		// The whole example is shown, indented.
		for _, line := range strings.Split(strings.TrimRight(ownThemeExample, "\n"), "\n") {
			require.Contains(t, plain, "\n  "+line, "example line %q", line)
		}
		// No line is wider than the theme browser shows in full at 80
		// columns (TestModel_paneFitsAt80 in package themebrowse).
		for _, line := range strings.Split(plain, "\n") {
			require.LessOrEqual(t, ansi.StringWidth(line), 56, "line %q", line)
		}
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

// TestDetailPath checks that a long path in the browser's details wraps
// under its value column rather than being cut, and that a suffix goes on
// its own line when it doesn't fit.
func TestDetailPath(t *testing.T) {
	t.Parallel()
	plain := func(s string) string { return s }
	const path = "/tmp/sq-theme-walkthrough/themes/broken-example.yml"

	got := detailPath(plain, "Source", path, plain, "", nil, 47)
	require.Equal(t, []string{
		"Source:      /tmp/sq-theme-walkthrough/themes/",
		"             broken-example.yml",
	}, got)

	// A suffix that doesn't fit goes on its own line, without its leading
	// space, even when styled.
	styled := func(s string) string { return "<" + s + ">" }
	got = detailPath(plain, "Source", path, plain, " (replaces the built-in)", styled, 47)
	require.Equal(t, "             <(replaces the built-in)>", got[len(got)-1])

	got = detailPath(plain, "Source", "~/.config/sq/themes/nord.yml", plain, " (replaces the built-in)", plain, 80)
	require.Equal(t, []string{"Source:      ~/.config/sq/themes/nord.yml (replaces the built-in)"}, got)

	// Too narrow for the path beside the label: it goes below, in full.
	got = detailPath(plain, "Source", "/tmp/themes/x.yml", plain, "", nil, 18)
	require.Equal(t, []string{"Source:", "/tmp/themes/x.yml"}, got)
	got = detailPath(plain, "Source", "/tmp/themes/x.yml", plain, "", nil, 10)
	require.Equal(t, []string{"Source:", "/tmp/", "themes/", "x.yml"}, got)
}
