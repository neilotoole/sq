package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/themebrowse"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

func newConfigThemeBrowseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "browse",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		Short:             "Browse color themes",
		Long: `Browse the color themes, with a preview of sq's output in each one. Move
with the arrow keys (or j and k; g and G for the first and last theme).
Press enter to use the highlighted theme, the same as "sq config theme set",
or q to quit without changing anything.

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
	type entry struct {
		th   *theme.Theme
		item themebrowse.Item
		info output.ThemeInfo
	}
	var list []entry
	for _, e := range entries {
		if e.Flag != "" {
			// Not a theme, such as a file with an invalid name.
			continue
		}
		info, th := themeInfo(loader, e, active)
		it := themebrowse.Item{Name: info.Name, Title: info.Title, Active: info.Active, User: !info.Builtin}
		if th == nil {
			it.Unusable = "broken"
		}
		list = append(list, entry{th: th, info: info, item: it})
	}
	// Built-in themes first, then user themes; each group stays in name
	// order.
	slices.SortStableFunc(list, func(a, b entry) int {
		switch {
		case a.info.Builtin == b.info.Builtin:
			return 0
		case a.info.Builtin:
			return -1
		default:
			return 1
		}
	})
	items := make([]themebrowse.Item, len(list))
	for i := range list {
		items[i] = list[i].item
	}

	detectBackgroundNow(ru, o)

	// The terminal's own background, as used by a theme with separate dark
	// and light colors.
	term, termBg, _ := themeTerminal(ru, o, theme.Default(), nil)
	status := "Terminal: " + term.Background + " background, " + term.Depth + " colors"

	pr := ru.Writers.PrOut
	home, _ := os.UserHomeDir()
	preview := func(i int) string {
		th, info := list[i].th, list[i].info
		_, bg, depth := themeTerminal(ru, o, th, nil)
		palette := theme.NewPalette(th, bg, depth)

		var lines []string
		if info.Description != "" {
			lines = append(lines, info.Description)
		}
		label := func(l, v string) {
			lines = append(lines, pr.Label.Sprint(fmt.Sprintf("%-13s", l+":"))+v)
		}
		source := pr.Muted.Sprint("built-in")
		if !info.Builtin {
			path := info.Path
			if home != "" && strings.HasPrefix(path, home+string(os.PathSeparator)) {
				path = "~" + path[len(home):]
			}
			source = pr.Location.Sprint(path)
			if info.Shadows {
				source += pr.Muted.Sprint(" (replaces the built-in " + info.Name + ")")
			}
		}
		label("Source", source)
		label("Dark/light", tablew.DescribeCoverage(pr, info.Coverage))
		label("Colors", tablew.DepthText(pr, info.MinDepth, info.FullDepth))
		if info.URL != "" {
			label("URL", pr.Location.Sprint(info.URL))
		}
		if bg != termBg {
			lines = append(lines, pr.Warning.Sprint("Shown with its "+bg.String()+
				" colors: it has none for "+termBg.String()+" backgrounds."))
		}
		if fb := palette.Fallback(); fb != "" {
			lines = append(lines, pr.Warning.Sprint(fb))
		}
		// A notch below the pane headers: bold, without the header color.
		examples := "EXAMPLES"
		if !pr.IsMonochrome() {
			examples = colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrBold}).Sprint(examples)
		}
		lines = append(lines, "", "", examples, "")

		sample := pr.Clone()
		sample.SetTheme(palette)
		body, perr := themebrowse.Preview(sample, pr)
		if perr != nil {
			body = pr.Error.Sprint(perr.Error())
		}
		return strings.Join(lines, "\n") + "\n" + body
	}

	chosen, err := themebrowse.Run(cmd.Context(), ru.Stdin, ru.Stdout,
		themebrowse.Config{Items: items, Preview: preview, Pr: pr, Status: status})
	if err != nil || chosen == "" {
		return err
	}
	return setTheme(cmd, chosen)
}

// detectBackgroundNow asks the terminal for its background, if startup
// didn't (it doesn't when the active theme has colors for one background
// only), and saves the answer in ru for themeTerminal to reuse. The theme
// browser calls it before it starts: a query while the browser is reading
// keys would race it for the terminal's input.
func detectBackgroundNow(ru *run.Run, o options.Options) {
	if ru.ThemeBackground != nil && isDetected(ru.ThemeBackground.Method) {
		return
	}
	outColor, _ := themeColorStreams(ru, o)
	if _, detect := themeBackground(ru, o, theme.Default(), outColor); isDetected(detect.Method) {
		ru.ThemeBackground = &detect
	}
}
