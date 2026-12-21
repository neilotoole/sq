package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// Background values for OptThemeBackground.
const (
	themeBgAuto  = "auto"
	themeBgDark  = "dark"
	themeBgLight = "light"
)

var (
	// OptTheme is the color theme.
	OptTheme = options.NewString(
		"theme",
		&options.Flag{Name: "theme", Usage: "Color theme"},
		theme.DefaultName,
		func(s string) error {
			// Only the name's syntax is checked here: this runs on every
			// config write, and must not fail because a user theme file was
			// deleted. "sq config set theme" validates the theme itself.
			if !theme.ValidName(s) {
				return errz.Errorf("option {theme}: invalid theme name %q", s)
			}
			return nil
		},
		"Color theme",
		`Color theme for output. A theme is a built-in theme, or a user theme file
<config dir>/themes/<name>.yml. A user theme with the same name as a built-in
theme takes precedence. Use "sq config theme ls" to list themes, and
"sq config theme show" to see a theme's colors.

  theme: default
  theme: contrast`,
		options.TagOutput,
	)

	// OptThemeBackground describes the terminal's background.
	OptThemeBackground = options.NewString(
		"theme.background",
		nil,
		themeBgAuto,
		func(s string) error {
			switch s {
			case themeBgAuto, themeBgDark, themeBgLight:
				return nil
			default:
				return errz.Errorf("option {theme.background} must be one of: %s, %s, %s",
					themeBgAuto, themeBgDark, themeBgLight)
			}
		},
		"Terminal background: auto, dark or light",
		`The terminal's background, which decides whether a theme's dark or light
colors are used. "auto" (the default) queries the terminal. "dark" or "light"
skips the query. A theme that only has colors for one background always uses
that background.`,
		options.TagOutput,
	)
)

// themesDir returns the user themes dir, <config dir>/themes, or empty if
// there's no config dir (for example, in some tests).
func themesDir(ru *run.Run) string {
	if ru == nil || ru.ConfigStore == nil {
		return ""
	}
	if store, ok := ru.ConfigStore.(*yamlstore.Store); ok && store.Path != "" {
		return filepath.Join(filepath.Dir(store.Path), theme.UserDirName)
	}
	return ""
}

// newThemeLoader returns a theme loader for the built-in themes and the
// user themes dir.
func newThemeLoader(ru *run.Run) *theme.Loader {
	return theme.NewLoader(themesDir(ru))
}

// themeColorStreams reports whether stdout and stderr will be colored.
func themeColorStreams(ru *run.Run, o options.Options) (out, errOut bool) {
	if OptMonochrome.Get(o) {
		return false, false
	}
	return termz.IsColorTerminal(ru.Stdout), termz.IsColorTerminal(ru.Stderr)
}

// resolveTheme resolves the run's color theme, setting ru.Theme. It's
// called by preRun before the writers are created, and runs once per
// command (decision 58 of the theme design).
//
// A theme named by --theme must load: a missing or broken theme fails the
// command, even with --monochrome or redirected output. A theme named only
// by config that's missing or broken is logged, and the built-in default is
// used. If no output stream is colored, the configured theme isn't loaded
// at all, and neither is the terminal queried.
func resolveTheme(ctx context.Context, ru *run.Run, o options.Options, completing bool) error {
	log := lg.FromContext(ctx)
	explicit := ru.Cmd != nil && cmdFlagChanged(ru.Cmd, OptTheme.Flag().Name)
	name := OptTheme.Get(o)
	outColor, errColor := themeColorStreams(ru, o)

	if !explicit && (completing || (!outColor && !errColor)) {
		ru.Theme = nil
		log.Debug("Theme: not loaded: no output is colored", "theme", name)
		return nil
	}

	th, err := newThemeLoader(ru).Load(name)
	if err != nil {
		if explicit {
			return err
		}
		log.Warn("Theme: using default theme instead", "theme", name, lga.Err, err)
		th = theme.Default()
	}

	if completing || (!outColor && !errColor) {
		// --theme was validated; there's nothing to color.
		ru.Theme = nil
		return nil
	}

	depthStream := ru.Stdout
	if !outColor {
		depthStream = ru.Stderr
	}
	depth := termz.ColorDepth(depthStream)

	bg, detect := themeBackground(ru, o, th, outColor)
	warnBackgroundTimeout(ru, detect)

	ru.Theme = theme.NewPalette(th, bg, depth)
	ru.ThemeBackground = &detect
	logTheme(log, ru.Theme, detect)
	return nil
}

// themeNameError returns the error for name, given where a theme name is
// expected, if it isn't a valid theme name, or nil. A path or a file name,
// such as "mine.yml", is reported as such: a theme is named by its file in
// the themes dir, without the extension.
func themeNameError(name string) error {
	switch {
	case theme.ValidName(name):
		return nil
	case strings.ContainsAny(name, `/\`):
		return errz.Errorf("%q is a file path, not a theme name", name)
	case strings.HasSuffix(name, theme.Ext) || strings.HasSuffix(name, ".yaml"):
		return errz.Errorf("%q is a file name, not a theme name", name)
	default:
		return errz.Errorf("invalid theme name %q", name)
	}
}

// discoveryTheme returns the theme for JSON Schema and JSON help output.
// That output is written before config is loaded, so only --theme applies;
// the theme and theme.background options in config don't. It returns nil,
// meaning the built-in default, if --theme isn't given or the output isn't
// colored. As for any command, a theme named by --theme must load, even
// when the output isn't colored. out is the output stream, used for its
// color depth. The terminal isn't queried for its background: see
// discoveryBackground.
func discoveryTheme(cmd *cobra.Command, out io.Writer, color bool) (*theme.Palette, error) {
	if !cmdFlagChanged(cmd, OptTheme.Flag().Name) {
		return nil, nil //nolint:nilnil // nil is the default theme.
	}
	name := cmd.Flag(OptTheme.Flag().Name).Value.String()
	if err := themeNameError(name); err != nil {
		return nil, err
	}
	th, err := theme.NewLoader(discoveryThemesDir(cmd)).Load(name)
	if err != nil || !color {
		return nil, err
	}
	bg := discoveryBackground(th, os.Getenv)
	return theme.NewPalette(th, bg, termz.ColorDepth(out)), nil
}

// discoveryBackground returns the background to resolve th for on the
// discovery path. Without config, theme.background can't skip the terminal
// query, and the output may be an error on stderr while stdout is piped, so
// the terminal isn't queried: a theme with colors for one background uses
// that background, and otherwise COLORFGBG decides, defaulting to dark.
func discoveryBackground(th *theme.Theme, getenv func(string) string) theme.Background {
	if bg, ok := th.Pinned(); ok {
		return bg
	}
	if termz.FallbackBackground(getenv).Light {
		return theme.Light
	}
	return theme.Dark
}

// discoveryThemesDir returns the user themes dir for discoveryTheme, from
// --config, the config envar or the default config dir, or empty if there's
// no config dir. As when config is loaded, an empty --config counts as
// unset.
func discoveryThemesDir(cmd *cobra.Command) string {
	var dir string
	if cmdFlagChanged(cmd, flag.Config) {
		dir = cmd.Flag(flag.Config).Value.String()
	}
	if dir == "" {
		dir, _, _ = yamlstore.ConfigDir(nil)
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, theme.UserDirName)
}

// themeBackground returns the background to resolve th for, and the
// detection result.
func themeBackground(ru *run.Run, o options.Options, th *theme.Theme, outColor bool,
) (theme.Background, termz.Background) {
	switch OptThemeBackground.Get(o) {
	case themeBgDark:
		return theme.Dark, termz.Background{Method: "option"}
	case themeBgLight:
		return theme.Light, termz.Background{Method: "option", Light: true}
	}

	if bg, ok := th.Pinned(); ok {
		return bg, termz.Background{Method: "pinned", Light: bg == theme.Light}
	}

	var detect termz.Background
	if reason := backgroundProbeSkip(ru, outColor); reason != "" {
		detect = termz.FallbackBackground(os.Getenv)
		detect.Skipped = reason
	} else {
		detect = termz.DetectBackground(termz.BackgroundTimeout)
	}

	if detect.Light {
		return theme.Light, detect
	}
	return theme.Dark, detect
}

// backgroundProbeSkip returns why the terminal shouldn't be queried for its
// background, or empty if it should. The query writes to and reads from the
// terminal, so it runs only when it's safe and can matter.
func backgroundProbeSkip(ru *run.Run, outColor bool) string {
	switch {
	case !termz.IsTerminal(ru.Stdout):
		// Checked first, as the likelier reason for piped output. FORCE_COLOR
		// colors piped output, but querying while stdout is piped
		// (FORCE_COLOR=1 sq ... | less -R) would race the pager for the
		// terminal's reply.
		return "stdout isn't a terminal"
	case !outColor:
		return "stdout isn't colored"
	}
	switch os.Getenv("TERM") {
	case "dumb", "emacs":
		return "TERM=" + os.Getenv("TERM")
	}
	if os.Getenv("STY") != "" {
		return "GNU screen"
	}
	return ""
}

// logTheme logs the resolved theme at debug level.
func logTheme(log *slog.Logger, p *theme.Palette, detect termz.Background) {
	th := p.Requested()
	var chain []string
	for _, f := range th.Chain() {
		src := "built-in"
		if f.Path != "" {
			src = f.Path
		}
		chain = append(chain, f.Name+" ("+src+")")
	}

	args := []any{
		"theme", p.Name(),
		"requested", th.Name(),
		"chain", chain,
		"background", p.Background().String(),
		"background_method", detect.Method,
		"color_depth", p.Depth().String(),
		"COLORTERM", os.Getenv("COLORTERM"),
		"TERM", os.Getenv("TERM"),
	}
	if p.Fallback() != "" {
		args = append(args, "fallback", p.Fallback())
	}
	if detect.Skipped != "" {
		args = append(args, "background_probe_skipped", detect.Skipped)
	}
	if detect.Reply != "" {
		args = append(args, "background_reply", fmt.Sprintf("%q", detect.Reply))
	}
	if detect.Method == "osc11" || detect.Err != nil || detect.TimedOut {
		args = append(args, "background_lightness", detect.Lightness, "background_latency", detect.Latency,
			"background_timed_out", detect.TimedOut)
	}
	if detect.Err != nil {
		args = append(args, "background_err", detect.Err.Error())
	}
	for _, prob := range th.Problems() {
		args = append(args, "problem", prob.Theme+": "+prob.String())
	}
	log.Debug("Theme: resolved", args...)
}

// validateThemeSetting loads theme name for "sq config set theme" and
// "sq config theme set". A missing or broken theme is an error. Warnings
// (discarded declarations) are printed to w, as is a notice when the theme
// needs more colors than the terminal reports.
func validateThemeSetting(ru *run.Run, name string, w io.Writer) error {
	th, err := newThemeLoader(ru).Load(name)
	if err != nil {
		return err
	}

	for _, p := range th.Problems() {
		_, _ = fmt.Fprintf(w, "sq: warning: theme %s: %s\n", p.Theme, p.String())
	}

	minDepth, _ := theme.Requirements(th)
	if termz.IsTerminal(ru.Stdout) {
		if depth := termz.ColorDepth(ru.Stdout); depth < minDepth {
			_, _ = fmt.Fprintf(w, "sq: theme %s needs %s colors; the terminal reports %s\n",
				name, minDepth, depth)
		}
	}
	return nil
}

// warnBackgroundTimeout prints a line to stderr, if it's a terminal, when
// detect says the terminal didn't answer the background query in time.
func warnBackgroundTimeout(ru *run.Run, detect termz.Background) {
	if detect.TimedOut && termz.IsTerminal(ru.Stderr) {
		_, _ = fmt.Fprintf(ru.Stderr, "sq: terminal background detection timed out after %s\n",
			termz.BackgroundTimeout)
	}
}
