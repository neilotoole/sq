package cli

import (
	"strings"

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
		infos  []output.ThemeInfo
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
		}
		items = append(items, it)
		infos = append(infos, info)
		themes = append(themes, th)
	}

	// The terminal's own background, as used for a theme that has colors for
	// both backgrounds.
	term, termBg, _ := themeTerminal(ru, o, theme.Default(), nil)
	status := "Terminal: " + term.Background + " background, " + term.Depth + " colors"

	pr := ru.Writers.PrOut
	preview := func(i int) string {
		th, info := themes[i], infos[i]
		_, bg, depth := themeTerminal(ru, o, th, nil)
		palette := theme.NewPalette(th, bg, depth)

		lines := []string{pr.Name.Sprint(th.Name())}
		if info.Description != "" {
			lines = append(lines, pr.Muted.Sprint(info.Description))
		}
		lines = append(lines, pr.Muted.Sprint(coverageSentence(info.Coverage)+" "+
			depthSentence(info.MinDepth, info.FullDepth)))
		if bg != termBg {
			lines = append(lines, pr.Warning.Sprint("Shown with its "+bg.String()+
				" colors: it has none for "+termBg.String()+" backgrounds."))
		}
		if fb := palette.Fallback(); fb != "" {
			lines = append(lines, pr.Warning.Sprint(fb))
		}
		heading := strings.Join(lines, "\n")

		sample := pr.Clone()
		sample.SetTheme(palette)
		body, perr := themebrowse.Preview(sample)
		if perr != nil {
			return heading + "\n\n" + pr.Error.Sprint(perr.Error())
		}
		return heading + "\n\n" + body
	}

	chosen, err := themebrowse.Run(cmd.Context(), ru.Stdin, ru.Stdout,
		themebrowse.Config{Items: items, Preview: preview, Pr: pr, Status: status})
	if err != nil || chosen == "" {
		return err
	}
	return setTheme(cmd, chosen)
}

// coverageSentence describes a theme's coverage of dark and light
// backgrounds, such as "Separate colors for dark and light backgrounds.".
func coverageSentence(coverage string) string {
	switch theme.Coverage(coverage) {
	case theme.CoverageBoth:
		return "Separate colors for dark and light backgrounds."
	case theme.CoverageDarkOnly:
		return "Colors for dark backgrounds only."
	case theme.CoverageLightOnly:
		return "Colors for light backgrounds only."
	case theme.CoverageAny:
		return "The same colors on any background."
	default:
		return ""
	}
}

// depthSentence describes the color depth a theme needs, such as "Needs 256
// colors; truecolor for full fidelity.".
func depthSentence(minDepth, full string) string {
	switch {
	case minDepth == "" || minDepth == "16":
		return "Works with 16 colors."
	case full != "" && full != minDepth:
		return "Needs " + minDepth + " colors; " + full + " for full fidelity."
	default:
		return "Needs " + minDepth + " colors."
	}
}
