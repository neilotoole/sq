package output

import "github.com/neilotoole/sq/libsq/core/colorz"

// ThemeWriter prints the output of the "sq config theme" commands.
// Implementations live in cli/output/tablew (text), cli/output/jsonw (JSON)
// and cli/output/yamlw (YAML).
type ThemeWriter interface {
	// List prints the result of "sq config theme ls".
	List(themes []ThemeInfo, term ThemeTerminal) error

	// Show prints the result of "sq config theme show": the theme's details
	// and its resolved elements. In text format, sample is printed with the
	// theme applied, if color is on.
	Show(info ThemeInfo, elements []ThemeElement, term ThemeTerminal, sample *Printing) error
}

// ThemeTerminal describes the terminal, as relevant to themes.
type ThemeTerminal struct {
	// Mode is "dark" or "light": the mode themes are resolved for, which
	// decides whether a theme's dark or light colors are used.
	Mode string `json:"mode"`

	// ModeSource is how the mode was determined: "option" (the theme.mode
	// option), "flag" (the --mode flag of "sq config theme show"), "pinned"
	// (the theme has one mode only), "osc11" (the terminal replied to the
	// query for its background), "colorfgbg" (the COLORFGBG envar), or
	// "default".
	ModeSource string `json:"mode_source"`

	// Depth is the detected color depth: "16", "256" or "truecolor".
	Depth string `json:"color_depth"`

	// Skipped, if non-empty, is why the terminal wasn't queried for its
	// background, such as "stdout isn't a terminal".
	Skipped string `json:"background_query_skipped,omitempty"`

	// TimedOut is true if background detection timed out.
	TimedOut bool `json:"background_timed_out,omitempty"`
}

// Colors describes t's color depth for text output: "16 colors", "256
// colors", or "truecolor".
func (t ThemeTerminal) Colors() string {
	if t.Depth == "truecolor" {
		return t.Depth
	}
	return t.Depth + " colors"
}

// Colors describes where the theme's colors come from, for a terminal with
// color depth termDepth ("16", "256" or "truecolor"; empty if unknown):
//
//   - "from your terminal's color scheme": the theme uses only the 16 named
//     colors, which the terminal's own scheme defines.
//   - "set by the theme, the same in any terminal": it uses index or hex
//     colors, which the terminal shows as they are.
//   - "set by the theme, approximated in 256 colors": its hex colors, on a
//     256-color terminal.
//   - "set by the theme; needs 256 colors, so default is used here": on a
//     16-color terminal, where such a theme falls back to the built-in
//     default (see theme.NewPalette).
//
// It describes the background in ShownMinDepth and ShownFullDepth, if set:
// a theme can use the terminal's colors on one background and its own on
// the other.
func (t ThemeInfo) Colors(termDepth string) string {
	minDepth, fullDepth := t.MinDepth, t.FullDepth
	if t.ShownMinDepth != "" {
		minDepth, fullDepth = t.ShownMinDepth, t.ShownFullDepth
	}
	if minDepth == "" || minDepth == "16" {
		return "from your terminal's color scheme"
	}
	switch {
	case termDepth == "16":
		return "set by the theme; needs 256 colors, so default is used here"
	case termDepth == "256" && fullDepth == "truecolor":
		return "set by the theme, approximated in 256 colors"
	default:
		return "set by the theme, the same in any terminal"
	}
}

// ThemeInfo describes a theme, or a file in the user themes dir that isn't
// a usable theme.
type ThemeInfo struct {
	// Name is the theme name, or for a skipped file, the file name.
	Name string `json:"name"`

	// Title is the theme's display name, such as "Tokyo Night", if it has
	// one.
	Title string `json:"title,omitempty"`

	// Description is the theme's description.
	Description string `json:"description,omitempty"`

	// URL is where the theme or its palette comes from.
	URL string `json:"url,omitempty"`

	// Path is the user theme file's path; empty for a built-in theme.
	Path string `json:"path,omitempty"`

	// Coverage is how the theme's colors relate to dark and light
	// backgrounds: "same", "separate", "dark only" or "light only".
	Coverage string `json:"coverage,omitempty"`

	// MinDepth is the minimum color depth the theme needs ("16" or "256"),
	// on either background.
	MinDepth string `json:"min_color_depth,omitempty"`

	// ShownMinDepth, if set, is MinDepth for the background the theme is
	// shown for, and ShownFullDepth is FullDepth for it. Colors uses them: a
	// theme can use the terminal's colors on one background and its own on
	// the other.
	ShownMinDepth  string `json:"-" yaml:"-"`
	ShownFullDepth string `json:"-" yaml:"-"`

	// FullDepth is the color depth that shows every color exactly ("16",
	// "256" or "truecolor").
	FullDepth string `json:"full_color_depth,omitempty"`

	// Broken, if non-empty, is why the theme can't be used.
	Broken string `json:"broken,omitempty"`

	// Skipped, if non-empty, is why a file in the user themes dir isn't a
	// theme.
	Skipped string `json:"skipped,omitempty"`

	// Extends is the theme's extends chain, parent first, ending with
	// "default". Empty for default itself.
	Extends []string `json:"extends,omitempty"`

	// Problems lists the theme's warnings: declarations that are discarded.
	Problems []string `json:"problems,omitempty"`

	// Builtin is true for a built-in theme.
	Builtin bool `json:"builtin"`

	// Shadows is true for a user theme with the same name as a built-in.
	Shadows bool `json:"shadows_builtin,omitempty"`

	// Active is true for the theme named by the theme option or --theme.
	Active bool `json:"active,omitempty"`
}

// ThemeElement is one element of a resolved theme.
type ThemeElement struct { //nolint:govet // Keep origin after the style in JSON and YAML.
	// Style is the resolved style, for rendering a sample. It's nil in
	// monochrome mode.
	Style *colorz.Style `json:"-"`
	// Key is the element key, such as "header" or "json.punc.colon".
	Key string `json:"key"`

	// Fg is the foreground color, in theme file syntax, or empty.
	Fg string `json:"fg,omitempty"`

	// Bg is the background color, in theme file syntax, or empty.
	Bg string `json:"bg,omitempty"`

	// Attrs are the text attributes.
	Attrs []string `json:"attrs,omitempty"`

	// Origin is where the style came from, or nil if no theme sets it.
	Origin *ThemeElementOrigin `json:"origin,omitempty"`
}

// ThemeElementOrigin is where a theme element's style came from: the
// theme in the extends chain that sets it, the key it's set under, which is
// another key if the element falls back to it, and for a user theme, its
// file.
type ThemeElementOrigin struct {
	// Theme is the name of the theme that sets the style.
	Theme string `json:"theme"`

	// Key is the key the style is set under, such as "number" for the
	// element "number.int".
	Key string `json:"key"`

	// Path is the user theme file that sets the style, or empty for a
	// built-in theme. It tells a built-in theme apart from a user theme of
	// the same name that shadows it.
	Path string `json:"path,omitempty"`
}
