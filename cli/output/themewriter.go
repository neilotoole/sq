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
	// Background is "dark" or "light": the background themes are resolved
	// for.
	Background string `json:"background"`

	// BackgroundSource is how the background was determined: "option" (the
	// theme.background option), "flag" (the --background flag of "sq config
	// theme show"), "pinned" (the theme covers one background only), "osc11"
	// (the terminal replied to the query), "colorfgbg" (the COLORFGBG envar),
	// or "default".
	BackgroundSource string `json:"background_source"`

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

// ColorKind describes the kind of colors the theme uses, with a short note
// on what that means: "terminal" for the terminal's own 16 named colors,
// which follow its color scheme, or "exact" for the theme's own hex or
// 256-color palette colors, which need a terminal with 256 colors or more.
// It describes the background in ShownMinDepth if that's set, and otherwise
// both backgrounds.
func (t ThemeInfo) ColorKind() (kind, note string) {
	depth := t.MinDepth
	if t.ShownMinDepth != "" {
		depth = t.ShownMinDepth
	}
	if depth == "" || depth == "16" {
		return "terminal", "uses your terminal's color scheme"
	}
	return "exact", "needs 256 colors"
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
	// shown for. ColorKind uses it: a theme can use the terminal's colors on
	// one background and its own on the other.
	ShownMinDepth string `json:"-" yaml:"-"`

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
type ThemeElement struct {
	// Style is the resolved style, for rendering a sample. It's nil in
	// monochrome mode.
	Style *colorz.Style `json:"-"`
	// Key is the element key, such as "header" or "json.punc.colon".
	Key string `json:"key"`

	// Fg is the foreground color, in theme file syntax, or empty.
	Fg string `json:"fg,omitempty"`

	// Bg is the background color, in theme file syntax, or empty.
	Bg string `json:"bg,omitempty"`

	// FromTheme is the theme the style came from.
	FromTheme string `json:"from_theme,omitempty"`

	// FromKey is the key that supplied the style.
	FromKey string `json:"from_key,omitempty"`

	// Attrs are the text attributes.
	Attrs []string `json:"attrs,omitempty"`

	// FromBuiltin is true if FromTheme is a built-in theme. It tells a
	// built-in apart from a user theme of the same name that shadows it.
	FromBuiltin bool `json:"from_builtin,omitempty"`
}
