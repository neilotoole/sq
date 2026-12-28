package cli

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDetectBackgroundNow checks that the theme browser's background is
// settled before it starts: a background that startup didn't detect (as for
// a theme with colors for one background only) is detected and saved, and
// one that was detected is kept.
func TestDetectBackgroundNow(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	ru := &run.Run{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	o := options.Options{}

	ru.ThemeBackground = &termz.Background{Method: "pinned"}
	detectBackgroundNow(ru, o)
	require.NotNil(t, ru.ThemeBackground)
	require.True(t, isDetected(ru.ThemeBackground.Method), ru.ThemeBackground.Method)

	ru.ThemeBackground = nil
	detectBackgroundNow(ru, o)
	require.NotNil(t, ru.ThemeBackground)

	detected := &termz.Background{Method: "osc11", Light: true}
	ru.ThemeBackground = detected
	detectBackgroundNow(ru, o)
	require.Same(t, detected, ru.ThemeBackground)
}

// TestNoUserThemes checks the browser's pane for when there are no user
// themes: the guide's link text is a URL, the text above the example says how
// to create it and edit it, and the example is a block of colored YAML on its
// own background.
func TestNoUserThemes(t *testing.T) {
	t.Parallel()

	for _, color := range []bool{true, false} {
		pr := output.NewPrinting()
		pr.EnableColor(color)
		item := noUserThemes()
		// At 80 columns the pane has room for the full schema comment.
		const width = 62
		example := ownThemeExample("gruvbox", []theme.Background{theme.Dark, theme.Light})
		shade := browse.Shade(theme.Dark, colorz.DepthTrue)
		body := noUserThemesBody(pr, shade, "~/.config/sq/themes", example, true, true, width)

		// The example's block has spaces at the end of its rows.
		plain := regexp.MustCompile(` +\n`).ReplaceAllString(ansi.Strip(body)+"\n", "\n")
		sep := string(filepath.Separator)
		require.Contains(t, plain, "Guide:       "+ownThemeText+"\nTheme dir:   ~/.config/sq/themes"+sep+"\n",
			"the guide is above the theme dir")
		const intro = "\nPress c to create personal.yml, then e to edit it:\n"
		require.Contains(t, plain, intro)
		// The example is exactly as saved, including the editor directive,
		// with two empty rows between it and the text that introduces it. Its
		// block on the shade also has an empty row at the top and bottom.
		indent, edge := "  ", ""
		if color {
			indent, edge = " ", "\n" // There's room for one column of padding.
		}
		indented := indent + strings.ReplaceAll(strings.TrimSuffix(example, "\n"), "\n", "\n"+indent)
		require.Contains(t, indented, indent+"# $schema: https://sq.io/jsonschema/latest/theme.schema.json\n"+indent+"title:")
		require.True(t, strings.HasSuffix(plain, intro+"\n\n"+edge+indented+"\n"+edge), "%s", plain)
		// An 80x24 terminal has 18 rows for the pane.
		require.LessOrEqual(t, strings.Count(body, "\n")+1, 18)
		// No line is wider than the theme browser shows in full at 80
		// columns (TestModel_starterPreview in package themebrowse).
		for _, line := range strings.Split(body, "\n") {
			require.LessOrEqual(t, ansi.StringWidth(line), width, "line %q", line)
		}
		require.Equal(t, "Create your own themes by adding YAML files to sq's themes directory.", item.Description)

		if color {
			require.Contains(t, body, browse.Restyle(pr, pr.Key, 0, colorz.AttrBold)("title")+pr.Punc.Sprint(":")+
				pr.String.Sprint(" Personal"), "the example has YAML colors, but its keys aren't bold")
			require.Contains(t, body, pr.Muted.Sprint("# $schema: https://sq.io/jsonschema/latest/theme.schema.json"))

			// The example and the empty rows above and below it are a block
			// on the shade, as wide as the pane here.
			bg := string(colorz.NewStyle(colorz.Spec{Bg: shade}).Seqs().Prefix)
			require.Equal(t, strings.Count(example, "\n")+2, strings.Count(body, bg))
			_, block, ok := strings.Cut(body, "\n\n\n"+bg)
			require.True(t, ok, "it's below two blank rows")
			for _, line := range strings.Split(bg+block, "\n") {
				require.True(t, strings.HasPrefix(line, bg), "%q", line)
				require.Regexp(t, ` \x1b\[(0|49)m$`, line, "it's on the shade to the end")
				require.Equal(t, width, ansi.StringWidth(line), "%q", line)
			}
			require.Contains(t, body, "\x1b]8;;"+ownThemeURL, "the link text links to the docs")
		} else {
			require.Equal(t, plain, body+"\n")
		}
	}
}

// TestNoUserThemes_intro checks the text above the example: what it says with
// and without an editor, or if a theme can't be created; and its styles, also if
// it wraps, with the keys bold, as in the help line, and the file name like the
// theme dir.
func TestNoUserThemes_intro(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(true)
	keyC, keyE, file := boldKey(pr, "c"), boldKey(pr, "e"), browse.Quiet(pr, pr.Location)("personal.yml")
	for _, tc := range []struct {
		want               []string
		styled             []string
		canCreate, canEdit bool
		width              int
	}{
		{
			canCreate: true, canEdit: true, width: 50,
			want:   []string{"Press c to create personal.yml, then e to edit it:"},
			styled: []string{" " + keyC + " ", " " + file, " " + keyE + " "},
		},
		{
			canCreate: true, canEdit: true, width: 36,
			want:   []string{"Press c to create personal.yml, then", "e to edit it:"},
			styled: []string{" " + keyC + " ", " " + file, "\n" + keyE + " "},
		},
		{
			canCreate: true, width: 62,
			want:   []string{"Press c to create personal.yml, then edit the file:"},
			styled: []string{" " + keyC + " ", " " + file},
		},
		{
			canEdit: true, width: 62,
			want:   []string{"For example, personal.yml:"},
			styled: []string{" " + file},
		},
	} {
		body := noUserThemesBody(pr, colorz.Color{}, "", "# directive\ntitle: x\n", tc.canCreate, tc.canEdit, tc.width)
		_, body, _ = strings.Cut(body, "\n\n") // The guide's link.
		intro, _, _ := strings.Cut(body, "\n\n")
		require.Equal(t, tc.want, strings.Split(ansi.Strip(intro), "\n"), "%+v", tc)
		for _, s := range tc.styled {
			require.Contains(t, "\n"+intro, s, "%+v", tc)
		}
	}
}

// TestNoUserThemes_shade checks that the example's block has two columns of
// padding on each side in a wide enough pane, or one if there's no room for
// two, and an empty row at the top. Without a shade, the example is only
// indented.
func TestNoUserThemes_shade(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(true)
	example := ownThemeExample("default", []theme.Background{theme.Dark, theme.Light})
	const directive = "# $schema: https://sq.io/jsonschema/latest/theme.schema.json"
	for _, tc := range []struct {
		pad    string
		width  int
		depth  colorz.Depth
		shaded bool
	}{
		{pad: " ", width: 62, depth: colorz.DepthTrue, shaded: true},
		{pad: " ", width: 63, depth: colorz.Depth256, shaded: true},
		{pad: "  ", width: 64, depth: colorz.DepthTrue, shaded: true},
		{pad: "  ", width: 100, depth: colorz.Depth256, shaded: true},
		{pad: "  ", width: 62, depth: colorz.Depth16},
		{pad: "  ", width: 100, depth: colorz.Depth16},
	} {
		body := noUserThemesBody(pr, browse.Shade(theme.Light, tc.depth), "~/themes", example, true, true, tc.width)
		require.Equal(t, tc.shaded, strings.Contains(body, "\x1b[48;"), "%+v", tc)
		first := tc.pad + directive
		if tc.shaded {
			first += tc.pad
			first = strings.Repeat(" ", len(first)) + "\n" + first
		}
		require.Contains(t, ansi.Strip(body), " edit it:\n\n\n"+first+"\n", "%+v", tc)
	}
}

// TestExampleYAML checks that the example theme has the colors of sq's YAML
// output, except that its keys aren't bold, and its punctuation has the theme's
// style for it. A theme might have no style for some values: they stay plain.
func TestExampleYAML(t *testing.T) {
	t.Parallel()
	const src = "title: Personal\ndark:\n  styles:\n    header: { fg: 16, attrs: [bold, underline] }"
	loader := theme.NewLoader("")
	for _, name := range []string{"default", "contrast", "nord", "no-string-style"} {
		th, err := loader.Load(strings.Replace(name, "no-string-style", "default", 1))
		require.NoError(t, err)
		pr := output.NewPrinting()
		pr.SetTheme(theme.NewPalette(th, theme.Dark, colorz.DepthTrue))
		pr = pr.Scoped(theme.ScopeYAML)
		if name == "no-string-style" {
			pr.String = colorz.NewStyle(colorz.Spec{})
		}
		pr.EnableColor(true)
		got := exampleYAML(pr, src)
		require.Equal(t, src, ansi.Strip(strings.Join(got, "\n")), name)

		key, value, punc := browse.Restyle(pr, pr.Key, 0, colorz.AttrBold), pr.String.Sprint, pr.Punc.Sprint
		// Which style a space has makes no difference.
		require.Equal(t, key("header")+punc(":")+punc("{")+key("fg")+punc(":")+pr.Number.Sprint("16")+punc(",")+
			key("attrs")+punc(":")+punc("[")+value("bold")+punc(",")+value("underline")+punc("]")+punc("}"),
			strings.ReplaceAll(got[3], " ", ""), name)

		pr.EnableColor(false)
		require.Equal(t, src, strings.Join(exampleYAML(pr, src), "\n"), name)
	}
}

// TestNoUserThemes_narrow checks that in a pane too narrow for the guide's
// URL beside its label, the URL is on the line below, in full.
func TestNoUserThemes_narrow(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	const width = 42
	example := ownThemeExample("default", []theme.Background{theme.Dark, theme.Light})
	body := noUserThemesBody(pr, colorz.Color{}, "~/.config/sq/themes", example, true, true, width)
	require.Contains(t, body, "Guide:\n  "+ownThemeText+"\n")
	require.Contains(t, body, "\nPress c to create personal.yml, then e to\nedit it:\n")
	before, _, ok := strings.Cut(body, "\n  title:")
	require.True(t, ok)
	require.NotContains(t, before, "$schema:", "a partial directive would mislead editors")
	require.Contains(t, strings.ReplaceAll(before, "\n  # ", ""), "https://sq.io/jsonschema/latest/theme.schema.json")
	for _, line := range strings.Split(before, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), width, "line %q", line)
	}
	require.Contains(t, noUserThemesBody(pr, colorz.Color{}, "~/.config/sq/themes", example, true, true, 56),
		"Guide:       "+ownThemeText+"\n")
}

// TestNoUserThemes_copy checks that the starter fits the preview width
// and can be copied as valid YAML with the same settings as the file.
func TestNoUserThemes_copy(t *testing.T) {
	t.Parallel()
	// A break at the hyphen would change the name to "rose- pine".
	example := ownThemeExample("rose-pine", []theme.Background{theme.Dark, theme.Light})
	for width := 18; width <= 72; width++ {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			t.Parallel()
			pr := output.NewPrinting()
			pr.EnableColor(true)
			shade := browse.Shade(theme.Dark, colorz.DepthTrue)
			body := ansi.Strip(noUserThemesBody(pr, shade, "~/.config/sq/themes", example, true, true, width))
			// A 48x24 terminal leaves 46 columns and 18 rows for the
			// starter. Narrower terminals can need more rows.
			if width >= 46 {
				require.LessOrEqual(t, strings.Count(body, "\n")+1, 18)
			}
			comment := strings.Index(body, "# ")
			require.NotEqual(t, -1, comment)
			copied := body[strings.LastIndex(body[:comment], "\n")+1:]
			rows := strings.Split(copied, "\n")
			for _, line := range rows {
				require.LessOrEqual(t, ansi.StringWidth(line), width, "line %q", line)
				require.Equal(t, ansi.StringWidth(rows[0]), ansi.StringWidth(line), "line %q", line)
			}

			require.Empty(t, theme.ParseFile("personal", []byte(copied)).Problems)
			require.YAMLEq(t, example, copied)
			if width >= 62 {
				require.Contains(t, copied, "# $schema: https://sq.io/jsonschema/latest/theme.schema.json ")
			}
		})
	}
}

// TestTildePath checks that a path is shortened with "~" and shown only as
// visible characters.
func TestTildePath(t *testing.T) {
	t.Parallel()
	home := filepath.Join(string(filepath.Separator)+"home", "alice")
	require.Equal(t, "~"+string(filepath.Separator)+"x.yml", tildePath(home, filepath.Join(home, "x.yml")))
	require.Equal(t, "/tmp/a·b·", tildePath(home, "/tmp/a\nb\x1b"))
}

// TestDetailPath checks that a long path in the browser's details wraps
// under its value column rather than being cut, and that a suffix goes on
// its own line when it doesn't fit.
func TestDetailPath(t *testing.T) {
	t.Parallel()
	plain := func(s string) string { return s }
	const path = "/tmp/sq-theme-walkthrough/themes/broken-example.yml"

	got := detailPath(plain, "Source", path, plain, "", nil, 47)
	require.Equal(t, []string{
		"Source:      /tmp/sq-theme-walkthrough/themes/",
		"             broken-example.yml",
	}, got)

	// A suffix that doesn't fit goes on its own line, without its leading
	// space, even when styled.
	styled := func(s string) string { return "<" + s + ">" }
	got = detailPath(plain, "Source", path, plain, " (replaces the built-in)", styled, 47)
	require.Equal(t, "             <(replaces the built-in)>", got[len(got)-1])

	got = detailPath(plain, "Source", "~/.config/sq/themes/nord.yml", plain, " (replaces the built-in)", plain, 80)
	require.Equal(t, []string{"Source:      ~/.config/sq/themes/nord.yml (replaces the built-in)"}, got)

	// Too narrow for the path beside the label: it goes below, in full.
	got = detailPath(plain, "Source", "/tmp/themes/x.yml", plain, "", nil, 18)
	require.Equal(t, []string{"Source:", "/tmp/themes/x.yml"}, got)
	got = detailPath(plain, "Source", "/tmp/themes/x.yml", plain, "", nil, 10)
	require.Equal(t, []string{"Source:", "/tmp/", "themes/", "x.yml"}, got)
}

// TestBrokenTheme checks the headline, fix, detail and file for each way a
// user theme can be broken, using the theme loader's own errors. A problem
// in a theme it extends names that theme, and that theme's file.
func TestBrokenTheme(t *testing.T) {
	dir := tu.TempDir(t)
	write := func(name, data string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yml"), []byte(data), 0o600))
	}
	path := func(name string) string { return filepath.Join(dir, name+".yml") }
	write("yamlbad", "styles: [\n")
	write("noparent", "extends: nosuch\n")
	write("cyc1", "extends: cyc2\n")
	write("cyc2", "extends: cyc1\n")
	write("badparent", "extends: yamlbad\n")
	write("noparentchild", "extends: noparent\n")
	write("cycchild", "extends: cyc1\n")

	for name, want := range map[string]struct{ headline, fix, detail, path string }{
		"yamlbad": {
			"This theme file is broken and can't be used.", "Fix the file", "line 1, column 9: invalid YAML: ",
			path("yamlbad"),
		},
		"noparent": {
			"This theme can't be used: the theme it extends doesn't exist.", "Fix its extends line",
			"extends: theme nosuch not found", path("noparent"),
		},
		"cyc1": {
			"This theme can't be used: its extends chain loops back on itself.", "Fix its extends line",
			"extends: cycle at theme", path("cyc1"),
		},
		"badparent": {
			"This theme can't be used: the theme it extends, yamlbad, is broken.", "Fix that theme",
			"theme yamlbad: line 1, column 9: invalid YAML: ", path("yamlbad"),
		},
		"noparentchild": {
			"This theme can't be used: the theme it extends, noparent, is broken.", "Fix that theme",
			"theme noparent: extends: theme nosuch not found", path("noparent"),
		},
		"cycchild": {
			"This theme can't be used: the theme it extends, cyc1, is broken.", "Fix that theme",
			"extends: cycle at theme cyc1", path("cyc1"),
		},
	} {
		_, err := theme.NewLoader(dir).Load(name)
		require.Error(t, err, name)
		headline, fix, detail, gotPath := brokenTheme(name, path(name), err)
		require.Equal(t, want.headline, headline, name)
		require.Equal(t, want.fix, fix, name)
		require.True(t, strings.HasPrefix(detail, want.detail), "%s: %q", name, detail)
		require.Equal(t, want.path, gotPath, name)
	}

	locked := "/home/alice/.config/sq/themes/locked.yml"
	readErr := &theme.ReadError{Name: "locked", Path: locked, Err: fs.ErrPermission}
	headline, fix, detail, gotPath := brokenTheme("locked", locked, readErr)
	require.Equal(t, "This theme file can't be read.", headline)
	require.Equal(t, "Fix the file", fix)
	require.Equal(t, "permission denied", detail)
	require.Equal(t, locked, gotPath)

	headline, fix, detail, gotPath = brokenTheme("child", "/home/alice/.config/sq/themes/child.yml", readErr)
	require.Equal(t, "This theme can't be used: the theme it extends, locked, can't be read.", headline)
	require.Equal(t, "Fix that theme", fix)
	require.Equal(t, "read theme locked: permission denied", detail)
	require.Equal(t, locked, gotPath)

	// A user theme extending the built-in theme of its own name: a problem
	// in the built-in is the parent's, though the names are the same.
	mine := "/home/alice/.config/sq/themes/nord.yml"
	builtinErr := &theme.BrokenError{File: &theme.File{Name: "nord", Builtin: true}}
	headline, fix, _, gotPath = brokenTheme("nord", mine, builtinErr)
	require.Equal(t, "This theme can't be used: the theme it extends, nord, is broken.", headline)
	require.Equal(t, "Fix that theme", fix)
	require.Equal(t, mine, gotPath)
}

// TestBrokenThemePane_parent checks that the pane for a theme whose parent
// has the problem shows the parent's file, not the theme's own.
func TestBrokenThemePane_parent(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "child.yml"), []byte("extends: parent\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "parent.yml"), []byte("extends: nosuch\n"), 0o600))
	loader := theme.NewLoader(dir)
	entries, err := loader.List()
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name != "child" {
			continue
		}
		info, _, err := themeInfo(loader, e, "")
		require.Error(t, err)
		got := brokenThemePane(pr, info, err, "", false, 200)
		require.Contains(t, got, "the theme it extends, parent, is broken.")
		require.Contains(t, got, filepath.Join(dir, "parent.yml"))
		require.NotContains(t, got, filepath.Join(dir, "child.yml"))
		return
	}
	t.Fatal("no entry for child")
}

// TestBrokenThemePane_loadedData checks that the lines around an error are
// from the file as it was loaded: if it's changed since, the error's
// position still matches the lines shown.
func TestBrokenThemePane_loadedData(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	info, err := brokenThemeErr(t, "cobalt", "title: Cobalt\nstyles: [\n")
	require.NoError(t, os.WriteFile(info.Path, []byte("title: Fixed\n"), 0o600))
	got := brokenThemePane(pr, info, err, "", false, 200)
	require.Contains(t, got, "1 │ title: Cobalt")
	require.NotContains(t, got, "Fixed")
}

// brokenThemeErr loads theme name, written to a themes dir as data, and
// returns its info and the error loading it.
func brokenThemeErr(t *testing.T, name, data string) (output.ThemeInfo, error) {
	t.Helper()
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yml"), []byte(data), 0o600))
	loader := theme.NewLoader(dir)
	entries, err := loader.List()
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name == name {
			info, th, err := themeInfo(loader, e, "")
			require.Nil(t, th)
			require.Error(t, err)
			return info, err
		}
	}
	t.Fatalf("no entry for %s", name)
	return output.ThemeInfo{}, nil
}

// TestBrokenThemePane checks the layout of a broken theme's preview pane:
// the headline, the file, the error with its position and the lines around
// it, and how to see a fix.
func TestBrokenThemePane(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	info, err := brokenThemeErr(t, "cobalt",
		"title: Cobalt\nstyles:\n  header: { fg: red\n  key: { fg: blue }\n")
	got := brokenThemePane(pr, info, err, "", false, 200)
	require.Equal(t, strings.Join([]string{
		"This theme file is broken and can't be used.",
		"",
		"  " + info.Path,
		"",
		"",
		"ERROR",
		"",
		"  line 4, column 3: invalid YAML: ',' or '}' must be specified",
		"",
		"    2 │ styles:",
		"    3 │   header: { fg: red",
		"  > 4 │   key: { fg: blue }",
		"      │   ^",
		"",
		"",
		"Fix the file. The preview updates when you save it.",
	}, "\n"), got)
}

// TestBrokenThemePane_noPosition checks a broken theme whose error has no
// position, such as a missing parent theme: no lines from the file are
// shown.
func TestBrokenThemePane_noPosition(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	info, err := brokenThemeErr(t, "orphan", "extends: nosuch\n")
	got := brokenThemePane(pr, info, err, "", false, 70)
	require.Contains(t, got, "This theme can't be used: the theme it extends doesn't exist.")
	require.NotContains(t, got, "│")
	require.Contains(t, got, "Fix its extends line. The preview updates when you save it.")
}

// TestErrorContext checks the lines shown around an error: a tab is shown
// as an arrow so it's visible and the caret lines up, and an error past the
// last line is marked after it.
func TestErrorContext(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	require.Equal(t, []string{
		"    1 │ styles:",
		"  > 2 │ →header: { fg: red }",
		"      │ ^",
	}, errorContext(pr, []byte("styles:\n\theader: { fg: red }\n"), 2, 1, 200))
	require.Equal(t, []string{
		"    1 │ styles: [",
		"  > 2 │ ",
		"      │ ^",
	}, errorContext(pr, []byte("styles: [\n"), 2, 1, 200))
}

// TestErrorContext_files checks the lines shown around an error in files
// that aren't plain ASCII with Unix line endings, and around an error at
// the end of a file.
func TestErrorContext_files(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	for name, tc := range map[string]struct {
		data      string
		line, col int
		want      []string
	}{
		// Windows line endings aren't shown.
		"crlf": {"title: x\r\nstyles: [\r\n", 2, 9, []string{
			"    1 │ title: x",
			"  > 2 │ styles: [",
			"      │         ^",
		}},
		// The caret is under the character, after two-cell characters.
		"wide": {"日本: [\n", 1, 5, []string{
			"  > 1 │ 日本: [",
			"      │       ^",
		}},
		// A lone carriage return is a line break, as the parser counts
		// lines.
		"cr": {"title: x\rstyles: [\r", 2, 9, []string{
			"    1 │ title: x",
			"  > 2 │ styles: [",
			"      │         ^",
		}},
		// Blank lines at the end of a file are lines. The position is the
		// parser's, for an unclosed bracket.
		"blank-end": {"a: 1\nb: 2\nc: 3\nstyles: [\n\n", 4, 9, []string{
			"    2 │ b: 2",
			"    3 │ c: 3",
			"  > 4 │ styles: [",
			"      │         ^",
			"    5 │ ",
		}},
		// A line past the last is marked after the last lines, without
		// counting up to it.
		"past-end": {"a: 1\nb: 2\nc: 3\n", 100000000, 1, []string{
			"            2 │ b: 2",
			"            3 │ c: 3",
			"  > 100000000 │ ",
			"              │ ^",
		}},
	} {
		require.Equal(t, tc.want, errorContext(pr, []byte(tc.data), tc.line, tc.col, 200), name)
	}
}

// TestErrorContext_shift checks that a caret past the pane's right edge is
// brought into view, with the lines shifted left by the same cells.
func TestErrorContext_shift(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	data := "styles:\n  header: { fg: red, bg: blue, attrs: [bold], other: { fg: green, x ]\n"
	got := errorContext(pr, []byte(data), 2, 69, 40)
	require.Len(t, got, 3)
	for _, l := range got {
		require.LessOrEqual(t, ansi.StringWidth(l), 40, l)
	}
	require.True(t, strings.HasSuffix(got[2], "^"), got[2])
	caret := ansi.StringWidth(got[2]) - 1
	// The marked line's character under the caret is the error's.
	require.Equal(t, "]", ansi.Cut(got[1], caret, caret+1))
	require.Contains(t, got[1], "…")

	// A two-cell character cut in half by the shift is left out, so the
	// caret is still under the error's character.
	data = strings.Repeat("日", 30) + "x]\n"
	got = errorContext(pr, []byte(data), 1, 32, 40)
	require.Len(t, got, 2)
	caret = ansi.StringWidth(got[1]) - 1
	require.Equal(t, "]", ansi.Cut(got[0], caret, caret+1), got[0])
	require.LessOrEqual(t, ansi.StringWidth(got[0]), 40)

	// The caret isn't left in the pane's last cell, which the browser cuts
	// to "…" for a longer line.
	room := 40 - ansi.StringWidth("  > 1 │ ")
	data = strings.Repeat("a", room-1) + "[value\n"
	got = errorContext(pr, []byte(data), 1, room, 40)
	caret = ansi.StringWidth(got[1]) - 1
	require.Less(t, caret, 40-1)
	require.Equal(t, "[", ansi.Cut(got[0], caret, caret+1), got[0])
}

// TestBrokenThemePane_styles checks the pane's emphasis: the headline in
// the error style, and the error itself in the error style, quieted.
func TestBrokenThemePane_styles(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(true)
	info, err := brokenThemeErr(t, "cobalt", "styles: [\n")
	got := brokenThemePane(pr, info, err, "", false, 70)
	require.Contains(t, got, pr.Error.Sprint("This theme file is broken and can't be used."))
	quietError := browse.Quiet(pr, pr.Error)
	require.Contains(t, got, "  "+quietError("line 1, column 9: invalid YAML: sequence end token ']' not found"))
	require.Contains(t, got, pr.Error.Sprint(">"))
}

// TestBrokenThemePane_files checks the pane for files that aren't the
// theme they should be: nothing from the file reaches the terminal as a
// control character, and several problems are listed one per line, up to
// three.
func TestBrokenThemePane_files(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)

	bin := make([]byte, 0, 512)
	for i := range 512 {
		bin = append(bin, byte(i))
	}
	big := []string{"title: Big", "styles:"}
	for i := range 300 {
		big = append(big, fmt.Sprintf("  el%d: { fg: red }", i))
	}
	big[150] = "  broken: { fg: red"

	for name, tc := range map[string]struct {
		data string
		want []string
	}{
		"binary": {string(bin), []string{"line 1: theme file must be a YAML mapping", "> 1 │"}},
		"csv": {"id,name\n1,PENELOPE\n", []string{
			"line 1: theme file must be a YAML mapping", "> 1 │ id,name", "  2 │ 1,PENELOPE",
		}},
		"json-array": {`[{"id": 1}]` + "\n", []string{"line 1: theme file must be a YAML mapping"}},
		"big": {strings.Join(big, "\n") + "\n", []string{
			"line 152, column 3: invalid YAML", "  150 │   el147: { fg: red }", "> 152 │",
		}},
		"several": {"title: [1]\ndescription: [2]\nextends: \"Bad Name\"\nstyles: 7\n", []string{
			"ERRORS\n\n  line 1: title: must be a string\n  line 2: description: must be a string\n" +
				"  line 3: extends: invalid theme name \"Bad Name\"\n  and 1 more\n",
			"> 1 │ title: [1]",
		}},
	} {
		info, err := brokenThemeErr(t, "x", tc.data)
		got := brokenThemePane(pr, info, err, "", false, 200)
		for _, want := range tc.want {
			require.Contains(t, got, want, name)
		}
		for _, r := range got {
			require.True(t, r == '\n' || !unicode.IsControl(r), "%s: control character %q", name, r)
		}
		require.True(t, utf8.ValidString(got), name)
	}
}

// TestWithoutPath checks that an error about one of the given files loses its
// path, and nothing else, and that any other error keeps it.
func TestWithoutPath(t *testing.T) {
	t.Parallel()
	const mine, cfg = "/home/alice/.config/sq/themes/mine.yml", "/home/alice/.config/sq/sq.yml"
	about := func(op, path string) error {
		return errz.Err(&fs.PathError{Op: op, Path: path, Err: fs.ErrPermission})
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{about("remove", mine), "permission denied"},
		{errz.Wrap(about("open", mine), "read themes dir"), "read themes dir: permission denied"},
		{about("open", cfg), "open " + cfg + ": permission denied"},
		{errz.Wrap(about("open", cfg), "reset theme option"), "reset theme option: open " + cfg + ": permission denied"},
		// Both parts of a combined error stay.
		{
			errz.Combine(about("remove", mine), errz.Wrap(about("open", cfg), "restore theme option")),
			"permission denied; restore theme option: open " + cfg + ": permission denied",
		},
		{errz.New("personal.yml already exists"), "personal.yml already exists"},
	} {
		require.EqualError(t, withoutPath(tc.err, "/home/alice/.config/sq/themes", mine), tc.want)
	}
	require.NoError(t, withoutPath(nil, mine))
}

// TestCreateOwnTheme checks that the browser's c key writes the example to
// personal.yml, creating the themes dir if need be, and never replaces a
// file, with either extension.
func TestCreateOwnTheme(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(tu.TempDir(t), "themes")
	example := ownThemeExample("gruvbox", []theme.Background{theme.Dark, theme.Light})
	path, err := createOwnTheme(dir, example)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "personal.yml"), path)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, example, string(data))
	require.Equal(t, 1, strings.Count(example, "# $schema:"))

	// The theme it writes loads, extending the theme in use.
	th, err := theme.NewLoader(dir).Load("personal")
	require.NoError(t, err)
	require.Equal(t, "gruvbox", th.Chain()[1].Name)

	require.NoError(t, os.WriteFile(path, []byte("title: Mine\n"), 0o600))
	_, err = createOwnTheme(dir, example)
	require.EqualError(t, err, "personal.yml already exists")
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "title: Mine\n", string(data), "the file isn't replaced")

	// A personal.yaml counts too: a new personal.yml would take its place.
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "personal.yaml"), []byte("title: Mine\n"), 0o600))
	_, err = createOwnTheme(dir, example)
	require.EqualError(t, err, "personal.yaml already exists")
	require.NoFileExists(t, path)
}

// TestOwnThemeBase checks the theme the example of a theme of your own
// extends, and the modes it changes: the theme in use and both modes, or
// for a theme with one mode only, that mode, so that the new theme keeps
// it; and the default for a theme in use that's gone. A theme made from
// the example has the coverage its base calls for: separate colors for a
// theme with both modes (including the default), and one mode for nord,
// and for sunny, a user theme with light mode only.
func TestOwnThemeBase(t *testing.T) {
	t.Parallel()
	const sunny = "light:\n  styles:\n    header: { fg: blue }\n"
	themesDir := func() string {
		dir := tu.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sunny.yml"), []byte(sunny), 0o600))
		return dir
	}
	loader := theme.NewLoader(themesDir())
	both := []theme.Background{theme.Dark, theme.Light}
	for _, tc := range []struct {
		inUse     string
		wantName  string
		wantModes []theme.Background
		wantCover theme.Coverage
	}{
		{"default", "default", both, theme.CoverageSeparate},
		{"gruvbox", "gruvbox", both, theme.CoverageSeparate},
		{"nord", "nord", []theme.Background{theme.Dark}, theme.CoverageDarkOnly},
		{"sunny", "sunny", []theme.Background{theme.Light}, theme.CoverageLightOnly},
		{"gone", "default", both, theme.CoverageSeparate},
	} {
		name, modes := ownThemeBase(loader, tc.inUse)
		require.Equal(t, tc.wantName, name, tc.inUse)
		require.Equal(t, tc.wantModes, modes, tc.inUse)

		dir := themesDir()
		path, err := createOwnTheme(dir, ownThemeExample(name, modes))
		require.NoError(t, err)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		first, _, _ := strings.Cut(string(data), "\n")
		require.Equal(t, "# $schema: https://sq.io/jsonschema/latest/theme.schema.json", first)
		th, err := theme.NewLoader(dir).Load("personal")
		require.NoError(t, err, tc.inUse)
		require.Equal(t, tc.wantCover, th.Coverage(), tc.inUse)
	}
	require.Contains(t, ownThemeExample("default", both), "dark:\n  styles:\n")
	require.Contains(t, ownThemeExample("default", both), "light:\n  styles:\n")
	light := ownThemeExample("sunny", []theme.Background{theme.Light})
	require.Contains(t, light, "description: Bold underlined headers.\n")
	require.Contains(t, light, "light:\n  styles:\n")
	require.NotContains(t, light, "dark:")
	dark := ownThemeExample("nord", []theme.Background{theme.Dark})
	require.Contains(t, dark, "description: Yellow headers.\n")
	require.NotContains(t, dark, "light:")
}

// TestNoUserThemes_noCreate checks the pane when there's no themes dir to
// create a theme in: no theme dir, and no c key, just the example.
func TestNoUserThemes_noCreate(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	example := ownThemeExample("default", []theme.Background{theme.Dark, theme.Light})
	body := noUserThemesBody(pr, colorz.Color{}, "", example, false, true, 56)
	require.NotContains(t, body, "Theme dir")
	require.NotContains(t, body, "Press c")
	require.Contains(t, body, "For example, personal.yml:")
	require.Contains(t, body, "https://sq.io/jsonschema/latest/theme.schema.json")
}

// TestThemeEditor checks the editor for the browser's e key: none if
// neither $SQ_EDITOR nor $EDITOR is set, $SQ_EDITOR before $EDITOR, and the
// editor's failure reported. An editor given as a shell command gets the
// file's path as one argument, even with a space in it.
func TestThemeEditor(t *testing.T) {
	t.Setenv("SQ_EDITOR", "")
	t.Setenv("EDITOR", "")
	require.Nil(t, themeEditor(), "no default editor, such as vi")
	t.Setenv("SQ_EDITOR", "  ")
	require.Nil(t, themeEditor(), "a blank editor is no editor")
	t.Setenv("SQ_EDITOR", "")
	if runtime.GOOS == "windows" {
		t.Skip("The editors below are POSIX commands.")
	}

	path := filepath.Join(tu.TempDir(t), "my themes", "personal.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("title: Personal\n"), 0o600))

	t.Setenv("EDITOR", "false")
	require.Error(t, themeEditor()(path), "the editor's failure is returned")

	t.Setenv("SQ_EDITOR", `sh -c 'echo "title: Edited" > "$0"'`)
	require.NoError(t, themeEditor()(path), "$SQ_EDITOR comes first")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "title: Edited\n", string(data))
}

// TestBrokenThemePane_edit checks that the pane for a broken theme says
// that e opens the file, if there's an editor for it.
func TestBrokenThemePane_edit(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	pr.EnableColor(false)
	info, err := brokenThemeErr(t, "cobalt", "styles: [\n")
	require.NotContains(t, brokenThemePane(pr, info, err, "", false, 70), "Press e")
	require.True(t, strings.HasSuffix(brokenThemePane(pr, info, err, "", true, 70),
		"Fix the file. The preview updates when you save it.\nPress e to open the file in your editor."))
}

// TestThemeFilesState checks that the state changes when a theme file is
// added, changed or removed, including through a symlink, and not for a
// hidden file or one that isn't a theme file.
func TestThemeFilesState(t *testing.T) {
	dir := filepath.Join(tu.TempDir(t), "themes")
	require.Empty(t, themeFilesState(""))
	last := themeFilesState(dir)
	require.Empty(t, last, "the dir doesn't exist")

	write := func(path, data string) {
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	}
	requireChange := func(want bool, msg string) {
		t.Helper()
		got := themeFilesState(dir)
		require.Equal(t, got, themeFilesState(dir), "it's stable")
		require.Equal(t, want, got != last, msg)
		last = got
	}

	require.NoError(t, os.Mkdir(dir, 0o700))
	mine := filepath.Join(dir, "mine.yml")
	write(mine, "extends: nord\n")
	requireChange(true, "added")
	write(filepath.Join(dir, ".mine.yml.swp"), "x")
	write(filepath.Join(dir, ".hidden.yml"), "x")
	write(filepath.Join(dir, "README.md"), "x")
	requireChange(false, "not theme files")

	// The same size, but a different time.
	later := time.Now().Add(time.Minute)
	require.NoError(t, os.Chtimes(mine, later, later))
	requireChange(true, "modified")
	require.NoError(t, os.Remove(mine))
	requireChange(true, "removed")

	if runtime.GOOS == "windows" {
		return // Symlinks can need extra permission.
	}
	target := filepath.Join(tu.TempDir(t), "dotfiles.yml")
	write(target, "extends: nord\n")
	require.NoError(t, os.Symlink(target, mine))
	requireChange(true, "symlink added")
	write(target, "extends: gruvbox\n")
	requireChange(true, "the symlink's target changed")
}

// TestDeleteThemeNote checks what the d key's question says about a theme, with
// the names of other themes styled as in the browser's list.
func TestDeleteThemeNote(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	name := pr.Name.Sprint
	require.NotEqual(t, "a", name("a"))
	for _, tc := range []struct {
		replacement string
		want        string
		extendedBy  []string
		inUse       bool
	}{
		{},
		{inUse: true, want: "In use (switches to " + name("default") + ")."},
		{extendedBy: []string{"a"}, want: "Breaks " + name("a") + "."},
		{
			inUse: true, extendedBy: []string{"a", "b"},
			want: "In use (switches to " + name("default") + "). Breaks 2 themes.",
		},
		{
			replacement: "the built-in nord", inUse: true, extendedBy: []string{"a"},
			want: "It will be replaced by the built-in nord.",
		},
	} {
		require.Equal(t, tc.want, deleteThemeNote(pr, tc.replacement, tc.inUse, tc.extendedBy))
	}
}

// TestThemeReplacement checks what takes the place of a deleted theme, styled:
// a file as in the rest of the browser's notice, and a built-in theme as in the
// list.
func TestThemeReplacement(t *testing.T) {
	t.Parallel()
	pr := output.NewPrinting()
	dir := tu.TempDir(t)
	write := func(name string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte("extends: nord\n"), 0o600))
		return path
	}
	require.Empty(t, themeReplacement(pr, "mine", write("mine.yml")))
	require.Equal(t, "the built-in "+pr.Name.Sprint("nord"), themeReplacement(pr, "nord", write("nord.yml")))
	write("mine.yaml")
	require.Equal(t, pr.Location.Sprint("mine.yaml"), themeReplacement(pr, "mine", filepath.Join(dir, "mine.yml")))
	if runtime.GOOS != "windows" { // It doesn't allow this in a file name.
		write("a\nb.yaml")
		require.Equal(t, pr.Location.Sprint("a·b.yaml"), themeReplacement(pr, "a\nb", write("a\nb.yml")))
	}
}
