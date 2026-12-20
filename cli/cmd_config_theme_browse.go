package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/output"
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
theme's colors for the other background, use "sq config theme show THEME
--background light" (or dark); a theme with colors for one background only
always shows those.

The command needs a terminal, and color output.`,
		RunE: execConfigThemeBrowse,
		Example: `  # Browse the themes
  $ sq config theme browse`,
	}
	return cmd
}

// The theme browser's terminal check, and the browser itself. Tests replace
// them, since go test has no terminal.
var (
	browseIsTerminal = termz.IsTerminal
	browseRun        = themebrowse.Run
)

func execConfigThemeBrowse(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())
	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}

	switch {
	case !browseIsTerminal(ru.Stdout):
		return errz.New("theme browser: stdout isn't a terminal")
	case ru.Stdin == nil || !browseIsTerminal(ru.Stdin):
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
		it := themebrowse.Item{
			Name: info.Name, Title: info.Title, Description: info.Description,
			Active: info.Active, User: !info.Builtin,
		}
		if th == nil {
			// The header row names the theme, so the problem needn't.
			it.Unusable = "broken"
			it.Problem = strings.TrimPrefix(info.Broken, "theme "+info.Name+": ")
		}
		list = append(list, entry{th: th, info: info, item: it})
	}
	slices.SortStableFunc(list, func(a, b entry) int { return compareThemes(a.info, b.info) })
	items := make([]themebrowse.Item, len(list))
	for i := range list {
		items[i] = list[i].item
	}

	detectBackgroundNow(ru, o)

	// The terminal's own background, as used by a theme with separate dark
	// and light colors.
	term, termBg, _ := themeTerminal(ru, o, theme.Default(), nil)
	status := "Terminal: " + term.Background + " background, " + term.Colors()

	pr := ru.Writers.PrOut
	home, _ := os.UserHomeDir()
	preview := func(i int) string {
		th, info := list[i].th, list[i].info
		var lines []string
		// Labels are muted and bold; values are quieter: muted, or for
		// numbers, paths and URLs their own styles, quieted.
		key := themebrowse.Restyle(pr, pr.Muted, colorz.AttrBold, 0)
		quiet := func(st *colorz.Style) func(string) string {
			return themebrowse.Quiet(pr, st)
		}
		value := quiet(pr.Muted)
		label := func(l, v string) {
			lines = append(lines, key(fmt.Sprintf("%-11s", l+":"))+"  "+v)
		}
		source := value("built-in")
		if !info.Builtin {
			path := info.Path
			if home != "" && strings.HasPrefix(path, home+string(os.PathSeparator)) {
				path = "~" + path[len(home):]
			}
			source = quiet(pr.Location)(path)
			if info.Shadows {
				source += value(" (replaces the built-in)")
			}
		}
		label("Source", source)
		if th == nil {
			// A broken theme: the browser shows the problem above this.
			return strings.Join(lines, "\n")
		}

		_, bg, depth := themeTerminal(ru, o, th, nil)
		palette := theme.NewPalette(th, bg, depth)
		label("Dark/light", value(theme.Coverage(info.Coverage).Describe()))
		label("Colors", browseDepth(info.MinDepth, info.FullDepth, quiet(pr.Number), value))
		if info.URL != "" {
			// A link, so no underline, even if the location style has one:
			// terminals underline links on hover.
			url := themebrowse.Restyle(pr, pr.Location, themebrowse.Deemphasis(pr),
				colorz.AttrBold|colorz.AttrUnderline)(info.URL)
			if !pr.IsMonochrome() {
				url = colorz.Hyperlink(info.URL, url)
			}
			label("URL", url)
		}
		if bg != termBg {
			lines = append(lines, pr.Warning.Sprint("Shown with its "+bg.String()+
				" colors: it has none for "+termBg.String()+" backgrounds."))
		}
		if fb := palette.Fallback(); fb != "" {
			lines = append(lines, pr.Warning.Sprint(fb))
		}
		lines = append(lines, "", "", themebrowse.Subheading(pr, "EXAMPLES"), "")

		sample := pr.Clone()
		sample.SetTheme(palette)
		body, perr := themebrowse.Preview(sample)
		if perr != nil {
			body = pr.Error.Sprint(perr.Error())
		}
		return strings.Join(lines, "\n") + "\n" + body
	}

	chosen, err := browseRun(cmd.Context(), ru.Stdin, ru.Stdout,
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
	_, detect := themeBackground(ru, o, theme.Default(), outColor)
	warnBackgroundTimeout(ru, detect)
	if isDetected(detect.Method) {
		ru.ThemeBackground = &detect
	}
}

// browseDepth describes the colors a theme needs, such as "256 (truecolor
// for full fidelity)", printing the numbers with num and the rest with text.
func browseDepth(minDepth, full string, num, text func(string) string) string {
	switch {
	case minDepth == "" || minDepth == "16":
		return num("16") + text(" (the terminal's own palette)")
	case full != "" && full != minDepth:
		return num(minDepth) + text(" (") + num(full) + text(" for full fidelity)")
	default:
		return num(minDepth)
	}
}
