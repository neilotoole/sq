package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/cli/themebrowse"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile"
	"github.com/neilotoole/sq/libsq/core/ioz/lockfile/lockfiletest"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// writeUserTheme writes a user theme file into tr's config dir.
func writeUserTheme(t *testing.T, tr *testrun.TestRun, name, data string) {
	t.Helper()
	store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
	require.True(t, ok)
	dir := filepath.Join(filepath.Dir(store.Path), "themes")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yml"), []byte(data), 0o600))
}

const mineTheme = `description: Mine.
extends: contrast
styles:
  header: { fg: "#88C0D0", attrs: [bold, blink] }
  nope: { fg: red }
`

func TestCmdConfigTheme(t *testing.T) {
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()

	// ls: the built-in themes, default active.
	require.NoError(t, tr.Exec("config", "theme", "ls", "--json"))
	var list struct {
		Themes   []output.ThemeInfo   `json:"themes"`
		Terminal output.ThemeTerminal `json:"terminal"`
	}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &list))
	byName := map[string]output.ThemeInfo{}
	for _, ti := range list.Themes {
		byName[ti.Name] = ti
	}
	require.True(t, byName["default"].Active)
	require.True(t, byName["default"].Builtin)
	require.Contains(t, byName, "contrast")
	require.NotEmpty(t, list.Terminal.Mode)
	// Output goes to a buffer, so the terminal isn't queried.
	require.Equal(t, "stdout isn't a terminal", list.Terminal.Skipped)

	// A user theme appears in ls, with its problems.
	writeUserTheme(t, tr, "mine", mineTheme)
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "ls", "--json"))
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &list))
	var mine output.ThemeInfo
	for _, ti := range list.Themes {
		if ti.Name == "mine" {
			mine = ti
		}
	}
	require.Equal(t, []string{"contrast", "default"}, mine.Extends)
	require.Len(t, mine.Problems, 2)
	require.Equal(t, "256", mine.MinDepth)
	require.Equal(t, "truecolor", mine.FullDepth)

	// show: elements and where each came from.
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "show", "mine", "--json"))
	var shown struct {
		output.ThemeInfo
		Terminal output.ThemeTerminal  `json:"terminal"`
		Elements []output.ThemeElement `json:"elements"`
	}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &shown))
	els := map[string]output.ThemeElement{}
	for _, el := range shown.Elements {
		els[string(el.Key)] = el
	}
	require.Equal(t, "#88c0d0", els["header"].Fg)
	require.Equal(t, []string{"bold"}, els["header"].Attrs)
	require.Equal(t, "mine", els["header"].Origin.Theme)
	require.Equal(t, output.ThemeElementKey("header"), els["header"].Origin.Key)
	require.NotEmpty(t, els["header"].Origin.Path, "a user theme file")
	require.Equal(t, "contrast", els["key"].Origin.Theme)
	require.Empty(t, els["key"].Origin.Path, "a built-in theme")
	require.Equal(t, "default", els["update-available"].Origin.Theme)
	require.NotContains(t, els, "unknown", "unknown is listed only with -v")

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "show", "mine", "-v", "--json"))
	require.Contains(t, tr.Out.String(), `"key": "unknown"`)
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &shown))
	els = map[string]output.ThemeElement{}
	for _, el := range shown.Elements {
		els[string(el.Key)] = el
	}
	// A scoped key resolved from the theme's own base element.
	require.Equal(t, "mine", els["table.header"].Origin.Theme)
	require.Equal(t, output.ThemeElementKey("header"), els["table.header"].Origin.Key)
	// A variant resolved from the parent's base element.
	require.Equal(t, "contrast", els["string.uuid"].Origin.Theme)
	require.Equal(t, output.ThemeElementKey("string"), els["string.uuid"].Origin.Key)
	require.Empty(t, els["string.uuid"].Origin.Path, "a built-in theme")

	// show --mode light picks the light section.
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "show", "contrast", "--mode", "light", "--json"))
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &shown))
	for _, el := range shown.Elements {
		if el.Key == "header" {
			require.Equal(t, "blue", el.Fg)
		}
	}
	require.Equal(t, "light", shown.Terminal.Mode)
	require.Equal(t, "flag", shown.Terminal.ModeSource)

	// set: warnings are printed, and the theme is set.
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "set", "mine"))
	require.Contains(t, tr.ErrOut.String(), `unknown element "nope"`)
	require.Equal(t, "mine", tr.Run.Config.Options[cli.OptTheme.Key()])

	// set: a missing theme is an error, and the setting is unchanged.
	tr = testrun.New(ctx, t, tr).Hush()
	require.Error(t, tr.Exec("config", "theme", "set", "nonexistent"))
	require.Equal(t, "mine", tr.Run.Config.Options[cli.OptTheme.Key()])

	// config set theme validates the same way.
	tr = testrun.New(ctx, t, tr).Hush()
	require.Error(t, tr.Exec("config", "set", "theme", "nonexistent"))
	tr = testrun.New(ctx, t, tr).Hush()
	require.Error(t, tr.Exec("config", "set", "theme", "../x"))
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "set", "theme", "contrast"))
	require.Equal(t, "contrast", tr.Run.Config.Options[cli.OptTheme.Key()])

	// A broken theme: show fails, ls reports it.
	writeUserTheme(t, tr, "broken", "styles: [\n")
	tr = testrun.New(ctx, t, tr).Hush()
	require.Error(t, tr.Exec("config", "theme", "show", "broken"))
	require.Contains(t, tr.Out.String(), "Broken:")
	require.Contains(t, tr.ErrOut.String(), "invalid YAML")
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "ls", "--json"))
	require.Contains(t, tr.Out.String(), `"broken": "theme broken: line 1, column 9: invalid YAML`)
}

func TestCmdConfigThemeShowBrokenStructured(t *testing.T) {
	base := testrun.New(t.Context(), t, nil).Hush()
	writeUserTheme(t, base, "broken", "styles: [\n")
	for _, fm := range []format.Format{format.JSON, format.YAML} {
		t.Run(fm.String(), func(t *testing.T) {
			tr := testrun.New(t.Context(), t, base).Hush()
			args := []string{"config", "theme", "show", "broken"}
			require.ErrorContains(t, tr.Exec(append(args, "--"+fm.String())...), "invalid YAML")
			require.Empty(t, tr.Out.String())
			require.Contains(t, tr.ErrOut.String(), "invalid YAML")

			tr.Reset()
			tr.Run.Config.Options[cli.OptFormat.Key()] = fm
			require.ErrorContains(t, tr.Exec(args...), "invalid YAML")
			require.Empty(t, tr.Out.String())
			require.Contains(t, tr.ErrOut.String(), "invalid YAML")
		})
	}
}

func TestThemeFlag(t *testing.T) {
	ctx := context.Background()

	// An unknown --theme fails the command, even when nothing is colored.
	tr := testrun.New(ctx, t, nil).Hush()
	err := tr.Exec("--theme", "nonexistent", "-M", "version")
	require.Error(t, err)
	require.Contains(t, err.Error(), "theme nonexistent: not found")

	// Warnings don't fail it.
	writeUserTheme(t, tr, "mine", mineTheme)
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("--theme", "mine", "version"))

	// A missing persisted theme doesn't fail commands.
	tr.Run.Config.Options[cli.OptTheme.Key()] = "gone"
	require.NoError(t, tr.Run.ConfigStore.Save(ctx, tr.Run.Config))
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("version"))
}

func TestCompleteTheme(t *testing.T) {
	tr := testrun.New(context.Background(), t, nil)
	writeUserTheme(t, tr, "mine", mineTheme)

	got := testComplete(t, tr, "config", "theme", "set", "")
	require.Contains(t, got.values, "default")
	require.Contains(t, got.values, "contrast")
	require.Contains(t, got.values, "mine")

	got = testComplete(t, tr, "config", "theme", "set", "mine", "")
	require.Empty(t, got.values)

	got = testComplete(t, tr, "config", "theme", "show", "con")
	require.Equal(t, []string{"contrast"}, got.values)

	got = testComplete(t, tr, "config", "set", "theme", "")
	require.Contains(t, got.values, "mine")

	got = testComplete(t, tr, "config", "set", "theme.mode", "")
	require.Equal(t, []string{"auto", "dark", "light"}, got.values)

	got = testComplete(t, tr, "config", "theme", "show", "--mode", "")
	require.Equal(t, []string{"dark", "light"}, got.values)

	got = testComplete(t, tr, "config", "theme", "browse", "--mode", "")
	require.Equal(t, []string{"dark", "light"}, got.values)

	got = testComplete(t, tr, "version", "--theme", "con")
	require.Equal(t, []string{"contrast"}, got.values)
}

// TestThemeFlag_errorHonorsMonochrome checks that a bad --theme error is
// printed with the command's flags: -M means no escape codes, even when
// color is forced.
func TestThemeFlag_errorHonorsMonochrome(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "") // NO_COLOR beats FORCE_COLOR.
	tr := testrun.New(context.Background(), t, nil).Hush().UseColorEnv()
	require.Error(t, tr.Exec("--theme", "nonexistent", "-M", "version"))
	require.Contains(t, tr.ErrOut.String(), "theme nonexistent: not found")
	require.NotContains(t, tr.ErrOut.String(), "\x1b[")

	tr = testrun.New(context.Background(), t, nil).Hush().UseColorEnv()
	require.Error(t, tr.Exec("--theme", "nonexistent", "version"))
	require.Contains(t, tr.ErrOut.String(), "\x1b[", "without -M, the forced color applies")
}

// TestCmdConfigTheme_showDefaultKeys checks the elements "show" lists by
// default: unknown only with -v, and syntax.name right after syntax.keyword.
func TestCmdConfigTheme_showDefaultKeys(t *testing.T) {
	ctx := context.Background()
	keysOf := func(args ...string) []string {
		tr := testrun.New(ctx, t, nil).Hush()
		require.NoError(t, tr.Exec(append([]string{"config", "theme", "show", "default", "--json"}, args...)...))
		var shown struct {
			Elements []output.ThemeElement `json:"elements"`
		}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &shown))
		keys := make([]string, 0, len(shown.Elements))
		for _, el := range shown.Elements {
			keys = append(keys, string(el.Key))
		}
		return keys
	}

	keys := keysOf()
	require.NotContains(t, keys, "unknown")
	i := slices.Index(keys, "syntax.keyword")
	require.NotEqual(t, -1, i)
	require.Less(t, i+1, len(keys))
	require.Equal(t, "syntax.name", keys[i+1])

	require.Contains(t, keysOf("-v"), "unknown")
}

// TestCmdConfigTheme_shadowedBuiltin checks that a user theme extending the
// built-in theme it shadows reports which of the two supplied each style.
func TestCmdConfigTheme_shadowedBuiltin(t *testing.T) {
	// The user theme has "styles", so it uses the terminal's mode, and the
	// built-in nord has dark mode colors only.
	t.Setenv("COLORFGBG", "")
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	writeUserTheme(t, tr, "nord", "extends: nord\nstyles:\n  header: { fg: red }\n")
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "show", "nord", "--json"))
	var shown struct {
		Elements []output.ThemeElement `json:"elements"`
	}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &shown))
	els := map[string]output.ThemeElement{}
	for _, el := range shown.Elements {
		els[string(el.Key)] = el
	}
	require.Equal(t, "nord", els["header"].Origin.Theme)
	require.NotEmpty(t, els["header"].Origin.Path, "a user theme file")
	require.Equal(t, "nord", els["key"].Origin.Theme)
	require.Empty(t, els["key"].Origin.Path, "a built-in theme")

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "show", "nord", "-M"))
	require.Regexp(t, `(?m)^key\s+nord \(built-in\)\s`, tr.Out.String())
	require.Regexp(t, `(?m)^header\s+fg:red\s*$`, tr.Out.String())
}

// TestCmdConfigTheme_skippedReused checks that when color is forced on piped
// output, the skip reason from startup reaches ls, which reuses the startup
// result instead of deciding again.
func TestCmdConfigTheme_skippedReused(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORFGBG", "")
	ctx := context.Background()

	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "ls", "--json"))
	var list struct {
		Terminal output.ThemeTerminal `json:"terminal"`
	}
	// The JSON is colored: strip the escape codes.
	plain := regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAll(tr.Out.Bytes(), nil)
	require.NoError(t, json.Unmarshal(plain, &list))
	require.Equal(t, "default", list.Terminal.ModeSource)
	require.Equal(t, "stdout isn't a terminal", list.Terminal.Skipped)

	tr = testrun.New(ctx, t, nil).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "ls", "-v"))
	require.Contains(t, tr.Out.String(), "dark mode (not detected: stdout isn't a terminal)")
}

// TestCmdConfigThemeBrowse_needsTerminal checks that the browser fails
// without a terminal, before it changes anything.
func TestCmdConfigThemeBrowse_needsTerminal(t *testing.T) {
	tr := testrun.New(context.Background(), t, nil).Hush()
	err := tr.Exec("config", "theme", "browse")
	require.Error(t, err)
	require.Contains(t, err.Error(), "theme browser: stdout isn't a terminal")
	require.Equal(t, "default", cli.OptTheme.Get(tr.Run.Config.Options))
}

// TestCmdConfigThemeLs_order checks the order themes are listed in: default
// first, then the other built-in themes, then user themes, each by name.
func TestCmdConfigThemeLs_order(t *testing.T) {
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	writeUserTheme(t, tr, "aaa", "extends: nord\n")
	writeUserTheme(t, tr, "zzz", "extends: nord\n")
	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "ls", "--json"))
	var list struct {
		Themes []output.ThemeInfo `json:"themes"`
	}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &list))

	var names []string
	for _, ti := range list.Themes {
		names = append(names, ti.Name)
	}
	require.Equal(t, "default", names[0])
	require.Equal(t, []string{"aaa", "zzz"}, names[len(names)-2:], "user themes last")
	builtins := names[1 : len(names)-2]
	require.True(t, slices.IsSorted(builtins), "built-in themes by name: %v", builtins)
	require.NotContains(t, builtins, "aaa")
}

// TestCmdConfigThemeBrowse_choose drives the browse command with the browser
// replaced: what it returns is saved as with "sq config theme set", or not
// at all, and its errors reach the caller.
func TestCmdConfigThemeBrowse_choose(t *testing.T) {
	// The browser needs color output, which go test's output doesn't get.
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := context.Background()
	alwaysTerminal := func(io.Writer) bool { return true }

	testCases := []struct {
		name      string
		chosen    string
		runErr    error
		wantTheme string
		wantErr   string
	}{
		{name: "chosen", chosen: "contrast", wantTheme: "contrast"},
		{name: "quit", chosen: "", wantTheme: "default"},
		{name: "browser_error", runErr: errors.New("boom"), wantTheme: "default", wantErr: "boom"},
		{name: "theme_gone", chosen: "gone", wantTheme: "default", wantErr: "theme gone: not found"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var got themebrowse.Config
			restore := cli.SetThemeBrowserForTest(alwaysTerminal,
				func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
					got = cfg
					return tc.chosen, tc.runErr
				})
			defer restore()

			tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
			err := tr.Exec("config", "theme", "browse", "--theme", "default")
			if tc.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantTheme, cli.OptTheme.Get(tr.Run.Config.Options))
			require.NotEmpty(t, got.Items)
			require.Equal(t, "default", got.Items[0].Name, "default is listed first")
			require.Equal(t, "none yet", got.NoUserThemes.Name)
			body := ansi.Strip(got.NoUserThemesBody(80))
			// The placeholder says where theme files go, in full: a long
			// path wraps onto more lines.
			_, dir, ok := strings.Cut(body, "Theme dir:")
			require.True(t, ok)
			dir, _, ok = strings.Cut(dir, "\n\n")
			require.True(t, ok)
			dir = strings.Join(strings.Fields(dir), "")
			require.True(t, strings.HasSuffix(dir, string(filepath.Separator)+"themes"+string(filepath.Separator)), dir)
			require.Contains(t, body, "Press c to create personal.yml, then ")
			// The example extends the theme in use, here from --theme.
			require.Regexp(t, `\n +extends: default *\n`, body)
		})
	}
}

// TestCmdConfigThemeBrowse_exampleExtends checks that the example theme in
// the browser's pane for no user themes extends the theme in use: the
// configured theme, or the default if none is.
func TestCmdConfigThemeBrowse_exampleExtends(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := context.Background()
	var body string
	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			body = ansi.Strip(cfg.NoUserThemesBody(80))
			return "", nil
		})
	defer restore()

	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
	require.Regexp(t, `\n +extends: default *\n`, body)

	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "set", "gruvbox"))
	// The test's output gets 16 colors, too few for gruvbox's hex colors,
	// so the default is shown: the example still extends gruvbox.
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
	require.Regexp(t, `\n +extends: gruvbox *\n`, body)
}

// TestCmdConfigThemeBrowse_shade checks the background of the example theme in
// the browser's pane for no user themes, and of notices. It's based on the
// terminal's own background color, if the terminal reports it, or else on
// whether the terminal is dark or light, but not on the theme in use, which can
// have colors for the other mode only. A 16-color terminal has none.
func TestCmdConfigThemeBrowse_shade(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	t.Setenv("WT_SESSION", "")
	ctx := context.Background()
	var (
		tr     *testrun.TestRun
		answer *termz.Background
		body   string
		notice colorz.Color
	)
	isTerminal := func(io.Writer) bool {
		// go test has no terminal for sq to ask. This check is just before the
		// browser uses the answer.
		if answer != nil {
			tr.Run.ThemeBackground = answer
		}
		return true
	}
	restore := cli.SetThemeBrowserForTest(isTerminal,
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			body, notice = cfg.NoUserThemesBody(80), cfg.NoticeShade
			return "", nil
		})
	defer restore()

	for _, tc := range []struct{ colorterm, colorfgbg, reported, theme, want string }{
		{"truecolor", "15;0", "#282c34", "default", "48;2;53;57;64"},
		{"truecolor", "0;15", "#ffffff", "default", "48;2;240;240;240"},
		{"truecolor", "0;15", "#ffffff", "nord", "48;2;240;240;240"}, // Nord has dark mode colors only.
		{"", "15;0", "#282c34", "default", ""},
		{"truecolor", "15;0", "", "default", "48;2;59;66;82"},
		{"truecolor", "0;15", "", "default", "48;2;230;236;244"},
		{"truecolor", "0;15", "", "nord", "48;2;230;236;244"},
		{"", "15;0", "", "default", ""},
	} {
		t.Setenv("COLORTERM", tc.colorterm)
		t.Setenv("COLORFGBG", tc.colorfgbg)
		answer = nil
		if c, ok := colorz.ParseHex(tc.reported); ok {
			answer = &termz.Background{Method: "osc11", Color: c, Light: tc.colorfgbg == "0;15"}
		}
		tr = testrun.New(ctx, t, nil).Hush().UseColorEnv()
		require.NoError(t, tr.Exec("config", "theme", "browse", "--theme", tc.theme))
		got := regexp.MustCompile(`48;[0-9;]*[0-9]`).FindAllString(body, -1)
		slices.Sort(got)
		if got = slices.Compact(got); tc.want == "" {
			require.Empty(t, got, "%+v", tc)
			require.True(t, notice.IsZero(), "%+v", tc)
			continue
		}
		require.Equal(t, []string{tc.want}, got, "%+v", tc)
		require.Equal(t, "\x1b["+tc.want+"m", string(colorz.NewStyle(colorz.Spec{Bg: notice}).Seqs().Prefix), "%+v", tc)
	}
}

// TestCmdConfigThemeBrowse_mode checks the mode that the previews start in:
// --mode, or without it, the terminal's.
func TestCmdConfigThemeBrowse_mode(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := context.Background()
	var got []theme.Background
	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			got = append(got, cfg.Mode)
			return "", nil
		})
	defer restore()

	for _, tc := range []struct {
		colorfgbg string
		args      []string
		want      theme.Background
	}{
		{colorfgbg: "15;0", want: theme.Dark},
		{colorfgbg: "0;15", want: theme.Light},
		{colorfgbg: "15;0", args: []string{"--mode", "light"}, want: theme.Light},
		{colorfgbg: "0;15", args: []string{"--mode", "dark"}, want: theme.Dark},
		// Nord has no light mode, but the other themes start in it.
		{colorfgbg: "15;0", args: []string{"--mode", "light", "--theme", "nord"}, want: theme.Light},
	} {
		t.Setenv("COLORFGBG", tc.colorfgbg)
		got = nil
		tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
		require.NoError(t, tr.Exec(append([]string{"config", "theme", "browse"}, tc.args...)...))
		require.Equal(t, []theme.Background{tc.want}, got, "%+v", tc)
	}

	got = nil
	err := testrun.New(ctx, t, nil).Hush().UseColorEnv().Exec("config", "theme", "browse", "--mode", "auto")
	require.EqualError(t, err, "--mode must be dark or light")
	require.Empty(t, got, "the browser doesn't start")
}

// TestCmdConfigThemeBrowse_modeNote checks the examples in dark and light
// mode, and the note beside their heading when they aren't what that mode
// looks like in this terminal: the colors are for the other background, or
// they're the same as in the terminal's own mode, or the theme doesn't have
// that mode.
func TestCmdConfigThemeBrowse_modeNote(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	t.Setenv("WT_SESSION", "")
	ctx := context.Background()

	const (
		headerDark  = "38;2;88;166;255" // In github.yml, #58a6ff.
		headerLight = "38;2;9;105;218"  // In github.yml, #0969da.
	)
	examplesHeading := func(preview string) string {
		for _, line := range strings.Split(ansi.Strip(preview), "\n") {
			if strings.HasPrefix(line, "EXAMPLES") {
				return line
			}
		}
		return ""
	}
	for _, tc := range []struct{ colorfgbg, colorterm, theme, dark, light string }{
		{"15;0", "truecolor", "github", "", "Showing light colors on a dark background"},
		{"15;0", "truecolor", "nord", "", "The theme has no light mode"},
		{"15;0", "truecolor", "default", "", "The same in light mode"},
		{"15;0", "truecolor", "day", "The theme has no dark mode", "Showing light colors on a dark background"},
		// In 16 colors, default's colors are shown instead of hex colors.
		{"15;0", "", "github", "", "The same in light mode"},
		{"15;0", "", "day", "The theme has no dark mode", "The same in light mode"},
		{"15;0", "", "mixed", "", ""},
		{"0;15", "", "nord", "The same in dark mode", "The theme has no light mode"},
		{"0;15", "truecolor", "github", "Showing dark colors on a light background", ""},
		{"0;15", "truecolor", "nord", "Showing dark colors on a light background", "The theme has no light mode"},
		{"0;15", "truecolor", "default", "The same in dark mode", ""},
	} {
		t.Setenv("COLORFGBG", tc.colorfgbg)
		t.Setenv("COLORTERM", tc.colorterm)
		tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
		writeUserTheme(t, tr, "day", "light:\n  styles:\n    header: { fg: \"#805500\" }\n")
		writeUserTheme(t, tr, "mixed",
			"dark:\n  styles:\n    header: { fg: red }\nlight:\n  styles:\n    header: { fg: \"#805500\" }\n")
		var dark, light string
		restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
			func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
				i := slices.IndexFunc(cfg.Items, func(it themebrowse.Item) bool { return it.Name == tc.theme })
				dark, light = cfg.Preview(i, 60, theme.Dark), cfg.Preview(i, 60, theme.Light)
				return "", nil
			})
		err := tr.Exec("config", "theme", "browse")
		restore()
		require.NoError(t, err)

		require.Equal(t, strings.TrimSpace("EXAMPLES  "+tc.dark), examplesHeading(dark), "%+v", tc)
		require.Equal(t, strings.TrimSpace("EXAMPLES  "+tc.light), examplesHeading(light), "%+v", tc)
		if tc.theme == "github" && tc.colorterm != "" {
			require.Contains(t, dark, headerDark)
			require.NotContains(t, dark, headerLight)
			require.Contains(t, light, headerLight)
			require.NotContains(t, light, headerDark)
		}
	}
}

// TestCmdConfigThemeBrowse_needs checks the browser's preconditions: a
// terminal for stdin, and color output.
func TestCmdConfigThemeBrowse_needs(t *testing.T) {
	ctx := context.Background()
	run := func(context.Context, io.Reader, io.Writer, themebrowse.Config) (string, error) {
		t.Fatal("the browser shouldn't start")
		return "", nil
	}

	// stdin is a file under go test; say that only non-files are terminals.
	restore := cli.SetThemeBrowserForTest(func(w io.Writer) bool {
		_, isFile := w.(*os.File)
		return !isFile
	}, run)
	tr := testrun.New(ctx, t, nil).Hush()
	err := tr.Exec("config", "theme", "browse")
	restore()
	require.Error(t, err)
	require.Contains(t, err.Error(), "theme browser: stdin isn't a terminal")

	restore = cli.SetThemeBrowserForTest(func(io.Writer) bool { return true }, run)
	defer restore()
	tr = testrun.New(ctx, t, nil).Hush()
	err = tr.Exec("config", "theme", "browse", "-M")
	require.Error(t, err)
	require.Contains(t, err.Error(), "theme browser: color output is off")
}

// TestCmdConfigThemeBrowse_reload checks that the browser's Reload reads the
// themes dir again: a theme added after the browser starts appears, with a
// working preview.
func TestCmdConfigThemeBrowse_reload(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()

	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			names := func(items []themebrowse.Item) (s []string) {
				for _, it := range items {
					s = append(s, it.Name)
				}
				return s
			}
			require.NotContains(t, names(cfg.Items), "later")
			require.NotNil(t, cfg.Reload)

			writeUserTheme(t, tr, "later", "title: Later\nextends: nord\n")
			items, preview, err := cfg.Reload()
			require.NoError(t, err)
			require.Contains(t, names(items), "later")
			for i, it := range items {
				if it.Name == "later" {
					require.True(t, it.User)
					require.Contains(t, preview(i, 80, theme.Dark), "Source:")
				}
			}
			return "", nil
		})
	defer restore()

	require.NoError(t, tr.Exec("config", "theme", "browse"))
}

// TestCmdConfigTheme_mixedColors checks how a theme with named colors on dark
// backgrounds and hex colors on light ones is described: show and the theme
// browser describe the background they show, while the JSON color depths
// cover both backgrounds.
func TestCmdConfigTheme_mixedColors(t *testing.T) {
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush()
	writeUserTheme(t, tr, "mixed",
		"dark:\n  styles:\n    header: { fg: blue }\nlight:\n  styles:\n    header: { fg: \"#123456\" }\n")

	// A truecolor terminal, so that the hex colors are shown as they are.
	t.Setenv("COLORTERM", "truecolor")
	for bg, want := range map[string]string{
		"dark":  "Colors:       from your terminal's color scheme\n",
		"light": "Colors:       set by the theme, the same in any terminal\n",
	} {
		tr = testrun.New(ctx, t, tr).Hush()
		require.NoError(t, tr.Exec("config", "theme", "show", "mixed", "--mode", bg))
		require.Contains(t, tr.Out.String(), want, bg)
	}

	tr = testrun.New(ctx, t, tr).Hush()
	require.NoError(t, tr.Exec("config", "theme", "show", "mixed", "--mode", "dark", "--json"))
	var info output.ThemeInfo
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &info))
	require.Equal(t, "256", info.MinDepth)

	// So does the browser, for each mode.
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			for i, it := range cfg.Items {
				if it.Name == "mixed" {
					require.Contains(t, ansi.Strip(cfg.Preview(i, 80, theme.Dark)), "from your terminal's color scheme")
					require.Contains(t, ansi.Strip(cfg.Preview(i, 80, theme.Light)), "set by the theme, the same in any terminal")
				}
			}
			return "", nil
		})
	defer restore()
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
}

// TestThemeName_invalid checks how an invalid theme name is reported by the
// theme commands and --theme: a path or a file name is called out as such.
// "sq config set" reports it as an invalid value of the theme option.
func TestThemeName_invalid(t *testing.T) {
	ctx := context.Background()
	const name = "/tmp/x.yml"
	for arg, want := range map[string]string{
		name:        `"/tmp/x.yml" is a file path, not a theme name`,
		`themes\x`:  `"themes\\x" is a file path, not a theme name`,
		"mine.yml":  `"mine.yml" is a file name, not a theme name`,
		"mine.yaml": `"mine.yaml" is a file name, not a theme name`,
		"Bad Name":  `invalid theme name "Bad Name"`,
	} {
		for _, args := range [][]string{
			{"config", "theme", "set", arg},
			{"config", "theme", "show", arg},
			{"--theme", arg, "version"},
			{"version", "--theme", arg},
		} {
			tr := testrun.New(ctx, t, nil).Hush()
			err := tr.Exec(args...)
			require.Error(t, err, args)
			require.Equal(t, want, err.Error(), args)
		}
	}

	tr := testrun.New(ctx, t, nil).Hush()
	err := tr.Exec("config", "set", "theme", name)
	require.Error(t, err)
	require.Equal(t, `option {theme}: invalid theme name "/tmp/x.yml"`, err.Error())
}

// TestCmdConfigThemeBrowse_detailsPadded checks that every built-in theme's
// details take the same number of lines, with or without a URL, so that the
// examples start on the same row whichever is highlighted. A user theme's
// details are padded only so that its examples start on the same row in dark
// and light mode.
func TestCmdConfigThemeBrowse_detailsPadded(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	// 16 colors, for the fallback checked below, whatever the environment:
	// a TERM such as xterm-256color, as on the Windows CI runners, or
	// WT_SESSION, would raise it.
	t.Setenv("COLORTERM", "")
	t.Setenv("TERM", "xterm")
	t.Setenv("WT_SESSION", "")
	t.Setenv("COLORFGBG", "")
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
	writeUserTheme(t, tr, "personal", "title: Personal\nextends: nord\n")
	// These need more colors than the terminal has in one mode only, which
	// takes more words to say than the other mode's colors do.
	writeUserTheme(t, tr, "mixed-dark",
		"dark:\n  styles:\n    header: { fg: \"#123456\" }\nlight:\n  styles:\n    header: { fg: blue }\n")
	writeUserTheme(t, tr, "mixed-light",
		"dark:\n  styles:\n    header: { fg: blue }\nlight:\n  styles:\n    header: { fg: \"#123456\" }\n")

	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			row := func(i int, mode theme.Background) int {
				for n, line := range strings.Split(cfg.Preview(i, 60, mode), "\n") {
					if strings.Contains(ansi.Strip(line), "EXAMPLES") {
						return n
					}
				}
				t.Fatalf("no EXAMPLES in %s", cfg.Items[i].Name)
				return 0
			}
			want, builtins, user := -1, 0, -1
			for i, it := range cfg.Items {
				require.Equal(t, row(i, theme.Dark), row(i, theme.Light), it.Name)
				if it.User {
					if it.Name == "personal" {
						user = i
					}
					continue
				}
				builtins++
				if want == -1 {
					want = row(i, theme.Dark)
				}
				require.Equal(t, want, row(i, theme.Dark), it.Name)
			}
			require.Len(t, theme.NewLoader("").Names(), builtins)
			// The test's terminal has 16 colors: a hex theme's Colors line
			// says it falls back, with no separate warning.
			for i, it := range cfg.Items {
				if it.Name == "nord" {
					details := ansi.Strip(cfg.Preview(i, 80, theme.Dark))
					require.Contains(t, details, "set by the theme; needs 256 colors, so default is used here")
					require.NotContains(t, details, "the terminal reports 16")
					// In the pane at 80 columns, the line is wrapped, not cut.
					details = ansi.Strip(cfg.Preview(i, 57, theme.Dark))
					require.Contains(t, details, "Colors:      set by the theme; needs 256 colors, so\n"+
						strings.Repeat(" ", 13)+"default is used here")
					require.NotContains(t, details, "…")
				}
			}
			// The details of personal, which has one mode only, aren't padded:
			// the line above the two blank lines before EXAMPLES is a detail.
			require.NotEqual(t, -1, user)
			lines := strings.Split(cfg.Preview(user, 60, theme.Dark), "\n")
			require.NotEmpty(t, strings.TrimSpace(ansi.Strip(lines[row(user, theme.Dark)-3])))
			return "", nil
		})
	defer restore()
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
}

// TestCmdConfigThemeShow_printable checks that show prints a theme file's
// title, description and URL only as visible characters, in color too:
// the file can't send escape codes to the terminal.
func TestCmdConfigThemeShow_printable(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
	writeUserTheme(t, tr, "sneaky", `title: "Sneaky\e[2J"`+"\n"+
		`description: "Two\nlines"`+"\n"+
		`url: "https://example.com/\e]52;c;aGk=\a"`+"\n")
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "show", "sneaky"))
	out := ansi.Strip(tr.Out.String())
	require.Contains(t, out, "Sneaky·[2J")
	require.Contains(t, out, "Two·lines")
	require.Contains(t, out, "https://example.com/·]52;c;aGk=·")
	require.NotContains(t, out, "\a")
	require.NotContains(t, tr.Out.String(), "]52;c;aGk=\a")
}

// TestCmdConfigThemeBrowse_create checks the browser's c key end to end:
// Create writes personal.yml, as the pane shows it, to the config's themes dir,
// and the themes read again then list it.
func TestCmdConfigThemeBrowse_create(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := context.Background()
	var body string
	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			require.NotNil(t, cfg.Create)
			body = ansi.Strip(cfg.NoUserThemesBody(100))
			name, path, err := cfg.Create()
			require.NoError(t, err)
			require.Equal(t, "personal", name)
			require.True(t, strings.HasSuffix(path, string(filepath.Separator)+"personal.yml"), path)
			items, _, err := cfg.Reload()
			require.NoError(t, err)
			var found bool
			for _, it := range items {
				found = found || (it.Name == "personal" && it.User && it.Unusable == "")
			}
			require.True(t, found, "personal is listed as a usable user theme")
			return "", nil
		})
	defer restore()

	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
	store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
	require.True(t, ok)
	data, err := os.ReadFile(filepath.Join(filepath.Dir(store.Path), "themes", "personal.yml"))
	require.NoError(t, err)
	first, _, _ := strings.Cut(string(data), "\n")
	require.Equal(t, "# $schema: https://sq.io/jsonschema/latest/theme.schema.json", first)
	require.Contains(t, string(data), "extends: default\n")
	oneLine := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	require.True(t, strings.HasSuffix(oneLine(body), ": "+oneLine(string(data))), "the pane shows it all: %s", body)
}

// TestCmdConfigThemeBrowse_edit checks what the browser's e key opens: a
// user theme's file, or for a broken theme the file with the problem,
// which can be a theme it extends; never a built-in theme. Without
// $SQ_EDITOR or $EDITOR, there's no e key, and the pane for no user themes
// doesn't mention it.
func TestCmdConfigThemeBrowse_edit(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	t.Setenv("EDITOR", "")
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
	writeUserTheme(t, tr, "personal", "title: Personal\nextends: nord\n")
	writeUserTheme(t, tr, "child", "extends: parent\n")
	writeUserTheme(t, tr, "parent", "styles: [\n")
	store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
	require.True(t, ok)
	dir := filepath.Join(filepath.Dir(store.Path), "themes")

	var got themebrowse.Config
	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			got = cfg
			return "", nil
		})
	defer restore()

	t.Setenv("SQ_EDITOR", "")
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
	require.Nil(t, got.Editor, "no editor is set")
	require.Contains(t, ansi.Strip(got.NoUserThemesBody(80)), "Press c to create personal.yml, then edit the file:\n")

	t.Setenv("SQ_EDITOR", "nano")
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
	require.NotNil(t, got.Editor)
	require.Contains(t, ansi.Strip(got.NoUserThemesBody(80)), "Press c to create personal.yml, then e to edit it:\n")
	paths := map[string]string{}
	for _, it := range got.Items {
		paths[it.Name] = it.EditPath
	}
	require.Empty(t, paths["nord"], "a built-in theme can't be edited")
	require.Equal(t, filepath.Join(dir, "personal.yml"), paths["personal"])
	require.Equal(t, filepath.Join(dir, "parent.yml"), paths["parent"])
	require.Equal(t, filepath.Join(dir, "parent.yml"), paths["child"], "the file with the problem")
}

// TestCmdConfigThemeBrowse_delete checks the browser's d key end to end: it
// deletes the theme's own file, even if a theme it extends is the broken
// one, and resets the theme option only if the theme was in use and nothing
// takes its place.
func TestCmdConfigThemeBrowse_delete(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")

	testCases := []struct {
		name       string
		files      map[string]string
		inUse      string
		del        string
		wantNote   string
		wantResult string
		wantTheme  string
	}{
		{
			name: "not_in_use", files: map[string]string{"mine.yml": "extends: nord\n"},
			inUse: "nord", del: "mine", wantTheme: "nord",
		},
		{
			name: "in_use", files: map[string]string{"mine.yml": "extends: nord\n"},
			inUse: "mine", del: "mine", wantTheme: "default",
			wantNote:   "In use (switches to <default>).",
			wantResult: "now using <default>",
		},
		{
			name: "extended", files: map[string]string{"mine.yml": "extends: nord\n", "child.yml": "extends: mine\n"},
			inUse: "nord", del: "mine", wantTheme: "nord",
			wantNote: "Breaks <child>.",
		},
		{
			name: "replaces_builtin", files: map[string]string{"nord.yml": "extends: gruvbox\n"},
			inUse: "nord", del: "nord", wantTheme: "nord",
			wantNote:   "It will be replaced by the built-in <nord>.",
			wantResult: "replaced by the built-in <nord>",
		},
		{
			name:  "yaml_too",
			files: map[string]string{"mine.yml": "extends: gruvbox\n", "mine.yaml": "extends: nord\n"},
			inUse: "mine", del: "mine", wantTheme: "mine",
			wantNote:   "It will be replaced by <mine.yaml>.",
			wantResult: "replaced by <mine.yaml>",
		},
		{
			name: "parent_broken", files: map[string]string{"child.yml": "extends: mine\n", "mine.yml": "styles: [\n"},
			inUse: "nord", del: "child", wantTheme: "nord",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := noLockWaitContext(t)
			tr := testrun.New(ctx, t, nil).Hush()
			store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
			require.True(t, ok)
			dir := filepath.Join(filepath.Dir(store.Path), "themes")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			for name, data := range tc.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600))
			}
			require.NoError(t, tr.Exec("config", "theme", "set", tc.inUse))

			restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
				func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
					// Themes have the style of names in the list, and files their own.
					name, file := cfg.Pr.Name.Sprint, cfg.Pr.Location.Sprint
					styled := strings.NewReplacer("<default>", name("default"), "<child>", name("child"),
						"<nord>", name("nord"), "<mine.yaml>", file("mine.yaml"))
					i := slices.IndexFunc(cfg.Items, func(it themebrowse.Item) bool { return it.Name == tc.del })
					require.GreaterOrEqual(t, i, 0)
					require.Equal(t, styled.Replace(tc.wantNote), cfg.Items[i].DeleteNote)
					for _, it := range cfg.Items {
						require.Equal(t, it.User, it.DeletePath != "", it.Name)
					}

					// Another command changes the config while the browser is open.
					src := source.Source{
						Handle: "@new", Type: drivertype.Pg, Location: location.Parse(drivertype.Pg, "postgres://localhost/new"),
					}
					testrun.New(ctx, t, tr).Add(src)

					require.Equal(t, cfg.LoadedState, cfg.State())
					// If another command has the config lock, nothing is deleted.
					lock, err := tr.Run.ConfigStore.Lockfile()
					require.NoError(t, err)
					release := lockfiletest.Hold(t, lock.String())
					_, err = cfg.Delete(cfg.Items[i])
					require.ErrorIs(t, err, lockfile.ErrBusy)
					require.FileExists(t, cfg.Items[i].DeletePath)
					release()

					result, err := cfg.Delete(cfg.Items[i])
					require.NoError(t, err)
					require.Equal(t, styled.Replace(tc.wantResult), result)
					require.NotEqual(t, cfg.LoadedState, cfg.State())

					items, _, err := cfg.Reload()
					require.NoError(t, err)
					for _, it := range items {
						require.Equal(t, it.Name == tc.wantTheme, it.Active, it.Name)
					}
					return "", nil
				})
			defer restore()
			tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
			require.NoError(t, tr.Exec("config", "theme", "browse"))

			require.NoFileExists(t, filepath.Join(dir, tc.del+".yml"))
			ents, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, ents, len(tc.files)-1, "only one file is deleted")
			tr = testrun.New(ctx, t, tr)
			require.Equal(t, tc.wantTheme, cli.OptTheme.Get(tr.Run.Config.Options))
			_, err = tr.Run.Config.Collection.Get("@new")
			require.NoError(t, err, "the other command's change is kept")
		})
	}
}

// TestCmdConfigThemeBrowse_chooseKeepsConfig checks that choosing a theme
// keeps changes made to the config by other commands while the browser was
// open.
func TestCmdConfigThemeBrowse_chooseKeepsConfig(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := noLockWaitContext(t)
	tr := testrun.New(ctx, t, nil).Hush()
	require.NoError(t, tr.Exec("config", "theme", "set", "nord"))
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(context.Context, io.Reader, io.Writer, themebrowse.Config) (string, error) {
			testrun.New(ctx, t, tr).Add(
				source.Source{
					Handle: "@new", Type: drivertype.Pg, Location: location.Parse(drivertype.Pg, "postgres://localhost/new"),
				},
			)
			return "contrast", nil
		})
	defer restore()
	require.NoError(t, tr.Exec("config", "theme", "browse"))

	tr = testrun.New(ctx, t, tr)
	require.Equal(t, "contrast", cli.OptTheme.Get(tr.Run.Config.Options))
	_, err := tr.Run.Config.Collection.Get("@new")
	require.NoError(t, err, "the source added meanwhile is kept")
}

// TestCmdConfigThemeBrowse_deleteFails checks that if a theme in use can't be
// deleted, or the config can't be saved, both stay as they were.
func TestCmdConfigThemeBrowse_deleteFails(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")

	for _, tc := range []struct {
		name string
		// prepare makes the delete fail.
		prepare func(t *testing.T, cfgPath, themePath string)
		// check checks the error, which the browser shows on one row.
		check func(t *testing.T, err error, themePath string)
	}{
		{
			name: "save",
			prepare: func(t *testing.T, cfgPath, _ string) {
				t.Helper()
				// Loading the config tolerates this value, but saving doesn't.
				data, err := os.ReadFile(cfgPath)
				require.NoError(t, err)
				changed := strings.Replace(string(data), "theme: mine", "theme: mine\n  format: bogus", 1)
				require.NotEqual(t, string(data), changed)
				require.NoError(t, os.WriteFile(cfgPath, []byte(changed), 0o600))
			},
			check: func(t *testing.T, err error, _ string) {
				t.Helper()
				require.ErrorContains(t, err, "reset theme option")
			},
		},
		{
			name: "remove",
			prepare: func(t *testing.T, _, themePath string) {
				t.Helper()
				// A dir with a file in it can't be removed.
				require.NoError(t, os.Remove(themePath))
				require.NoError(t, os.Mkdir(themePath, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(themePath, "x"), nil, 0o600))
			},
			check: func(t *testing.T, err error, themePath string) {
				t.Helper()
				// Only the reason, such as "directory not empty": the browser's
				// text names the file, and the preview pane shows its path.
				_, reason, ok := strings.Cut(os.Remove(themePath).Error(), themePath+": ")
				require.True(t, ok)
				require.EqualError(t, err, reason)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := noLockWaitContext(t)
			tr := testrun.New(ctx, t, nil).Hush()
			writeUserTheme(t, tr, "mine", "extends: nord\n")
			require.NoError(t, tr.Exec("config", "theme", "set", "mine"))
			store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
			require.True(t, ok)

			restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
				func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
					i := slices.IndexFunc(cfg.Items, func(it themebrowse.Item) bool { return it.Name == "mine" })
					require.GreaterOrEqual(t, i, 0)
					tc.prepare(t, store.Path, cfg.Items[i].DeletePath)
					_, err := cfg.Delete(cfg.Items[i])
					tc.check(t, err, cfg.Items[i].DeletePath)
					_, err = os.Stat(cfg.Items[i].DeletePath)
					require.NoError(t, err, "it isn't deleted")
					return "", nil
				})
			defer restore()
			tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
			require.NoError(t, tr.Exec("config", "theme", "browse"))
			require.Equal(t, "mine", cli.OptTheme.Get(tr.Run.Config.Options))
			data, err := os.ReadFile(store.Path)
			require.NoError(t, err)
			require.Contains(t, string(data), "theme: mine")
		})
	}
}

// TestCmdConfigThemeBrowse_dirFails checks the errors from creating a theme and
// from reading the themes again when the themes dir can't be used. They don't
// have the dir's path, which would push the reason off the end of the browser's
// notice.
func TestCmdConfigThemeBrowse_dirFails(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := context.Background()
	tr := testrun.New(ctx, t, nil).Hush().UseColorEnv()
	store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
	require.True(t, ok)
	dir := filepath.Join(filepath.Dir(store.Path), "themes")

	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			// The dir doesn't exist yet. Put a file in its place.
			require.NoError(t, os.WriteFile(dir, nil, 0o600))
			_, reason, ok := strings.Cut(os.MkdirAll(dir, 0o700).Error(), dir+": ")
			require.True(t, ok)
			_, _, err := cfg.Create()
			require.EqualError(t, err, reason)
			if runtime.GOOS != "windows" {
				// On Windows, Go reports this as a missing dir, which isn't an error.
				_, _, err = cfg.Reload()
				require.EqualError(t, err, "read themes dir: "+reason)
			}
			return "", nil
		})
	defer restore()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
}

// TestCmdConfigThemeBrowse_configChanged checks that a reload picks up a theme
// set by another command: which theme is active, and what deleting it does.
func TestCmdConfigThemeBrowse_configChanged(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	ctx := noLockWaitContext(t)
	tr := testrun.New(ctx, t, nil).Hush()
	writeUserTheme(t, tr, "mine", "extends: nord\n")
	require.NoError(t, tr.Exec("config", "theme", "set", "nord"))

	restore := cli.SetThemeBrowserForTest(func(io.Writer) bool { return true },
		func(_ context.Context, _ io.Reader, _ io.Writer, cfg themebrowse.Config) (string, error) {
			require.NoError(t, testrun.New(ctx, t, tr).Hush().Exec("config", "theme", "set", "mine"))
			items, _, err := cfg.Reload()
			require.NoError(t, err)
			for _, it := range items {
				require.Equal(t, it.Name == "mine", it.Active, it.Name)
				if it.Name == "mine" {
					require.Equal(t, "In use (switches to default).", ansi.Strip(it.DeleteNote))
				}
			}
			return "", nil
		})
	defer restore()
	tr = testrun.New(ctx, t, tr).Hush().UseColorEnv()
	require.NoError(t, tr.Exec("config", "theme", "browse"))
}
