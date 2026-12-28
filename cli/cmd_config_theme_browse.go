package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/neilotoole/shelleditor"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/themebrowse"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/stringz"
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
or q to quit without choosing one. If you have no themes of your own, press
c on "none yet" to create one, personal.yml, from the example shown.

On a theme of your own, press e to open its file in your editor, from
$SQ_EDITOR or $EDITOR. Without either envar set, there's no e key. The
preview updates when the editor exits. You can also edit the file in another
window: the preview updates each time you save it.

Press d to delete a theme of your own; you're asked to confirm. If the
theme is in use, sq goes back to the default theme.

The preview uses the terminal's mode (dark or light) and color depth. Press
m to preview the themes' colors for the other mode, or use --mode to start
with them. The terminal's background stays the same, so some of those colors
can be hard to read. A theme with one mode only always shows that one.

The command needs a terminal, and color output.`,
		RunE: execConfigThemeBrowse,
		Example: `  # Browse the themes
  $ sq config theme browse

  # Start with the themes' light mode colors
  $ sq config theme browse --mode light`,
	}
	cmd.Flags().String(flag.ThemeMode, "", flag.ThemeBrowseModeUsage)
	setFlagSupportedValues(cmd, flag.ThemeMode, themeModeDark, themeModeLight)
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

	startMode, err := themeModeFlag(cmd)
	if err != nil {
		return err
	}
	if err = checkBrowseTerminal(ru); err != nil {
		return err
	}

	detectBackgroundNow(ru, o)

	// The terminal's own background, as used by a theme with separate dark
	// and light colors.
	_, termBg, depth := themeTerminal(ru, o, theme.Default(), nil)
	if startMode == nil {
		startMode = &termBg
	}
	// The background of notices, and of the example theme when there are no
	// user themes.
	var termColor colorz.Color
	if ru.ThemeBackground != nil {
		termColor = ru.ThemeBackground.Color
	}
	shade := browse.SoftShade(termColor, termBg, depth)

	pr := ru.Writers.PrOut
	home, _ := os.UserHomeDir()
	// The editor for the e key, if the user has set one.
	editor := themeEditor()
	env := browseEnv{ru: ru, o: o, pr: pr, home: home, termBg: termBg, canEdit: editor != nil}
	// The theme in use, for the example of a theme of your own. It's the
	// theme requested, even if the terminal has too few colors to show it.
	inUse := theme.DefaultName
	if ru.Theme != nil && ru.Theme.Requested() != nil {
		inUse = ru.Theme.Requested().Name()
	}
	// ownExample is the example theme of your own, shown when there are no
	// user themes and created by the c key. It's made again on each load:
	// the theme it extends must still load.
	var ownExample string
	// load reads the themes and builds the browser's items and their
	// previews: at the start, and again when a theme file changes.
	load := func() ([]themebrowse.Item, themebrowse.PreviewFunc, error) {
		loader := newThemeLoader(ru)
		active := activeTheme(cmd, loader)
		ownExample = ownThemeExample(ownThemeBase(loader, inUse))
		entries, lerr := loader.List()
		if lerr != nil {
			return nil, nil, lerr
		}

		var list []browseTheme
		for _, e := range entries {
			if e.Flag != "" {
				// Not a theme, such as a file with an invalid name.
				continue
			}
			info, th, loadErr := themeInfo(loader, e, active)
			it := themebrowse.Item{
				Name: info.Name, Title: info.Title, Description: info.Description,
				Active: info.Active, User: !info.Builtin,
			}
			if !info.Builtin {
				it.EditPath, it.DeletePath = info.Path, info.Path
			}
			if th == nil {
				// The header row names the theme, so the problem needn't.
				it.Unusable = "broken"
				it.Problem = strings.TrimPrefix(info.Broken, "theme "+info.Name+": ")
				// The e key opens the file with the problem, which can be
				// a theme this one extends: the file the pane shows.
				_, _, _, it.EditPath = brokenTheme(info.Name, info.Path, loadErr)
			}
			list = append(list, browseTheme{th: th, err: loadErr, info: info, item: it})
		}
		slices.SortStableFunc(list, func(a, b browseTheme) int { return compareThemes(a.info, b.info) })
		items := make([]themebrowse.Item, len(list))
		loaded := make([]*theme.Theme, len(list))
		for i := range list {
			items[i] = list[i].item
			loaded[i] = list[i].th
		}
		setDeleteNotes(pr, items, loaded, OptTheme.Get(ru.Config.Options))

		return items, env.previewFunc(list), nil
	}
	dir := themesDir(ru)
	loadedState := themeFilesState(dir)
	items, preview, err := load()
	if err != nil {
		return err
	}
	reload := func() ([]themebrowse.Item, themebrowse.PreviewFunc, error) {
		rereadConfig(cmd.Context())
		newItems, newPreview, loadErr := load()
		return newItems, newPreview, withoutPath(loadErr, dir)
	}
	cfg := themebrowse.Config{
		Items: items, Preview: preview, Mode: *startMode, Reload: reload, Pr: pr, Editor: editor,
		NoticeShade:  shade,
		NoUserThemes: noUserThemes(),
		NoUserThemesBody: func(width int) string {
			var shown string
			if dir != "" {
				shown = tildePath(home, dir)
			}
			return noUserThemesBody(pr, shade, shown, ownExample, dir != "", editor != nil, width)
		},
	}
	if dir != "" {
		cfg.State, cfg.LoadedState = func() string { return themeFilesState(dir) }, loadedState
		cfg.Delete = func(it themebrowse.Item) (string, error) {
			result, delErr := deleteTheme(cmd.Context(), pr, it.Name, it.DeletePath)
			return result, withoutPath(delErr, it.DeletePath)
		}
		cfg.Create = func() (name, path string, err error) {
			path, err = createOwnTheme(dir, ownExample)
			if err != nil {
				return "", "", withoutPath(err, dir, filepath.Join(dir, ownThemeName+theme.Ext))
			}
			return ownThemeName, path, nil
		}
	}

	chosen, err := browseRun(cmd.Context(), ru.Stdin, ru.Stdout, cfg)
	if err != nil || chosen == "" {
		return err
	}
	return setTheme(cmd, chosen)
}

// checkBrowseTerminal returns an error if the theme browser can't run: it
// needs a terminal, and color output.
func checkBrowseTerminal(ru *run.Run) error {
	switch {
	case !browseIsTerminal(ru.Stdout):
		return errz.New("theme browser: stdout isn't a terminal")
	case ru.Stdin == nil || !browseIsTerminal(ru.Stdin):
		return errz.New("theme browser: stdin isn't a terminal")
	case ru.Writers.PrOut.IsMonochrome():
		return errz.New("theme browser: color output is off")
	}
	return nil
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

// ownThemeURL is the docs section on writing a theme of your own, and
// ownThemeText is the text shown for its link: the page's URL, which fits
// beside its label at 80 columns.
const (
	ownThemeURL  = "https://sq.io/docs/config/themes/#customizing-a-theme"
	ownThemeText = "https://sq.io/docs/config/themes"
)

// themeEditor returns a function that opens a file in the user's editor,
// as "sq config edit" finds it ($SQ_EDITOR, then $EDITOR), for the theme
// browser's e key. It returns nil if neither is set (or both are blank):
// unlike "sq config edit", the browser doesn't fall back to a default
// editor such as vi, which the user might not know how to use.
func themeEditor() func(path string) error {
	if !slices.ContainsFunc(editorEnvs, func(env string) bool { return strings.TrimSpace(os.Getenv(env)) != "" }) {
		return nil
	}
	ed := shelleditor.NewDefaultEditor(editorEnvs...)
	return func(path string) error {
		return errz.Err(ed.Launch(path))
	}
}

// themeFilesState returns a string that changes when the theme files in dir,
// the user themes dir, do. It has each file's name, size and time modified;
// a symlink's are its target's. Hidden files, such as an editor's swap
// files, and files without a theme file extension don't count. If dir
// doesn't exist, it returns the empty string.
func themeFilesState(dir string) string {
	if dir == "" {
		return ""
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		return err.Error()
	}
	var sb strings.Builder
	for _, e := range ents {
		name := e.Name()
		if ext := filepath.Ext(name); strings.HasPrefix(name, ".") || (ext != theme.Ext && ext != theme.AltExt) {
			continue
		}
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			fmt.Fprintf(&sb, "%q %v\n", name, err)
			continue
		}
		fmt.Fprintf(&sb, "%q %d %d %s\n", name, fi.Size(), fi.ModTime().UnixNano(), fi.Mode())
	}
	return sb.String()
}

// setDeleteNotes sets DeleteNote for each of items that can be deleted.
// loaded is the items' themes, nil for a broken one, and inUse is the theme
// that the config names.
func setDeleteNotes(pr *output.Printing, items []themebrowse.Item, loaded []*theme.Theme, inUse string) {
	for i := range items {
		path := items[i].DeletePath
		if path == "" {
			continue
		}
		var extendedBy []string
		for j, th := range loaded {
			if j != i && th != nil &&
				slices.ContainsFunc(th.Chain(), func(f *theme.File) bool { return f.Path == path }) {
				extendedBy = append(extendedBy, items[j].Name)
			}
		}
		name := items[i].Name
		items[i].DeleteNote = deleteThemeNote(pr, themeReplacement(pr, name, path), name == inUse, extendedBy)
	}
}

// themeReplacement returns what takes the place of user theme name if its
// file, at path, is deleted: a .yaml file of the same name, or a built-in
// theme. It returns the empty string if nothing does. The file's or theme's
// name is styled for the theme browser's notice.
func themeReplacement(pr *output.Printing, name, path string) string {
	if base, ok := strings.CutSuffix(path, theme.Ext); ok {
		if fi, err := os.Stat(base + theme.AltExt); err == nil && fi.Mode().IsRegular() {
			return pr.Location.Sprint(stringz.Printable(filepath.Base(base) + theme.AltExt))
		}
	}
	if slices.Contains(theme.NewLoader("").Names(), name) {
		return "the built-in " + pr.Name.Sprint(name)
	}
	return ""
}

// deleteThemeNote returns what the theme browser says when it asks whether
// to delete a theme, or the empty string if deleting it affects nothing
// else. replacement is from themeReplacement: with one, the theme's name
// still works. inUse is true if the config names the theme, and extendedBy
// is the themes that extend it. The note is short because the question is
// one row, which is cut if it doesn't fit. The names of themes in it are styled
// as in the browser's list.
func deleteThemeNote(pr *output.Printing, replacement string, inUse bool, extendedBy []string) string {
	if replacement != "" {
		return "It will be replaced by " + replacement + "."
	}
	var notes []string
	if inUse {
		notes = append(notes, "In use (switches to "+pr.Name.Sprint(theme.DefaultName)+").")
	}
	switch len(extendedBy) {
	case 0:
	case 1:
		notes = append(notes, "Breaks "+pr.Name.Sprint(extendedBy[0])+".")
	default:
		notes = append(notes, fmt.Sprintf("Breaks %d themes.", len(extendedBy)))
	}
	return strings.Join(notes, " ")
}

// activeTheme returns the theme to mark as active in the theme browser: the
// one named by --theme if it still exists, or else by the config.
func activeTheme(cmd *cobra.Command, loader *theme.Loader) string {
	if name := OptTheme.Flag().Name; cmdFlagChanged(cmd, name) {
		if v := cmd.Flag(name).Value.String(); slices.Contains(loader.Names(), v) {
			return v
		}
	}
	return OptTheme.Get(run.FromContext(cmd.Context()).Config.Options)
}

// rereadConfig updates the run's config from disk, because other commands can
// change it while the theme browser is open. If it can't be read, the run
// keeps the config it has.
func rereadConfig(ctx context.Context) {
	ru := run.FromContext(ctx)
	if !ru.ConfigStore.Exists() {
		return
	}
	cfg, err := ru.ConfigStore.Load(ctx)
	if err != nil {
		lg.FromContext(ctx).Warn("Theme browser: failed to read config again", lga.Err, err)
		return
	}
	ru.Config = cfg
}

// deleteThemeLockTimeout is the longest that deleteTheme waits for the
// config lock. The theme browser doesn't respond to keys meanwhile.
const deleteThemeLockTimeout = time.Second

// deleteTheme deletes user theme name, the file at path. If the config names
// the theme, and nothing takes its place, the theme option is reset to the
// default. It returns what else changed, styled with pr for the theme browser's
// notice, or the empty string. If path is a symlink, only the link is deleted.
func deleteTheme(ctx context.Context, pr *output.Printing, name, path string) (result string, err error) {
	ru := run.FromContext(ctx)

	// The browser has the terminal, so there's no progress bar for the lock.
	timeout := min(config.OptConfigLockTimeout.Get(options.FromContext(ctx)), deleteThemeLockTimeout)
	lockCtx := progress.NewContext(ctx, nil)
	lockCtx = options.NewContext(lockCtx, options.Merge(options.FromContext(ctx),
		options.Options{config.OptConfigLockTimeout.Key(): timeout}))
	unlock, err := lockReloadConfigContext(lockCtx)
	if err != nil {
		return "", err
	}
	defer unlock()

	log := lg.FromContext(ctx)
	replacement := themeReplacement(pr, name, path)
	reset := replacement == "" && OptTheme.Get(ru.Config.Options) == name

	// Save the config first: that can be undone, but deleting the file can't.
	// A failed save can clear the config's options, so keep a copy.
	oldOptions := ru.Config.Options.Clone()
	if reset {
		delete(ru.Config.Options, OptTheme.Key())
		if err = ru.ConfigStore.Save(ctx, ru.Config); err != nil {
			ru.Config.Options = oldOptions
			return "", errz.Wrap(err, "reset theme option")
		}
		log.Info("Reset base config value", lga.Key, OptTheme.Key())
	}
	if err = os.Remove(path); err != nil {
		err = errz.Err(err)
		if reset {
			ru.Config.Options = oldOptions
			if saveErr := ru.ConfigStore.Save(ctx, ru.Config); saveErr != nil {
				err = errz.Combine(err, errz.Wrap(saveErr, "restore theme option"))
			}
		}
		return "", err
	}
	log.Info("Deleted theme", "theme", name, lga.Path, path)

	switch {
	case replacement != "":
		return "replaced by " + replacement, nil
	case reset:
		return "now using " + pr.Name.Sprint(theme.DefaultName), nil
	default:
		return "", nil
	}
}

// withoutPath returns err, but if it's about a file at one of paths, without that
// path: "permission denied", for example, instead of
// "remove /home/alice/.config/sq/themes/mine.yml: permission denied". The theme
// browser shows an error on one row, where a path can leave no room for the
// reason. The result has err's text only: it doesn't wrap err.
func withoutPath(err error, paths ...string) error {
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) || !slices.Contains(paths, pathErr.Path) {
		return err
	}
	return errz.New(strings.Replace(err.Error(), pathErr.Error(), pathErr.Err.Error(), 1))
}

// ownThemeName is the name of the theme the browser's c key creates, from
// ownThemeExample.
const ownThemeName = "personal"

// createOwnTheme creates the user theme ownThemeName in dir, the user
// themes dir, creating dir if need be, with the contents example. It
// returns the file's path. It doesn't replace a file that exists, with
// either theme file extension, and it doesn't leave a partial file behind.
func createOwnTheme(dir, example string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errz.Err(err)
	}
	for _, ext := range []string{theme.Ext, theme.AltExt} {
		if _, err := os.Lstat(filepath.Join(dir, ownThemeName+ext)); err == nil {
			return "", errz.Errorf("%s already exists", ownThemeName+ext)
		}
	}
	path := filepath.Join(dir, ownThemeName+theme.Ext)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, ioz.RWPerms)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", errz.Errorf("%s already exists", filepath.Base(path))
		}
		return "", errz.Err(err)
	}
	_, err = f.WriteString(example)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", errz.Err(err)
	}
	return path, nil
}

// ownThemeBase returns the theme for the example of a theme of your own to
// extend, and the modes its example changes: the theme in use, inUse, if
// it loads, else the default; and that theme's mode if it has one only,
// else both.
func ownThemeBase(loader *theme.Loader, inUse string) (string, []theme.Background) {
	name := inUse
	th, err := loader.Load(name)
	if err != nil {
		name, th = theme.DefaultName, theme.Default()
	}
	if pinned, ok := th.Pinned(); ok {
		return name, []theme.Background{pinned}
	}
	return name, []theme.Background{theme.Dark, theme.Light}
}

// ownThemeExample returns the example theme of your own: sq.io's example,
// but extending theme extends, the theme in use, since a first theme of
// your own most likely changes that one. It changes the header in a section
// for each of modes: both, so that the theme has separate dark and light
// colors, or for a theme with one mode only, that mode, so that the new
// theme keeps it. (A section for one mode only, extending default, would
// pin the new theme to that mode, since default's styles don't count toward
// a theme's modes. Extending a theme with both modes, the new theme would
// keep both, but a section for each is still the clearer example.) No
// built-in theme's header looks like either, so the header is a change
// whichever theme it extends: yellow in dark mode, and in light mode, where yellow
// reads poorly, the terminal's own text color, underlined. Both are
// terminal colors, as on the rest of the page.
func ownThemeExample(extends string, modes []theme.Background) string {
	description := "Yellow headers; underlined in light mode."
	if len(modes) == 1 {
		description = "Yellow headers."
		if modes[0] == theme.Light {
			description = "Bold underlined headers."
		}
	}
	var sb strings.Builder
	sb.WriteString(config.SchemaDirectivePrefix + "https://sq.io/jsonschema/latest/theme.schema.json\n")
	sb.WriteString("title: Personal\ndescription: " + description + "\nextends: " + extends + "\n")
	for _, mode := range modes {
		if mode == theme.Light {
			sb.WriteString("light:\n  styles:\n    header: { fg: default, attrs: [bold, underline] }\n")
			continue
		}
		sb.WriteString("dark:\n  styles:\n    header: { fg: yellow, attrs: [bold] }\n")
	}
	return sb.String()
}

// noUserThemes returns the item listed in the browser when there are no
// user themes. Its pane's body, noUserThemesBody, says how to create one.
func noUserThemes() themebrowse.Item {
	return themebrowse.Item{
		Name:        "none yet",
		Title:       "Your own themes",
		Description: "Create your own themes by adding YAML files to sq's themes directory.",
	}
}

// browseTheme is a theme listed in the theme browser. For a broken theme, th
// is nil, and err is the error loading it.
type browseTheme struct {
	th   *theme.Theme
	err  error
	item themebrowse.Item
	info output.ThemeInfo
}

// browseEnv is what the theme browser's previews need from the run: the
// options, the styles for the browser's own text, the user's home dir (for
// shortening paths), the terminal's background, and whether the user has set
// an editor.
type browseEnv struct {
	ru      *run.Run
	o       options.Options
	pr      *output.Printing
	home    string
	termBg  theme.Background
	canEdit bool
}

// previewFunc returns the function that builds the theme browser's preview of
// each theme in list: its details and examples, or if it's broken, what's wrong
// and how to fix it.
//
// The details are padded to the lines they take in dark or light mode,
// whichever is more, so that the examples below them stay on the same row when
// the m key switches the mode. A built-in theme's are padded to the most that
// any built-in theme's take, so that its examples are also on the same row as
// those of the other built-in themes.
func (e browseEnv) previewFunc(list []browseTheme) themebrowse.PreviewFunc {
	bothModes := func(t browseTheme, width int) int {
		dark, _ := e.details(t.info, t.th, width, theme.Dark)
		light, _ := e.details(t.info, t.th, width, theme.Light)
		return max(len(dark), len(light))
	}
	mostBuiltin := map[int]int{} // By width.
	height := func(t browseTheme, width int) int {
		if !t.info.Builtin {
			return bothModes(t, width)
		}
		n, ok := mostBuiltin[width]
		if !ok {
			for _, other := range list {
				if other.th != nil && other.info.Builtin {
					n = max(n, bothModes(other, width))
				}
			}
			mostBuiltin[width] = n
		}
		return n
	}

	return func(i, width int, mode theme.Background) string {
		t := list[i]
		if t.th == nil {
			return brokenThemePane(e.pr, t.info, t.err, e.home, e.canEdit, width)
		}
		lines, palette := e.details(t.info, t.th, width, mode)
		for range height(t, width) - len(lines) {
			lines = append(lines, "")
		}
		return strings.Join(append(lines, "", "", e.examples(palette, mode)), "\n")
	}
}

// examples returns the theme browser's examples in palette's colors, under
// their heading. mode is the mode to show. Beside the heading, a note says if
// the theme doesn't have that mode, if it looks the same as the terminal's own
// mode, or if its colors are for a different background than the terminal's.
func (e browseEnv) examples(palette *theme.Palette, mode theme.Background) string {
	render := func(p *theme.Palette) string {
		sample := e.pr.Clone()
		sample.SetTheme(p)
		text, err := themebrowse.Preview(sample)
		if err != nil {
			return e.pr.Error.Sprint(err.Error())
		}
		return text
	}
	text := render(palette)

	var note string
	// The theme that the colors are from: default, if the terminal has too few
	// colors for the requested theme's own.
	_, pinned := palette.Theme().Pinned()
	switch {
	case palette.Background() != mode:
		note = "The theme has no " + mode.String() + " mode"
	case mode == e.termBg:
		// It looks as it would in this terminal: there's nothing to say.
	case !pinned && text == render(theme.NewPalette(palette.Requested(), e.termBg, palette.Depth())):
		note = "The same in " + mode.String() + " mode"
	case palette.Fallback() != "":
		// Default's colors aren't for one background, and the details above
		// say that it's used here.
	default:
		note = "Showing " + mode.String() + " colors on a " + e.termBg.String() + " background"
	}
	heading := browse.Subheading(e.pr, "EXAMPLES")
	if note != "" {
		heading += "  " + e.pr.Hint.Sprint(note)
	}
	return heading + "\n\n" + text
}

// details returns the theme browser's detail lines for usable theme th,
// described by info, for a pane width columns wide, and the theme resolved
// for mode.
func (e browseEnv) details(info output.ThemeInfo, th *theme.Theme, width int, mode theme.Background,
) ([]string, *theme.Palette) {
	ru, o, pr, home := e.ru, e.o, e.pr, e.home
	// Labels are muted and bold; values are quieter: muted, or for numbers,
	// paths and URLs their own styles, quieted.
	key := browse.Restyle(pr, pr.Muted, colorz.AttrBold, 0)
	quiet := func(st *colorz.Style) func(string) string {
		return browse.Quiet(pr, st)
	}
	value := quiet(pr.Muted)
	var lines []string
	label := func(l, v string) {
		lines = append(lines, detailLabel(key, l)+v)
	}
	// text labels a plain text value, wrapped to the pane rather than cut,
	// with its later lines lined up under its first.
	text := func(l, v string) {
		if width-detailIndent < minWrapWidth {
			label(l, value(v))
			return
		}
		for i, line := range strings.Split(ansi.Wrap(v, width-detailIndent, ""), "\n") {
			if i == 0 {
				label(l, value(line))
				continue
			}
			lines = append(lines, strings.Repeat(" ", detailIndent)+value(line))
		}
	}
	if info.Builtin {
		label("Source", value("built-in"))
	} else {
		// The path is wrapped, not cut: it's how to find the file.
		var suffix string
		if info.Shadows {
			suffix = " (replaces the built-in)"
		}
		lines = append(lines, detailPath(key, "Source", tildePath(home, info.Path),
			quiet(pr.Location), suffix, value, width)...)
	}

	_, bg, depth := themeTerminal(ru, o, th, &mode)
	palette := theme.NewPalette(th, bg, depth)
	shownMin, shownFull := theme.RequirementsFor(th, bg)
	info.ShownMinDepth, info.ShownFullDepth = shownMin.String(), shownFull.String()
	text("Dark/light", theme.Coverage(info.Coverage).Describe())
	text("Colors", info.Colors(depth.String()))
	if info.URL != "" {
		// A link, so no underline, even if the location style has one:
		// terminals underline links on hover. The URL is from the theme
		// file, so it's shown only as visible characters.
		target := stringz.Printable(info.URL)
		url := browse.Restyle(pr, pr.Location, browse.Deemphasis(pr),
			colorz.AttrBold|colorz.AttrUnderline)(target)
		if !pr.IsMonochrome() {
			url = colorz.Hyperlink(target, url)
		}
		label("URL", url)
	}
	return lines, palette
}

// minWrapWidth is the fewest columns a detail value is wrapped to, beside
// its label: in a narrower pane, the value is cut instead.
const minWrapWidth = 8

// detailIndent is the column at which the values of the theme browser's
// detail lines start: an 11-column label, then two spaces.
const detailIndent = 13

// detailLabel returns label, such as "Source", styled by key and padded to
// detailIndent.
func detailLabel(key func(string) string, label string) string {
	return key(fmt.Sprintf("%-11s", label+":")) + "  "
}

// detailPath returns the detail lines for path, labeled with label styled
// by key: the path, styled by style, is wrapped to fit width so that it's
// shown in full, followed by suffix, if any, styled by suffixStyle. If the
// pane is too narrow for the path beside the label, the path goes on the
// lines below it.
func detailPath(key func(string) string, label, path string, style func(string) string,
	suffix string, suffixStyle func(string) string, width int,
) []string {
	const minPathWidth = 8
	indent, lead := detailIndent, detailLabel(key, label)
	var lines []string
	if width-detailIndent < minPathWidth {
		lines = append(lines, strings.TrimRight(lead, " "))
		indent, lead = 0, ""
	}
	pieces := browse.WrapPath(path, width-indent)
	for i, p := range pieces {
		if i > 0 || lead == "" {
			lead = strings.Repeat(" ", indent)
		}
		lines = append(lines, lead+style(p))
	}
	if suffix != "" {
		last := len(lines) - 1
		if indent+ansi.StringWidth(pieces[len(pieces)-1])+ansi.StringWidth(suffix) <= width {
			lines[last] += suffixStyle(suffix)
		} else {
			lines = append(lines, strings.Repeat(" ", indent)+suffixStyle(strings.TrimPrefix(suffix, " ")))
		}
	}
	return lines
}

// brokenTheme describes why theme name can't be used, from err, the error
// loading it: a headline, what to fix, the error's detail without the
// theme name the pane's title already shows, and the path of the file with
// the problem, which can be a theme it extends. path is the theme's own
// file.
func brokenTheme(name, path string, err error) (headline, fix, detail, problemPath string) {
	const cant = "This theme can't be used: "
	parentBroken := func(parent string) string {
		return cant + "the theme it extends, " + parent + ", is broken."
	}
	var (
		readErr   *theme.ReadError
		brokenErr *theme.BrokenError
		extErr    *theme.ExtendsError
		cycleErr  *theme.CycleError
	)
	switch {
	case errors.As(err, &readErr):
		if readErr.Path == path {
			return "This theme file can't be read.", "Fix the file", readErr.Err.Error(), readErr.Path
		}
		return cant + "the theme it extends, " + readErr.Name + ", can't be read.", "Fix that theme",
			readErr.Error(), readErr.Path
	case errors.As(err, &brokenErr) && brokenErr.File != nil:
		detail = strings.TrimPrefix(err.Error(), "theme "+name+": ")
		if brokenErr.File.Path == path {
			return "This theme file is broken and can't be used.", "Fix the file", detail, path
		}
		if brokenErr.File.Path != "" {
			path = brokenErr.File.Path
		}
		return parentBroken(brokenErr.File.Name), "Fix that theme", detail, path
	case errors.As(err, &extErr):
		if extErr.Path == path {
			return cant + "the theme it extends doesn't exist.", "Fix its extends line",
				strings.TrimPrefix(extErr.Error(), "theme "+name+": "), extErr.Path
		}
		return parentBroken(extErr.Name), "Fix that theme", extErr.Error(), extErr.Path
	case errors.As(err, &cycleErr):
		detail = strings.TrimPrefix(cycleErr.Error(), "theme "+name+": ")
		if cycleErr.Path == path {
			return cant + "its extends chain loops back on itself.", "Fix its extends line", detail, path
		}
		if cycleErr.Path != "" {
			path = cycleErr.Path
		}
		return parentBroken(cycleErr.At), "Fix that theme", detail, path
	default:
		detail = strings.TrimPrefix(err.Error(), "theme "+name+": ")
		return "This theme file is broken and can't be used.", "Fix the file", detail, path
	}
}

// brokenThemePane returns the theme browser's preview pane for a theme that
// can't be used, for a pane width columns wide: what's wrong, the path of
// the file with the problem, the errors, the lines around the first if its
// position is known, and how to see a fix. err is the error loading the
// theme; home is the user's home dir, for shortening paths.
func brokenThemePane(pr *output.Printing, info output.ThemeInfo, err error, home string, canEdit bool,
	width int,
) string {
	headline, fix, detail, path := brokenTheme(info.Name, info.Path, err)

	// For a theme whose file has problems, which can be a theme it extends,
	// each problem: the first's position shows the lines around it, from
	// the file as it was loaded.
	msgs := []string{detail}
	var (
		problem theme.Problem
		data    []byte
		broken  *theme.BrokenError
	)
	if errors.As(err, &broken) && broken.File != nil {
		data = broken.Data
		var prefix string
		if broken.File.Name != info.Name {
			prefix = "theme " + broken.File.Name + ": "
		}
		msgs = nil
		for _, p := range broken.File.Problems {
			if p.Severity != theme.SeverityBroken {
				continue
			}
			if len(msgs) == 0 {
				problem = p
			}
			msgs = append(msgs, prefix+p.String())
		}
		if len(msgs) == 0 {
			msgs = []string{detail}
		}
	}

	lines := strings.Split(ansi.Wrap(headline, width, ""), "\n")
	for i := range lines {
		lines[i] = pr.Error.Sprint(lines[i])
	}
	// The path is right below the headline, which says whose file it is.
	lines = append(lines, "")
	for _, p := range browse.WrapPath(tildePath(home, path), width-2) {
		lines = append(lines, "  "+browse.Quiet(pr, pr.Location)(p))
	}
	heading := "ERROR"
	if len(msgs) > 1 {
		heading = "ERRORS"
	}
	lines = append(lines, "", "", browse.Subheading(pr, heading), "")
	// The errors are quieter than the headline above them, like the path.
	// Each is on its own lines; after the first few, the rest are counted.
	const maxErrors = 3
	quietError := browse.Quiet(pr, pr.Error)
	for i, msg := range msgs {
		if i == maxErrors {
			lines = append(lines, "  "+quietError(fmt.Sprintf("and %d more", len(msgs)-maxErrors)))
			break
		}
		for _, l := range strings.Split(ansi.Wrap(stringz.Printable(msg), width-2, ""), "\n") {
			lines = append(lines, "  "+quietError(l))
		}
	}
	if problem.Line > 0 && data != nil {
		lines = append(lines, "")
		lines = append(lines, errorContext(pr, data, problem.Line, problem.Column, width)...)
	}
	lines = append(lines, "", "")
	lines = append(lines, strings.Split(ansi.Wrap(fix+". The preview updates when you save it.",
		width, ""), "\n")...)
	if canEdit {
		lines = append(lines, strings.Split(ansi.Wrap("Press "+boldKey(pr, "e")+" to open the file in your editor.",
			width, ""), "\n")...)
	}
	return strings.Join(lines, "\n")
}

// errorContext returns the lines of data around line, numbered, with line
// marked, and if col is known, a caret under that column: up to two lines
// before and after it, for a pane width columns wide. A tab is shown as
// "→", so that it's visible (a tab can be the problem) and the caret lines
// up; see stringz.Printable. If the caret would be past the pane's right
// edge, the lines are shifted left, behind a "…", so that it's in view.
func errorContext(pr *output.Printing, data []byte, line, col, width int) []string {
	const around = 2
	// Lines end as the parser counts them: a Windows line ending, or a
	// lone carriage return, is one line break. The last line ends at the
	// file's last line break; blank lines before it are lines.
	text := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\r", "\n")
	src := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i := range src {
		src[i] = stringz.Printable(src[i])
	}
	// The parser reports an error on a line of the file, but if a line is
	// past the last, the last lines are shown, and it's marked after them.
	first := max(min(line, len(src)+1)-around, 1)
	last := min(line+around, len(src))
	numWidth := len(strconv.Itoa(max(last, line)))
	muted := pr.Muted.Sprint
	gutter := func(marker, num string) string {
		return "  " + marker + " " + muted(fmt.Sprintf("%*s │", numWidth, num)) + " "
	}

	// The caret's cell: the parser counts columns in characters, and some,
	// such as CJK characters, take two cells.
	caret := -1
	if col > 0 {
		var text string
		if line <= len(src) {
			text = src[line-1]
		}
		runes := []rune(text)
		n := min(col-1, len(runes))
		caret = ansi.StringWidth(string(runes[:n])) + (col - 1 - n)
	}
	// If the caret is in or past the pane's last cell, which the browser
	// cuts to "…", every line is shifted left by the same cells, so that
	// they stay lined up.
	shift := 0
	if room := width - ansi.StringWidth(gutter(" ", "")); caret >= room-1 && room > 2 {
		shift = caret - room*2/3
	}
	clip := func(text string) string {
		if shift == 0 {
			return text
		}
		if ansi.StringWidth(text) <= shift {
			return ""
		}
		out := ansi.TruncateLeft(text, shift+1, "…")
		if ansi.StringWidth(out) > ansi.StringWidth(text)-shift {
			// A two-cell character is cut in half: it's left out, and its
			// second cell is blank, so that the line stays lined up.
			out = "… " + ansi.TruncateLeft(text, shift+2, "")
		}
		return out
	}
	mark := func(n int, text string) []string {
		lines := []string{gutter(pr.Error.Sprint(">"), strconv.Itoa(n)) + text}
		if caret >= 0 {
			lines = append(lines, gutter(" ", "")+strings.Repeat(" ", caret-shift)+pr.Error.Sprint("^"))
		}
		return lines
	}

	var out []string
	for n := first; n <= last; n++ {
		if n == line {
			out = append(out, mark(n, clip(src[n-1]))...)
			continue
		}
		out = append(out, gutter(" ", strconv.Itoa(n))+muted(clip(src[n-1])))
	}
	if line > len(src) {
		out = append(out, mark(line, "")...)
	}
	return out
}

// boldKey returns key, such as "e", in bold, as the theme browser shows keys
// in its text.
func boldKey(pr *output.Printing, key string) string {
	if pr.IsMonochrome() {
		return key
	}
	return colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrBold}).Sprint(key)
}

// noUserThemesBody returns the preview pane's body for noUserThemes, for a
// pane width columns wide: a link to how to write a theme, where theme
// files go, dir (if it's known), shown with a trailing separator so that it
// reads as a dir, and example, the theme the c key creates if canCreate, which
// the e key can then edit if canEdit. The example has YAML colors, and the
// background color shade (if it's not zero), which sets it apart from the rest
// of the pane.
func noUserThemesBody(pr *output.Printing, shade colorz.Color, dir, example string, canCreate, canEdit bool,
	width int,
) string {
	key := browse.Restyle(pr, pr.Muted, colorz.AttrBold, 0)
	quiet := func(st *colorz.Style) func(string) string { return browse.Quiet(pr, st) }
	link := browse.Restyle(pr, pr.Location, browse.Deemphasis(pr),
		colorz.AttrBold|colorz.AttrUnderline)(ownThemeText)
	if !pr.IsMonochrome() {
		link = colorz.Hyperlink(ownThemeURL, link)
	}

	if dir != "" && !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	// The URL isn't wrapped, so that it can be copied: if it doesn't fit
	// beside its label, it's on the line below.
	var lines []string
	if detailIndent+ansi.StringWidth(ownThemeText) <= width {
		lines = append(lines, detailLabel(key, "Guide")+link)
	} else {
		lines = append(lines, strings.TrimRight(detailLabel(key, "Guide"), " "), "  "+link)
	}
	// The theme dir is right above the example, which is saved there.
	if dir != "" {
		lines = append(lines, detailPath(key, "Theme dir", dir, quiet(pr.Location), "", nil, width)...)
	}
	lines = append(lines, "")
	// The c key saves the example. The theme dir is above, so the file name is
	// enough, which leaves room to say on one row that it can be edited next.
	file := ownThemeName + theme.Ext
	intro := "Press c to create " + file
	switch {
	case !canCreate:
		intro = "For example, " + file + ":"
	case canEdit:
		intro += ", then e to edit it:"
	default:
		intro += ", then edit the file:"
	}
	// The keys are bold, as in the help line, and the file is styled like the
	// dir, as a path.
	for _, l := range strings.Split(ansi.Wrap(intro, width, ""), "\n") {
		words := strings.Split(l, " ")
		for i, word := range words {
			if word == "c" || word == "e" {
				words[i] = boldKey(pr, word)
			} else if rest, ok := strings.CutPrefix(word, file); ok {
				words[i] = quiet(pr.Location)(file) + key(rest)
			} else {
				words[i] = key(word)
			}
		}
		lines = append(lines, strings.Join(words, " "))
	}
	// An editor directive has to fit on one line. In a narrower terminal
	// show the URL as an ordinary comment so the example is still YAML.
	directive, body, _ := strings.Cut(strings.TrimRight(example, "\n"), "\n")
	// A pane too narrow for the directive also has no rows to spare, in a
	// 24-row window, for space around the example.
	roomy := ansi.StringWidth(directive)+2 <= width
	var block []string
	if roomy {
		block = append(block, pr.Muted.Sprint(directive))
	} else {
		url := strings.TrimPrefix(directive, config.SchemaDirectivePrefix)
		for _, part := range browse.WrapPath(url, width-4) {
			block = append(block, pr.Muted.Sprint("# "+part))
		}
	}
	// Fold only at spaces to keep names such as rose-pine intact.
	// Indent each continuation before measuring it for the next break.
	var rows []string
	for _, line := range strings.Split(body, "\n") {
		indent := len(line) - len(strings.TrimLeft(line, " ")) + 2
		for ansi.StringWidth(line)+2 > width {
			// Allow two columns for the margin. The separating space
			// can be one column beyond the last visible character.
			cut := strings.LastIndexByte(ansi.Truncate(line, width-1, ""), ' ')
			if cut < indent {
				break
			}
			rows = append(rows, line[:cut])
			line = strings.Repeat(" ", indent) + line[cut+1:]
		}
		rows = append(rows, line)
	}
	block = append(block, exampleYAML(pr, strings.Join(rows, "\n"))...)
	if pr.IsMonochrome() {
		shade = colorz.Color{}
	}
	if roomy {
		lines = append(lines, "", "")
		if !shade.IsZero() {
			// An empty row at the top and bottom of the shade.
			block = append(append([]string{""}, block...), "")
		}
	}
	return strings.Join(append(lines, shadedBlock(block, shade, width)...), "\n")
}

// shadedBlock returns rows as a block on the background color shade, with two
// columns of padding on each side, or one if width has no room for two. If
// shade is zero, it only indents rows, by two columns. The rows must be at
// least two columns narrower than width.
func shadedBlock(rows []string, shade colorz.Color, width int) []string {
	longest := 0
	for _, row := range rows {
		longest = max(longest, ansi.StringWidth(row))
	}
	pad := "  "
	if longest+2*len(pad) > width {
		pad = " "
	}
	bg := colorz.NewStyle(colorz.Spec{Bg: shade})
	block := make([]string, len(rows))
	for i, row := range rows {
		if shade.IsZero() {
			block[i] = strings.TrimRight("  "+row, " ")
			continue
		}
		block[i] = bg.Sprint(pad + row + strings.Repeat(" ", longest-ansi.StringWidth(row)) + pad)
	}
	return block
}

// yamlPartRegex matches the parts of colored YAML that exampleYAML looks at:
// text with a style, including the escape sequences that set and reset it, and
// punctuation without one.
var yamlPartRegex = regexp.MustCompile(`\x1b\[[0-9;]*m[^\x1b]*\x1b\[[0-9;]*m|[\[\]{},:]+`)

// exampleYAML returns the lines of s, the example theme's YAML, in the colors of
// sq's YAML output, but quieter: keys aren't bold, and punctuation, which has no
// color there, has pr's punctuation style.
func exampleYAML(pr *output.Printing, s string) []string {
	pr = pr.Scoped(theme.ScopeYAML).Clone()
	key := pr.Key.Spec()
	key.Attrs &^= colorz.AttrBold
	pr.Key = colorz.NewStyle(key)
	colored := yamlPartRegex.ReplaceAllStringFunc(string(yamlw.Colorize(pr, []byte(s))), func(part string) string {
		if part[0] == '\x1b' {
			return part
		}
		return pr.Punc.Sprint(part)
	})
	return strings.Split(colored, "\n")
}

// tildePath returns path for display: with home, if it's a prefix,
// replaced by "~", and only visible characters (see stringz.Printable).
func tildePath(home, path string) string {
	if home != "" && strings.HasPrefix(path, home+string(os.PathSeparator)) {
		path = "~" + path[len(home):]
	}
	return stringz.Printable(path)
}
