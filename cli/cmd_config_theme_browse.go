package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/themebrowse"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/termz"
)

func newConfigThemeBrowseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "browse",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		Short:             "Browse color themes",
		Long: `Browse the color themes, with a preview of sq's output in each one. Press
enter to use the highlighted theme, the same as "sq config theme set", or q
to quit without changing anything.

The preview uses the terminal's background and color depth. To see a
theme's colors for the other background, use "sq config theme show
--background".

The command needs a terminal, and color output.`,
		RunE: execConfigThemeBrowse,
		Example: `  # Browse the themes
  $ sq config theme browse`,
	}
	return cmd
}

func execConfigThemeBrowse(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())
	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}

	switch {
	case !termz.IsTerminal(ru.Stdout):
		return errz.New("theme browser: stdout isn't a terminal")
	case ru.Stdin == nil || !termz.IsTerminal(ru.Stdin):
		return errz.New("theme browser: stdin isn't a terminal")
	case ru.Writers.PrOut.IsMonochrome():
		return errz.New("theme browser: color output is off")
	}

	loader := newThemeLoader(ru)
	entries, err := loader.List()
	if err != nil {
		return err
	}

	active := OptTheme.Get(o)
	var (
		items  []themebrowse.Item
		themes []*theme.Theme
	)
	for _, e := range entries {
		if e.Flag != "" {
			// Not a theme, such as a file with an invalid name.
			continue
		}
		info, th := themeInfo(loader, e, active)
		it := themebrowse.Item{Name: info.Name, Active: info.Active}
		if th == nil {
			it.Unusable = "broken"
		} else {
			it.Info = browseInfo(info)
		}
		items = append(items, it)
		themes = append(themes, th)
	}

	pr := ru.Writers.PrOut
	preview := func(i int) string {
		th := themes[i]
		term, bg, depth := themeTerminal(ru, o, th, nil)
		palette := theme.NewPalette(th, bg, depth)

		heading := pr.Name.Sprint(th.Name()) + pr.Muted.Sprint(
			"  "+term.Background+" background, "+term.Depth+" colors",
		)
		if fb := palette.Fallback(); fb != "" {
			heading += "\n" + pr.Warning.Sprint(fb)
		}

		sample := pr.Clone()
		sample.SetTheme(palette)
		body, perr := themebrowse.Preview(sample)
		if perr != nil {
			return heading + "\n\n" + pr.Error.Sprint(perr.Error())
		}
		return heading + "\n\n" + body
	}

	chosen, err := themebrowse.Run(cmd.Context(), ru.Stdin, ru.Stdout,
		themebrowse.Config{Items: items, Preview: preview, Pr: pr})
	if err != nil || chosen == "" {
		return err
	}
	return setTheme(cmd, chosen)
}

// browseInfo describes a theme for the browser's list: the backgrounds it
// covers, and the colors it needs.
func browseInfo(info output.ThemeInfo) string {
	colors := info.MinDepth
	if colors == "" || colors == "16" {
		colors = "any"
	}
	return padRight(info.Coverage, len("dark only")) + "  " + colors
}

func padRight(s string, n int) string {
	for len(s) < n {
		s += " "
	}
	return s
}
