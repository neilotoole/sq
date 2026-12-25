package tablew_test

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

// TestThemeWriter_Show_from checks that the FROM column is blank for an
// element the theme sets itself, and otherwise says where the style came from.
func TestThemeWriter_Show_from(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)

	info := output.ThemeInfo{Name: "mine", Coverage: "separate"}
	elements := []output.ThemeElement{
		{Key: "header", Origin: origin("mine", "header", false), Fg: "blue"},
		{Key: "label", Origin: origin("mine", "muted", false), Attrs: []string{"faint"}},
		{Key: "key", Origin: origin("nord", "key", true), Fg: "#81a1c1"},
		{Key: "hint", Origin: origin("nord", "muted", true), Fg: "#4c566a"},
		{Key: "sql.type", Origin: origin("mine", "sql.type", false)},
	}
	err := tablew.NewThemeWriter(buf, pr).Show(info, elements, output.ThemeTerminal{}, nil)
	require.NoError(t, err)
	got := buf.String()

	wantRows := []string{
		`ELEMENT\s+FROM\s+STYLE`,
		`header\s+fg:blue`,
		`label\s+via muted\s+attrs:faint`,
		`key\s+nord\s+fg:#81a1c1`,
		`hint\s+muted in nord\s+fg:#4c566a`,
		`sql.type\s+\{\}`,
	}
	for _, want := range wantRows {
		require.Regexp(t, regexp.MustCompile(`(?m)^`+want+`\s*$`), got)
	}

	// A user theme named nord, extending the built-in nord it shadows.
	buf.Reset()
	info = output.ThemeInfo{Name: "nord", Coverage: "dark only", Shadows: true}
	elements = []output.ThemeElement{
		{Key: "header", Origin: origin("nord", "header", false), Fg: "red"},
		{Key: "key", Origin: origin("nord", "key", true), Fg: "#81a1c1"},
		{Key: "label", Origin: origin("nord", "muted", true), Fg: "#7b88a1"},
	}
	err = tablew.NewThemeWriter(buf, pr).Show(info, elements, output.ThemeTerminal{}, nil)
	require.NoError(t, err)
	got = buf.String()
	wantRows = []string{
		`header\s+fg:red`,
		`key\s+nord \(built-in\)\s+fg:#81a1c1`,
		`label\s+muted in nord \(built-in\)\s+fg:#7b88a1`,
	}
	for _, want := range wantRows {
		require.Regexp(t, regexp.MustCompile(`(?m)^`+want+`\s*$`), got)
	}
}

// TestThemeWriter_List_skipped checks that the terminal line says why the
// background wasn't detected, instead of calling the fallback "the default".
func TestThemeWriter_List_skipped(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		term output.ThemeTerminal
		want string
	}{
		{
			name: "default",
			term: output.ThemeTerminal{
				Mode: "dark", ModeSource: "default", Depth: "16",
				Skipped: "stdout isn't a terminal",
			},
			want: "Terminal:     dark mode (not detected: stdout isn't a terminal), 16 colors",
		},
		{
			name: "colorfgbg",
			term: output.ThemeTerminal{
				Mode: "light", ModeSource: "colorfgbg", Depth: "16",
				Skipped: "stdout isn't a terminal",
			},
			want: "Terminal:     light mode (COLORFGBG), 16 colors",
		},
		{
			name: "no_reply",
			term: output.ThemeTerminal{
				Mode: "dark", ModeSource: "default", Depth: "truecolor",
			},
			want: "Terminal:     dark mode (the default), truecolor",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			pr.Verbose = true

			err := tablew.NewThemeWriter(buf, pr).List(nil, tc.term)
			require.NoError(t, err)
			require.Contains(t, buf.String(), tc.want+"\n")
		})
	}
}

// TestThemeWriter_colors checks the styles that are easy to get wrong: ls
// has no colors column, show describes the colors for the terminal, and
// an empty style's "{}" is muted.
func TestThemeWriter_colors(t *testing.T) {
	t.Parallel()

	pr := output.NewPrinting()
	pr.EnableColor(true)

	buf := &bytes.Buffer{}
	themes := []output.ThemeInfo{
		{Name: "nord", Builtin: true, Coverage: "dark only", MinDepth: "256", FullDepth: "truecolor"},
	}
	require.NoError(t, tablew.NewThemeWriter(buf, pr).List(themes, output.ThemeTerminal{}))
	require.Regexp(t, `(?m)dark only$`, buf.String())
	require.NotContains(t, buf.String(), "COLORS")

	buf.Reset()
	require.NoError(t, tablew.NewThemeWriter(buf, pr).Show(themes[0], nil, output.ThemeTerminal{Depth: "256"}, nil))
	require.Contains(t, buf.String(), "set by the theme, approximated in 256 colors\n")

	buf.Reset()
	info := output.ThemeInfo{Name: "default", Builtin: true, Coverage: "separate"}
	elements := []output.ThemeElement{
		{Key: "sql.type", Origin: origin("default", "sql.type", false)},
	}
	require.NoError(t, tablew.NewThemeWriter(buf, pr).Show(info, elements, output.ThemeTerminal{}, nil))
	require.Contains(t, buf.String(), pr.Muted.Sprint("{}"))
}

// TestThemeWriter_Show_url checks that the URL is a terminal hyperlink in
// the location style when color is on, and plain text when it's off.
func TestThemeWriter_Show_url(t *testing.T) {
	t.Parallel()

	const url = "https://www.nordtheme.com"
	info := output.ThemeInfo{Name: "nord", Builtin: true, URL: url}
	for _, color := range []bool{true, false} {
		buf := &bytes.Buffer{}
		pr := output.NewPrinting()
		pr.EnableColor(color)
		require.NoError(t, tablew.NewThemeWriter(buf, pr).Show(info, nil, output.ThemeTerminal{}, nil))
		if color {
			// A link, in the location style without bold or underline.
			spec := pr.Location.Spec()
			spec.Attrs &^= colorz.AttrBold | colorz.AttrUnderline
			require.Contains(t, buf.String(), colorz.Hyperlink(url, colorz.NewStyle(spec).Sprint(url)))
			require.NotEqual(t, url, colorz.NewStyle(spec).Sprint(url), "the URL is styled")
		} else {
			require.Contains(t, buf.String(), "URL:          "+url+"\n")
			require.NotContains(t, buf.String(), "\x1b]8;")
		}
	}
}

// TestThemeWriter_colors16 checks how show describes a theme that uses only
// the 16 named colors.
func TestThemeWriter_colors16(t *testing.T) {
	t.Parallel()

	pr := output.NewPrinting()
	pr.EnableColor(false)
	info := output.ThemeInfo{Name: "default", Builtin: true, Coverage: "same", MinDepth: "16"}

	buf := &bytes.Buffer{}
	require.NoError(t, tablew.NewThemeWriter(buf, pr).List([]output.ThemeInfo{info}, output.ThemeTerminal{}))
	require.Regexp(t, `(?m)^default\s+built-in\s+same\s*$`, buf.String())

	buf.Reset()
	require.NoError(t, tablew.NewThemeWriter(buf, pr).Show(info, nil, output.ThemeTerminal{}, nil))
	require.Contains(t, buf.String(), "Colors:       from your terminal's color scheme\n")
}

// TestThemeWriter_Show_printablePath checks that show prints a user theme's
// path, and the reason it's broken, only as visible characters.
func TestThemeWriter_Show_printablePath(t *testing.T) {
	t.Parallel()
	info := output.ThemeInfo{
		Name: "odd", Path: "/tmp/odd\ndir/themes/odd.yml",
		Broken: "read theme odd: open /tmp/odd\ndir/themes/odd.yml: permission denied",
	}
	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	require.NoError(t, tablew.NewThemeWriter(buf, pr).Show(info, nil, output.ThemeTerminal{}, nil))
	require.Contains(t, buf.String(), "Source:       /tmp/odd·dir/themes/odd.yml\n")
	require.Contains(t, buf.String(), "open /tmp/odd·dir/themes/odd.yml: permission denied\n")
	require.NotContains(t, buf.String(), "odd\ndir")
}

// origin returns the origin of a theme element's style: theme, which is
// built-in if builtin is true, and otherwise a user theme file, and key.
func origin(theme, key string, builtin bool) *output.ThemeElementOrigin {
	o := &output.ThemeElementOrigin{Theme: theme, Key: output.ThemeElementKey(key)}
	if !builtin {
		o.Path = "/home/alice/.config/sq/themes/" + theme + ".yml"
	}
	return o
}
