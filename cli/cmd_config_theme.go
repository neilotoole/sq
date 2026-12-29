package cli

import (
	"cmp"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

func newConfigThemeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "theme",
		Args:  cobra.NoArgs,
		Short: "Manage color themes",
		Long: `List, inspect and select color themes.

A theme sets the colors and text attributes of sq's output. sq ships with
built-in themes. To add your own, create <config dir>/themes/<name>.yml; a
user theme with the same name as a built-in theme takes precedence.

The active theme is set by the "theme" option, or for one command by the
--theme flag. Whether a theme's dark or light mode colors are used depends
on the terminal's background, which sq detects unless the "theme.mode"
option is "dark" or "light".`,
		Example: `  # List themes
  $ sq config theme ls

  # Browse the themes, with a preview of each
  $ sq config theme browse

  # Use the high-contrast theme
  $ sq config theme set contrast

  # Show the active theme's colors
  $ sq config theme show

  # Show a theme's light mode colors
  $ sq config theme show github --mode light

  # Use a theme for one command
  $ sq --theme contrast inspect @sakila/pg`,
	}
	markCommandGroup(cmd)
	return cmd
}

func newConfigThemeLsCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Args:    cobra.NoArgs,
		Short:   "List color themes",
		Long: `List the built-in and user color themes. The active theme is marked.

Output columns:
  NAME         The theme name. The active theme is marked with "*".
  SOURCE       "built-in", or the user theme file's path.
  DARK/LIGHT   Whether the theme's colors differ between dark and light
               mode: "separate", "same", "dark only" or "light only". A
               theme with one mode only always uses that mode.

With --verbose, the mode that themes use (dark or light), how it was
decided, and the terminal's color depth are also printed.`,
		RunE: execConfigThemeLs,
	}
	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	schemas.add(cmd, configThemeListContracts, nil)
	return cmd
}

func newConfigThemeSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "set THEME",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeThemeArg,
		Short:             "Set the color theme",
		Long: `Set the color theme. This is equivalent to "sq config set theme THEME".

THEME is the name of a built-in theme, or of a user theme: a file in
<config dir>/themes, named without its .yml or .yaml extension.

The theme is checked first: a theme that doesn't exist or can't be read
isn't set. Problems that only discard part of a theme are printed as
warnings, and the theme is set.`,
		RunE: execConfigThemeSet,
		Example: `  # Use the high-contrast theme
  $ sq config theme set contrast

  # Go back to the default theme
  $ sq config theme set default`,
	}
	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	return cmd
}

func newConfigThemeShowCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:               "show [THEME]",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeThemeArg,
		Short:             "Show a color theme",
		Long: `Show a theme's details and the style of each element. If THEME is
omitted, the active theme is shown. In text output, sample output is also
printed with the theme applied.

THEME is the name of a built-in theme, or of a user theme: a file in
<config dir>/themes, named without its .yml or .yaml extension.

The elements shown are the ones a theme typically sets, plus any other keys
the theme sets. With --verbose, every element key is shown.

In text output, the FROM column is blank when the theme sets the element
itself. Otherwise it says where the style came from: another element ("via
muted"), a parent theme ("nord"), or both ("muted in nord").

The command fails if the theme can't be used.`,
		RunE: execConfigThemeShow,
		Example: `  # Show the active theme
  $ sq config theme show

  # Show the github theme's light mode colors
  $ sq config theme show github --mode light

  # Show every element key
  $ sq config theme show -v`,
	}
	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().String(flag.ThemeMode, "", flag.ThemeModeUsage)
	setFlagSupportedValues(cmd, flag.ThemeMode, themeModeDark, themeModeLight)
	schemas.add(cmd, configThemeShowContracts, configThemeShowSchemaMode)
	return cmd
}

// themeInfo returns the output description of entry, and the theme. If the
// theme can't be loaded, Broken is set, and the error is returned too.
func themeInfo(loader *theme.Loader, entry theme.Entry, active string) (output.ThemeInfo, *theme.Theme, error) {
	info := output.ThemeInfo{
		Name:    entry.Name,
		Path:    entry.Path,
		Builtin: entry.Builtin,
		Shadows: entry.Shadows,
		Skipped: entry.Flag,
		Active:  entry.Flag == "" && entry.Name == active,
	}
	if entry.Flag != "" {
		return info, nil, nil
	}

	th, err := loader.Load(entry.Name)
	if err != nil {
		info.Broken = err.Error()
		return info, nil, err
	}

	f := th.File()
	info.Title = f.Title
	info.Description = f.Description
	info.URL = f.URL
	info.Coverage = string(th.Coverage())
	minDepth, full := theme.Requirements(th)
	info.MinDepth, info.FullDepth = minDepth.String(), full.String()
	for _, parent := range th.Chain()[1:] {
		info.Extends = append(info.Extends, parent.Name)
	}
	for _, p := range th.Problems() {
		info.Problems = append(info.Problems, p.Theme+": "+p.String())
	}
	return info, th, nil
}

// themeTerminal describes the terminal for theme output, and returns the
// background and depth to resolve th for. If override is non-nil, it's the
// background to use (the --mode flag of "show", or the mode that the theme
// browser previews); a theme pinned to one background still uses that
// background. The terminal is queried at most once per run: the result from
// preRun is reused.
func themeTerminal(ru *run.Run, o options.Options, th *theme.Theme, override *theme.Background,
) (output.ThemeTerminal, theme.Background, colorz.Depth) {
	depth := termz.ColorDepth(ru.Stdout)
	if ru.Theme != nil {
		depth = ru.Theme.Depth()
	}

	var (
		bg     theme.Background
		detect termz.Background
	)
	pinned, isPinned := th.Pinned()
	switch {
	case isPinned:
		bg, detect = pinned, termz.Background{Method: "pinned"}
	case override != nil:
		bg, detect = *override, termz.Background{Method: "flag"}
	case ru.ThemeBackground != nil && isDetected(ru.ThemeBackground.Method):
		detect = *ru.ThemeBackground
		bg = theme.Dark
		if detect.Light {
			bg = theme.Light
		}
	default:
		outColor, _ := themeColorStreams(ru, o)
		bg, detect = themeBackground(ru, o, th, outColor)
	}

	return output.ThemeTerminal{
		Mode:       bg.String(),
		ModeSource: detect.Method,
		Depth:      depth.String(),
		Skipped:    detect.Skipped,
		TimedOut:   detect.TimedOut,
	}, bg, depth
}

// isDetected returns true if method describes the terminal itself (its
// reply, COLORFGBG, or the dark default), rather than a theme or option.
func isDetected(method string) bool {
	switch method {
	case "osc11", "colorfgbg", "default":
		return true
	default:
		return false
	}
}

func execConfigThemeLs(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())
	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}

	loader := newThemeLoader(ru)
	entries, err := loader.List()
	if err != nil {
		return err
	}

	active := OptTheme.Get(o)
	infos := make([]output.ThemeInfo, 0, len(entries))
	var activeTheme *theme.Theme
	for _, e := range entries {
		info, th, _ := themeInfo(loader, e, active)
		if info.Active {
			activeTheme = th
		}
		infos = append(infos, info)
	}
	if activeTheme == nil {
		activeTheme = theme.Default()
	}

	slices.SortStableFunc(infos, compareThemes)
	term, _, _ := themeTerminal(ru, o, activeTheme, nil)
	return ru.Writers.Theme.List(infos, term)
}

func execConfigThemeSet(cmd *cobra.Command, args []string) error {
	return setTheme(cmd, args[0])
}

// setTheme makes the named theme the active theme, as "sq config theme set"
// does: it validates the theme, saves the config, and prints the option.
func setTheme(cmd *cobra.Command, name string) error {
	ru := run.FromContext(cmd.Context())
	// Reported as "sq config theme show" reports it, rather than as an
	// error in the theme option, as "sq config set theme" does.
	if err := themeNameError(name); err != nil {
		return err
	}
	o2, err := OptTheme.Process(options.Options{OptTheme.Key(): name})
	if err != nil {
		return err
	}
	if err = validateThemeSetting(ru, name, ru.ErrOut); err != nil {
		return err
	}

	// The config is read again under the lock: the theme browser can be open
	// for a long time, and other commands can change the config meanwhile.
	err = lockUpdateConfig(cmd, func(cfg *config.Config) error {
		if cfg.Options == nil {
			cfg.Options = options.Options{}
		}
		cfg.Options[OptTheme.Key()] = o2[OptTheme.Key()]
		return nil
	})
	if err != nil {
		return err
	}
	lg.From(cmd).Info("Set base config value", lga.Key, OptTheme.Key(), lga.Val, name)
	return ru.Writers.Config.SetOption(ru.Config.Options, OptTheme)
}

func execConfigThemeShow(cmd *cobra.Command, args []string) error {
	ru := run.FromContext(cmd.Context())
	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}

	name := OptTheme.Get(o)
	if len(args) > 0 {
		name = args[0]
	}
	if err = themeNameError(name); err != nil {
		return err
	}

	loader := newThemeLoader(ru)
	entries, err := loader.List()
	if err != nil {
		return err
	}
	entry, ok := lo.Find(entries, func(e theme.Entry) bool { return e.Flag == "" && e.Name == name })
	if !ok {
		// Load reports the error, for example "theme x: not found".
		_, err = loader.Load(name)
		return err
	}

	info, th, err := themeInfo(loader, entry, OptTheme.Get(o))
	if err != nil {
		if fm := getFormat(cmd, o); fm != format.JSON && fm != format.YAML {
			if writeErr := ru.Writers.Theme.Show(info, nil, output.ThemeTerminal{}, nil); writeErr != nil {
				return writeErr
			}
		}
		return err
	}

	override, err := themeModeFlag(cmd)
	if err != nil {
		return err
	}
	term, bg, depth := themeTerminal(ru, o, th, override)
	shownMin, shownFull := theme.RequirementsFor(th, bg)
	info.ShownMinDepth, info.ShownFullDepth = shownMin.String(), shownFull.String()

	palette := theme.NewPalette(th, bg, depth)
	colored := !ru.Writers.PrOut.IsMonochrome()

	keys := theme.BaseKeys()
	if OptVerbose.Get(o) {
		keys = theme.AllKeys()
	} else {
		for i, f := range th.Chain() {
			if i > 0 && f.Builtin && f.Name == theme.DefaultName {
				// default's keys are listed only when showing default.
				continue
			}
			for _, k := range f.Keys() {
				if k.Element == theme.Unknown && k.Scope == theme.ScopeNone && f.Builtin && f.Name == theme.DefaultName {
					// default sets unknown only for completeness; see
					// theme.BaseKeys.
					continue
				}
				if !lo.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
		}
	}

	elements := make([]output.ThemeElement, 0, len(keys))
	for _, k := range keys {
		spec, origin := th.Resolve(k, bg)
		el := output.ThemeElement{
			Key:   output.ThemeElementKey(k.String()),
			Fg:    spec.Fg.String(),
			Bg:    spec.Bg.String(),
			Attrs: spec.Attrs.Names(),
		}
		if origin.Found {
			el.Origin = &output.ThemeElementOrigin{
				Theme: origin.Theme, Key: output.ThemeElementKey(origin.Key.String()), Path: origin.Path,
			}
		}
		if colored {
			el.Style = palette.Style(k)
		}
		elements = append(elements, el)
	}

	var sample *output.Printing
	if colored {
		sample = ru.Writers.PrOut.Clone()
		sample.SetTheme(palette)
	}
	return ru.Writers.Theme.Show(info, elements, term, sample)
}

// themeModeFlag returns the background named by cmd's --mode flag, or nil if
// it isn't given.
func themeModeFlag(cmd *cobra.Command) (*theme.Background, error) {
	if !cmdFlagChanged(cmd, flag.ThemeMode) {
		return nil, nil //nolint:nilnil // No background override.
	}
	v, _ := cmd.Flags().GetString(flag.ThemeMode)
	switch v {
	case themeModeDark:
		return new(theme.Dark), nil
	case themeModeLight:
		return new(theme.Light), nil
	default:
		return nil, errz.Errorf("--%s must be %s or %s", flag.ThemeMode, themeModeDark, themeModeLight)
	}
}

// themeNames returns the names of the available themes, for completion.
func themeNames(cmd *cobra.Command, toComplete string) []string {
	names := newThemeLoader(getRun(cmd)).Names()
	return lo.Filter(names, func(n string, _ int) bool { return strings.HasPrefix(n, toComplete) })
}

// completeThemeArg completes a theme name as the only positional arg.
func completeThemeArg(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return themeNames(cmd, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeThemeFlag completes the value of the --theme flag. Unlike
// completeThemeArg, it doesn't check the positional args: the flag can
// follow other args, as in "sq inspect @sakila --theme <TAB>".
func completeThemeFlag(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return themeNames(cmd, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// compareThemes orders themes for listing: the built-in default first, then
// the other built-in themes, then user themes (and skipped files in the
// themes dir), each group by name.
func compareThemes(a, b output.ThemeInfo) int {
	rank := func(t output.ThemeInfo) int {
		switch {
		case t.Builtin && t.Name == theme.DefaultName:
			return 0
		case t.Builtin:
			return 1
		default:
			return 2
		}
	}
	if c := cmp.Compare(rank(a), rank(b)); c != 0 {
		return c
	}
	return strings.Compare(a.Name, b.Name)
}
