package termz

import (
	"io"
	"os"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

// knownTrueColorTerms lists TERM values of terminals that support truecolor
// but don't use terminfo's "-direct" naming. SSH and sudo usually strip
// COLORTERM but keep TERM, so without this list these terminals would be
// classified as 16-color. Source: https://github.com/termstandard/colors.
var knownTrueColorTerms = []string{
	"xterm-kitty",
	"xterm-ghostty",
	"alacritty",
	"foot",
	"foot-extra",
	"wezterm",
	"rio",
	"contour",
}

// ColorDepth returns the color depth of the terminal behind w, from the
// environment (and on Windows, the console). The rules, first match wins:
//
//  1. COLORTERM=truecolor or 24bit: truecolor.
//  2. Native Windows: w is a console with virtual terminal processing
//     enabled, on Windows 10 1703 (build 15063) or later: truecolor.
//  3. WT_SESSION is set (Windows Terminal, also via WSL): truecolor.
//  4. TERM ends in "-direct" (terminfo's truecolor naming): truecolor.
//  5. TERM is a known truecolor terminal, or ends in "-truecolor" or
//     "-24bit": truecolor.
//  6. TERM ends in "-256color": 256.
//  7. Otherwise: 16.
//
// Then FORCE_COLOR=2 raises the result to 256, and FORCE_COLOR=3 to
// truecolor (the Node/chalk convention). FORCE_COLOR=1 never lowers it.
//
// These are heuristics: they describe what the terminal claims, not what a
// downstream renderer displays. ColorDepth doesn't decide whether color is
// on at all; see IsColorTerminal.
func ColorDepth(w io.Writer) colorz.Depth {
	return colorDepth(os.Getenv, windowsTrueColor(w))
}

// colorDepth implements ColorDepth. winTrueColor is the result of rule 2.
func colorDepth(getenv func(string) string, winTrueColor bool) colorz.Depth {
	d := colorz.Depth16
	term := getenv("TERM")
	switch ct := strings.ToLower(getenv("COLORTERM")); {
	case ct == "truecolor" || ct == "24bit",
		winTrueColor,
		getenv("WT_SESSION") != "",
		strings.HasSuffix(term, "-direct"),
		slices.Contains(knownTrueColorTerms, term),
		strings.HasSuffix(term, "-truecolor"),
		strings.HasSuffix(term, "-24bit"):
		d = colorz.DepthTrue
	case strings.HasSuffix(term, "-256color"):
		d = colorz.Depth256
	}

	switch strings.TrimSpace(getenv("FORCE_COLOR")) {
	case "2":
		d = max(d, colorz.Depth256)
	case "3":
		d = colorz.DepthTrue
	}
	return d
}
